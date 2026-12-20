package niconico_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/niconico"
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

func TestNiconicoExtractCassette(t *testing.T) {
	serverJSON := `{&quot;data&quot;:{&quot;response&quot;:{&quot;video&quot;:{&quot;title&quot;:&quot;Nico Demo&quot;,&quot;duration&quot;:120,&quot;thumbnail&quot;:{&quot;url&quot;:&quot;https://nicovideo.cdn.nimg.jp/t.jpg&quot;}},&quot;owner&quot;:{&quot;nickname&quot;:&quot;Author&quot;},&quot;media&quot;:{&quot;domand&quot;:{&quot;hlsUrl&quot;:&quot;https://delivery.domand.nicovideo.jp/hls/playlist.m3u8&quot;}}}}}`
	path := filepath.Join(t.TempDir(), "niconico.json")
	data, _ := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions: []ytdlutest.Interaction{{
			Method:          http.MethodGet,
			URL:             "https://www.nicovideo.jp/watch/sm9",
			StatusCode:      http.StatusOK,
			ResponseHeaders: map[string][]string{"Content-Type": {"text/html"}},
			ResponseBody:    `<meta name="server-response" content="` + serverJSON + `">`,
		}},
	})
	_ = os.WriteFile(path, data, 0o600)
	cassette, _ := ytdlutest.NewCassette(path, ytdlutest.Options{Mode: ytdlutest.ModeReplay})

	site := niconico.New()
	match, ok := site.Match("https://nico.ms/sm9")
	if !ok {
		t.Fatal("expected match")
	}
	item, err := site.Extract(context.Background(), extractor.Dependencies{Transport: cassetteTransport{roundTripper: cassette}}, match)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if item.Title != "Nico Demo" || item.Formats[0].Protocol != media.ProtocolHLS {
		t.Fatalf("unexpected item: %+v", item)
	}
	cassette.AssertAllUsed(t)
}
