# 10 — Configuration and Lifecycle

`yt-dlu` uses `github.com/TheSlopMachine/lifecycle` (`v1.0.1`) for command wiring, typed configuration, migrations, installation detection, localization, and self-updating. Only `internal/cli` imports `lifecycle` and `cobra`; the `ytdlu` library package remains completely free of CLI framework dependencies.

## Integration Contract

### Fluent Builder API (`lifecycle` v1.0.1)

`cmd/yt-dlu/main.go` holds only the build-stamp variables and delegates immediately to `internal/cli`:

```go
package main

import "github.com/TheSlopMachine/yt-dlu/internal/cli"

var (
	Version   = "dev"
	GitCommit = "unknown"
	BuildTime = "unknown"
)

func main() {
	cli.Execute(cli.BuildInfo{
		Version: Version,
		Commit:  GitCommit,
		Time:    BuildTime,
	})
}
```

Inside `internal/cli`, `NewProgram` assembles the CLI using `lifecycle`'s composable builder API (matching `lifecycle/program.go` and `lifecycle/examples/greet`):

```go
func NewProgram(build BuildInfo) *lifecycle.Program {
	application := lifecycle.New("yt-dlu").
		Build(lifecycle.Build{
			Version: build.Version,
			Commit:  build.Commit,
			Time:    build.Time,
		}).
		Summary("ytdlu.summary").
		Text(catalog)

	application.Configure(settingsSchema).Migrations(migrations...)
	application.Update("TheSlopMachine/yt-dlu")

	application.Root(configureRoot).Preparation(lifecycle.PrepareFull)
	application.Command(newGetCommand).Group(lifecycle.GroupRun).Preparation(lifecycle.PrepareFull)
	application.Command(newStreamCommand).Group(lifecycle.GroupRun).Preparation(lifecycle.PrepareFull)
	application.Command(newInfoCommand).Group(lifecycle.GroupRun).Preparation(lifecycle.PrepareFull)
	application.Command(newFormatsCommand).Group(lifecycle.GroupRun).Preparation(lifecycle.PrepareFull)
	application.Command(newSitesCommand).Group(lifecycle.GroupRun).Preparation(lifecycle.PrepareInstallation)
	application.Command(newDoctorCommand).Group(lifecycle.GroupMaintain).Preparation(lifecycle.PrepareLenient)

	return application
}
```

### Build Metadata (`ldflags`)

Release builds inject version metadata directly into `main`:

```text
-s -w -buildid= -X main.Version=<tag> -X main.GitCommit=<sha> -X main.BuildTime=<rfc3339>
```

When unstamped (`go build` in development), `lifecycle` resolves `Version` to `"dev"`, `Commit` to `"unknown"`, and `Time` to `"unknown"`.

The first line printed by `yt-dlu version` is a stable contract read by `lifecycle`'s updater:

```text
yt-dlu version 1.2.0
  commit: 9f3c2a1
  built:  2026-12-20T01:00:00Z
  installed: standalone binary
```

### Command Preparation Modes

`lifecycle` selects how much setup runs before each command:

| Command | Preparation Mode | Reason |
|---|---|---|
| `get`, `stream`, `info`, `formats`, root URL default | `PrepareFull` | Detects installation, runs migrations, validates config |
| `config` | `PrepareLenient` | Lets users inspect and fix invalid configuration values |
| `doctor` | `PrepareLenient` | Must run even when the config file contains errors |
| `sites`, `version` | `PrepareInstallation` | Needs build/install metadata without reading config |
| `help`, `completion` | `PrepareNone` | Zero disk I/O and fastest startup |

### Daemon and Locking Policy

`yt-dlu` is a pure CLI tool. It does **not** attach `Serve(...)` or `.Daemon()`.

- No background daemon, supervisor unit, `serve` command, `status` command, or `update-agent` is created.
- No global instance lock blocks concurrent `yt-dlu get` or `yt-dlu stream` invocations.
- Multiple terminal windows and scripts run safely in parallel.
- The optional download archive (`pipeline/archive`) coordinates concurrent writes with an advisory file lock over an append-only UTF-8 keyed text store (zero CGo or SQLite overhead).
- Self-update (`update`) writes a unique staging file beside the executable before performing an atomic rename.

