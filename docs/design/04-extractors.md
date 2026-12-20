# 04. Extractors

> Layer: **L2** (`extractor`, `extractor/youtube`, `extractor/generic`, `extractor/sites/<site>`, optional `extractor/lua`) built on **L1** toolkit packages (`extract/html`, `extract/jsonpath`, `extract/meta`, `extract/manifest`, `extract/embed`).

This document defines how `yt-dlu` turns a URL into typed `media.Media` and `media.Collection` values. It replaces `yt-dlp`'s monolithic `InfoExtractor` inheritance hierarchy with small interfaces, fast two-stage URL routing, and composable extraction helpers.

---

## 1. Why Replace `InfoExtractor`

In `C:\devel\yt-dlp`, `yt_dlp/extractor/common.py` is 4,202 lines total. The `InfoExtractor` base class spans lines 101–4148 (4,048 lines) and defines 170 direct methods (203 including nested definitions). Every site inherits HTML parsing, regex wrappers, JSON traversal, HLS/DASH/ISM parsing, cookie helpers, auth prompts, download calls, and progress logging.

That coupling creates four concrete problems:

- **Hidden side effects.** An extractor can reach into the downloader, mutate shared caches, print warnings, or prompt for credentials.
- **Heavy startup.** Importing 972 extractor files (941 top-level plus 31 under `youtube/`) takes noticeable time and requires `devscripts/make_lazy_extractors.py` code generation to defer imports.
- **Brittle reuse.** Sharing logic between sites encourages deep inheritance chains rather than explicit composition.
- **Untyped outputs.** Extractors return nested dictionaries whose keys are only verified at runtime.

`yt-dlu` keeps extractors stateless, pure in their dependencies, and small enough to read in one sitting.

---

## 2. Core Interfaces and Capabilities

Every extractor implements one minimal contract in package `extractor`. No base class exists. Extractors receive every external collaborator explicitly through `Dependencies`.

```go
package extractor

import (
	"context"
	"iter"
	"net/url"

	"github.com/TheSlopMachine/yt-dlu/cache"
	"github.com/TheSlopMachine/yt-dlu/challenge"
	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/transport"
)

// Descriptor holds static, side-effect-free metadata used for routing,
// documentation, parity tracking, and `yt-dlu sites`.
type Descriptor struct {
	Name         string
	DisplayName  string
	Description  string
	Hosts        []string // Exact hosts or wildcard suffixes such as "*.vimeo.com".
	Priority     int      // Higher runs first on tie; generic fallback uses math.MinInt.
	Capabilities media.Capabilities
	Tier         ParityTier
	Working      bool
}

// ParityTier classifies site maintenance priority.
type ParityTier uint8

const (
	TierLongTail ParityTier = iota
	Tier3
	Tier2
	Tier1
)

// MatchResult carries pre-parsed identifiers captured during URL matching.
// Match must never allocate network connections or mutate state.
type MatchResult struct {
	Matched bool
	ID      string
	Kind    MatchKind
	Groups  map[string]string
}

type MatchKind uint8

const (
	MatchMedia MatchKind = iota + 1
	MatchCollection
	MatchEmbed
	MatchSearch
)

// Dependencies supplies scoped collaborators for a single Resolve or List call.
// Extractors hold no mutable global state and never reach outside this struct.
type Dependencies struct {
	Transport  transport.Doer
	Cache      cache.Store
	Challenges challenge.ChallengeSolver
	Tokens     challenge.TokenProvider
	Auth       transport.AuthProvider
	ResolveURL func(ctx context.Context, target *url.URL) (*media.Media, error)
}

// Extractor is the single required interface for every site handler.
type Extractor interface {
	Descriptor() Descriptor
	Match(parsedURL *url.URL) MatchResult
	Extract(ctx context.Context, parsedURL *url.URL, match MatchResult, dependencies Dependencies) (*media.Media, error)
}

// CollectionExtractor is an optional capability for playlists, channels, and feeds.
type CollectionExtractor interface {
	Extractor
	List(ctx context.Context, parsedURL *url.URL, match MatchResult, dependencies Dependencies) (*media.Collection, error)
}

// EmbedScanner is an optional capability that detects delegated embeds in HTML.
// Extractors opt in explicitly instead of scanning every site on every page.
type EmbedScanner interface {
	Extractor
	ScanEmbeds(document []byte, pageURL *url.URL) []*url.URL
}

// SearchExtractor is an optional capability for search-prefix URLs.
type SearchExtractor interface {
	Extractor
	Search(ctx context.Context, query string, dependencies Dependencies) iter.Seq2[*media.Media, error]
}
```

