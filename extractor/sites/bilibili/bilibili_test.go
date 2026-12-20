package bilibili_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/bilibili"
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

func TestBilibiliExtractCassette(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bilibili.json")
	data, _ := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions: []ytdlutest.Interaction{
			{
				Method:          http.MethodGet,
				URL:             "https://api.bilibili.com/x/web-interface/view?bvid=BV1xx411c7mD",
				StatusCode:      http.StatusOK,
				ResponseHeaders: map[string][]string{"Content-Type": {"application/json"}},
				ResponseBody:    `{"code":0,"data":{"cid":1001,"title":"Bili Demo","desc":"Test","duration":60,"owner":{"name":"Author"},"pic":"https://i0.hdslb.com/pic.jpg"}}`,
			},
			{
				Method:          http.MethodGet,
				URL:             "https://api.bilibili.com/x/player/playurl?bvid=BV1xx411c7mD&cid=1001&fnval=16",
				StatusCode:      http.StatusOK,
				ResponseHeaders: map[string][]string{"Content-Type": {"application/json"}},
				ResponseBody:    `{"code":0,"data":{"dash":{"video":[{"id":80,"baseUrl":"https://upos.bilivideo.com/v.m4s","width":1920,"height":1080,"bandwidth":2000000}],"audio":[{"id":30280,"baseUrl":"https://upos.bilivideo.com/a.m4s","bandwidth":128000}]}}}`,
			},
		},
	})
	_ = os.WriteFile(path, data, 0o600)
	cassette, _ := ytdlutest.NewCassette(path, ytdlutest.Options{Mode: ytdlutest.ModeReplay})

	site := bilibili.New()
	match, ok := site.Match("https://www.bilibili.com/video/BV1xx411c7mD")
	if !ok {
		t.Fatal("expected match")
	}
	item, err := site.Extract(context.Background(), extractor.Dependencies{Transport: cassetteTransport{roundTripper: cassette}}, match)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if item.Title != "Bili Demo" || len(item.Formats) != 2 {
		t.Fatalf("unexpected item: %+v", item)
	}
	cassette.AssertAllUsed(t)
}
