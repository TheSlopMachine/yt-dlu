package archiveorg_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/archiveorg"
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

func TestArchiveOrgExtractCassette(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archiveorg.json")
	data, _ := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions: []ytdlutest.Interaction{{
			Method:          http.MethodGet,
			URL:             "https://archive.org/metadata/BigBuckBunny_124",
			StatusCode:      http.StatusOK,
			ResponseHeaders: map[string][]string{"Content-Type": {"application/json"}},
			ResponseBody: `{
				"server":"ia800100.us.archive.org",
				"dir":"/1/items/BigBuckBunny_124",
				"metadata":{"title":"Big Buck Bunny","description":"Open film","creator":["Blender Foundation"]},
				"files":[
					{"name":"bunny.mp4","size":"1048576","length":"596.4","width":"1280","height":"720"},
					{"name":"meta.xml","size":"512"}
				]
			}`,
		}},
	})
	_ = os.WriteFile(path, data, 0o600)
	cassette, err := ytdlutest.NewCassette(path, ytdlutest.Options{Mode: ytdlutest.ModeReplay})
	if err != nil {
		t.Fatalf("NewCassette: %v", err)
	}

	site := archiveorg.New()
	match, ok := site.Match("https://archive.org/details/BigBuckBunny_124")
	if !ok {
		t.Fatal("expected match")
	}
	item, err := site.Extract(context.Background(), extractor.Dependencies{
		Transport: cassetteTransport{roundTripper: cassette},
	}, match)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if item.Title != "Big Buck Bunny" || item.Uploader != "Blender Foundation" || len(item.Formats) != 1 {
		t.Fatalf("unexpected item: %+v", item)
	}
	if item.Formats[0].Height != 720 || item.Formats[0].URL != "https://ia800100.us.archive.org/1/items/BigBuckBunny_124/bunny.mp4" {
		t.Fatalf("unexpected format: %+v", item.Formats[0])
	}
	cassette.AssertAllUsed(t)
}
