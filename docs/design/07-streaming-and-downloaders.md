# 07 — Streaming Engine and Protocol Downloaders

This document defines the download engine (`downloader`, layer L3). It is the centerpiece of `yt-dlu`: a genuinely **streaming-first** transfer engine with bounded memory, explicit backpressure, deterministic recovery, and clean Unix pipe behavior.

## Why Streaming First

In `yt-dlp`, `FileDownloader` and `FragmentFD` (`yt_dlp/downloader/common.py`, `fragment.py`, `http.py`, `hls.py`, `dash.py`) assume a destination file path on disk, write `.part` and `.ytdl` JSON sidecars, and bolt `to_stdout` onto select paths. Multi-segment or merged formats often fall back to buffering temp files or shelling out directly to `ffmpeg`.

`yt-dlu` inverts the model:

- Every protocol downloader returns a **`StreamReader`**: a pull-based `io.ReadCloser` carrying progress, metadata, and seekability.
- Writing to `stdout`, piping into `mpv`, feeding a caller's `io.Writer`, or saving to a resumable `.part` file are simply **consumers** of the same stream engine.
- Downstream slowness (a paused player or saturated disk) applies natural Go backpressure all the way up to the bounded reorder buffer and HTTP worker pool. Memory never grows unbounded.

## Layer Placement and Boundaries

- Package `downloader` sits at **L3**.
- It imports `media` (L0), `cache` (L0), `template` (L0), `transport` (L1), and `extract/manifest` (L1).
- It **never imports `extractor`**. When a signed CDN URL expires mid-stream, the engine calls a caller-supplied `RefreshFunc` callback (`func(ctx context.Context, formatID string) (media.Format, error)`).
- It never writes to `os.Stdout` or `os.Stderr` directly. Binary data goes through `StreamReader` (or caller `io.Writer`); progress and diagnostics emit as structured `media.Event` callbacks.

## Core Stream Abstraction

```go
package downloader

import (
	"context"
	"io"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// RefreshFunc re-resolves a format when a signed CDN URL expires mid-transfer.
// Provided by ytdlu.Client so downloader never imports extractor.
type RefreshFunc func(ctx context.Context, formatID string) (media.Format, error)

// StreamReader is a pull-based media byte stream with explicit lifecycle and metadata.
type StreamReader interface {
	io.ReadCloser
	Metadata() StreamMetadata
	Progress() media.Progress
	CanSeek() bool
	Seek(offset int64, whence int) (int64, error)
}

// StreamMetadata describes the active transfer before and during reads.
type StreamMetadata struct {
	Protocol       string
	Container      media.Container
	TotalBytes     int64 // -1 when unknown or live
	IsLive         bool
	AcceptsRanges  bool
	ContentType    string
	InitialBitrate int64
}
```

`Seek` returns `*media.Error` (`Kind: ErrUnsupported`) when `CanSeek()` is `false` (for example, live streams, unseekable pipes, or non-range HTTP origins).

### Dual Output Modes

One engine drives two cleanly separated output modes:

| Aspect | Pipe / Stream Mode (`Open`) | Resumable File Mode (`Download`) |
| --- | --- | --- |
| Target | `io.ReadCloser` (`StreamReader`), `stdout`, or caller `io.Writer` | Destination path via `template` engine |
| Temp files | Forbidden by default | Writes `<name>.part` + `<name>.part.state` |
| Ordering | Strict in-order delivery via bounded reorder buffer | Random-access `WriteAt` allowed for concurrent chunks |
| Resume | In-memory byte-range / segment cursor retry on transient drop | Cross-process resume from `.part` + sidecar state |
| Finalization | Clean EOF or context cancel | `Sync`, verify length/checksum, close, atomic rename |
| Progress | `media.Progress` snapshots + optional event callback | Same `media.Progress` snapshots + optional event callback |

### File Mode Sidecar State and Atomic Rename

Unlike `yt-dlp`'s ad-hoc `.ytdl` JSON dictionary, `yt-dlu` stores a compact, versioned resume state file (`<target>.part.state`) containing:

