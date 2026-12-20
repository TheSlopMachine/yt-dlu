// Package streamable extracts videos from Streamable via its public v1 API.
package streamable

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

const extractorName = "streamable"

var pathPattern = regexp.MustCompile(`^/(?:[es]/)?([A-Za-z0-9]+)`)

// Streamable implements the Streamable REST API extractor.
type Streamable struct{}

// New returns a stateless Streamable extractor.
func New() extractor.Extractor { return Streamable{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"streamable.com", "www.streamable.com"},
		Description: "Streamable short videos",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			Idempotent:     true,
		},
	}
}

// Register adds Streamable to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (Streamable) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (Streamable) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts streamable.com/<id>, /e/<id>, and /s/<id> URLs.
func (Streamable) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "streamable.com" && host != "www.streamable.com" {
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
		URL:       "https://streamable.com/" + id,
		RawURL:    rawURL,
	}, true
}

// Extract fetches https://api.streamable.com/videos/<id>.
func (Streamable) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	apiURL := "https://api.streamable.com/videos/" + url.PathEscape(target.ID)
	var payload map[string]any
	if err := extractor.FetchJSON(ctx, dependencies, extractorName, apiURL, &payload, nil); err != nil {
		return nil, err
	}

	var formats []media.Format
	var duration time.Duration
	if files, ok := jsonpath.Map(payload, "files"); ok {
		for key, raw := range files {
			streamURL, _ := jsonpath.String(raw, "url")
			if streamURL == "" {
				continue
			}
			if strings.HasPrefix(streamURL, "//") {
				streamURL = "https:" + streamURL
			}
			width, _ := jsonpath.Int64(raw, "width")
			height, _ := jsonpath.Int64(raw, "height")
			sizeBytes, _ := jsonpath.Int64(raw, "size")
			bitrate, _ := jsonpath.Int64(raw, "bitrate")
			if duration == 0 {
				if seconds, ok := jsonpath.Float64(raw, "duration"); ok && seconds > 0 {
					duration = time.Duration(seconds * float64(time.Second))
				}
			}
			formats = append(formats, media.Format{
				ID:         key,
				URL:        streamURL,
				Protocol:   media.ProtocolHTTPS,
				Container:  media.ContainerMP4,
				VideoCodec: media.Codec{Family: media.CodecH264},
				AudioCodec: media.Codec{Family: media.CodecAAC},
				Width:      int(width),
				Height:     int(height),
				Bitrate:    bitrate,
				SizeBytes:  sizeBytes,
			})
		}
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no playable Streamable files found")
	}
	title, _ := jsonpath.String(payload, "title")
	if title == "" {
		title = target.ID
	}
	thumb, _ := jsonpath.String(payload, "thumbnail_url")
	if strings.HasPrefix(thumb, "//") {
		thumb = "https:" + thumb
	}
	item := &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            target.ID,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         title,
		Duration:      duration,
		LiveStatus:    media.LiveNotLive,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		FetchedAt:     time.Now().UTC(),
	}
	if thumb != "" {
		item.Thumbnails = []media.Thumbnail{{URL: thumb}}
	}
	return item, nil
}
