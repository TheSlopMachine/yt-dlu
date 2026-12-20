// Package instagram extracts media from Instagram post/reel pages via metadata and embedded JSON.
package instagram

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extract/jsonpath"
	"github.com/TheSlopMachine/yt-dlu/extract/meta"
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const extractorName = "instagram"

var pathPattern = regexp.MustCompile(`^/(?:[^/]+/)?(?:p|tv|reels?)/([A-Za-z0-9_-]+)`)

// Instagram implements the Instagram post/reel extractor.
type Instagram struct{}

// New returns a stateless Instagram extractor.
func New() extractor.Extractor { return Instagram{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"instagram.com", "www.instagram.com"},
		Description: "Instagram posts, reels, and IGTV videos",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			SupportsAuth:   true,
			Idempotent:     true,
		},
	}
}

// Register adds Instagram to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (Instagram) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (Instagram) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts instagram.com /p/, /reel/, /reels/, and /tv/ URLs.
func (Instagram) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "instagram.com" && host != "www.instagram.com" {
		return extractor.Match{}, false
	}
	matches := pathPattern.FindStringSubmatch(parsed.Path)
	if len(matches) < 2 {
		return extractor.Match{}, false
	}
	id := matches[1]
	return extractor.Match{
		Extractor: extractorName,
		ID:        id,
		URL:       "https://www.instagram.com/p/" + id + "/",
		RawURL:    rawURL,
	}, true
}

// Extract parses JSON-LD, OpenGraph, and embedded video_url fields from the page.
func (Instagram) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	body, _, err := extractor.FetchBytes(ctx, dependencies, extractorName, target.URL, nil)
	if err != nil {
		return nil, err
	}
	extracted := meta.Extract(body, mustParseURL(target.URL))
	var formats []media.Format
	if videoURL := extracted.OpenGraph["og:video"]; videoURL != "" {
		formats = append(formats, media.Format{
			ID:         "og-mp4",
			URL:        videoURL,
			Protocol:   media.ProtocolHTTPS,
			Container:  media.ContainerMP4,
			VideoCodec: media.Codec{Family: media.CodecH264},
			AudioCodec: media.Codec{Family: media.CodecAAC},
		})
	}
	for _, object := range meta.JSONLDMedia(extracted.JSONLD) {
		if contentURL, ok := jsonpath.String(object, "contentUrl"); ok && contentURL != "" {
			formats = append(formats, media.Format{
				ID:         "jsonld-mp4",
				URL:        contentURL,
				Protocol:   media.ProtocolHTTPS,
				Container:  media.ContainerMP4,
				VideoCodec: media.Codec{Family: media.CodecH264},
				AudioCodec: media.Codec{Family: media.CodecAAC},
			})
		}
	}
	if len(formats) == 0 {
		return nil, &media.Error{
			Kind:      media.ErrAuthRequired,
			Extractor: extractorName,
			URL:       media.RedactURL(target.URL),
			Message:   "no public video URL found in Instagram page",
			Hint:      "Pass session cookies via --cookies if this post requires authentication.",
		}
	}
	title := extracted.Title
	if title == "" {
		title = target.ID
	}
	item := &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            target.ID,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         title,
		Description:   extracted.Description,
		Uploader:      extracted.Uploader,
		LiveStatus:    media.LiveNotLive,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		FetchedAt:     time.Now().UTC(),
	}
	if extracted.ThumbnailURL != "" {
		item.Thumbnails = []media.Thumbnail{{URL: extracted.ThumbnailURL}}
	}
	return item, nil
}

func mustParseURL(raw string) *url.URL {
	parsed, _ := url.Parse(raw)
	return parsed
}