- Schema version integer.
- Format identifier and expected total byte length (if known).
- ETag and `Last-Modified` validators to detect mutated upstream files.
- Protocol-specific cursor: completed byte-range bitset/intervals for progressive HTTP, or highest contiguous segment index plus media sequence number for HLS/DASH.
- Zero secrets, zero auth headers, zero signed query tokens.

On resume, if the origin's `ETag` or `TotalBytes` changed (or the server returns `416` with mismatched size), `downloader` refuses to corrupt the partial file, discards the stale state, and restarts cleanly from byte 0 (emitting a warning event).

On completion, the file sink calls `fsync`, closes both handles, atomically renames `<target>.part` to `<target>`, and deletes `<target>.part.state`.

## Downloader Interface and Registry

```go
// Request configures a single transfer.
type Request struct {
	Format      media.Format
	Plan        media.StreamPlan
	Mode        OutputMode // ModeStream or ModeFile
	Concurrency int
	BufferBytes int64
	StartByte   int64
	EndByte     int64 // 0 means until EOF
	Refresh     RefreshFunc
	OnEvent     func(media.Event)
}

// Downloader handles one or more stream protocols.
type Downloader interface {
	Name() string
	Protocols() []string
	Capabilities() media.Capabilities
	Open(ctx context.Context, request Request) (StreamReader, error)
}

// Registry selects the best downloader for a format protocol.
type Registry struct { ... }
```

### Protocol Registry Table

Keys match canonical `media.Protocol` constants (`http`, `https`, `hls`, `dash`, `fmp4`, `ism`, `rtmp`, `rtmps`, `rtmpe`, `websocket`, `mhtml`). `media.NormalizeProtocol` maps common aliases (`m3u8` → `hls`, `mpd` → `dash`, `ws`/`wss` → `websocket`) before lookup.

| `media.Protocol` Key (Aliases) | Downloader | Native Pure Go | Streaming Pipe | Resume | Notes |
| --- | --- | --- | --- | --- | --- |
| `http`, `https` | `http` | Yes | Yes | Yes | Concurrent byte-range chunking + bounded reorder buffer |
| `hls` (`m3u8`) | `hls` | Yes | Yes | Yes (VOD) | Master/media playlists, AES-128, byte-range, live/event/VOD |
| `dash` (`mpd`) | `dash` | Yes | Yes | Yes (VOD) | SegmentTemplate/List/Base, timeline, multi-period, live |
| `fmp4` | `fmp4` | Yes | Yes | Yes | Fragmented HTTP MP4 initialization + sequential `moof`/`mdat` |
| `ism` | `ism` | Yes | Yes | Yes (VOD) | Smooth Streaming XML manifest + PIFF box synthesis |
| `rtmp`, `rtmps`, `rtmpe` | `external` / optional native | Optional | Yes | No | Pure-Go FLV/RTMP adapter or `ffmpeg` delegate |
| `websocket` (`ws`, `wss`) | `websocket` | Yes | Yes | No | RFC 6455 message/fragment stream reader |
| `mhtml` | `mhtml` | Yes | Yes | Yes | Storyboard/tiled image MIME archive assembly |
| `external:*` | `external` | Delegate | Conditional | Delegate | Explicit fallback for `ffmpeg` or user-configured tool |

No global registry exists. `ytdlu.New` constructs a default `Registry` populated with pure-Go downloaders and allows callers to register or override protocols explicitly.

## Protocol Designs

### 1. Progressive HTTP(S)

Progressive HTTP supports two paths determined automatically by probing the first response (or `HEAD` only when required):

- **Single-stream path:** Used when the server omits `Accept-Ranges: bytes`, serves unknown length, or `Concurrency == 1`. Reads sequentially into pooled buffers with zero extra overhead.
- **Concurrent byte-range path:** Used when `Accept-Ranges: bytes` is advertised, `TotalBytes` is known and above the chunk threshold (default 4 MiB), and `Concurrency > 1`.

**Adaptive windowing:**

- Chunks start small (e.g., 2 MiB) so time-to-first-byte stays low and pipe consumers start playback immediately.
- As throughput stabilizes, chunk size scales smoothly up to `maxChunkBytes` (default 16 MiB) using the measured EWMA rate, keeping HTTP overhead low without stalling slow links.
- In-flight chunks are capped by both `Concurrency` (default 4) and `BufferBytes` (default 32 MiB).

