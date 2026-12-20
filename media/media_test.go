package media_test

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"testing"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
)

func TestErrorWrappingAndRedaction(t *testing.T) {
	underlying := context.DeadlineExceeded
	rawURL := "https://user:secret@example.com/watch?v=123&token=abc&sig=xyz&normal=ok"
	wrapped := media.Wrap(media.ErrRateLimited, "example", rawURL, "upstream throttled", underlying)
	wrapped.Retryable = true
	wrapped.HTTPStatus = 429
	wrapped.RetryAfter = 1500 * time.Millisecond
	wrapped.Hint = "wait and retry"

	if !errors.Is(wrapped, media.ErrRateLimited) {
		t.Fatal("expected errors.Is to match media.ErrRateLimited")
	}
	if !errors.Is(wrapped, context.DeadlineExceeded) {
		t.Fatal("expected errors.Is to match wrapped context.DeadlineExceeded")
	}
	if errors.Is(wrapped, media.ErrGeoBlocked) {
		t.Fatal("unexpected match against media.ErrGeoBlocked")
	}

	var structured *media.Error
	if !errors.As(wrapped, &structured) {
		t.Fatal("expected errors.As to extract *media.Error")
	}
	if strings.Contains(structured.URL, "secret") || strings.Contains(structured.URL, "abc") || strings.Contains(structured.URL, "xyz") {
		t.Fatalf("URL was not redacted: %s", structured.URL)
	}
	if !strings.Contains(structured.URL, "normal=ok") {
		t.Fatalf("expected non-secret query parameter preserved: %s", structured.URL)
	}

	encoded, err := json.Marshal(wrapped)
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}
	if decoded["retry_after_ms"] != float64(1500) {
		t.Fatalf("expected retry_after_ms=1500, got %v", decoded["retry_after_ms"])
	}
	if decoded["kind"] != media.ErrRateLimited.Error() {
		t.Fatalf("expected kind=%q, got %v", media.ErrRateLimited.Error(), decoded["kind"])
	}
}

func TestNormalizeProtocolAndContainer(t *testing.T) {
	protocols := []struct {
		input string
		want  media.Protocol
	}{
		{"m3u8", media.ProtocolHLS},
		{"M3U8_NATIVE", media.ProtocolHLS},
		{"mpd", media.ProtocolDASH},
		{"ws", media.ProtocolWebSocket},
		{"wss", media.ProtocolWebSocket},
		{"rtmpe", media.ProtocolRTMPE},
		{"HTTPS", media.ProtocolHTTPS},
	}
	for _, testCase := range protocols {
		if got := media.NormalizeProtocol(testCase.input); got != testCase.want {
			t.Errorf("NormalizeProtocol(%q) = %q, want %q", testCase.input, got, testCase.want)
		}
	}

	containers := []struct {
		input string
		want  media.Container
	}{
		{"ts", media.ContainerMPEGTS},
		{"mpeg-ts", media.ContainerMPEGTS},
		{"matroska", media.ContainerMKV},
		{"m4v", media.ContainerMP4},
		{"MP3", media.ContainerMP3},
	}
	for _, testCase := range containers {
		if got := media.NormalizeContainer(testCase.input); got != testCase.want {
			t.Errorf("NormalizeContainer(%q) = %q, want %q", testCase.input, got, testCase.want)
		}
	}
}

func TestFormatPredicatesAndClone(t *testing.T) {
	combined := media.Format{
		ID:         "18",
		VideoCodec: media.Codec{Family: media.CodecH264},
		AudioCodec: media.Codec{Family: media.CodecAAC},
		Height:     360,
		Headers:    []media.Header{{Name: "Referer", Value: "https://example.com"}},
	}
	if !combined.IsCombined() || combined.IsAudioOnly() || combined.IsVideoOnly() {
		t.Fatal("combined format predicates mismatch")
	}
	cloned := combined.Clone()
	cloned.Headers[0].Value = "mutated"
	if combined.Headers[0].Value != "https://example.com" {
		t.Fatal("Clone did not isolate Headers slice")
	}

	audioOnly := media.Format{AudioCodec: media.Codec{Family: media.CodecOpus}}
	if !audioOnly.IsAudioOnly() || audioOnly.HasVideo() {
		t.Fatal("audio-only predicates mismatch")
	}

	videoOnly := media.Format{VideoCodec: media.Codec{Family: media.CodecVP9}, Height: 1080}
	if !videoOnly.IsVideoOnly() || videoOnly.HasAudio() {
		t.Fatal("video-only predicates mismatch")
	}
}