### Design Properties

- **No god object.** Helpers live in `extract/*` packages and take explicit inputs.
- **Explicit capabilities.** `media.Capabilities` declares `SupportsPipe`, `NeedsSeek`, `NeedsExternalTool`, `SupportsResume`, `SupportsLive`, `SupportsPlaylist`, `SupportsAuth`, and `Idempotent` (see [03-core-types-and-errors.md](03-core-types-and-errors.md)). Optional interfaces (`CollectionExtractor`, `EmbedScanner`, `SearchExtractor`) and `ChallengeSolver` / `TokenProvider` dependencies advertise the remaining site behaviors.
- **Strict isolation.** `Extract` takes `Dependencies` per call. Extractors are safe for concurrent use across goroutines by construction.
- **No hidden downloads.** `ResolveURL` handles delegated URLs through the registry with a cycle guard and depth limit (default 8).
- **Typed failures.** Extractors return `*media.Error` wrapping sentinels such as `media.ErrNotFound`, `media.ErrAuthRequired`, `media.ErrGeoBlocked`, or `media.ErrDRMProtected`.

### Delegation Without Infinite Loops

When a site wraps another platform (for example, a news article hosting a YouTube embed), it calls `dependencies.ResolveURL(ctx, targetURL)`. The registry tracks visited canonical URLs in the request context and returns `media.ErrProtocol` if a cycle or depth overflow occurs.

---

## 3. URL Routing and Two-Stage Matching

Scanning ~1,700 regexes on every URL wastes CPU and allocates on startup. `yt-dlu` uses a two-stage router inside `extractor.Registry`:

1. **Stage 1: Reverse-label host trie.** Split `parsedURL.Hostname()` on `.`, reverse the labels (`com`, `youtube`, `www`), and walk a compact static trie. Exact hosts and wildcard suffixes (`*.example.com`) resolve in O(label count) with zero regex calls.
2. **Stage 2: Priority-ordered matcher.** Only the small candidate slice returned by the trie (typically 1–3 extractors) runs `Match(parsedURL)`. If a host has no trie entry, only the small global regex fallback bucket runs, followed by `extractor/generic` last.

```mermaid
flowchart TD
    Input["Incoming URL"] --> Parse["Parse and lowercase host"]
    Parse --> Trie["Stage 1: Reverse-label host trie"]
    Trie -->|"Candidates found"| Sort["Order by Descriptor.Priority desc"]
    Trie -->|"No host match"| Fallback["Global regex fallback bucket"]
    Fallback -->|"No match"| Generic["Generic extractor fallback"]
    Sort --> Match["Stage 2: Call extractor.Match(parsedURL)"]
    Match -->|"First MatchResult.Matched = true"| Dispatch["Dispatch to Extract or List"]
    Match -->|"All candidates declined"| Fallback
    Fallback -->|"First MatchResult.Matched = true"| Dispatch
    Generic --> Dispatch
```

### Zero-Allocation Startup

Go compiles extractor packages directly into the binary, so there is no Python import storm. To keep cold start under a few milliseconds even with hundreds of sites:

- **Static registration table.** A `go generate` step (`cmd/gen-registry`) scans `extractor/sites/*` and emits a sorted slice of `Descriptor` structs plus the host-trie index.
- **Lazy factory construction.** Each registry entry stores a `func() Extractor` factory. Compiled regexes inside an extractor compile once on first match via `sync.OnceValues`, never in `init()`.
- **No `init()` side effects.** Packages never register themselves implicitly. Callers construct a `Registry` explicitly with `extractor.NewRegistry(extractor.DefaultEntries())` or pass a subset for minimal embeds.
- **Deterministic tie-breaking.** When two entries share the same `Priority`, the table breaks ties by exact-host specificity first, then lexicographical `Descriptor.Name`.

