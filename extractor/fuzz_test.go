package extractor

import (
	"context"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/media"
)

type fuzzExtractor struct {
	name string
}

func (stub fuzzExtractor) Name() string                     { return stub.name }
func (stub fuzzExtractor) Capabilities() media.Capabilities { return media.Capabilities{} }
func (stub fuzzExtractor) Match(_ string) (Match, bool)     { return Match{Extractor: stub.name}, true }
func (stub fuzzExtractor) Extract(_ context.Context, _ Dependencies, _ Match) (*media.Media, error) {
	return nil, media.ErrUnsupported
}

func FuzzMatchURL(fuzz *testing.F) {
	registry := NewRegistry()
	_ = registry.Register(func() Extractor { return fuzzExtractor{name: "alpha"} }, SiteInfo{
		Name:    "alpha",
		Domains: []string{"example.com", "*.video.example.org"},
	})
	_ = registry.Register(func() Extractor { return fuzzExtractor{name: "beta"} }, SiteInfo{
		Name:    "beta",
		Domains: []string{"sub.example.com"},
	})

	seeds := []string{
		"https://example.com/watch?v=123",
		"https://sub.example.com/clip",
		"https://a.b.video.example.org/item",
		"http://[::1]:8080/test",
		"not-a-url",
		"",
		"://missing-scheme",
	}
	for _, seed := range seeds {
		fuzz.Add(seed)
	}
	fuzz.Fuzz(func(test *testing.T, rawURL string) {
		if len(rawURL) > 8192 {
			return
		}
		_, _, _ = registry.Match(rawURL)
	})
}
