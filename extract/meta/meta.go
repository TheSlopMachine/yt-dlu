// Package meta extracts standard page metadata, SSR hydration payloads, and
// generic embedded media references from HTML documents.
package meta

import (
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/TheSlopMachine/yt-dlu/extract/html"
	"github.com/TheSlopMachine/yt-dlu/extract/jsonpath"
)

// ErrNotFound reports that a requested SSR payload was not found in the document.
var ErrNotFound = errors.New("meta: payload not found")

// MediaCandidate describes a playable resource discovered in HTML tags.
type MediaCandidate struct {
	URL         string
	ContentType string
	Kind        string // "video", "audio", or "source".
	Width       int
	Height      int
}

// Metadata collects common metadata extracted from a single HTML document.
type Metadata struct {
	Title        string
	Description  string
	Uploader     string
	ThumbnailURL string
	CanonicalURL string
	Language     string
	PublishedAt  string
	DurationRaw  string
	OpenGraph    map[string]string
	Twitter      map[string]string
	JSONLD       []map[string]any
	MediaTags    []MediaCandidate
	Iframes      []string
}

// Extract gathers OpenGraph, Twitter Card, JSON-LD, canonical URL, title,
// HTML5 media elements, and safe iframe URLs from document.
func Extract(document []byte, pageURL *url.URL) Metadata {
	base := html.BaseURL(document, pageURL)
	openGraph := OpenGraph(document)
	twitter := TwitterCard(document)
	jsonLD := JSONLD(document)
	canonical, _ := CanonicalURL(document, pageURL)

	result := Metadata{
		Title:        firstNonEmpty(openGraph["og:title"], twitter["twitter:title"], html.Title(document)),
		Description:  firstNonEmpty(openGraph["og:description"], twitter["twitter:description"]),
		ThumbnailURL: firstResolved(base, openGraph["og:image"], openGraph["og:image:secure_url"], twitter["twitter:image"]),
		CanonicalURL: canonical,
		OpenGraph:    openGraph,
		Twitter:      twitter,
		JSONLD:       jsonLD,
		MediaTags:    MediaTags(document, pageURL),
		Iframes:      Iframes(document, pageURL),
	}

	if result.Description == "" {
		for _, tag := range html.ScanTags(document, "meta") {
			if name, ok := html.Attr(tag, "name"); ok && strings.EqualFold(name, "description") {
				result.Description, _ = html.Attr(tag, "content")
				break
			}
		}
	}

	for _, object := range JSONLDMedia(jsonLD) {
		if result.Title == "" {
			result.Title, _ = jsonpath.String(object, "name")
		}
		if result.Description == "" {
			result.Description, _ = jsonpath.String(object, "description")
		}
		if result.ThumbnailURL == "" {
			if rawThumbnail, ok := jsonpath.String(object, "thumbnailUrl"); ok {
				result.ThumbnailURL, _ = html.ResolveURL(base, rawThumbnail)
			}
		}
		if result.PublishedAt == "" {
			result.PublishedAt, _ = jsonpath.String(object, "uploadDate")
		}
		if result.DurationRaw == "" {
			result.DurationRaw, _ = jsonpath.String(object, "duration")
		}
		if result.Uploader == "" {
			result.Uploader, _ = jsonpath.String(object, "author", "name")
		}
	}

	return result
}

// OpenGraph extracts all <meta property="og:..." content="..."> pairs.
// It also accepts name="og:..." for pages that omit property.
func OpenGraph(document []byte) map[string]string {
	values := make(map[string]string)
	for _, tag := range html.ScanTags(document, "meta") {
		key, ok := html.Attr(tag, "property")
		if !ok || !strings.HasPrefix(strings.ToLower(key), "og:") {
			key, ok = html.Attr(tag, "name")
			if !ok || !strings.HasPrefix(strings.ToLower(key), "og:") {
				continue
			}
		}
		content, ok := html.Attr(tag, "content")
		if !ok || content == "" {
			continue
		}
		normalized := strings.ToLower(key)
		if _, exists := values[normalized]; !exists {
			values[normalized] = content
		}
	}
	return values
}

// TwitterCard extracts all <meta name="twitter:..." content="..."> pairs.
// It also accepts property="twitter:..." as used by some CMS templates.
func TwitterCard(document []byte) map[string]string {
	values := make(map[string]string)
	for _, tag := range html.ScanTags(document, "meta") {
		key, ok := html.Attr(tag, "name")
		if !ok || !strings.HasPrefix(strings.ToLower(key), "twitter:") {
			key, ok = html.Attr(tag, "property")
			if !ok || !strings.HasPrefix(strings.ToLower(key), "twitter:") {
				continue
			}
		}
		content, ok := html.Attr(tag, "content")
		if !ok || content == "" {
			continue
		}
		normalized := strings.ToLower(key)
		if _, exists := values[normalized]; !exists {
			values[normalized] = content
		}
	}
	return values
}

