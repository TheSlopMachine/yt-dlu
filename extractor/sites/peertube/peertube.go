// Package peertube extracts videos from federated PeerTube instances via the REST API.
package peertube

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

const extractorName = "peertube"

var pathPattern = regexp.MustCompile(`^/(?:w|videos/watch|videos/embed|api/v1/videos)/([A-Za-z0-9-]+)`)

// PeerTube implements the federated PeerTube v1 API extractor.
type PeerTube struct{}

// New returns a stateless PeerTube extractor.
func New() extractor.Extractor {
	return PeerTube{}
}

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Description: "Federated PeerTube instances (REST API v1)",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			SupportsLive:   true,
			Idempotent:     true,
		},
	}
}

// Register adds the PeerTube extractor to registry.
func Register(registry *extractor.Registry) error {
	return registry.Register(New, Info())
}

// Name returns the canonical extractor name.
func (PeerTube) Name() string { return extractorName }

// Capabilities returns extractor capability flags.
func (PeerTube) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts PeerTube watch, embed, short (/w/), and API video URLs on any host.
func (PeerTube) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") || parsed.Host == "" {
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
		URL:       fmt.Sprintf("%s://%s/w/%s", scheme, parsed.Host, id),
		RawURL:    rawURL,
		Groups: map[string]string{
			"scheme": scheme,
			"host":   parsed.Host,
		},
	}, true
}

type videoResponse struct {
	UUID        string `json:"uuid"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Duration    int64  `json:"duration"`
	IsLive      bool   `json:"isLive"`
	Account     struct {
		DisplayName string `json:"displayName"`
		Name        string `json:"name"`
	} `json:"account"`
	ThumbnailPath string       `json:"thumbnailPath"`
	Files         []fileObject `json:"files"`
	Playlists     []struct {
		PlaylistURL string       `json:"playlistUrl"`
		Files       []fileObject `json:"files"`
	} `json:"streamingPlaylists"`
}

type fileObject struct {
	Resolution struct {
		ID    int    `json:"id"`
		Label string `json:"label"`
	} `json:"resolution"`
	Size    int64  `json:"size"`
	FileURL string `json:"fileUrl"`
}

// Extract queries <origin>/api/v1/videos/<id> on the matched PeerTube instance.
func (PeerTube) Extract(
	ctx context.Context,
	dependencies extractor.Dependencies,
	target extractor.Match,
) (*media.Media, error) {
	scheme := target.Groups["scheme"]
	host := target.Groups["host"]
	if scheme == "" || host == "" {
		parsed, err := url.Parse(target.URL)
		if err != nil {
			return nil, media.Wrap(media.ErrInvalidInput, extractorName, target.URL, "invalid PeerTube URL", err)
		}
		scheme = parsed.Scheme
		host = parsed.Host
	}
	apiURL := fmt.Sprintf("%s://%s/api/v1/videos/%s", scheme, host, url.PathEscape(target.ID))

	var payload videoResponse
	if err := extractor.FetchJSON(ctx, dependencies, extractorName, apiURL, &payload, nil); err != nil {
		return nil, err
	}

	var formats []media.Format
	for _, file := range payload.Files {
		if file.FileURL == "" {
			continue
		}
		formats = append(formats, media.Format{
			ID:         fmt.Sprintf("http-%d", file.Resolution.ID),
			URL:        file.FileURL,
			Protocol:   media.NormalizeProtocol(scheme),
			Container:  media.ContainerMP4,
			VideoCodec: media.Codec{Family: media.CodecH264},
			AudioCodec: media.Codec{Family: media.CodecAAC},
			Height:     file.Resolution.ID,
			SizeBytes:  file.Size,
		})
	}
	for index, playlist := range payload.Playlists {
		if playlist.PlaylistURL != "" {
			formats = append(formats, media.Format{
				ID:        fmt.Sprintf("hls-%d", index),
				URL:       playlist.PlaylistURL,
				Protocol:  media.ProtocolHLS,
				Container: media.ContainerMP4,
			})
		}
		for _, file := range playlist.Files {
			if file.FileURL == "" {
				continue
			}
			formats = append(formats, media.Format{
				ID:         fmt.Sprintf("hls-file-%d", file.Resolution.ID),
				URL:        file.FileURL,
				Protocol:   media.NormalizeProtocol(scheme),
				Container:  media.ContainerMP4,
				VideoCodec: media.Codec{Family: media.CodecH264},
				AudioCodec: media.Codec{Family: media.CodecAAC},
				Height:     file.Resolution.ID,
				SizeBytes:  file.Size,
			})
		}
	}

	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no playable streams returned by PeerTube")
	}

	liveStatus := media.LiveNotLive
	if payload.IsLive {
		liveStatus = media.LiveActive
	}
	uploader := payload.Account.DisplayName
	if uploader == "" {
		uploader = payload.Account.Name
	}
	id := payload.UUID
	if id == "" {
		id = target.ID
	}

	item := &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            id,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         payload.Name,
		Description:   payload.Description,
		Uploader:      uploader,
		Duration:      time.Duration(payload.Duration) * time.Second,
		LiveStatus:    liveStatus,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		FetchedAt:     time.Now().UTC(),
	}
	if payload.ThumbnailPath != "" {
		item.Thumbnails = []media.Thumbnail{{
			URL: fmt.Sprintf("%s://%s%s", scheme, host, payload.ThumbnailPath),
		}}
	}
	return item, nil
}
