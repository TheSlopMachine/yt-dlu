// Package archiveorg extracts public media items from the Internet Archive metadata API.
package archiveorg

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const extractorName = "archiveorg"

var pathPattern = regexp.MustCompile(`^/(?:details|embed)/([^/?#]+)`)

// ArchiveOrg implements the Internet Archive JSON API extractor.
type ArchiveOrg struct{}

// New returns a stateless ArchiveOrg extractor.
func New() extractor.Extractor {
	return ArchiveOrg{}
}

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"archive.org", "www.archive.org"},
		Description: "Internet Archive video and audio items",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			Idempotent:     true,
		},
	}
}

// Register adds the ArchiveOrg extractor to registry.
func Register(registry *extractor.Registry) error {
	return registry.Register(New, Info())
}

// Name returns the canonical extractor name.
func (ArchiveOrg) Name() string { return extractorName }

// Capabilities returns extractor capability flags.
func (ArchiveOrg) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts archive.org/details/<id> and archive.org/embed/<id> URLs.
func (ArchiveOrg) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "archive.org" && host != "www.archive.org" {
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
		URL:       "https://archive.org/details/" + id,
		RawURL:    rawURL,
	}, true
}

type metadataResponse struct {
	Server   string `json:"server"`
	Dir      string `json:"dir"`
	Metadata struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		Creator     any    `json:"creator"`
		Date        string `json:"date"`
	} `json:"metadata"`
	Files []fileEntry `json:"files"`
}

type fileEntry struct {
	Name   string `json:"name"`
	Format string `json:"format"`
	Size   string `json:"size"`
	Length string `json:"length"`
	Width  string `json:"width"`
	Height string `json:"height"`
}

// Extract fetches https://archive.org/metadata/<id> and builds playable formats.
func (ArchiveOrg) Extract(
	ctx context.Context,
	dependencies extractor.Dependencies,
	target extractor.Match,
) (*media.Media, error) {
	apiURL := fmt.Sprintf("https://archive.org/metadata/%s", url.PathEscape(target.ID))
	var payload metadataResponse
	if err := extractor.FetchJSON(ctx, dependencies, extractorName, apiURL, &payload, nil); err != nil {
		return nil, err
	}

	var formats []media.Format
	var duration time.Duration
	for _, entry := range payload.Files {
		container, isMedia := containerFromFile(entry.Name)
		if !isMedia {
			continue
		}
		fileURL := buildDownloadURL(payload.Server, payload.Dir, target.ID, entry.Name)
		sizeBytes, _ := strconv.ParseInt(entry.Size, 10, 64)
		width, _ := strconv.Atoi(entry.Width)
		height, _ := strconv.Atoi(entry.Height)
		if duration == 0 && entry.Length != "" {
			if seconds, err := strconv.ParseFloat(entry.Length, 64); err == nil && seconds > 0 {
				duration = time.Duration(seconds * float64(time.Second))
			}
		}
		format := media.Format{
			ID:        strings.TrimPrefix(strings.ToLower(path.Ext(entry.Name)), "."),
			URL:       fileURL,
			Protocol:  media.ProtocolHTTPS,
			Container: container,
			Width:     width,
			Height:    height,
			SizeBytes: sizeBytes,
		}
		if container == media.ContainerMP4 || container == media.ContainerWebM || container == media.ContainerMKV {
			format.VideoCodec = media.Codec{Family: media.CodecH264}
			format.AudioCodec = media.Codec{Family: media.CodecAAC}
			if container == media.ContainerWebM {
				format.VideoCodec = media.Codec{Family: media.CodecVP9}
				format.AudioCodec = media.Codec{Family: media.CodecOpus}
			}
		} else {
			format.AudioCodec = media.Codec{Family: media.CodecMP3}
			if container == media.ContainerFLAC {
				format.AudioCodec = media.Codec{Family: media.CodecFLAC}
			} else if container == media.ContainerOGG {
				format.AudioCodec = media.Codec{Family: media.CodecVorbis}
			}
		}
		formats = append(formats, format)
	}

	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no playable media files in archive item")
	}

	title := payload.Metadata.Title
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
		Description:   payload.Metadata.Description,
		Uploader:      extractCreator(payload.Metadata.Creator),
		Duration:      duration,
		LiveStatus:    media.LiveNotLive,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		FetchedAt:     time.Now().UTC(),
	}, nil
}

func containerFromFile(name string) (media.Container, bool) {
	switch strings.ToLower(path.Ext(name)) {
	case ".mp4", ".m4v", ".mov":
		return media.ContainerMP4, true
	case ".webm":
		return media.ContainerWebM, true
	case ".mkv":
		return media.ContainerMKV, true
	case ".mp3":
		return media.ContainerMP3, true
	case ".m4a":
		return media.ContainerM4A, true
	case ".flac":
		return media.ContainerFLAC, true
	case ".ogg", ".oga", ".ogv":
		return media.ContainerOGG, true
	default:
		return media.ContainerUnknown, false
	}
}

func buildDownloadURL(server, directory, id, fileName string) string {
	if server != "" && directory != "" {
		return fmt.Sprintf("https://%s%s/%s", server, directory, url.PathEscape(fileName))
	}
	return fmt.Sprintf("https://archive.org/download/%s/%s", url.PathEscape(id), url.PathEscape(fileName))
}

func extractCreator(raw any) string {
	switch value := raw.(type) {
	case string:
		return value
	case []any:
		if len(value) > 0 {
			if first, ok := value[0].(string); ok {
				return first
			}
		}
	}
	return ""
}