### Hard Match Rules

- `Match` receives a parsed `*url.URL` and never trims, downloads, or queries DNS.
- `Match` must be pure, panic-free, and safe to call concurrently.
- Regexes used in `Match` are compiled with Go's RE2 engine, guaranteeing linear-time matching with zero catastrophic backtracking (ReDoS).

---

## 4. Composable Extraction Toolkit (`extract/*`)

Instead of 170 helper methods on a base class, `yt-dlu` provides five small L1 packages. Extractors import only the packages they actually need.

| Package | Responsibility | Key Primitives |
| --- | --- | --- |
| `extract/html` | Streaming/DOM HTML helpers over `golang.org/x/net/html` | `Select`, `Attr`, `Text`, `ScriptJSON`, `FindAssignment`, `BaseURL` |
| `extract/jsonpath` | Zero-reflection-panic path traversal over decoded JSON | `Get`, `String`, `Int64`, `Float64`, `Bool`, `Slice`, `Map`, `First` |
| `extract/meta` | Standard page metadata and SSR hydration payloads | `OpenGraph`, `TwitterCard`, `JSONLD`, `NextData`, `NuxtData`, `OEmbed` |
| `extract/manifest` | Parse streaming manifests into `[]media.Format` and `[]media.Subtitle` (pure parsing, no `transport` import) | `ParseHLS`, `ParseDASH`, `ParseISM`, `ProbeContentType` |
| `extract/embed` | Detect common player embeds and iframe targets | `Iframes`, `JWPlayer`, `VideoJS`, `HTML5Media`, `CanonicalURL` |

### Why Each Package Exists

- **`extract/html`** avoids fragile regex scraping over HTML tags. `FindAssignment` handles common `var ytInitialPlayerResponse = {...};` or `window.__STATE__ = {...}` blocks using a balanced-brace scanner instead of brittle lookahead regexes.
- **`extract/jsonpath`** replaces `yt-dlp`'s `traverse_obj` with small, typed accessors that return `(value, bool)` rather than panicking on unexpected shapes.
- **`extract/meta`** unifies metadata found across hundreds of sites (`og:*`, `twitter:*`, schema.org `VideoObject` JSON-LD, Next.js `__NEXT_DATA__`, and Nuxt payloads).
- **`extract/manifest`** delegates HLS (`m3u8`), DASH (`mpd`), and Smooth Streaming (`ism`) parsing to one tested pure-Go package shared by both site extractors and `extractor/generic`.
- **`extract/embed`** centralizes `<iframe>` extraction, JW Player configs, Video.js source arrays, and `<video>`/`<audio>` tags so `extractor/generic` and news sites stay tiny.

### Declarative-First Extractor Sketch

A typical SSR-JSON site extractor fits in roughly 50 lines:

```go
package example

import (
	"context"
	"net/http"
	"net/url"

	"github.com/TheSlopMachine/yt-dlu/extract/jsonpath"
	"github.com/TheSlopMachine/yt-dlu/extract/manifest"
	"github.com/TheSlopMachine/yt-dlu/extract/meta"
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

func (site *Example) Extract(
	ctx context.Context,
	parsedURL *url.URL,
	match extractor.MatchResult,
	dependencies extractor.Dependencies,
) (*media.Media, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		return nil, err
	}
	response, err := dependencies.Transport.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	payload, err := meta.NextData(response.Body)
	if err != nil {
		return nil, &media.Error{
			Kind:      media.ErrProtocol,
			Extractor: "example",
			URL:       parsedURL.String(),
			Message:   "missing __NEXT_DATA__",
			Cause:     err,
		}
	}

	title, _ := jsonpath.String(payload, "props", "pageProps", "video", "title")
	playlistURL, ok := jsonpath.String(payload, "props", "pageProps", "video", "hlsUrl")
	if !ok {
		return nil, &media.Error{
			Kind:      media.ErrNotFound,
			Extractor: "example",
			URL:       parsedURL.String(),
			Message:   "no playable stream URL",
		}
	}

	manifestRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, playlistURL, nil)
	if err != nil {
		return nil, err
	}
	manifestResponse, err := dependencies.Transport.Do(manifestRequest)
	if err != nil {
		return nil, err
	}
	defer manifestResponse.Body.Close()

	formats, subtitles, err := manifest.ParseHLS(manifestResponse.Body, playlistURL)
	if err != nil {
		return nil, err
	}

	return &media.Media{
		ID:        match.ID,
		Extractor: "example",
		WebURL:    parsedURL.String(),
		Title:     title,
		Formats:   formats,
		Subtitles: subtitles,
	}, nil
}
```

