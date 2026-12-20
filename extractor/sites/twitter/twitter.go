// Package twitter extracts video and GIF media from X/Twitter status URLs via syndication JSON.
package twitter

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extract/jsonpath"
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const extractorName = "twitter"

var statusPattern = regexp.MustCompile(`^/(?:[^/]+|i/web)/status/(\d+)`)

// Twitter implements the X/Twitter status media extractor.
type Twitter struct{}

// New returns a stateless Twitter extractor.
func New() extractor.Extractor { return Twitter{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"x.com", "www.x.com", "twitter.com", "www.twitter.com", "mobile.twitter.com"},
		Description: "X / Twitter status videos and animated GIFs",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			SupportsAuth:   true,
			Idempotent:     true,
		},
	}
}

// Register adds Twitter to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (Twitter) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (Twitter) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts x.com and twitter.com status URLs.
func (Twitter) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	switch host {
	case "x.com", "www.x.com", "twitter.com", "www.twitter.com", "mobile.twitter.com":
	default:
		return extractor.Match{}, false
	}
	matches := statusPattern.FindStringSubmatch(parsed.Path)
	if len(matches) < 2 {
		return extractor.Match{}, false
	}
	id := matches[1]
	return extractor.Match{
		Extractor: extractorName,
		ID:        id,
		URL:       "https://x.com/i/web/status/" + id,
		RawURL:    rawURL,
	}, true
}

// Extract queries the public tweet syndication endpoint for mediaDetails variants.
func (Twitter) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	apiURL := "https://cdn.syndication.twimg.com/tweet-result?id=" + url.QueryEscape(target.ID) + "&token=0"
	var payload map[string]any
	if err := extractor.FetchJSON(ctx, dependencies, extractorName, apiURL, &payload, nil); err != nil {
		return nil, err
	}

	mediaDetails, _ := jsonpath.Slice(payload, "mediaDetails")
	var formats []media.Format
	var thumbnails []media.Thumbnail
	var duration time.Duration

	for _, entry := range mediaDetails {
		if thumb, ok := jsonpath.String(entry, "media_url_https"); ok && thumb != "" {
			thumbnails = append(thumbnails, media.Thumbnail{URL: thumb})
		}
		if durationMS, ok := jsonpath.Int64(entry, "video_info", "duration_millis"); ok && duration == 0 {
			duration = time.Duration(durationMS) * time.Millisecond
		}
		variants, _ := jsonpath.Slice(entry, "video_info", "variants")
		for index, variant := range variants {
			variantURL, _ := jsonpath.String(variant, "url")
			if variantURL == "" {
				continue
			}
			contentType, _ := jsonpath.String(variant, "content_type")
			bitrate, _ := jsonpath.Int64(variant, "bitrate")
			protocol := media.ProtocolHTTPS
			if strings.Contains(strings.ToLower(contentType), "mpegurl") || strings.Contains(variantURL, ".m3u8") {
				protocol = media.ProtocolHLS
			}
			formats = append(formats, media.Format{
				ID:         fmt.Sprintf("v-%d", index),
				URL:        variantURL,
				Protocol:   protocol,
				Container:  media.ContainerMP4,
				VideoCodec: media.Codec{Family: media.CodecH264},
				AudioCodec: media.Codec{Family: media.CodecAAC},
				Bitrate:    bitrate,
			})
		}
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no video media found in status")
	}

	text, _ := jsonpath.String(payload, "text")
	uploader, _ := jsonpath.String(payload, "user", "name")
	uploaderID, _ := jsonpath.String(payload, "user", "screen_name")

	return &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            target.ID,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         text,
		Uploader:      uploader,
		UploaderID:    uploaderID,
		Duration:      duration,
		LiveStatus:    media.LiveNotLive,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		Thumbnails:    thumbnails,
		FetchedAt:     time.Now().UTC(),
	}, nil
}
