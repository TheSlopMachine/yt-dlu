package ffmpeg

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/pipeline"
)

func TestBuildExtractAudioArgumentsValidation(test *testing.T) {
	if _, err := BuildExtractAudioArguments("in.mkv", "out.exe", "exe"); !errors.Is(err, media.ErrInvalidInput) {
		test.Fatalf("expected ErrInvalidInput for unsupported audio format, got %v", err)
	}
	arguments, err := BuildExtractAudioArguments("-in.mkv", "out.mp3", "mp3")
	if err != nil {
		test.Fatalf("BuildExtractAudioArguments failed: %v", err)
	}
	joined := strings.Join(arguments, " ")
	if !strings.Contains(joined, "file:-in.mkv") || !strings.Contains(joined, "-vn") || !strings.Contains(joined, "libmp3lame") {
		test.Fatalf("unexpected extract audio arguments: %s", joined)
	}
}

func TestExtractAudioMP3EmbedMetadataAndProbe(test *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		test.Skip("ffmpeg not installed in PATH")
	}
	ffprobePath, err := exec.LookPath("ffprobe")
	if err != nil {
		test.Skip("ffprobe not installed in PATH")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	directory := test.TempDir()
	sourcePath := filepath.Join(directory, "source.mkv")
	mp3Path := filepath.Join(directory, "extracted.mp3")

	generateErr := exec.CommandContext(
		ctx, ffmpegPath, "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "color=c=black:s=64x64:d=0.5:r=10",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=0.5",
		"-c:v", "mpeg4", "-c:a", "pcm_s16le", sourcePath,
	).Run()
	if generateErr != nil {
		test.Fatalf("generate synthetic source failed: %v", generateErr)
	}

	adapter := New(Options{FFmpegPath: ffmpegPath, FFprobePath: ffprobePath})

	if err := adapter.ExtractAudio(ctx, sourcePath, mp3Path, "mp3"); err != nil {
		test.Fatalf("ExtractAudio mp3 failed: %v", err)
	}
	mp3Probe, err := adapter.Probe(ctx, mp3Path)
	if err != nil {
		test.Fatalf("Probe mp3 failed: %v", err)
	}
	if !mp3Probe.HasAudio() || mp3Probe.HasVideo() || mp3Probe.Format.SizeBytes <= 0 {
		test.Fatalf("unexpected mp3 probe result: %+v", mp3Probe)
	}
	if mp3Probe.Streams[0].CodecName != "mp3" {
		test.Fatalf("expected mp3 codec, got %q", mp3Probe.Streams[0].CodecName)
	}

	// Embed metadata and chapters into the source MKV in-place.
	item := &media.Media{
		Title:    "Embedded Title",
		Uploader: "Test Artist",
		Chapters: []media.Chapter{
			{Title: "Intro", Start: 0, End: 500 * time.Millisecond},
		},
	}
	if err := adapter.EmbedMetadata(ctx, sourcePath, sourcePath, pipeline.FormatFFMetadata(item)); err != nil {
		test.Fatalf("EmbedMetadata failed: %v", err)
	}
	embeddedProbe, err := adapter.Probe(ctx, sourcePath)
	if err != nil {
		test.Fatalf("Probe embedded mkv failed: %v", err)
	}
	if embeddedProbe.Format.Tags["title"] != "Embedded Title" {
		test.Fatalf("expected embedded title tag, got %+v", embeddedProbe.Format.Tags)
	}
}
