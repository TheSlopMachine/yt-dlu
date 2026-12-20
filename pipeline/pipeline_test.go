package pipeline

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
)

type seekOnlyStage struct{}

func (seekOnlyStage) Name() string { return "seek-only" }
func (seekOnlyStage) Capabilities() media.Capabilities {
	return media.Capabilities{NeedsSeek: true, SupportsPipe: false}
}
func (seekOnlyStage) ExternalTool() string { return "" }
func (seekOnlyStage) RunFile(_ context.Context, artifacts []Artifact, _ StageContext) ([]Artifact, error) {
	return artifacts, nil
}

type missingToolStage struct{}

func (missingToolStage) Name() string { return "missing-tool" }
func (missingToolStage) Capabilities() media.Capabilities {
	return media.Capabilities{SupportsPipe: true, NeedsExternalTool: true}
}
func (missingToolStage) ExternalTool() string { return "nonexistent-yt-dlu-tool" }
func (missingToolStage) RunStream(_ context.Context, inputs []io.ReadCloser, _ StageContext) (io.ReadCloser, error) {
	return inputs[0], nil
}

func TestValidateRejectsSeekInPipeAndMissingTool(test *testing.T) {
	processor := NewProcessor()
	if err := processor.Validate(ModePipe, []Stage{seekOnlyStage{}}); !errors.Is(err, media.ErrInvalidInput) {
		test.Fatalf("expected ErrInvalidInput for NeedsSeek in ModePipe, got %v", err)
	}
	if err := processor.Validate(ModePipe, []Stage{missingToolStage{}}); !errors.Is(err, media.ErrExternalTool) {
		test.Fatalf("expected ErrExternalTool for missing binary, got %v", err)
	}
}

func TestSubtitleConvertAndDeduplicate(test *testing.T) {
	vtt := `WEBVTT

NOTE comment

00:01.000 --> 00:03.500 align:start
<i>Hello</i> world

00:03.500 --> 00:05.000
<i>Hello</i> world

01:00:00.250 --> 01:00:02.750
Second cue
`
	processor := NewProcessor()
	stream, err := processor.RunPipe(
		context.Background(),
		[]io.ReadCloser{io.NopCloser(strings.NewReader(vtt))},
		[]Stage{SubtitleConvertStage{TargetFormat: "srt", StripHTML: true, Deduplicate: true}},
		StageContext{},
	)
	if err != nil {
		test.Fatalf("RunPipe subtitle conversion failed: %v", err)
	}
	converted, err := io.ReadAll(stream)
	_ = stream.Close()
	if err != nil {
		test.Fatalf("ReadAll failed: %v", err)
	}
	text := string(converted)
	if strings.Contains(text, "<i>") || !strings.Contains(text, "00:00:01,000 --> 00:00:03,500") || strings.Count(text, "Hello world") != 1 {
		test.Fatalf("unexpected SRT output:\n%s", text)
	}

	roundTrip := SRTToVTT(converted, false)
	if !bytes.HasPrefix(roundTrip, []byte("WEBVTT\n\n")) || !strings.Contains(string(roundTrip), "01:00:00.250 --> 01:00:02.750") {
		test.Fatalf("unexpected VTT round-trip:\n%s", string(roundTrip))
	}
}

func TestMetadataSidecarStageAndFFMetadata(test *testing.T) {
	directory := test.TempDir()
	base := filepath.Join(directory, "clip")
	published := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	item := &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            "abc",
		Extractor:     "test",
		WebURL:        "https://example.com/watch/abc",
		Title:         "Title = #1",
		Uploader:      "Creator",
		PublishedAt:   &published,
		Chapters: []media.Chapter{
			{Title: "Intro", Start: 0, End: 10 * time.Second},
		},
	}

	processor := NewProcessor()
	artifacts, err := processor.RunFiles(
		context.Background(),
		[]Artifact{{Path: base + ".mkv", Role: RoleCombined}},
		[]Stage{MetadataSidecarStage{WriteInfoJSON: true, WriteChaptersJSON: true}},
		StageContext{Media: item, OutputBase: base},
	)
	if err != nil {
		test.Fatalf("RunFiles failed: %v", err)
	}
	if len(artifacts) != 3 {
		test.Fatalf("expected 3 artifacts (video + info + chapters), got %d", len(artifacts))
	}
	infoBytes, err := os.ReadFile(base + ".info.json")
	if err != nil || !strings.Contains(string(infoBytes), `"id": "abc"`) {
		test.Fatalf("missing or unexpected info.json: err=%v body=%s", err, string(infoBytes))
	}
	chaptersBytes, err := os.ReadFile(base + ".chapters.json")
	if err != nil || !strings.Contains(string(chaptersBytes), `"Intro"`) {
		test.Fatalf("missing or unexpected chapters.json: err=%v body=%s", err, string(chaptersBytes))
	}

	ffmeta := FormatFFMetadata(item)
	if !strings.Contains(ffmeta, `title=Title \= \#1`) || !strings.Contains(ffmeta, "END=10000") {
		test.Fatalf("unexpected FFMETADATA:\n%s", ffmeta)
	}
}