---

## 5. Extractor Archetypes

A read-only scan of `C:\devel\yt-dlp\yt_dlp\extractor` counts 972 `.py` files total (945 site/platform modules plus 27 root, `jsc`, and `pot` infrastructure files). Feature prevalence below matches the 945-module classification in [01-yt-dlp-analysis.md](01-yt-dlp-analysis.md); one module often combines multiple traits, so counts overlap.

| Archetype | `yt-dlp` Signal (945 Modules) | How `yt-dlu` Implements It |
| --- | --- | --- |
| **JSON REST / GraphQL API** | `_download_json` / `_call_api` (558), `graphql` (45) | Typed Go request/response structs over `transport.Doer`; optional `extract/jsonpath` for unstable fields. |
| **SSR-JSON / HTML Metadata** | `_download_webpage` (633), `og_search` (200), `ld_json` (57), `__NEXT_DATA__` (55), `__NUXT__` (11) | One HTTP GET fed directly into `extract/meta` and `extract/html`. |
| **Manifest Wrapper** | `m3u8` (458), `mpd` (109), `ism` (14) | Resolves a manifest URL via API or HTML, fetches bytes via `dependencies.Transport`, then delegates parsing to `extract/manifest`. |
| **Signed / Authenticated / DRM** | `drm_check` (33), `login_netrc` (95), `oauth/token` (86) | Uses `transport.AuthProvider` and `CookieJar`. Fails closed with `media.ErrDRMProtected` when encrypted tracks have no legal playable fallback. |
| **Dynamic JS Challenge** | YouTube `jsc` + `pot` (31 files under `youtube/`); only 1 non-YouTube `JSInterpreter` caller (`vk.py`) | Calls `dependencies.Challenges` and `dependencies.Tokens`. See [05-js-runtime-and-challenges.md](05-js-runtime-and-challenges.md). |
| **Collections & Pagination** | `playlist_result` / `PagedList` / `_entries` (343) | Implements `CollectionExtractor`, returning `*media.Collection` with lazy `Items(ctx) iter.Seq2[*media.Media, error]` so callers stop early without fetching all pages. |
| **Live & DVR** | `live_status` / `is_live` (199) | Marks `media.Media` live state and passes dynamic HLS/DASH manifest metadata to `downloader`. |
| **Delegated Embed** | `url_result` / `url_transparent` / `_extract_embed_urls` (423) | Extracts target URLs via `extract/embed` or `EmbedScanner` and resolves them via `dependencies.ResolveURL`. |
| **Generic Fallback** | `generic.py` (1,301 lines) | Last-priority extractor: inspects MIME type/magic bytes (`m3u8`, `mpd`, `ism`, `f4m`, direct media), then runs `extract/embed` and `extract/meta`. |

> **Note on `JSInterpreter` usage:** Three files in `yt-dlp`'s extractor tree import from `jsinterp.py`. `twitter.py` imports only `js_number_to_string`, and `xhamster.py` imports only `int_to_int32`. Only `vk.py` instantiates `JSInterpreter` directly to run a small `salt()` snippet.

### Lazy Collection Pagination

Eagerly loading a 5,000-video channel wastes requests and memory. `CollectionExtractor.List` returns a `*media.Collection` whose iterator yields items page by page and honors `ctx.Done()`:

```go
func (site *Example) List(
	ctx context.Context,
	parsedURL *url.URL,
	match extractor.MatchResult,
	dependencies extractor.Dependencies,
) (*media.Collection, error) {
	fetchPage := func(pageCtx context.Context, cursor string) ([]*media.Media, string, error) {
		return site.fetchPage(pageCtx, match.ID, cursor, dependencies.Transport)
	}
	return media.NewCollection(
		match.ID,
		"example",
		parsedURL.String(),
		fetchPage,
	), nil
}
```

