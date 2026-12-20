// Package dailymotion extracts video metadata and stream manifests from Dailymotion.
package dailymotion

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const extractorName = "dailymotion"

var (
	videoPathPattern = regexp.MustCompile(`^/(?:embed/)?video/([A-Za-z0-9]+)`)
	shortPathPattern = regexp.MustCompile(`^/([A-Za-z0-9]+)`)
)

// Dailymotion implements the Dailymotion player metadata JSON extractor.
type Dailymotion struct{}

// New returns a stateless Dailymotion extractor.
func New() extractor.Extractor {
	return Dailymotion{}
}

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"dailymotion.com", "www.dailymotion.com", "dai.ly"},
		Description: "Dailymotion videos (player metadata API)",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			SupportsLive:   true,
			Idempotent:     true,
		},
	}
}

// Register adds the Dailymotion extractor to registry.
func Register(registry *extractor.Registry) error {
	return registry.Register(New, Info())
}

// Name returns the canonical extractor name.
func (Dailymotion) Name() string { return extractorName }

// Capabilities returns extractor capability flags.
func (Dailymotion) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts dailymotion.com/video/<id>, /embed/video/<id>, and dai.ly/<id>.
func (Dailymotion) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	var matches []string
	switch host {
	case "dailymotion.com", "www.dailymotion.com":
		matches = videoPathPattern.FindStringSubmatch(parsed.Path)
	case "dai.ly":
		matches = shortPathPattern.FindStringSubmatch(parsed.Path)
	default:
		return extractor.Match{}, false
	}
	if len(matches) < 2 {
		return extractor.Match{}, false
	}
	id := matches[1]
	return extractor.Match{
		Extractor: extractorName,
		ID:        id,
		URL:       "https://www.dailymotion.com/video/" + id,
		RawURL:    rawURL,
	}, true
}

type playerMetadata struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Duration    int64  `json:"duration"`
	Mode        string `json:"mode"`
	Owner       struct {
		Screenname string `json:"screenname"`
	} `json:"owner"`
	Posters   map[string]string `json:"posters"`
	Qualities map[string][]struct {
		Type string `json:"type"`
		URL  string `json:"url"`
	} `json:"qualities"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// Extract queries Dailymotion's player metadata endpoint.
func (Dailymotion) Extract(
	ctx context.Context,
	dependencies extractor.Dependencies,
	target extractor.Match,
) (*media.Media, error) {
	apiURL := fmt.Sprintf("https://www.dailymotion.com/player/metadata/video/%s", url.PathEscape(target.ID))
	var payload playerMetadata
	if err := extractor.FetchJSON(ctx, dependencies, extractorName, apiURL, &payload, nil); err != nil {
		return nil, err
	}
	if payload.Error != nil && payload.Error.Message != "" {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, payload.Error.Message)
	}

	var formats []media.Format
	for quality, sources := range payload.Qualities {
		height, _ := strconv.Atoi(quality)
		for index, source := range sources {
			if source.URL == "" {
				continue
			}
			protocol := media.ProtocolHTTPS
			if strings.Contains(strings.ToLower(source.Type), "mpegurl") || strings.Contains(source.URL, ".m3u8") {
				protocol = media.ProtocolHLS
			}
			formats = append(formats, media.Format{
				ID:        fmt.Sprintf("%s-%d", quality, index),
				URL:       source.URL,
				Protocol:  protocol,
				Container: media.ContainerMP4,
				Height:    height,
			})
		}
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no playable streams in Dailymotion metadata")
	}

	liveStatus := media.LiveNotLive
	if strings.EqualFold(payload.Mode, "live") {
		liveStatus = media.LiveActive
	}
	var thumbnails []media.Thumbnail
	for sizeKey, thumbURL := range payload.Posters {
		height, _ := strconv.Atoi(sizeKey)
		thumbnails = append(thumbnails, media.Thumbnail{
			ID:     sizeKey,
			URL:    thumbURL,
			Height: height,
		})
	}
	id := payload.ID
	if id == "" {
		id = target.ID
	}

	return &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            id,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         payload.Title,
		Description:   payload.Description,
		Uploader:      payload.Owner.Screenname,
		Duration:      time.Duration(payload.Duration) * time.Second,
		LiveStatus:    liveStatus,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		Thumbnails:    thumbnails,
		FetchedAt:     time.Now().UTC(),
	}, nil
}
