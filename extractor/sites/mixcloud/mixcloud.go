// Package mixcloud extracts audio shows from Mixcloud via its public GraphQL endpoint.
package mixcloud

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

const extractorName = "mixcloud"

var cloudcastPattern = regexp.MustCompile(`^/([^/?#]+)/([^/?#]+)`)

// Mixcloud implements the Mixcloud GraphQL audio extractor.
type Mixcloud struct{}

// New returns a stateless Mixcloud extractor.
func New() extractor.Extractor { return Mixcloud{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"mixcloud.com", "www.mixcloud.com", "m.mixcloud.com"},
		Description: "Mixcloud audio mixes and shows",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			Idempotent:     true,
		},
	}
}

// Register adds Mixcloud to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (Mixcloud) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (Mixcloud) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts mixcloud.com/<user>/<slug> URLs.
func (Mixcloud) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "mixcloud.com" && host != "www.mixcloud.com" && host != "m.mixcloud.com" {
		return extractor.Match{}, false
	}
	matches := cloudcastPattern.FindStringSubmatch(parsed.Path)
	if len(matches) < 3 {
		return extractor.Match{}, false
	}
	username, slug := matches[1], matches[2]
	switch strings.ToLower(slug) {
	case "stream", "uploads", "favorites", "listens", "followers", "following", "playlists":
		return extractor.Match{}, false
	}
	return extractor.Match{
		Extractor: extractorName,
		ID:        username + "/" + slug,
		URL:       "https://www.mixcloud.com/" + username + "/" + slug + "/",
		RawURL:    rawURL,
		Groups:    map[string]string{"username": username, "slug": slug},
	}, true
}

// Extract queries app.mixcloud.com/graphql for stream metadata.
func (Mixcloud) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	query := url.Values{}
	query.Set("query", `{cloudcastLookup(lookup:{username:"`+target.Groups["username"]+`",slug:"`+target.Groups["slug"]+`"}){name description audioLength owner{displayName} streamInfo{hlsUrl url}}}`)
	apiURL := "https://app.mixcloud.com/graphql?" + query.Encode()

	var payload map[string]any
	if err := extractor.FetchJSON(ctx, dependencies, extractorName, apiURL, &payload, nil); err != nil {
		return nil, err
	}
	cast, ok := jsonpath.Map(payload, "data", "cloudcastLookup")
	if !ok {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "cloudcast not found")
	}

	var formats []media.Format
	if hlsURL, ok := jsonpath.String(cast, "streamInfo", "hlsUrl"); ok && hlsURL != "" {
		formats = append(formats, media.Format{
			ID:         "hls",
			URL:        hlsURL,
			Protocol:   media.ProtocolHLS,
			Container:  media.ContainerM4A,
			AudioCodec: media.Codec{Family: media.CodecAAC},
		})
	}
	if directURL, ok := jsonpath.String(cast, "streamInfo", "url"); ok && directURL != "" {
		formats = append(formats, media.Format{
			ID:         "http",
			URL:        directURL,
			Protocol:   media.ProtocolHTTPS,
			Container:  media.ContainerM4A,
			AudioCodec: media.Codec{Family: media.CodecAAC},
		})
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no playable Mixcloud streams found")
	}
	title, _ := jsonpath.String(cast, "name")
	description, _ := jsonpath.String(cast, "description")
	uploader, _ := jsonpath.String(cast, "owner", "displayName")
	durationSeconds, _ := jsonpath.Int64(cast, "audioLength")
	return &media.Media{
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
	}, nil
}
