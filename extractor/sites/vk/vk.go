// Package vk extracts videos from VK / VK Video pages via metadata and embedded player payloads.
package vk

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

const extractorName = "vk"

var videoPathPattern = regexp.MustCompile(`^/video(-?\d+_\d+)`)

// VK implements the VK / VK Video extractor.
type VK struct{}

// New returns a stateless VK extractor.
func New() extractor.Extractor { return VK{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"vk.com", "www.vk.com", "m.vk.com", "vkvideo.ru", "www.vkvideo.ru"},
		Description: "VK and VK Video streams",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			SupportsAuth:   true,
			Idempotent:     true,
		},
	}
}

// Register adds VK to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (VK) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (VK) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts vk.com/video<oid>_<id>, vkvideo.ru/video<oid>_<id>, and video_ext.php embed URLs.
func (VK) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	switch host {
	case "vk.com", "www.vk.com", "m.vk.com", "vkvideo.ru", "www.vkvideo.ru":
	default:
		return extractor.Match{}, false
	}
	if matches := videoPathPattern.FindStringSubmatch(parsed.Path); len(matches) >= 2 {
		id := matches[1]
		return extractor.Match{
			Extractor: extractorName,
			ID:        id,
			URL:       "https://vk.com/video" + id,
			RawURL:    rawURL,
		}, true
	}
	if parsed.Path == "/video_ext.php" {
		oid := parsed.Query().Get("oid")
		vid := parsed.Query().Get("id")
		if oid != "" && vid != "" {
			id := oid + "_" + vid
			return extractor.Match{
				Extractor: extractorName,
				ID:        id,
				URL:       parsed.String(),
				RawURL:    rawURL,
			}, true
		}
	}
	return extractor.Match{}, false
}

// Extract parses JSON-LD, OpenGraph, and embedded HLS/MP4 URLs from the VK video page.
func (VK) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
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
				ID:        "jsonld",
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
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no playable VK video stream found")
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
