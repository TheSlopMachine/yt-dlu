package meta_test

import (
	"errors"
	"net/url"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extract/jsonpath"
	"github.com/TheSlopMachine/yt-dlu/extract/meta"
)

func TestExtractMetadata(t *testing.T) {
	pageURL, _ := url.Parse("https://example.com/videos/42")
	document := []byte(`
		<html>
		<head>
			<title>Fallback Title</title>
			<link rel="canonical" href="/canonical/42">
			<meta property="og:title" content="OG Video Title">
			<meta property="og:description" content="OG Description">
			<meta property="og:image" content="/thumb.jpg">
			<meta name="twitter:card" content="player">
			<meta name="twitter:title" content="Twitter Title">
			<script type="application/ld+json">
				{
					"@context": "https://schema.org",
					"@graph": [
						{"@type": "WebPage", "name": "Page"},
						{
							"@type": "VideoObject",
							"name": "LD Title",
							"uploadDate": "2026-01-15T10:00:00Z",
							"duration": "PT3M12S",
							"author": {"name": "Channel One"}
						}
					]
				}
			</script>
		</head>
		<body>
			<video src="/media/main.mp4" width="1280" height="720">
				<source src="/media/main.m3u8" type="application/x-mpegURL">
				<source src="javascript:alert(1)">
			</video>
			<audio src="/media/audio.m4a"></audio>
			<iframe src="//player.example.net/embed/42"></iframe>
			<iframe src="//player.example.net/embed/42"></iframe>
			<iframe src="data:text/html,bad"></iframe>
		</body>
		</html>
	`)

	extracted := meta.Extract(document, pageURL)
	if extracted.Title != "OG Video Title" {
		t.Errorf("Title = %q, want OG Video Title", extracted.Title)
	}
	if extracted.Description != "OG Description" {
		t.Errorf("Description = %q, want OG Description", extracted.Description)
	}
	if extracted.ThumbnailURL != "https://example.com/thumb.jpg" {
		t.Errorf("ThumbnailURL = %q", extracted.ThumbnailURL)
	}
	if extracted.CanonicalURL != "https://example.com/canonical/42" {
		t.Errorf("CanonicalURL = %q", extracted.CanonicalURL)
	}
	if extracted.Uploader != "Channel One" {
		t.Errorf("Uploader = %q", extracted.Uploader)
	}
	if extracted.PublishedAt != "2026-01-15T10:00:00Z" {
		t.Errorf("PublishedAt = %q", extracted.PublishedAt)
	}
	if extracted.DurationRaw != "PT3M12S" {
		t.Errorf("DurationRaw = %q", extracted.DurationRaw)
	}
	if extracted.Twitter["twitter:card"] != "player" {
		t.Errorf("Twitter card = %q", extracted.Twitter["twitter:card"])
	}
	if len(extracted.MediaTags) != 3 {
		t.Fatalf("expected 3 safe media tags, got %d: %+v", len(extracted.MediaTags), extracted.MediaTags)
	}
	if extracted.MediaTags[0].Width != 1280 || extracted.MediaTags[0].Height != 720 {
		t.Errorf("unexpected dimensions: %+v", extracted.MediaTags[0])
	}
	if len(extracted.Iframes) != 1 || extracted.Iframes[0] != "https://player.example.net/embed/42" {
		t.Fatalf("unexpected iframes: %+v", extracted.Iframes)
	}
}

func TestNextAndNuxtData(t *testing.T) {
	nextDoc := []byte(`<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"id":"v1"}}}</script>`)
	nextPayload, err := meta.NextData(nextDoc)
	if err != nil {
		t.Fatalf("NextData() error: %v", err)
	}
	if id, ok := jsonpath.String(nextPayload, "props", "pageProps", "id"); !ok || id != "v1" {
		t.Fatalf("unexpected next id = (%q, %v)", id, ok)
	}

	if _, err := meta.NextData([]byte("<html></html>")); !errors.Is(err, meta.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	nuxtScriptDoc := []byte(`<script id="__NUXT_DATA__" type="application/json">["hello",123]</script>`)
	nuxtScript, err := meta.NuxtData(nuxtScriptDoc)
	if err != nil {
		t.Fatalf("NuxtData(script) error: %v", err)
	}
	if items, ok := jsonpath.Slice(nuxtScript); !ok || len(items) != 2 {
		t.Fatalf("unexpected nuxt script payload: %+v", nuxtScript)
	}

	nuxtAssignDoc := []byte(`<script>window.__NUXT__ = {"data":{"title":"Nuxt Video"}};</script>`)
	nuxtAssign, err := meta.NuxtData(nuxtAssignDoc)
	if err != nil {
		t.Fatalf("NuxtData(assignment) error: %v", err)
	}
	if title, ok := jsonpath.String(nuxtAssign, "data", "title"); !ok || title != "Nuxt Video" {
		t.Fatalf("unexpected nuxt title = (%q, %v)", title, ok)
	}
}

func TestJSONLDMediaArrayType(t *testing.T) {
	document := []byte(`<script type="application/ld+json">[{"@type":["Thing","AudioObject"],"name":"Episode 1"}]</script>`)
	objects := meta.JSONLD(document)
	mediaObjects := meta.JSONLDMedia(objects)
	if len(mediaObjects) != 1 {
		t.Fatalf("expected 1 audio object, got %d", len(mediaObjects))
	}
}