If a future milestone ever introduces an opt-in RPC or HTTP server mode, it will attach `Serve(...)` as an explicit subcommand without altering normal CLI invocations.

## Configuration Format and Precedence

### Native Typed Dotenv Format

`lifecycle/configuration` stores settings in a typed **dotenv** file (`.env`, or `.env.dev` in the development profile). `yt-dlu` uses this native format directly rather than adding a second TOML, YAML, or JSON parser.

Benefits:

- **One spelling per key.** Every key uses the `YT_DLU_` prefix everywhere: in `.env`, in process environment variables, in systemd/shell scripts, and in `yt-dlu config list`.
- **Non-destructive edits.** `configuration.Document` preserves comments, blank lines, and key ordering on every `config set` or migration.
- **Typed validation.** Keys reject invalid ports, integers, choices, booleans, durations, and malformed paths before any download begins.

### Precedence Layers

Lowest to highest priority:

1. **Compiled defaults.** Declared in `settingsSchema` (including scope- and profile-aware `configuration.Path` defaults).
2. **Configuration file.** `YT_DLU_CONFIGURATION_FILE` (or `--config`), else user XDG `.env` / `.env.dev`, else system package `.env` where defined.
3. **Environment variables.** `YT_DLU_*` values in the process environment override the file. `configuration.Resolve` never mutates `os.Environ`, so child processes inherit nothing unexpected.
4. **CLI flags.** Explicit flags on the command line override environment variables and the file.
5. **Library `Option` values.** Direct Go callers of `ytdlu.New(options...)` bypass `lifecycle` entirely and pass explicit typed options.

### Project-Local Config Policy

`yt-dlu` does **not** automatically load `.env` or `.yt-dlu.env` from the current working directory. An untrusted directory or cloned repository must never silently override proxy settings, cookie paths, `ffmpeg` executable paths, or output templates. Users who want a per-project configuration pass `--config ./yt-dlu.env` or set `YT_DLU_CONFIGURATION_FILE` explicitly.

## Schema Reference

`configuration.Prefix("yt-dlu")` yields `YT_DLU_`. All keys use only `A-Z`, `0-9`, and `_`. `CONFIGURATION_VERSION` is reserved by `lifecycle` and stored as `YT_DLU_CONFIGURATION_VERSION`.

