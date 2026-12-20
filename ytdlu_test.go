package ytdlu_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	ytdlu "github.com/TheSlopMachine/yt-dlu"
	"github.com/TheSlopMachine/yt-dlu/challenge"
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/pipeline/archive"
	"github.com/TheSlopMachine/yt-dlu/pipeline/ffmpeg"
)

type stubExtractor struct {
	name            string
	domain          string
	mediaURL        string
	formats         []media.Format
	subtitles       []media.Subtitle
	chapters        []media.Chapter
	items           []*media.Media
	listCalls       int
	seenSolver      challenge.ChallengeSolver
	seenTokenSource challenge.TokenProvider
}

func (stub *stubExtractor) Name() string { return stub.name }

func (stub *stubExtractor) Capabilities() media.Capabilities {
	return media.Capabilities{
		SupportsPipe:     true,
		SupportsPlaylist: len(stub.items) > 0,
	}
}

func (stub *stubExtractor) Match(rawURL string) (extractor.Match, bool) {
	return extractor.Match{
		Extractor: stub.name,
		ID:        "sample-1",
		URL:       rawURL,
		RawURL:    rawURL,
	}, true
}

func (stub *stubExtractor) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	stub.seenSolver = dependencies.ChallengeSolver
	stub.seenTokenSource = dependencies.TokenProvider
	formats := stub.formats
	if len(formats) == 0 {
		formats = []media.Format{
			{
				ID:         "best-mp4",
				URL:        stub.mediaURL,
				Protocol:   media.ProtocolHTTP,
				Container:  media.ContainerMP4,
				VideoCodec: media.Codec{Family: media.CodecH264},
				AudioCodec: media.Codec{Family: media.CodecAAC},
				Height:     720,
			},
		}
	}
	return &media.Media{
		ID:        target.ID,
		Extractor: stub.name,
		WebURL:    target.URL,
		Title:     "Test Video",
		Uploader:  "Tester",
		Formats:   formats,
		Subtitles: stub.subtitles,
		Chapters:  stub.chapters,
	}, nil
}

func (stub *stubExtractor) ExtractCollection(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Collection, error) {
	stub.listCalls++
	return media.NewCollection("playlist-1", stub.name, target.URL, func(ctx context.Context) iter.Seq2[*media.Media, error] {
		return func(yield func(*media.Media, error) bool) {
			for _, item := range stub.items {
				if !yield(item, nil) {
					return
				}
			}
		}
	}), nil
}

