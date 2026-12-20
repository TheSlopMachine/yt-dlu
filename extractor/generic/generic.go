// Package generic provides the fallback extractor for direct media URLs,
// standard HTML metadata pages, SSR hydration payloads, and iframe embeds.
package generic

import (
	"context"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extract/jsonpath"
	"github.com/TheSlopMachine/yt-dlu/extract/meta"
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const extractorName = extractor.GenericName

var directExtensions = map[string]media.Container{
	".mp4":  media.ContainerMP4,
	".m4v":  media.ContainerMP4,
	".mov":  media.ContainerMP4,
	".webm": media.ContainerWebM,
	".mkv":  media.ContainerMKV,
	".m4a":  media.ContainerM4A,
	".mp3":  media.ContainerMP3,
	".opus": media.ContainerOpus,
	".flac": media.ContainerFLAC,
	".ogg":  media.ContainerOGG,
	".oga":  media.ContainerOGG,
	".ogv":  media.ContainerOGG,
	".ts":   media.ContainerMPEGTS,
}

var manifestExtensions = map[string]media.Protocol{
	".m3u8": media.ProtocolHLS,
	".mpd":  media.ProtocolDASH,
	".ism":  media.ProtocolISM,
}

// Generic implements the fallback extractor for arbitrary HTTP/HTTPS URLs.
type Generic struct{}

// New returns a stateless generic extractor instance.
func New() extractor.Extractor {
	return Generic{}
}

// Info returns the SiteInfo descriptor for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Description: "Fallback extractor for direct media, manifests, HTML metadata, and embeds",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			Idempotent:     true,
		},
	}
}

// Register adds the generic extractor to registry as the lowest-priority fallback.
func Register(registry *extractor.Registry) error {
	return registry.Register(New, Info())
}

// Name returns the canonical extractor name.
func (Generic) Name() string {
	return extractorName
}

// Capabilities advertises generic extractor runtime capabilities.
func (Generic) Capabilities() media.Capabilities {
	return Info().Capabilities
}

// Match accepts any valid http or https URL with a non-empty host.
func (Generic) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") || parsed.Hostname() == "" {
		return extractor.Match{}, false
	}
	id := strings.Trim(path.Base(parsed.Path), "/")
	if id == "" || id == "." || id == "/" {
		id = parsed.Hostname()
	}
	return extractor.Match{
		Extractor: extractorName,
		ID:        id,
		URL:       parsed.String(),
		RawURL:    rawURL,
	}, true
}

// FindEmbeds extracts safe iframe URLs from an HTML document.
func (Generic) FindEmbeds(rawURL string, htmlBody []byte) ([]string, error) {
	pageURL, _ := url.Parse(rawURL)
	return meta.Iframes(htmlBody, pageURL), nil
}

// Extract inspects direct media extensions, Content-Type headers, HTML metadata,
// HTML5 media elements, SSR payloads, and safe iframe embeds.
func (site Generic) Extract(
	ctx context.Context,
	dependencies extractor.Dependencies,
	target extractor.Match,
) (*media.Media, error) {
	parsed, err := url.Parse(target.URL)
	if err != nil {
		return nil, media.Wrap(media.ErrInvalidInput, extractorName, target.URL, "invalid URL", err)
	}

	if direct, ok := matchDirectURL(parsed, target.ID, target.RawURL); ok {
		return direct, nil
	}

	body, response, err := extractor.FetchBytes(ctx, dependencies, extractorName, target.URL, nil)
	if err != nil {
		return nil, err
	}

	contentType := ""
	if response != nil {
		contentType = strings.ToLower(strings.TrimSpace(strings.Split(response.Header.Get("Content-Type"), ";")[0]))
	}
	if direct, ok := matchContentType(parsed, target.ID, target.RawURL, contentType, response); ok {
		return direct, nil
	}

	extracted := meta.Extract(body, parsed)
	formats := formatsFromMeta(extracted)

	if len(formats) == 0 {
		if candidateURL := findSSRStreamURL(body); candidateURL != "" {
			if format, ok := formatFromURL(candidateURL, "ssr"); ok {
				formats = append(formats, format)
			}
		}
	}

	if len(formats) == 0 && len(extracted.Iframes) > 0 && dependencies.Resolve != nil {
		for _, iframeURL := range extracted.Iframes {
			delegated, resolveErr := extractor.ResolveEmbed(ctx, dependencies, iframeURL)
			if resolveErr == nil && delegated != nil {
				return delegated, nil
			}
		}
	}

	if len(formats) == 0 {
		return nil, &media.Error{
			Kind:      media.ErrUnsupported,
			Extractor: extractorName,
			URL:       media.RedactURL(target.URL),
			Message:   "no playable media found on page",
			Hint:      "Verify the URL points to a video page, playlist, or direct media file.",
		}
	}

	item := &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            target.ID,
		Extractor:     extractorName,
		WebURL:        firstNonEmpty(extracted.CanonicalURL, target.URL),
		OriginalURL:   target.RawURL,
		Title:         firstNonEmpty(extracted.Title, target.ID),
		Description:   extracted.Description,
		Uploader:      extracted.Uploader,
		LiveStatus:    media.LiveNotLive,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		FetchedAt:     time.Now().UTC(),
	}
	if extracted.ThumbnailURL != "" {
		item.Thumbnails = []media.Thumbnail{{URL: extracted.ThumbnailURL}}
	}
	return item, nil
}

func matchDirectURL(parsed *url.URL, id, rawURL string) (*media.Media, bool) {
	ext := strings.ToLower(path.Ext(parsed.Path))
	if container, ok := directExtensions[ext]; ok {
		return directMedia(parsed, id, rawURL, protocolForURL(parsed), container, 0), true
	}
	if protocol, ok := manifestExtensions[ext]; ok {
		return directMedia(parsed, id, rawURL, protocol, media.ContainerMP4, 0), true
	}
	return nil, false
}

