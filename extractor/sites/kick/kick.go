// Package kick extracts Kick live channels, VODs, and clips via the Kick v2 REST API.
package kick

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

const extractorName = "kick"

var (
	vodPattern     = regexp.MustCompile(`^/([^/?#]+)/videos/([0-9a-f-]{36})`)
	clipPattern    = regexp.MustCompile(`^/([^/?#]+)/clips/(clip_[A-Za-z0-9_-]+)`)
	channelPattern = regexp.MustCompile(`^/([A-Za-z0-9_-]+)/?$`)
)

// Kick implements the Kick v2 API extractor.
type Kick struct{}

// New returns a stateless Kick extractor.
func New() extractor.Extractor { return Kick{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"kick.com", "www.kick.com"},
		Description: "Kick live streams, VODs, and clips (API v2)",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			SupportsLive:   true,
			Idempotent:     true,
		},
	}
}

// Register adds Kick to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (Kick) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (Kick) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts Kick channel, VOD, and clip URLs.
func (Kick) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "kick.com" && host != "www.kick.com" {
		return extractor.Match{}, false
	}
	if matches := vodPattern.FindStringSubmatch(parsed.Path); len(matches) >= 3 {
		return extractor.Match{
			Extractor: extractorName,
			ID:        matches[2],
			URL:       "https://kick.com/" + matches[1] + "/videos/" + matches[2],
			RawURL:    rawURL,
			Groups:    map[string]string{"kind": "vod", "channel": matches[1]},
		}, true
	}
	if matches := clipPattern.FindStringSubmatch(parsed.Path); len(matches) >= 3 {
		return extractor.Match{
			Extractor: extractorName,
			ID:        matches[2],
			URL:       "https://kick.com/" + matches[1] + "/clips/" + matches[2],
			RawURL:    rawURL,
			Groups:    map[string]string{"kind": "clip", "channel": matches[1]},
		}, true
	}
	if clipQuery := parsed.Query().Get("clip"); strings.HasPrefix(clipQuery, "clip_") {
		channel := strings.Trim(parsed.Path, "/")
		return extractor.Match{
			Extractor: extractorName,
			ID:        clipQuery,
			URL:       parsed.String(),
			RawURL:    rawURL,
			Groups:    map[string]string{"kind": "clip", "channel": channel},
		}, true
	}
	if matches := channelPattern.FindStringSubmatch(parsed.Path); len(matches) >= 2 {
		slug := strings.ToLower(matches[1])
		switch slug {
		case "video", "categories", "search", "auth":
			return extractor.Match{}, false
		}
		return extractor.Match{
			Extractor: extractorName,
			ID:        slug,
			URL:       "https://kick.com/" + slug,
			RawURL:    rawURL,
			Groups:    map[string]string{"kind": "live"},
		}, true
	}
	return extractor.Match{}, false
}

// Extract queries Kick's v2 endpoints for live, VOD, or clip HLS URLs.
func (Kick) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	switch target.Groups["kind"] {
	case "clip":
		apiURL := "https://kick.com/api/v2/clips/" + url.PathEscape(target.ID)
		var payload map[string]any
		if err := extractor.FetchJSON(ctx, dependencies, extractorName, apiURL, &payload, nil); err != nil {
			return nil, err
		}
		clipURL, ok := jsonpath.String(payload, "clip", "clip_url")
		if !ok || clipURL == "" {
			return nil, media.New(media.ErrNotFound, extractorName, target.URL, "clip URL not found")
		}
		title, _ := jsonpath.String(payload, "clip", "title")
		uploader, _ := jsonpath.String(payload, "clip", "channel", "username")
		durationSeconds, _ := jsonpath.Float64(payload, "clip", "duration")
		return &media.Media{
			SchemaVersion: media.SchemaVersion,
			ID:            target.ID,
			Extractor:     extractorName,
			WebURL:        target.URL,
			OriginalURL:   target.RawURL,
			Title:         title,
			Uploader:      uploader,
			Duration:      time.Duration(durationSeconds * float64(time.Second)),
			LiveStatus:    media.LiveNotLive,
			Availability:  media.AvailabilityPublic,
			Formats: []media.Format{{
				ID:        "hls-clip",
				URL:       clipURL,
				Protocol:  media.ProtocolHLS,
				Container: media.ContainerMP4,
			}},
			FetchedAt: time.Now().UTC(),
		}, nil
	case "vod":
		apiURL := "https://kick.com/api/v1/video/" + url.PathEscape(target.ID)
		var payload map[string]any
		if err := extractor.FetchJSON(ctx, dependencies, extractorName, apiURL, &payload, nil); err != nil {
			return nil, err
		}
		sourceURL, ok := jsonpath.String(payload, "source")
		if !ok || sourceURL == "" {
			return nil, media.New(media.ErrNotFound, extractorName, target.URL, "VOD source URL not found")
		}
		title, _ := jsonpath.String(payload, "livestream", "session_title")
		uploader, _ := jsonpath.String(payload, "livestream", "channel", "slug")
		return &media.Media{
			SchemaVersion: media.SchemaVersion,
			ID:            target.ID,
			Extractor:     extractorName,
			WebURL:        target.URL,
			OriginalURL:   target.RawURL,
			Title:         title,
			Uploader:      uploader,
			LiveStatus:    media.LiveNotLive,
			Availability:  media.AvailabilityPublic,
			Formats: []media.Format{{
				ID:        "hls-vod",
				URL:       sourceURL,
				Protocol:  media.ProtocolHLS,
				Container: media.ContainerMP4,
			}},
			FetchedAt: time.Now().UTC(),
		}, nil
	default:
		apiURL := "https://kick.com/api/v2/channels/" + url.PathEscape(target.ID)
		var payload map[string]any
		if err := extractor.FetchJSON(ctx, dependencies, extractorName, apiURL, &payload, nil); err != nil {
			return nil, err
		}
		playbackURL, ok := jsonpath.String(payload, "playback_url")
		if !ok || playbackURL == "" {
			return nil, media.New(media.ErrNotFound, extractorName, target.URL, "channel is currently offline")
		}
		title, _ := jsonpath.String(payload, "livestream", "session_title")
		uploader, _ := jsonpath.String(payload, "user", "username")
		return &media.Media{
			SchemaVersion: media.SchemaVersion,
			ID:            target.ID,
			Extractor:     extractorName,
			WebURL:        target.URL,
			OriginalURL:   target.RawURL,
			Title:         title,
			Uploader:      uploader,
			LiveStatus:    media.LiveActive,
			Availability:  media.AvailabilityPublic,
			Formats: []media.Format{{
				ID:        "hls-live",
				URL:       playbackURL,
				Protocol:  media.ProtocolHLS,
				Container: media.ContainerMPEGTS,
			}},
			FetchedAt: time.Now().UTC(),
		}, nil
	}
}
