// Package rumble extracts videos from Rumble via the embedJS JSON API.
package rumble

import (
	"context"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extract/jsonpath"
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const extractorName = "rumble"

var embedPattern = regexp.MustCompile(`^/embed/(?:[0-9a-z]+\.)?([0-9a-z]+)`)

// Rumble implements the Rumble embedJS API extractor.
type Rumble struct{}

// New returns a stateless Rumble extractor.
func New() extractor.Extractor { return Rumble{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"rumble.com", "www.rumble.com"},
		Description: "Rumble videos (embedJS API)",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			SupportsLive:   true,
			Idempotent:     true,
		},
	}
}

// Register adds Rumble to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (Rumble) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (Rumble) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts rumble.com/embed/<id> URLs.
func (Rumble) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "rumble.com" && host != "www.rumble.com" {
		return extractor.Match{}, false
	}
	matches := embedPattern.FindStringSubmatch(parsed.Path)
	if len(matches) < 2 {
		return extractor.Match{}, false
	}
	id := matches[1]
	return extractor.Match{
		Extractor: extractorName,
		ID:        id,
		URL:       "https://rumble.com/embed/" + id + "/",
		RawURL:    rawURL,
	}, true
}

// Extract queries https://rumble.com/embedJS/u3/?request=video&ver=2&v=<id>.
func (Rumble) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	apiURL := "https://rumble.com/embedJS/u3/?request=video&ver=2&v=" + url.QueryEscape(target.ID)
	var payload map[string]any
	if err := extractor.FetchJSON(ctx, dependencies, extractorName, apiURL, &payload, nil); err != nil {
		return nil, err
	}

	var formats []media.Format
	if ua, ok := jsonpath.Map(payload, "ua"); ok {
		for extKey, groupRaw := range ua {
			group, ok := groupRaw.(map[string]any)
			if !ok {
				continue
			}
			for resolutionKey, detailsRaw := range group {
				details, ok := detailsRaw.(map[string]any)
				if !ok {
					continue
				}
				streamURL, _ := jsonpath.String(details, "url")
				if streamURL == "" {
					continue
				}
				height, _ := strconv.Atoi(resolutionKey)
				width, _ := jsonpath.Int64(details, "meta", "w")
				if h, ok := jsonpath.Int64(details, "meta", "h"); ok && h > 0 {
					height = int(h)
				}
				sizeBytes, _ := jsonpath.Int64(details, "meta", "size")
				protocol := media.ProtocolHTTPS
				container := media.NormalizeContainer(extKey)
				if strings.EqualFold(extKey, "hls") || strings.Contains(streamURL, ".m3u8") {
					protocol = media.ProtocolHLS
					container = media.ContainerMP4
				}
				formats = append(formats, media.Format{
					ID:        extKey + "-" + resolutionKey,
					URL:       streamURL,
					Protocol:  protocol,
					Container: container,
					Width:     int(width),
					Height:    height,
					SizeBytes: sizeBytes,
				})
			}
		}
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no playable Rumble formats returned")
	}

	title, _ := jsonpath.String(payload, "title")
	uploader, _ := jsonpath.String(payload, "author", "name")
	durationSeconds, _ := jsonpath.Int64(payload, "duration")
	thumbnail, _ := jsonpath.String(payload, "i")
	liveCode, _ := jsonpath.Int64(payload, "live")

	liveStatus := media.LiveNotLive
	if liveCode == 2 {
		liveStatus = media.LiveActive
	}

	item := &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            target.ID,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         title,
		Uploader:      uploader,
		Duration:      time.Duration(durationSeconds) * time.Second,
		LiveStatus:    liveStatus,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		FetchedAt:     time.Now().UTC(),
	}
	if thumbnail != "" {
		item.Thumbnails = []media.Thumbnail{{URL: thumbnail}}
	}
	return item, nil
}
