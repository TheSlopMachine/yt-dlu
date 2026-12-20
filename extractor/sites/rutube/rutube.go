// Package rutube extracts videos and live streams from Rutube via the play options JSON API.
package rutube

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

const extractorName = "rutube"

var pathPattern = regexp.MustCompile(`^/(?:(?:live/)?video(?:/private)?|(?:play/)?embed)/([0-9a-f]{32})`)

// Rutube implements the Rutube API extractor.
type Rutube struct{}

// New returns a stateless Rutube extractor.
func New() extractor.Extractor { return Rutube{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"rutube.ru", "www.rutube.ru"},
		Description: "Rutube videos and live streams (HLS)",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			SupportsLive:   true,
			Idempotent:     true,
		},
	}
}

// Register adds Rutube to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (Rutube) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (Rutube) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts rutube.ru video, live, and embed URLs with 32-hex IDs.
func (Rutube) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "rutube.ru" && host != "www.rutube.ru" {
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
		URL:       "https://rutube.ru/video/" + id + "/",
		RawURL:    rawURL,
	}, true
}

// Extract queries https://rutube.ru/api/play/options/<id>/?format=json.
func (Rutube) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	apiURL := "https://rutube.ru/api/play/options/" + url.PathEscape(target.ID) + "/?format=json"
	var payload map[string]any
	if err := extractor.FetchJSON(ctx, dependencies, extractorName, apiURL, &payload, nil); err != nil {
		return nil, err
	}
	var formats []media.Format
	if m3u8URL, ok := jsonpath.String(payload, "video_balancer", "m3u8"); ok && m3u8URL != "" {
		formats = append(formats, media.Format{
			ID:        "hls",
			URL:       m3u8URL,
			Protocol:  media.ProtocolHLS,
			Container: media.ContainerMP4,
		})
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no HLS stream in Rutube play options")
	}
	title, _ := jsonpath.String(payload, "title")
	description, _ := jsonpath.String(payload, "description")
	uploader, _ := jsonpath.String(payload, "author", "name")
	durationMS, _ := jsonpath.Int64(payload, "duration")
	thumb, _ := jsonpath.String(payload, "thumbnail_url")
	isLive, _ := jsonpath.Bool(payload, "is_livestream")
	liveStatus := media.LiveNotLive
	if isLive {
		liveStatus = media.LiveActive
	}
	item := &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            target.ID,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         title,
		Description:   description,
		Uploader:      uploader,
		Duration:      time.Duration(durationMS) * time.Millisecond,
		LiveStatus:    liveStatus,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		FetchedAt:     time.Now().UTC(),
	}
	if thumb != "" {
		item.Thumbnails = []media.Thumbnail{{URL: thumb}}
	}
	return item, nil
}
