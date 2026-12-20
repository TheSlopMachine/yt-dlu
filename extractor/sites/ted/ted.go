// Package ted extracts TED talks from __NEXT_DATA__ SSR payloads.
package ted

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

const extractorName = "ted"

var talkPattern = regexp.MustCompile(`^/talks/([^/?#]+)`)

// TED implements the TED talks SSR JSON extractor.
type TED struct{}

// New returns a stateless TED extractor.
func New() extractor.Extractor { return TED{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"ted.com", "www.ted.com"},
		Description: "TED talks (HLS and progressive MP4)",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			Idempotent:     true,
		},
	}
}

// Register adds TED to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (TED) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (TED) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts ted.com/talks/<slug> URLs.
func (TED) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "ted.com" && host != "www.ted.com" {
		return extractor.Match{}, false
	}
	matches := talkPattern.FindStringSubmatch(parsed.Path)
	if len(matches) < 2 {
		return extractor.Match{}, false
	}
	slug := matches[1]
	return extractor.Match{
		Extractor: extractorName,
		ID:        slug,
		URL:       "https://www.ted.com/talks/" + slug,
		RawURL:    rawURL,
	}, true
}

// Extract parses __NEXT_DATA__ on a TED talk page for videoData or legacy playerData JSON.
func (TED) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	body, _, err := extractor.FetchBytes(ctx, dependencies, extractorName, target.URL, nil)
	if err != nil {
		return nil, err
	}
	nextPayload, err := meta.NextData(body)
	if err != nil {
		return nil, media.Wrap(media.ErrProtocol, extractorName, target.URL, "missing __NEXT_DATA__ on TED page", err)
	}
	videoData, ok := jsonpath.Map(nextPayload, "props", "pageProps", "videoData")
	if !ok {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "missing videoData in TED payload")
	}

	var playerData any
	if playerDataRaw, exists := jsonpath.String(videoData, "playerData"); exists && playerDataRaw != "" {
		decoded, decodeErr := jsonpath.Decode([]byte(playerDataRaw))
		if decodeErr != nil {
			return nil, media.Wrap(media.ErrProtocol, extractorName, target.URL, "invalid TED playerData JSON", decodeErr)
		}
		playerData = decoded
	} else if nested, exists := jsonpath.Map(videoData, "videoPlayerData"); exists {
		playerData = nested
	}

	var formats []media.Format
	if hlsURL, ok := jsonpath.String(videoData, "hlsUrl"); ok && hlsURL != "" {
		formats = append(formats, media.Format{
			ID:        "hls",
			URL:       hlsURL,
			Protocol:  media.ProtocolHLS,
			Container: media.ContainerMP4,
		})
	}
	if playerData != nil {
		if hlsURL, ok := jsonpath.String(playerData, "resources", "hls", "stream"); ok && hlsURL != "" && len(formats) == 0 {
			formats = append(formats, media.Format{
				ID:        "hls",
				URL:       hlsURL,
				Protocol:  media.ProtocolHLS,
				Container: media.ContainerMP4,
			})
		}
		if h264, ok := jsonpath.Slice(playerData, "resources", "h264"); ok {
			for _, entry := range h264 {
				fileURL, _ := jsonpath.String(entry, "file")
				if fileURL == "" {
					continue
				}
				bitrate, _ := jsonpath.Int64(entry, "bitrate")
				formats = append(formats, media.Format{
					ID:         "h264",
					URL:        fileURL,
					Protocol:   media.ProtocolHTTPS,
					Container:  media.ContainerMP4,
					VideoCodec: media.Codec{Family: media.CodecH264},
					AudioCodec: media.Codec{Family: media.CodecAAC},
					Bitrate:    bitrate * 1000,
				})
			}
		}
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no playable TED streams found")
	}

	title, _ := jsonpath.String(videoData, "title")
	if title == "" && playerData != nil {
		title, _ = jsonpath.FirstString(playerData, []any{"title"}, []any{"name"})
	}
	description, _ := jsonpath.String(videoData, "description")
	uploader, _ := jsonpath.String(videoData, "presenterDisplayName")
	durationSeconds, _ := jsonpath.Int64(videoData, "duration")
	if durationSeconds == 0 && playerData != nil {
		durationSeconds, _ = jsonpath.Int64(playerData, "duration")
	}
	thumb, _ := jsonpath.String(videoData, "primaryImageSet", 0, "url")
	if thumb == "" && playerData != nil {
		thumb, _ = jsonpath.String(playerData, "thumb")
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
		Duration:      time.Duration(durationSeconds) * time.Second,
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
