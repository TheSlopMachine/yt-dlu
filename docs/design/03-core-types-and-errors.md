# Core Types and Errors

Every layer in `yt-dlu` communicates through the strongly typed domain model and structured error contract defined in package `media` (`github.com/TheSlopMachine/yt-dlu/media`).

`media` depends only on the Go standard library. It replaces `yt-dlp`'s untyped `info_dict` with immutable, self-documenting Go structs, explicit capabilities, a formal format selector AST, and errors matched strictly with `errors.Is` and `errors.As`.

---

## Why Replace `info_dict`

In dictionary-driven designs, any stage can read, mutate, misspell, or invent keys at runtime. Callers cannot tell whether a field is absent, empty, nil, or the wrong type without inspecting dozens of call sites.

`media` removes that failure class:

- **Compile-time contracts.** Field names and types are checked by the Go compiler across extractors, formatters, downloaders, pipelines, and CLI serializers.
- **Explicit optionality.** Required identity fields are plain values; optional values use pointers or typed slices with documented zero semantics.
- **Controlled extensibility.** Site-specific metadata (such as SponsorBlock segments or chapters) lives in strongly typed structs or namespaced `Extension` entries rather than polluting core fields.
- **Stable wire format.** JSON serialization derives from explicit tags and a versioned schema envelope.

---

## Domain Model Overview

```mermaid
classDiagram
    class Media {
        +string ID
        +string Extractor
        +string WebURL
        +string Title
        +time.Duration Duration
        +LiveStatus LiveStatus
        +[]Format Formats
        +[]Subtitle Subtitles
        +[]Chapter Chapters
        +[]Thumbnail Thumbnails
        +[]Extension Extensions
    }

    class Collection {
        +string ID
        +string Title
        +string WebURL
        +int TotalCountHint
        +Items(ctx) iter.Seq2
        +Cursor() string
    }

    class Format {
        +string ID
        +string URL
        +Protocol Protocol
        +Container Container
        +Codec VideoCodec
        +Codec AudioCodec
        +int Width
        +int Height
        +float64 FrameRate
        +int64 Bitrate
        +bool DRMProtected
        +[]Header Headers
    }

    class StreamPlan {
        +[]Track Tracks
        +Container TargetContainer
        +MuxStrategy MuxStrategy
        +bool RequiresExternalTool
        +bool Streamable
    }

    class Track {
        +TrackRole Role
        +Format Format
        +string Language
        +bool Default
        +bool Forced
    }

    class Capabilities {
        +bool SupportsPipe
        +bool NeedsSeek
        +bool NeedsExternalTool
        +bool SupportsResume
        +bool SupportsLive
        +bool Idempotent
    }

    class Event {
        +EventKind Kind
        +time.Time Timestamp
        +string MediaID
        +Progress Progress
        +string Message
        +*Error Error
    }

    Collection "1" --> "*" Media : yields lazily
    Media "1" --> "*" Format : offers
    StreamPlan "1" --> "*" Track : binds
    Track "1" --> "1" Format : references
```

---

## Core Types in Package `media`

### `Media`

Represents one playable or downloadable item. Once returned by an extractor, callers treat `*Media` as read-only.

