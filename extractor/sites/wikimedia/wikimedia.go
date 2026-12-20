// Package wikimedia extracts audio and video files from Wikimedia Commons via the MediaWiki API.
package wikimedia

import (
	"context"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const extractorName = "wikimedia"

// Wikimedia implements the Wikimedia Commons MediaWiki API extractor.
type Wikimedia struct{}

// New returns a stateless Wikimedia extractor.
func New() extractor.Extractor {
	return Wikimedia{}
}

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"commons.wikimedia.org"},
		Description: "Wikimedia Commons video and audio files",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			Idempotent:     true,
		},
	}
}

// Register adds the Wikimedia extractor to registry.
func Register(registry *extractor.Registry) error {
	return registry.Register(New, Info())
}

// Name returns the canonical extractor name.
func (Wikimedia) Name() string { return extractorName }

// Capabilities returns extractor capability flags.
func (Wikimedia) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts commons.wikimedia.org/wiki/File:<name> URLs.
func (Wikimedia) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	if strings.ToLower(parsed.Hostname()) != "commons.wikimedia.org" {
		return extractor.Match{}, false
	}
	const prefix = "/wiki/File:"
	if !strings.HasPrefix(parsed.Path, prefix) {
		return extractor.Match{}, false
	}
	fileTitle := strings.TrimPrefix(parsed.Path, prefix)
	if fileTitle == "" {
		return extractor.Match{}, false
	}
	return extractor.Match{
		Extractor: extractorName,
		ID:        fileTitle,
		URL:       "https://commons.wikimedia.org/wiki/File:" + fileTitle,
		RawURL:    rawURL,
	}, true
}

type apiResponse struct {
	Query struct {
		Pages map[string]struct {
			PageID    int    `json:"pageid"`
			Title     string `json:"title"`
			ImageInfo []struct {
				URL         string  `json:"url"`
				MIME        string  `json:"mime"`
				Size        int64   `json:"size"`
				Width       int     `json:"width"`
				Height      int     `json:"height"`
				Duration    float64 `json:"duration"`
				User        string  `json:"user"`
				ThumbURL    string  `json:"thumburl"`
				ExtMetadata struct {
					ImageDescription struct {
						Value string `json:"value"`
					} `json:"ImageDescription"`
				} `json:"extmetadata"`
			} `json:"imageinfo"`
		} `json:"pages"`
	} `json:"query"`
}

// Extract queries the Wikimedia Commons MediaWiki API for file metadata and direct URLs.
func (Wikimedia) Extract(
	ctx context.Context,
	dependencies extractor.Dependencies,
	target extractor.Match,
) (*media.Media, error) {
	query := url.Values{}
	query.Set("action", "query")
	query.Set("format", "json")
	query.Set("prop", "imageinfo")
	query.Set("iiprop", "url|mime|size|dimensions|user|extmetadata")
	query.Set("titles", "File:"+target.ID)
	apiURL := "https://commons.wikimedia.org/w/api.php?" + query.Encode()

	var payload apiResponse
	headers := []media.Header{
		{Name: "User-Agent", Value: "yt-dlu/0.1 (https://github.com/TheSlopMachine/yt-dlu)"},
	}
	if err := extractor.FetchJSON(ctx, dependencies, extractorName, apiURL, &payload, headers); err != nil {
		return nil, err
	}

	for pageKey, page := range payload.Query.Pages {
		if pageKey == "-1" || len(page.ImageInfo) == 0 {
			continue
		}
		info := page.ImageInfo[0]
		if info.URL == "" {
			continue
		}
		container := containerFromInfo(info.URL, info.MIME)
		title := strings.TrimPrefix(page.Title, "File:")
		if title == "" {
			title = target.ID
		}
		item := &media.Media{
			SchemaVersion: media.SchemaVersion,
			ID:            target.ID,
			Extractor:     extractorName,
			WebURL:        target.URL,
			OriginalURL:   target.RawURL,
			Title:         title,
			Description:   info.ExtMetadata.ImageDescription.Value,
			Uploader:      info.User,
			Duration:      time.Duration(info.Duration * float64(time.Second)),
			LiveStatus:    media.LiveNotLive,
			Availability:  media.AvailabilityPublic,
			Formats: []media.Format{{
				ID:        "original",
				URL:       info.URL,
				Protocol:  media.ProtocolHTTPS,
				Container: container,
				Width:     info.Width,
				Height:    info.Height,
				SizeBytes: info.Size,
				Headers:   headers,
			}},
			FetchedAt: time.Now().UTC(),
		}
		if info.ThumbURL != "" {
			item.Thumbnails = []media.Thumbnail{{URL: info.ThumbURL}}
		}
		return item, nil
	}

	return nil, media.New(media.ErrNotFound, extractorName, target.URL, "file not found on Wikimedia Commons")
}

func containerFromInfo(rawURL, mimeType string) media.Container {
	switch strings.ToLower(mimeType) {
	case "video/webm", "audio/webm":
		return media.ContainerWebM
	case "video/mp4":
		return media.ContainerMP4
	case "video/ogg", "audio/ogg", "application/ogg":
		return media.ContainerOGG
	case "audio/mpeg":
		return media.ContainerMP3
	case "audio/flac":
		return media.ContainerFLAC
	}
	return media.NormalizeContainer(strings.TrimPrefix(path.Ext(rawURL), "."))
}
