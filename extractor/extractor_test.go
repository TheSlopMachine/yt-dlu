package extractor_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

type fakeExtractor struct {
	name    string
	domains []string
	prefix  string
}

func (fake *fakeExtractor) Name() string { return fake.name }
func (fake *fakeExtractor) Capabilities() media.Capabilities {
	return media.Capabilities{SupportsPipe: true}
}
func (fake *fakeExtractor) Match(rawURL string) (extractor.Match, bool) {
	if fake.prefix != "" && !strings.Contains(rawURL, fake.prefix) {
		return extractor.Match{}, false
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme == "" {
		return extractor.Match{}, false
	}
	return extractor.Match{
		Extractor: fake.name,
		ID:        parsed.Path,
		URL:       rawURL,
		RawURL:    rawURL,
	}, true
}
func (fake *fakeExtractor) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	return &media.Media{ID: target.ID, Extractor: fake.name, WebURL: target.URL}, nil
}

func TestRegistryRoutingAndPriority(t *testing.T) {
	registry := extractor.NewRegistry()

	register := func(name string, domains []string, prefix string, priority int) {
		t.Helper()
		factory := func() extractor.Extractor {
			return &fakeExtractor{name: name, domains: domains, prefix: prefix}
		}
		err := registry.RegisterWithPriority(factory, extractor.SiteInfo{
			Name:    name,
			Domains: domains,
		}, priority)
		if err != nil {
			t.Fatalf("register %s failed: %v", name, err)
		}
	}

	register("generic", nil, "", -999)
	register("example-low", []string{"example.com", "*.example.com"}, "", 1)
	register("example-high", []string{"video.example.com"}, "/watch/", 10)
	register("federated", nil, "/videos/watch/", 5)

	cases := []struct {
		url      string
		wantName string
	}{
		{"https://video.example.com/watch/123", "example-high"},
		{"https://video.example.com/other/123", "example-low"},
		{"https://cdn.example.com/clip", "example-low"},
		{"https://instance.example.org/videos/watch/abc", "federated"},
		{"https://unknown.invalid/file.mp4", "generic"},
	}

	for _, testCase := range cases {
		matchedExtractor, match, ok := registry.Match(testCase.url)
		if !ok {
			t.Fatalf("expected match for %s", testCase.url)
		}
		if matchedExtractor.Name() != testCase.wantName || match.Extractor != testCase.wantName {
			t.Errorf("Match(%s) = %s, want %s", testCase.url, matchedExtractor.Name(), testCase.wantName)
		}
	}

	duplicateErr := registry.Register(func() extractor.Extractor { return &fakeExtractor{name: "example-low"} }, extractor.SiteInfo{Name: "example-low"})
	if !errors.Is(duplicateErr, media.ErrConflict) {
		t.Fatalf("expected ErrConflict for duplicate extractor, got %v", duplicateErr)
	}

	sites := registry.Sites()
	if len(sites) != 4 {
		t.Fatalf("expected 4 sites, got %d", len(sites))
	}
}

func TestResolveEmbedCycleAndDepth(t *testing.T) {
	calls := 0
	var dependencies extractor.Dependencies
	dependencies.MaxEmbedDepth = 2
	dependencies.Resolve = func(ctx context.Context, rawURL string) (*media.Media, error) {
		calls++
		if strings.Contains(rawURL, "cycle") {
			return extractor.ResolveEmbed(ctx, dependencies, rawURL)
		}
		return extractor.ResolveEmbed(ctx, dependencies, fmt.Sprintf("https://example.com/hop/%d", calls))
	}

	if _, err := extractor.ResolveEmbed(context.Background(), dependencies, "https://example.com/cycle"); !errors.Is(err, media.ErrProtocol) {
		t.Fatalf("expected ErrProtocol for cycle, got %v", err)
	}
	calls = 0
	if _, err := extractor.ResolveEmbed(context.Background(), dependencies, "https://example.com/hop/0"); !errors.Is(err, media.ErrProtocol) {
		t.Fatalf("expected ErrProtocol for depth limit, got %v", err)
	}
}

func BenchmarkRegistryMatch(benchmark *testing.B) {
	registry := extractor.NewRegistry()
	for index := 0; index < 200; index++ {
		domain := fmt.Sprintf("site-%d.example.com", index)
		name := fmt.Sprintf("site-%d", index)
		_ = registry.Register(func() extractor.Extractor {
			return &fakeExtractor{name: name, domains: []string{domain, "*." + domain}}
		}, extractor.SiteInfo{
			Name:    name,
			Domains: []string{domain, "*." + domain},
		})
	}
	_ = registry.Register(func() extractor.Extractor {
		return &fakeExtractor{name: extractor.GenericName}
	}, extractor.SiteInfo{Name: extractor.GenericName})

	target := "https://www.site-173.example.com/video/42"
	benchmark.ResetTimer()
	for iteration := 0; iteration < benchmark.N; iteration++ {
		if _, _, ok := registry.Match(target); !ok {
			benchmark.Fatal("expected match")
		}
	}
}
