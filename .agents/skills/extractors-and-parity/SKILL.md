---
name: extractors-and-parity
description: Adding, fixing, or auditing yt-dlu site extractors, generic extraction, Lua recipes, ytdlutest cassettes, and yt-dlp parity checks.
---

# Extractors and Parity

Use this skill when adding a site extractor, fixing broken URL matching or extraction, writing `ytdlutest` cassette tests, working on sandboxed `extractor/lua` recipes, or measuring coverage with `cmd/yt-dlu-parity`.

## Core Contract

Every extractor implements `extractor.Extractor` and stays completely stateless:

- `Name() string`: stable lowercase identifier.
- `Capabilities() media.Capabilities`: accurate flags (`SupportsPipe`, `SupportsResume`, `SupportsLive`, `SupportsPlaylist`, `SupportsAuth`, `NeedsExternalTool`, `Idempotent`).
- `Match(rawURL string) (extractor.Match, bool)`: pure URL inspection using Go RE2 only. Never perform network calls, DNS lookups, or mutable state updates.
- `Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error)`: receives every collaborator explicitly via `dependencies` (`Transport`, `Cache`, `ChallengeSolver`, `TokenProvider`, `Events`, `Resolve`, `MaxEmbedDepth`).

Optional interfaces:

- `extractor.CollectionExtractor`: lazy `media.NewCollection` backed by `iter.Seq2[*media.Media, error]`. Stop fetching immediately when `yield` returns `false`.
- `extractor.SearchExtractor`: keyword search returning a lazy `*media.Collection`.
- `extractor.EmbedScanner`: explicit HTML embed detection; call `extractor.ResolveEmbed` to guard against cycles and depth overflow.

## Layer and Toolkit Rules

- Import `extract/html`, `extract/jsonpath`, `extract/meta`, and `extract/manifest` as pure parsers. None of them import `transport`.
- Fetch bytes via `extractor.FetchBytes` or `extractor.FetchJSON` with `dependencies.Transport`.
- Attach required playback headers (such as a descriptive `User-Agent`, `Referer`, or client identity) to every returned `media.Format.Headers` slice so `downloader` sends the same headers when streaming bytes.
- Never silently swallow errors. Return structured `*media.Error` values wrapping sentinels (`media.ErrNotFound`, `media.ErrAuthRequired`, `media.ErrGeoBlocked`, `media.ErrDRMProtected`, `media.ErrProtocol`, `media.ErrUnsupported`) with clear `Hint` text.
- Mark DRM-encrypted formats with `DRMProtected: true` and fail closed with `media.ErrDRMProtected` when no legal playable format exists.

## Routing and Registration

- Register new site packages in `extractor/builtin/builtin.go` via `Register(registry *extractor.Registry) error`.
- Keep `generic.Register` **last** in `RegisterAll`.
- Provide exact `Domains` (or wildcard suffixes such as `*.example.com`) in `extractor.SiteInfo` so the reverse-label host trie matches in sub-microsecond time.
- Add a deterministic routing case in `extractor/builtin/builtin_test.go` and update the expected extractor count.

## Reference Extraction (`<yt-dlp-checkout>`)

- Treat any user-provided `<yt-dlp-checkout>` as strictly read-only. Never modify files inside it.
- Extract only factual specs: canonical URL patterns, API endpoints, required headers, auth requirements, pagination cursors, and DRM/geo behavior. Do not translate Python control flow line by line.
- Run parity measurements read-only:
  ```text
  go run ./cmd/yt-dlu-parity -sites <yt-dlp-checkout>/supportedsites.md
  ```
- Use `-format markdown -top-gaps 20` when prioritizing the next batch of site ports.

## Optional Sandboxed Lua Recipes (`extractor/lua`)

- Default to compiled Go packages under `extractor/sites/<site>` for Tier 1, Tier 2, and complex sites.
- Reserve `extractor/lua` for opt-in, simple Tier 3 or long-tail recipes that only need:
  - `SkipOpenLibs: true` (only `base`, `table`, `string`, `math`).
  - `Options.MemoryLimit` (default 16 MiB, uncatchable by `pcall`).
  - `SetContext` timeout (default 10 seconds).
  - Host-allowlisted `http_get`, `json_decode`, and `meta_extract`.
- Never allow Lua recipes to bypass SSRF host allowlists or disable memory/time limits.

## Cassette Testing (`ytdlutest`)

- Every extractor package ships with deterministic `ytdlutest` replay tests (`ModeReplay`). No live network calls in PR CI.
- Record fixtures with automatic redaction (`Authorization`, `Cookie`, `Set-Cookie`, `token`, `sig`, `pot`, `api_key`, etc.). Never commit raw credentials or cookies.
- Call `cassette.AssertAllUsed(t)` to catch stale interactions.
- Run verification before finishing:
  ```text
  go test -count=1 -race ./extractor/...
  go vet ./extractor/...
  ```
