// Package loom extracts Loom screen recordings from share and embed pages.
package loom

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

const extractorName = "loom"

var pathPattern = regexp.MustCompile(`^/(?:share|embed)/([0-9a-f]{32})`)

// Loom implements the Loom share/embed video extractor.
type Loom struct{}

// New returns a stateless Loom extractor.
func New() extractor.Extractor { return Loom{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"loom.com", "www.loom.com"},
		Description: "Loom screen recordings and embeds",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			Idempotent:     true,
		},
	}
}

// Register adds Loom to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (Loom) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (Loom) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts loom.com/share/<32-hex> and loom.com/embed/<32-hex> URLs.
func (Loom) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "loom.com" && host != "www.loom.com" {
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
		URL:       "https://www.loom.com/share/" + id,
		RawURL:    rawURL,
	}, true
}

// Extract queries Loom's transcoded-url endpoint and falls back to page metadata.
func (Loom) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	apiURL := "https://www.loom.com/api/campaigns/sessions/" + url.PathEscape(target.ID) + "/transcoded-url"
	var payload map[string]any
	if err := extractor.FetchJSON(ctx, dependencies, extractorName, apiURL, &payload, nil); err == nil {
		if streamURL, ok := jsonpath.String(payload, "url"); ok && streamURL != "" {
			return &media.Media{
				SchemaVersion: media.SchemaVersion,
				ID:            target.ID,
				Extractor:     extractorName,
				WebURL:        target.URL,
				OriginalURL:   target.RawURL,
				Title:         target.ID,
				LiveStatus:    media.LiveNotLive,
				Availability:  media.AvailabilityPublic,
				Formats: []media.Format{{
					ID:         "transcoded",
					URL:        streamURL,
					Protocol:   media.ProtocolHTTPS,
					Container:  media.ContainerMP4,
					VideoCodec: media.Codec{Family: media.CodecH264},
					AudioCodec: media.Codec{Family: media.CodecAAC},
				}},
				FetchedAt: time.Now().UTC(),
			}, nil
		}
	}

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
				ID:        "jsonld",
				URL:       contentURL,
				Protocol:  media.ProtocolHTTPS,
				Container: media.ContainerMP4,
			})
		}
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no playable Loom stream found")
	}
	title := extracted.Title
	if title == "" {
		title = target.ID
	}
	return &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            target.ID,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         title,
		Description:   extracted.Description,
		LiveStatus:    media.LiveNotLive,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		FetchedAt:     time.Now().UTC(),
	}, nil
}
