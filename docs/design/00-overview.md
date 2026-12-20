# yt-dlu Design Overview

`yt-dlu` ("YT Download Utility") is an independent, Go-based media downloader library and streaming-friendly command-line tool. It is licensed under [The Unlicense](../../LICENSE). The Go module path is `github.com/TheSlopMachine/yt-dlu`.

This document defines the project vision, engineering principles, goals, non-goals, target personas, high-level shape, and complete index of the design specification.

---

## Executive Summary

Media download tools tend to grow around a command-line script first and treat programmatic use as an afterthought. Over time, untyped dictionaries, global state, mixed standard output and terminal UI, and heavyweight runtime startup become structural debt.

`yt-dlu` starts from the opposite premise:

- **One small, typed Go library** owns URL resolution, format planning, transport, streaming downloads, and media processing.
- **One thin CLI binary** wraps that library using `github.com/TheSlopMachine/lifecycle` for configuration, build metadata, localization, and self-updates.
- **Streams flow end-to-end** with bounded memory, explicit backpressure, and strict separation between data (`stdout`) and diagnostics (`stderr`).
- **Platform compatibility** draws conceptual reference from `yt-dlp` (URL patterns, protocol edge cases, challenge mechanics, fixture shapes) while replacing the runtime, architecture, contracts, and user experience completely. See [01-yt-dlp-analysis.md](./01-yt-dlp-analysis.md) for the read-only analysis of `yt-dlp`.

---

## Manifesto and Aesthetic Principles

Every package, interface, flag, and error in `yt-dlu` follows seven rules.

1. **Library first.** The root package `ytdlu` contains no command-line parsing, no global mutable state, no environment variable reads, and no direct writes to `stdout` or `stderr`. The CLI is just one caller of the library.
2. **Small, sharp interfaces.** Every seam defines the smallest contract needed: `Extractor`, `Downloader`, `Transport`, `ChallengeSolver`, `Stage`. No base class accumulates dozens of unrelated helper methods.
3. **Zero global state.** Registries, caches, cookie jars, HTTP clients, and progress observers live on explicit values passed through constructors or `*ytdlu.Client`. Two clients in the same process never interfere.
4. **Streaming by default.** Media bytes move from network to destination (`io.Writer`, `stdout`, or `.part` file) through bounded buffers with real backpressure. Buffering an entire media file in memory is a bug.
5. **Fail closed.** Unknown protocols, unsupported DRM, missing codecs, conflicting configuration, and broken challenge transforms return structured errors. Never fall back silently to insecure or lossy behavior.
6. **One fact, one owner.** Types, errors, names, and configuration rules each live in one package and one document. Errors match with `errors.Is` and `errors.As`, never by substring comparison.
7. **Plain, calm craft.** Code, docs, flags, and error messages use short sentences and full words. Output stays quiet when piped and crisp when attached to a terminal.

---

## Goals

- Provide an idiomatic, concurrency-safe Go library (`github.com/TheSlopMachine/yt-dlu`) that embeds cleanly in servers, desktop apps, and CLIs.
- Deliver a single static Go binary by default (no CGo requirement) with fast cold startup and low idle memory.
- Support true streaming output to `stdout` or any `io.Writer`, with bounded reorder buffers and clean `SIGPIPE` / `context.Context` cancellation.
- Support resumable file downloads using `.part` files, sidecar resume state, and atomic rename on completion.
- Replace untyped metadata dictionaries with a strongly typed, immutable domain model and deterministic JSON schemas.
- Cover progressive HTTP(S), HLS (`m3u8`), DASH (`mpd`), fMP4, ISM, RTMP/RTMPS, WebSocket/generic streams, and external tool delegation through one unified `Downloader` contract.
- Separate pure-Go media fast paths from optional external `ffmpeg`/`ffprobe` execution with strict argument building and zero shell interpolation.
- Build a clean, human-friendly CLI with strict `stdout` (data) versus `stderr` (UI and diagnostics) separation and deterministic exit codes.
- Reuse proven sibling libraries where they fit cleanly (`lifecycle` v1.0.1 for CLI lifecycle, `proxypool/v2` v2.1.2 as an optional proxy adapter) without forcing unneeded dependencies on core library callers.
- Achieve strong long-term platform parity through a declarative extraction toolkit, two-stage URL routing, automated parity tracking, and recorded-HTTP cassette tests.
- Enforce quality through `-race` tests, fuzzing targets, Gremlins mutation testing, and cross-platform CI.
- Ship in the public domain under The Unlicense.

---

## Non-Goals

