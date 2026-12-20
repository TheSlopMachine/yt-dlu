# 09 — CLI and UX

The `yt-dlu` command line is built for humans and Unix pipes alike. It stays small, predictable, and quiet when piped. Every user-facing feature delegates directly to the `ytdlu` library package; presentation lives strictly inside `internal/cli`.

## Design Goals

- **Small command surface.** A handful of clear verbs replace hundreds of overlapping options.
- **Smart defaults.** Running `yt-dlu <url>` downloads the best compatible media without extra flags.
- **Pipe safety.** `stdout` carries data only. `stderr` carries progress, warnings, and errors.
- **Predictable scripting.** Deterministic exit codes and stable `--json` / `--jsonl` output support automation.
- **Calm terminals.** Adaptive color, clean progress bars, and actionable errors replace walls of raw logs.

### Contrast with Legacy Tooling

| Aspect | Legacy `yt-dlp` Model | `yt-dlu` Model |
|---|---|---|
| Option surface | Hundreds of flat flags on a single command | Small grouped subcommands with ~32 cohesive flags |
| Default action | Download via monolithic option dictionary | Bare `yt-dlu <url>` maps directly to `yt-dlu get <url>` |
| Pipe output | Requires `-o -` plus `-q --no-warnings` discipline | `yt-dlu stream <url>` writes media bytes to `stdout` by default |
| Machine output | `--dump-json` / `--print` mini-language | Explicit `--json` and streaming `--jsonl` (NDJSON) |
| Error messages | Raw tracebacks or single-line strings | Structured summary: what happened, why, what to do next |
| Exit codes | Broad 0/1/2/101 split | Deterministic 0–8 table mapped directly to `media` error sentinels |
| Localization | English only | English and Russian via `lifecycle/text` catalogs |

## Command Tree

Commands follow the three help groups defined by `github.com/TheSlopMachine/lifecycle`: `run`, `configure`, and `maintain`.

```text
yt-dlu <url>...                      Smart default; delegates to `get`
│
├── Run
│   ├── get <url>...                 Download media to files (or `-o -` for stdout)
│   ├── stream <url>                 Stream media bytes directly to stdout
│   ├── info <url>...                Print metadata summary (or `--json` / `--jsonl`)
│   ├── formats <url>                List available streams, codecs, and sizes
│   └── sites                        List supported extractors, tiers, and capabilities
│
├── Configure
│   └── config                       Interactive configuration menu (lifecycle)
│       ├── init [--force]           Write a commented template file
│       ├── get KEY                  Print the resolved value of a key
│       ├── set KEY VALUE            Validate and store a key in the file
│       ├── unset KEY                Remove a key and restore its default
│       ├── list                     Show all keys, sources, and descriptions
│       └── migrate [--check]        Apply or verify configuration migrations
│
└── Maintain
    ├── doctor [--network]           Check tools, config, paths, proxy, and disk space
    ├── update [--check] [--force]   Update binary from GitHub releases or package manager
    ├── version                      Print version, commit, build time, and installation
    ├── completion <shell>           Generate bash, zsh, fish, or powershell completion
    └── help [command]               Show localized help for any command
```

### Smart Default Rule

If the first positional argument is not a known subcommand name and parses as a URL or `-` (stdin list), the root command dispatches to `get`. Passing no arguments prints concise usage help and exits `0`.

An explicit `yt-dlu get <url>` is always preferred in scripts so future subcommand additions cannot collide with unusual input.

### Intentionally Omitted Commands

`yt-dlu` is a pure CLI tool. It does not register `serve`, `daemon`, `status`, or `update-agent` commands unless a future release explicitly opts in to a server mode. See [10-configuration-and-lifecycle.md](10-configuration-and-lifecycle.md) for the lifecycle policy.

## Flags

Flags use full English words. Single-letter short aliases are reserved for high-frequency options only.

### Selection and Output (`get`, `stream`, `info`, `formats`)