| Short Key | Full Name | Type | Default | Flags / Notes |
|---|---|---|---|---|
| `DEFAULT_FORMAT` | `YT_DLU_DEFAULT_FORMAT` | `Text` | `best` | Default format selector expression |
| `OUTPUT_DIR` | `YT_DLU_OUTPUT_DIR` | `Text` | `""` | `Optional`; blank uses current working directory when `-d` is omitted (`~` expanded via `directories.ExpandPath`) |
| `OUTPUT_TEMPLATE` | `YT_DLU_OUTPUT_TEMPLATE` | `Text` | `{{title}} [{{id}}].{{extension}}` | Safe cross-platform filename template (matching [08-media-pipeline-and-muxing.md](08-media-pipeline-and-muxing.md)) |
| `CONCURRENCY` | `YT_DLU_CONCURRENCY` | `Integer(1, 32)` | `4` | Concurrent segment or range workers |
| `TIMEOUT` | `YT_DLU_TIMEOUT` | `Duration` | `30s` | Per-request timeout |
| `RETRIES` | `YT_DLU_RETRIES` | `Integer(0, 20)` | `3` | Retry count for transient network failures |
| `RATE_LIMIT` | `YT_DLU_RATE_LIMIT` | `Text` | `""` | Optional max transfer rate (for example `5M`) |
| `PROXY_URL` | `YT_DLU_PROXY_URL` | `Text` | `""` | `Optional`, `Secret` (may contain credentials) |
| `PROXY_POOL_ENABLED` | `YT_DLU_PROXY_POOL_ENABLED` | `Boolean` | `false` | Enables `proxypool/v2` rotation |
| `COOKIES_FILE` | `YT_DLU_COOKIES_FILE` | `Path` | `""` | `Optional`; Netscape or JSON cookie file |
| `USER_AGENT` | `YT_DLU_USER_AGENT` | `Text` | `""` | `Optional`; blank uses default client profile |
| `FFMPEG_PATH` | `YT_DLU_FFMPEG_PATH` | `Path` | `""` | `Optional`; blank searches `PATH` |
| `FFPROBE_PATH` | `YT_DLU_FFPROBE_PATH` | `Path` | `""` | `Optional`; blank searches `PATH` |
| `JS_RUNTIME` | `YT_DLU_JS_RUNTIME` | `Choice` | `auto` | One of `auto`, `embedded`, `deno`, `node`, `quickjs`, `bun`, `none` |
| `ARCHIVE_FILE` | `YT_DLU_ARCHIVE_FILE` | `Path` | `Data/archive.txt` | `Optional`; append-only UTF-8 download history store |
| `CACHE_DIR` | `YT_DLU_CACHE_DIR` | `Path` | `Cache/` | Extractor and player script cache |
| `CACHE_TTL` | `YT_DLU_CACHE_TTL` | `Duration` | `6h` | Default cache TTL for player scripts |
| `COLOR` | `YT_DLU_COLOR` | `Choice` | `auto` | One of `auto`, `always`, `never` |
| `LOG_LEVEL` | `YT_DLU_LOG_LEVEL` | `Choice` | `info` | One of `error`, `warn`, `info`, `debug` |
| `LANGUAGE` | `YT_DLU_LANGUAGE` | `Choice` | `""` | `Optional`; `en` or `ru` (overrides locale) |
| `NO_UPDATE_CHECK` | `YT_DLU_NO_UPDATE_CHECK` | `Boolean` | `false` | Disables network update hints in `doctor` |

Note on secrets: keys marked `Secret()` are masked as `********` in `config list` and hidden during interactive menu prompts. `config get` prints a secret only when `stdout` is an interactive terminal.

Note on `EnvironmentOnly()` keys: development-only toggles (such as internal fixture paths) are declared with `configuration.EnvironmentOnly()`, so `config init` omits them and `config set` refuses to write them to disk.

### Example Configuration File

Generated by `yt-dlu config init`:

```dotenv
# yt-dlu configuration (version 1)
# Environment variables with the same name override values in this file.

YT_DLU_CONFIGURATION_VERSION=1

# Format selection and output
YT_DLU_DEFAULT_FORMAT=best
YT_DLU_OUTPUT_TEMPLATE={{title}} [{{id}}].{{extension}}

# Network and concurrency
YT_DLU_CONCURRENCY=4
YT_DLU_TIMEOUT=30s
YT_DLU_RETRIES=3
# YT_DLU_RATE_LIMIT=5M
# YT_DLU_PROXY_URL=socks5://127.0.0.1:1080
YT_DLU_PROXY_POOL_ENABLED=false

# Authentication and client identity
# YT_DLU_COOKIES_FILE=~/.config/yt-dlu/cookies.txt
# YT_DLU_USER_AGENT=

# External tools and JavaScript solver
# YT_DLU_FFMPEG_PATH=/usr/bin/ffmpeg
# YT_DLU_FFPROBE_PATH=/usr/bin/ffprobe
YT_DLU_JS_RUNTIME=auto

# Storage and caching
YT_DLU_CACHE_TTL=6h

# Terminal presentation
YT_DLU_COLOR=auto
YT_DLU_LOG_LEVEL=info
YT_DLU_NO_UPDATE_CHECK=false
```

## Configuration Migrations

Schema evolution uses `lifecycle/configuration` forward-only migrations.

### Rules

