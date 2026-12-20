// Package extractor defines the stateless Extractor contract, two-stage URL
// routing registry, and explicit per-request Dependencies.
package extractor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/TheSlopMachine/yt-dlu/cache"
	"github.com/TheSlopMachine/yt-dlu/challenge"
	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/transport"
)

// DefaultMaxEmbedDepth limits recursive embed delegation when callers do not override it.
const DefaultMaxEmbedDepth = 8

// DefaultMaxBodyBytes caps page and API response reads inside extractor helpers.
const DefaultMaxBodyBytes int64 = 16 << 20

// Match holds normalized identifiers extracted while matching a URL.
// Match calls must be pure, side-effect-free, and safe for concurrent use.
type Match struct {
	Extractor string
	ID        string
	URL       string
	RawURL    string
	Groups    map[string]string
}

// SiteInfo describes one registered extractor for routing, docs, and `yt-dlu sites`.
type SiteInfo struct {
	Name         string             `json:"name"`
	Domains      []string           `json:"domains,omitempty"`
	Description  string             `json:"description,omitempty"`
	Capabilities media.Capabilities `json:"capabilities"`
}

// Dependencies supplies scoped collaborators for a single Extract or List call.
// Extractors hold no mutable global state and never reach outside this struct.
type Dependencies struct {
	Transport       transport.Transport
	Cache           cache.Store
	ChallengeSolver challenge.ChallengeSolver
	TokenProvider   challenge.TokenProvider
	Events          func(media.Event)
	Resolve         func(ctx context.Context, rawURL string) (*media.Media, error)
	MaxEmbedDepth   int
}

// Extractor is the single required interface for every site handler.
type Extractor interface {
	Name() string
	Capabilities() media.Capabilities
	Match(rawURL string) (Match, bool)
	Extract(ctx context.Context, dependencies Dependencies, target Match) (*media.Media, error)
}

// CollectionExtractor is an optional capability for playlists, channels, and feeds.
type CollectionExtractor interface {
	Extractor
	ExtractCollection(ctx context.Context, dependencies Dependencies, target Match) (*media.Collection, error)
}

// SearchExtractor is an optional capability for site search queries.
type SearchExtractor interface {
	Extractor
	Search(ctx context.Context, dependencies Dependencies, query string, limit int) (*media.Collection, error)
}

// EmbedScanner is an optional capability for detecting delegated embeds in HTML.
type EmbedScanner interface {
	Extractor
	FindEmbeds(rawURL string, htmlBody []byte) ([]string, error)
}

// Factory lazily constructs an Extractor instance.
type Factory func() Extractor

type embedStateKey struct{}

type embedState struct {
	depth   int
	visited map[string]struct{}
}

// Emit sends an event to dependencies.Events if a listener is attached.
func (dependencies Dependencies) Emit(event media.Event) {
	if dependencies.Events != nil {
		dependencies.Events(event)
	}
}

// EffectiveEmbedDepth returns the active recursion cap for embed delegation.
func (dependencies Dependencies) EffectiveEmbedDepth() int {
	if dependencies.MaxEmbedDepth > 0 {
		return dependencies.MaxEmbedDepth
	}
	return DefaultMaxEmbedDepth
}

// ResolveEmbed resolves a delegated target URL while preventing cycles and
// unbounded recursion. It fails closed when dependencies.Resolve is nil.
func ResolveEmbed(ctx context.Context, dependencies Dependencies, targetURL string) (*media.Media, error) {
	if dependencies.Resolve == nil {
		return nil, media.New(media.ErrUnsupported, "", targetURL, "embed resolution is not configured")
	}
	canonical := canonicalEmbedKey(targetURL)
	state, _ := ctx.Value(embedStateKey{}).(*embedState)
	if state == nil {
		state = &embedState{visited: make(map[string]struct{})}
	} else {
		if _, seen := state.visited[canonical]; seen {
			return nil, media.New(media.ErrProtocol, "", targetURL, "embed delegation cycle detected")
		}
		if state.depth >= dependencies.EffectiveEmbedDepth() {
			return nil, media.New(media.ErrProtocol, "", targetURL, "embed delegation depth limit exceeded")
		}
	}
	nextVisited := make(map[string]struct{}, len(state.visited)+1)
	for key := range state.visited {
		nextVisited[key] = struct{}{}
	}
	nextVisited[canonical] = struct{}{}
	nextContext := context.WithValue(ctx, embedStateKey{}, &embedState{
		depth:   state.depth + 1,
		visited: nextVisited,
	})
	return dependencies.Resolve(nextContext, targetURL)
}

// FetchBytes performs a bounded GET request using dependencies.Transport and
// translates HTTP errors into structured *media.Error values.
func FetchBytes(
	ctx context.Context,
	dependencies Dependencies,
	extractorName string,
	rawURL string,
	headers []media.Header,
) ([]byte, *http.Response, error) {
	if dependencies.Transport == nil {
		return nil, nil, media.New(media.ErrInvalidInput, extractorName, rawURL, "transport is nil")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, nil, media.Wrap(media.ErrInvalidInput, extractorName, rawURL, "build request failed", err)
	}
	for _, header := range headers {
		if header.Name != "" {
			request.Header.Add(header.Name, header.Value)
		}
	}
	response, err := dependencies.Transport.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer response.Body.Close()

	limited := io.LimitReader(response.Body, DefaultMaxBodyBytes+1)
	body, readErr := io.ReadAll(limited)
	if readErr != nil {
		return nil, response, media.Wrap(media.ErrProtocol, extractorName, rawURL, "read response body failed", readErr)
	}
	if int64(len(body)) > DefaultMaxBodyBytes {
		return nil, response, media.New(media.ErrProtocol, extractorName, rawURL, "response body exceeded size limit")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, response, statusError(extractorName, rawURL, response.StatusCode)
	}
	return body, response, nil
}

// FetchJSON performs a bounded GET request and decodes the JSON body.
func FetchJSON(
	ctx context.Context,
	dependencies Dependencies,
	extractorName string,
	rawURL string,
	target any,
	headers []media.Header,
) error {
	body, _, err := FetchBytes(ctx, dependencies, extractorName, rawURL, headers)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, target); err != nil {
		return media.Wrap(media.ErrProtocol, extractorName, rawURL, "invalid JSON response", err)
	}
	return nil
}

func statusError(extractorName, rawURL string, statusCode int) *media.Error {
	kind := media.ErrProtocol
	retryable := false
	switch statusCode {
	case http.StatusUnauthorized:
		kind = media.ErrAuthRequired
	case http.StatusForbidden:
		kind = media.ErrGeoBlocked
	case http.StatusNotFound, http.StatusGone:
		kind = media.ErrNotFound
	case http.StatusTooManyRequests:
		kind = media.ErrRateLimited
		retryable = true
	default:
		if statusCode >= 500 {
			retryable = true
		}
	}
	return &media.Error{
		Kind:       kind,
		Retryable:  retryable,
		Extractor:  extractorName,
		URL:        media.RedactURL(rawURL),
		HTTPStatus: statusCode,
		Message:    http.StatusText(statusCode),
	}
}

func canonicalEmbedKey(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return strings.TrimSpace(rawURL)
	}
	parsed.Fragment = ""
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	return parsed.String()
}