| Field | Type | Notes |
|---|---|---|
| `SchemaVersion` | `int` | Current domain schema version (`1`). |
| `ID` | `string` | Platform-scoped stable identifier (required). |
| `Extractor` | `string` | Registered extractor name (e.g. `"youtube"`). |
| `WebURL` | `string` | Canonical web page URL for re-extraction and metadata. |
| `OriginalURL` | `string` | Caller-supplied URL before normalization or redirect. |
| `Title` | `string` | Primary human-readable title. |
| `Description` | `string` | Plain-text description, if provided. |
| `Uploader` | `string` | Channel, author, or creator display name. |
| `UploaderID` | `string` | Stable creator identifier when available. |
| `ChannelURL` | `string` | Canonical creator page URL. |
| `PublishedAt` | `*time.Time` | UTC publication timestamp when known. |
| `Duration` | `time.Duration` | Total duration; zero for unknown or active live streams. |
| `LiveStatus` | `LiveStatus` | `LiveNotLive`, `LiveActive`, `LiveUpcoming`, `LiveWasLive`, `LivePostLive`. |
| `Availability` | `Availability` | `AvailabilityPublic`, `AvailabilityUnlisted`, `AvailabilityPrivate`, `AvailabilitySubscriberOnly`. |
| `AgeLimit` | `int` | Minimum age rating (`0` when unrestricted or unknown). |
| `Tags` | `[]string` | Optional platform tags. |
| `Language` | `string` | BCP 47 primary language tag when known. |
| `Formats` | `[]Format` | Candidate media streams offered by the platform. |
| `Subtitles` | `[]Subtitle` | Manual and automatic subtitle tracks. |
| `Chapters` | `[]Chapter` | Ordered timeline chapter markers. |
| `Thumbnails` | `[]Thumbnail` | Candidate preview images sorted or tagged by size. |
| `Extensions` | `[]Extension` | Optional typed extension payloads (e.g. sponsor segments). |
| `FetchedAt` | `time.Time` | UTC timestamp when extraction completed. |

### `Collection`

Represents a playlist, channel, feed, album, or search result without buffering every item in memory.

```go
type Collection struct {
	ID             string
	Extractor      string
	WebURL         string
	Title          string
	Description    string
	Uploader       string
	TotalCountHint int // -1 when platform does not report total count.
	// private page fetcher and cursor state
}

// Items yields entries lazily using Go's range-over-func iterator.
// Returning early from the loop cancels further pagination immediately.
func (collection *Collection) Items(ctx context.Context) iter.Seq2[*Media, error]

// Cursor returns an opaque pagination token for resuming in a later run.
func (collection *Collection) Cursor() string
```

Rules:
- Breaking out of `for item, err := range collection.Items(ctx)` stops further HTTP requests immediately.
- A single failing entry can be yielded with a non-nil `*media.Error`; the caller decides whether to stop or continue on recoverable item errors (such as `ErrGeoBlocked` or `ErrNotFound`).
- `Cursor()` returns a stable opaque token so large archives can resume without re-scanning earlier pages.

### `Format`, `Codec`, and `Container`

`Format` describes one downloadable stream representation.

```go
type Protocol string

const (
	ProtocolHTTP      Protocol = "http"
	ProtocolHTTPS     Protocol = "https"
	ProtocolHLS       Protocol = "hls"
	ProtocolDASH      Protocol = "dash"
	ProtocolFMP4      Protocol = "fmp4"
	ProtocolISM       Protocol = "ism"
	ProtocolRTMP      Protocol = "rtmp"
	ProtocolRTMPE     Protocol = "rtmpe"
	ProtocolRTMPS     Protocol = "rtmps"
	ProtocolWebSocket Protocol = "websocket"
	ProtocolMHTML     Protocol = "mhtml"
)

// NormalizeProtocol maps common manifest and scheme aliases to canonical Protocol values:
// "m3u8" -> ProtocolHLS, "mpd" -> ProtocolDASH, "ws"/"wss" -> ProtocolWebSocket.

type Container string

const (
	ContainerUnknown Container = ""
	ContainerMP4     Container = "mp4"
	ContainerMKV     Container = "mkv"
	ContainerWebM    Container = "webm"
	ContainerM4A     Container = "m4a"
	ContainerMP3     Container = "mp3"
	ContainerOpus    Container = "opus"
	ContainerFLAC    Container = "flac"
	ContainerMPEGTS  Container = "mpegts"
	ContainerOGG     Container = "ogg"
)

type CodecFamily string

const (
	CodecUnknown CodecFamily = ""
	CodecH264    CodecFamily = "h264"
	CodecH265    CodecFamily = "h265"
	CodecVP9     CodecFamily = "vp9"
	CodecAV1     CodecFamily = "av1"
	CodecAAC     CodecFamily = "aac"
	CodecOpus    CodecFamily = "opus"
	CodecVorbis  CodecFamily = "vorbis"
	CodecMP3     CodecFamily = "mp3"
	CodecFLAC    CodecFamily = "flac"
)

type Codec struct {
	Family  CodecFamily // Normalized family for format queries and compatibility checks.
	Profile string      // Raw codec string from manifest (e.g. "avc1.640028", "opus").
}

type Format struct {
	ID            string
	URL           string
	ManifestURL   string
	Protocol      Protocol
	Container     Container
	VideoCodec    Codec
	AudioCodec    Codec
	Width         int
	Height        int
	FrameRate     float64
	DynamicRange  string // "SDR", "HDR10", "HLG", "DV"
	Bitrate       int64  // Total bits per second when known.
	VideoBitrate  int64
	AudioBitrate  int64
	SampleRate    int
	AudioChannels int
	SizeBytes     int64 // Exact or manifest size; 0 when unknown.
	SizeIsApprox  bool
	Language      string
	Preference    int // Extractor-assigned relative tie-breaker.
	DRMProtected  bool
	ExpiresAt     *time.Time
	Headers       []Header
	RequestSpec   RequestSpec
}
```