func TestCollectionLazyIteration(t *testing.T) {
	generated := 0
	collection := media.NewCollection("pl1", "example", "https://example.com/pl1", func(ctx context.Context) iter.Seq2[*media.Media, error] {
		return func(yield func(*media.Media, error) bool) {
			for index := 1; index <= 10; index++ {
				if ctx.Err() != nil {
					yield(nil, media.Wrap(media.ErrCanceled, "example", "", "canceled", ctx.Err()))
					return
				}
				generated++
				if !yield(&media.Media{ID: string(rune('a' + index - 1))}, nil) {
					return
				}
			}
		}
	}, media.WithCollectionMetadata("Playlist", "desc", "owner", 10))

	if collection.TotalCountHint != 10 {
		t.Fatalf("expected TotalCountHint=10, got %d", collection.TotalCountHint)
	}

	count := 0
	for _, err := range collection.Items(context.Background()) {
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		count++
		if count == 3 {
			break
		}
	}
	if generated != 3 {
		t.Fatalf("expected lazy stop after 3 items, generated %d", generated)
	}
	collection.SetCursor("page-2")
	if collection.Cursor() != "page-2" {
		t.Fatalf("expected cursor page-2, got %q", collection.Cursor())
	}
}

func TestMediaAndEventJSONContract(t *testing.T) {
	now := time.Date(2026, 12, 20, 1, 2, 3, 0, time.FixedZone("UTC+2", 2*3600))
	item := media.Media{
		ID:        "abc",
		Extractor: "example",
		WebURL:    "https://example.com/abc",
		Title:     "Sample",
		Duration:  95*time.Second + 250*time.Millisecond,
		FetchedAt: now,
		Chapters: []media.Chapter{
			{Title: "Intro", Start: 0, End: 10 * time.Second},
		},
	}

	data, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("marshal Media: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal Media: %v", err)
	}
	if decoded["schema_version"] != float64(media.SchemaVersion) {
		t.Fatalf("expected schema_version=%d, got %v", media.SchemaVersion, decoded["schema_version"])
	}
	if decoded["duration_ms"] != float64(95250) {
		t.Fatalf("expected duration_ms=95250, got %v", decoded["duration_ms"])
	}
	if decoded["fetched_at"] != "2026-12-19T23:02:03Z" {
		t.Fatalf("expected UTC RFC 3339 fetched_at, got %v", decoded["fetched_at"])
	}
	for _, arrayField := range []string{"tags", "formats", "subtitles", "thumbnails", "extensions"} {
		value, exists := decoded[arrayField]
		if !exists || value == nil {
			t.Fatalf("expected %s to serialize as [], got %v", arrayField, value)
		}
	}

	var roundTrip media.Media
	if err := json.Unmarshal(data, &roundTrip); err != nil {
		t.Fatalf("round-trip unmarshal Media: %v", err)
	}
	if roundTrip.Duration != item.Duration {
		t.Fatalf("expected duration %v, got %v", item.Duration, roundTrip.Duration)
	}

	eventData, err := json.Marshal(media.Event{
		Kind:      media.EventProgress,
		Timestamp: now,
		URL:       "https://example.com/v?token=secret",
		Progress: media.Progress{
			BytesDownloaded: 100,
			BytesTotal:      200,
			ETA:             4500 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatalf("marshal Event: %v", err)
	}
	if strings.Contains(string(eventData), "secret") {
		t.Fatalf("expected Event JSON URL redaction, got %s", string(eventData))
	}
	var eventMap map[string]any
	if err := json.Unmarshal(eventData, &eventMap); err != nil {
		t.Fatalf("unmarshal Event: %v", err)
	}
	progressMap := eventMap["progress"].(map[string]any)
	if progressMap["eta_ms"] != float64(4500) {
		t.Fatalf("expected eta_ms=4500, got %v", progressMap["eta_ms"])
	}
}
