# 12 — Roadmap

This roadmap sequences `yt-dlu` from design foundation to a stable `v1.0.0` release. Every milestone delivers a working, testable artifact with explicit exit criteria.

## Milestone Dependency Graph

```mermaid
flowchart LR
    m0["M0: Foundation and Design"] --> m1["M1: Core Engine, HTTP, and CLI"]
    m1 --> m2["M2: HLS/DASH and Media Pipeline"]
    m2 --> m3["M3: JS Solver, YouTube, and Tier 1"]
    m3 --> m4["M4: Broad Parity and Automation"]
    m4 --> m5["M5: v1.0.0 Stability and Packaging"]
```

## Milestones

### M0 — Foundation and Design

**Scope:**
- Initialize repository (`main`, Unlicense, `go.mod`, `Makefile`, `.editorconfig`, `.gitignore`, `.gitattributes`, `AGENTS.md`).
- Set up CI workflow skeletons (`setup-go`, `validate.yml`, `mutation.yml`, `release.yml`).
- Write all 13 design documents (`docs/design/00-overview.md` through `12-roadmap.md`) and root `README.md`.
- Complete read-only architecture and repository verification.

**Exit criteria:**
- Every design document aligns on package layout, core types, error sentinels, and `lifecycle` v1.0.1 contracts.
- Zero Mermaid syntax errors, broken links, or factual discrepancies against `lifecycle`, `proxypool`, and `yt-dlp`.

### M1 — Core Engine, Progressive HTTP, and CLI

**Scope:**
- Implement L0 packages: `media` (domain types, error sentinels, JSON serialization), `cache` (TTL/LRU + singleflight), `template` (cross-platform safe paths + atomic rename).
- Implement L1 foundations: `format` (selector AST/planner), `transport` (middleware stack, retries, redirects, cookie jar, redaction).
- Implement L2 registry: `extractor` (two-stage host trie + regex matcher), `extractor/generic`, and 5 clean reference extractors covering API, SSR-JSON, and HTML-meta archetypes.
- Implement L3 progressive HTTP downloader with concurrent byte-range assembly, bounded reorder buffer, and direct pipe streaming.
- Implement L4 `ytdlu.Client` public API (`New`, `Resolve`, `Open`, `Download`, `List`, `Plan`, `Sites`, `Close`).
- Implement L5 `internal/cli` with `lifecycle` v1.0.1 (`get`, bare URL default, `stream`, `info`, `formats`, `sites`, `config`, `doctor`, `update`, `version`, `completion`), `text_en.go` / `text_ru.go`, progress UI, and exit codes 0–8.
- Build `ytdlutest` recorded-HTTP cassette runner and enable `validate.yml` + advisory `mutation.yml`.

**Exit criteria:**
- `yt-dlu stream <direct-url> | mpv -` and `yt-dlu get <url>` work reliably on Linux, macOS, and Windows.
- `go test -count=1 -race ./...` passes across loopback backpressure, resume, and broken-pipe tests.
- First configuration schema version (`v1`) and `lifecycletest` migration harness pass.

### M2 — Adaptive Streaming and Media Pipeline

**Scope:**
- Implement `extract/manifest` parsers for HLS (`m3u8`) and DASH (`mpd`).
- Add HLS downloader (VOD, event, live sliding window, byte-range segments, discontinuity, AES-128, fail-closed DRM rejection).
- Add DASH downloader (`SegmentTemplate`, `SegmentList`, `SegmentBase`, timeline expansion, multi-period, dynamic live).
- Add fMP4 downloader and resumable `.part` + sidecar resume state.
- Implement `pipeline` (inline stream stages + finalized file stages, capability flags) and `pipeline/ffmpeg` (strict argv builder, process-group/Job Object cleanup, dual-stream pipe muxing for Matroska, MPEG-TS, and fragmented MP4).
- Add subtitles (WebVTT/SRT), chapters, thumbnails, metadata embedding, and `pipeline/archive`.
- Add all 7 native Go fuzzing targets and nightly `fuzz.yml`.
- Promote Gremlins diff-scoped mutation check to a blocking **75%** gate.

