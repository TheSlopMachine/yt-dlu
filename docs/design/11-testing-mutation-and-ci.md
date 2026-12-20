# 11 — Testing, Mutation, and CI

`yt-dlu` follows the verification discipline established in `TheSlopMachine/lifecycle`, `proxypool`, and `llm-router`: fast deterministic unit and cassette tests on every push, race detection on Linux, Gremlins mutation testing on core logic, and gated reproducible releases.

## Testing Pyramid

```mermaid
flowchart TB
    live["Live Smoke Harness (scheduled / manual, isolated build tag)"]
    fuzz["Native Go Fuzzing (parsers, templates, selectors, URL router)"]
    e2e["CLI, Pipe, Cancellation, and Race Tests (-race)"]
    cassette["Recorded-HTTP Cassette Tests (ytdlutest, zero live network)"]
    unit["Unit and Table-Driven Tests (media, format, template, cache, extract/*)"]

    unit --> cassette
    cassette --> e2e
    e2e --> fuzz
    fuzz --> live
```

| Layer | Scope | Network | Runs When |
|---|---|---|---|
| Unit & table-driven | `media`, `cache`, `template`, `format`, `extract/*`, `challenge` | None | Every `make check-go` and PR |
| Cassette replay | Extractor tests using recorded HTTP fixtures via `ytdlutest` | None | Every `make check-go` and PR |
| CLI & lifecycle | `lifecycletest.Run`, `RunWithInput`, `Migrations` | None | Every `make check-go` and PR |
| Streaming & race | Backpressure, bounded buffers, broken pipe, `SIGINT`, worker pools | Loopback `httptest` | Every PR (`-race`) |
| Fuzzing | `m3u8`, `mpd`, output templates, format selectors, URL routing, cookies | None | Short seed corpus in PR; nightly fuzz run |
| Mutation testing | Gremlins v0.8.0 against mutated core packages | None | Diff on push/PR; weekly full sweep; tag release |
| Live smoke | Real upstream sites behind `//go:build live` | Live | Scheduled / manual only (never PR CI) |

### Recorded-HTTP Cassette Tests

Pull requests must never depend on live third-party websites.

- `ytdlutest` provides a deterministic replay `transport.Doer` backed by compressed cassette files under `testdata/cassettes/`.
- Cassettes store normalized request matchers (method, host, path, selected query keys) and recorded response headers/bodies.
- A redaction filter strips cookies, `Authorization` headers, API keys, and signed tokens before any cassette is committed.
- A missing cassette entry fails the test immediately rather than falling back to the live network.
- Updating cassettes is explicit via `go test -tags=record ...` run locally by a maintainer.

### Streaming, Pipe, and Cancellation Tests

Using local `httptest.Server` handlers with controlled delays and chunk sizes:

- Verify bounded memory: slow consumers apply backpressure without unbounded goroutine or buffer growth.
- Verify concurrent byte-range assembly preserves exact byte order (checked against SHA-256 of the source fixture).
- Verify mid-stream drops resume from the exact byte offset or retry cleanly without duplicate bytes.
- Verify broken pipe (`io.ErrClosedPipe` / closed OS pipe) cancels upstream requests within a strict deadline and leaves zero leaked goroutines.
- Verify `SIGINT` / context cancellation terminates child `ffmpeg` processes cleanly.
- All concurrency tests execute under `go test -count=1 -race ./...`.

### Fuzzing Targets

Native Go fuzz targets (`go test -fuzz=<Target> -fuzztime=60s`) harden every untrusted parser boundary:

| Target | Package | Input | Invariant |
|---|---|---|---|
| `FuzzParseM3U8` | `extract/manifest` | Arbitrary playlist bytes | No panic; bounded allocations |
| `FuzzParseMPD` | `extract/manifest` | Arbitrary XML bytes | No panic; bounded allocations |
| `FuzzParseSelector` | `format` | Selector expression strings | No panic; valid AST or typed `ErrInvalidInput` |
| `FuzzRenderTemplate` | `template` | Template string + metadata | No path traversal, no null bytes, no Windows reserved names |
| `FuzzMatchURL` | `extractor` | Arbitrary URL strings | No panic; sub-millisecond completion |
| `FuzzParseCookies` | `transport` | Netscape/JSON cookie bytes | No panic; malformed lines rejected cleanly |
| `FuzzParseMeta` | `extract/meta` | Arbitrary HTML documents | No panic; bounded DOM depth |

Seed corpora live in `testdata/fuzz/<Target>/` and run deterministically as normal unit tests during `make go-test`.

### Live Smoke Harness

Platform extractors can drift when upstream sites change HTML or player scripts.