**Bounded reorder buffer (streaming mode):**

In file mode, chunks write directly at their file offset with `WriteAt` and flush immediately. In pipe mode, the consumer must receive bytes strictly in order `[0, N)`.

Each chunk gets a sequence slot `s` within a sliding window `[nextExpected, nextExpected + windowSlots)`. Workers can finish out of order, filling slots in the bounded ring. As soon as slot `nextExpected` becomes ready, the reader drains it to the consumer, returns its pooled buffer to the allocator, and advances `nextExpected` — which frees a permit for the next chunk to start fetching.

If the consumer stops reading, `nextExpected` stops advancing, the ring fills up, and workers pause on slot acquisition. Memory stays strictly bounded at `BufferBytes`.

### 2. HLS (`m3u8`)

The HLS downloader reuses manifest parsing from `extract/manifest` (L1) and handles:

- **Master and media playlists:** Selects the chosen variant URI; pairs separate `#EXT-X-MEDIA` audio/subtitle renditions in the `StreamPlan`.
- **Playlist types:**
  - `VOD`: Finite segment list; supports full concurrent fetch, byte-range resume, and accurate progress ETA.
  - `EVENT`: Append-only playlist; polls until `#EXT-X-ENDLIST` appears.
  - `LIVE` (sliding window): Tracks `#EXT-X-MEDIA-SEQUENCE` and polls at `targetDuration / 2` (backing off on unchanged playlists). Starts at the live edge (typically 3 target durations back) unless `fromStart` is requested and segments remain available.
- **Byte-range segments (`#EXT-X-BYTERANGE`):** Tracks explicit offset/length and running offset when omitted.
- **Initialization segments (`#EXT-X-MAP`):** Fetches once per map URI (cached via `cache.Group`), emits before the first dependent fragment, and re-emits across discontinuities when the map changes.
- **Discontinuities (`#EXT-X-DISCONTINUITY`):** Emits a discontinuity event downstream so muxers/players reset timestamps cleanly instead of corrupting audio sync.
- **Encryption and DRM (fail closed):**
  - `METHOD=NONE`: Plaintext passthrough.
  - `METHOD=AES-128`: Pure-Go `crypto/aes` + CBC decryption with PKCS#7 unpadding. Uses `#EXT-X-KEY` `IV` if supplied, otherwise the big-endian 128-bit media sequence number per RFC 8216. Key URLs are coalesced via `cache.Group` and fetched through `transport` (preserving cookies and auth headers).
  - `METHOD=SAMPLE-AES`, `SAMPLE-AES-CTR`, `skd://` (FairPlay), PlayReady, Widevine, Adobe Flash Access (`#EXT-X-FAXS-CM:`): **Fail closed immediately** with `*media.Error` (`Kind: ErrDRMProtected`). Never attempt decryption or invoke external bypass tools.
- **Subtitle playlists:** WebVTT segments are stripped of duplicate headers and shifted using `X-TIMESTAMP-MAP` when present before forwarding to `pipeline`.

### 3. DASH (`mpd`)

The DASH downloader supports static (VOD) and dynamic (live) MPEG-DASH manifests parsed by `extract/manifest`:

- **Addressing modes:** `SegmentTemplate` (both `$Number$` and `$Time$` with `SegmentTimeline` `S`/`r`/`d` expansion, including `r="-1"` until period end), `SegmentList`, and `SegmentBase` (single-file byte-range `indexRange` / `sidx` box).
- **Initialization segment:** Fetches `initialization` URL/range once per representation and prepends it to the track stream.
- **Adaptation sets:** Audio, video, and subtitle representations stay as independent `StreamReader` tracks inside the `StreamPlan` so `pipeline` can mux or write sidecars cleanly.
- **Multi-period manifests:** Walks periods sequentially in presentation order, emitting period-boundary events when codec parameters or initialization segments change.
- **Dynamic (live) manifests:** Computes the live edge using `availabilityStartTime`, `minimumUpdatePeriod`, `timeShiftBufferDepth`, and `suggestedPresentationDelay`. Polls manifest updates cleanly and tolerates clock skew against server `Date` headers.
- **Content protection:** Any `<ContentProtection>` element specifying DRM schemes (Widevine, PlayReady, FairPlay, CENC without caller-provided clear keys) **fails closed** with `*media.Error` (`Kind: ErrDRMProtected`).

