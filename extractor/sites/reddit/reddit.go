// Package reddit extracts v.redd.it videos (DASH/HLS/fallback MP4) from Reddit post JSON.
package reddit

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

const extractorName = "reddit"

var commentsPattern = regexp.MustCompile(`^/(?:(?:r|user)/[^/]+/)?comments/([A-Za-z0-9]+)`)

// Reddit implements the Reddit post JSON API extractor.
type Reddit struct{}

// New returns a stateless Reddit extractor.
func New() extractor.Extractor { return Reddit{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"reddit.com", "*.reddit.com", "redd.it"},
		Description: "Reddit v.redd.it videos (DASH, HLS, and MP4 fallback)",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			Idempotent:     true,
		},
	}
}

// Register adds Reddit to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (Reddit) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (Reddit) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts reddit.com comment URLs and redd.it short links.
func (Reddit) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "redd.it" {
		id := strings.Trim(parsed.Path, "/")
		if id != "" && !strings.Contains(id, "/") {
			return extractor.Match{
				Extractor: extractorName,
				ID:        id,
				URL:       "https://www.reddit.com/comments/" + id + "/",
				RawURL:    rawURL,
			}, true
		}
		return extractor.Match{}, false
	}
	if host != "reddit.com" && !strings.HasSuffix(host, ".reddit.com") {
		return extractor.Match{}, false
	}
	matches := commentsPattern.FindStringSubmatch(parsed.Path)
	if len(matches) < 2 {
		return extractor.Match{}, false
	}
	id := matches[1]
	return extractor.Match{
		Extractor: extractorName,
		ID:        id,
		URL:       "https://www.reddit.com/comments/" + id + "/",
		RawURL:    rawURL,
	}, true
}

// Extract fetches the post .json document and parses secure_media.reddit_video streams.
func (Reddit) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	apiURL := strings.TrimRight(target.URL, "/") + "/.json?raw_json=1"
	var listings []any
	if err := extractor.FetchJSON(ctx, dependencies, extractorName, apiURL, &listings, nil); err != nil {
		return nil, err
	}
	post, ok := jsonpath.Map(listings, 0, "data", "children", 0, "data")
	if !ok {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "missing post payload in Reddit JSON")
	}

	video, ok := jsonpath.Map(post, "secure_media", "reddit_video")
	if !ok {
		video, ok = jsonpath.Map(post, "media", "reddit_video")
	}
	if !ok {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "post does not contain a reddit_video stream")
	}

	var formats []media.Format
	if hlsURL, ok := jsonpath.String(video, "hls_url"); ok && hlsURL != "" {
		formats = append(formats, media.Format{
			ID:        "hls",
			URL:       hlsURL,
			Protocol:  media.ProtocolHLS,
			Container: media.ContainerMP4,
		})
	}
	if dashURL, ok := jsonpath.String(video, "dash_url"); ok && dashURL != "" {
		formats = append(formats, media.Format{
			ID:        "dash",
			URL:       dashURL,
			Protocol:  media.ProtocolDASH,
			Container: media.ContainerMP4,
		})
	}
	if fallbackURL, ok := jsonpath.String(video, "fallback_url"); ok && fallbackURL != "" {
		width, _ := jsonpath.Int64(video, "width")
		height, _ := jsonpath.Int64(video, "height")
		formats = append(formats, media.Format{
			ID:         "fallback",
			URL:        fallbackURL,
			Protocol:   media.ProtocolHTTPS,
			Container:  media.ContainerMP4,
			VideoCodec: media.Codec{Family: media.CodecH264},
			Width:      int(width),
			Height:     int(height),
		})
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no playable reddit_video formats")
	}

	title, _ := jsonpath.String(post, "title")
	uploader, _ := jsonpath.String(post, "author")
	durationSeconds, _ := jsonpath.Int64(video, "duration")
	thumbnail, _ := jsonpath.String(post, "thumbnail")

	item := &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            target.ID,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         title,
		Uploader:      uploader,
		Duration:      time.Duration(durationSeconds) * time.Second,
		LiveStatus:    media.LiveNotLive,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		FetchedAt:     time.Now().UTC(),
	}
	if strings.HasPrefix(thumbnail, "http") {
		item.Thumbnails = []media.Thumbnail{{URL: thumbnail}}
	}
	return item, nil
}
