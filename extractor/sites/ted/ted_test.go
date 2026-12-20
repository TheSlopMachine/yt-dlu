package ted_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/ted"
	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/transport"
	"github.com/TheSlopMachine/yt-dlu/ytdlutest"
)

type cassetteTransport struct{ roundTripper http.RoundTripper }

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

func TestTEDExtractCassette(t *testing.T) {
	talkURL := "https://www.ted.com/talks/sample_talk"
	playerData := `{"name":"Sample Talk","duration":600,"thumb":"https://pi.tedcdn.com/t.jpg","resources":{"hls":{"stream":"https://hls.ted.com/master.m3u8"}}}`
	nextJSON, _ := json.Marshal(map[string]any{
		"props": map[string]any{
			"pageProps": map[string]any{
				"videoData": map[string]any{
					"description":          "A great talk",
					"presenterDisplayName": "Speaker",
					"playerData":           playerData,
				},
			},
		},
	})

	path := filepath.Join(t.TempDir(), "ted.json")
	data, _ := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions: []ytdlutest.Interaction{{
			Method:          http.MethodGet,
			URL:             talkURL,
			StatusCode:      http.StatusOK,
			ResponseHeaders: map[string][]string{"Content-Type": {"text/html"}},
			ResponseBody:    `<script id="__NEXT_DATA__" type="application/json">` + string(nextJSON) + `</script>`,
		}},
	})
	_ = os.WriteFile(path, data, 0o600)
	cassette, _ := ytdlutest.NewCassette(path, ytdlutest.Options{Mode: ytdlutest.ModeReplay})

	site := ted.New()
	match, ok := site.Match(talkURL)
	if !ok {
		t.Fatal("expected match")
	}
	item, err := site.Extract(context.Background(), extractor.Dependencies{Transport: cassetteTransport{roundTripper: cassette}}, match)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if item.Title != "Sample Talk" || item.Formats[0].Protocol != media.ProtocolHLS {
		t.Fatalf("unexpected item: %+v", item)
	}
	cassette.AssertAllUsed(t)
}

func TestTEDCurrentVideoDataShape(t *testing.T) {
	talkURL := "https://www.ted.com/talks/modern_talk"
	nextJSON, _ := json.Marshal(map[string]any{
		"props": map[string]any{
			"pageProps": map[string]any{
				"videoData": map[string]any{
					"title":                "Modern Talk",
					"description":          "Updated TED payload",
					"presenterDisplayName": "Presenter",
					"duration":             1151,
					"hlsUrl":               "https://hls.ted.com/project_masters/1253/manifest.m3u8",
					"primaryImageSet":      []any{map[string]any{"url": "https://pe.tedcdn.com/cover.jpg"}},
					"videoPlayerData":      map[string]any{},
				},
			},
		},
	})

	path := filepath.Join(t.TempDir(), "ted-modern.json")
	data, _ := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions: []ytdlutest.Interaction{{
			Method:          http.MethodGet,
			URL:             talkURL,
			StatusCode:      http.StatusOK,
			ResponseHeaders: map[string][]string{"Content-Type": {"text/html"}},
			ResponseBody:    `<script id="__NEXT_DATA__" type="application/json">` + string(nextJSON) + `</script>`,
		}},
	})
	_ = os.WriteFile(path, data, 0o600)
	cassette, _ := ytdlutest.NewCassette(path, ytdlutest.Options{Mode: ytdlutest.ModeReplay})

	site := ted.New()
	match, ok := site.Match(talkURL)
	if !ok {
		t.Fatal("expected match")
	}
	item, err := site.Extract(context.Background(), extractor.Dependencies{Transport: cassetteTransport{roundTripper: cassette}}, match)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if item.Title != "Modern Talk" || item.Uploader != "Presenter" || item.Formats[0].Protocol != media.ProtocolHLS || len(item.Thumbnails) != 1 {
		t.Fatalf("unexpected item: %+v", item)
	}
	cassette.AssertAllUsed(t)
}
