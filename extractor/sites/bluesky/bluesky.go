// Package bluesky extracts video posts from Bluesky using the public ATProto AppView API.
package bluesky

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

const extractorName = "bluesky"

var postPattern = regexp.MustCompile(`^/profile/([^/?#]+)/post/([A-Za-z0-9]+)`)

// Bluesky implements the Bluesky ATProto public post video extractor.
type Bluesky struct{}

// New returns a stateless Bluesky extractor.
func New() extractor.Extractor { return Bluesky{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"bsky.app"},
		Description: "Bluesky posts with embedded HLS video",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			Idempotent:     true,
		},
	}
}

// Register adds Bluesky to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (Bluesky) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (Bluesky) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts bsky.app/profile/<actor>/post/<rkey> URLs.
func (Bluesky) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	if strings.ToLower(parsed.Hostname()) != "bsky.app" {
		return extractor.Match{}, false
	}
	matches := postPattern.FindStringSubmatch(parsed.Path)
	if len(matches) < 3 {
		return extractor.Match{}, false
	}
	actor := matches[1]
	rkey := matches[2]
	return extractor.Match{
		Extractor: extractorName,
		ID:        rkey,
		URL:       "https://bsky.app/profile/" + actor + "/post/" + rkey,
		RawURL:    rawURL,
		Groups:    map[string]string{"actor": actor},
	}, true
}

// Extract calls public.api.bsky.app/xrpc/app.bsky.feed.getPostThread for the matched post.
func (Bluesky) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	actor := target.Groups["actor"]
	atURI := "at://" + actor + "/app.bsky.feed.post/" + target.ID
	apiURL := "https://public.api.bsky.app/xrpc/app.bsky.feed.getPostThread?depth=0&uri=" + url.QueryEscape(atURI)

	var payload map[string]any
	if err := extractor.FetchJSON(ctx, dependencies, extractorName, apiURL, &payload, nil); err != nil {
		return nil, err
	}
	post, ok := jsonpath.Map(payload, "thread", "post")
	if !ok {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "missing post in ATProto response")
	}
	playlistURL, ok := jsonpath.FirstString(
		post,
		[]any{"embed", "playlist"},
		[]any{"embed", "media", "playlist"},
	)
	if !ok || playlistURL == "" {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "post does not contain a video playlist")
	}

	title, _ := jsonpath.String(post, "record", "text")
	if title == "" {
		title = target.ID
	}
	uploader, _ := jsonpath.FirstString(
		post,
		[]any{"author", "displayName"},
		[]any{"author", "handle"},
	)
	uploaderID, _ := jsonpath.String(post, "author", "handle")
	thumbnail, _ := jsonpath.FirstString(
		post,
		[]any{"embed", "thumbnail"},
		[]any{"embed", "media", "thumbnail"},
	)

	item := &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            target.ID,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         title,
		Uploader:      uploader,
		UploaderID:    uploaderID,
		LiveStatus:    media.LiveNotLive,
		Availability:  media.AvailabilityPublic,
		Formats: []media.Format{{
			ID:        "hls",
			URL:       playlistURL,
			Protocol:  media.ProtocolHLS,
			Container: media.ContainerMP4,
		}},
		FetchedAt: time.Now().UTC(),
	}
	if thumbnail != "" {
		item.Thumbnails = []media.Thumbnail{{URL: thumbnail}}
	}
	return item, nil
}
