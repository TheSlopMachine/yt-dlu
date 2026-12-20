// Package freesound extracts audio previews from Freesound sound pages via HTML metadata.
package freesound

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extract/meta"
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const extractorName = "freesound"

var soundPattern = regexp.MustCompile(`^/people/([^/?#]+)/sounds/(\d+)`)

// Freesound implements the Freesound audio preview extractor.
type Freesound struct{}

// New returns a stateless Freesound extractor.
func New() extractor.Extractor { return Freesound{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"freesound.org", "www.freesound.org"},
		Description: "Freesound audio clips and previews",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			Idempotent:     true,
		},
	}
}

// Register adds Freesound to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (Freesound) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (Freesound) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts freesound.org/people/<user>/sounds/<id>/ URLs.
func (Freesound) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "freesound.org" && host != "www.freesound.org" {
		return extractor.Match{}, false
	}
	matches := soundPattern.FindStringSubmatch(parsed.Path)
	if len(matches) < 3 {
		return extractor.Match{}, false
	}
	return extractor.Match{
		Extractor: extractorName,
		ID:        matches[2],
		URL:       parsed.String(),
		RawURL:    rawURL,
		Groups:    map[string]string{"uploader": matches[1]},
	}, true
}

// Extract parses OpenGraph audio and <audio>/<source> preview tags from the Freesound page.
func (Freesound) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	body, _, err := extractor.FetchBytes(ctx, dependencies, extractorName, target.URL, nil)
	if err != nil {
		return nil, err
	}
	pageURL, _ := url.Parse(target.URL)
	extracted := meta.Extract(body, pageURL)

	var formats []media.Format
	for _, candidate := range extracted.MediaTags {
		container := media.ContainerMP3
		codec := media.Codec{Family: media.CodecMP3}
		if strings.Contains(strings.ToLower(candidate.URL), ".ogg") || strings.Contains(strings.ToLower(candidate.ContentType), "ogg") {
			container = media.ContainerOGG
			codec = media.Codec{Family: media.CodecVorbis}
		}
		formats = append(formats, media.Format{
			ID:         candidate.Kind,
			URL:        candidate.URL,
			Protocol:   media.ProtocolHTTPS,
			Container:  container,
			AudioCodec: codec,
		})
	}
	if len(formats) == 0 && extracted.OpenGraph["og:audio"] != "" {
		formats = append(formats, media.Format{
			ID:         "og-audio",
			URL:        extracted.OpenGraph["og:audio"],
			Protocol:   media.ProtocolHTTPS,
			Container:  media.ContainerMP3,
			AudioCodec: media.Codec{Family: media.CodecMP3},
		})
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no audio preview found on Freesound page")
	}
	title := extracted.Title
	if title == "" {
		title = target.ID
	}
	return &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            target.ID,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         title,
		Description:   extracted.Description,
		Uploader:      target.Groups["uploader"],
		LiveStatus:    media.LiveNotLive,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		FetchedAt:     time.Now().UTC(),
	}, nil
}