Convenience predicates keep downstream code readable:
- `format.HasVideo() bool` (`VideoCodec.Family != CodecUnknown` or `Height > 0`)
- `format.HasAudio() bool` (`AudioCodec.Family != CodecUnknown`)
- `format.IsCombined() bool` (`HasVideo() && HasAudio()`)
- `format.IsAudioOnly() bool` (`HasAudio() && !HasVideo()`)
- `format.IsVideoOnly() bool` (`HasVideo() && !HasAudio()`)

### `StreamPlan` and `Track`

`format.Select` converts a `*Media` and selector expression into an executable `StreamPlan`.

```go
type TrackRole string

const (
	TrackVideo    TrackRole = "video"
	TrackAudio    TrackRole = "audio"
	TrackSubtitle TrackRole = "subtitle"
	TrackCombined TrackRole = "combined"
)

type MuxStrategy string

const (
	MuxNone        MuxStrategy = "none"         // Single stream passthrough.
	MuxPureGoFMP4  MuxStrategy = "pure_go_fmp4" // Fragment concatenation without external tools.
	MuxFFmpegPipe  MuxStrategy = "ffmpeg_pipe"  // Streamable container mux via stdin/pipes.
	MuxFFmpegFile  MuxStrategy = "ffmpeg_file"  // Finalized local mux on seekable files.
)

type Track struct {
	Role     TrackRole
	Format   Format
	Language string
	Default  bool
	Forced   bool
}

type StreamPlan struct {
	MediaID              string
	Tracks               []Track
	TargetContainer      Container
	MuxStrategy          MuxStrategy
	Streamable           bool
	RequiresExternalTool bool
}
```

### `Subtitle`, `Chapter`, `Thumbnail`, and Extensions

```go
type Subtitle struct {
	Language  string // BCP 47 tag (e.g. "en", "ru").
	Name      string
	Format    string // "vtt", "srt", "ass", "ttml", "json3"
	URL       string
	Automatic bool
	Headers   []Header
}

type Chapter struct {
	Title string
	Start time.Duration
	End   time.Duration
}

type Thumbnail struct {
	ID         string
	URL        string
	Width      int
	Height     int
	Preference int
}

type SponsorSegment struct {
	Category   string // "sponsor", "intro", "outro", "selfpromo", "interaction", "filler"
	Action     string // "skip", "mute", "chapter"
	Start      time.Duration
	End        time.Duration
	Confidence float64
}

// Extension carries optional, namespaced data without bloating Media.
// Values are immutable JSON-serializable payloads identified by Namespace.
type Extension struct {
	Namespace string // e.g. "yt-dlu.sponsorblock.v1"
	Payload   json.RawMessage
}
```

Using `Extension` lets optional integrations (such as SponsorBlock) attach rich data while keeping the core `Media` struct clean and stable.

### `Header`, `RequestSpec`, and `ResponseMeta`