| Flag | Short | Commands | Description |
|---|---|---|---|
| `--format <selector>` | `-f` | `get`, `stream`, `info` | Format selector expression (for example `best[height<=1080]`) |
| `--audio-only` | `-a` | `get`, `stream` | Select best audio track only |
| `--output <template>` | `-o` | `get` | Output file path or template; `-` writes bytes to `stdout` |
| `--directory <path>` | `-d` | `get` | Base directory for output files |
| `--container <format>` | | `get`, `stream` | Preferred container (`mp4`, `mkv`, `webm`, `opus`, `mpegts` / alias `ts`, `m4a`) |
| `--subtitles` | | `get` | Download or embed subtitles |
| `--subtitle-language <codes>` | | `get`, `info` | Comma-separated BCP-47 language list (for example `en,ru`) |
| `--chapters` | | `get` | Embed chapter markers when container supports them |
| `--thumbnail` | | `get` | Save or embed cover thumbnail |
| `--metadata` | | `get` | Write container metadata tags (default `true` for file downloads) |
| `--archive <path>` | | `get` | Record completed media IDs to skip duplicates |
| `--overwrite` | | `get` | Replace existing output files |
| `--continue` / `--no-continue` | | `get` | Resume partial `.part` downloads (default `true`) |
| `--print-path` | | `get` | Write final output file path(s) to `stdout` (implies UI on `stderr`) |

### Collection Control (`get`, `info`)

| Flag | Commands | Description |
|---|---|---|
| `--items <spec>` | `get`, `info` | Select playlist entries (for example `1-5,8,12-`) |
| `--limit <count>` | `get`, `info` | Stop after downloading or inspecting `<count>` entries |
| `--reverse` | `get`, `info` | Traverse playlist entries from last to first |
| `--flat` | `info` | Emit lightweight collection entries without per-item extraction |
| `--yes-playlist` | `get`, `info` | Expand playlist URLs even when a single video ID is present |
| `--no-playlist` | `get`, `info` | Resolve only the referenced item inside a playlist URL |

### Network and Authentication (`get`, `stream`, `info`, `formats`)

| Flag | Short | Commands | Description |
|---|---|---|---|
| `--proxy <url>` | | all media | HTTP, HTTPS, or SOCKS5 proxy URL |
| `--proxy-pool` | | all media | Enable `proxypool/v2` rotation using configured pool settings |
| `--cookies <path>` | | all media | Netscape or JSON cookie file |
| `--header <key:value>` | | all media | Extra HTTP header (repeatable) |
| `--rate-limit <bytes>` | | `get`, `stream` | Max download rate (for example `5M`, `500K`) |
| `--timeout <duration>` | | all media | Per-request timeout (for example `30s`, `2m`) |
| `--retries <count>` | | all media | Maximum retry attempts for transient failures |
| `--concurrency <count>` | `-j` | `get`, `stream` | Concurrent segment or range workers |
| `--user-agent <string>` | | all media | Override HTTP `User-Agent` |
| `--impersonate <profile>` | | all media | Optional TLS/HTTP client profile (adapter-dependent) |

### Formatting and Behavior (Global or Per Command)

| Flag | Short | Description |
|---|---|---|
| `--config <path>` | | Override configuration file path (equivalent to `YT_DLU_CONFIGURATION_FILE`) |
| `--json` | | Emit a single JSON object or array on `stdout` |
| `--jsonl` | | Emit one JSON object per line (NDJSON) as items resolve |
| `--quiet` | `-q` | Suppress progress and informational notices on `stderr` |
| `--verbose` | `-v` | Show diagnostic details (HTTP statuses, retry timings, chosen extractor) |
| `--no-progress` | | Disable progress bar while keeping warnings and errors |
| `--color <mode>` | | Color output on `stderr`/`stdout`: `auto`, `always`, or `never` |
| `--dry-run` | | Resolve plan and print target paths or commands without downloading |
| `--fail-fast` | | Stop a multi-URL batch at the first error |
| `--search <query>` | | (`sites` only) Filter extractors by site name or domain |
| `--network` | | (`doctor` only) Run outbound connectivity and release check |
| `--require-tools` | | (`doctor` only) Exit `6` if `ffmpeg` or `ffprobe` is missing |

