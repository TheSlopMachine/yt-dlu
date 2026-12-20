# 08 — Media Pipeline, Muxing, Archive, and Output Templates

This document defines the media processing pipeline (`pipeline`, `pipeline/ffmpeg`, `pipeline/archive`, layer L3) and how it integrates with the safe cross-platform output template engine (`template`, layer L0).

## Two-Mode Pipeline Design

In `yt-dlp`, post-processors (`yt_dlp/postprocessor/`) assume files already exist on disk and mutate an untyped `info_dict`. `FFmpegPostProcessor` alone is 1,182 lines.

`yt-dlu` splits media processing into two explicit modes driven by the same composable interface:

1. **Inline stream mode (`ModePipe`):** Transforms bytes on the fly as they flow from `downloader.StreamReader` to `stdout` or a caller's `io.Writer`. Temporary files are forbidden. Only stages with `SupportsPipe == true` and `NeedsSeek == false` may run.
2. **Finalized file mode (`ModeFile`):** Runs after `.part` files finish, pass integrity checks, and atomically move into a staging path. Supports full container remuxing, seeking, metadata/thumbnail embedding, chapter splitting, and sidecar generation.

If a caller requests a file-only stage (such as `mp4` faststart remux or cover-art embedding) during a pipe stream, the pipeline **fails fast before downloading byte 0** with `*media.Error` (`Kind: ErrInvalidInput`, `Hint` naming the conflicting stage and suggesting a file output or streamable container like `mkv` or `fmp4`).

```mermaid
flowchart TD
    Plan["media.StreamPlan"] --> Check{"Output Mode"}
    Check -- "ModePipe" --> CapPipe["Validate SupportsPipe and not NeedsSeek"]
    CapPipe --> Inline["Inline Stages: Decrypt, Concat, VTT Cleanup, Pipe Mux"]
    Inline --> OutPipe["stdout or caller io.Writer"]
    Check -- "ModeFile" --> Download["downloader to .part + .part.state"]
    Download --> AtomicStage["Verify and Rename to Staging File"]
    AtomicStage --> Final["Finalized Stages: Mux, Remux, Chapters, Metadata, Thumbnail"]
    Final --> Archive["pipeline/archive Commit"]
    Archive --> Commit["Atomic Rename to template Output Path"]
```

## Composable Stage Interface

Every stage declares its requirements explicitly so the planner can validate a pipeline before network I/O begins.

```go
package pipeline

import (
	"context"
	"io"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// Stage is a single named transformation in the media pipeline.
// Stages reuse media.Capabilities (NeedsSeek, NeedsExternalTool, SupportsPipe, Idempotent)
// and report the required binary name via ExternalTool (empty for pure-Go stages).
type Stage interface {
	Name() string
	Capabilities() media.Capabilities
	ExternalTool() string
}

// StreamStage transforms one or more input byte streams inline without temp files.
type StreamStage interface {
	Stage
	RunStream(ctx context.Context, inputs []io.ReadCloser, contextInfo StageContext) (io.ReadCloser, error)
}

// FileStage transforms finalized files on disk and returns the updated artifact list.
type FileStage interface {
	Stage
	RunFile(ctx context.Context, artifacts []Artifact, contextInfo StageContext) ([]Artifact, error)
}

// Processor orchestrates an ordered chain of validated stages.
type Processor interface {
	Validate(mode Mode, stages []Stage) error
	RunPipe(ctx context.Context, inputs []io.ReadCloser, stages []Stage, contextInfo StageContext) (io.ReadCloser, error)
	RunFiles(ctx context.Context, artifacts []Artifact, stages []Stage, contextInfo StageContext) ([]Artifact, error)
}
```

### Design Rules

- `Validate` rejects incompatible stage combinations (for example `NeedsSeek` in `ModePipe`, or missing `ffmpeg`) before opening any media connection.
- `FileStage` receives immutable metadata snapshots (`StageContext`) and explicit `Artifact` descriptors (path, role: `video`/`audio`/`subtitle`/`thumbnail`/`metadata`, container, MIME type). It returns the new artifact list instead of mutating shared dictionaries.
- Every `FileStage` writes to a sibling temporary file and atomically replaces or appends only after exit code `0`. On error or cancellation, the original input file stays intact and the temp file is deleted.

## Pure-Go Fast Paths

Most common tasks do not need `ffmpeg` at all. Pure-Go stages keep startup instant and make `yt-dlu` genuinely useful even on minimal containers without external binaries:

| Stage | Package | `SupportsPipe` | `NeedsSeek` | Purpose |
| --- | --- | --- | --- | --- |
| Container inspector | `pipeline` | Yes (peeks header) | No | Magic-byte sniffing for MP4/fMP4, MKV/WebM, MPEG-TS, FLV, OGG, MP3, FLAC, AAC, WebVTT, SRT. |
| fMP4 fragment concat | `pipeline` | Yes | No | Prepends initialization segment (`ftyp`/`moov`) and concatenates `moof`/`mdat` pairs with sequence validation. |
| Header patching | `pipeline` | No (where offset rewrite needed) | Yes | Fixes trivial header fields (e.g., duplicate `moov` detection, simple MP4 brand flags). |
| Subtitle converter & cleaner | `pipeline` | Yes | No | Converts WebVTT ↔ SRT, strips duplicate cues from HLS segmented subtitles, normalizes timestamps, strips HTML formatting tags when requested. |
| Sidecar metadata writer | `pipeline` | N/A (file mode) | No | Writes `.info.json`, chapter JSON/FFMETADATA, description `.txt`, and thumbnail image files atomically. |
| Chapter filter | `pipeline` | N/A (metadata transform) | No | Applies chapter rules (including SponsorBlock segments) before embedding or splitting. |

## External `ffmpeg` and `ffprobe` Adapter

Package `pipeline/ffmpeg` wraps external `ffmpeg` and `ffprobe` binaries cleanly and safely.

### Strict Argument Builder

- Always calls `exec.CommandContext(ctx, executablePath, arguments...)`.
- **Never** invokes a shell (`sh -c`, `cmd /c`) and **never** interpolates user titles, URLs, or metadata into command strings.
- Passes untrusted input filenames as absolute paths or prefixed with `file:` (protecting against paths starting with `-`).
- Passes metadata values through FFMETADATA files (escaped UTF-8) rather than long command-line flags when possible, avoiding OS argument-length limits and log leakage.
- Passes `-nostdin` for non-pipe invocations and `-loglevel warning` (or structured `-progress pipe:2` parsed on `stderr`) so progress stays machine-readable.

### Process-Group Cleanup on Cancellation

When `ctx` cancels (Ctrl+C, timeout, or broken pipe):

1. Closes any open `stdin` pipe to let `ffmpeg` flush or exit naturally during a short grace period (default 500 ms for clean trailer write when requested on graceful shutdown, immediate on broken pipe).
2. Sends termination to the entire process group (`Setpgid` + negative PID on Unix; Job Object on Windows) so child codecs or helper processes are never orphaned.
3. Reaps the process and removes any partial output temp files.

### Binary Discovery and Diagnostics

Discovery checks explicit caller path (`WithFFmpegPath`) first, then `PATH`. Missing binaries produce `*media.Error` (`Kind: ErrExternalTool`) with a crisp `Hint` pointing to `yt-dlu doctor` and naming the required tool.

## Pipe-Based Muxing and Dual-Stream Honesty

Streaming a single track (already muxed MP4/TS/WebM/audio) to `stdout` requires zero muxing.

Streaming **separate video + audio tracks** (common on YouTube and DASH) into a single pipe output has real container-format constraints. `yt-dlu` states them honestly instead of failing cryptically:

| Output Container | Streamable Over Pipe | `ffmpeg` Flags | Real-World Trade-Off |
| --- | --- | --- | --- |
| Matroska (`mkv`) | **Yes (default for pipe mux)** | `-f matroska` | Accepts virtually every codec (H.264, H.265, VP9, AV1, AAC, Opus, FLAC, WebVTT/SRT subtitles). Clean live playback in `mpv` and `vlc`. |
| MPEG-TS (`mpegts`) | **Yes** | `-f mpegts` | Excellent for broadcast/live tools and H.264/AAC; poor fit for VP9/AV1/Opus. |
| Fragmented MP4 (`fmp4`) | **Yes** | `-f mp4 -movflags frag_keyframe+empty_moov+default_base_moof` | Streamable MP4 for browsers/MSE and players needing MP4 container. Slightly larger overhead and no top-level seek index. |
| Standard MP4 (`mp4` / faststart) | **No** | Requires seekable output (`moov` atom at end or rewritten at front) | Cannot write to an unseekable pipe without temp buffering. `yt-dlu` fails fast in `ModePipe` and recommends `mkv`, `fmp4`, or file output. |
| WebM (`webm`) | **Yes (VP8/VP9/AV1 + Opus/Vorbis only)** | `-f webm` | Good default when both selected tracks are WebM-compatible codecs. |

