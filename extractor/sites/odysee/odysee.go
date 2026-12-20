// Package odysee extracts videos from Odysee using page JSON-LD VideoObject metadata.
package odysee

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extract/jsonpath"
	"github.com/TheSlopMachine/yt-dlu/extract/meta"
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const extractorName = "odysee"

// Odysee implements the Odysee video extractor.
type Odysee struct{}

// New returns a stateless Odysee extractor.
func New() extractor.Extractor { return Odysee{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"odysee.com", "www.odysee.com"},
		Description: "Odysee videos (JSON-LD and HLS/MP4)",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			Idempotent:     true,
		},
	}
}

// Register adds Odysee to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (Odysee) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (Odysee) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts odysee.com/@channel/video claim URLs.
func (Odysee) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "odysee.com" && host != "www.odysee.com" {
		return extractor.Match{}, false
	}
	trimmed := strings.Trim(parsed.Path, "/")
	if !strings.Contains(trimmed, "/") && !strings.Contains(trimmed, ":") {
		return extractor.Match{}, false
	}
	return extractor.Match{
		Extractor: extractorName,
		ID:        trimmed,
		URL:       parsed.String(),
		RawURL:    rawURL,
	}, true
}

// Extract reads JSON-LD VideoObject / OpenGraph streams from the Odysee claim page.
func (Odysee) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	body, _, err := extractor.FetchBytes(ctx, dependencies, extractorName, target.URL, nil)
	if err != nil {
		return nil, err
	}
	pageURL, _ := url.Parse(target.URL)
	extracted := meta.Extract(body, pageURL)

	var formats []media.Format
	for _, object := range meta.JSONLDMedia(extracted.JSONLD) {
		if contentURL, ok := jsonpath.String(object, "contentUrl"); ok && contentURL != "" {
			protocol := media.ProtocolHTTPS
			if strings.Contains(contentURL, ".m3u8") {
				protocol = media.ProtocolHLS
			}
			formats = append(formats, media.Format{
				ID:        "odysee-main",
				URL:       contentURL,
				Protocol:  protocol,
				Container: media.ContainerMP4,
			})
		}
	}
	if len(formats) == 0 && extracted.OpenGraph["og:video"] != "" {
		formats = append(formats, media.Format{
			ID:        "og",
			URL:       extracted.OpenGraph["og:video"],
			Protocol:  media.ProtocolHTTPS,
			Container: media.ContainerMP4,
		})
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no playable stream found on Odysee page")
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
