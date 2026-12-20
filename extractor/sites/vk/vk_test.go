package vk_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/vk"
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

func TestVKExtractCassette(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vk.json")
	data, _ := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions: []ytdlutest.Interaction{{
			Method:          http.MethodGet,
			URL:             "https://vk.com/video-12345_67890",
			StatusCode:      http.StatusOK,
			ResponseHeaders: map[string][]string{"Content-Type": {"text/html"}},
			ResponseBody:    `<script type="application/ld+json">{"@type":"VideoObject","name":"VK Clip","contentUrl":"https://vkvd.mycdn.me/hls/master.m3u8"}</script>`,
		}},
	})
	_ = os.WriteFile(path, data, 0o600)
	cassette, _ := ytdlutest.NewCassette(path, ytdlutest.Options{Mode: ytdlutest.ModeReplay})

	site := vk.New()
	match, ok := site.Match("https://vkvideo.ru/video-12345_67890")
	if !ok {
		t.Fatal("expected match")
	}
	item, err := site.Extract(context.Background(), extractor.Dependencies{Transport: cassetteTransport{roundTripper: cassette}}, match)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if item.Title != "VK Clip" || item.Formats[0].Protocol != media.ProtocolHLS {
		t.Fatalf("unexpected item: %+v", item)
	}
	cassette.AssertAllUsed(t)
}