### Dual-Stream Pipe Mechanics

```mermaid
flowchart LR
    Video["Video StreamReader"] --> BridgeV["stdin (pipe:0) or OS FIFO / Named Pipe"]
    Audio["Audio StreamReader"] --> BridgeA["Extra FD (pipe:3) or OS FIFO / Named Pipe"]
    BridgeV --> FFmpeg["ffmpeg -c copy -f matroska pipe:1"]
    BridgeA --> FFmpeg
    FFmpeg --> Out["StreamReader -> stdout / mpv"]
```

Cross-platform transport into `ffmpeg` when muxing two live streams:

- **Single input:** `ffmpeg -i pipe:0 ... pipe:1`. Zero temp files, works identically on Linux, macOS, Windows, and FreeBSD.
- **Two inputs on Unix (Linux, macOS, FreeBSD):** Uses `ExtraFiles` (`pipe:3` for audio, `pipe:0` for video) — zero filesystem paths, zero cleanup races, kernel pipe backpressure.
- **Two inputs on Windows:** Uses a random-named Windows named pipe (`\\.\pipe\yt-dlu-<uuid>`) created with current-user-only ACLs (no disk temp file written).
- **Fallback when disabled or unavailable:** Only if the caller explicitly opts in (`AllowTempBuffer`), `yt-dlu` uses a bounded private temp directory. It never writes hidden temp files silently during `ModePipe`.

`ffmpeg`'s `stderr` is drained concurrently by a bounded ring buffer (last 16 KiB) to prevent OS pipe deadlocks and surface concise error tails if `ffmpeg` exits non-zero.

## Subtitles, Chapters, Thumbnails, and Metadata

### Subtitles

- Tracks are fetched as independent artifacts (or inline converted for pipe).
- Pure-Go WebVTT/SRT conversion handles normal text cues and timestamp normalization without `ffmpeg`.
- Embedding subtitles into `mkv` or `mp4` runs as an `ffmpeg` `FileStage` (`-c:s copy` for compatible codecs, `mov_text` conversion for `mp4` when needed).
- Sidecar subtitle writing uses safe language-tagged filenames via `template`.

### Chapters and SponsorBlock Extension Hook

Chapters live as typed `[]media.Chapter` entries on `media.Media`.

SponsorBlock (and any similar crowd-sourced segment database) is designed as an **optional extension hook** rather than hardcoded inside `downloader` or `extractor`:

```go
// SegmentProvider fetches optional timeline annotations (for example SponsorBlock).
type SegmentProvider interface {
	Name() string
	Fetch(ctx context.Context, item *media.Media) ([]media.SponsorSegment, error)
}
```

- Disabled by default (zero unsolicited third-party network calls).
- When enabled, callers choose whether matching segments are **marked** (converted to chapters), **removed** (chapter-cut `FileStage` using `ffmpeg`), or **exported** (JSON sidecar).
- Matches `yt_dlp/postprocessor/sponsorblock.py` duration-sanity checks: ignore segments from stale video versions whose total duration differs significantly.
- Runs only through `transport`, respecting the client's proxy, timeouts, and redaction policy.

### Thumbnails and Metadata Embedding

- Thumbnails are downloaded separately as `Artifact` entries (`role: thumbnail`).
- Format conversion (for example WebP to PNG/JPEG for MP4 cover art) delegates to `ffmpeg` only when the target container requires it.
- Metadata embedding maps typed `media.Media` fields (title, artist/uploader, upload date, description, comment/URL, track number, album/playlist, chapters) into an FFMETADATA file passed to `ffmpeg -i <metadata> -map_metadata 1 -c copy`.
- Extended filesystem attributes (`xattr` on Unix) are an optional `FileStage`, off by default.

## Download Archive (`pipeline/archive`)

Package `pipeline/archive` tracks completed media IDs to skip re-downloads in batch and playlist jobs.

### Storage Decision: Append-Only Keyed Text Log (with Optional Index)