- Live tests live behind the `//go:build live` build tag so `go test ./...` never executes them.
- A dedicated scheduled/manual workflow (`live-smoke.yml`, introduced in M4) checks a curated matrix of Tier 1 URLs and reports regressions in an isolated summary.
- Live smoke failures alert maintainers but never block unrelated pull requests.

## Mutation Testing with Gremlins

`yt-dlu` uses [Gremlins](https://github.com/go-gremlins/gremlins) `v0.8.0` following the exact pattern in `lifecycle`, `proxypool`, and `llm-router`.

### `.gremlins.yaml` Configuration

```yaml
silent: false

unleash:
  integration: false
  timeout-min: 15s
  timeout-coefficient: 5
  workers: 4
  exclude-files:
    - "cmd/.*"
    - "scripts/.*"
    - "ytdlutest/.*"
    - "internal/cli/text_.*"
    - ".*_generated\\.go$"
    - ".*_test\\.go$"

mutants:
  arithmetic-base:
    enabled: true
  conditionals-boundary:
    enabled: true
  conditionals-negation:
    enabled: true
  increment-decrement:
    enabled: true
  invert-negatives:
    enabled: true
  invert-logical:
    enabled: true
  invert-loopctrl:
    enabled: true
```

### Mutated vs Excluded Scope

| Included (High-Value Logic) | Excluded (Glue / Data / Test Harnesses) |
|---|---|
| `media`, `cache`, `template`, `format` | `cmd/yt-dlu` (`main.go` wiring only) |
| `transport`, `challenge` | `scripts/` (build and CI helpers) |
| `extract/html`, `extract/jsonpath`, `extract/meta`, `extract/manifest`, `extract/embed` | `ytdlutest/` (test kit) |
| `extractor` (router, registry, matcher) | `internal/cli/text_en.go`, `text_ru.go` (static text maps) |
| `downloader`, `pipeline`, `pipeline/archive` | `*_generated.go`, `*_test.go` |

### Execution Modes and Thresholds

| Mode | Trigger | Scope | Efficacy Threshold |
|---|---|---|---|
| Diff-scoped | Push to `main` / PR (`MUTATION_DIFF`) | Only changed non-excluded `.go` files | Advisory in M1; **75%** gate in M2+ |
| Weekly full sweep | Cron `0 5 * * 1` (Monday 05:00 UTC) | All default packages (sharded as repo grows) | **75%** overall; **80%** on L0/L1 core |
| Release gate | Tag push (`v*.*.*`, `v*.*`) | Changes since previous release tag (or defaults if first tag) | **75%** gate before publish |
| Manual | `workflow_dispatch` | Explicit `packages`, `diff`, `threshold`, `dry_run` inputs | Caller-specified |

As the extractor catalog grows past ~20 packages, `scripts/mutation` adopts the round-robin sharding pattern from `llm-router` (`MUTATION_PLAN_OUTPUT` and `MUTATION_SHARDS=8`) so CI wall time stays bounded.

Every run uploads `mutation-report.json` (14-day retention) and writes an efficacy table (`Efficacy`, `Mutator coverage`, `Mutants total/killed/lived/not viable/not covered`, `Elapsed`) to `$GITHUB_STEP_SUMMARY`.

## CI and Release Workflows

All workflows reuse `.github/actions/setup-go/action.yml`, which pins `actions/setup-go` by commit SHA (`v7.1.0`), reads the Go version directly from `go.mod`, and caches `go.mod` / `go.sum`.

### Workflow Overview

| Workflow | Trigger | Jobs | Purpose |
|---|---|---|---|
| `.github/workflows/validate.yml` | Push/PR (ignores `docs/**`, `**/*.md`, `.agents/**`), `workflow_call`, manual | `static`, `test` (Linux/macOS/Windows), `race` (Linux) | Formatting, cross-OS `go vet`, unit tests, race detector (no workflow-level concurrency group so callers own concurrency) |
| `.github/workflows/mutation.yml` | Push to `main` on Go/CI changes, weekly cron `0 5 * * 1`, `workflow_call`, manual | `mutation` (diff on push; sweep on cron/manual) | Gremlins `v0.8.0` efficacy checks with cgroup v2 memory cap (half runner RAM, no swap) |
| `.github/workflows/release.yml` | Tag push (`v*.*.*`, `v*.*`), manual dry-run | `previous-release`, `validate`, `mutation`, `prepare`, `build` (12 targets), `publish` | Gated cross-platform release, provenance, package dispatch (fails closed if `./cmd/yt-dlu` has no `.go` files) |
| `.github/workflows/fuzz.yml` (M2+) | Nightly cron, manual | Matrix over fuzz targets | Time-boxed fuzzing regression checks |
| `.github/workflows/live-smoke.yml` (M4+) | Daily/weekly cron, manual | Tier 1 smoke matrix | Isolated upstream drift detection |

### Design-Only Phase Behavior

Before the first `.go` package lands (M0), Makefile targets and CI jobs exit cleanly without failing when no Go source files exist. Once the first package is added in M1, the same targets enforce full formatting, vetting, testing, and mutation gates with zero workflow churn.

### Release Pipeline (`release.yml`)

```mermaid
flowchart LR
    tag["Tag push v*.*.*"] --> prev["previous-release"]
    tag --> val["validate (static + 3-OS test + race)"]
    prev --> mut["mutation (diff since previous tag)"]
    tag --> build["build matrix (12 targets)"]
    val --> pub["publish (tag push only)"]
    mut --> pub
    build --> pub
    pub --> attest["Attest build provenance (SLSA)"]
    attest --> draft["Draft immutable release + checksums.txt"]
    draft --> live["Publish release"]
    live --> pkg["Dispatch TheSlopMachine/llm-packages (enabled in M5)"]
```

Cross-compilation target matrix (matches `PLATFORMS` in `Makefile`, `CGO_ENABLED=0`, `-trimpath`, reproducible `-ldflags`):

| OS | Architectures | Archive Name | Binary Inside Archive |
|---|---|---|---|
| `linux` | `amd64`, `386`, `arm64`, `arm` | `yt-dlu_linux_<arch>.zip` | `yt-dlu` |
| `darwin` | `amd64`, `arm64` | `yt-dlu_darwin_<arch>.zip` | `yt-dlu` |
| `windows` | `amd64`, `386`, `arm64` | `yt-dlu_windows_<arch>.zip` | `yt-dlu.exe` |
| `freebsd` | `amd64`, `386`, `arm64` | `yt-dlu_freebsd_<arch>.zip` | `yt-dlu` |

Release guarantees:

- **Archive contract.** Matches `lifecycle/packaging.AssetName`: binary at archive root, sorted `checksums.txt` with one `<sha256>  <goos>_<goarch>/<archive>` line per archive. `release.VerifyChecksum` matches `path.Base` of the last field in constant time.
- **Reproducible flags.** `CGO_ENABLED=0`, `-trimpath`, `-ldflags "-s -w -buildid= -X main.Version=... -X main.GitCommit=... -X main.BuildTime=..."`.
- **Immutable release flow.** Uploads assets to a draft release first (`softprops/action-gh-release`), then publishes with `gh release edit --draft=false` so immutable releases never fail mid-upload.
- **Provenance.** Generates GitHub build provenance attestations (`actions/attest-build-provenance`) for every zip artifact.
- **Package distribution.** Prepared dispatch hook (`gh api repos/TheSlopMachine/llm-packages/dispatches -f event_type=release` using `PACKAGES_DISPATCH_TOKEN`) stays commented until `yt-dlu` is added to `llm-packages/apps.json` in M5, after which Scoop, Homebrew, Nix, APT, RPM, APK, and FreeBSD `pkg` update automatically.

## Supply-Chain Hygiene

- **Pinned actions.** Pin every third-party GitHub Action to a full commit SHA with a trailing version comment (matching `llm-router`).
- **Least privilege.** Default workflow `permissions: {}`; grant `contents: read` per job and `contents: write`, `id-token: write`, `attestations: write` exclusively to `publish`.
- **No leaked credentials.** Set `persist-credentials: false` on `actions/checkout`.
- **Pure Go core.** Default builds keep `CGO_ENABLED=0` and a minimal dependency graph.
- **Vulnerability scanning.** Run `govulncheck ./...` and `go mod verify` in CI once Go packages land.
- **Dependency updates.** Group routine module and action bumps via Dependabot or Renovate with full CI validation.

## Local Developer Loop

Standard targets in `Makefile`:

```sh
# Fast local gate: gofmt check, cross-OS go vet, unit tests
make check-go

# Concurrency and race detector
make go-test-race

# Mutation test only files changed since HEAD~1
make mutation-test MUTATION_DIFF=HEAD~1

# Build local binary
make build
```

Rules for local verification:

- On Windows, run native Scoop-installed `make`, `go`, and `git`. Do not invoke WSL `bash.exe` for routine Go checks.
- **Never pipe long-running commands** (`go test`, `make check-go`, `make mutation-test`, `make build`) into `head`, `tail`, `grep`, or similar filters. Run them directly or redirect output to a file so exit codes and failure context are never lost.
