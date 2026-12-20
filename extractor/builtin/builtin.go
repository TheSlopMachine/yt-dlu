// Package builtin registers all built-in site extractors and the generic fallback.
package builtin

import (
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/generic"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/archiveorg"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/bandcamp"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/bilibili"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/bluesky"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/dailymotion"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/facebook"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/freesound"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/imgur"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/instagram"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/kick"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/loom"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/mixcloud"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/niconico"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/odysee"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/peertube"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/reddit"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/rumble"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/rutube"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/soundcloud"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/streamable"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/ted"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/tiktok"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/twitch"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/twitter"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/vimeo"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/vk"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/wikimedia"
	"github.com/TheSlopMachine/yt-dlu/extractor/youtube"
)

// RegisterAll registers YouTube, all built-in site extractors, and generic last.
func RegisterAll(registry *extractor.Registry) error {
	registrars := []func(*extractor.Registry) error{
		youtube.Register,
		archiveorg.Register,
		bandcamp.Register,
		bilibili.Register,
		bluesky.Register,
		dailymotion.Register,
		facebook.Register,
		freesound.Register,
		imgur.Register,
		instagram.Register,
		kick.Register,
		loom.Register,
		mixcloud.Register,
		niconico.Register,
		odysee.Register,
		peertube.Register,
		reddit.Register,
		rumble.Register,
		rutube.Register,
		soundcloud.Register,
		streamable.Register,
		ted.Register,
		tiktok.Register,
		twitch.Register,
		twitter.Register,
		vimeo.Register,
		vk.Register,
		wikimedia.Register,
		generic.Register,
	}
	for _, register := range registrars {
		if err := register(registry); err != nil {
			return err
		}
	}
	return nil
}
