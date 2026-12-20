package youtube_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/challenge"
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/youtube"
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

func writeCassette(t *testing.T, interactions ...ytdlutest.Interaction) *ytdlutest.RoundTripper {
	t.Helper()
	path := filepath.Join(t.TempDir(), "youtube.json")
	encoded, _ := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions:  interactions,
	})
	_ = os.WriteFile(path, encoded, 0o600)
	replayer, err := ytdlutest.NewCassette(path, ytdlutest.Options{Mode: ytdlutest.ModeReplay})
	if err != nil {
		t.Fatalf("NewCassette: %v", err)
	}
	return replayer
}

type stubSolver struct{}

func (stubSolver) Name() string { return "stub" }
func (stubSolver) Capabilities() challenge.SolverCapabilities {
	return challenge.SolverCapabilities{Kinds: []challenge.ChallengeKind{challenge.KindSignature, challenge.KindThrottleN}, Sandboxed: true}
}
func (stubSolver) Supports(kind challenge.ChallengeKind) bool { return true }
func (stubSolver) Available() bool                            { return true }
func (stubSolver) Close() error                               { return nil }
func (stubSolver) Solve(ctx context.Context, requests []challenge.ChallengeRequest) ([]challenge.ChallengeResult, error) {
	results := make([]challenge.ChallengeResult, len(requests))
	for index, request := range requests {
		outputs := make(map[string]string, len(request.Inputs))
		for _, input := range request.Inputs {
			outputs[input] = "solved_" + input
		}
		results[index] = challenge.ChallengeResult{
			Kind:    request.Kind,
			Outputs: outputs,
			Backend: "stub",
		}
	}
	return results, nil
}

type stubTokenProvider struct{}

func (stubTokenProvider) Name() string    { return "stub-pot" }
func (stubTokenProvider) Available() bool { return true }
func (stubTokenProvider) Close() error    { return nil }
func (stubTokenProvider) FetchToken(ctx context.Context, request challenge.TokenRequest) (challenge.TokenResult, error) {
	return challenge.TokenResult{Token: "pot-token-xyz", Provider: "stub-pot"}, nil
}

func TestYouTubeMatchURLs(t *testing.T) {
	site := youtube.New()
	cases := []struct {
		rawURL string
		wantID string
		kind   string
	}{
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ", "dQw4w9WgXcQ", "video"},
		{"https://youtu.be/dQw4w9WgXcQ", "dQw4w9WgXcQ", "video"},
		{"https://www.youtube.com/shorts/abcDEF12345", "abcDEF12345", "short"},
		{"https://www.youtube.com/embed/dQw4w9WgXcQ", "dQw4w9WgXcQ", "video"},
		{"https://www.youtube.com/live/dQw4w9WgXcQ", "dQw4w9WgXcQ", "video"},
		{"https://www.youtube.com/playlist?list=PL123456", "PL123456", "playlist"},
		{"https://www.youtube.com/@OpenChannel", "@OpenChannel", "channel"},
	}
	for _, testCase := range cases {
		match, ok := site.Match(testCase.rawURL)
		if !ok || match.ID != testCase.wantID || match.Groups["kind"] != testCase.kind {
			t.Errorf("Match(%s) = (%+v, %v), want id=%s kind=%s", testCase.rawURL, match, ok, testCase.wantID, testCase.kind)
		}
	}
}