// JSONLD parses all <script type="application/ld+json"> blocks and flattens
// top-level arrays and @graph collections into object maps.
func JSONLD(document []byte) []map[string]any {
	var objects []map[string]any
	for _, raw := range html.ScriptsByType(document, "application/ld+json") {
		decoded, err := jsonpath.Decode(raw)
		if err != nil {
			continue
		}
		objects = appendJSONLDObjects(objects, decoded)
	}
	return objects
}

// JSONLDMedia returns VideoObject and AudioObject entries from JSONLD output.
func JSONLDMedia(objects []map[string]any) []map[string]any {
	var matched []map[string]any
	for _, object := range objects {
		if hasMediaType(object["@type"]) {
			matched = append(matched, object)
		}
	}
	return matched
}

// NextData decodes the Next.js <script id="__NEXT_DATA__"> hydration payload.
func NextData(document []byte) (any, error) {
	raw, ok := html.ScriptJSON(document, "__NEXT_DATA__")
	if !ok {
		return nil, ErrNotFound
	}
	return jsonpath.Decode(raw)
}

// NuxtData decodes Nuxt hydration payloads from <script id="__NUXT_DATA__"> or
// an embedded window.__NUXT__ JSON assignment.
func NuxtData(document []byte) (any, error) {
	if raw, ok := html.ScriptJSON(document, "__NUXT_DATA__"); ok {
		return jsonpath.Decode(raw)
	}
	value, err := jsonpath.FindAssignedJSON(document, "__NUXT__")
	if errors.Is(err, jsonpath.ErrNotFound) {
		return nil, ErrNotFound
	}
	return value, err
}

// CanonicalURL returns the resolved <link rel="canonical" href="..."> URL.
func CanonicalURL(document []byte, pageURL *url.URL) (string, bool) {
	base := html.BaseURL(document, pageURL)
	for _, tag := range html.ScanTags(document, "link") {
		rel, ok := html.Attr(tag, "rel")
		if !ok || !strings.EqualFold(strings.TrimSpace(rel), "canonical") {
			continue
		}
		href, ok := html.Attr(tag, "href")
		if !ok {
			continue
		}
		if resolved, ok := html.ResolveURL(base, href); ok {
			return resolved, true
		}
	}
	return "", false
}

// MediaTags collects resolved URLs from <video>, <audio>, and <source> tags.
// Unsafe schemes such as javascript: and data: are ignored.
func MediaTags(document []byte, pageURL *url.URL) []MediaCandidate {
	base := html.BaseURL(document, pageURL)
	var candidates []MediaCandidate
	seen := make(map[string]struct{})
	for _, kind := range []string{"video", "audio", "source"} {
		for _, tag := range html.ScanTags(document, kind) {
			src, ok := html.Attr(tag, "src")
			if !ok {
				continue
			}
			resolved, ok := html.ResolveURL(base, src)
			if !ok {
				continue
			}
			if _, exists := seen[resolved]; exists {
				continue
			}
			seen[resolved] = struct{}{}
			contentType, _ := html.Attr(tag, "type")
			width, _ := parseDimension(tag, "width")
			height, _ := parseDimension(tag, "height")
			candidates = append(candidates, MediaCandidate{
				URL:         resolved,
				ContentType: contentType,
				Kind:        kind,
				Width:       width,
				Height:      height,
			})
		}
	}
	return candidates
}

// Iframes returns deduplicated http/https URLs from <iframe> elements in order.
func Iframes(document []byte, pageURL *url.URL) []string {
	base := html.BaseURL(document, pageURL)
	var urls []string
	seen := make(map[string]struct{})
	for _, tag := range html.ScanTags(document, "iframe") {
		src, ok := html.Attr(tag, "src")
		if !ok {
			continue
		}
		resolved, ok := html.ResolveURL(base, src)
		if !ok {
			continue
		}
		if _, exists := seen[resolved]; exists {
			continue
		}
		seen[resolved] = struct{}{}
		urls = append(urls, resolved)
	}
	return urls
}

func appendJSONLDObjects(target []map[string]any, node any) []map[string]any {
	switch value := node.(type) {
	case map[string]any:
		if graph, ok := value["@graph"].([]any); ok {
			for _, item := range graph {
				target = appendJSONLDObjects(target, item)
			}
		}
		target = append(target, value)
	case []any:
		for _, item := range value {
			target = appendJSONLDObjects(target, item)
		}
	}
	return target
}

func hasMediaType(raw any) bool {
	switch value := raw.(type) {
	case string:
		return strings.EqualFold(value, "VideoObject") || strings.EqualFold(value, "AudioObject")
	case []any:
		for _, item := range value {
			if text, ok := item.(string); ok {
				if strings.EqualFold(text, "VideoObject") || strings.EqualFold(text, "AudioObject") {
					return true
				}
			}
		}
	}
	return false
}

func parseDimension(tag html.Tag, name string) (int, bool) {
	raw, ok := html.Attr(tag, name)
	if !ok {
		return 0, false
	}
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || value <= 0 {
		return 0, false
	}
	return value, true
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func firstResolved(base *url.URL, candidates ...string) string {
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if resolved, ok := html.ResolveURL(base, candidate); ok {
			return resolved
		}
	}
	return ""
}