- Versions start at `1` and increment by `1` with no gaps.
- A released migration is **frozen**: never edited, never removed, never reused.
- `configuration.Migrate` runs pending steps in memory on every command:
  - **Writable file.** Writes back atomically (without following symlinks), preserves owner and file mode, saves the previous file as `<file>.v<old>.bak`, and prints one notice to `stderr`.
  - **Read-only file.** Applies migrations in memory only and prints one notice naming `yt-dlu config migrate`.
- A file with a version newer than the running binary fails closed with `configuration.ErrNewerVersion`.
- A legacy environment variable renamed by an earlier migration triggers one warning on `stderr` without failing the command.
- Available step helpers: `Rename`, `Remove`, `Rewrite`, `AddPrefix`, and `Custom`.

### Pre-Swap Migration Safety

During `yt-dlu update`, `lifecycle` invokes the staged new binary with `config migrate --check` (15s timeout) before replacing the existing executable. If a migration fails or conflicts, the update aborts cleanly and the old binary stays in place.

### Migration Testing

Every released version keeps a fixture in `testdata/configuration/version-N.env` plus `latest.env`. Automated tests call `lifecycletest.Migrations(t, program, "testdata/configuration")` to verify that every historic config upgrades cleanly.

## OS-Standard Paths

`lifecycle/directories` uses an XDG layout for user installs on **every** operating system (respecting `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, and `XDG_CACHE_HOME` when set, otherwise home-relative fallbacks).

| Base | Environment Variable | User Path (Linux / macOS / Windows / FreeBSD) | System Package Path (Linux) | System Package Path (FreeBSD) |
|---|---|---|---|---|
| Configuration | `XDG_CONFIG_HOME` | `~/.config/yt-dlu/` | `/etc/yt-dlu/` | `/usr/local/etc/yt-dlu/` |
| Data | `XDG_DATA_HOME` | `~/.local/share/yt-dlu/` | `/var/lib/yt-dlu/` | `/var/db/yt-dlu/` |
| State | `XDG_STATE_HOME` | `~/.local/state/yt-dlu/` | `/var/lib/yt-dlu/` | `/var/db/yt-dlu/` |
| Cache | `XDG_CACHE_HOME` | `~/.cache/yt-dlu/` | `/var/cache/yt-dlu/` | `/var/cache/yt-dlu/` |

System directories are defined only on Linux and FreeBSD (`packaging.SystemDirectoriesFor`). Windows and macOS package managers (Scoop, Homebrew) use user-scope paths.

### Development Profile Isolation

When running a development build (`Version == "dev"`) or with `YT_DLU_PROFILE=development`:

- The configuration file name becomes `.env.dev`.
- Default files in `Data`, `State`, and `Cache` insert `.dev` before their extension (for example `archive.dev.txt`).
- Production user data is never touched by local development runs.

## Self-Update and Verification

`application.Update("TheSlopMachine/yt-dlu")` enables `yt-dlu update [--check] [--force]`. Updates are strictly explicit; `get` and `stream` never modify the installed binary.

### Update Flow

```mermaid
sequenceDiagram
    participant User
    participant CLI as "yt-dlu update"
    participant Detect as "installation.Detect"
    participant GitHub as "GitHub Releases API"
    participant Stage as "release.Stage / Swap"

    User->>CLI: yt-dlu update
    CLI->>Detect: Inspect binary and package marker
    alt Managed by package manager
        Detect-->>CLI: Scoop / Homebrew / Nix / APT / DNF / APK / pkg
        CLI-->>User: Delegate upgrade to package manager
    else Standalone binary
        CLI->>GitHub: GET /repos/TheSlopMachine/yt-dlu/releases/latest
        GitHub-->>CLI: Tag + yt-dlu_OS_ARCH.zip + checksums.txt
        CLI->>CLI: Enforce HTTPS-only, size caps, no symlink follow
        CLI->>CLI: Verify SHA-256 in constant time
        CLI->>Stage: Extract binary to yt-dlu.update-*
        CLI->>Stage: Run staged "version" and "config migrate --check"
        Stage-->>CLI: Checks pass (15s timeout each)
        CLI->>Stage: Atomic rename (keeps yt-dlu.prev)
        CLI->>CLI: Run "config migrate" on new binary
        CLI-->>User: Updated version summary
    end
```

### Hardening Guarantees (from `lifecycle/release` v1.0.1)

- **HTTPS enforcement.** Rejects non-HTTPS asset or checksum URLs and refuses HTTPS-to-HTTP redirects.
- **Symlink safety.** Staging, backups, and copies never follow pre-existing symbolic links (`O_NOFOLLOW`).
- **Archive bounds.** `MaxArchiveBytes = 256 MiB`, `MaxChecksumBytes = 1 MiB`, `MaxBinaryBytes = 512 MiB`. Non-regular zip entries are skipped.
- **Constant-time verification.** Rejects duplicate checksum entries and compares SHA-256 digests with `subtle.ConstantTimeCompare`.
- **Rollback safety.** `release.Swap` preserves the previous executable as `yt-dlu.prev` (`yt-dlu.prev.exe` on Windows) and restores it if the final rename fails.
- **Package manager awareness.** Detects `../share/yt-dlu/package-manager` markers built by `TheSlopMachine/llm-packages` (`Scoop`, `Homebrew`, `Nix`, `APT`, `DNF or Zypper`, `APK`, `pkg`). On Windows Scoop installs, `lifecycle` performs its detached helper-copy handoff so the running binary can upgrade cleanly.

## Graceful Shutdown and Signals

- **First `SIGINT` / `SIGTERM`.** Cancels the root `context.Context`. Active HTTP streams close promptly, child `ffmpeg` or JS subprocess groups receive a termination signal, `.part` resume sidecars flush metadata to disk, and the download archive commits safely.
- **Second `SIGINT` / `SIGTERM`.** Terminates immediately with exit code `7`.
- **Child containment.** On Windows, child processes attach to a Job Object via `lifecycle/process` so no orphaned `ffmpeg` processes survive abrupt termination. On Unix, subprocesses run in dedicated process groups.
- **Broken pipe (`SIGPIPE`).** Handled cleanly during `stream` and `get -o -` as described in [09-cli-and-ux.md](09-cli-and-ux.md).

## Diagnostics (`yt-dlu doctor`)

`yt-dlu doctor` runs with `PrepareLenient` so it stays usable even when the configuration file is malformed.

| Check | Status on Failure | What It Verifies |
|---|---|---|
| Binary and install | `warn` | Version, commit, build time, installation kind, package manager |
| Configuration | `fail` | File readability, schema validation, pending migrations, legacy env vars |
| `ffmpeg` / `ffprobe` | `warn` (`fail` with `--require-tools`) | Resolved paths, executable permissions, version output |
| JS runtime | `warn` | Availability of embedded solver or `deno` / `node` / `quickjs` / `bun` |
| Directories and disk | `fail` / `warn` | Write access to config/cache/state/output dirs; free space warning below 1 GiB |
| Download archive | `warn` | Archive file openable and schema valid (when configured) |
| Proxy reachability | `warn` | Parses proxy URL; TCP/handshake test when `--network` is passed |
| Network and updates | `warn` (opt-in `--network`) | HTTPS connectivity and latest GitHub release comparison |

### Example Output

```text
  ok    binary        yt-dlu 1.2.0 (standalone binary)
  ok    config        ~/.config/yt-dlu/.env (version 1, valid)
  ok    ffmpeg        /usr/bin/ffmpeg (7.1)
  ok    ffprobe       /usr/bin/ffprobe (7.1)
  ok    js runtime    deno 2.1.4
  ok    directories   config, cache, state writable (84.2 GiB free)
  warn  proxy         YT_DLU_PROXY_URL is unset (direct connection)
  ok    archive       ~/.local/share/yt-dlu/archive.txt (142 entries)
```

Passing `--json` emits a stable machine-readable array of `{name, status, detail, hint}` records. Exit code is `0` when all checks report `ok` or `warn`, `1` when any check reports `fail`, and `6` when `--require-tools` is set and `ffmpeg` or `ffprobe` is missing.