## Unix Pipe Ergonomics

Pipes are a first-class workflow, not a workaround.

### Stream Separation Contract

| Stream | Contents |
|---|---|
| `stdout` | Media bytes (`stream`, `get -o -`), final paths (`get --print-path`), structured data (`--json`, `--jsonl`), tabular output (`info`, `formats`, `sites`), `version`, `completion` |
| `stderr` | Progress bars, transfer rates, ETAs, retry notices, deprecation/migration warnings, `--verbose` traces, formatted errors |
| `stdin` | Batch URL list when `-` is passed as an input argument (one URL per line; `#` comments and blank lines ignored) |

When `stdout` is not a terminal, `yt-dlu` never emits ANSI color codes, cursor resets, or progress lines to `stdout`.

### Common Pipe Recipes

```sh
# Play immediately in mpv without touching disk
yt-dlu stream "https://example.com/watch?v=abc" | mpv -

# Transcode live audio stream to Opus
yt-dlu stream --audio-only "https://example.com/watch?v=abc" \
  | ffmpeg -i - -c:a libopus -b:a 128k audio.opus

# Short alias equivalent
yt-dlu stream -a "https://example.com/watch?v=abc" | ffmpeg -i - -f wav - | aplay

# Equivalent explicit stdout target on get
yt-dlu get -o - "https://example.com/watch?v=abc" > video.mp4

# Stream playlist metadata as NDJSON into jq
yt-dlu info --jsonl "https://example.com/playlist?list=xyz" \
  | jq -r '[.id, .title, .duration_ms] | @tsv'

# Feed URLs from stdin and collect final file paths
yt-dlu get --print-path - < urls.txt > downloaded-paths.txt
```

### Broken Pipe and Signal Behavior

When a downstream reader closes early (for example, `mpv` quits or `head` stops reading):

1. Writes to `stdout` return `EPIPE` / `syscall.EPIPE` (or trigger `SIGPIPE` on Unix).
2. `yt-dlu` cancels the active request context immediately so network reads and child `ffmpeg` processes stop cleanly.
3. No traceback, retry loop, or spurious error message is printed to `stderr`.
4. The process exits `0` for an intentional downstream pipe close.

User cancellation (`SIGINT` or `SIGTERM`) is distinct from a broken pipe: it prints a single short notice on `stderr` (unless `--quiet`), removes or flushes temporary state cleanly, and exits `7`.

### `--json` vs `--jsonl`

- `--json` emits valid, complete JSON once all requested inputs finish (one object for a single URL, a JSON array for multiple URLs or a collection).
- `--jsonl` flushes one self-contained JSON object per line as each item resolves. Downstream tools (`jq`, `xargs`, custom pipelines) process items with zero buffering delay.
- Both formats serialize `media` types directly with stable field names and never translate field names or enum values.
- If `--json` or `--jsonl` is active and an item fails, a structured JSON error record is written to `stderr` (and for `--jsonl` batch runs, processing continues unless `--fail-fast` is set).

## Terminal Aesthetics

### Adaptive TTY and Environment Rules

`yt-dlu` detects terminals with `golang.org/x/term` independently on `stdout` and `stderr`:

- **Color enablement.** `--color=always` enables ANSI styling. `--color=never`, `NO_COLOR` (when non-empty), `TERM=dumb`, or a non-TTY stream disables color. `--color=auto` (default) uses color only when the target stream is a TTY and none of those opt-outs apply.
- **Unicode symbols.** Progress bars use clean block characters (`█`, `░`) on UTF-8 TTYs and crisp ASCII (`#`, `-`) when `TERM=dumb` or non-UTF-8 locale is detected.
- **CI environments.** When `CI=true` or `stderr` is not a TTY, interactive redraws (`\r`) are suppressed. Optional milestone lines appear only if `--verbose` is set.

