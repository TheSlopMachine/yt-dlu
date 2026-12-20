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
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/kick"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/peertube"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/reddit"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/rumble"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/soundcloud"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/tiktok"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/twitch"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/twitter"
	"github.com/TheSlopMachine/yt-dlu/extractor/sites/vimeo"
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
		kick.Register,
		peertube.Register,
		reddit.Register,
		rumble.Register,
		soundcloud.Register,
		tiktok.Register,
		twitch.Register,
		twitter.Register,
		vimeo.Register,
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