Passing raw `http.Header` maps across layers invites accidental mutation. `media` uses immutable key/value slices for request and response metadata.

```go
type Header struct {
	Name  string // Canonical header name (e.g. "Referer").
	Value string
}

type RequestSpec struct {
	Method          string // Defaults to "GET" when empty.
	URL             string
	Headers         []Header
	Body            []byte
	FollowRedirects *bool
	Profile         string // Optional transport client profile hint.
}

type ResponseMeta struct {
	URL          string // Final URL after redirects.
	StatusCode   int
	Headers      []Header
	ETag         string
	LastModified string
	FromCache    bool
	Duration     time.Duration
}
```

Header values marked sensitive (such as `Authorization`, `Cookie`, `Proxy-Authorization`) are automatically redacted by `RequestSpec` / `ResponseMeta` formatting helpers.

### `Capabilities`

One declarative struct advertises runtime requirements for extractors, downloaders, and pipeline stages.

```go
type Capabilities struct {
	SupportsPipe      bool // Can run against non-seekable streams / stdout.
	NeedsSeek         bool // Requires seekable file access.
	NeedsExternalTool bool // Requires an external binary such as ffmpeg or a JS runtime.
	SupportsResume    bool // Supports byte-range or segment resume from saved state.
	SupportsLive      bool // Supports live or unbounded streams.
	SupportsPlaylist  bool // Extractor yields Collection sequences.
	SupportsAuth      bool // Accepts authentication or cookie providers.
	Idempotent        bool // Safe to re-run on the same input without duplicate side effects.
}
```

### `Event` and `Progress`

Structured events decouple engine execution from CLI rendering, logging, and library UIs.

```go
type EventKind string

const (
	EventResolveStart EventKind = "resolve_start"
	EventResolved     EventKind = "resolved"
	EventPlanned      EventKind = "planned"
	EventStart        EventKind = "start"
	EventProgress     EventKind = "progress"
	EventRetry        EventKind = "retry"
	EventRefreshURL   EventKind = "refresh_url"
	EventMuxStart     EventKind = "mux_start"
	EventComplete     EventKind = "complete"
	EventError        EventKind = "error"
)

type Progress struct {
	TrackRole       TrackRole
	BytesDownloaded int64
	BytesTotal      int64 // 0 when unknown (live or chunked without Content-Length).
	Percent         float64
	BytesPerSecond  int64
	ETA             time.Duration
	SegmentsDone    int
	SegmentsTotal   int
	Attempt         int
}

type Event struct {
	SchemaVersion int
	Kind          EventKind
	Timestamp     time.Time
	MediaID       string
	URL           string // Redacted canonical URL.
	Progress      Progress
	Message       string
	Error         *Error
}
```

---

## Format Selector AST and Query Design

Package `format` (`github.com/TheSlopMachine/yt-dlu/format`) compiles user format selector expressions into a small immutable AST and evaluates it against `media.Media.Formats`.

### Selector Grammar

```text
selector  := fallback
fallback  := merge ( "/" merge )*
merge     := term ( "+" term )*
term      := ( preset | format_id | "(" fallback ")" ) filter*
preset    := "best" | "worst" | "bestvideo" | "bestaudio" | "worstvideo" | "worstaudio"
filter    := "[" predicate "]"
predicate := field operator value
operator  := "=" | "!=" | "<" | "<=" | ">" | ">=" | "^=" | "$=" | "*="
```

### AST Nodes

| Node | Purpose | Example |
|---|---|---|
| `FallbackNode` | Tries alternatives left-to-right; returns the first plan that succeeds. | `bestvideo+bestaudio/best` |
| `MergeNode` | Combines independent tracks (typically video + audio) into one `StreamPlan`. | `bestvideo[height<=1080]+bestaudio` |
| `PresetNode` | Ranks candidates by role and quality preference. | `bestaudio`, `worstvideo` |
| `IDNode` | Matches one exact `Format.ID`. | `140`, `hls-1080p` |
| `FilterNode` | Applies numeric, string, or boolean predicates over `Format` fields. | `[height<=720][vcodec=av1]` |

