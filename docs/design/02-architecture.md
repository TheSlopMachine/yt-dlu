# Architecture and Package Layout

`yt-dlu` uses a strict, six-layer directed acyclic graph (DAG) with idiomatic top-level Go library packages, a root facade package (`ytdlu`), and CLI/lifecycle concerns isolated under `internal/cli`.

This document defines the layers, exact package layout, import rules, request flow, sibling library boundaries, and public Go API sketches.

---

## Layered Architecture and Dependency DAG

Dependencies flow strictly downward. A lower layer never imports a higher layer. Sibling subsystems in the same layer stay decoupled unless explicitly listed below.

```mermaid
flowchart TB
    L5B["cmd/yt-dlu (Thin Binary Entrypoint)"]
    L5A["internal/cli (cobra + lifecycle Host)"]
    L4["ytdlu (Root Public Library Facade)"]
    L3A["downloader (Streaming Engine + Protocols)"]
    L3B["pipeline (Stages + ffmpeg + Archive)"]
    L2["extractor (Router + Sites + Optional Lua)"]
    L1A["format (Selector AST + StreamPlan)"]
    L1B["transport (HTTP + Middleware + Cookies + Auth)"]
    L1C["challenge (ChallengeSolver + Plan Cache)"]
    L1D["extract/* (HTML, JSON, Meta, Manifest, Embed)"]
    L0A["media (Domain Types + Sentinel Errors)"]
    L0B["cache (Bounded TTL / LRU + Singleflight)"]
    L0C["template (Safe Output Paths + Atomic Write)"]
    EXT_P["transport/proxypool (proxypool/v2 Adapter)"]
    EXT_L["extractor/lua (Optional gopher-lua Adapter)"]

    L5B --> L5A
    L5A --> L4
    L5A --> L0A
    L5A --> L1A
    L5A --> L1B
    L5A --> L2
    L5A --> L3B

    L4 --> L3A
    L4 --> L3B
    L4 --> L2
    L4 --> L1A
    L4 --> L1B
    L4 --> L1C
    L4 --> L0A
    L4 --> L0B
    L4 --> L0C

    L3A --> L1B
    L3A --> L1D
    L3A --> L0C
    L3A --> L0A

    L3B --> L0C
    L3B --> L0A

    L2 --> L1B
    L2 --> L1C
    L2 --> L1D
    L2 --> L0B
    L2 --> L0A

    EXT_L --> L2
    EXT_L --> L0A
    EXT_P --> L1B

    L1A --> L0A
    L1B --> L0B
    L1B --> L0A
    L1C --> L0B
    L1C --> L0A
    L1D --> L0A
```

### Layer Table

| Layer | Packages | May import | Never imports |
|---|---|---|---|
| **L0 — Leaf** | `media`, `cache`, `template` | Go standard library only | Any internal package or third-party module |
| **L1 — Primitives** | `format`, `transport`, `challenge`, `extract/*` | L0 (and `transport/proxypool` imports `proxypool/v2`) | L2, L3, L4, L5, `cobra`, `lifecycle` |
| **L2 — Extraction** | `extractor`, `extractor/youtube`, `extractor/generic`, `extractor/sites/*`, optional `extractor/lua` | L0, L1 (and `extractor/lua` imports `gopher-lua`) | L3, L4, L5, `cobra`, `lifecycle` |
| **L3 — IO & Media** | `downloader`, `pipeline`, `pipeline/ffmpeg`, `pipeline/archive` | L0, L1 (`transport`, `extract/manifest`) | L2 (`extractor`), sibling in L3, L4, L5, `cobra`, `lifecycle` |
| **L4 — Facade** | Root package `ytdlu` | L0, L1, L2, L3 | L5 (`internal/cli`), `cobra`, `lifecycle` |
| **L5 — Host** | `internal/cli`, `cmd/yt-dlu` | L0–L4, `github.com/spf13/cobra`, `github.com/TheSlopMachine/lifecycle` | Nothing imports L5 |
| **Test Kit** | `ytdlutest` | L0, L1 (`transport`) | L2–L5 (except inside external `_test` packages) |

---

## Repository and Package Layout