func TestClientResolvePlanStreamDownloadAndList(t *testing.T) {
	payload := bytes.Repeat([]byte("MEDIA_BYTES_0123456789"), 256)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "video/mp4")
		writer.Header().Set("ETag", `"etag-1"`)
		_, _ = writer.Write(payload)
	}))
	defer server.Close()

	stub := &stubExtractor{
		name:     "stub",
		domain:   "example.test",
		mediaURL: server.URL + "/video.mp4",
		items: []*media.Media{
			{ID: "item-1", Title: "One"},
			{ID: "item-2", Title: "Two"},
		},
	}

	registry := extractor.NewRegistry()
	if err := registry.Register(func() extractor.Extractor { return stub }, extractor.SiteInfo{
		Name:    stub.name,
		Domains: []string{stub.domain},
	}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	var eventMutex sync.Mutex
	var events []media.EventKind
	observer := func(event media.Event) {
		eventMutex.Lock()
		events = append(events, event.Kind)
		eventMutex.Unlock()
	}

	client, err := ytdlu.New(
		ytdlu.WithRegistry(registry),
		ytdlu.WithFormatSelector("best"),
		ytdlu.WithEvents(observer),
		ytdlu.WithUserAgent("yt-dlu-test/1.0"),
		ytdlu.WithBufferBytes(4<<20),
		ytdlu.WithConcurrency(2),
	)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer client.Close()

	if len(client.Sites()) != 1 {
		t.Fatalf("expected 1 registered site, got %d", len(client.Sites()))
	}

	item, err := client.Resolve(context.Background(), "https://example.test/watch/1")
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if item.Title != "Test Video" {
		t.Fatalf("unexpected title: %q", item.Title)
	}

	plan, err := client.Plan(item, "best[container=mp4]")
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if plan.Tracks[0].Format.ID != "best-mp4" {
		t.Fatalf("unexpected selected format: %q", plan.Tracks[0].Format.ID)
	}

	stream, err := client.Open(context.Background(), "https://example.test/watch/1")
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	streamed, err := io.ReadAll(stream)
	_ = stream.Close()
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	if !bytes.Equal(streamed, payload) {
		t.Fatalf("streamed bytes mismatch: got %d bytes, want %d", len(streamed), len(payload))
	}

	destinationDirectory := t.TempDir()
	result, err := client.Download(context.Background(), "https://example.test/watch/1", destinationDirectory)
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	wantPath := filepath.Join(destinationDirectory, "Test Video [sample-1].mp4")
	if result.PrimaryPath != wantPath {
		t.Fatalf("got path %q, want %q", result.PrimaryPath, wantPath)
	}
	written, err := os.ReadFile(result.PrimaryPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if !bytes.Equal(written, payload) {
		t.Fatalf("downloaded file mismatch: got %d bytes, want %d", len(written), len(payload))
	}

	// Second download without overwrite must fail closed with ErrConflict.
	if _, err := client.Download(context.Background(), "https://example.test/watch/1", destinationDirectory); !errors.Is(err, media.ErrConflict) {
		t.Fatalf("expected ErrConflict without overwrite, got %v", err)
	}

	// Overwrite succeeds.
	if _, err := client.Download(context.Background(), "https://example.test/watch/1", destinationDirectory, ytdlu.WithOverwrite(true)); err != nil {
		t.Fatalf("Download with overwrite failed: %v", err)
	}

	collection, err := client.List(context.Background(), "https://example.test/playlist/1")
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	collected := 0
	for _, err := range collection.Items(context.Background()) {
		if err != nil {
			t.Fatalf("collection iteration error: %v", err)
		}
		collected++
	}
	if collected != 2 {
		t.Fatalf("expected 2 collection items, got %d", collected)
	}

	eventMutex.Lock()
	defer eventMutex.Unlock()
	if len(events) == 0 {
		t.Fatal("expected observer to receive lifecycle events")
	}
}

func TestClientValidationAndCancellation(t *testing.T) {
	registry := extractor.NewRegistry()
	client, err := ytdlu.New(
		ytdlu.WithRegistry(registry),
		ytdlu.WithFormatSelector("best"),
	)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer client.Close()

	if client.ChallengeSolver() == nil {
		t.Fatal("expected default ChallengeSolver initialized by New")
	}

	if _, err := client.Resolve(context.Background(), "not-a-url"); !errors.Is(err, media.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad url, got %v", err)
	}
	if _, err := client.Resolve(context.Background(), "https://unsupported.invalid/x"); !errors.Is(err, media.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported when no extractor matches, got %v", err)
	}
	if _, err := ytdlu.New(ytdlu.WithFormatSelector("best[unknown=1]")); !errors.Is(err, media.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad format selector, got %v", err)
	}
}

func TestClientArchiveSidecarsAndSubtitles(t *testing.T) {
	vtt := "WEBVTT\n\n00:00:00.000 --> 00:00:02.000\n<b>Hello</b> world\n"
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/en.vtt" {
			writer.Header().Set("Content-Type", "text/vtt")
			_, _ = writer.Write([]byte(vtt))
			return
		}
		writer.Header().Set("Content-Type", "video/mp4")
		_, _ = writer.Write([]byte("MEDIA"))
	}))
	defer server.Close()

	stub := &stubExtractor{
		name:     "stub",
		domain:   "example.test",
		mediaURL: server.URL + "/video.mp4",
		subtitles: []media.Subtitle{
			{Language: "en", Format: "vtt", URL: server.URL + "/en.vtt"},
			{Language: "fr", Format: "vtt", URL: server.URL + "/missing.vtt"},
		},
		chapters: []media.Chapter{
			{Title: "Intro", Start: 0, End: 5 * time.Second},
		},
	}

	registry := extractor.NewRegistry()
	if err := registry.Register(func() extractor.Extractor { return stub }, extractor.SiteInfo{
		Name:    stub.name,
		Domains: []string{stub.domain},
	}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	temporaryDirectory := t.TempDir()
	archiveStore, err := archive.Open(filepath.Join(temporaryDirectory, "archive.txt"))
	if err != nil {
		t.Fatalf("archive.Open failed: %v", err)
	}
	defer archiveStore.Close()

	solver := challenge.NewNativeSolver(nil)
	client, err := ytdlu.New(
		ytdlu.WithRegistry(registry),
		ytdlu.WithFormatSelector("best"),
		ytdlu.WithArchive(archiveStore),
		ytdlu.WithMetadataSidecar(true),
		ytdlu.WithChaptersSidecar(true),
		ytdlu.WithSubtitles([]string{"en"}, "srt"),
		ytdlu.WithChallengeSolver(solver),
	)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer client.Close()

	if client.ChallengeSolver() != solver {
		t.Fatal("expected configured ChallengeSolver returned")
	}

	outputDirectory := filepath.Join(temporaryDirectory, "downloads")
	first, err := client.Download(context.Background(), "https://example.test/watch/1", outputDirectory)
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if stub.seenSolver != solver {
		t.Fatal("expected ChallengeSolver propagated through extractor.Dependencies")
	}
	if first.Skipped {
		t.Fatal("expected first download not skipped")
	}
	if len(first.Artifacts) != 3 {
		t.Fatalf("expected 3 artifacts (info, chapters, subtitle), got %v", first.Artifacts)
	}
	subtitlePath := filepath.Join(outputDirectory, "Test Video [sample-1].en.srt")
	subtitleBytes, err := os.ReadFile(subtitlePath)
	if err != nil {
		t.Fatalf("expected converted subtitle file %q: %v", subtitlePath, err)
	}
	if !strings.Contains(string(subtitleBytes), "00:00:00,000 --> 00:00:02,000") || strings.Contains(string(subtitleBytes), "<b>") {
		t.Fatalf("unexpected converted SRT content: %q", string(subtitleBytes))
	}

	second, err := client.Download(context.Background(), "https://example.test/watch/1", outputDirectory)
	if err != nil {
		t.Fatalf("second Download failed: %v", err)
	}
	if !second.Skipped {
		t.Fatal("expected second download skipped by archive")
	}
}

