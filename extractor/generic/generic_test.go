package generic_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/generic"
	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/transport"
	"github.com/TheSlopMachine/yt-dlu/ytdlutest"
)

type cassetteTransport struct {
	roundTripper http.RoundTripper
}

func (client cassetteTransport) Do(request *http.Request) (*http.Response, error) {
	return client.roundTripper.RoundTrip(request)
}

func (client cassetteTransport) DoSpec(ctx context.Context, specification media.RequestSpec) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, specification.URL, nil)
	if err != nil {
		return nil, err
	}
	return client.roundTripper.RoundTrip(request)
}

func (cassetteTransport) CookieJar() transport.CookieJar { return nil }
func (cassetteTransport) CloseIdleConnections()          {}

func writeCassette(t *testing.T, interactions ...ytdlutest.Interaction) *ytdlutest.RoundTripper {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cassette.json")
	encoded, err := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions:  interactions,
	})
	if err != nil {
		t.Fatalf("marshal cassette: %v", err)
	}
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatalf("write cassette: %v", err)
	}
	replayer, err := ytdlutest.NewCassette(path, ytdlutest.Options{Mode: ytdlutest.ModeReplay})
	if err != nil {
		t.Fatalf("NewCassette: %v", err)
	}
	return replayer
}

func TestGenericDirectMediaURL(t *testing.T) {
	site := generic.New()
	match, ok := site.Match("https://cdn.example.com/clips/sample.mp4")
	if !ok {
		t.Fatal("expected match for direct mp4 URL")
	}
	item, err := site.Extract(context.Background(), extractor.Dependencies{}, match)
	if err != nil {
		t.Fatalf("Extract() error: %v", err)
	}
	if len(item.Formats) != 1 || item.Formats[0].Container != media.ContainerMP4 {
		t.Fatalf("unexpected formats: %+v", item.Formats)
	}
}

func TestGenericHTMLMetadataAndMediaTags(t *testing.T) {
	pageURL := "https://blog.example.com/post/demo"
	body := `<html><head>
		<meta property="og:title" content="Demo Post">
		<meta property="og:description" content="Sample clip">
		<script type="application/ld+json">{"@type":"VideoObject","contentUrl":"https://cdn.example.com/stream.m3u8"}</script>
	</head><body>
		<video src="/media/demo.mp4" width="1280" height="720"></video>
	</body></html>`

	cassette := writeCassette(t, ytdlutest.Interaction{
		Method:          http.MethodGet,
		URL:             pageURL,
		StatusCode:      http.StatusOK,
		ResponseHeaders: map[string][]string{"Content-Type": {"text/html; charset=utf-8"}},
		ResponseBody:    body,
	})

	site := generic.New()
	match, ok := site.Match(pageURL)
	if !ok {
		t.Fatal("expected match")
	}
	item, err := site.Extract(context.Background(), extractor.Dependencies{
		Transport: cassetteTransport{roundTripper: cassette},
	}, match)
	if err != nil {
		t.Fatalf("Extract() error: %v", err)
	}
	if item.Title != "Demo Post" || len(item.Formats) != 2 {
		t.Fatalf("unexpected item: title=%q formats=%+v", item.Title, item.Formats)
	}
	cassette.AssertAllUsed(t)
}

func TestGenericIframeDelegation(t *testing.T) {
	pageURL := "https://news.example.com/article"
	cassette := writeCassette(t, ytdlutest.Interaction{
		Method:          http.MethodGet,
		URL:             pageURL,
		StatusCode:      http.StatusOK,
		ResponseHeaders: map[string][]string{"Content-Type": {"text/html"}},
		ResponseBody:    `<html><body><iframe src="https://www.dailymotion.com/embed/video/x8abcde"></iframe></body></html>`,
	})

	site := generic.New()
	match, _ := site.Match(pageURL)
	item, err := site.Extract(context.Background(), extractor.Dependencies{
		Transport: cassetteTransport{roundTripper: cassette},
		Resolve: func(ctx context.Context, targetURL string) (*media.Media, error) {
			return &media.Media{ID: "x8abcde", Extractor: "dailymotion", WebURL: targetURL, Title: "Embedded"}, nil
		},
	}, match)
	if err != nil {
		t.Fatalf("Extract() error: %v", err)
	}
	if item.Extractor != "dailymotion" || item.ID != "x8abcde" {
		t.Fatalf("unexpected delegated item: %+v", item)
	}
	cassette.AssertAllUsed(t)
}

func TestGenericEmptyPageFailsClosed(t *testing.T) {
	pageURL := "https://empty.example.com/page"
	cassette := writeCassette(t, ytdlutest.Interaction{
		Method:          http.MethodGet,
		URL:             pageURL,
		StatusCode:      http.StatusOK,
		ResponseHeaders: map[string][]string{"Content-Type": {"text/html"}},
		ResponseBody:    `<html><head><title>Nothing</title></head><body><p>Text only</p></body></html>`,
	})

	site := generic.New()
	match, _ := site.Match(pageURL)
	_, err := site.Extract(context.Background(), extractor.Dependencies{
		Transport: cassetteTransport{roundTripper: cassette},
	}, match)
	if !errors.Is(err, media.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported, got %v", err)
	}
}