### Allowed Filter Fields

`id`, `container`, `protocol`, `vcodec`, `acodec`, `width`, `height`, `fps`, `bitrate`, `vbitrate`, `abitrate`, `size`, `lang`, `dynamic_range`, `has_video`, `has_audio`, `drm`.

### Deterministic Evaluation and Tie-Breaking

1. Reject any format with `DRMProtected == true` unless the caller explicitly requests metadata inspection only. Download planning fails closed with `media.ErrDRMProtected` when only DRM formats exist.
2. Evaluate filter predicates strictly. Unknown field names or invalid operators fail fast at parse time with `media.ErrInvalidInput`.
3. Rank candidates deterministically using a fixed tuple (highest first for `best*`, lowest first for `worst*`):
   - `Preference` (extractor-supplied)
   - `Height` (for video/combined)
   - `FrameRate`
   - `VideoBitrate` / `AudioBitrate` / `Bitrate`
   - `Codec` efficiency order (configurable; default prefers widely playable streams unless caller filters explicitly)
   - `Format.ID` (lexicographic final tie-breaker so results never depend on slice order)
4. If no branch of a `FallbackNode` yields a valid plan, return `*media.Error` wrapping `media.ErrNotFound` with a hint showing available resolutions or containers.

### Common Examples

| Expression | Meaning |
|---|---|
| `best` | Best combined stream (or best single stream if only one exists). |
| `bestvideo[height<=1080]+bestaudio/best` | Up to 1080p video merged with best audio, falling back to best combined. |
| `bestaudio[acodec=opus]/bestaudio` | Prefer Opus audio; fall back to any best audio stream. |
| `best[container=mp4][height<=720]` | Single MP4 stream up to 720p (zero muxing needed). |

---

## Errors and Wrapping Contract

Callers match errors strictly with `errors.Is` and `errors.As`. Code and tests never inspect `.Error()` strings to branch behavior.

### Sentinel Errors

| Sentinel | Meaning | Retryable by default | Typical CLI exit category |
|---|---|---|---|
| `media.ErrInvalidInput` | Malformed URL, invalid selector, bad option, or invalid template. | No | Usage / invalid input (`2`) |
| `media.ErrUnsupported` | No extractor, protocol downloader, or codec handler supports this target. | No | Unsupported (`3`) |
| `media.ErrNotFound` | Media removed, private, expired, or no format matched selector. | No | Not found (`3`) |
| `media.ErrAuthRequired` | Login, cookie, API key, or OAuth token required or rejected (`401`/`403`). | No (unless token refresh succeeds) | Auth / access (`4`) |
| `media.ErrGeoBlocked` | Platform restricted access based on region or exit IP. | No (unless proxy changes region) | Auth / access (`4`) |
| `media.ErrDRMProtected` | Encrypted or DRM-protected stream detected; fails closed. | No | Auth / access (`4`) |
| `media.ErrRateLimited` | Upstream throttled or returned HTTP `429` / rate limit signal. | Yes (honor `RetryAfter`) | Network / transient (`5`) |
| `media.ErrProtocol` | Corrupt manifest, invalid HTTP range, unexpected body, or challenge failure. | Sometimes (transient network vs schema drift) | Network / transient (`5`) |
| `media.ErrExhausted` | Retry budget or fallback chain exhausted before success. | No | General (`1`) |
| `media.ErrExternalTool` | Required binary (`ffmpeg`, `ffprobe`, JS runtime) missing or exited non-zero. | No | External tool (`6`) |
| `media.ErrCanceled` | Caller canceled `ctx`, timed out, or closed output pipe (`SIGPIPE`). | No | Canceled (`7`) for `SIGINT`/`SIGTERM`/deadline; intentional downstream `EPIPE`/`SIGPIPE` exits `0` at CLI layer |
| `media.ErrConflict` | Destination already exists without overwrite, or archive/state conflict. | No | Conflict (`8`) |

### Structured Error Type (`*media.Error`)