### Progress Display

Single-stream download (interactive TTY on `stderr`):

```text
  video.mp4  [██████████████░░░░░░]  72%  142.4 MiB / 197.8 MiB  18.6 MiB/s  ETA 00:03
```

Dual-stream download (separate video and audio tracks):

```text
  video (1080p vp9)   [████████████████░░░░]  81%  118.2 / 145.9 MiB  14.2 MiB/s
  audio (128k opus)   [████████████████████] 100%   12.4 /  12.4 MiB  muxing...
```

Indeterminate live stream or chunked stream without `Content-Length`:

```text
  live.ts  [streaming]  84.1 MiB received  4.3 MiB/s  elapsed 02:38
```

Formatting rules:

- Sizes use IEC binary units (`KiB`, `MiB`, `GiB`) with one decimal place.
- Transfer rates use `KiB/s` or `MiB/s`.
- Durations and ETAs use `MM:SS` under one hour and `HH:MM:SS` at or above one hour.
- Redraws are throttled to at most 10 updates per second (100 ms interval) to avoid terminal flicker and excessive syscalls.
- On completion, the progress line clears and prints one calm summary line:

```text
  saved  video.mp4  (197.8 MiB in 11.2s)
```

### `formats` Output

```text
ID    CONTAINER  RESOLUTION  FPS  VIDEO   AUDIO   SIZE       NOTES
251   webm       audio only  -    -       opus    12.4 MiB   128 kbps, default
140   m4a        audio only  -    -       aac     12.8 MiB   128 kbps
399   mp4        1920x1080   30   av1     -       98.1 MiB   video only
248   webm       1920x1080   30   vp9     -       145.9 MiB  video only
18    mp4        640x360     30   h264    aac     28.6 MiB   progressive
```

### Structured Error Formatting

Every `*media.Error` renders in three calm lines on `stderr`:

```text
yt-dlu: rate limited by youtube (HTTP 429)
  why:  Too many requests from this IP address (retry after 45s)
  next: Wait 45s, reduce --concurrency, or configure --proxy / --proxy-pool
```

Rules:

- Line 1 states **what happened** (with extractor name and HTTP status when available).
- Line 2 (`why:`) gives the concrete cause from `Error.Message` (and redacted `Cause`).
- Line 3 (`next:`) gives an actionable command or setting from `Error.Hint`.
- Secrets (cookies, bearer tokens, proxy passwords, query secrets) are always redacted before formatting.
- Stack traces are never printed to users.

## Exit Codes

Exit codes are deterministic and never reused across incompatible failure classes. `internal/cli` returns `*lifecycle.ExitError` with these exact codes.

| Code | Name | Matching `media` Error Sentinels | Meaning |
|---|---|---|---|
| `0` | Success | — | Completed cleanly (including clean downstream pipe close) |
| `1` | General | `ErrExhausted`, unclassified errors | Unexpected internal failure or failed `doctor` check |
| `2` | Usage | `ErrInvalidInput` | Bad flag, invalid URL, malformed format selector or template |
| `3` | Not found / unsupported | `ErrUnsupported`, `ErrNotFound` | No extractor matched, media removed, or item unavailable |
| `4` | Access denied | `ErrAuthRequired`, `ErrGeoBlocked`, `ErrDRMProtected` | Sign-in required, region restriction, or unsupported DRM |
| `5` | Network / protocol | `ErrRateLimited`, `ErrProtocol` | Exhausted transient retries, HTTP 429, or broken upstream protocol |
| `6` | External tool | `ErrExternalTool` | Missing or failing `ffmpeg`, `ffprobe`, or external JS runtime |
| `7` | Canceled | `ErrCanceled` | Interrupted by `SIGINT`, `SIGTERM`, or context deadline |
| `8` | Conflict | `ErrConflict` | Target file already exists (without `--overwrite`) or migration conflict |

