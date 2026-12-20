// Package bilibili extracts Bilibili videos via public view and playurl JSON endpoints.
package bilibili

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extract/jsonpath"
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const extractorName = "bilibili"

var bvidPattern = regexp.MustCompile(`^/video/(BV[A-Za-z0-9]+)`)

// Bilibili implements the Bilibili BV video REST API extractor.
type Bilibili struct{}

// New returns a stateless Bilibili extractor.
func New() extractor.Extractor { return Bilibili{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"bilibili.com", "www.bilibili.com", "m.bilibili.com"},
		Description: "Bilibili BV videos (DASH and progressive streams)",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			SupportsAuth:   true,
			Idempotent:     true,
		},
	}
}

// Register adds Bilibili to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (Bilibili) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (Bilibili) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts bilibili.com/video/BV... URLs.
func (Bilibili) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "bilibili.com" && host != "www.bilibili.com" && host != "m.bilibili.com" {
		return extractor.Match{}, false
	}
	matches := bvidPattern.FindStringSubmatch(parsed.Path)
	if len(matches) < 2 {
		return extractor.Match{}, false
	}
	bvid := matches[1]
	return extractor.Match{
		Extractor: extractorName,
		ID:        bvid,
		URL:       "https://www.bilibili.com/video/" + bvid,
		RawURL:    rawURL,
	}, true
}

// Extract fetches video metadata from /x/web-interface/view and streams from /x/player/playurl.
func (Bilibili) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	viewURL := "https://api.bilibili.com/x/web-interface/view?bvid=" + url.QueryEscape(target.ID)
	var viewPayload map[string]any
	if err := extractor.FetchJSON(ctx, dependencies, extractorName, viewURL, &viewPayload, nil); err != nil {
		return nil, err
	}
	if code, ok := jsonpath.Int64(viewPayload, "code"); ok && code != 0 {
		message, _ := jsonpath.String(viewPayload, "message")
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, message)
	}
	cid, ok := jsonpath.Int64(viewPayload, "data", "cid")
	if !ok || cid == 0 {
		return nil, media.New(media.ErrProtocol, extractorName, target.URL, "missing cid in Bilibili view response")
	}

	playURL := fmt.Sprintf("https://api.bilibili.com/x/player/playurl?bvid=%s&cid=%d&fnval=16", url.QueryEscape(target.ID), cid)
	var playPayload map[string]any
	if err := extractor.FetchJSON(ctx, dependencies, extractorName, playURL, &playPayload, nil); err != nil {
		return nil, err
	}

	var formats []media.Format
	headers := []media.Header{{Name: "Referer", Value: "https://www.bilibili.com/"}}
	if videoTracks, ok := jsonpath.Slice(playPayload, "data", "dash", "video"); ok {
		for _, entry := range videoTracks {
			baseURL, _ := jsonpath.String(entry, "baseUrl")
			if baseURL == "" {
				continue
			}
			id, _ := jsonpath.Int64(entry, "id")
			width, _ := jsonpath.Int64(entry, "width")
			height, _ := jsonpath.Int64(entry, "height")
			bandwidth, _ := jsonpath.Int64(entry, "bandwidth")
			formats = append(formats, media.Format{
				ID:         fmt.Sprintf("v-%d", id),
				URL:        baseURL,
				Protocol:   media.ProtocolHTTPS,
				Container:  media.ContainerMP4,
				VideoCodec: media.Codec{Family: media.CodecH264},
				Width:      int(width),
				Height:     int(height),
				Bitrate:    bandwidth,
				Headers:    headers,
			})
		}
	}
	if audioTracks, ok := jsonpath.Slice(playPayload, "data", "dash", "audio"); ok {
		for _, entry := range audioTracks {
			baseURL, _ := jsonpath.String(entry, "baseUrl")
			if baseURL == "" {
				continue
			}
			id, _ := jsonpath.Int64(entry, "id")
			bandwidth, _ := jsonpath.Int64(entry, "bandwidth")
			formats = append(formats, media.Format{
				ID:         fmt.Sprintf("a-%d", id),
				URL:        baseURL,
				Protocol:   media.ProtocolHTTPS,
				Container:  media.ContainerM4A,
				AudioCodec: media.Codec{Family: media.CodecAAC},
				Bitrate:    bandwidth,
				Headers:    headers,
			})
		}
	}
	if durls, ok := jsonpath.Slice(playPayload, "data", "durl"); ok {
		for index, entry := range durls {
			streamURL, _ := jsonpath.String(entry, "url")
			if streamURL == "" {
				continue
			}
			size, _ := jsonpath.Int64(entry, "size")
			formats = append(formats, media.Format{
				ID:         fmt.Sprintf("durl-%d", index),
				URL:        streamURL,
				Protocol:   media.ProtocolHTTPS,
				Container:  media.ContainerMP4,
				VideoCodec: media.Codec{Family: media.CodecH264},
				AudioCodec: media.Codec{Family: media.CodecAAC},
				SizeBytes:  size,
				Headers:    headers,
			})
		}
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no playable Bilibili streams returned")
	}

	title, _ := jsonpath.String(viewPayload, "data", "title")
	description, _ := jsonpath.String(viewPayload, "data", "desc")
	uploader, _ := jsonpath.String(viewPayload, "data", "owner", "name")
	durationSeconds, _ := jsonpath.Int64(viewPayload, "data", "duration")
	pic, _ := jsonpath.String(viewPayload, "data", "pic")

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
	if pic != "" {
		item.Thumbnails = []media.Thumbnail{{URL: pic}}
	}
	return item, nil
}
