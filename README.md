<div align="center">

# yt-dlu

**Streaming-first media downloader library and CLI for Go.**

[![Go](https://img.shields.io/badge/go-1.27.1-00ADD8?style=flat-square&logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/badge/license-Unlicense-blue?style=flat-square)](LICENSE)
[![Status](https://img.shields.io/badge/status-v0.1.0-2E8B57?style=flat-square)](docs/CHANGELOG.md)
[![Pure Go](https://img.shields.io/badge/build-CGO__ENABLED%3D0-2E8B57?style=flat-square)](docs/design/02-architecture.md)

*Small interfaces. Zero global state. Bounded memory. Public domain.*

</div>

---

## Why yt-dlu

Media downloaders are often built as monolithic command-line scripts first and embedded as libraries second. Over time, untyped dictionaries, global singletons, huge flag surfaces, and mixed output streams make them hard to embed, pipe, and maintain.

`yt-dlu` ("YT Download Utility") reverses that order:

- **Library first.** One clean, concurrency-safe Go module (`github.com/TheSlopMachine/yt-dlu`) owns extraction, format planning, transport, streaming downloads, and media processing.
- **Streaming by default.** Bytes move from the network to your `io.Writer`, `stdout`, or a resumable `.part` file through bounded buffers with real backpressure.
- **Calm CLI.** A focused set of subcommands replaces flag soup. `stdout` carries data only; `stderr` carries progress, warnings, and actionable errors.
- **Single binary.** Default builds are pure Go (`CGO_ENABLED=0`) across 12 OS/arch targets (`10.38–11.80 MiB`) with fast cold startup and low idle memory.
- **Fail closed.** Unsupported DRM, unknown protocols, broken challenge transforms, and invalid configuration return typed errors matched with `errors.Is` and `errors.As`.
- **Public domain.** Released under [The Unlicense](LICENSE).

> **Project status:** `v0.1.0` is implemented across **53 Go packages** (51 tested packages passing `-race`), **29 built-in extractors** (`118 / 1,735` reference entries matched, `6.80%`), **10 canonical download protocols**, sandboxed `extractor/lua` recipes, `transport/proxypool` (`proxypool/v2`), `cmd/yt-dlu-parity`, and **7 native Go fuzz targets**. See [docs/CHANGELOG.md](docs/CHANGELOG.md) and [docs/design/12-roadmap.md](docs/design/12-roadmap.md) for what remains before `v1.0.0`.

---

## Quick Start

### CLI Usage

```sh
# Smart default: downloads the best compatible media
yt-dlu "https://example.com/watch?v=abc"

# Download with archive tracking, metadata sidecar, and proxy pool rotation
yt-dlu get --archive archive.txt --write-info-json --proxy-pool proxies.txt \
  "https://example.com/watch?v=abc"

# Inspect available formats in a clean table
yt-dlu formats "https://example.com/watch?v=abc"

# Inspect metadata as JSON
yt-dlu info --json "https://example.com/watch?v=abc"

# List the 29 built-in extractors or check tools and environment
yt-dlu sites
yt-dlu doctor
```

### Unix Pipes

`stdout` is strictly data. `stderr` is strictly UI and diagnostics.

```sh
# Stream straight into mpv without touching disk
yt-dlu stream "https://example.com/watch?v=abc" | mpv -

# Stream audio only and transcode with ffmpeg
yt-dlu stream -a "https://example.com/watch?v=abc" \
  | ffmpeg -i - -c:a libopus -b:a 128k audio.opus

# Stream playlist metadata as NDJSON into jq
yt-dlu info --jsonl "https://example.com/playlist?list=xyz" \
  | jq -r '[.id, .title, .duration_ms] | @tsv'

# Read URLs from stdin and print final file paths
yt-dlu get --print-path - < urls.txt > downloaded-paths.txt
```

### Go Library

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"

	ytdlu "github.com/TheSlopMachine/yt-dlu"
	"github.com/TheSlopMachine/yt-dlu/media"
)

func main() {
	client, err := ytdlu.New(
		ytdlu.WithConcurrency(4),
		ytdlu.WithMaxMemoryBytes(32<<20),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	stream, err := client.Open(context.Background(), "https://example.com/watch?v=abc",
		ytdlu.WithStreamFormatSelector("bestvideo[height<=1080]+bestaudio/best"),
		ytdlu.WithStreamContainer(media.ContainerMKV),
	)
	if err != nil {
		if errors.Is(err, media.ErrRateLimited) {
			log.Fatalf("rate limited: %v", err)
		}
		log.Fatal(err)
	}
	defer stream.Close()

	written, err := io.Copy(os.Stdout, stream)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Fprintf(os.Stderr, "streamed %d bytes\n", written)
}
```

---

## Architecture

Packages form a strict acyclic DAG. Lower layers never import higher layers, and CLI dependencies (`cobra`, `lifecycle`) stay isolated inside `internal/cli`.

```mermaid
flowchart TB
    CLI["internal/cli and cmd/yt-dlu (cobra + lifecycle)"] --> API["ytdlu.Client (root library API)"]
    API --> DL["downloader (HTTP, HLS, DASH, fMP4, ISM, MHTML, RTMP)"]
    API --> Pipe["pipeline (pure-Go stages, ffmpeg, archive)"]
    API --> Ext["extractor (host trie + 29 built-in sites)"]
    API --> Fmt["format (selector AST and planner)"]
    Ext --> Kit["extract/* (html, jsonpath, meta, manifest)"]
    Ext --> JS["challenge (ChallengeSolver and cache)"]
    Ext --> Lua["extractor/lua (sandboxed gopher-lua)"]
    Ext --> Net["transport (middleware, cookies, auth, proxy)"]
    Net -.-> Pool["transport/proxypool (proxypool/v2)"]
    DL --> Net
    DL --> Kit
    DL --> Tpl["template (safe paths and atomic write)"]
    Pipe --> Tpl
    Net --> Core["media, cache (stdlib only)"]
    Fmt --> Core
    JS --> Core
    Ext --> Core
    DL --> Core
    Pipe --> Core
```

---

## Measured Metrics (`v0.1.0`)

| Metric | Measured | Target / Ceiling |
|---|---|---|
| Binary size (`linux/amd64`, `CGO_ENABLED=0 -trimpath`) | `11.41 MiB` | `<= 18 MiB` / `30 MiB` |
| Binary size (`windows/amd64`, `CGO_ENABLED=0 -trimpath`) | `11.80 MiB` | `<= 18 MiB` / `30 MiB` |
| Release matrix range (12 OS/arch targets) | `10.38–11.80 MiB` | `<= 18 MiB` / `30 MiB` |
| Router lookup (`BenchmarkRegistryMatch`) | `871.2 ns/op` (`360 B/op`, `4 allocs/op`) | `<= 50 µs` / `200 µs` |
| Cold start (`yt-dlu version`, Windows 20-run median) | `19.58 ms` | `<= 15 ms` / `30 ms` |
| Test suite (`go test -count=1 -race ./...`) | `51 / 51` tested packages pass | `100%` |
| Reference parity (`yt-dlu-parity`) | `118 / 1,735` (`6.80%`, 29 extractors) | Expand in `v1.0.0` |

---

## Design Documents

Every architectural decision is specified in `docs/design/`:

| # | Document | Summary |
|---|---|---|
| 00 | [Overview](docs/design/00-overview.md) | Vision, manifesto, goals, non-goals, personas, glossary |
| 01 | [yt-dlp Analysis](docs/design/01-yt-dlp-analysis.md) | Read-only analysis of `yt-dlp`: counts, archetypes, lessons |
| 02 | [Architecture](docs/design/02-architecture.md) | Layer DAG, Go package layout, request flow, public API |
| 03 | [Core Types and Errors](docs/design/03-core-types-and-errors.md) | Domain model, format selector AST, typed errors, JSON stability |
| 04 | [Extractors](docs/design/04-extractors.md) | `Extractor` interface, URL routing, toolkit, parity pipeline |
| 05 | [JS Runtime and Challenges](docs/design/05-js-runtime-and-challenges.md) | `ChallengeSolver`, player caching, JS backends, sandbox limits |
| 06 | [Networking and Auth](docs/design/06-networking-and-auth.md) | `Transport`, middleware, `proxypool/v2`, cookies, auth, cache |
| 07 | [Streaming and Downloaders](docs/design/07-streaming-and-downloaders.md) | Backpressure, reorder buffer, HTTP/HLS/DASH/live engines |
| 08 | [Media Pipeline and Muxing](docs/design/08-media-pipeline-and-muxing.md) | Inline vs file stages, pure-Go paths, `ffmpeg` pipe muxing, archive |
| 09 | [CLI and UX](docs/design/09-cli-and-ux.md) | Command tree, flags, Unix pipes, TTY output, exit codes, i18n |
| 10 | [Configuration and Lifecycle](docs/design/10-configuration-and-lifecycle.md) | `lifecycle` integration, dotenv schema, migrations, paths, `doctor` |
| 11 | [Testing, Mutation, and CI](docs/design/11-testing-mutation-and-ci.md) | Cassettes, fuzzing, Gremlins mutation testing, CI and releases |
| 12 | [Roadmap](docs/design/12-roadmap.md) | Milestones M0–M5, parity tiers, budgets, measured status |

---

## Development

Standard developer loop (uses native `go`, `make`, and `git`):

```sh
make check-go                            # gofmt check, cross-OS go vet, unit tests
make go-test-race                        # tests with the race detector
make mutation-test MUTATION_DIFF=HEAD~1  # Gremlins mutation testing on changed files
make build                               # build bin/yt-dlu with CGO_ENABLED=0
go run ./cmd/yt-dlu-parity -sites path/to/supportedsites.md
```

---

## Testing and Quality

- **Offline PR CI.** Extractors are tested against sanitized recorded HTTP cassettes via `ytdlutest` — zero flaky live network calls.
- **Cross-platform matrix.** Validation runs `go vet` for Linux, macOS, FreeBSD, and Windows and executes tests on Linux, macOS, and Windows plus `-race` on Linux.
- **Fuzzing.** 7 native Go fuzz targets protect manifest parsers (`m3u8`, `mpd`), format selectors, output templates, URL routing, cookie parsing, and HTML metadata extraction (`fuzz.yml`).
- **Mutation testing.** [Gremlins](https://github.com/go-gremlins/gremlins) `v0.8.0` runs diff-scoped checks on pushes and full sweeps weekly in CI (`mutation.yml`), targeting 75%+ efficacy across core logic (80%+ on L0/L1).
- **Reproducible releases.** Tag pushes gate on validation and mutation testing, build 12 OS/arch targets with `CGO_ENABLED=0 -trimpath`, verify SHA-256 checksums, attach SLSA provenance, and publish immutable draft-then-live GitHub releases.

---

## Roadmap Snapshot

| Milestone | Focus | Status |
|---|---|---|
| **M0** | Foundation, CI skeletons, and complete design specification | Done (`4abd762`) |
| **M1** | Core engine, progressive HTTP streaming, CLI + `lifecycle` | Done (`b19a719`) |
| **M2** | HLS/DASH/fMP4/ISM/MHTML/RTMP, `pipeline` + `ffmpeg` pipe muxing, archive, fuzzing | Done (`b19a719`) |
| **M3** | `challenge` solver, YouTube extractor, Tier 1 platforms | Done (`b19a719`) |
| **M4** | 12 Tier 2 platforms, `extractor/lua`, `transport/proxypool`, `yt-dlu-parity` | Done (`638a3c6`) |
| **M5** | `v0.1.0` baseline verified; remaining `v1.0.0` parity, CI gates, and `llm-packages` | In progress |

See [docs/design/12-roadmap.md](docs/design/12-roadmap.md) for exit criteria, parity tiers, performance budgets, and risk mitigations.

---

## License

This project is released into the public domain under [The Unlicense](LICENSE).
