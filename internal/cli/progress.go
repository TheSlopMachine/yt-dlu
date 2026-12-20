package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"

	"github.com/TheSlopMachine/lifecycle/text"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const progressThrottleInterval = 100 * time.Millisecond

// terminalStyle resolves color and interactivity capabilities for one writer.
type terminalStyle struct {
	isTTY   bool
	color   bool
	unicode bool
}

func detectTerminalStyle(writer io.Writer, colorMode string, lookupEnv func(string) string) terminalStyle {
	isTTY := writerIsTerminal(writer)
	dumb := strings.EqualFold(strings.TrimSpace(lookupEnv("TERM")), "dumb")
	ci := strings.EqualFold(strings.TrimSpace(lookupEnv("CI")), "true")
	noColor := strings.TrimSpace(lookupEnv("NO_COLOR")) != ""

	useColor := false
	switch strings.ToLower(strings.TrimSpace(colorMode)) {
	case "always":
		useColor = true
	case "never":
		useColor = false
	default:
		useColor = isTTY && !noColor && !dumb
	}

	return terminalStyle{
		isTTY:   isTTY && !ci && !dumb,
		color:   useColor,
		unicode: !dumb,
	}
}

func writerIsTerminal(writer io.Writer) bool {
	file, ok := writer.(*os.File)
	if !ok {
		return false
	}
	return term.IsTerminal(int(file.Fd()))
}

// progressRenderer emits calm, throttled progress updates strictly to stderr.
type progressRenderer struct {
	mutex     sync.Mutex
	writer    io.Writer
	style     terminalStyle
	quiet     bool
	disabled  bool
	stopped   bool
	label     string
	lastPrint time.Time
	lineShown bool
}

func newProgressRenderer(writer io.Writer, style terminalStyle, quiet, disabled bool) *progressRenderer {
	return &progressRenderer{
		writer:   writer,
		style:    style,
		quiet:    quiet,
		disabled: disabled,
	}
}

func (renderer *progressRenderer) SetLabel(label string) {
	renderer.mutex.Lock()
	defer renderer.mutex.Unlock()
	renderer.label = label
}

// Stop permanently suppresses any further progress updates from racing onto stderr.
func (renderer *progressRenderer) Stop() {
	renderer.mutex.Lock()
	defer renderer.mutex.Unlock()
	renderer.stopped = true
}

func (renderer *progressRenderer) Observe(event media.Event) {
	if renderer.quiet || renderer.disabled || event.Kind != media.EventProgress {
		return
	}
	if !renderer.style.isTTY {
		return
	}
	now := time.Now()
	renderer.mutex.Lock()
	defer renderer.mutex.Unlock()
	if renderer.stopped {
		return
	}
	if !renderer.lastPrint.IsZero() && now.Sub(renderer.lastPrint) < progressThrottleInterval && event.Progress.Percent < 100 {
		return
	}
	renderer.lastPrint = now
	line := formatProgressLine(renderer.label, event.Progress, renderer.style.unicode)
	fmt.Fprintf(renderer.writer, "\r%-78s", line)
	renderer.lineShown = true
}

func (renderer *progressRenderer) Clear() {
	renderer.mutex.Lock()
	defer renderer.mutex.Unlock()
	if renderer.lineShown && renderer.style.isTTY {
		fmt.Fprintf(renderer.writer, "\r%78s\r", "")
		renderer.lineShown = false
	}
}

func formatProgressLine(label string, progress media.Progress, unicode bool) string {
	if label == "" {
		label = "stream"
	}
	if progress.BytesTotal <= 0 {
		return fmt.Sprintf("  %s  [streaming]  %s received  %s/s",
			label,
			formatBytesIEC(progress.BytesDownloaded),
			formatBytesIEC(progress.BytesPerSecond),
		)
	}
	bar := renderBar(progress.Percent, 20, unicode)
	eta := formatDurationShort(progress.ETA)
	return fmt.Sprintf("  %s  [%s] %3.0f%%  %s / %s  %s/s  ETA %s",
		label,
		bar,
		clampPercent(progress.Percent),
		formatBytesIEC(progress.BytesDownloaded),
		formatBytesIEC(progress.BytesTotal),
		formatBytesIEC(progress.BytesPerSecond),
		eta,
	)
}

func renderBar(percent float64, width int, unicode bool) string {
	clamped := clampPercent(percent)
	filled := int((clamped / 100.0) * float64(width))
	if filled > width {
		filled = width
	}
	fillChar := "#"
	emptyChar := "-"
	if unicode {
		fillChar = "█"
		emptyChar = "░"
	}
	return strings.Repeat(fillChar, filled) + strings.Repeat(emptyChar, width-filled)
}

func clampPercent(percent float64) float64 {
	if percent < 0 {
		return 0
	}
	if percent > 100 {
		return 100
	}
	return percent
}

// formatBytesIEC renders byte counts using IEC binary units with one decimal.
func formatBytesIEC(bytes int64) string {
	if bytes < 0 {
		bytes = 0
	}
	const (
		kibi = 1024.0
		mebi = kibi * 1024.0
		gibi = mebi * 1024.0
	)
	value := float64(bytes)
	switch {
	case value >= gibi:
		return fmt.Sprintf("%.1f GiB", value/gibi)
	case value >= mebi:
		return fmt.Sprintf("%.1f MiB", value/mebi)
	case value >= kibi:
		return fmt.Sprintf("%.1f KiB", value/kibi)
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

func formatDurationShort(duration time.Duration) string {
	if duration <= 0 {
		return "00:00"
	}
	totalSeconds := int64(duration.Round(time.Second) / time.Second)
	hours := totalSeconds / 3600
	minutes := (totalSeconds % 3600) / 60
	seconds := totalSeconds % 60
	if hours > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", hours, minutes, seconds)
	}
	return fmt.Sprintf("%02d:%02d", minutes, seconds)
}

// writeStructuredError formats an error on stderr using the calm 3-line layout
// (or a single JSON object when jsonMode is true).
func writeStructuredError(writer io.Writer, err error, jsonMode bool) {
	if err == nil || IsBrokenPipeError(err) {
		return
	}
	var failure *media.Error
	hasMediaError := errors.As(err, &failure)

	if jsonMode {
		payload := map[string]any{
			"exit_code": ExitCodeFor(err),
		}
		if hasMediaError {
			payload["error"] = failure
		} else {
			payload["error"] = map[string]string{"message": err.Error()}
		}
		encoded, marshalErr := json.Marshal(payload)
		if marshalErr == nil {
			fmt.Fprintln(writer, string(encoded))
			return
		}
	}

	if hasMediaError {
		headline := failure.Kind.Error()
		if failure.Extractor != "" {
			headline = fmt.Sprintf("%s (%s)", headline, failure.Extractor)
		}
		if failure.HTTPStatus > 0 {
			headline = fmt.Sprintf("%s (HTTP %d)", headline, failure.HTTPStatus)
		}
		fmt.Fprintf(writer, "yt-dlu: %s\n", headline)
		if failure.Message != "" {
			fmt.Fprintf(writer, "  %s  %s\n", text.T("ytdlu.error.why"), failure.Message)
		} else if failure.Cause != nil {
			fmt.Fprintf(writer, "  %s  %s\n", text.T("ytdlu.error.why"), failure.Cause.Error())
		}
		if failure.Hint != "" {
			fmt.Fprintf(writer, "  %s %s\n", text.T("ytdlu.error.next"), failure.Hint)
		}
		return
	}

	fmt.Fprintf(writer, "yt-dlu: %s\n", err.Error())
}
