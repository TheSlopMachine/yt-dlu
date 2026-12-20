// Package soundcloud extracts tracks and playlist sets from SoundCloud SSR hydration JSON.
package soundcloud

import (
	"context"
	"fmt"
	"iter"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extract/html"
	"github.com/TheSlopMachine/yt-dlu/extract/jsonpath"
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const extractorName = "soundcloud"

var (
	setPathPattern   = regexp.MustCompile(`^/([^/?#]+)/sets/([^/?#]+)`)
	trackPathPattern = regexp.MustCompile(`^/([^/?#]+)/([^/?#]+)`)
	clientIDPattern  = regexp.MustCompile(`client_id\s*:\s*["']([a-zA-Z0-9]{32})["']`)
)

// SoundCloud implements extractor.Extractor and extractor.CollectionExtractor.
type SoundCloud struct{}

// New returns a stateless SoundCloud extractor.
func New() extractor.Extractor { return SoundCloud{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"soundcloud.com", "www.soundcloud.com", "m.soundcloud.com"},
		Description: "SoundCloud audio tracks and sets/playlists",
		Capabilities: media.Capabilities{
			SupportsPipe:     true,
			SupportsResume:   true,
			SupportsPlaylist: true,
			Idempotent:       true,
		},
	}
}

// Register adds SoundCloud to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (SoundCloud) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (SoundCloud) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts soundcloud.com/<user>/<track> and /<user>/sets/<playlist> URLs.
func (SoundCloud) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "soundcloud.com" && host != "www.soundcloud.com" && host != "m.soundcloud.com" {
		return extractor.Match{}, false
	}
	if matches := setPathPattern.FindStringSubmatch(parsed.Path); len(matches) >= 3 {
		return extractor.Match{
			Extractor: extractorName,
			ID:        matches[1] + "/sets/" + matches[2],
			URL:       parsed.String(),
			RawURL:    rawURL,
			Groups:    map[string]string{"kind": "set"},
		}, true
	}
	if matches := trackPathPattern.FindStringSubmatch(parsed.Path); len(matches) >= 3 {
		return extractor.Match{
			Extractor: extractorName,
			ID:        matches[1] + "/" + matches[2],
			URL:       parsed.String(),
			RawURL:    rawURL,
			Groups:    map[string]string{"kind": "track"},
		}, true
	}
	return extractor.Match{}, false
}

// Extract parses window.__sc_hydration JSON on a SoundCloud track page.
func (SoundCloud) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	pageBytes, _, err := extractor.FetchBytes(ctx, dependencies, extractorName, target.URL, nil)
	if err != nil {
		return nil, err
	}
	hydration, err := jsonpath.FindAssignedJSON(pageBytes, "__sc_hydration")
	if err != nil {
		return nil, media.Wrap(media.ErrProtocol, extractorName, target.URL, "missing __sc_hydration payload", err)
	}
	sound := findHydrationData(hydration, "sound")
	if sound == nil {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no sound entry in hydration payload")
	}
	item, err := parseSoundItem(sound, target.URL, target.RawURL)
	if err != nil {
		return nil, err
	}
	if trackAuth, _ := jsonpath.String(sound, "track_authorization"); trackAuth != "" {
		if clientID := discoverClientID(ctx, dependencies, pageBytes); clientID != "" {
			resolveTranscodings(ctx, dependencies, item, clientID, trackAuth)
		}
	}
	return item, nil
}

// ExtractCollection lazily yields tracks from a SoundCloud playlist set page.
func (SoundCloud) ExtractCollection(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Collection, error) {
	pageBytes, _, err := extractor.FetchBytes(ctx, dependencies, extractorName, target.URL, nil)
	if err != nil {
		return nil, err
	}
	hydration, err := jsonpath.FindAssignedJSON(pageBytes, "__sc_hydration")
	if err != nil {
		return nil, media.Wrap(media.ErrProtocol, extractorName, target.URL, "missing __sc_hydration payload", err)
	}
	playlist := findHydrationData(hydration, "playlist")
	if playlist == nil {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no playlist entry in hydration payload")
	}
	title, _ := jsonpath.String(playlist, "title")
	uploader, _ := jsonpath.String(playlist, "user", "username")
	rawTracks, _ := jsonpath.Slice(playlist, "tracks")
	var items []*media.Media
	for _, entry := range rawTracks {
		trackURL, _ := jsonpath.String(entry, "permalink_url")
		if trackURL == "" {
			continue
		}
		if item, err := parseSoundItem(entry, trackURL, trackURL); err == nil {
			items = append(items, item)
		}
	}
	factory := func(iterCtx context.Context) iter.Seq2[*media.Media, error] {
		return func(yield func(*media.Media, error) bool) {
			for _, item := range items {
				if iterCtx.Err() != nil {
					yield(nil, media.Wrap(media.ErrCanceled, extractorName, target.URL, "canceled", iterCtx.Err()))
					return
				}
				if !yield(item, nil) {
					return
				}
			}
		}
	}
	return media.NewCollection(
		target.ID,
		extractorName,
		target.URL,
		factory,
		media.WithCollectionMetadata(title, "", uploader, len(items)),
	), nil
}

