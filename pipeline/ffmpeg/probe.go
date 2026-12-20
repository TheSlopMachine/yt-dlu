package ffmpeg

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// ProbeFormat holds container-level metadata returned by ffprobe.
type ProbeFormat struct {
	FormatName string
	Duration   time.Duration
	SizeBytes  int64
	Bitrate    int64
	Tags       map[string]string
}

// ProbeStream holds stream-level metadata returned by ffprobe.
type ProbeStream struct {
	Index      int
	CodecType  string
	CodecName  string
	Width      int
	Height     int
	SampleRate int
	Channels   int
	Bitrate    int64
	Language   string
}

// ProbeResult is the typed summary returned by Adapter.Probe.
type ProbeResult struct {
	Format  ProbeFormat
	Streams []ProbeStream
}

// HasVideo reports whether at least one video stream is present.
func (result ProbeResult) HasVideo() bool {
	for _, stream := range result.Streams {
		if stream.CodecType == "video" {
			return true
		}
	}
	return false
}

// HasAudio reports whether at least one audio stream is present.
func (result ProbeResult) HasAudio() bool {
	for _, stream := range result.Streams {
		if stream.CodecType == "audio" {
			return true
		}
	}
	return false
}

type rawProbeOutput struct {
	Format struct {
		FormatName string            `json:"format_name"`
		Duration   string            `json:"duration"`
		Size       string            `json:"size"`
		BitRate    string            `json:"bit_rate"`
		Tags       map[string]string `json:"tags"`
	} `json:"format"`
	Streams []struct {
		Index      int               `json:"index"`
		CodecType  string            `json:"codec_type"`
		CodecName  string            `json:"codec_name"`
		Width      int               `json:"width"`
		Height     int               `json:"height"`
		SampleRate string            `json:"sample_rate"`
		Channels   int               `json:"channels"`
		BitRate    string            `json:"bit_rate"`
		Tags       map[string]string `json:"tags"`
	} `json:"streams"`
}

// Probe inspects mediaPath via ffprobe JSON output.
func (adapter *Adapter) Probe(ctx context.Context, mediaPath string) (ProbeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if mediaPath == "" {
		return ProbeResult{}, media.New(media.ErrInvalidInput, "ffprobe", "", "probe path is empty")
	}
	binaryPath, err := adapter.ResolveFFprobe()
	if err != nil {
		return ProbeResult{}, err
	}
	safeInput := mediaPath
	if strings.HasPrefix(safeInput, "-") {
		safeInput = "file:" + safeInput
	}

	command := exec.CommandContext(
		ctx,
		binaryPath,
		"-v", "error",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		safeInput,
	)
	configureProcessGroup(command)
	var stdout bytes.Buffer
	stderrRing := newRingBuffer(stderrRingBytes)
	command.Stdout = &stdout
	command.Stderr = stderrRing

	if err := command.Run(); err != nil {
		tail := strings.TrimSpace(stderrRing.String())
		message := "ffprobe failed"
		if tail != "" {
			message += ": " + tail
		}
		return ProbeResult{}, media.Wrap(media.ErrExternalTool, "ffprobe", "", message, err)
	}

	var raw rawProbeOutput
	if err := json.Unmarshal(stdout.Bytes(), &raw); err != nil {
		return ProbeResult{}, media.Wrap(media.ErrProtocol, "ffprobe", "", "failed parsing ffprobe JSON output", err)
	}

	result := ProbeResult{
		Format: ProbeFormat{
			FormatName: raw.Format.FormatName,
			Duration:   parseSecondsDuration(raw.Format.Duration),
			SizeBytes:  parseInt64String(raw.Format.Size),
			Bitrate:    parseInt64String(raw.Format.BitRate),
			Tags:       raw.Format.Tags,
		},
		Streams: make([]ProbeStream, 0, len(raw.Streams)),
	}
	for _, stream := range raw.Streams {
		language := ""
		if stream.Tags != nil {
			language = stream.Tags["language"]
		}
		result.Streams = append(result.Streams, ProbeStream{
			Index:      stream.Index,
			CodecType:  stream.CodecType,
			CodecName:  stream.CodecName,
			Width:      stream.Width,
			Height:     stream.Height,
			SampleRate: int(parseInt64String(stream.SampleRate)),
			Channels:   stream.Channels,
			Bitrate:    parseInt64String(stream.BitRate),
			Language:   language,
		})
	}
	return result, nil
}

func parseInt64String(value string) int64 {
	parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0
	}
	return parsed
}

func parseSecondsDuration(value string) time.Duration {
	seconds, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil || seconds <= 0 {
		return 0
	}
	return time.Duration(seconds * float64(time.Second))
}
