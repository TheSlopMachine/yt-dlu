package kick_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/kick"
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

func TestKickLiveAndClip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kick.json")
	data, _ := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions: []ytdlutest.Interaction{
			{
				Method:          http.MethodGet,
				URL:             "https://kick.com/api/v2/channels/demochan",
				StatusCode:      http.StatusOK,
				ResponseHeaders: map[string][]string{"Content-Type": {"application/json"}},
				ResponseBody:    `{"playback_url":"https://fa723fc1b171.us-west-2.playback.live-video.net/api/video/v1/live.m3u8","livestream":{"session_title":"Live Session"},"user":{"username":"DemoChan"}}`,
			},
			{
				Method:          http.MethodGet,
				URL:             "https://kick.com/api/v2/clips/clip_ABC123",
				StatusCode:      http.StatusOK,
				ResponseHeaders: map[string][]string{"Content-Type": {"application/json"}},
				ResponseBody:    `{"clip":{"title":"Clip Title","clip_url":"https://clips.kick.com/clip.m3u8","duration":19.5,"channel":{"username":"DemoChan"}}}`,
			},
		},
	})
	_ = os.WriteFile(path, data, 0o600)
	cassette, _ := ytdlutest.NewCassette(path, ytdlutest.Options{Mode: ytdlutest.ModeReplay})

	site := kick.New()
	liveMatch, ok := site.Match("https://kick.com/demochan")
	if !ok {
		t.Fatal("expected live match")
	}
	live, err := site.Extract(context.Background(), extractor.Dependencies{Transport: cassetteTransport{roundTripper: cassette}}, liveMatch)
	if err != nil {
		t.Fatalf("Extract live: %v", err)
	}
	if live.LiveStatus != media.LiveActive || live.Formats[0].Protocol != media.ProtocolHLS {
		t.Fatalf("unexpected live item: %+v", live)
	}

	clipMatch, ok := site.Match("https://kick.com/demochan/clips/clip_ABC123")
	if !ok {
		t.Fatal("expected clip match")
	}
	clip, err := site.Extract(context.Background(), extractor.Dependencies{Transport: cassetteTransport{roundTripper: cassette}}, clipMatch)
	if err != nil {
		t.Fatalf("Extract clip: %v", err)
	}
	if clip.Title != "Clip Title" || clip.Formats[0].Protocol != media.ProtocolHLS {
		t.Fatalf("unexpected clip item: %+v", clip)
	}
	cassette.AssertAllUsed(t)
}