We choose a **simple append-only UTF-8 keyed text store** as the default archive backend (compatible in spirit with `yt-dlp`'s archive format, but stricter and crash-safe), behind a small `Store` interface:

```go
// Store records completed media identifiers across runs.
type Store interface {
	Contains(ctx context.Context, key string) (bool, error)
	Record(ctx context.Context, entry Entry) error
	Close() error
}
```

Format (one entry per line, sorted key schema):

```text
<extractor-id> <media-id> <iso8601-utc-timestamp>
```

Why append-only text instead of SQLite by default:

- **Zero CGo and zero heavy pure-Go SQLite dependency** (~3–8 MiB saved in binary size and faster builds).
- **Human-readable, diffable, greppable, and trivially repairable.**
- **O(1) lookup at runtime:** Loads into an in-memory `map[string]struct{}` on open (100,000 entries take ~4–6 MiB RAM and <20 ms to parse).
- **Crash-safe appends:** Single line writes under an advisory file lock (`flock` / `LockFileEx`) with trailing newline validation; incomplete last line after a hard crash is safely ignored/reported.
- **No accidental partial commits:** `Record` runs only **after** final atomic rename succeeds.

Callers needing cross-machine deduplication or rich SQL queries can plug in a SQLite or Postgres implementation of `archive.Store` in their own package without changing `yt-dlu`.

## Safe Cross-Platform Output Template Engine (`template`)

The output template engine lives in **`template` (layer L0, stdlib only)** so both `pipeline` (L3) and `ytdlu` (L4) can compute safe paths and perform atomic writes without violating the acyclic dependency DAG.

### Template Syntax

Templates use clean Go-style named fields matching `media.Media`:

```text
{{uploader}}/{{upload_year}}/{{title}} [{{id}}].{{extension}}
```

Modifiers are minimal, explicit, and typed (fallback defaults, max rune length, lowercase, ASCII/slug sanitize). No arbitrary code execution or `eval`.

### Cross-Platform Safety Guarantees

Every rendered path segment passes strict sanitization before joining:

1. **Path traversal prevention:** Rejects `..` segments, absolute template outputs outside the configured base directory, null bytes (`\x00`), and drive-letter prefixes (`C:`) injected from untrusted media titles. After `filepath.Clean` + `filepath.Abs`, verifies the final target stays strictly inside `baseDirectory` (resolving symlinks when the parent directory exists).
2. **Windows reserved names:** Neutralizes `CON`, `PRN`, `AUX`, `NUL`, `COM1`–`COM9`, `LPT1`–`LPT9` (case-insensitive, with or without extension) by appending a safe suffix (`_`).
3. **Illegal character replacement:** Replaces `< > : " / \ | ? *` and ASCII control characters (`0x00–0x1F`) with safe underscores across **all** OSes by default when portable mode is enabled, or OS-specific sets when requested. Strips trailing spaces and dots (Windows silently drops them, breaking rename lookups).
4. **Unicode normalization:** Go's standard library does not include Unicode NFC normalization (`golang.org/x/text/unicode/norm` is external). To keep `template` strictly stdlib-only at L0, `template` exposes an optional `Normalizer func(string) string` hook. Callers at L4 (or a future approved `golang.org/x/text` dependency) can wire NFC normalization so macOS (NFD) and Linux/Windows (NFC) paths match consistently.
5. **Length clamping:** Clamps individual path components to 240 UTF-8 bytes (preserving file extensions and never splitting multi-byte runes) and checks total path length against OS limits (260 chars on legacy Windows paths unless long-path enabled).
6. **Atomic writes:** Writes to a unique sibling temp file inside the destination directory (guaranteeing same filesystem/mount so `os.Rename` is atomic), calls `fsync`, closes, then atomically renames. Existing targets are never overwritten unless `--force` / `OverwritePolicy` allows it.

## Related Documents

- [02-architecture.md](02-architecture.md) — Layer DAG (`template` at L0, `pipeline` at L3).
- [03-core-types-and-errors.md](03-core-types-and-errors.md) — `Media`, `Chapter`, `Subtitle`, `SponsorSegment`, and `*media.Error`.
- [07-streaming-and-downloaders.md](07-streaming-and-downloaders.md) — Dual-mode `StreamReader`, pipe safety, and `.part.state`.
- [09-cli-and-ux.md](09-cli-and-ux.md) — Pipe recipes (`mkv`, `fmp4`), output flags, and exit codes.
- [10-configuration-and-lifecycle.md](10-configuration-and-lifecycle.md) — `ffmpeg` path config, archive path, and `doctor` checks.
