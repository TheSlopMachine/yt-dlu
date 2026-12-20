// Package facebook extracts public Facebook videos from page metadata and embed endpoints.
package facebook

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

const extractorName = "facebook"

var (
	videoPathPattern = regexp.MustCompile(`^/(?:[^/]+/)?(?:videos|reel)/(\d+)`)
	watchPattern     = regexp.MustCompile(`^/(?:watch/?|video\.php)`)
)

// Facebook implements the Facebook video extractor.
type Facebook struct{}

// New returns a stateless Facebook extractor.
func New() extractor.Extractor { return Facebook{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"facebook.com", "*.facebook.com", "fb.watch"},
		Description: "Facebook public videos and reels",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			SupportsAuth:   true,
			Idempotent:     true,
		},
	}
}

// Register adds Facebook to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (Facebook) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (Facebook) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts facebook.com watch, videos, reel, and fb.watch URLs.
func (Facebook) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "fb.watch" {
		id := strings.Trim(parsed.Path, "/")
		if id != "" {
			return extractor.Match{Extractor: extractorName, ID: id, URL: parsed.String(), RawURL: rawURL}, true
		}
		return extractor.Match{}, false
	}
	if host != "facebook.com" && !strings.HasSuffix(host, ".facebook.com") {
		return extractor.Match{}, false
	}
	if matches := videoPathPattern.FindStringSubmatch(parsed.Path); len(matches) >= 2 {
		return extractor.Match{
			Extractor: extractorName,
			ID:        matches[1],
			URL:       "https://www.facebook.com/watch/?v=" + matches[1],
			RawURL:    rawURL,
		}, true
	}
	if watchPattern.MatchString(parsed.Path) {
		if id := parsed.Query().Get("v"); id != "" {
			return extractor.Match{
				Extractor: extractorName,
				ID:        id,
				URL:       "https://www.facebook.com/watch/?v=" + id,
				RawURL:    rawURL,
			}, true
		}
	}
	return extractor.Match{}, false
}

// Extract reads OpenGraph and JSON-LD VideoObject metadata from the Facebook watch page.
func (Facebook) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	body, _, err := extractor.FetchBytes(ctx, dependencies, extractorName, target.URL, nil)
	if err != nil {
		return nil, err
	}
	pageURL, _ := url.Parse(target.URL)
	extracted := meta.Extract(body, pageURL)

	var formats []media.Format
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
	if len(formats) == 0 && extracted.OpenGraph["og:video"] != "" {
		formats = append(formats, media.Format{
			ID:         "og-mp4",
			URL:        extracted.OpenGraph["og:video"],
			Protocol:   media.ProtocolHTTPS,
			Container:  media.ContainerMP4,
			VideoCodec: media.Codec{Family: media.CodecH264},
			AudioCodec: media.Codec{Family: media.CodecAAC},
		})
	}
	if len(formats) == 0 {
		return nil, &media.Error{
			Kind:      media.ErrAuthRequired,
			Extractor: extractorName,
			URL:       media.RedactURL(target.URL),
			Message:   "no public playable video found on Facebook page",
			Hint:      "Pass session cookies via --cookies if this video requires login.",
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