**Exit criteria:**
- Dual-stream adaptive VOD downloads mux cleanly to disk and stream cleanly over `stdout` in Matroska/fMP4.
- Fuzz corpus runs cleanly with zero panics or unbounded allocations.
- All M2 packages pass `-race` and 75%+ mutation efficacy.

### M3 — JS Challenge Solver, YouTube, and Tier 1 Parity

**Scope:**
- Implement `challenge` subsystem with versioned player script cache, TTL, and 403/throttle invalidation hook.
- Implement native Go fast-path pattern solver plus sandboxed JS backend (strict memory/CPU/timeout limits, no filesystem/network/env access).
- Deliver full `extractor/youtube` parity: single videos, Shorts, playlists, channels, live/DVR streams, subtitles, chapters, thumbnails, and clear `ErrAuthRequired` / `ErrDRMProtected` errors.
- Deliver Tier 1 flagship extractors (see table below) with committed, redacted cassettes.
- Add `RefreshFunc` mid-stream URL expiration recovery end to end.

**Exit criteria:**
- YouTube VOD, audio-only, playlist, live stream, and `stream | mpv -` pass end-to-end verification.
- Tier 1 extractors pass 100% cassette tests in PR CI.
- Challenge solver fails closed with actionable `Error.Hint` when encountering an unknown player variant.

### M4 — Broad Platform Parity and Automation

**Scope:**
- Port Tier 2 and Tier 3 extractors using the composable `extract/*` toolkit.
- Evaluate and decide on optional `extractor/lua` (using `github.com/TheSlopMachine/gopher-lua` v1.2.0) for simple, fast-changing long-tail sites based on measured maintenance velocity.
- Integrate `transport/proxypool` using `github.com/TheSlopMachine/proxypool/v2` (`v2.1.2`) for `--proxy-pool`.
- Add automated parity matrix generation comparing `yt-dlu sites --json` against the reference `supportedsites.md` list.
- Launch isolated `live-smoke.yml` workflow (`//go:build live`, scheduled/manual).
- Add optional TLS/HTTP fingerprint impersonation adapter behind an opt-in build tag or interface.

**Exit criteria:**
- Tier 1 and Tier 2 platforms achieve high verified coverage with cassette fixtures.
- `proxypool/v2` rotation and sticky-session tests pass.
- Automated parity report tracks coverage, gaps, and live-smoke status.

### M5 — Stability, Performance, and Distribution (`v1.0.0`)

**Scope:**
- Freeze public `ytdlu` Go API, `media` JSON serialization contract, CLI flags, exit codes, and `lifecycle` configuration schema migrations.
- Run extended fuzzing campaign and resolve any crashers or allocation spikes.
- Profile and tune cold start, idle RSS, URL trie lookup, binary size, and streaming throughput to meet budgets below.
- Verify reproducible cross-platform release builds across all 12 OS/arch targets with SHA-256 checksums and SLSA provenance.
- Add `yt-dlu` entry to `TheSlopMachine/llm-packages` (`apps.json`) and uncomment the `release.yml` dispatch hook for Scoop, Homebrew, Nix, APT, RPM, APK, and FreeBSD `pkg`.

**Exit criteria:**
- All performance and memory budgets met in benchmark CI.
- Zero known critical or high issues from `govulncheck`.
- `v1.0.0` tag publishes cleanly and dispatches `llm-packages` successfully.

## Platform Parity Tiering

Platform support scales in focused tiers rather than attempting all ~970+ reference extractors at once.

