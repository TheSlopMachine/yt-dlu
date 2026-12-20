// Package twitch extracts Twitch VODs, clips, and live streams via GraphQL and usher.ttvnw.net HLS.
package twitch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const (
	extractorName  = "twitch"
	publicClientID = "kimne78kx3ncx6brgo4mv6wki5h1ko"
	gqlEndpoint    = "https://gql.twitch.tv/gql"
	usherBase      = "https://usher.ttvnw.net"
)

var (
	vodPathPattern     = regexp.MustCompile(`^/videos/(\d+)`)
	clipPathPattern    = regexp.MustCompile(`^/(?:[^/]+/clip|clip)/([A-Za-z0-9_-]+)`)
	channelPathPattern = regexp.MustCompile(`^/([A-Za-z0-9_]+)/?$`)
)

// Twitch implements the Twitch VOD, clip, and live HLS extractor.
type Twitch struct{}

// New returns a stateless Twitch extractor.
func New() extractor.Extractor { return Twitch{} }

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        extractorName,
		Domains:     []string{"twitch.tv", "*.twitch.tv", "clips.twitch.tv"},
		Description: "Twitch live streams, VODs, and clips",
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			SupportsLive:   true,
			Idempotent:     true,
		},
	}
}

// Register adds Twitch to registry.
func Register(registry *extractor.Registry) error { return registry.Register(New, Info()) }

// Name returns the canonical extractor name.
func (Twitch) Name() string { return extractorName }

// Capabilities returns extractor capabilities.
func (Twitch) Capabilities() media.Capabilities { return Info().Capabilities }

// Match accepts Twitch VOD, clip, and live channel URLs.
func (Twitch) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "clips.twitch.tv" {
		slug := strings.Trim(parsed.Path, "/")
		if slug != "" && !strings.Contains(slug, "/") {
			return extractor.Match{
				Extractor: extractorName,
				ID:        slug,
				URL:       "https://clips.twitch.tv/" + slug,
				RawURL:    rawURL,
				Groups:    map[string]string{"kind": "clip"},
			}, true
		}
		return extractor.Match{}, false
	}
	if host != "twitch.tv" && !strings.HasSuffix(host, ".twitch.tv") {
		return extractor.Match{}, false
	}
	if matches := vodPathPattern.FindStringSubmatch(parsed.Path); len(matches) >= 2 {
		return extractor.Match{
			Extractor: extractorName,
			ID:        matches[1],
			URL:       "https://www.twitch.tv/videos/" + matches[1],
			RawURL:    rawURL,
			Groups:    map[string]string{"kind": "vod"},
		}, true
	}
	if matches := clipPathPattern.FindStringSubmatch(parsed.Path); len(matches) >= 2 {
		return extractor.Match{
			Extractor: extractorName,
			ID:        matches[1],
			URL:       "https://clips.twitch.tv/" + matches[1],
			RawURL:    rawURL,
			Groups:    map[string]string{"kind": "clip"},
		}, true
	}
	if matches := channelPathPattern.FindStringSubmatch(parsed.Path); len(matches) >= 2 {
		channel := strings.ToLower(matches[1])
		switch channel {
		case "directory", "downloads", "jobs", "login", "p", "search", "settings", "subscriptions", "turbo":
			return extractor.Match{}, false
		}
		return extractor.Match{
			Extractor: extractorName,
			ID:        channel,
			URL:       "https://www.twitch.tv/" + channel,
			RawURL:    rawURL,
			Groups:    map[string]string{"kind": "live"},
		}, true
	}
	return extractor.Match{}, false
}

// Extract dispatches VOD, clip, and live HLS resolution using Twitch's public GraphQL API.
func (site Twitch) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	switch target.Groups["kind"] {
	case "clip":
		return site.extractClip(ctx, dependencies, target)
	case "vod":
		return site.extractVOD(ctx, dependencies, target)
	default:
		return site.extractLive(ctx, dependencies, target)
	}
}

func (Twitch) postGraphQL(ctx context.Context, dependencies extractor.Dependencies, rawURL string, query string, variables map[string]any, output any) error {
	payloadBytes, err := json.Marshal(map[string]any{
		"query":     query,
		"variables": variables,
	})
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, gqlEndpoint, bytes.NewReader(payloadBytes))
	if err != nil {
		return err
	}
	request.Header.Set("Client-Id", publicClientID)
	request.Header.Set("Content-Type", "application/json")

	response, err := dependencies.Transport.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, extractor.DefaultMaxBodyBytes))
	if err != nil {
		return media.Wrap(media.ErrProtocol, extractorName, rawURL, "read GraphQL response failed", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return &media.Error{
			Kind:       media.ErrProtocol,
			Extractor:  extractorName,
			URL:        media.RedactURL(rawURL),
			HTTPStatus: response.StatusCode,
			Message:    http.StatusText(response.StatusCode),
		}
	}
	if err := json.Unmarshal(body, output); err != nil {
		return media.Wrap(media.ErrProtocol, extractorName, rawURL, "invalid GraphQL JSON", err)
	}
	return nil
}