If a CLI user passes `--limit 5` or closes a pipe early, `yield` returns `false` and pagination stops immediately after the first page.

---

## 6. Platform Parity Pipeline

`C:\devel\yt-dlp\supportedsites.md` lists 1,735 entries backed by 972 Python files. Porting them blindly copies obsolete hacks, dead domains, and bugs. `yt-dlu` uses a five-stage spec-driven pipeline.

```mermaid
flowchart LR
    Ref["Read-only yt-dlp reference"] --> Spec["1. Spec Extraction Table"]
    Spec --> Tier["2. Classify Tier and Archetype"]
    Tier --> Impl["3. Native Go or Recipe Port"]
    Impl --> Cassette["4. Recorded HTTP Cassette Test"]
    Cassette --> Matrix["5. Parity Registry Matrix"]
```

### Stage Breakdown

1. **Spec extraction table.** For each active site, record only facts: canonical URL patterns, API endpoints, required headers/cookies, auth flow, manifest type, pagination cursor, and known geo/DRM behavior. Do not translate Python control flow line by line.
2. **Tier classification.** Prioritize sites by real usage and maintenance load:
   - **Tier 1 (Flagship):** High-traffic global platforms requiring dedicated live smoke checks and fast breakage response (for example: YouTube, Vimeo, Twitch, X/Twitter, TikTok, Instagram, Reddit, SoundCloud, Bilibili, Dailymotion).
   - **Tier 2 (Major Global):** Broadcast networks, education, podcasts, code/media hosts, and major regional platforms with stable APIs or manifests.
   - **Tier 3 (Niche / Regional):** Smaller sites with working recorded cassettes and best-effort community maintenance.
   - **Long-Tail:** Simple SSR-JSON, OpenGraph, JSON-LD, or direct manifest sites. Many work automatically via `extractor/generic` without a dedicated file.
3. **Implementation choice.** Complex, stateful, authenticated, or challenge-backed sites become native Go packages under `extractor/sites/<site>`. Simple long-tail sites evaluate first against `extractor/generic`, then declarative recipes (Section 7).
4. **Recorded HTTP cassettes.** Every ported extractor ships with sanitized HTTP fixture recordings in `ytdlutest` so PR CI verifies extraction deterministically with zero live network flakiness.
5. **Parity matrix.** A machine-readable `extractors/parity.json` (generated from `Descriptor` metadata and test status) tracks each site as `generic`, `recipe`, `go`, `partial`, `drm-only`, or `dead`.

### Rules When Porting

- Drop dead domains and Flash/RTMP-only legacy code paths unless actively used.
- Replace ad-hoc regex HTML scraping with `extract/html` and `extract/meta`.
- Convert silent fallbacks (`except Exception: pass`) into explicit `*media.Error` values or typed warnings on `media.Event`.
- Verify every header requirement against real fixtures instead of copying outdated user-agent strings.

---

## 7. Trade-Off Analysis: Compiled Go vs `gopher-lua` vs WASM / External Plugins

`yt-dlu` evaluated three ways to run extractors, including sibling library `github.com/TheSlopMachine/gopher-lua` (`v1.2.0`), which adds uncatchable `Options.MemoryLimit` accounting and `SetContext(ctx)` cancellation.

