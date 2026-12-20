// Package imgur extracts videos and animated MP4 posts from Imgur via its public v1 API.
package imgur

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extract/jsonpath"
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const (
	extractorName = "imgur"
	publicClient  = "546c25a59c58ad7"
)

var (
	galleryPattern = regexp.MustCompile(`^/(?:gallery|a)/(?:[^/?#]+-)?([A-Za-z0-9]+)`)
	directPattern  = regexp.MustCompile(`^/(?:[^/?#]+-)?([A-Za-z0-9]+)`)
)

// Imgur implements the Imgur v1 public post API extractor.
type Imgur struct{}

// New returns a stateless Imgur extractor.
func New() extractor.Extractor { return Imgur{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"imgur.com", "www.imgur.com", "i.imgur.com"},
		Description: "Imgur videos and animated posts",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			Idempotent:     true,
		},
	}
}

// Register adds Imgur to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (Imgur) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (Imgur) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts imgur.com/<id>, /gallery/<id>, /a/<id>, and i.imgur.com/<id>.gifv URLs.
func (Imgur) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "imgur.com" && host != "www.imgur.com" && host != "i.imgur.com" {
		return extractor.Match{}, false
	}
	if matches := galleryPattern.FindStringSubmatch(parsed.Path); len(matches) >= 2 {
		return extractor.Match{
			Extractor: extractorName,
			ID:        matches[1],
			URL:       "https://imgur.com/a/" + matches[1],
			RawURL:    rawURL,
			Groups:    map[string]string{"endpoint": "albums"},
		}, true
	}
	cleanPath := strings.TrimSuffix(parsed.Path, ".gifv")
	if matches := directPattern.FindStringSubmatch(cleanPath); len(matches) >= 2 {
		return extractor.Match{
			Extractor: extractorName,
			ID:        matches[1],
			URL:       "https://imgur.com/" + matches[1],
			RawURL:    rawURL,
			Groups:    map[string]string{"endpoint": "media"},
		}, true
	}
	return extractor.Match{}, false
}

// Extract queries api.imgur.com/post/v1/<endpoint>/<id> for MP4 media items.
func (Imgur) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	endpoint := target.Groups["endpoint"]
	if endpoint == "" {
		endpoint = "media"
	}
	apiURL := "https://api.imgur.com/post/v1/" + endpoint + "/" + url.PathEscape(target.ID) + "?client_id=" + publicClient + "&include=media"
	var payload map[string]any
	if err := extractor.FetchJSON(ctx, dependencies, extractorName, apiURL, &payload, nil); err != nil {
		return nil, err
	}

	var formats []media.Format
	if mediaItems, ok := jsonpath.Slice(payload, "media"); ok {
		for _, entry := range mediaItems {
			streamURL, _ := jsonpath.String(entry, "url")
			mimeType, _ := jsonpath.String(entry, "mime_type")
			if streamURL == "" || !strings.HasPrefix(strings.ToLower(mimeType), "video/") {
				continue
			}
			width, _ := jsonpath.Int64(entry, "width")
			height, _ := jsonpath.Int64(entry, "height")
			sizeBytes, _ := jsonpath.Int64(entry, "size")
			formats = append(formats, media.Format{
				ID:         "mp4",
				URL:        streamURL,
				Protocol:   media.ProtocolHTTPS,
				Container:  media.ContainerMP4,
				VideoCodec: media.Codec{Family: media.CodecH264},
				Width:      int(width),
				Height:     int(height),
				SizeBytes:  sizeBytes,
			})
		}
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no video media found in Imgur post")
	}
	title, _ := jsonpath.String(payload, "title")
	if title == "" {
		title = target.ID
	}
	description, _ := jsonpath.String(payload, "description")
	return &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            target.ID,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         title,
		Description:   description,
		LiveStatus:    media.LiveNotLive,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		FetchedAt:     time.Now().UTC(),
	}, nil
}