### 4. Fragmented HTTP MP4 (`fMP4`)

Handles progressive fragmented MP4 sources delivering an initialization segment (`ftyp` + `moov`) followed by sequential `moof` + `mdat` fragment pairs. Uses concurrent byte-range fetching when fragment URLs or `sidx` byte ranges are known, otherwise falls back to sequential streaming with mid-stream range resume.

### 5. Smooth Streaming (`ISM`)

Parses ISM manifests and downloads raw audio/video fragments. Synthesizes the required PIFF/MP4 initialization header (`ftyp`, `moov`, `mvhd`, `trak`, `mvex`) in pure Go (matching the container layout in `yt_dlp/downloader/ism.py`) so downstream players and `ffmpeg` receive a valid fragmented MP4 stream without requiring external tools.

### 6. RTMP / RTMPS / RTMPE

Legacy Flash streaming protocols are isolated behind the protocol registry:

- Default pure-Go builds delegate RTMP/RTMPS/RTMPE to the `external` adapter (`ffmpeg`) when available, failing closed with `ErrExternalTool` if missing.
- An optional pure-Go RTMP reader adapter can satisfy the same `Downloader` interface later without changing core engine code.
- `RTMPE` is treated as transport-encrypted streaming only; DRM-protected streams still fail closed.

### 7. WebSocket and Generic Live Streams

The `websocket` downloader wraps RFC 6455 connections (using the same proxy and cookie configuration from `transport`) into a sequential `StreamReader`. Supports ping/pong keepalive, graceful close framing, and optional reconnect callback for fragmented live feeds.

### 8. MHTML / Storyboards

Assembles storyboard thumbnail tiles and metadata manifests into an RFC 2557 MHTML archive in pure Go. Strictly bounded memory: each tile streams directly into the multipart output writer rather than accumulating all images in RAM.

### 9. External Tool Delegate Fallback

When explicitly requested (`--downloader ffmpeg`) or required by a protocol without a native reader (for example RTMP), the `external` downloader launches the tool using strict argument slices (never shell interpolation), streams output from `stdout` (`pipe:1`) into a `StreamReader`, captures bounded `stderr` for diagnostics, and terminates the entire process group on context cancellation.

## Concurrency and Backpressure Model

```mermaid
flowchart LR
    Sched["Range or Segment Scheduler"] --> Sem["Budget Gate (Max Workers and BufferBytes)"]
    Sem --> W1["Worker 1"]
    Sem --> W2["Worker 2"]
    Sem --> WN["Worker N"]
    W1 --> Pool["Pooled Byte Buffers"]
    W2 --> Pool
    WN --> Pool
    Pool --> Reorder["Bounded Reorder Ring (nextExpected)"]
    Reorder --> Reader["StreamReader.Read"]
    Reader --> Sink["Pipe / stdout / ffmpeg / .part File"]
    Sink -.->|"Slow read pauses slot release"| Reorder
    Reorder -.->|"Full ring pauses Scheduler"| Sem
```

### Memory Budget Math

Every transfer obeys a hard, configurable memory ceiling:

```text
TotalBufferBytes = min(BufferBytes, Concurrency * ChunkBytes)
PeakHeapEstimate = TotalBufferBytes + (2 * ReadFrameBytes) + ManifestOverhead
```

Concrete defaults:

| Profile | `Concurrency` | `ChunkBytes` | `BufferBytes` Cap | Approximate Peak Stream Memory |
| --- | --- | --- | --- | --- |
| Low memory / pipe (`mpv`) | 2 | 1 MiB | 4 MiB | ~4.5 MiB |
| Default balanced | 4 | 4 MiB | 16 MiB | ~16.5 MiB |
| High throughput (VOD file) | 8 | 4 MiB | 32 MiB | ~32.5 MiB (smaller in file mode with `WriteAt`) |
| Live HLS / DASH | 2 | Per-segment cap | 12 MiB | ~12.5 MiB |

Buffers are recycled through a sized `sync.Pool` (or bounded free-list channel per engine instance so GC does not retain oversized buffers across idle clients). Single oversized segments above `ChunkBytes` stream incrementally in 64 KiB read frames instead of buffering the entire segment in RAM.