func findHydrationData(hydration any, hydratable string) any {
	entries, ok := jsonpath.Slice(hydration)
	if !ok {
		return nil
	}
	for _, entry := range entries {
		kind, _ := jsonpath.String(entry, "hydratable")
		if kind == hydratable {
			if data, ok := jsonpath.Get(entry, "data"); ok {
				return data
			}
		}
	}
	return nil
}

func discoverClientID(ctx context.Context, dependencies extractor.Dependencies, pageBytes []byte) string {
	var scriptURLs []string
	for _, tag := range html.ScanTags(pageBytes, "script") {
		src, ok := html.Attr(tag, "src")
		if !ok || !strings.HasPrefix(src, "https://") || !strings.Contains(src, "sndcdn.com/assets/") {
			continue
		}
		scriptURLs = append(scriptURLs, src)
	}
	// SoundCloud places client_id in one of the last few bundle scripts.
	for index := len(scriptURLs) - 1; index >= 0 && index >= len(scriptURLs)-6; index-- {
		scriptBytes, _, err := extractor.FetchBytes(ctx, dependencies, extractorName, scriptURLs[index], nil)
		if err != nil {
			continue
		}
		if matches := clientIDPattern.FindSubmatch(scriptBytes); len(matches) >= 2 {
			return string(matches[1])
		}
	}
	return ""
}

func resolveTranscodings(
	ctx context.Context,
	dependencies extractor.Dependencies,
	item *media.Media,
	clientID string,
	trackAuthorization string,
) {
	for index := range item.Formats {
		parsed, err := url.Parse(item.Formats[index].URL)
		if err != nil {
			continue
		}
		query := parsed.Query()
		query.Set("client_id", clientID)
		query.Set("track_authorization", trackAuthorization)
		parsed.RawQuery = query.Encode()

		var resolved struct {
			URL string `json:"url"`
		}
		if err := extractor.FetchJSON(ctx, dependencies, extractorName, parsed.String(), &resolved, nil); err == nil && resolved.URL != "" {
			item.Formats[index].URL = resolved.URL
		}
	}
}

func parseSoundItem(sound any, webURL, rawURL string) (*media.Media, error) {
	idNumber, _ := jsonpath.Int64(sound, "id")
	id := fmt.Sprintf("%d", idNumber)
	title, _ := jsonpath.String(sound, "title")
	description, _ := jsonpath.String(sound, "description")
	uploader, _ := jsonpath.String(sound, "user", "username")
	durationMS, _ := jsonpath.Int64(sound, "duration")
	artwork, _ := jsonpath.String(sound, "artwork_url")

	var formats []media.Format
	if transcodings, ok := jsonpath.Slice(sound, "media", "transcodings"); ok {
		for index, entry := range transcodings {
			streamURL, _ := jsonpath.String(entry, "url")
			protocolRaw, _ := jsonpath.String(entry, "format", "protocol")
			if streamURL == "" {
				continue
			}
			protocol := media.ProtocolHTTPS
			if strings.Contains(strings.ToLower(protocolRaw), "hls") {
				protocol = media.ProtocolHLS
			}
			formats = append(formats, media.Format{
				ID:         fmt.Sprintf("%s-%d", protocolRaw, index),
				URL:        streamURL,
				Protocol:   protocol,
				Container:  media.ContainerMP3,
				AudioCodec: media.Codec{Family: media.CodecMP3},
			})
		}
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, webURL, "no transcodings found for track")
	}
	item := &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            id,
		Extractor:     extractorName,
		WebURL:        webURL,
		OriginalURL:   rawURL,
		Title:         title,
		Description:   description,
		Uploader:      uploader,
		Duration:      time.Duration(durationMS) * time.Millisecond,
		LiveStatus:    media.LiveNotLive,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		FetchedAt:     time.Now().UTC(),
	}
	if artwork != "" {
		item.Thumbnails = []media.Thumbnail{{URL: artwork}}
	}
	return item, nil
}