```text
yt-dlu/
  client.go               # Root package ytdlu: Client, New, Option, Resolve, List, Open, Download, Plan, Sites, Close
  options.go              # Functional options for Client, StreamOption, DownloadOption
  stream.go               # High-level Stream handle bridging downloader, refresh hook, and inline pipeline stages
  result.go               # Result summary returned by Download
  media/                  # L0: Immutable domain model, Capabilities, Event, Progress, sentinel & *media.Error
  cache/                  # L0: Bounded TTL/LRU cache interface, memory/disk stores, singleflight coalescer
  template/               # L0: Safe output path templates, Windows reserved names, Unicode normalization, atomic write
  format/                 # L1: Format selector grammar, AST, evaluator, StreamPlan builder
  transport/              # L1: Transport, Doer, Middleware, CookieJar, AuthProvider, ProxyProvider, ClientProfile
    proxypool/            # Optional adapter wrapping github.com/TheSlopMachine/proxypool/v2
  challenge/              # L1: ChallengeSolver interface, player script cache, plan cache, fallback chain
  extract/                # L1: Composable, stateless extraction toolkit
    html/                 # HTML tokenization and selector helpers
    jsonpath/             # Lightweight JSON traversal helpers
    meta/                 # OpenGraph, Twitter Card, JSON-LD, __NEXT_DATA__, Nuxt payload parsers
    manifest/             # HLS (m3u8), DASH (mpd), and ISM manifest parsers
    embed/                # Iframe and delegated embed URL discovery
  extractor/              # L2: Extractor interface, Matcher, Dependencies, Registry, two-stage URL router
    youtube/              # Flagship YouTube extractor family
    generic/              # Generic fallback extractor
    sites/                # One subpackage per platform group or site
    lua/                  # Optional sandboxed recipe runner (evaluated against gopher-lua v1.2.0)
  downloader/             # L3: Downloader interface, Registry, StreamReader, RefreshFunc, reorder buffer, protocols
  pipeline/               # L3: Stage, Processor, pure-Go fast paths (container probe, fMP4 concat, captions, sidecar)
    ffmpeg/               # Strict argument-slice adapter for ffmpeg and ffprobe (zero shell interpolation)
    archive/              # Persistent download deduplication archive
  ytdlutest/              # Exported test helpers: HTTP cassette transport, fixtures, golden domain assertions
  internal/
    cli/                  # L5: ONLY package importing cobra and lifecycle; commands, TTY/JSON output, exit codes, text
      root.go             # lifecycle.New("yt-dlu") wiring and cobra command tree construction
      text_en.go          # English translation catalog
      text_ru.go          # Russian translation catalog
  cmd/
    yt-dlu/
      main.go             # ~15-line entrypoint passing build ldflags to internal/cli.Execute
  docs/
    design/               # Design specification (00 through 12)
```

### Why This Layout

- **Top-level library packages instead of `pkg/`.** Go modules already expose exported packages cleanly. Adding a `pkg/` prefix creates longer import paths with no compiler enforcement benefit. This layout matches sibling repository `github.com/TheSlopMachine/lifecycle`.
- **Thin root package `ytdlu`.** Library embedders import `github.com/TheSlopMachine/yt-dlu` and get a complete, ergonomic API immediately. Advanced callers can import subpackages like `media`, `format`, `transport`, or `extractor` directly when customizing components.
- **`internal/cli` shields the library.** Putting all CLI commands, terminal formatting, `cobra`, and `lifecycle` under `internal/cli` guarantees no downstream Go module accidentally depends on CLI internals.
- **No `common` or `util` junk drawer.** Every package owns one concept with a clear noun name.

---

## Strict Boundary Rules

1. **Lower never imports higher.** Enforced by code review and a CI import-graph check once Go packages land.
2. **`downloader` never imports `extractor`.** When a signed CDN URL expires mid-stream, `downloader` invokes a narrow callback (`downloader.RefreshFunc`) injected by `ytdlu.Client`. That keeps protocol downloaders reusable standalone and completely free of site logic.
3. **`pipeline` never imports `downloader` or `extractor`.** Inline stages transform an `io.Reader`; finalized stages operate on local file paths.
4. **`ytdlu` never reads global process state.** No `os.Getenv`, no `os.Stdin`/`os.Stdout`/`os.Stderr`, no `http.DefaultClient`, no `init()` registration side effects. Callers inject dependencies explicitly or accept deterministic defaults constructed inside `New`.
5. **`cobra` and `lifecycle` live strictly in `internal/cli`.** Matching `lifecycle`'s discipline, `internal/cli/root.go` is the sole file that builds the `cobra` command tree and wires `lifecycle.New("yt-dlu")`. Subcommand logic receives typed inputs and explicit `io.Reader`/`io.Writer` streams, so CLI behavior is straightforward to unit test.
6. **Optional heavy adapters sit in subpackages.** `transport/proxypool` and `extractor/lua` never leak third-party transitive requirements into packages that do not import them.

---

## Separation of Concerns

