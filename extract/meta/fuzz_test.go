package meta

import (
	"net/url"
	"testing"
)

func FuzzParseMeta(fuzz *testing.F) {
	seeds := [][]byte{
		[]byte(`<html><head><meta property="og:title" content="Test"/><meta property="og:video" content="https://cdn.example.com/v.mp4"/></head><body><video src="v.mp4"></video></body></html>`),
		[]byte(`<script type="application/ld+json">{"@type":"VideoObject","name":"Clip","contentUrl":"https://cdn.example.com/c.mp4"}</script>`),
		[]byte(`<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{}}}</script>`),
		[]byte(`<iframe src="//player.example.com/embed/1"></iframe>`),
		[]byte(""),
		[]byte("<<<unclosed"),
	}
	for _, seed := range seeds {
		fuzz.Add(seed)
	}
	pageURL, _ := url.Parse("https://example.com/watch")
	fuzz.Fuzz(func(test *testing.T, document []byte) {
		if len(document) > 256<<10 {
			return
		}
		_ = Extract(document, pageURL)
	})
}
