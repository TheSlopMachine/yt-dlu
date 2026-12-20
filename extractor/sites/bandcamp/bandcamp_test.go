package bandcamp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/bandcamp"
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

func TestBandcampExtractCassette(t *testing.T) {
	trackURL := "https://demoartist.bandcamp.com/track/sunrise"
	htmlBody := `<html><head>
		<meta property="og:title" content="Sunrise">
		<meta property="og:image" content="https://f4.bcbits.com/img/a123.jpg">
		<script data-tralbum='{&quot;id&quot;:99,&quot;artist&quot;:&quot;Demo Artist&quot;,&quot;trackinfo&quot;:[{&quot;track_id&quot;:777,&quot;title&quot;:&quot;Sunrise&quot;,&quot;duration&quot;:210.5,&quot;file&quot;:{&quot;mp3-128&quot;:&quot;https://t4.bcbits.com/stream/abc.mp3&quot;}}]}'></script>
	</head><body></body></html>`

	path := filepath.Join(t.TempDir(), "bandcamp.json")
	data, _ := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions: []ytdlutest.Interaction{{
			Method:          http.MethodGet,
			URL:             trackURL,
			StatusCode:      http.StatusOK,
			ResponseHeaders: map[string][]string{"Content-Type": {"text/html"}},
			ResponseBody:    htmlBody,
		}},
	})
	_ = os.WriteFile(path, data, 0o600)
	cassette, err := ytdlutest.NewCassette(path, ytdlutest.Options{Mode: ytdlutest.ModeReplay})
	if err != nil {
		t.Fatalf("NewCassette: %v", err)
	}

	site := bandcamp.New()
	match, ok := site.Match(trackURL)
	if !ok {
		t.Fatal("expected match")
	}
	item, err := site.Extract(context.Background(), extractor.Dependencies{
		Transport: cassetteTransport{roundTripper: cassette},
	}, match)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if item.ID != "777" || item.Uploader != "Demo Artist" || len(item.Formats) != 1 {
		t.Fatalf("unexpected item: %+v", item)
	}
	if item.Formats[0].AudioCodec.Family != media.CodecMP3 || item.Formats[0].Bitrate != 128000 {
		t.Fatalf("unexpected format: %+v", item.Formats[0])
	}
	cassette.AssertAllUsed(t)
}