func TestClientPipeMuxRejectsStandardMP4(t *testing.T) {
	stub := &stubExtractor{
		name:   "stub",
		domain: "example.test",
		formats: []media.Format{
			{ID: "v", URL: "https://example.test/v.mp4", Protocol: media.ProtocolHTTPS, Container: media.ContainerMP4, VideoCodec: media.Codec{Family: media.CodecH264}, Height: 720},
			{ID: "a", URL: "https://example.test/a.m4a", Protocol: media.ProtocolHTTPS, Container: media.ContainerM4A, AudioCodec: media.Codec{Family: media.CodecAAC}, AudioBitrate: 128_000},
		},
	}
	registry := extractor.NewRegistry()
	if err := registry.Register(func() extractor.Extractor { return stub }, extractor.SiteInfo{Name: stub.name, Domains: []string{stub.domain}}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	client, err := ytdlu.New(ytdlu.WithRegistry(registry), ytdlu.WithFormatSelector("bestvideo+bestaudio"))
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer client.Close()

	if _, err := client.Open(context.Background(), "https://example.test/watch/1", ytdlu.WithStreamContainer(media.ContainerMP4)); !errors.Is(err, media.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for standard mp4 pipe mux, got %v", err)
	}
}

func TestClientDualStreamFFmpegPipeAndFileMux(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}

	temporaryDirectory := t.TempDir()
	videoFile := filepath.Join(temporaryDirectory, "video.mp4")
	audioFile := filepath.Join(temporaryDirectory, "audio.m4a")

	videoCommand := exec.Command(ffmpegPath, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=black:s=64x64:d=0.5", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-y", videoFile)
	if output, err := videoCommand.CombinedOutput(); err != nil {
		t.Skipf("unable to generate sample video with ffmpeg: %v (%s)", err, string(output))
	}
	audioCommand := exec.Command(ffmpegPath, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "anullsrc=r=44100:cl=stereo", "-t", "0.5", "-c:a", "aac", "-y", audioFile)
	if output, err := audioCommand.CombinedOutput(); err != nil {
		t.Skipf("unable to generate sample audio with ffmpeg: %v (%s)", err, string(output))
	}

	videoBytes, err := os.ReadFile(videoFile)
	if err != nil {
		t.Fatalf("read sample video: %v", err)
	}
	audioBytes, err := os.ReadFile(audioFile)
	if err != nil {
		t.Fatalf("read sample audio: %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v.mp4":
			writer.Header().Set("Content-Type", "video/mp4")
			_, _ = writer.Write(videoBytes)
		case "/a.m4a":
			writer.Header().Set("Content-Type", "audio/mp4")
			_, _ = writer.Write(audioBytes)
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	stub := &stubExtractor{
		name:   "stub",
		domain: "example.test",
		formats: []media.Format{
			{ID: "v", URL: server.URL + "/v.mp4", Protocol: media.ProtocolHTTP, Container: media.ContainerMP4, VideoCodec: media.Codec{Family: media.CodecH264}, Height: 64},
			{ID: "a", URL: server.URL + "/a.m4a", Protocol: media.ProtocolHTTP, Container: media.ContainerM4A, AudioCodec: media.Codec{Family: media.CodecAAC}, AudioBitrate: 128_000},
		},
	}
	registry := extractor.NewRegistry()
	if err := registry.Register(func() extractor.Extractor { return stub }, extractor.SiteInfo{Name: stub.name, Domains: []string{stub.domain}}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	client, err := ytdlu.New(
		ytdlu.WithRegistry(registry),
		ytdlu.WithFormatSelector("bestvideo+bestaudio"),
		ytdlu.WithContainer(media.ContainerMKV),
	)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer client.Close()

	ebmlMagic := []byte{0x1a, 0x45, 0xdf, 0xa3}

	// Pipe muxing test.
	stream, err := client.Open(context.Background(), "https://example.test/watch/1")
	if err != nil {
		t.Fatalf("Open dual-stream failed: %v", err)
	}
	muxedStream, err := io.ReadAll(stream)
	closeErr := stream.Close()
	if err != nil {
		t.Fatalf("ReadAll muxed stream failed: %v", err)
	}
	if closeErr != nil {
		t.Fatalf("Close muxed stream failed: %v", closeErr)
	}
	if !bytes.HasPrefix(muxedStream, ebmlMagic) {
		t.Fatalf("expected Matroska EBML header from pipe mux, got %x", muxedStream[:min(len(muxedStream), 8)])
	}

	// File muxing test.
	outputDirectory := filepath.Join(temporaryDirectory, "out")
	result, err := client.Download(context.Background(), "https://example.test/watch/1", outputDirectory)
	if err != nil {
		t.Fatalf("Download dual-stream failed: %v", err)
	}
	muxedFile, err := os.ReadFile(result.PrimaryPath)
	if err != nil {
		t.Fatalf("ReadFile muxed output failed: %v", err)
	}
	if !bytes.HasPrefix(muxedFile, ebmlMagic) {
		t.Fatalf("expected Matroska EBML header from file mux, got %x", muxedFile[:min(len(muxedFile), 8)])
	}
	entries, err := os.ReadDir(outputDirectory)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected temp track files cleaned up, found %d entries", len(entries))
	}
}

func TestClientAudioFormatAndMetadataEmbedding(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}

	temporaryDirectory := t.TempDir()
	sampleMP4 := filepath.Join(temporaryDirectory, "sample.mp4")
	generateCommand := exec.Command(ffmpegPath, "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=black:s=64x64:d=0.5",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=0.5",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", "-y", sampleMP4)
	if output, err := generateCommand.CombinedOutput(); err != nil {
		t.Skipf("unable to generate sample mp4: %v (%s)", err, string(output))
	}
	mediaBytes, err := os.ReadFile(sampleMP4)
	if err != nil {
		t.Fatalf("read sample mp4: %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "video/mp4")
		_, _ = writer.Write(mediaBytes)
	}))
	defer server.Close()

	stub := &stubExtractor{
		name:     "stub",
		domain:   "example.test",
		mediaURL: server.URL + "/video.mp4",
		chapters: []media.Chapter{{Title: "Opening", Start: 0, End: 500 * time.Millisecond}},
	}
	registry := extractor.NewRegistry()
	if err := registry.Register(func() extractor.Extractor { return stub }, extractor.SiteInfo{Name: stub.name, Domains: []string{stub.domain}}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	adapter := ffmpeg.New(ffmpeg.Options{})
	client, err := ytdlu.New(
		ytdlu.WithRegistry(registry),
		ytdlu.WithMuxer(adapter),
		ytdlu.WithAudioFormat("mp3"),
		ytdlu.WithEmbedMetadata(true),
		ytdlu.WithEmbedChapters(true),
	)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer client.Close()

	outputDirectory := filepath.Join(temporaryDirectory, "downloads")
	result, err := client.Download(context.Background(), "https://example.test/watch/1", outputDirectory)
	if err != nil {
		t.Fatalf("Download mp3 failed: %v", err)
	}
	if !strings.HasSuffix(result.PrimaryPath, ".mp3") {
		t.Fatalf("expected .mp3 output path, got %q", result.PrimaryPath)
	}
	if result.BytesWritten <= 0 {
		t.Fatalf("expected non-zero BytesWritten, got %d", result.BytesWritten)
	}
	entries, err := os.ReadDir(outputDirectory)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected intermediate file removed, found %d entries", len(entries))
	}

	probed, err := adapter.Probe(context.Background(), result.PrimaryPath)
	if err != nil {
		t.Fatalf("Probe mp3 failed: %v", err)
	}
	if !probed.HasAudio() || probed.HasVideo() {
		t.Fatalf("expected audio-only mp3, got streams=%+v", probed.Streams)
	}
	if probed.Streams[0].CodecName != "mp3" {
		t.Fatalf("expected audio codec mp3, got %q", probed.Streams[0].CodecName)
	}
	if probed.Format.Tags["title"] != "Test Video" {
		t.Fatalf("expected embedded title %q, got %q", "Test Video", probed.Format.Tags["title"])
	}
}