func matchContentType(parsed *url.URL, id, rawURL, contentType string, response *http.Response) (*media.Media, bool) {
	var size int64
	if response != nil && response.ContentLength > 0 {
		size = response.ContentLength
	}
	switch {
	case contentType == "application/vnd.apple.mpegurl" || contentType == "application/x-mpegurl":
		return directMedia(parsed, id, rawURL, media.ProtocolHLS, media.ContainerMP4, size), true
	case contentType == "application/dash+xml":
		return directMedia(parsed, id, rawURL, media.ProtocolDASH, media.ContainerMP4, size), true
	case strings.HasPrefix(contentType, "video/") || strings.HasPrefix(contentType, "audio/"):
		container := containerFromMIME(contentType)
		return directMedia(parsed, id, rawURL, protocolForURL(parsed), container, size), true
	default:
		return nil, false
	}
}

func directMedia(parsed *url.URL, id, rawURL string, protocol media.Protocol, container media.Container, size int64) *media.Media {
	title := strings.TrimSuffix(path.Base(parsed.Path), path.Ext(parsed.Path))
	if title == "" || title == "." || title == "/" {
		title = id
	}
	return &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            id,
		Extractor:     extractorName,
		WebURL:        parsed.String(),
		OriginalURL:   rawURL,
		Title:         title,
		LiveStatus:    media.LiveNotLive,
		Availability:  media.AvailabilityPublic,
		Formats: []media.Format{{
			ID:        "direct",
			URL:       parsed.String(),
			Protocol:  protocol,
			Container: container,
			SizeBytes: size,
		}},
		FetchedAt: time.Now().UTC(),
	}
}

func formatsFromMeta(extracted meta.Metadata) []media.Format {
	var formats []media.Format
	seen := make(map[string]struct{})
	addCandidate := func(rawURL, contentType string, width, height int, label string) {
		if rawURL == "" {
			return
		}
		if _, exists := seen[rawURL]; exists {
			return
		}
		seen[rawURL] = struct{}{}
		format, ok := formatFromURL(rawURL, label)
		if !ok {
			return
		}
		if contentType != "" {
			normalizedMIME := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
			switch normalizedMIME {
			case "application/vnd.apple.mpegurl", "application/x-mpegurl":
				format.Protocol = media.ProtocolHLS
			case "application/dash+xml":
				format.Protocol = media.ProtocolDASH
			default:
				if format.Container == media.ContainerUnknown {
					format.Container = containerFromMIME(normalizedMIME)
				}
			}
		}
		format.Width = width
		format.Height = height
		formats = append(formats, format)
	}

	for _, candidate := range extracted.MediaTags {
		addCandidate(candidate.URL, candidate.ContentType, candidate.Width, candidate.Height, candidate.Kind)
	}
	for _, key := range []string{"og:video:secure_url", "og:video:url", "og:video"} {
		addCandidate(extracted.OpenGraph[key], extracted.OpenGraph["og:video:type"], 0, 0, "og")
	}
	for _, object := range meta.JSONLDMedia(extracted.JSONLD) {
		contentURL, _ := jsonpath.String(object, "contentUrl")
		encodingFormat, _ := jsonpath.String(object, "encodingFormat")
		addCandidate(contentURL, encodingFormat, 0, 0, "jsonld")
	}
	return formats
}

func findSSRStreamURL(body []byte) string {
	if nextPayload, err := meta.NextData(body); err == nil {
		if candidate, ok := jsonpath.FirstString(
			nextPayload,
			[]any{"props", "pageProps", "video", "hlsUrl"},
			[]any{"props", "pageProps", "video", "url"},
			[]any{"props", "pageProps", "media", "url"},
		); ok {
			return candidate
		}
	}
	if nuxtPayload, err := meta.NuxtData(body); err == nil {
		if candidate, ok := jsonpath.FirstString(
			nuxtPayload,
			[]any{"data", "video", "hlsUrl"},
			[]any{"data", "video", "url"},
		); ok {
			return candidate
		}
	}
	return ""
}

func formatFromURL(rawURL, id string) (media.Format, bool) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return media.Format{}, false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return media.Format{}, false
	}
	ext := strings.ToLower(path.Ext(parsed.Path))
	protocol := protocolForURL(parsed)
	container := media.ContainerUnknown
	if manifestProtocol, ok := manifestExtensions[ext]; ok {
		protocol = manifestProtocol
		container = media.ContainerMP4
	} else if directContainer, ok := directExtensions[ext]; ok {
		container = directContainer
	}
	return media.Format{
		ID:        id,
		URL:       parsed.String(),
		Protocol:  protocol,
		Container: container,
	}, true
}

func protocolForURL(parsed *url.URL) media.Protocol {
	if strings.EqualFold(parsed.Scheme, "http") {
		return media.ProtocolHTTP
	}
	return media.ProtocolHTTPS
}

func containerFromMIME(contentType string) media.Container {
	switch contentType {
	case "video/mp4", "video/x-m4v":
		return media.ContainerMP4
	case "video/webm", "audio/webm":
		return media.ContainerWebM
	case "audio/mp4", "audio/x-m4a", "audio/aac":
		return media.ContainerM4A
	case "audio/mpeg", "audio/mp3":
		return media.ContainerMP3
	case "audio/opus":
		return media.ContainerOpus
	case "audio/flac":
		return media.ContainerFLAC
	case "video/ogg", "audio/ogg":
		return media.ContainerOGG
	case "video/mp2t":
		return media.ContainerMPEGTS
	default:
		return media.ContainerUnknown
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
