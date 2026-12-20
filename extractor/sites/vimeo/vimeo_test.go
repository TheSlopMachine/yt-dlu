package vimeo_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/vimeo"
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

func TestVimeoExtractCassette(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vimeo.json")
	data, _ := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions: []ytdlutest.Interaction{{
			Method:          http.MethodGet,
			URL:             "https://player.vimeo.com/video/123456/config",
			StatusCode:      http.StatusOK,
			ResponseHeaders: map[string][]string{"Content-Type": {"application/json"}},
			ResponseBody: `{
				"video":{"id":123456,"title":"Vimeo Film","duration":90,"owner":{"name":"Maker","url":"https://vimeo.com/maker"},"thumbs":{"640":"https://i.vimeocdn.com/640.jpg"}},
				"request":{"files":{
					"progressive":[{"url":"https://vod.vimeo.com/720.mp4","width":1280,"height":720,"fps":30,"quality":"720p"}],
					"hls":{"cdns":{"akfire":{"url":"https://skyfire.vimeocdn.com/master.m3u8"}}}
				}}
			}`,
		}},
	})
	_ = os.WriteFile(path, data, 0o600)
	cassette, err := ytdlutest.NewCassette(path, ytdlutest.Options{Mode: ytdlutest.ModeReplay})
	if err != nil {
		t.Fatalf("NewCassette: %v", err)
	}

	site := vimeo.New()
	match, ok := site.Match("https://vimeo.com/123456")
	if !ok {
		t.Fatal("expected match")
	}
	item, err := site.Extract(context.Background(), extractor.Dependencies{Transport: cassetteTransport{roundTripper: cassette}}, match)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if item.Title != "Vimeo Film" || len(item.Formats) != 2 || item.Uploader != "Maker" {
		t.Fatalf("unexpected item: %+v", item)
	}
	cassette.AssertAllUsed(t)
}
