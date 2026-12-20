package peertube_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/peertube"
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

func TestPeerTubeExtractCassette(t *testing.T) {
	path := filepath.Join(t.TempDir(), "peertube.json")
	data, _ := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions: []ytdlutest.Interaction{{
			Method:          http.MethodGet,
			URL:             "https://peertube.example.org/api/v1/videos/c1875674-97d0-4c94-a058-3f7e64c962e8",
			StatusCode:      http.StatusOK,
			ResponseHeaders: map[string][]string{"Content-Type": {"application/json"}},
			ResponseBody: `{
				"uuid":"c1875674-97d0-4c94-a058-3f7e64c962e8",
				"name":"Federated Talk",
				"duration":120,
				"isLive":false,
				"account":{"displayName":"Speaker One"},
				"thumbnailPath":"/static/thumb.jpg",
				"files":[{"resolution":{"id":720,"label":"720p"},"size":4096,"fileUrl":"https://peertube.example.org/static/720.mp4"}],
				"streamingPlaylists":[{"playlistUrl":"https://peertube.example.org/static/master.m3u8"}]
			}`,
		}},
	})
	_ = os.WriteFile(path, data, 0o600)
	cassette, err := ytdlutest.NewCassette(path, ytdlutest.Options{Mode: ytdlutest.ModeReplay})
	if err != nil {
		t.Fatalf("NewCassette: %v", err)
	}

	site := peertube.New()
	match, ok := site.Match("https://peertube.example.org/w/c1875674-97d0-4c94-a058-3f7e64c962e8")
	if !ok {
		t.Fatal("expected match")
	}
	item, err := site.Extract(context.Background(), extractor.Dependencies{
		Transport: cassetteTransport{roundTripper: cassette},
	}, match)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if item.Title != "Federated Talk" || len(item.Formats) != 2 || item.Uploader != "Speaker One" {
		t.Fatalf("unexpected item: %+v", item)
	}
	cassette.AssertAllUsed(t)
}