| Concern | Owner | Explicitly excluded |
|---|---|---|
| Public library API and orchestration | `ytdlu` (root) | Flag parsing, terminal colors, `os.Exit`, global registries |
| Immutable domain types and error contracts | `media` | Network I/O, disk I/O, formatting for terminals |
| Format selection language | `format` | Downloading, probing remote servers |
| HTTP execution, retries, proxies, cookies, auth | `transport` | HTML parsing, site URL matching, media muxing |
| Dynamic script challenge execution | `challenge` | Cookie storage, HTTP orchestration, site metadata mapping |
| Mapping URLs and remote responses to `media.Media` | `extractor` | Writing files, rendering progress bars, invoking `ffmpeg` |
| Fetching media bytes with bounded memory | `downloader` | Choosing formats, site scraping, printing progress |
| Transforming, muxing, tagging, and archiving artifacts | `pipeline` | Site API calls, CLI prompting |
| CLI UX, config migrations, self-update, exit codes | `internal/cli` | Direct protocol parsing or site extraction logic |

---

## End-to-End Request Flow

This sequence shows a single `yt-dlu stream <url>` (or `client.Open(ctx, rawURL)`) execution from input to streamed bytes.

```mermaid
sequenceDiagram
    participant Caller as Caller (internal/cli or Go App)
    participant Client as ytdlu.Client
    participant Router as extractor.Registry
    participant Site as extractor (Site)
    participant Solver as challenge.ChallengeSolver
    participant Net as transport.Transport
    participant Planner as format.Select
    participant DL as downloader.Downloader
    participant Pipe as pipeline (Inline Stages)

    Caller->>Client: Open(ctx, rawURL, options...)
    Client->>Router: Match(parsedURL)
    Router-->>Client: Matched Extractor
    Client->>Site: Extract(ctx, parsedURL, dependencies)
    Site->>Net: Do(ctx, requestSpec)
    Net-->>Site: Response (cached or live)
    opt Challenge required
        Site->>Solver: Solve(ctx, challengeInput)
        Solver-->>Site: Solved tokens / transformed URLs
    end
    Site-->>Client: *media.Media (immutable)
    Client->>Planner: Select(item, selector)
    Planner-->>Client: media.StreamPlan
    Client->>DL: Open(ctx, plan, refreshFunc, observer)
    DL->>Net: Range or segment requests (bounded pool)
    Net-->>DL: Byte chunks into reorder buffer
    DL-->>Client: downloader.StreamReader
    Client->>Pipe: WrapStream(ctx, reader, plan)
    Pipe-->>Client: *ytdlu.Stream (io.ReadCloser + metadata)
    Caller->>Client: Read chunks until EOF or cancel
    Client-->>Caller: Media bytes on io.Writer / stdout
    Note over Client,Caller: Progress and diagnostics travel separately via Event observer / stderr
```

When a signed CDN URL returns `403` mid-stream, `DL` calls `refreshFunc(ctx, expiredFormat)`. `Client` re-runs the matched extractor to obtain fresh signed URLs without losing the consumer's byte offset.

---

## Sibling Library Integration Boundaries

### `github.com/TheSlopMachine/lifecycle` (`v1.0.1`)

`internal/cli` builds the program with `lifecycle`'s fluent builder API (defined in `lifecycle/program.go`, which supersedes the earlier struct-literal sketch in `lifecycle/docs/PLAN.md`). `Build`, `Summary`, and `Text` return `*Program`; `Configure`, `Update`, `Root`, and `Command` each return their own feature handle for further configuration:

- `application := lifecycle.New("yt-dlu").Build(lifecycle.Build{Version, Commit, Time}).Summary(...).Text(catalog)` initializes the binary name, directory prefix, `YT_DLU_*` environment variable prefix, `-ldflags` release stamps, and English/Russian message catalogs.
- `application.Configure(schema).Migrations(migrations...)` wires typed dotenv configuration keys and forward-only migrations.
- `application.Update("TheSlopMachine/yt-dlu")` enables `yt-dlu update [--check] [--force]` with checksum verification.
- `application.Root(configureRoot).Preparation(...)` and `application.Command(newSubcommand).Group(...).Preparation(...)` attach `yt-dlu`'s subcommands under `lifecycle.GroupRun`, `GroupConfigure`, and `GroupMaintain`.
- `application.Execute()` or `application.Main(arguments, input, output, errorOutput)` runs the command tree and maps exit codes.

`yt-dlu` is a CLI tool, not a background server, so it does **not** enable `.Serve(...)` or `.Daemon()`. See [10-configuration-and-lifecycle.md](./10-configuration-and-lifecycle.md) for the exact configuration schema and command preparation modes (`PrepareFull`, `PrepareLenient`, `PrepareInstallation`, `PrepareNone`).

