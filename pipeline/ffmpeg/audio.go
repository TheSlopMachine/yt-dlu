package ffmpeg

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/template"
)

// SupportedAudioFormats returns the canonical audio formats supported by ExtractAudio.
func SupportedAudioFormats() []string {
	return []string{"mp3", "m4a", "opus", "flac", "wav", "ogg"}
}

// BuildExtractAudioArguments builds a strict, shell-free ffmpeg argument slice
// to extract and transcode audio into targetFormat.
func BuildExtractAudioArguments(inputPath, outputPath, targetFormat string) ([]string, error) {
	if inputPath == "" || outputPath == "" {
		return nil, media.New(media.ErrInvalidInput, "ffmpeg", "", "audio extraction requires non-empty input and output paths")
	}
	codecFlags, err := audioCodecFlags(targetFormat)
	if err != nil {
		return nil, err
	}
	safePath := func(path string) string {
		if strings.HasPrefix(path, "-") {
			return "file:" + path
		}
		return path
	}
	arguments := []string{
		"-hide_banner",
		"-loglevel", "error",
		"-nostdin",
		"-y",
		"-i", safePath(inputPath),
		"-vn",
	}
	arguments = append(arguments, codecFlags...)
	arguments = append(arguments, safePath(outputPath))
	return arguments, nil
}

func audioCodecFlags(targetFormat string) ([]string, error) {
	switch strings.ToLower(strings.TrimPrefix(strings.TrimSpace(targetFormat), ".")) {
	case "mp3":
		return []string{"-c:a", "libmp3lame", "-q:a", "2"}, nil
	case "m4a":
		return []string{"-c:a", "aac", "-b:a", "192k"}, nil
	case "opus":
		return []string{"-c:a", "libopus", "-b:a", "128k"}, nil
	case "flac":
		return []string{"-c:a", "flac"}, nil
	case "wav":
		return []string{"-c:a", "pcm_s16le"}, nil
	case "ogg":
		return []string{"-c:a", "libvorbis", "-q:a", "5"}, nil
	default:
		failure := media.New(media.ErrInvalidInput, "ffmpeg", "", fmt.Sprintf("unsupported audio format %q", targetFormat))
		failure.Hint = "Use one of: mp3, m4a, opus, flac, wav, ogg."
		return nil, failure
	}
}

// ExtractAudio extracts and transcodes the audio track from inputPath to outputPath
// atomically via a sibling temporary file.
func (adapter *Adapter) ExtractAudio(ctx context.Context, inputPath, outputPath, targetFormat string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	binaryPath, err := adapter.ResolveFFmpeg()
	if err != nil {
		return err
	}
	extension := filepath.Ext(outputPath)
	if extension == "" {
		extension = "." + strings.ToLower(strings.TrimPrefix(strings.TrimSpace(targetFormat), "."))
	}
	tempPath := strings.TrimSuffix(outputPath, filepath.Ext(outputPath)) + ".audio.tmp" + extension
	arguments, err := BuildExtractAudioArguments(inputPath, tempPath, targetFormat)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		return media.Wrap(media.ErrProtocol, "ffmpeg", "", "failed creating audio output directory", err)
	}

	command := exec.CommandContext(ctx, binaryPath, arguments...)
	configureProcessGroup(command)
	stderrRing := newRingBuffer(stderrRingBytes)
	command.Stderr = stderrRing

	if err := command.Run(); err != nil {
		_ = os.Remove(tempPath)
		tail := strings.TrimSpace(stderrRing.String())
		message := "ffmpeg audio extraction failed"
		if tail != "" {
			message += ": " + tail
		}
		return media.Wrap(media.ErrExternalTool, "ffmpeg", "", message, err)
	}

	if err := template.CommitFile(tempPath, outputPath); err != nil {
		_ = os.Remove(tempPath)
		return media.Wrap(media.ErrProtocol, "ffmpeg", "", "failed committing extracted audio", err)
	}
	return nil
}

// EmbedMetadata embeds an FFMETADATA1 document (tags and chapters) into outputPath
// without re-encoding streams. Safely supports in-place replacement (inputPath == outputPath).
func (adapter *Adapter) EmbedMetadata(ctx context.Context, inputPath, outputPath, metadataFF string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if inputPath == "" || outputPath == "" {
		return media.New(media.ErrInvalidInput, "ffmpeg", "", "metadata embedding requires non-empty input and output paths")
	}
	binaryPath, err := adapter.ResolveFFmpeg()
	if err != nil {
		return err
	}

	metaFile, err := os.CreateTemp("", "yt-dlu-ffmeta-*.txt")
	if err != nil {
		return media.Wrap(media.ErrProtocol, "ffmpeg", "", "failed creating temporary metadata file", err)
	}
	metaPath := metaFile.Name()
	defer func() { _ = os.Remove(metaPath) }()
	if err := metaFile.Chmod(0o600); err != nil {
		_ = metaFile.Close()
		return media.Wrap(media.ErrProtocol, "ffmpeg", "", "failed securing temporary metadata file", err)
	}
	if _, err := metaFile.WriteString(metadataFF); err != nil {
		_ = metaFile.Close()
		return media.Wrap(media.ErrProtocol, "ffmpeg", "", "failed writing temporary metadata file", err)
	}
	if err := metaFile.Close(); err != nil {
		return media.Wrap(media.ErrProtocol, "ffmpeg", "", "failed closing temporary metadata file", err)
	}

	extension := filepath.Ext(outputPath)
	tempPath := strings.TrimSuffix(outputPath, extension) + ".meta.tmp" + extension
	safePath := func(path string) string {
		if strings.HasPrefix(path, "-") {
			return "file:" + path
		}
		return path
	}
	arguments := []string{
		"-hide_banner",
		"-loglevel", "error",
		"-nostdin",
		"-y",
		"-i", safePath(inputPath),
		"-f", "ffmetadata",
		"-i", safePath(metaPath),
		"-map", "0",
		"-map_metadata", "1",
		"-map_chapters", "1",
		"-c", "copy",
		safePath(tempPath),
	}

	command := exec.CommandContext(ctx, binaryPath, arguments...)
	configureProcessGroup(command)
	stderrRing := newRingBuffer(stderrRingBytes)
	command.Stderr = stderrRing

	if err := command.Run(); err != nil {
		_ = os.Remove(tempPath)
		tail := strings.TrimSpace(stderrRing.String())
		message := "ffmpeg metadata embedding failed"
		if tail != "" {
			message += ": " + tail
		}
		return media.Wrap(media.ErrExternalTool, "ffmpeg", "", message, err)
	}

	if err := template.CommitFile(tempPath, outputPath); err != nil {
		_ = os.Remove(tempPath)
		return media.Wrap(media.ErrProtocol, "ffmpeg", "", "failed committing metadata-embedded file", err)
	}
	return nil
}