func TestYouTubeExtractWithChallengesCaptionsChaptersAndPOT(t *testing.T) {
	watchURL := "https://www.youtube.com/watch?v=dQw4w9WgXcQ"
	htmlBody := `<html><head><script src="/s/player/abc12345/player_ias.vflset/en_US/base.js"></script></head><body>
	<script>var ytInitialPlayerResponse = {
		"playabilityStatus":{"status":"OK"},
		"videoDetails":{
			"videoId":"dQw4w9WgXcQ",
			"title":"Reference Video",
			"shortDescription":"Full demo",
			"author":"Test Channel",
			"channelId":"UC123",
			"lengthSeconds":"180",
			"thumbnail":{"thumbnails":[{"url":"https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg","width":480,"height":360}]}
		},
		"streamingData":{
			"formats":[{"itag":18,"url":"https://rr1.googlevideo.com/videoplayback?n=rawN","mimeType":"video/mp4; codecs=\"avc1.42001E, mp4a.40.2\"","width":640,"height":360,"bitrate":500000}],
			"adaptiveFormats":[{"itag":137,"signatureCipher":"s=rawS&sp=sig&url=https%3A%2F%2Frr1.googlevideo.com%2Fvideoplayback%3Fmime%3Dvideo%252Fmp4%26n%3DrawN","mimeType":"video/mp4; codecs=\"avc1.640028\"","width":1920,"height":1080,"bitrate":4000000}]
		},
		"captions":{"playerCaptionsTracklistRenderer":{"captionTracks":[{"languageCode":"en","baseUrl":"https://www.youtube.com/api/timedtext?v=dQw4w9WgXcQ","name":{"simpleText":"English"}}]}}
	};</script>
	<script>var ytInitialData = {
		"playerOverlays":{"playerOverlayRenderer":{"decoratedPlayerBarRenderer":{"decoratedPlayerBarRenderer":{"playerBar":{"multiMarkersPlayerBarRenderer":{"markersMap":[{"value":{"chapters":[{"chapterRenderer":{"title":{"simpleText":"Intro"},"timeRangeStartMillis":0}},{"chapterRenderer":{"title":{"simpleText":"Main"},"timeRangeStartMillis":30000}}]}}]}}}}}}
	};</script>
	</body></html>`

	cassette := writeCassette(t, ytdlutest.Interaction{
		Method:          http.MethodGet,
		URL:             watchURL,
		StatusCode:      http.StatusOK,
		ResponseHeaders: map[string][]string{"Content-Type": {"text/html"}},
		ResponseBody:    htmlBody,
	})

	planCache := challenge.NewPlanCache(challenge.CacheOptions{})
	site := youtube.NewWithOptions(youtube.Options{
		Solver:    stubSolver{},
		Tokens:    stubTokenProvider{},
		PlanCache: planCache,
	})
	match, _ := site.Match(watchURL)
	item, err := site.Extract(context.Background(), extractor.Dependencies{
		Transport: cassetteTransport{roundTripper: cassette},
	}, match)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if item.Title != "Reference Video" || len(item.Formats) != 2 || len(item.Subtitles) != 1 || len(item.Chapters) != 2 {
		t.Fatalf("unexpected item: title=%q formats=%d subs=%d chapters=%d", item.Title, len(item.Formats), len(item.Subtitles), len(item.Chapters))
	}
	adaptiveURL := item.Formats[1].URL
	if !strings.Contains(adaptiveURL, "sig=solved_rawS") || !strings.Contains(adaptiveURL, "n=solved_rawN") || !strings.Contains(adaptiveURL, "pot=pot-token-xyz") {
		t.Fatalf("expected solved sig, n, and pot token in URL, got %s", adaptiveURL)
	}
	site.InvalidatePlayer("abc12345")
	cassette.AssertAllUsed(t)
}

func TestYouTubePlaylistCollection(t *testing.T) {
	playlistURL := "https://www.youtube.com/playlist?list=PL123456"
	htmlBody := `<script>var ytInitialData = {
		"metadata":{"playlistMetadataRenderer":{"title":"Demo Playlist"}},
		"contents":{"twoColumnBrowseResultsRenderer":{"tabs":[{"tabRenderer":{"content":{"sectionListRenderer":{"contents":[{"itemSectionRenderer":{"contents":[{"playlistVideoListRenderer":{"contents":[
			{"playlistVideoRenderer":{"videoId":"vid00000001","title":{"runs":[{"text":"First"}]},"lengthSeconds":"60"}},
			{"playlistVideoRenderer":{"videoId":"vid00000002","title":{"runs":[{"text":"Second"}]},"lengthSeconds":"90"}}
		]}}]}}]}}}}]}}
	};</script>`

	cassette := writeCassette(t, ytdlutest.Interaction{
		Method:          http.MethodGet,
		URL:             playlistURL,
		StatusCode:      http.StatusOK,
		ResponseHeaders: map[string][]string{"Content-Type": {"text/html"}},
		ResponseBody:    htmlBody,
	})

	site := youtube.New().(*youtube.YouTube)
	match, _ := site.Match(playlistURL)
	collection, err := site.ExtractCollection(context.Background(), extractor.Dependencies{
		Transport: cassetteTransport{roundTripper: cassette},
	}, match)
	if err != nil {
		t.Fatalf("ExtractCollection: %v", err)
	}
	var titles []string
	for entry, iterErr := range collection.Items(context.Background()) {
		if iterErr != nil {
			t.Fatalf("iterator error: %v", iterErr)
		}
		titles = append(titles, entry.Title)
		break // verify early exit works cleanly
	}
	if len(titles) != 1 || titles[0] != "First" {
		t.Fatalf("unexpected early-stopped items: %v", titles)
	}
}

