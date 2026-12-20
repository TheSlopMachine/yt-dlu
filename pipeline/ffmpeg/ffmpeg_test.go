package ffmpeg

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
)

func TestPipeMuxFlagsRejectsStandardMP4(test *testing.T) {
	if _, err := PipeMuxFlags(media.ContainerMP4); !errors.Is(err, media.ErrInvalidInput) {
		test.Fatalf("expected ErrInvalidInput for non-streamable mp4 pipe mux, got %v", err)
	}

	fmp4Flags, err := PipeMuxFlags(media.Container("fmp4"))
	if err != nil || !strings.Contains(strings.Join(fmp4Flags, " "), "frag_keyframe+empty_moov+default_base_moof") {
		test.Fatalf("unexpected fmp4 flags: %v err=%v", fmp4Flags, err)
	}

	mkvFlags, err := PipeMuxFlags(media.ContainerMKV)
	if err != nil || len(mkvFlags) != 2 || mkvFlags[1] != "matroska" {
		test.Fatalf("unexpected mkv flags: %v err=%v", mkvFlags, err)
	}
}

func TestBuildArgumentsAreSafeAndShellFree(test *testing.T) {
	arguments, err := BuildFileMuxArguments("-weird.mp4", "audio.m4a", "out $(touch pwn).mp4", media.ContainerMP4, true)
	if err != nil {
		test.Fatalf("BuildFileMuxArguments failed: %v", err)
	}
	joined := strings.Join(arguments, "\n")
	if !strings.Contains(joined, "file:-weird.mp4") || !strings.Contains(joined, "+faststart") {
		test.Fatalf("unexpected arguments:\n%s", joined)
	}
}

func TestMissingBinaryReturnsErrExternalTool(test *testing.T) {
	adapter := New(Options{FFmpegPath: ""})
	// Force lookup failure by pointing PATH to empty dir.
	test.Setenv("PATH", test.TempDir())
	if _, err := adapter.ResolveFFmpeg(); !errors.Is(err, media.ErrExternalTool) {
		test.Fatalf("expected ErrExternalTool when ffmpeg missing, got %v", err)
	}
}

func TestRingBufferBoundsTail(test *testing.T) {
	ring := newRingBuffer(8)
	_, _ = ring.Write([]byte("12345"))
	_, _ = ring.Write([]byte("67890"))
	if got := ring.String(); got != "34567890" {
		test.Fatalf("got %q, want 34567890", got)
	}
	_, _ = ring.Write([]byte("abcdefghij"))
	if got := ring.String(); got != "cdefghij" {
		test.Fatalf("got %q, want cdefghij", got)
	}
}

func TestMuxStreamsRealFFmpegMKV(test *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		test.Skip("ffmpeg not installed in PATH")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Generate tiny synthetic video and audio streams as Matroska over stdout.
	videoBytes, err := exec.CommandContext(
		ctx, ffmpegPath, "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=black:s=64x64:d=0.5:r=10",
		"-c:v", "mpeg4", "-f", "matroska", "pipe:1",
	).Output()
	if err != nil {
		test.Fatalf("generate video stream failed: %v", err)
	}
	audioBytes, err := exec.CommandContext(
		ctx, ffmpegPath, "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "anullsrc=r=44100:cl=mono", "-t", "0.5",
		"-c:a", "pcm_s16le", "-f", "matroska", "pipe:1",
	).Output()
	if err != nil {
		test.Fatalf("generate audio stream failed: %v", err)
	}

	adapter := New(Options{FFmpegPath: ffmpegPath})
	muxed, err := adapter.MuxStreams(
		ctx,
		io.NopCloser(bytes.NewReader(videoBytes)),
		io.NopCloser(bytes.NewReader(audioBytes)),
		media.ContainerMKV,
	)
	if err != nil {
		test.Fatalf("MuxStreams failed: %v", err)
	}
	output, err := io.ReadAll(muxed)
	_ = muxed.Close()
	if err != nil {
		test.Fatalf("ReadAll muxed failed: %v", err)
	}
	// EBML header magic bytes for Matroska: 0x1A 0x45 0xDF 0xA3
	if len(output) < 4 || !bytes.Equal(output[:4], []byte{0x1A, 0x45, 0xDF, 0xA3}) {
		test.Fatalf("expected valid Matroska EBML header, got %d bytes", len(output))
	}
}
