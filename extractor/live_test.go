//go:build live

package extractor_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	ytdlu "github.com/TheSlopMachine/yt-dlu"
)

type liveSmokeCase struct {
	name      string
	url       string
	wantVideo bool
	wantAudio bool
	timeout   time.Duration
}

type ffprobeOutput struct {
	Streams []ffprobeStream `json:"streams"`
	Format  ffprobeFormat   `json:"format"`
}

type ffprobeStream struct {
	CodecType string `json:"codec_type"`
	CodecName string `json:"codec_name"`
}

type ffprobeFormat struct {
	FormatName string `json:"format_name"`
	Duration   string `json:"duration"`
}

func TestLiveFullDownloads(t *testing.T) {
	ffprobePath, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Fatalf("ffprobe is required for live smoke verification: %v", err)
	}

	cases := []liveSmokeCase{
		{
			name:      "archiveorg",
			url:       "https://archive.org/details/BigBuckBunny_328",
			wantVideo: true,
			wantAudio: true,
			timeout:   4 * time.Minute,
		},
		{
			name:      "peertube",
			url:       "https://peertube.tv/w/hRxb9G4d482PyYCLFiuCkZ",
			wantVideo: true,
			wantAudio: true,
			timeout:   4 * time.Minute,
		},
		{
			name:      "ted",
			url:       "https://www.ted.com/talks/sir_ken_robinson_do_schools_kill_creativity",
			wantVideo: true,
			wantAudio: true,
			timeout:   4 * time.Minute,
		},
		{
			name:      "bandcamp",
			url:       "https://relapsealumni.bandcamp.com/track/hail-to-fire",
			wantVideo: false,
			wantAudio: true,
			timeout:   2 * time.Minute,
		},
		{
			name:      "wikimedia",
			url:       "https://commons.wikimedia.org/wiki/File:Big_Buck_Bunny_4K.webm",
			wantVideo: true,
			wantAudio: false,
			timeout:   4 * time.Minute,
		},
		{
			name:      "soundcloud",
			url:       "https://soundcloud.com/forss/flickermood",
			wantVideo: false,
			wantAudio: true,
			timeout:   2 * time.Minute,
		},
	}

	client, err := ytdlu.New()
	if err != nil {
		t.Fatalf("create ytdlu client: %v", err)
	}
	t.Cleanup(func() {
		_ = client.Close()
	})

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), testCase.timeout)
			defer cancel()

			result, err := client.Download(ctx, testCase.url, t.TempDir())
			if err != nil {
				t.Fatalf("download %s: %v", testCase.url, err)
			}
			if result.PrimaryPath == "" {
				t.Fatalf("download %s returned empty primary path", testCase.url)
			}

			fileInfo, err := os.Stat(result.PrimaryPath)
			if err != nil {
				t.Fatalf("stat downloaded file %s: %v", result.PrimaryPath, err)
			}
			if fileInfo.Size() <= 0 {
				t.Fatalf("downloaded file %s is empty", result.PrimaryPath)
			}

			probe := probeMediaFile(ctx, t, ffprobePath, result.PrimaryPath)
			if strings.TrimSpace(probe.Format.FormatName) == "" {
				t.Fatalf("ffprobe returned empty format name for %s", result.PrimaryPath)
			}
			durationSeconds, err := strconv.ParseFloat(strings.TrimSpace(probe.Format.Duration), 64)
			if err != nil || durationSeconds <= 0 {
				t.Fatalf("ffprobe returned invalid duration %q for %s (error: %v)", probe.Format.Duration, result.PrimaryPath, err)
			}

			hasVideo := false
			hasAudio := false
			for _, stream := range probe.Streams {
				switch stream.CodecType {
				case "video":
					hasVideo = true
				case "audio":
					hasAudio = true
				}
			}
			if testCase.wantVideo && !hasVideo {
				t.Fatalf("expected video stream in %s, got streams %+v", result.PrimaryPath, probe.Streams)
			}
			if testCase.wantAudio && !hasAudio {
				t.Fatalf("expected audio stream in %s, got streams %+v", result.PrimaryPath, probe.Streams)
			}

			t.Logf("%s: path=%s bytes=%d format=%s duration=%.2fs video=%v audio=%v",
				testCase.name, filepath.Base(result.PrimaryPath), fileInfo.Size(), probe.Format.FormatName, durationSeconds, hasVideo, hasAudio)
		})
	}
}

func probeMediaFile(ctx context.Context, t *testing.T, ffprobePath, mediaPath string) ffprobeOutput {
	t.Helper()
	command := exec.CommandContext(ctx, ffprobePath,
		"-v", "error",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		mediaPath,
	)
	output, err := command.Output()
	if err != nil {
		t.Fatalf("ffprobe %s: %v", mediaPath, err)
	}
	var parsed ffprobeOutput
	if err := json.Unmarshal(output, &parsed); err != nil {
		t.Fatalf("decode ffprobe output for %s: %v", mediaPath, err)
	}
	return parsed
}
