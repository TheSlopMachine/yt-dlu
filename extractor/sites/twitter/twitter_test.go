package twitter_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/twitter"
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

func TestTwitterExtractCassette(t *testing.T) {
	path := filepath.Join(t.TempDir(), "twitter.json")
	data, _ := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions: []ytdlutest.Interaction{{
			Method:          http.MethodGet,
			URL:             "https://cdn.syndication.twimg.com/tweet-result?id=1234567890&token=REDACTED",
			StatusCode:      http.StatusOK,
			ResponseHeaders: map[string][]string{"Content-Type": {"application/json"}},
			ResponseBody: `{
				"text":"Demo status video",
				"user":{"name":"Demo User","screen_name":"demouser"},
				"mediaDetails":[{
					"media_url_https":"https://pbs.twimg.com/media/thumb.jpg",
					"video_info":{
						"duration_millis":15000,
						"variants":[
							{"content_type":"application/x-mpegURL","url":"https://video.twimg.com/ext_tw_video/pl.m3u8"},
							{"content_type":"video/mp4","bitrate":2176000,"url":"https://video.twimg.com/ext_tw_video/720.mp4"}
						]
					}
				}]
			}`,
		}},
	})
	_ = os.WriteFile(path, data, 0o600)
	cassette, _ := ytdlutest.NewCassette(path, ytdlutest.Options{Mode: ytdlutest.ModeReplay})

	site := twitter.New()
	match, ok := site.Match("https://x.com/demouser/status/1234567890")
	if !ok {
		t.Fatal("expected match")
	}
	item, err := site.Extract(context.Background(), extractor.Dependencies{Transport: cassetteTransport{roundTripper: cassette}}, match)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if item.Title != "Demo status video" || len(item.Formats) != 2 || item.UploaderID != "demouser" {
		t.Fatalf("unexpected item: %+v", item)
	}
	cassette.AssertAllUsed(t)
}
