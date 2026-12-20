package instagram_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/instagram"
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

func TestInstagramExtractCassette(t *testing.T) {
	path := filepath.Join(t.TempDir(), "instagram.json")
	data, _ := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions: []ytdlutest.Interaction{{
			Method:          http.MethodGet,
			URL:             "https://www.instagram.com/p/Cabc123/",
			StatusCode:      http.StatusOK,
			ResponseHeaders: map[string][]string{"Content-Type": {"text/html"}},
			ResponseBody:    `<meta property="og:title" content="IG Reel"><meta property="og:video" content="https://cdn.instagram.com/reel.mp4">`,
		}},
	})
	_ = os.WriteFile(path, data, 0o600)
	cassette, _ := ytdlutest.NewCassette(path, ytdlutest.Options{Mode: ytdlutest.ModeReplay})

	site := instagram.New()
	match, ok := site.Match("https://www.instagram.com/reel/Cabc123/")
	if !ok {
		t.Fatal("expected match")
	}
	item, err := site.Extract(context.Background(), extractor.Dependencies{Transport: cassetteTransport{roundTripper: cassette}}, match)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if item.Title != "IG Reel" || item.Formats[0].Container != media.ContainerMP4 {
		t.Fatalf("unexpected item: %+v", item)
	}
	cassette.AssertAllUsed(t)
}