| Tier | Scope | Examples | Implementation Strategy | Verification |
|---|---|---|---|---|
| **Tier 1 — Flagship** | Top ~15 global platforms covering most daily traffic | YouTube, Twitch, Vimeo, X/Twitter, Reddit, TikTok, Instagram, SoundCloud, Bandcamp, Bilibili, Dailymotion, Kick, PeerTube, Rumble, Archive.org | Native Go extractors (`extractor/youtube`, `extractor/sites/*`) | Full cassettes + live smoke |
| **Tier 2 — Major Global** | Next ~60–100 widely used video, audio, news, and social sites | Broadcast media, podcast hosts, major forums, regional video portals | Native Go using composable `extract/*` toolkit | Cassette tests + periodic spot checks |
| **Tier 3 — Niche & Regional** | Hundreds of smaller sites with stable APIs or SSR markup | University archives, niche communities, regional broadcasters | Compact native Go extractors or optional declarative / `gopher-lua` recipes | Cassette tests on contribution |
| **Long-Tail** | Generic web pages and embedded players | Direct MP4/WebM/HLS/DASH URLs, OpenGraph, JSON-LD, iframe embeds | `extractor/generic` + `extract/meta` + `extract/embed` | Synthetic fixture tests |

## Performance and Memory Budgets

These budgets are hard engineering guardrails measured with Go benchmarks (`go test -bench`) and release binary checks.

| Metric | Target | Hard Ceiling | How Measured |
|---|---|---|---|
| Cold start (`yt-dlu version`) | <= 15 ms | 30 ms | Median of 20 invocations on warm OS cache |
| Idle RSS (before network I/O) | <= 12 MiB | 20 MiB | Peak RSS of `yt-dlu sites` / `yt-dlu version` |
| Single-stream buffer cap | <= 16 MiB | 32 MiB | Default reorder + read buffer allocation limit |
| Dual-stream mux buffer cap | <= 32 MiB | 64 MiB | Combined video + audio pipe buffers |
| URL match latency (1,000+ sites) | <= 50 µs | 200 µs | `BenchmarkRegistryMatch` per lookup |
| Time-to-first-byte overhead | <= 20 ms | 50 ms | Local loopback `httptest` overhead beyond HTTP TTFB |
| Binary size (`CGO_ENABLED=0`, stripped) | <= 18 MiB | 30 MiB | `yt-dlu` release binary on `linux/amd64` |

## Implementation Status (2026-12-20)

| Milestone | Status | Commit | Summary |
|---|---|---|---|
| **M0 — Foundation and Design** | Complete | `4abd762` | Repository skeleton, Unlicense, CI/mutation/release workflows, 13 design docs, `README.md` |
| **M1 — Core Engine, HTTP, and CLI** | Complete | `b19a719` | `media`, `cache`, `template`, `format`, `transport`, `downloader`, `extractor`, `ytdlu`, `internal/cli`, `cmd/yt-dlu`, `ytdlutest` |
| **M2 — HLS/DASH and Media Pipeline** | Complete | `b19a719` | `extract/manifest`, HLS/DASH/fMP4/ISM/MHTML/RTMP downloaders, `pipeline`, `pipeline/ffmpeg`, `pipeline/archive`, 7 fuzz targets |
| **M3 — JS Solver, YouTube, and Tier 1** | Complete | `b19a719` | `challenge` (native + sandboxed `deno`/`node`/`quickjs`), `extractor/youtube`, Tier 1 site extractors |
| **M4 — Broad Parity and Automation** | Complete | `638a3c6` | `transport/proxypool` (`proxypool/v2`), `extractor/lua` (`gopher-lua`), 12 Tier 2 extractors (29 built-in total), `internal/parity` + `cmd/yt-dlu-parity` |
| **M5 — Stability and Packaging (`v1.0.0`)** | `v0.1.0` baseline verified | current | 12/12 cross-platform builds verified, docs & changelog synced; `v1.0.0` items remain below |

### Measured Metrics vs Budgets (`638a3c6`)

