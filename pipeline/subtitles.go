package pipeline

import (
	"bytes"
	"context"
	"io"
	"regexp"
	"strings"

	"github.com/TheSlopMachine/yt-dlu/media"
)

var htmlTagPattern = regexp.MustCompile(`<[^>]+>`)

// VTTToSRT converts WebVTT subtitles to SRT format in pure Go.
func VTTToSRT(input []byte, stripHTML bool) []byte {
	text := normalizeLineEndings(string(bytes.TrimPrefix(input, []byte{0xEF, 0xBB, 0xBF})))
	blocks := strings.Split(text, "\n\n")
	var builder strings.Builder
	cueIndex := 1

	for _, block := range blocks {
		lines := strings.Split(strings.TrimSpace(block), "\n")
		if len(lines) == 0 || lines[0] == "" {
			continue
		}
		upperFirst := strings.ToUpper(lines[0])
		if strings.HasPrefix(upperFirst, "WEBVTT") ||
			strings.HasPrefix(upperFirst, "NOTE") ||
			strings.HasPrefix(upperFirst, "STYLE") ||
			strings.HasPrefix(upperFirst, "REGION") {
			continue
		}

		timeLineIdx := -1
		for index, line := range lines {
			if strings.Contains(line, "-->") {
				timeLineIdx = index
				break
			}
		}
		if timeLineIdx < 0 {
			continue
		}

		timestampLine := formatSRTTimestampLine(lines[timeLineIdx])
		payloadLines := lines[timeLineIdx+1:]
		if len(payloadLines) == 0 {
			continue
		}
		payload := strings.Join(payloadLines, "\n")
		if stripHTML {
			payload = htmlTagPattern.ReplaceAllString(payload, "")
		}
		payload = strings.TrimSpace(payload)
		if payload == "" {
			continue
		}

		if cueIndex > 1 {
			builder.WriteString("\n")
		}
		builder.WriteString(itoa(cueIndex))
		builder.WriteString("\n")
		builder.WriteString(timestampLine)
		builder.WriteString("\n")
		builder.WriteString(payload)
		builder.WriteString("\n")
		cueIndex++
	}
	return []byte(builder.String())
}

// SRTToVTT converts SRT subtitles to WebVTT format in pure Go.
func SRTToVTT(input []byte, stripHTML bool) []byte {
	text := normalizeLineEndings(string(bytes.TrimPrefix(input, []byte{0xEF, 0xBB, 0xBF})))
	blocks := strings.Split(text, "\n\n")
	var builder strings.Builder
	builder.WriteString("WEBVTT\n\n")

	for _, block := range blocks {
		lines := strings.Split(strings.TrimSpace(block), "\n")
		if len(lines) == 0 || lines[0] == "" {
			continue
		}
		timeLineIdx := -1
		for index, line := range lines {
			if strings.Contains(line, "-->") {
				timeLineIdx = index
				break
			}
		}
		if timeLineIdx < 0 {
			continue
		}
		timestampLine := strings.ReplaceAll(lines[timeLineIdx], ",", ".")
		payload := strings.Join(lines[timeLineIdx+1:], "\n")
		if stripHTML {
			payload = htmlTagPattern.ReplaceAllString(payload, "")
		}
		payload = strings.TrimSpace(payload)
		if payload == "" {
			continue
		}
		builder.WriteString(timestampLine)
		builder.WriteString("\n")
		builder.WriteString(payload)
		builder.WriteString("\n\n")
	}
	return []byte(builder.String())
}

// DeduplicateVTTCues removes consecutive duplicate cue payloads commonly found in live HLS captions.
func DeduplicateVTTCues(input []byte) []byte {
	text := normalizeLineEndings(string(bytes.TrimPrefix(input, []byte{0xEF, 0xBB, 0xBF})))
	blocks := strings.Split(text, "\n\n")
	var kept []string
	var lastPayload string

	for _, block := range blocks {
		trimmed := strings.TrimSpace(block)
		if trimmed == "" {
			continue
		}
		lines := strings.Split(trimmed, "\n")
		timeLineIdx := -1
		for index, line := range lines {
			if strings.Contains(line, "-->") {
				timeLineIdx = index
				break
			}
		}
		if timeLineIdx < 0 {
			kept = append(kept, trimmed)
			continue
		}
		payload := strings.TrimSpace(strings.Join(lines[timeLineIdx+1:], "\n"))
		if payload != "" && payload == lastPayload {
			continue
		}
		lastPayload = payload
		kept = append(kept, trimmed)
	}
	return []byte(strings.Join(kept, "\n\n") + "\n")
}

// SubtitleConvertStage converts subtitle byte streams between WebVTT and SRT inline.
type SubtitleConvertStage struct {
	TargetFormat string // "srt" or "vtt"
	StripHTML    bool
	Deduplicate  bool
}

// Name returns the stage identifier.
func (stage SubtitleConvertStage) Name() string { return "subtitle-convert" }

// Capabilities declares pure-Go pipe capability.
func (stage SubtitleConvertStage) Capabilities() media.Capabilities {
	return media.Capabilities{
		SupportsPipe: true,
		Idempotent:   true,
	}
}

// ExternalTool returns empty because subtitle conversion is pure Go.
func (stage SubtitleConvertStage) ExternalTool() string { return "" }

// RunStream reads input[0], converts subtitle format, and returns the converted stream.
func (stage SubtitleConvertStage) RunStream(_ context.Context, inputs []io.ReadCloser, _ StageContext) (io.ReadCloser, error) {
	if len(inputs) != 1 {
		return nil, media.New(media.ErrInvalidInput, "pipeline", "", "subtitle conversion requires exactly one input stream")
	}
	raw, err := io.ReadAll(inputs[0])
	_ = inputs[0].Close()
	if err != nil {
		return nil, media.Wrap(media.ErrProtocol, "pipeline", "", "failed reading subtitle stream", err)
	}
	if stage.Deduplicate {
		raw = DeduplicateVTTCues(raw)
	}
	switch strings.ToLower(stage.TargetFormat) {
	case "srt":
		return io.NopCloser(bytes.NewReader(VTTToSRT(raw, stage.StripHTML))), nil
	case "vtt":
		return io.NopCloser(bytes.NewReader(SRTToVTT(raw, stage.StripHTML))), nil
	default:
		return nil, media.New(media.ErrInvalidInput, "pipeline", "", "unsupported subtitle target format: "+stage.TargetFormat)
	}
}

func formatSRTTimestampLine(line string) string {
	startPart, rest, ok := strings.Cut(line, "-->")
	if !ok {
		return line
	}
	// Strip WebVTT cue positioning settings after the end timestamp.
	endFields := strings.Fields(strings.TrimSpace(rest))
	endPart := ""
	if len(endFields) > 0 {
		endPart = endFields[0]
	}
	return normalizeSRTTime(strings.TrimSpace(startPart)) + " --> " + normalizeSRTTime(endPart)
}

func normalizeSRTTime(raw string) string {
	replaced := strings.ReplaceAll(raw, ".", ",")
	if strings.Count(replaced, ":") == 1 {
		replaced = "00:" + replaced
	}
	return replaced
}

func normalizeLineEndings(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	return strings.ReplaceAll(value, "\r", "\n")
}

func itoa(number int) string {
	if number == 0 {
		return "0"
	}
	var digits [20]byte
	index := len(digits)
	for number > 0 {
		index--
		digits[index] = byte('0' + number%10)
		number /= 10
	}
	return string(digits[index:])
}
