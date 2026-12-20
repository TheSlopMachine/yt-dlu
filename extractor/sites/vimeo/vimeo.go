// Package vimeo extracts videos from Vimeo via its player config JSON payload.
package vimeo

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const extractorName = "vimeo"

var pathPattern = regexp.MustCompile(`^/(?:video/)?(\d+)`)

// Vimeo implements the Vimeo player config JSON extractor.
type Vimeo struct{}

// New returns a stateless Vimeo extractor.
func New() extractor.Extractor { return Vimeo{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"vimeo.com", "www.vimeo.com", "player.vimeo.com"},
		Description: "Vimeo videos (progressive MP4, HLS, and DASH)",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			SupportsAuth:   true,
			Idempotent:     true,
		},
	}
}

// Register adds Vimeo to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (Vimeo) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (Vimeo) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts vimeo.com/<id> and player.vimeo.com/video/<id> URLs.
func (Vimeo) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "vimeo.com" && host != "www.vimeo.com" && host != "player.vimeo.com" {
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
		URL:       "https://vimeo.com/" + id,
		RawURL:    rawURL,
	}, true
}

type configResponse struct {
	Video struct {
		ID       int64             `json:"id"`
		Title    string            `json:"title"`
		Duration int64             `json:"duration"`
		Thumbs   map[string]string `json:"thumbs"`
		Owner    struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"owner"`
	} `json:"video"`
	Request struct {
		Files struct {
			Progressive []struct {
				URL     string  `json:"url"`
				Width   int     `json:"width"`
				Height  int     `json:"height"`
				FPS     float64 `json:"fps"`
				Quality string  `json:"quality"`
			} `json:"progressive"`
			HLS struct {
				CDNs map[string]struct {
					URL string `json:"url"`
				} `json:"cdns"`
			} `json:"hls"`
			DASH struct {
				CDNs map[string]struct {
					URL string `json:"url"`
				} `json:"cdns"`
			} `json:"dash"`
		} `json:"files"`
	} `json:"request"`
}

// Extract fetches https://player.vimeo.com/video/<id>/config and parses streams.
func (Vimeo) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	configURL := fmt.Sprintf("https://player.vimeo.com/video/%s/config", url.PathEscape(target.ID))
	var payload configResponse
	if err := extractor.FetchJSON(ctx, dependencies, extractorName, configURL, &payload, nil); err != nil {
		return nil, err
	}

	var formats []media.Format
	for _, progressive := range payload.Request.Files.Progressive {
		if progressive.URL == "" {
			continue
		}
		formats = append(formats, media.Format{
			ID:         "http-" + progressive.Quality,
			URL:        progressive.URL,
			Protocol:   media.ProtocolHTTPS,
			Container:  media.ContainerMP4,
			VideoCodec: media.Codec{Family: media.CodecH264},
			AudioCodec: media.Codec{Family: media.CodecAAC},
			Width:      progressive.Width,
			Height:     progressive.Height,
			FrameRate:  progressive.FPS,
		})
	}
	for cdn, entry := range payload.Request.Files.HLS.CDNs {
		if entry.URL != "" {
			formats = append(formats, media.Format{
				ID:           "hls-" + cdn,
				URL:          entry.URL,
				Protocol:     media.ProtocolHLS,
				Container:    media.ContainerMP4,
				DRMProtected: strings.Contains(entry.URL, "/drm/"),
			})
		}
	}
	for cdn, entry := range payload.Request.Files.DASH.CDNs {
		if entry.URL != "" {
			formats = append(formats, media.Format{
				ID:           "dash-" + cdn,
				URL:          entry.URL,
				Protocol:     media.ProtocolDASH,
				Container:    media.ContainerMP4,
				DRMProtected: strings.Contains(entry.URL, "/drm/"),
			})
		}
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no playable streams in Vimeo config")
	}

	var thumbnails []media.Thumbnail
	for key, thumbURL := range payload.Video.Thumbs {
		if thumbURL != "" {
			thumbnails = append(thumbnails, media.Thumbnail{ID: key, URL: thumbURL})
		}
	}

	return &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            target.ID,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         payload.Video.Title,
		Uploader:      payload.Video.Owner.Name,
		ChannelURL:    payload.Video.Owner.URL,
		Duration:      time.Duration(payload.Video.Duration) * time.Second,
		LiveStatus:    media.LiveNotLive,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		Thumbnails:    thumbnails,
		FetchedAt:     time.Now().UTC(),
	}, nil
}