```go
type Error struct {
	Kind       error         // One of the sentinel errors above.
	Retryable  bool          // Explicit decision; callers do not guess from status codes.
	Extractor  string        // Extractor name when known.
	URL        string        // Redacted URL without credentials or secret query tokens.
	HTTPStatus int           // Zero when not tied to an HTTP response.
	RetryAfter time.Duration // Parsed from Retry-After when available.
	Message    string        // Plain, short description of what happened.
	Hint       string        // Actionable next step for the user or operator.
	Cause      error         // Underlying error preserved for errors.Is / errors.As.
}

// New constructs a redacted *Error for the given sentinel kind.
func New(kind error, extractor, rawURL, message string) *Error

// Wrap constructs a redacted *Error preserving cause for errors.Is and errors.As.
func Wrap(kind error, extractor, rawURL, message string, cause error) *Error

func (failure *Error) Error() string
func (failure *Error) Unwrap() error // Returns failure.Cause (and joins Kind via Is).
func (failure *Error) Is(target error) bool
```

`Is(target)` returns `true` when `target == failure.Kind`, and `Unwrap()` returns `failure.Cause`. That means:
- `errors.Is(err, media.ErrRateLimited)` matches even when wrapped inside additional context.
- `errors.Is(err, context.Canceled)` matches when `Cause` wraps `context.Canceled`.
- `errors.As(err, &failure)` extracts `Retryable`, `HTTPStatus`, `RetryAfter`, `Extractor`, and `Hint`.

### Error Redaction Rule

Before constructing `*media.Error`, constructors strip:
- URL userinfo (`user:password@host`)
- Query parameters matching known secret names (`token`, `sig`, `signature`, `key`, `auth`, `expires`, `cookie`, `access_token`)
- Authorization and cookie header values

Secrets never cross the error boundary into terminal output, JSON error events, or logs.

---

## Immutability and Ownership Rules

1. **Extractors own creation; callers own reading.** Once an extractor returns `*media.Media`, it must not retain mutable references to its slices (`Formats`, `Subtitles`, `Chapters`, `Thumbnails`, `Headers`).
2. **Clone on boundary mutations.** If a planner, downloader, or refresh hook derives a modified `Format`, it copies the value and clones `Headers` before changing anything.
3. **Read-only events.** `Event` values passed to observers are treated as snapshots. Observers that queue events asynchronously copy them only if mutating; `yt-dlu` never reuses an `Event`'s slice backing arrays.
4. **No shared mutable global maps.** Static lookup tables (such as codec family maps) are read-only after package initialization.
5. **Explicit ownership of streams.** Whoever creates a `*ytdlu.Stream` or `downloader.StreamReader` owns calling `Close()`. Closing is idempotent.

---

## JSON Serialization Stability Guarantees

`yt-dlu` treats JSON output (`--json` and `--jsonl` NDJSON streams) as a public machine contract.

### Rules

- **Explicit schema version.** Every top-level `Media` and `Event` JSON object carries `"schema_version": 1`.
- **Canonical snake_case field names.** Go structs use `json:"field_name"` tags matching full words (`media_id`, `bytes_downloaded`, `retry_after_ms`, `drm_protected`, `target_container`).
- **RFC 3339 UTC timestamps.** All `time.Time` values serialize as UTC RFC 3339 strings.
- **Explicit duration units.** Durations in JSON use integer milliseconds (`duration_ms`, `start_ms`, `end_ms`, `eta_ms`) rather than Go's opaque nanosecond integers.
- **Additive minor changes.** New optional fields may be added under the same `schema_version`. Consumers must ignore unknown fields.
- **Breaking changes bump `schema_version`.** Renaming a field, removing a field, or changing its JSON type requires incrementing `schema_version` and documenting the change in release notes.
- **Deterministic empty slices.** Collection fields like `formats`, `subtitles`, `chapters`, and `thumbnails` serialize as `[]` rather than `null` when empty, so `jq` filters stay concise.
- **NDJSON event streaming.** With `--jsonl`, each line on `stdout` is one complete, self-contained `Event` JSON object flushed immediately with `\n`.
