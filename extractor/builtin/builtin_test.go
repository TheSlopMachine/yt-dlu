package builtin_test

import (
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/builtin"
)

func TestRegisterAllAndRouting(t *testing.T) {
	registry := extractor.NewRegistry()
	if err := builtin.RegisterAll(registry); err != nil {
		t.Fatalf("RegisterAll() error: %v", err)
	}
	sites := registry.Sites()
	if len(sites) != 29 {
		t.Fatalf("expected 29 built-in extractors, got %d", len(sites))
	}

	cases := []struct {
		rawURL string
		want   string
	}{
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ", "youtube"},
		{"https://youtu.be/dQw4w9WgXcQ", "youtube"},
		{"https://archive.org/details/sample_item", "archiveorg"},
		{"https://artist.bandcamp.com/track/song", "bandcamp"},
		{"https://www.bilibili.com/video/BV1xx411c7mD", "bilibili"},
		{"https://bsky.app/profile/alice.bsky.social/post/3abc123", "bluesky"},
		{"https://dai.ly/x8abcde", "dailymotion"},
		{"https://www.facebook.com/watch/?v=123456", "facebook"},
		{"https://freesound.org/people/user/sounds/123456/", "freesound"},
		{"https://i.imgur.com/AbCdEfG.gifv", "imgur"},
		{"https://www.instagram.com/reel/Cabc123/", "instagram"},
		{"https://kick.com/demochan", "kick"},
		{"https://www.loom.com/share/ddcf1c1ad21f451ea7468b1e33917e4e", "loom"},
		{"https://www.mixcloud.com/dj/night-mix/", "mixcloud"},
		{"https://nico.ms/sm9", "niconico"},
		{"https://odysee.com/@channel:a/video:b", "odysee"},
		{"https://video.example.org/w/abc-123", "peertube"},
		{"https://www.reddit.com/r/videos/comments/abc123/demo/", "reddit"},
		{"https://rumble.com/embed/v1abc2/", "rumble"},
		{"https://rutube.ru/play/embed/a10e53b86e8f349080f718582ce4c661", "rutube"},
		{"https://soundcloud.com/artist/track", "soundcloud"},
		{"https://streamable.com/e/abc123", "streamable"},
		{"https://www.ted.com/talks/sample_talk", "ted"},
		{"https://www.tiktok.com/@creator/video/7123456789012345678", "tiktok"},
		{"https://www.twitch.tv/videos/987654", "twitch"},
		{"https://x.com/user/status/1234567890", "twitter"},
		{"https://vimeo.com/123456", "vimeo"},
		{"https://vkvideo.ru/video-12345_67890", "vk"},
		{"https://commons.wikimedia.org/wiki/File:Demo.webm", "wikimedia"},
		{"https://unknown.example.net/clip.mp4", "generic"},
	}

	for _, testCase := range cases {
		site, match, ok := registry.Match(testCase.rawURL)
		if !ok {
			t.Fatalf("expected match for %s", testCase.rawURL)
		}
		if site.Name() != testCase.want || match.Extractor != testCase.want {
			t.Errorf("Match(%s) = %s, want %s", testCase.rawURL, site.Name(), testCase.want)
		}
	}
}