func (site Twitch) extractVOD(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	var response struct {
		Data struct {
			Video struct {
				Title         string `json:"title"`
				LengthSeconds int64  `json:"lengthSeconds"`
				Owner         struct {
					DisplayName string `json:"displayName"`
				} `json:"owner"`
			} `json:"video"`
			PlaybackAccessToken struct {
				Value     string `json:"value"`
				Signature string `json:"signature"`
			} `json:"videoPlaybackAccessToken"`
		} `json:"data"`
	}
	query := `query($id:ID!){video(id:$id){title lengthSeconds owner{displayName}} videoPlaybackAccessToken(id:$id,params:{platform:"web",playerBackend:"mediaplayer",playerType:"site"}){value signature}}`
	if err := site.postGraphQL(ctx, dependencies, target.URL, query, map[string]any{"id": target.ID}, &response); err != nil {
		return nil, err
	}
	token := response.Data.PlaybackAccessToken
	if token.Value == "" || token.Signature == "" {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "missing VOD playback access token")
	}
	hlsURL := fmt.Sprintf("%s/vod/%s.m3u8?token=%s&sig=%s&allow_source=true", usherBase, url.PathEscape(target.ID), url.QueryEscape(token.Value), url.QueryEscape(token.Signature))
	return &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            target.ID,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         response.Data.Video.Title,
		Uploader:      response.Data.Video.Owner.DisplayName,
		Duration:      time.Duration(response.Data.Video.LengthSeconds) * time.Second,
		LiveStatus:    media.LiveNotLive,
		Availability:  media.AvailabilityPublic,
		Formats: []media.Format{{
			ID:        "hls",
			URL:       hlsURL,
			Protocol:  media.ProtocolHLS,
			Container: media.ContainerMPEGTS,
		}},
		FetchedAt: time.Now().UTC(),
	}, nil
}

func (site Twitch) extractLive(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	var response struct {
		Data struct {
			User struct {
				DisplayName string `json:"displayName"`
				Stream      *struct {
					Title string `json:"title"`
				} `json:"stream"`
			} `json:"user"`
			PlaybackAccessToken struct {
				Value     string `json:"value"`
				Signature string `json:"signature"`
			} `json:"streamPlaybackAccessToken"`
		} `json:"data"`
	}
	query := `query($login:String!){user(login:$login){displayName stream{title}} streamPlaybackAccessToken(channelName:$login,params:{platform:"web",playerBackend:"mediaplayer",playerType:"site"}){value signature}}`
	if err := site.postGraphQL(ctx, dependencies, target.URL, query, map[string]any{"login": target.ID}, &response); err != nil {
		return nil, err
	}
	if response.Data.User.Stream == nil {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "channel is currently offline")
	}
	token := response.Data.PlaybackAccessToken
	hlsURL := fmt.Sprintf("%s/api/channel/hls/%s.m3u8?token=%s&sig=%s&allow_source=true", usherBase, url.PathEscape(target.ID), url.QueryEscape(token.Value), url.QueryEscape(token.Signature))
	return &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            target.ID,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         response.Data.User.Stream.Title,
		Uploader:      response.Data.User.DisplayName,
		LiveStatus:    media.LiveActive,
		Availability:  media.AvailabilityPublic,
		Formats: []media.Format{{
			ID:        "hls-live",
			URL:       hlsURL,
			Protocol:  media.ProtocolHLS,
			Container: media.ContainerMPEGTS,
		}},
		FetchedAt: time.Now().UTC(),
	}, nil
}

func (site Twitch) extractClip(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	var response struct {
		Data struct {
			Clip struct {
				Title           string `json:"title"`
				DurationSeconds int64  `json:"durationSeconds"`
				Broadcaster     struct {
					DisplayName string `json:"displayName"`
				} `json:"broadcaster"`
				VideoQualities []struct {
					Quality   string `json:"quality"`
					SourceURL string `json:"sourceURL"`
				} `json:"videoQualities"`
			} `json:"clip"`
		} `json:"data"`
	}
	query := `query($slug:ID!){clip(slug:$slug){title durationSeconds broadcaster{displayName} videoQualities{quality sourceURL}}}`
	if err := site.postGraphQL(ctx, dependencies, target.URL, query, map[string]any{"slug": target.ID}, &response); err != nil {
		return nil, err
	}
	var formats []media.Format
	for _, quality := range response.Data.Clip.VideoQualities {
		if quality.SourceURL == "" {
			continue
		}
		formats = append(formats, media.Format{
			ID:         "clip-" + quality.Quality,
			URL:        quality.SourceURL,
			Protocol:   media.ProtocolHTTPS,
			Container:  media.ContainerMP4,
			VideoCodec: media.Codec{Family: media.CodecH264},
			AudioCodec: media.Codec{Family: media.CodecAAC},
		})
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no clip streams found")
	}
	return &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            target.ID,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         response.Data.Clip.Title,
		Uploader:      response.Data.Clip.Broadcaster.DisplayName,
		Duration:      time.Duration(response.Data.Clip.DurationSeconds) * time.Second,
		LiveStatus:    media.LiveNotLive,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		FetchedAt:     time.Now().UTC(),
	}, nil
}