### `github.com/TheSlopMachine/proxypool/v2` (`v2.1.2`)

`transport` defines a narrow `ProxyProvider` interface with zero dependency on `proxypool`. Applications that want rotating proxy pools import `transport/proxypool`, which wraps `*proxypool.ProxyPool` via `pool.AsBackend()` and `proxypool.NewRouter(...)` to supply sticky per-host routing and failure feedback.

### `github.com/TheSlopMachine/gopher-lua` (`v1.2.0`)

Simple long-tail site extractors may eventually run as sandboxed Lua recipes via optional package `extractor/lua`, leveraging `gopher-lua`'s hard `Options.MemoryLimit` (`*lua.MemoryLimitError` cannot be caught by `pcall`). Core extractors remain compiled Go. See [04-extractors.md](./04-extractors.md) for the full trade-off matrix.

---

## Public Go Library API Sketches

### 1. Minimal Quickstart (10 Lines)

```go
package main

import (
	"context"
	"fmt"
	"log"

	ytdlu "github.com/TheSlopMachine/yt-dlu"
)

func main() {
	client, err := ytdlu.New()
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	result, err := client.Download(context.Background(), "https://example.com/watch?v=123", "./downloads")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("saved %s (%d bytes)\n", result.PrimaryPath, result.BytesWritten)
}
```

### 2. Advanced Streaming Control

Callers control format selection, concurrency, memory bounds, inline container selection, event observation, and zero-temp-file output directly.

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	ytdlu "github.com/TheSlopMachine/yt-dlu"
	"github.com/TheSlopMachine/yt-dlu/media"
)

func streamToWriter(ctx context.Context, rawURL string, destination io.Writer) error {
	observer := func(event media.Event) {
		if event.Kind == media.EventProgress {
			fmt.Fprintf(os.Stderr, "\r%.1f%% at %.2f MiB/s",
				event.Progress.Percent,
				float64(event.Progress.BytesPerSecond)/(1024*1024),
			)
		}
	}

	client, err := ytdlu.New(
		ytdlu.WithEventObserver(observer),
		ytdlu.WithMaxMemoryBytes(32<<20),
		ytdlu.WithConcurrency(4),
		ytdlu.WithRequestTimeout(20*time.Second),
	)
	if err != nil {
		return err
	}
	defer client.Close()

	stream, err := client.Open(ctx, rawURL,
		ytdlu.WithFormatSelector("bestvideo[height<=1080]+bestaudio/best"),
		ytdlu.WithStreamContainer(media.ContainerMKV),
	)
	if err != nil {
		var failure *media.Error
		if errors.Is(err, media.ErrGeoBlocked) {
			return fmt.Errorf("region restricted: %w", err)
		}
		if errors.As(err, &failure) && failure.Retryable {
			return fmt.Errorf("temporary failure (%s): %w", failure.Hint, err)
		}
		return err
	}
	defer stream.Close()

	_, err = io.Copy(destination, stream)
	return err
}
```

### 3. Context Cancellation and Lazy Collection Iteration

Playlists and channels never load thousands of entries eagerly into memory. `List` returns a `*media.Collection` backed by Go's standard `iter.Seq2[*media.Media, error]`.

```go
func inspectPlaylist(ctx context.Context, client *ytdlu.Client, playlistURL string, limit int) error {
	cancelContext, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	collection, err := client.List(cancelContext, playlistURL)
	if err != nil {
		return err
	}

	count := 0
	for item, err := range collection.Items(cancelContext) {
		if err != nil {
			if errors.Is(err, media.ErrCanceled) {
				return nil
			}
			return err
		}
		fmt.Println(item.ID, item.Title)
		count++
		if count >= limit {
			break // Stops pagination immediately; no further network requests.
		}
	}
	return nil
}
```

### Library-Safe Invariants

| Guarantee | How it is enforced |
|---|---|
| No unexpected panics | Public functions return explicit errors for nil inputs, invalid selectors, and empty URLs. |
| Safe concurrent use | One `*ytdlu.Client` supports concurrent `Resolve`, `List`, `Open`, and `Download` calls across goroutines. |
| Prompt cancellation | Canceling `ctx` aborts in-flight HTTP calls, wakes blocked reorder buffers, and terminates child processes (`ffmpeg`, JS runners). |
| Clean resource ownership | Every `*Stream` and `*Client` implements `Close() error` and releases connections, goroutines, and temporary files. |
| Zero hidden side effects | Calling `ytdlu.New()` opens no network sockets and writes no files on disk unless configured with disk caching or archive storage. |