func TestYouTubeInnerTubeFallback(t *testing.T) {
	watchURL := "https://www.youtube.com/watch?v=aqz-KE-bpKQ"
	cassette := writeCassette(t,
		ytdlutest.Interaction{
			Method:          http.MethodGet,
			URL:             watchURL,
			StatusCode:      http.StatusOK,
			ResponseHeaders: map[string][]string{"Content-Type": {"text/html"}},
			ResponseBody:    `<script>var ytInitialPlayerResponse = {"playabilityStatus":{"status":"OK"},"videoDetails":{"videoId":"aqz-KE-bpKQ","title":"Big Buck Bunny","author":"Blender","lengthSeconds":"635"}};</script>`,
		},
		ytdlutest.Interaction{
			Method:          http.MethodPost,
			URL:             "https://www.youtube.com/youtubei/v1/player?prettyPrint=false",
			StatusCode:      http.StatusOK,
			ResponseHeaders: map[string][]string{"Content-Type": {"application/json"}},
			ResponseBody:    `{"playabilityStatus":{"status":"OK"},"streamingData":{"adaptiveFormats":[{"itag":137,"url":"https://rr1.googlevideo.com/videoplayback?mime=video%2Fmp4","mimeType":"video/mp4; codecs=\"avc1.640028\"","width":1920,"height":1080,"bitrate":3500000}]}}`,
		},
	)

	site := youtube.New()
	match, _ := site.Match(watchURL)
	item, err := site.Extract(context.Background(), extractor.Dependencies{
		Transport: cassetteTransport{roundTripper: cassette},
	}, match)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if item.Title != "Big Buck Bunny" || len(item.Formats) != 1 || item.Formats[0].Height != 1080 {
		t.Fatalf("unexpected fallback item: %+v", item)
	}
	if len(item.Formats[0].Headers) == 0 || item.Formats[0].Headers[0].Name != "User-Agent" {
		t.Fatalf("expected client User-Agent header on fallback format, got %+v", item.Formats[0].Headers)
	}
	cassette.AssertAllUsed(t)
}

func TestYouTubeFailClosedStates(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		wantKind error
	}{
		{
			name:     "login required",
			body:     `<script>var ytInitialPlayerResponse = {"playabilityStatus":{"status":"LOGIN_REQUIRED","reason":"Sign in to confirm you are not a bot"}};</script>`,
			wantKind: media.ErrAuthRequired,
		},
		{
			name:     "geo blocked",
			body:     `<script>var ytInitialPlayerResponse = {"playabilityStatus":{"status":"UNPLAYABLE","reason":"The uploader has not made this video available in your country"}};</script>`,
			wantKind: media.ErrGeoBlocked,
		},
		{
			name:     "drm only",
			body:     `<script>var ytInitialPlayerResponse = {"playabilityStatus":{"status":"OK"},"streamingData":{"adaptiveFormats":[{"itag":137,"url":"https://rr1.googlevideo.com/v","mimeType":"video/mp4","drmFamilies":["WIDEVINE"]}]}};</script>`,
			wantKind: media.ErrDRMProtected,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			watchURL := "https://www.youtube.com/watch?v=dQw4w9WgXcQ"
			cassette := writeCassette(t, ytdlutest.Interaction{
				Method:          http.MethodGet,
				URL:             watchURL,
				StatusCode:      http.StatusOK,
				ResponseHeaders: map[string][]string{"Content-Type": {"text/html"}},
				ResponseBody:    testCase.body,
			})
			site := youtube.New()
			match, _ := site.Match(watchURL)
			_, err := site.Extract(context.Background(), extractor.Dependencies{
				Transport: cassetteTransport{roundTripper: cassette},
			}, match)
			if !errors.Is(err, testCase.wantKind) {
				t.Fatalf("got error %v, want %v", err, testCase.wantKind)
			}
		})
	}
}