- **No DRM circumvention.** `yt-dlu` detects Widevine, FairPlay, PlayReady, and unsupported encrypted manifests, then fails closed with `media.ErrDRMProtected`.
- **No built-in GUI, web server, or daemon by default.** `yt-dlu` is a library and CLI. A future host application can embed the library without adding server code here.
- **No Python runtime or plugin compatibility layer.** `yt-dlu` does not execute `yt-dlp` Python extractors or accept its 200+ flag spellings directly.
- **No shell interpolation.** External commands (`ffmpeg`, `ffprobe`, optional JS runtimes) always run with explicit argument slices and isolated environments.
- **No bundled browser or mandatory CGo.** TLS impersonation, browser cookie reading, and external JS engines remain optional, isolated adapters.
- **No unbounded in-memory caching or buffering.** Every cache, queue, reorder buffer, and retry pool has an explicit size or time bound.
- **No silent credential leakage.** Cookies, authorization tokens, and proxy passwords never appear in logs, error messages, or default JSON exports.
- **No "works sometimes" live CI dependency.** Pull request checks rely on deterministic unit tests and recorded HTTP cassettes, not live third-party websites.

---

## Target Personas

| Persona | Primary need | Entry point |
|---|---|---|
| **Library embedder** | Resolve URLs, inspect formats, stream bytes, and cancel cleanly inside a Go service or tool. | Root package `github.com/TheSlopMachine/yt-dlu` (`Client`, `Resolve`, `Open`, `Download`, `List`). |
| **CLI power user** | Fetch video, audio, subtitles, and metadata with predictable, memorable flags and clean progress output. | `yt-dlu <url>`, `yt-dlu get`, `yt-dlu info`, `yt-dlu formats`, `yt-dlu doctor`. |
| **Pipe and automation scripter** | Stream media straight into `mpv` or `ffmpeg`, parse NDJSON events with `jq`, and branch on stable exit codes. | `yt-dlu stream`, `-o -`, `--json`, `--jsonl`, `stdin` URL lists. |
| **Extractor author** | Add or update platform support quickly using small, composable helpers and offline cassette tests. | `extractor`, `extract/*`, `challenge`, `ytdlutest`. |

---

## High-Level Architecture

The architecture separates public API, domain contracts, networking, extraction, streaming downloads, media processing, and CLI presentation into a strict directed acyclic graph (DAG).

```mermaid
flowchart TB
    subgraph Presentation["Presentation Layer"]
        CLI["cmd/yt-dlu and internal/cli (cobra + lifecycle)"]
        Embedder["Go Library Caller"]
    end

    subgraph Engine["Orchestration Layer"]
        Client["ytdlu.Client (Root Package)"]
    end

    subgraph Domain["Core Domain Layer (stdlib only)"]
        Media["media (Types + Errors)"]
        Format["format (Selector AST + Planner)"]
        Cache["cache (TTL / LRU / Singleflight)"]
        Template["template (Safe Paths + Atomic Write)"]
    end

    subgraph Capabilities["Subsystems"]
        Extractor["extractor (Router + Sites)"]
        ExtractKit["extract/* (HTML, JSON, Meta, Manifest, Embed)"]
        Challenge["challenge (ChallengeSolver + Plan Cache)"]
        Transport["transport (HTTP, Cookies, Auth, Proxy)"]
        Downloader["downloader (HTTP, HLS, DASH, fMP4, Live)"]
        Pipeline["pipeline (Pure-Go Stages + ffmpeg + Archive)"]
    end

    subgraph Optional["Optional Adapters"]
        ProxyPool["transport/proxypool (proxypool/v2)"]
        LuaRecipes["extractor/lua (gopher-lua evaluation)"]
        ExternalTools["ffmpeg / ffprobe / JS Runtime"]
    end

    CLI --> Client
    Embedder --> Client
    Client --> Media
    Client --> Format
    Client --> Extractor
    Client --> Downloader
    Client --> Pipeline
    Client --> Transport
    Client --> Cache
    Client --> Template

    Extractor --> ExtractKit
    Extractor --> Challenge
    Extractor --> Transport
    Extractor --> Media
    Extractor -.-> LuaRecipes

    Downloader --> Transport
    Downloader --> ExtractKit
    Downloader --> Template
    Downloader --> Media

    Pipeline --> Template
    Pipeline --> Media
    Pipeline -.-> ExternalTools

    Transport -.-> ProxyPool
    Challenge -.-> ExternalTools
```

### Sibling Repository Reuse

`yt-dlu` sits alongside several Go repositories under the same organization. Each one is evaluated against actual source contracts rather than assumed.

