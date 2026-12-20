// Package niconico extracts videos from Niconico watch pages via embedded server response JSON.
package niconico

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extract/html"
	"github.com/TheSlopMachine/yt-dlu/extract/jsonpath"
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const extractorName = "niconico"

var watchPattern = regexp.MustCompile(`^/(?:watch|shorts)/((?:[a-z]{2})?\d+)`)

// Niconico implements the Niconico video extractor.
type Niconico struct{}

// New returns a stateless Niconico extractor.
func New() extractor.Extractor { return Niconico{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"nicovideo.jp", "*.nicovideo.jp", "nico.ms"},
		Description: "Niconico videos (SSR metadata)",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			SupportsAuth:   true,
			Idempotent:     true,
		},
	}
}

// Register adds Niconico to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (Niconico) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (Niconico) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts nicovideo.jp/watch/<id>, /shorts/<id>, and nico.ms/<id> URLs.
func (Niconico) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "nico.ms" {
		id := strings.Trim(parsed.Path, "/")
		if id != "" && !strings.Contains(id, "/") {
			return extractor.Match{
				Extractor: extractorName,
				ID:        id,
				URL:       "https://www.nicovideo.jp/watch/" + id,
				RawURL:    rawURL,
			}, true
		}
		return extractor.Match{}, false
	}
	if host != "nicovideo.jp" && !strings.HasSuffix(host, ".nicovideo.jp") {
		return extractor.Match{}, false
	}
	matches := watchPattern.FindStringSubmatch(parsed.Path)
	if len(matches) < 2 {
		return extractor.Match{}, false
	}
	id := matches[1]
	return extractor.Match{
		Extractor: extractorName,
		ID:        id,
		URL:       "https://www.nicovideo.jp/watch/" + id,
		RawURL:    rawURL,
	}, true
}

// Extract parses the meta[name="server-response"] JSON payload on Niconico watch pages.
func (Niconico) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	body, _, err := extractor.FetchBytes(ctx, dependencies, extractorName, target.URL, nil)
	if err != nil {
		return nil, err
	}
	rawJSON := ""
	for _, tag := range html.ScanTags(body, "meta") {
		if name, ok := html.Attr(tag, "name"); ok && name == "server-response" {
			rawJSON, _ = html.Attr(tag, "content")
			break
		}
	}
	if rawJSON == "" {
		return nil, media.New(media.ErrProtocol, extractorName, target.URL, "missing server-response metadata on Niconico page")
	}
	payload, err := jsonpath.Decode([]byte(rawJSON))
	if err != nil {
		return nil, media.Wrap(media.ErrProtocol, extractorName, target.URL, "invalid server-response JSON", err)
	}
	response, ok := jsonpath.Map(payload, "data", "response")
	if !ok {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "missing data.response in Niconico payload")
	}

	var formats []media.Format
	if domandURL, ok := jsonpath.String(response, "media", "domand", "hlsUrl"); ok && domandURL != "" {
		formats = append(formats, media.Format{
			ID:        "domand-hls",
			URL:       domandURL,
			Protocol:  media.ProtocolHLS,
			Container: media.ContainerMP4,
		})
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no playable Niconico stream URL found")
	}
	title, _ := jsonpath.String(response, "video", "title")
	description, _ := jsonpath.String(response, "video", "description")
	uploader, _ := jsonpath.String(response, "owner", "nickname")
	durationSeconds, _ := jsonpath.Int64(response, "video", "duration")
	thumb, _ := jsonpath.String(response, "video", "thumbnail", "url")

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