### Batch Exit Code Precedence

When `get` or `info` processes multiple URLs without `--fail-fast`:

- If every URL succeeds, exit `0`.
- If one URL fails, exit with that URL's code.
- If multiple URLs fail with different codes, exit with the highest-priority code in order: `7`, `6`, `4`, `2`, `8`, `5`, `3`, `1`.

## Localization

User-facing text uses `github.com/TheSlopMachine/lifecycle/text` so `yt-dlu` and `lifecycle` speak one consistent language.

### Catalog Layout

| File | Prefix | Purpose |
|---|---|---|
| `internal/cli/text_en.go` | `ytdlu.` | Canonical English catalog (fallback for every key) |
| `internal/cli/text_ru.go` | `ytdlu.` | Russian catalog matching every English key and format verb |

`lifecycle`'s built-in framework catalog uses the `lifecycle.` prefix. `yt-dlu` never defines keys under `lifecycle.`.

### Language Selection Order

`lifecycle` selects the active language using:

```go
text.Detect("YT_DLU_LANGUAGE", os.Getenv, text.SystemLocale())
```

Precedence:

1. `YT_DLU_LANGUAGE`
2. `LC_ALL`
3. `LC_MESSAGES`
4. `LANG`
5. Operating system locale
6. English (`en`) fallback

### Key Naming Conventions

Keys follow `ytdlu.<scope>.<subject>.<detail>` in lowercase dot notation.

| Key | English (`text_en.go`) | Russian (`text_ru.go`) |
|---|---|---|
| `ytdlu.summary` | `Stream and download media from the web` | `Потоковое воспроизведение и загрузка медиа` |
| `ytdlu.get.short` | `Download media to files` | `Скачать медиа в файлы` |
| `ytdlu.stream.short` | `Stream media bytes to stdout` | `Передать медиапоток в stdout` |
| `ytdlu.info.short` | `Show media metadata` | `Показать метаданные медиа` |
| `ytdlu.formats.short` | `List available media formats` | `Показать доступные форматы` |
| `ytdlu.sites.short` | `List supported extractors` | `Показать поддерживаемые сайты` |
| `ytdlu.doctor.short` | `Check tools, configuration, and environment` | `Проверить инструменты, настройки и окружение` |
| `ytdlu.flag.format` | `format selector expression` | `выражение выбора формата` |
| `ytdlu.flag.audio_only` | `select the best audio stream only` | `выбрать только лучшую аудиодорожку` |
| `ytdlu.error.why` | `why:` | `причина:` |
| `ytdlu.error.next` | `next:` | `далее:` |
| `ytdlu.saved` | `saved  %s  (%s in %s)` | `сохранено  %s  (%s за %s)` |

### Verification and Untranslated Output

- Program validation calls `text.Verify(catalog)` on every startup and in unit tests. Missing keys or mismatched `%s`/`%d` verbs fail immediately.
- Machine-read output stays untranslated: `--json`, `--jsonl`, flag names, configuration key names, format IDs, container names, and exit codes.

## Flow from Invocation to Output

```mermaid
flowchart TD
    invoke["yt-dlu invocation"] --> route{"First arg is URL or '-'?"}
    route -- "Yes" --> getCmd["Dispatch to get"]
    route -- "No" --> subCmd["Dispatch to named subcommand"]
    getCmd --> prep["lifecycle prepares Context"]
    subCmd --> prep
    prep --> resolve["Merge config, env, and CLI flags"]
    resolve --> lib["Call ytdlu.Client methods"]
    lib -- "Media bytes / JSON / table" --> stdout["stdout (data only)"]
    lib -- "Progress / warnings / *media.Error" --> stderr["stderr (UI only)"]
    lib -- "Error sentinel" --> exitMap["Map to exit code 0-8"]
```