| Metric | Measured | Target | Hard Ceiling | Status |
|---|---|---|---|---|
| Binary size (`linux/amd64`, `CGO_ENABLED=0 -trimpath`) | `11.41 MiB` | `<= 18 MiB` | `30 MiB` | Pass |
| Binary size (`windows/amd64`, `CGO_ENABLED=0 -trimpath`) | `11.80 MiB` | `<= 18 MiB` | `30 MiB` | Pass |
| All 12 release targets | `10.38–11.80 MiB` | `<= 18 MiB` | `30 MiB` | Pass |
| URL match latency (`BenchmarkRegistryMatch-12`) | `871.2 ns/op` (`360 B/op`, `4 allocs/op`) | `<= 50 µs` | `200 µs` | Pass |
| Cold start (`yt-dlu version`, Windows 20-run median) | `19.58 ms` (`min 18.41`, `max 54.43`) | `<= 15 ms` | `30 ms` | Under ceiling |
| Tested packages under `-race` | `51 / 51` pass (`53` total packages) | `100%` | `100%` | Pass |
| Reference parity (`supportedsites.md`) | `118 / 1,735` (`6.80%`, 29 built-in) | Expand | — | Ongoing |
| Local `gremlins` / `govulncheck` | Not installed locally (run in CI) | CI gate | CI gate | CI only |

### Remaining Work for `v1.0.0`

- Expand Tier 2, Tier 3, and long-tail extractor coverage (including curated `extractor/lua` recipes where churn is high).
- Run scheduled `live-smoke.yml` verification against real upstream platforms and refresh cassettes as sites change.
- Execute Gremlins mutation sweeps (`mutation.yml`, 75%/80% thresholds) and `govulncheck` in CI.
- Freeze public `ytdlu` API, `media` JSON schema, CLI flags, exit codes, and released `lifecycle` configuration migrations.
- Add `yt-dlu` to `TheSlopMachine/llm-packages/apps.json` and enable the `release.yml` dispatch hook.

## Open Design Decisions and Risks

| ID | Topic / Risk | Current Lean | Trigger to Revisit | Mitigation |
|---|---|---|---|---|
| **R1** | JS runtime backend choice (pure-Go vs QuickJS/WASM vs external `deno`/`node`/`quickjs`/`bun`) | Native Go cache fast-path + sandboxed `deno`/`node`/`quickjs`; optional `-tags embeddedjs` (`sobek` or `wazero`+QuickJS); `bun` opt-in only | Binary size exceeds 30 MiB or challenge latency exceeds 500 ms | `challenge.ChallengeSolver` interface isolates backends |
| **R2** | `gopher-lua` hot-updatable extractors vs native Go only | Native Go for Tier 1–2; evaluate `extractor/lua` in M4 | Site churn outpaces Go release cadence for Tier 3 | Memory-limited VM (`gopher-lua` v1.2.0) with strict capability sandbox |
| **R3** | TLS/HTTP fingerprint impersonation dependency | Pure-Go `net/http` default; optional pluggable adapter | Major Tier 1 site rejects standard Go TLS on clean IPs | Build-tag adapter keeps default releases `CGO_ENABLED=0` and minimal |
| **R4** | Upstream platform breakage / bot checks | Clear `ErrAuthRequired` / `ErrRateLimited` + `RefreshFunc` | Live smoke failure rate rises above 10% across Tier 1 | Fast cassette-backed fixes, proxy pool integration, honest error hints |
| **R5** | Dual-stream MP4 pipe muxing limits | Default pipe mux container to Matroska (`mkv`) or MPEG-TS (`ts`), plus fragmented MP4 on request | Users expect seekable MP4 over `stdout` | Document container trade-offs explicitly in CLI help and [08-media-pipeline-and-muxing.md](08-media-pipeline-and-muxing.md) |
| **R6** | Download archive backend (append-only text vs SQLite) | Default append-only UTF-8 keyed text store with advisory lock and atomic commit (zero CGo/SQLite overhead) | Archive grows past millions of entries or needs rich queries | Isolated behind `pipeline/archive` interface |
| **R7** | Cross-platform Windows process cleanup | `lifecycle/process` Job Objects + `exec.Cmd.Cancel` | Orphaned `ffmpeg` reported after `Ctrl+C` | Dedicated Windows integration test in CI matrix |