| Repository | Tag / Module | Role in `yt-dlu` | Detailed doc |
|---|---|---|---|
| `lifecycle` | `github.com/TheSlopMachine/lifecycle` (`v1.0.1`) | Used strictly inside `internal/cli` for version stamping, dotenv configuration schema and migrations, localization (`en`/`ru`), installation detection, and self-update. Not imported by `ytdlu` or library packages. | [10-configuration-and-lifecycle.md](./10-configuration-and-lifecycle.md) |
| `proxypool` | `github.com/TheSlopMachine/proxypool/v2` (`v2.1.2`) | Optional adapter in `transport/proxypool` for rotating proxies, health scoring, and sticky host routing. Core `transport` stays dependency-free. | [06-networking-and-auth.md](./06-networking-and-auth.md) |
| `gopher-lua` | `github.com/TheSlopMachine/gopher-lua` (`v1.2.0`) | Evaluated as an optional, memory-bounded (`Options.MemoryLimit`) recipe runtime for simple long-tail extractors under `extractor/lua`. Native Go remains the default for core and complex sites. | [04-extractors.md](./04-extractors.md) |

---

## Design Document Index

Read the documents in order for the full specification, or jump straight to the subsystem you own.

| # | Document | Scope |
|---|---|---|
| 00 | [00-overview.md](./00-overview.md) | Vision, manifesto, goals, non-goals, personas, high-level diagram, glossary. |
| 01 | [01-yt-dlp-analysis.md](./01-yt-dlp-analysis.md) | Read-only structural analysis of `yt-dlp`: counts, archetypes, debt, reuse vs replace. |
| 02 | [02-architecture.md](./02-architecture.md) | Layer DAG, Go package layout, dependency rules, end-to-end flow, Go API sketches. |
| 03 | [03-core-types-and-errors.md](./03-core-types-and-errors.md) | Domain model, format selector AST, typed errors, immutability, JSON stability. |
| 04 | [04-extractors.md](./04-extractors.md) | `Extractor` interface, URL routing, extraction toolkit, archetypes, parity pipeline. |
| 05 | [05-js-runtime-and-challenges.md](./05-js-runtime-and-challenges.md) | `ChallengeSolver`, player script caching, JS engine evaluation, sandbox limits. |
| 06 | [06-networking-and-auth.md](./06-networking-and-auth.md) | `Transport`, middleware, TLS adapters, proxies (`proxypool/v2`), cookies, auth, cache. |
| 07 | [07-streaming-and-downloaders.md](./07-streaming-and-downloaders.md) | Streaming engine, backpressure, reorder buffer, HTTP/HLS/DASH/live downloaders, pipes. |
| 08 | [08-media-pipeline-and-muxing.md](./08-media-pipeline-and-muxing.md) | Inline vs file stages, pure-Go fast paths, `ffmpeg` pipe muxing, archive, templates. |
| 09 | [09-cli-and-ux.md](./09-cli-and-ux.md) | Command tree, flags, Unix pipes, TTY output, exit codes, localization keys. |
| 10 | [10-configuration-and-lifecycle.md](./10-configuration-and-lifecycle.md) | `lifecycle` integration, configuration precedence, migrations, paths, `doctor`. |
| 11 | [11-testing-mutation-and-ci.md](./11-testing-mutation-and-ci.md) | Testing pyramid, cassettes, fuzzing, Gremlins mutation testing, CI and release flows. |
| 12 | [12-roadmap.md](./12-roadmap.md) | Milestones M0–M5, platform parity tiers, budgets, open decisions, risk register. |

---

## Glossary

| Term | Definition |
|---|---|
| **Artifact** | A single media file, subtitle file, thumbnail, or sidecar metadata file produced by a download. |
| **Backpressure** | Flow control where a slow consumer (`stdout`, disk, or caller `io.Writer`) pauses upstream network reads instead of growing memory. |
| **Cassette** | A recorded, sanitized HTTP request/response fixture used to test extractors offline with deterministic output. |
| **Challenge** | A site-specific runtime transform (signature decipher, throttling parameter, proof token) required before a CDN serves media bytes. |
| **Collection** | A lazy, cursor-backed sequence of `*media.Media` items representing a playlist, channel, feed, or search result. |
| **Domain model** | The strongly typed Go structs in package `media` that replace untyped dictionaries throughout `yt-dlu`. |
| **Fail closed** | Returning an explicit typed error whenever an input, protocol, encryption scheme, or state cannot be handled safely. |
| **Inline stage** | A media pipeline stage that operates directly on a byte stream without requiring seeking or temporary files. |
| **Manifest** | A structured playlist or presentation description such as HLS (`m3u8`), DASH (`mpd`), or Smooth Streaming (`ism`). |
| **Muxing** | Combining separate video, audio, or subtitle streams into a single container format such as Matroska, MP4, or MPEG-TS. |
| **Parity matrix** | A tracked table mapping target platforms, URL patterns, required capabilities, and verification status. |
| **Stream plan** | A `media.StreamPlan` produced by `format` that binds selected `Format` values to tracks, target container, and mux strategy. |
| **Zero global state** | Design rule forbidding package-level mutable registries, caches, or singletons; all state belongs to constructed instances. |