func TestClientHeadersRetriesResumeAndValidation(t *testing.T) {
	invalidOptions := []ytdlu.Option{
		ytdlu.WithAudioFormat("avi"),
		ytdlu.WithRetries(-1),
		ytdlu.WithRateLimit(-5),
		ytdlu.WithHeaders([]media.Header{{Name: "", Value: "x"}}),
	}
	for index, option := range invalidOptions {
		if _, err := ytdlu.New(option); !errors.Is(err, media.ErrInvalidInput) {
			t.Fatalf("option %d: expected ErrInvalidInput, got %v", index, err)
		}
	}

	var receivedHeader string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		receivedHeader = request.Header.Get("X-Custom-Test")
		writer.Header().Set("Content-Type", "video/mp4")
		_, _ = writer.Write([]byte("FRESH_DATA"))
	}))
	defer server.Close()

	stub := &stubExtractor{
		name:     "stub",
		domain:   "example.test",
		mediaURL: server.URL + "/video.mp4",
	}
	registry := extractor.NewRegistry()
	if err := registry.Register(func() extractor.Extractor { return stub }, extractor.SiteInfo{Name: stub.name, Domains: []string{stub.domain}}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	var eventCount int
	var eventMutex sync.Mutex
	client, err := ytdlu.New(
		ytdlu.WithRegistry(registry),
		ytdlu.WithFormatSelector("best"),
		ytdlu.WithHeaders([]media.Header{{Name: "X-Custom-Test", Value: "expected-value"}}),
		ytdlu.WithRetries(1),
		ytdlu.WithResume(false),
		ytdlu.WithRateLimit(1<<20),
		ytdlu.WithVerbose(true),
		ytdlu.WithEvents(func(media.Event) {
			eventMutex.Lock()
			eventCount++
			eventMutex.Unlock()
		}),
	)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer client.Close()

	outputDirectory := t.TempDir()
	destination := filepath.Join(outputDirectory, "Test Video [sample-1].mp4")
	// Seed a stale .part file to confirm WithResume(false) discards it.
	if err := os.WriteFile(destination+".part", []byte("STALE"), 0o644); err != nil {
		t.Fatalf("seed part file: %v", err)
	}
	if err := os.WriteFile(destination+".part.state", []byte(`{"schema_version":1,"format_id":"best-mp4","total_bytes":10,"completed_bytes":5}`), 0o644); err != nil {
		t.Fatalf("seed part state: %v", err)
	}

	result, err := client.Download(context.Background(), "https://example.test/watch/1", outputDirectory)
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if receivedHeader != "expected-value" {
		t.Fatalf("expected X-Custom-Test=expected-value, got %q", receivedHeader)
	}
	if result.Resumed {
		t.Fatal("expected Resumed=false when WithResume(false)")
	}
	content, err := os.ReadFile(result.PrimaryPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if string(content) != "FRESH_DATA" {
		t.Fatalf("expected FRESH_DATA, got %q", string(content))
	}
	eventMutex.Lock()
	defer eventMutex.Unlock()
	if eventCount == 0 {
		t.Fatal("expected verbose observer to receive events")
	}
}
