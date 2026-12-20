// Package tiktok extracts videos from TikTok SSR __UNIVERSAL_DATA_FOR_REHYDRATION__ JSON.
package tiktok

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

const extractorName = "tiktok"

var videoPathPattern = regexp.MustCompile(`^/(?:embed|share|@[^/]+)/video/(\d+)`)

// TikTok implements the TikTok SSR rehydration JSON extractor.
type TikTok struct{}

// New returns a stateless TikTok extractor.
func New() extractor.Extractor { return TikTok{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"tiktok.com", "*.tiktok.com", "tiktokv.com", "*.tiktokv.com"},
		Description: "TikTok videos (SSR rehydration JSON)",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			Idempotent:     true,
		},
	}
}

// Register adds TikTok to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (TikTok) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (TikTok) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts TikTok /@user/video/<id>, /embed/video/<id>, and /share/video/<id> URLs.
func (TikTok) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "tiktok.com" && !strings.HasSuffix(host, ".tiktok.com") &&
		host != "tiktokv.com" && !strings.HasSuffix(host, ".tiktokv.com") {
		return extractor.Match{}, false
	}
	matches := videoPathPattern.FindStringSubmatch(parsed.Path)
	if len(matches) < 2 {
		return extractor.Match{}, false
	}
	return extractor.Match{
		Extractor: extractorName,
		ID:        matches[1],
		URL:       parsed.String(),
		RawURL:    rawURL,
	}, true
}

// Extract parses __UNIVERSAL_DATA_FOR_REHYDRATION__ from the video page HTML.
func (TikTok) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	body, _, err := extractor.FetchBytes(ctx, dependencies, extractorName, target.URL, nil)
	if err != nil {
		return nil, err
	}
	rawJSON, ok := html.ScriptJSON(body, "__UNIVERSAL_DATA_FOR_REHYDRATION__")
	if !ok {
		return nil, media.New(media.ErrProtocol, extractorName, target.URL, "missing __UNIVERSAL_DATA_FOR_REHYDRATION__ payload")
	}
	payload, err := jsonpath.Decode(rawJSON)
	if err != nil {
		return nil, media.Wrap(media.ErrProtocol, extractorName, target.URL, "invalid rehydration JSON", err)
	}
	itemStruct, ok := jsonpath.Map(payload, "__DEFAULT_SCOPE__", "webapp.video-detail", "itemInfo", "itemStruct")
	if !ok {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "video itemStruct not found in payload")
	}

	var formats []media.Format
	playURL, _ := jsonpath.FirstString(itemStruct, []any{"video", "playAddr"}, []any{"video", "downloadAddr"})
	if playURL != "" {
		width, _ := jsonpath.Int64(itemStruct, "video", "width")
		height, _ := jsonpath.Int64(itemStruct, "video", "height")
		formats = append(formats, media.Format{
			ID:         "mp4",
			URL:        playURL,
			Protocol:   media.ProtocolHTTPS,
			Container:  media.ContainerMP4,
			VideoCodec: media.Codec{Family: media.CodecH264},
			AudioCodec: media.Codec{Family: media.CodecAAC},
			Width:      int(width),
			Height:     int(height),
		})
	}
	if audioURL, ok := jsonpath.String(itemStruct, "music", "playUrl"); ok && audioURL != "" {
		formats = append(formats, media.Format{
			ID:         "audio",
			URL:        audioURL,
			Protocol:   media.ProtocolHTTPS,
			Container:  media.ContainerMP3,
			AudioCodec: media.Codec{Family: media.CodecMP3},
		})
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no playable streams in TikTok payload")
	}

	title, _ := jsonpath.String(itemStruct, "desc")
	if title == "" {
		title = target.ID
	}
	uploader, _ := jsonpath.FirstString(itemStruct, []any{"author", "nickname"}, []any{"author", "uniqueId"})
	uploaderID, _ := jsonpath.String(itemStruct, "author", "uniqueId")
	durationSeconds, _ := jsonpath.Int64(itemStruct, "video", "duration")
	cover, _ := jsonpath.String(itemStruct, "video", "cover")

	item := &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            target.ID,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         title,
		Uploader:      uploader,
		UploaderID:    uploaderID,
		Duration:      time.Duration(durationSeconds) * time.Second,
		LiveStatus:    media.LiveNotLive,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		FetchedAt:     time.Now().UTC(),
	}
	if cover != "" {
		item.Thumbnails = []media.Thumbnail{{URL: cover}}
	}
	return item, nil
}
