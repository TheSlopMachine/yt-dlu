# Bugs

This file tracks open bugs, known gaps, external limits, and verified fixes in `yt-dlu`. Keep entries short and factual. Record only verified behavior.

## Status legend

| Status | Meaning |
|---|---|
| `open` | Confirmed defect or unimplemented planned item. |
| `investigating` | Reproduction or root-cause isolation is in progress. |
| `blocked` | Waiting on an external platform change, upstream release, or design decision. |
| `wontfix` | Expected behavior or intentional non-goal (for example, unsupported DRM). |
| `fixed` | Resolved with a regression test or verified check. |

Use sequential identifiers (`BUG-001`, `BUG-002`, ...) and never reuse an ID. Move resolved entries to the Fixed section with their root cause and commit hash.

## Open bugs and known gaps

| ID | Status | Area | Summary |
|---|---|---|---|
| `BUG-001` | `open` | `extractor/youtube`, `transport` | `TVHTML5` `googlevideo` requests return HTTP 403 on `jirQpN2wr9A` (`-f 251`) in repeated `ytdlu.Resolve` runs. |
| `BUG-002` | `open` | `extractor/sites/dailymotion`, `transport` | `cdndirector.dailymotion.com` returns HTTP 403 without a TLS fingerprint impersonation adapter. |
| `BUG-003` | `wontfix` | `extractor/sites/vimeo` | `vimeo.com/76979871` serves DRM streams (`Widevine`/`MSPR 2.0`) and fails closed with `media.ErrDRMProtected`. |
| `BUG-004` | `open` | `transport/cookies_browser.go` | Browser cookie extraction locates and copies stores read-only, without SQLite decryption or `--cookies-from-browser`. |
| `BUG-005` | `open` | `pipeline/ffmpeg` | Windows dual-stream pipe muxing uses loopback TCP (`127.0.0.1:0`) instead of named pipes and `Process.Kill()` instead of Job Objects. |
| `BUG-006` | `open` | `challenge` | No concrete `TokenProvider` (PO token) implementation or `-tags embeddedjs` backend exists yet. |
| `BUG-007` | `open` | `pipeline` | Thumbnail embedding, subtitle container muxing (`mov_text` / `-c:s copy`), chapter filtering, and `SegmentProvider` (SponsorBlock) are not implemented. |
| `BUG-008` | `open` | `extractor` | `extract/embed/`, concrete `EmbedScanner` and `SearchExtractor` implementations, and `cmd/gen-registry` are not implemented. |
| `BUG-009` | `open` | `transport` | `AuthRequest.Extractor` and `AuthRequest.Realm` are always empty; `socks4`/`socks4a` support exists only in `transport/proxypool`. |
| `BUG-010` | `open` | `testing` | Committed `testdata/cassettes/` and `testdata/fuzz/` seed corpus files are absent (tests use inline fixtures and `f.Add`). |

### Details

- **BUG-001 (`open`).** On `https://www.youtube.com/watch?v=jirQpN2wr9A`, `ytdlu.Resolve` with `TVHTML5` hit HTTP 403 (`retries exhausted: maximum CDN URL refresh attempts reached`) in 3 of 3 runs on format `251`. One standalone Go `http.Client` test returned HTTP 200/206 on the same URL shape, and `yt-dlp` downloads at `14.36 MiB/s`. Suspected causes are TLS/HTTP2 fingerprinting or a `TVHTML5` session or header mismatch.
- **BUG-002 (`open`).** Dailymotion CDN endpoints return HTTP 403 without browser-like TLS impersonation. `transport.ImpersonationAdapter` exists, but no concrete adapter or `--impersonate` flag is implemented.
- **BUG-003 (`wontfix`).** DRM circumvention is an explicit non-goal. Vimeo playlists containing `/drm/` (`v2/playlist/drm/cbcs`) are tagged `DRMProtected: true` and fail closed with exit code `4`.
- **BUG-004 (`open`).** `transport/cookies_browser.go` discovers OS browser profile paths and copies files to a private temp directory, then returns `UnavailableBrowserCookieError`. SQLite cookie decryption and CLI wiring remain pending.
- **BUG-005 (`open`).** Unix uses `ExtraFiles` (`pipe:3`) and process-group kills (`Setpgid`/`Kill(-pid)`). Windows uses an ephemeral loopback socket (`127.0.0.1:0`, zero temp files) and `Process.Kill()`. Replacing these with named pipes and Job Objects remains pending.
- **BUG-006 (`open`).** `extractor/youtube` consumes `challenge.TokenProvider`, and `challenge/ejs.go` handles `sig`/`n` transforms via sandboxed external runtimes. No concrete PO token generator or embedded JS build-tag backend exists yet.
- **BUG-007 (`open`).** Audio transcoding (`ExtractAudio`), `ffprobe` inspection (`Probe`), and metadata/chapter embedding (`EmbedMetadata`) are implemented. Thumbnail download/embed, subtitle muxing, chapter filtering, and SponsorBlock hooks remain pending.
- **BUG-008 (`open`).** `extractor/builtin/builtin.go` is maintained manually and handles iframe delegation via `extractor.ResolveEmbed`. Adding `extract/embed/`, concrete `SearchExtractor`/`EmbedScanner` sites, and `cmd/gen-registry` remains pending.
- **BUG-009 (`open`).** `transport.WithAuth` leaves `AuthRequest.Extractor` and `AuthRequest.Realm` empty. Pure-Go `transport.StaticProxyProvider` supports `http`, `https`, `socks5`, and `socks5h`, while `socks4`/`socks4a` live only in `transport/proxypool`.
- **BUG-010 (`open`).** All 7 native Go fuzz targets and extractor cassette tests run deterministically using inline `f.Add` seeds and inline fixture payloads. On-disk `testdata/cassettes/` and `testdata/fuzz/` directories remain optional follow-up work.