| Dimension | Compiled Go Extractors | `gopher-lua` Scripts (`v1.2.0`) | WASM / External Subprocess Plugins |
| --- | --- | --- | --- |
| **Security & Isolation** | Trusted code in binary; reviewed at build time; no dynamic code loading. | Strong sandbox: omit `os`/`io`/`loadlib`; enforce `Options.MemoryLimit` (uncatchable by `pcall`/`xpcall`) and `SetContext(ctx)` timeouts. | High isolation (WASM linear memory or OS process), but complex host ABI and IPC surface. |
| **Memory Limits** | Bounded by Go runtime and HTTP response caps. | Exact live-heap cap via `MemoryLimitError` per VM state. | Strong per-module cap (WASM) or OS limit (subprocess). |
| **Startup Latency** | Sub-millisecond (static trie + lazy factories). | ~1–3 ms per VM pool init; bytecode precompilation helps. | 10–100+ ms for WASM compilation or process spawn per invocation. |
| **Update Velocity** | Requires binary release (mitigated by `lifecycle` self-update). | Hot-updatable script bundle signed with SHA-256 checksums; zero recompile. | Hot-updatable, but cross-platform binary/WASM distribution adds friction. |
| **Debugging & Tooling** | Native Go tests, `-race`, fuzzing, Gremlins mutation testing, stack traces. | Separate Lua test runner, weaker typing, harder refactoring across 100+ scripts. | Hardest debugging across ABI boundary; poor stack traces. |
| **Binary Size Impact** | Tiny (~10–25 KB per Go extractor). | Moderate (+~0.5–1 MB for pure-Go VM). | Large (+several MB for WASM runtime) or requires external tooling. |
| **Ecosystem Fit** | Matches pure-Go, CGo-free, single-binary design. | Reuses sibling repo `gopher-lua` cleanly if needed. | Breaks single-binary simplicity and complicates Windows/FreeBSD builds. |

### Recommendation

1. **Primary (Default): Compiled Go extractors.** All Tier 1, Tier 2, and complex Tier 3 sites live as native Go packages under `extractor/sites/<site>` (with YouTube in `extractor/youtube`). Go gives maximum type safety, native `-race` and mutation testing, zero runtime surprises, and instant startup.
2. **Long-Tail First Line: Smart `extractor/generic`.** A strong generic extractor using `extract/meta`, `extract/embed`, and `extract/manifest` covers hundreds of simple sites with zero per-site code.
3. **Optional Future Extension (`extractor/lua`, build-tagged or opt-in): Sandboxed `gopher-lua` `v1.2.0` recipes.** For rapid hotfixes on simple Tier 3 / long-tail sites between binary releases, an opt-in `extractor/lua` package can execute signed, checksum-verified Lua 5.1 scripts with:
   - `SkipOpenLibs: true` (expose only safe `base`, `string`, `table`, `math`, plus narrow host functions for HTTP GET within allowed domains, JSON decode, and `extract/meta`).
   - `Options.MemoryLimit` (for example, 16 MiB per invocation).
   - `SetContext(ctx)` timeout (for example, 10 seconds per script).
   - Never enabled for Tier 1 sites or arbitrary untrusted remote URLs.
4. **Avoid: Mandatory WASM or arbitrary subprocess plugins in core.** They add ABI complexity, cold-start latency, and supply-chain risk with little benefit when Go cross-compilation and `lifecycle` self-update already ship fast releases.

> **Decision summary:** Compiled Go is the backbone. `extractor/generic` absorbs the long tail. `gopher-lua` stays an optional, explicitly enabled extension rather than a mandatory runtime dependency.

---

## 8. Anti-Patterns Intentionally Avoided

| Anti-Pattern | Why It Hurts | `yt-dlu` Rule |
| --- | --- | --- |
| **God-object base class** | Forces every site to depend on unrelated I/O, auth, and downloaders. | One 3-method `Extractor` interface plus optional capability interfaces. |
| **Implicit `eval` / arbitrary JS** | Security vulnerability and hidden runtime failures. | Route dynamic site challenges exclusively through `challenge.ChallengeSolver` (see doc 05). |
| **Shared mutable extractor state** | Data races under concurrent playlist/batch resolution. | Stateless structs; per-call `Dependencies` and context-scoped caches. |
| **Hidden network calls in `Match`** | Slows URL routing and causes side effects during `info` or dry runs. | `Match` is pure string/URL inspection only. |
| **Global `init()` registration** | Breaks tree-shaking, complicates isolated tests, and hides load order. | Explicit `extractor.Registry` construction with generated static table. |
| **Silent error swallowing** | Users see "no formats found" instead of auth, geo, or DRM causes. | Return typed `*media.Error` with actionable `Hint` text. |
| **Unbounded regex backtracking** | Malicious URLs or pages hang the process. | Go RE2 only; cap HTML/JSON body reads via `transport` limits. |
| **Eager full-playlist fetching** | Wastes bandwidth and memory on large channels. | Lazy `iter.Seq2[*media.Media, error]` streams with early-stop support. |
