package soundcloud_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/soundcloud"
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

func TestSoundCloudTrackAndSet(t *testing.T) {
	trackURL := "https://soundcloud.com/artist/demo-track"
	trackHTML := `<script>window.__sc_hydration = [{"hydratable":"sound","data":{"id":42,"title":"Demo Track","duration":125000,"user":{"username":"Artist"},"artwork_url":"https://i1.sndcdn.com/art.jpg","media":{"transcodings":[{"url":"https://api-v2.soundcloud.com/media/hls","format":{"protocol":"hls"}}]}}}]</script>`

	path := filepath.Join(t.TempDir(), "track.json")
	data, _ := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions: []ytdlutest.Interaction{{
			Method:          http.MethodGet,
			URL:             trackURL,
			StatusCode:      http.StatusOK,
			ResponseHeaders: map[string][]string{"Content-Type": {"text/html"}},
			ResponseBody:    trackHTML,
		}},
	})
	_ = os.WriteFile(path, data, 0o600)
	cassette, _ := ytdlutest.NewCassette(path, ytdlutest.Options{Mode: ytdlutest.ModeReplay})

	site := soundcloud.New().(extractor.CollectionExtractor)
	match, ok := site.Match(trackURL)
	if !ok {
		t.Fatal("expected match")
	}
	item, err := site.Extract(context.Background(), extractor.Dependencies{Transport: cassetteTransport{roundTripper: cassette}}, match)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if item.ID != "42" || item.Formats[0].Protocol != media.ProtocolHLS {
		t.Fatalf("unexpected track: %+v", item)
	}

	setURL := "https://soundcloud.com/artist/sets/my-set"
	setHTML := `<script>window.__sc_hydration = [{"hydratable":"playlist","data":{"title":"My Set","user":{"username":"Artist"},"tracks":[{"id":1,"title":"One","permalink_url":"https://soundcloud.com/artist/one","duration":60000,"user":{"username":"Artist"},"media":{"transcodings":[{"url":"https://api-v2.soundcloud.com/1","format":{"protocol":"progressive"}}]}}]}}]</script>`
	setPath := filepath.Join(t.TempDir(), "set.json")
	setData, _ := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions: []ytdlutest.Interaction{{
			Method:          http.MethodGet,
			URL:             setURL,
			StatusCode:      http.StatusOK,
			ResponseHeaders: map[string][]string{"Content-Type": {"text/html"}},
			ResponseBody:    setHTML,
		}},
	})
	_ = os.WriteFile(setPath, setData, 0o600)
	setCassette, _ := ytdlutest.NewCassette(setPath, ytdlutest.Options{Mode: ytdlutest.ModeReplay})

	setMatch, ok := site.Match(setURL)
	if !ok || setMatch.Groups["kind"] != "set" {
		t.Fatal("expected set match")
	}
	collection, err := site.ExtractCollection(context.Background(), extractor.Dependencies{Transport: cassetteTransport{roundTripper: setCassette}}, setMatch)
	if err != nil {
		t.Fatalf("ExtractCollection: %v", err)
	}
	count := 0
	for _, iterErr := range collection.Items(context.Background()) {
		if iterErr != nil {
			t.Fatalf("iterator error: %v", iterErr)
		}
		count++
	}
	if count != 1 || collection.Title != "My Set" {
		t.Fatalf("unexpected collection: title=%q count=%d", collection.Title, count)
	}
}