## Fixed bugs

| Area | Root cause and fix | Status |
|---|---|---|
| `internal/cli`, `pipeline/ffmpeg`, `downloader/http.go` | Windows broken pipe (`ERROR_BROKEN_PIPE` 109 / `ERROR_NO_DATA` 232) failed to cancel `MuxStreams` feed goroutines and emitted trailing progress spam. Added build-tagged Windows pipe matching, `progressRenderer.Stop()`, immediate `streamCtx` cancellation, `cancelableReader` + `shutdown()` ordering before `command.Wait()`, and canceled-stream guards on progress events. | `fixed` (uncommitted) |
| `extractor/youtube` | `extractPlayerURL` hardcoded `base.js` instead of keeping `/tv`'s `tv-player-ias.js` path, causing HTTP 404 on `sts` fetch and silent fallback to throttled `VISIONOS` (`0.03 MiB/s`). Fixed with `playerPathPattern`. | `fixed` (uncommitted) |
| `transport/middleware.go` | `WithConditionalCache` truncated chunked responses larger than `1 MiB` (`io.LimitReader` closed `response.Body`). Fixed by returning a `multiReadCloser` combining buffered bytes with the original body stream. | `fixed` (uncommitted) |
| `internal/cli/disk_unix.go` | `GOOS=freebsd go vet ./...` failed on `stats.Bavail * uint64(stats.Bsize)` because `Bavail` is `int64` on FreeBSD. Guarded non-positive values and cast both operands to `uint64`. | `fixed` (`e43c565`) |
| `format/select.go` | `MergeNode` could select the same combined format twice (for example `18+18`). Deduplicated tracks by non-empty `Format.ID` and collapsed single combined tracks to `TrackCombined` / `MuxNone`. | `fixed` (`e43c565`) |
| `internal/cli` | 11 CLI flags (`--header`, `--rate-limit`, `--retries`, `--continue`/`--no-continue`, `--verbose`, and 6 collection flags) and 7 config keys were parsed without runtime wiring. Wired all flags, config keys, audio extraction, metadata/chapter embedding, and `doctor` checks. | `fixed` (`e43c565`) |
| `extractor/youtube`, `downloader/http.go` | YouTube `ANDROID`/`IOS` formats lacked matching `User-Agent` in `Format.Headers` and `googlevideo.com` rejected bare/open-ended probes. Propagated client headers, added `challenge/ejs.go`, `tv_samsung` client, and bounded forced-range retry. | `fixed` (`1d4068b`, `72b669b`) |
| `.github/workflows`, `Makefile` | Unsharded Gremlins runs hit `context canceled` and `fuzz.yml` hit SIGPIPE under `set -euo pipefail` with `grep -qx`. Added `.gremlins.yaml`, 8-shard `mutation.yml` with cgroup v2 memory cap, `MUTATION_DEFAULT_PACKAGES`, and buffered `go test -list` output in `fuzz.yml`. | `fixed` (`fadf03d`) |
