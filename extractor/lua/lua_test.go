package lua_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/lua"
	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/transport"
	"github.com/TheSlopMachine/yt-dlu/ytdlutest"
)

type cassetteTransport struct{ roundTripper http.RoundTripper }

func (client cassetteTransport) Do(request *http.Request) (*http.Response, error) {
	return client.roundTripper.RoundTrip(request)
}
func (client cassetteTransport) DoSpec(ctx context.Context, specification media.RequestSpec) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, specification.URL, nil)
	if err != nil {
		return nil, err
	}
	return client.roundTripper.RoundTrip(request)
}
func (cassetteTransport) CookieJar() transport.CookieJar { return nil }
func (cassetteTransport) CloseIdleConnections()          {}

func TestLuaRecipeExtractCassette(t *testing.T) {
	pageURL := "https://recipe.example.com/watch/42"
	path := filepath.Join(t.TempDir(), "lua.json")
	data, _ := json.Marshal(ytdlutest.Cassette{
		SchemaVersion: ytdlutest.SchemaVersion,
		Interactions: []ytdlutest.Interaction{{
			Method:          http.MethodGet,
			URL:             pageURL,
			StatusCode:      http.StatusOK,
			ResponseHeaders: map[string][]string{"Content-Type": {"text/html"}},
			ResponseBody:    `<html><head><meta property="og:title" content="Lua Demo"></head><body><video src="https://cdn.example.com/video.mp4"></video></body></html>`,
		}},
	})
	_ = os.WriteFile(path, data, 0o600)
	cassette, err := ytdlutest.NewCassette(path, ytdlutest.Options{Mode: ytdlutest.ModeReplay})
	if err != nil {
		t.Fatalf("NewCassette: %v", err)
	}

	site, err := lua.New(lua.Recipe{
		Name:       "example-lua",
		Domains:    []string{"recipe.example.com"},
		URLPattern: `/watch/(\d+)`,
		Source: `
			function extract(target)
				local body = http_get(target.url)
				local info = meta_extract(body, target.url)
				local first = info.media_tags[1]
				return {
					title = info.title,
					formats = {
						{ id = "main", url = first.url, protocol = "https", container = "mp4" }
					}
				}
			end
		`,
	})
	if err != nil {
		t.Fatalf("lua.New: %v", err)
	}

	match, ok := site.Match(pageURL)
	if !ok || match.ID != "42" {
		t.Fatalf("unexpected match: (%+v, %v)", match, ok)
	}
	item, err := site.Extract(context.Background(), extractor.Dependencies{
		Transport: cassetteTransport{roundTripper: cassette},
	}, match)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if item.Title != "Lua Demo" || len(item.Formats) != 1 || item.Formats[0].Container != media.ContainerMP4 {
		t.Fatalf("unexpected item: %+v", item)
	}
	cassette.AssertAllUsed(t)
}

func TestLuaSandboxGuards(t *testing.T) {
	t.Run("memory limit uncatchable by pcall", func(t *testing.T) {
		site, err := lua.New(lua.Recipe{
			Name:        "mem-hog",
			Domains:     []string{"example.com"},
			MemoryLimit: 2 << 20,
			Source: `
				function extract(target)
					pcall(function()
						local t = {}
						for i = 1, 200000 do
							t[i] = string.rep("x", 1024)
						end
					end)
					return { title = "should-not-reach" }
				end
			`,
		})
		if err != nil {
			t.Fatalf("lua.New: %v", err)
		}
		match, _ := site.Match("https://example.com/1")
		if _, err := site.Extract(context.Background(), extractor.Dependencies{}, match); !errors.Is(err, media.ErrExhausted) {
			t.Fatalf("expected ErrExhausted on memory limit, got %v", err)
		}
	})

	t.Run("timeout enforced", func(t *testing.T) {
		site, err := lua.New(lua.Recipe{
			Name:    "spin",
			Domains: []string{"example.com"},
			Timeout: 100 * time.Millisecond,
			Source: `
				function extract(target)
					while true do end
				end
			`,
		})
		if err != nil {
			t.Fatalf("lua.New: %v", err)
		}
		match, _ := site.Match("https://example.com/1")
		if _, err := site.Extract(context.Background(), extractor.Dependencies{}, match); !errors.Is(err, media.ErrExhausted) {
			t.Fatalf("expected ErrExhausted on timeout, got %v", err)
		}
	})

	t.Run("host allowlist blocks SSRF", func(t *testing.T) {
		site, err := lua.New(lua.Recipe{
			Name:    "ssrf",
			Domains: []string{"allowed.example.com"},
			Source: `
				function extract(target)
					http_get("http://169.254.169.254/latest/meta-data/")
					return { title = "bad" }
				end
			`,
		})
		if err != nil {
			t.Fatalf("lua.New: %v", err)
		}
		match, _ := site.Match("https://allowed.example.com/1")
		if _, err := site.Extract(context.Background(), extractor.Dependencies{}, match); !errors.Is(err, media.ErrProtocol) {
			t.Fatalf("expected ErrProtocol on disallowed host, got %v", err)
		}
	})
}
