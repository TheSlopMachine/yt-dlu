package wikimedia_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/wikimedia"
	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/transport"
	"github.com/TheSlopMachine/yt-dlu/ytdlutest"
)

type cassetteTransport struct{ roundTripper http.RoundTripper }

func (client cassetteTransport) Do(request *http.Request) (*http.Response, error) {
	if request.Header.Get("User-Agent") == "" {
		return nil, http.ErrAbortHandler
	}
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

func TestWikimediaExtractCassette(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wikimedia.json")
	data, _ := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions: []ytdlutest.Interaction{{
			Method:          http.MethodGet,
			URL:             "https://commons.wikimedia.org/w/api.php?action=query&format=json&iiprop=url%7Cmime%7Csize%7Cdimensions%7Cuser%7Cextmetadata&prop=imageinfo&titles=File%3ASample.webm",
			StatusCode:      http.StatusOK,
			ResponseHeaders: map[string][]string{"Content-Type": {"application/json"}},
			ResponseBody: `{
				"query":{"pages":{"100":{
					"pageid":100,
					"title":"File:Sample.webm",
					"imageinfo":[{
						"url":"https://upload.wikimedia.org/wikipedia/commons/a/ab/Sample.webm",
						"mime":"video/webm",
						"size":2048,
						"width":640,
						"height":360,
						"duration":12.5,
						"user":"Uploader",
						"extmetadata":{"ImageDescription":{"value":"Public clip"}}
					}]
				}}}
			}`,
		}},
	})
	_ = os.WriteFile(path, data, 0o600)
	cassette, err := ytdlutest.NewCassette(path, ytdlutest.Options{Mode: ytdlutest.ModeReplay})
	if err != nil {
		t.Fatalf("NewCassette: %v", err)
	}

	site := wikimedia.New()
	match, ok := site.Match("https://commons.wikimedia.org/wiki/File:Sample.webm")
	if !ok {
		t.Fatal("expected match")
	}
	item, err := site.Extract(context.Background(), extractor.Dependencies{
		Transport: cassetteTransport{roundTripper: cassette},
	}, match)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if item.Title != "Sample.webm" || item.Formats[0].Container != media.ContainerWebM || item.Uploader != "Uploader" {
		t.Fatalf("unexpected item: %+v", item)
	}
	if len(item.Formats[0].Headers) == 0 || item.Formats[0].Headers[0].Name != "User-Agent" {
		t.Fatalf("expected User-Agent header on media format, got %+v", item.Formats[0].Headers)
	}
	cassette.AssertAllUsed(t)
}
