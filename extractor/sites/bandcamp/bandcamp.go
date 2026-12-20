// Package bandcamp extracts audio tracks from Bandcamp SSR pages using embedded data-tralbum JSON.
package bandcamp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extract/html"
	"github.com/TheSlopMachine/yt-dlu/extract/meta"
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const extractorName = "bandcamp"

var trackPathPattern = regexp.MustCompile(`^/track/([^/?#]+)`)

// Bandcamp implements the Bandcamp HTML + embedded data-tralbum extractor.
type Bandcamp struct{}

// New returns a stateless Bandcamp extractor.
func New() extractor.Extractor {
	return Bandcamp{}
}

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"*.bandcamp.com"},
		Description: "Bandcamp audio tracks (SSR HTML metadata)",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			Idempotent:     true,
		},
	}
}

// Register adds the Bandcamp extractor to registry.
func Register(registry *extractor.Registry) error {
	return registry.Register(New, Info())
}

// Name returns the canonical extractor name.
func (Bandcamp) Name() string { return extractorName }

// Capabilities returns extractor capability flags.
func (Bandcamp) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts <artist>.bandcamp.com/track/<slug> URLs.
func (Bandcamp) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if !strings.HasSuffix(host, ".bandcamp.com") || host == "www.bandcamp.com" {
		return extractor.Match{}, false
	}
	matches := trackPathPattern.FindStringSubmatch(parsed.Path)
	if len(matches) < 2 {
		return extractor.Match{}, false
	}
	return extractor.Match{
		Extractor: extractorName,
		ID:        matches[1],
		URL:       parsed.String(),
		RawURL:    rawURL,
	}, true
}

type tralbumPayload struct {
	ID        int64  `json:"id"`
	Artist    string `json:"artist"`
	TrackInfo []struct {
		TrackID  int64             `json:"track_id"`
		Title    string            `json:"title"`
		Duration float64           `json:"duration"`
		File     map[string]string `json:"file"`
	} `json:"trackinfo"`
}

// Extract parses the track page's <script data-tralbum="..."> payload.
func (Bandcamp) Extract(
	ctx context.Context,
	dependencies extractor.Dependencies,
	target extractor.Match,
) (*media.Media, error) {
	body, _, err := extractor.FetchBytes(ctx, dependencies, extractorName, target.URL, nil)
	if err != nil {
		return nil, err
	}

	rawTralbum := ""
	for _, tag := range html.ScanTags(body, "script") {
		if value, ok := html.Attr(tag, "data-tralbum"); ok && strings.TrimSpace(value) != "" {
			rawTralbum = value
			break
		}
	}
	if rawTralbum == "" {
		return nil, media.New(media.ErrProtocol, extractorName, target.URL, "missing data-tralbum JSON payload")
	}

	var payload tralbumPayload
	if err := json.Unmarshal([]byte(rawTralbum), &payload); err != nil {
		return nil, media.Wrap(media.ErrProtocol, extractorName, target.URL, "invalid data-tralbum JSON", err)
	}
	if len(payload.TrackInfo) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no trackinfo entries found")
	}

	track := payload.TrackInfo[0]
	var formats []media.Format
	for formatKey, streamURL := range track.File {
		if streamURL == "" {
			continue
		}
		if strings.HasPrefix(streamURL, "//") {
			streamURL = "https:" + streamURL
		}
		container := media.ContainerMP3
		codec := media.Codec{Family: media.CodecMP3}
		var bitrate int64
		if strings.Contains(formatKey, "128") {
			bitrate = 128000
		}
		formats = append(formats, media.Format{
			ID:         formatKey,
			URL:        streamURL,
			Protocol:   media.ProtocolHTTPS,
			Container:  container,
			AudioCodec: codec,
			Bitrate:    bitrate,
		})
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no playable audio streams for track")
	}

	openGraph := meta.OpenGraph(body)
	id := target.ID
	if track.TrackID > 0 {
		id = fmt.Sprintf("%d", track.TrackID)
	}
	title := track.Title
	if title == "" {
		title = openGraph["og:title"]
	}

	item := &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            id,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         title,
		Description:   openGraph["og:description"],
		Uploader:      payload.Artist,
		Duration:      time.Duration(track.Duration * float64(time.Second)),
		LiveStatus:    media.LiveNotLive,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		FetchedAt:     time.Now().UTC(),
	}
	if thumb := openGraph["og:image"]; thumb != "" {
		item.Thumbnails = []media.Thumbnail{{URL: thumb}}
	}
	return item, nil
}
