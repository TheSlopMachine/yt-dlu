package twitch_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/twitch"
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

func writeCassette(t *testing.T, body string) *ytdlutest.RoundTripper {
	t.Helper()
	path := filepath.Join(t.TempDir(), "twitch.json")
	data, _ := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions: []ytdlutest.Interaction{{
			Method:          http.MethodPost,
			URL:             "https://gql.twitch.tv/gql",
			StatusCode:      http.StatusOK,
			ResponseHeaders: map[string][]string{"Content-Type": {"application/json"}},
			ResponseBody:    body,
		}},
	})
	_ = os.WriteFile(path, data, 0o600)
	replayer, err := ytdlutest.NewCassette(path, ytdlutest.Options{Mode: ytdlutest.ModeReplay})
	if err != nil {
		t.Fatalf("NewCassette: %v", err)
	}
	return replayer
}

func TestTwitchVODLiveAndClip(t *testing.T) {
	site := twitch.New()

	vodCassette := writeCassette(t, `{"data":{"video":{"title":"Past Broadcast","lengthSeconds":3600,"owner":{"displayName":"Streamer"}},"videoPlaybackAccessToken":{"value":"tok","signature":"sig"}}}`)
	vodMatch, ok := site.Match("https://www.twitch.tv/videos/987654")
	if !ok {
		t.Fatal("expected VOD match")
	}
	vod, err := site.Extract(context.Background(), extractor.Dependencies{Transport: cassetteTransport{roundTripper: vodCassette}}, vodMatch)
	if err != nil {
		t.Fatalf("Extract VOD: %v", err)
	}
	if vod.Formats[0].Protocol != media.ProtocolHLS || vod.Title != "Past Broadcast" {
		t.Fatalf("unexpected VOD: %+v", vod)
	}

	liveCassette := writeCassette(t, `{"data":{"user":{"displayName":"Streamer","stream":{"title":"Live Now"}},"streamPlaybackAccessToken":{"value":"tok","signature":"sig"}}}`)
	liveMatch, ok := site.Match("https://www.twitch.tv/streamer")
	if !ok {
		t.Fatal("expected live match")
	}
	live, err := site.Extract(context.Background(), extractor.Dependencies{Transport: cassetteTransport{roundTripper: liveCassette}}, liveMatch)
	if err != nil {
		t.Fatalf("Extract live: %v", err)
	}
	if live.LiveStatus != media.LiveActive {
		t.Fatalf("expected LiveActive, got %s", live.LiveStatus)
	}

	clipCassette := writeCassette(t, `{"data":{"clip":{"title":"Great Clip","durationSeconds":30,"broadcaster":{"displayName":"Streamer"},"videoQualities":[{"quality":"1080","sourceURL":"https://clips.twitch.tv/source.mp4"}]}}}`)
	clipMatch, ok := site.Match("https://clips.twitch.tv/AwesomeClipSlug")
	if !ok {
		t.Fatal("expected clip match")
	}
	clip, err := site.Extract(context.Background(), extractor.Dependencies{Transport: cassetteTransport{roundTripper: clipCassette}}, clipMatch)
	if err != nil {
		t.Fatalf("Extract clip: %v", err)
	}
	if clip.Formats[0].Container != media.ContainerMP4 {
		t.Fatalf("unexpected clip: %+v", clip)
	}
}