### Dual-Track Synchronization

When a `StreamPlan` selects separate video and audio tracks, the engine runs one bounded `StreamReader` per track sharing a single combined `BufferBytes` budget. In pipe muxing mode, interleaving is paced by the muxer reading from both tracks so neither track runs arbitrarily far ahead and blows memory or drops the other track's connection.

## Retry, Expiration, and Recovery Semantics

Failures fall into four distinct recovery classes:

| Failure Class | Example | Action |
| --- | --- | --- |
| Transient chunk / connection drop | TCP reset, `io.ErrUnexpectedEOF`, `502`/`503`/`429`, read stall timeout | Resume the exact interrupted byte range (`Range: bytes=<offset>-`) or retry that segment with jittered backoff. |
| Expired CDN URL | `403 Forbidden` or `410 Gone` mid-download when `Refresh != nil` | Invoke `RefreshFunc(ctx, formatID)` under a singleflight guard, validate the new format matches length/codec, swap URL, and resume from the exact byte/segment cursor. |
| Missing live / optional segment | `404` on a single HLS/DASH segment | On VOD: retry up to `SegmentRetries`; fail closed by default unless caller enables `SkipUnavailableSegments`. On live: skip with warning event if the sliding window rolled past it. |
| Fatal error | `ErrDRMProtected`, `ErrCanceled`, broken pipe, mismatched `ETag` on unresumable stream, exhausted retries | Stop all workers immediately, cancel sibling contexts, release buffers, and return typed `*media.Error`. |

### Stall and Read Timeouts

Streaming downloads **never** use a wall-clock timeout covering the whole transfer. Instead, each socket read enforces an independent **stall deadline** (default 20 s):

- If zero bytes arrive within `StallTimeout`, the worker aborts that connection, records a retryable timeout, and reconnects from the last delivered byte offset.
- For live playlists, if no new segment appears for `3 * targetDuration` (minimum 30 s) without `#EXT-X-ENDLIST`, emit a stall event and fail with `ErrProtocol` only after the configured live idle limit.

### Singleflight Refresh Protection

When 4 concurrent workers hit `403` simultaneously on an expiring signed URL, all 4 funnel through one `RefreshFunc` call (keyed by format ID). At most `MaxRefreshAttempts` (default 2) refreshes run per transfer to prevent infinite `403` loops.

## Pipe Safety

Pipe safety is a hard invariant of `yt-dlu`:

1. **Strict stream separation:** Raw media bytes go only to `stdout` (in CLI pipe commands) or the caller's `io.Writer`. Progress bars, warnings, errors, and debug logs go strictly to `stderr`.
2. **Zero accidental corruption:** Before writing byte 0 to `stdout`, the engine finishes extraction, format selection, and header validation. Errors before byte 0 print a clean message to `stderr` and write zero bytes to `stdout`.
3. **Broken pipe (`EPIPE` / `SIGPIPE`) handling:** When a downstream reader closes early (for example, `mpv` quits or `head -c 1M` finishes), Go receives `syscall.EPIPE` or `io.ErrClosedPipe`. The engine immediately cancels the worker context, closes upstream HTTP sockets, avoids writing any noisy stack trace, and maps the exit cleanly to cancellation/broken-pipe status (see [09-cli-and-ux.md](09-cli-and-ux.md)).
4. **No temp files in pipe mode:** Pipe commands refuse stages declaring `NeedsSeek` unless the caller explicitly enables temporary buffering.

## Related Documents

- [02-architecture.md](02-architecture.md) — Layer DAG and `ytdlu.Client` API.
- [03-core-types-and-errors.md](03-core-types-and-errors.md) — `StreamPlan`, `Format`, `Progress`, and `*media.Error`.
- [06-networking-and-auth.md](06-networking-and-auth.md) — Transport middleware, retries, and `proxypool/v2`.
- [08-media-pipeline-and-muxing.md](08-media-pipeline-and-muxing.md) — Inline pipe stages, finalized file stages, and `ffmpeg` muxing.
- [09-cli-and-ux.md](09-cli-and-ux.md) — `stream` command, Unix pipe recipes, and exit codes.
