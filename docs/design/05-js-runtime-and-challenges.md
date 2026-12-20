# 05. JavaScript Runtime and Challenge Solving

> Layer: **L1** (`challenge`), consumed by **L2** extractors (`extractor/youtube` and rare challenge-backed sites) via `extractor.Dependencies`.

This document defines how `yt-dlu` handles dynamic client-side challenges without embedding an unsafe scripting engine or forcing a heavy runtime onto every user.

---

## 1. Why Modern Platforms Require Dynamic Challenges

Most video platforms serve direct API responses or HLS/DASH manifests that need no JavaScript execution. Across `C:\devel\yt-dlp\yt_dlp\extractor` (972 `.py` files), only two real cases require dynamic code evaluation:

1. **YouTube (`extractor/youtube`, 31 files).** YouTube protects stream URLs and playback requests with rotating player JavaScript transforms and integrity tokens.
2. **Isolated obfuscated tokens (1 active file).** `vk.py` instantiates `JSInterpreter` to evaluate a small `salt()` function. (`twitter.py` and `xhamster.py` only import pure utility functions `js_number_to_string` and `int_to_int32` from `jsinterp.py`.)

### YouTube's Current Mechanisms (Reference: `C:\devel\yt-dlp`)

YouTube separates stream protection into three distinct mechanisms:

| Mechanism | Purpose | How `yt-dlp` Currently Solves It |
| --- | --- | --- |
| **Signature decipher (`sig`)** | Transforms an obfuscated `s` parameter from `signatureCipher` into a valid `sig` query parameter. | Extracts the decipher function from player JS via AST matching (`yt.solver.core.js`). Sends a probe string of distinct character codes of length `spec_id` and records the returned permutation indices (`sigfuncs`). |
| **Throttle transform (`n`)** | Transforms the `n` query parameter (or `/n/<value>/` path segment). Wrong or missing values trigger severe CDN throttling (often ~40–70 KB/s). | Extracts the `n`-transform function from player JS via AST matching (`meriyah` + `astring`) and executes it for each unique `n` value in bulk. |
| **PO Token (Proof of Origin)** | Integrity token sent as `serviceIntegrityDimensions.poToken` or query parameter to attest request origin for specific clients (`WEB`, `TVHTML5`, etc.). | Handled by a separate provider framework (`yt_dlp/extractor/youtube/pot/`) scoped by `PoTokenContext`: `GVS` (Google Video Server streams), `PLAYER`, and `SUBS`. |

### Key Insight from `sig` Probing

In `yt_dlp/extractor/youtube/_video.py`, `sig` challenges are pure character permutations. Submitting a probe string `[0, 1, 2, ..., specLength-1]` returns the exact index map for every signature of that length. Once cached under `(playerVersion, specLength)`, Go applies the permutation natively in nanoseconds with zero JavaScript calls for subsequent videos on the same player version.

### Why `yt-dlp` Replaced `jsinterp.py` with `EJS`

`yt_dlp/jsinterp.py` (971 lines) attempted to interpret arbitrary JavaScript syntax inside Python using regexes. As YouTube's player obfuscation grew into full JS AST patterns and control-flow flattening, maintaining a partial regex interpreter became unsustainable.

`yt-dlp` moved YouTube to `EJS` (`yt-dlp/ejs`, currently vendored at version `0.9.0` with SHA3-512 hash verification in `yt_dlp/extractor/youtube/jsc/_builtin/vendor/_info.py`). `EJS` parses the player JS into a real AST using `meriyah`, locates the `sig` and `n` solver functions structurally, regenerates minimal JS with `astring`, and runs only those extracted functions inside an external JS runtime.

`yt-dlu` builds on this lesson from day one: **keep challenge solving decoupled behind clean interfaces, cache aggressively, verify every solver script by hash, and fail closed.**

---

## 2. Core Interfaces (`challenge`)

Package `challenge` decouples extractors from every execution backend. Extractors submit batched challenge requests; they never know whether a native Go solver, an embedded VM, or a sandboxed subprocess answered them.

```go
package challenge

import (
	"context"
	"time"
)

// Kind identifies the transform requested from a ChallengeSolver.
type Kind string

const (
	KindSignature Kind = "sig"
	KindThrottleN Kind = "n"
	KindFunction  Kind = "function" // Small self-contained snippet (for example, salt calculation).
)

// Request describes a batch of challenges sharing one script source.
type Request struct {
	Kind      Kind
	PlayerURL string
	PlayerID  string // Canonical player version hash or id.
	MediaID   string
	Inputs    []string
	Script    []byte // Optional raw script body when the caller already fetched it.
	BypassCache bool
}

// Response maps each original input string to its solved output string.
type Response struct {
	Kind    Kind
	Outputs map[string]string
	Backend string // Diagnostic name such as "native-cache", "sobek", or "deno".
	Cached  bool
}

// ChallengeSolver resolves dynamic obfuscation challenges.
// Implementations must be safe for concurrent use and must honor ctx cancellation.
type ChallengeSolver interface {
	Name() string
	Supports(kind Kind) bool
	Available() bool // Fast local check; must never hit the network.
	Solve(ctx context.Context, requests []Request) ([]Response, error)
	Close() error
}

// TokenContext mirrors the integrity scopes used by modern video platforms.
type TokenContext string

const (
	TokenContextStream   TokenContext = "gvs"
	TokenContextPlayer   TokenContext = "player"
	TokenContextSubtitle TokenContext = "subs"
)

// TokenRequest asks a TokenProvider for a short-lived origin attestation token.
type TokenRequest struct {
	Context        TokenContext
	ClientName     string
	ContentBinding string
	VisitorData    string
	DataSyncID     string
	MediaID        string
	PlayerURL      string
	Authenticated  bool
	BypassCache    bool
}

// TokenResponse holds a fetched token and optional expiration timestamp.
type TokenResponse struct {
	Token     string
	ExpiresAt time.Time
	Provider  string
}

// TokenProvider is intentionally separate from ChallengeSolver because PO tokens
// involve integrity attestation rather than pure JS transform evaluation.
type TokenProvider interface {
	Name() string
	Available() bool
	FetchToken(ctx context.Context, request TokenRequest) (TokenResponse, error)
	Close() error
}
```

### Separation Rules

- **`ChallengeSolver` handles deterministic JS transforms** (`sig`, `n`, small pure functions).
- **`TokenProvider` handles origin attestation tokens** (`gvs`, `player`, `subs`).
- **Bulk solving is native.** `Solve` accepts `[]Request` so backends spawn at most one VM or subprocess per player version per video extraction, matching `yt-dlp`'s `bulk_solve` optimization.
- **No silent partial success.** Every input either appears in `Response.Outputs` or produces an explicit error entry so callers never download silently throttled streams without knowing why.

---

## 3. Caching and Invalidation Strategy

Downloading and parsing a ~2 MB player script on every video wastes bandwidth and CPU. `challenge` maintains a three-tier cache layered over `cache.Store` and coalesced with singleflight.

```mermaid
flowchart TD
    Req["Solve(Request)"] --> L1["L1: Memory result cache"]
    L1 -->|"Hit (sig permutation or n value)"| Return["Return Response"]
    L1 -->|"Miss"| L2["L2: Disk compiled plan / permutation cache"]
    L2 -->|"Hit"| Promote["Promote to L1 and return"]
    L2 -->|"Miss"| Single["Singleflight by PlayerID"]
    Single --> Script["Fetch or load player script cache"]
    Script --> Backend["Run fallback solver chain"]
    Backend -->|"Success"| Store["Store plan/permutation in L1 + L2"]
    Store --> Return
    Backend -->|"Failure"| Fail["Fail closed with *media.Error"]
```

### What Each Tier Caches

| Tier | Cache Key | Stored Value | Default TTL | Eviction / Cap |
| --- | --- | --- | --- | --- |
| **Result cache (memory)** | `(Kind, PlayerID, inputHash)` | `n` transform output or `sig` permutation slice `[]int` | 6 hours | Bounded LRU (max 4,096 entries) |
| **Permutation & plan cache (disk)** | `(schemaVersion, solverVersion, PlayerID, specLength)` | `[]int` permutation vector for `sig`; optional extracted minimal JS snippet for `n` | 7 days | Max 32 MiB total; LRU pruning |
| **Player script cache (disk)** | `(PlayerID, variant)` | Raw player JS bytes + SHA-256 digest + `ETag` | 24 hours | Max 64 MiB total; max 8 versions |

> **Why schema and solver versions are in the key:** If an updated solver fixes an AST extraction bug, bumping `solverVersion` automatically ignores stale cached plans without manual cache wiping.

### Invalidation on 403 or Throttling

Extractors and `downloader` coordinate via `Request.BypassCache` and `cache.Delete`:

1. **HTTP 403 on a media stream URL.** Before retrying extraction, the refresh hook deletes the cached `sig` permutation and `n` entry for that `PlayerID`, sets `BypassCache = true`, and re-solves once.
2. **Sustained throttle detection.** When a stream stays far below a configured floor (for example, expected bitrate vs observed throughput) on a player with an `n` transform, the retry hook can invalidate the `n` entry for that `PlayerID` once and surface an event.
3. **Player URL rotation.** If a video page returns a new `PlayerID`, old entries naturally miss and age out.
4. **Corrupt or oversized entry.** Any cache entry that fails SHA-256 verification or exceeds size caps is deleted immediately and treated as a miss.

---

## 4. JS Execution Backends Evaluated

`yt-dlu` evaluated seven backend options (a native Go fast-path, two embedded engines, and four external runtimes) against security, sandbox isolation, binary size, pure-Go portability, and YouTube maintenance velocity.

| Backend | Pure Go / CGo-Free | Binary Size Impact | Cold Solve Speed | Sandbox Strength | Maintenance Risk | Verdict |
| --- | --- | --- | --- | --- | --- | --- |
| **Native Go fast-path** (cached `sig` permutations + known static patterns) | Yes | Minimal (~10 KB) | Microseconds | Complete (no JS runs) | Medium (only covers cached/simple shapes) | **Include (Tier 0)** |
| **Embedded pure-Go JS** (`sobek` / `goja` fork) | Yes | +3–5 MB | Moderate (~200–800 ms on full AST parse) | High (no FS/net/env by default; interrupt channel + heap limit work needed) | Low–Medium (ES6+ support lags cutting-edge syntax) | **Evaluate as optional built-in** |
| **Embedded QuickJS / WASM** (`wazero` + QuickJS WASM) | Yes (with `wazero`) | +4–8 MB | Fast (~50–200 ms) | Very high (WASM linear memory + zero host imports + epoch timeout) | Low (full modern JS) | **Strong optional embedded backend** |
| **External `deno` subprocess** | Yes (host binary) | 0 KB | Fast (~80–250 ms) | High (explicit permission flags deny FS/net/env) | Very low (official reference in `yt-dlp`) | **Primary external backend** |
| **External `node` subprocess** | Yes (host binary) | 0 KB | Fast (~80–250 ms) | Medium–High (`--permission` on Node >= 23.5.0) | Very low | **Secondary external backend** |
| **External `quickjs` / `quickjs-ng` subprocess** | Yes (host binary) | 0 KB | Fast (~50–150 ms; slow on older versions) | High (minimal engine; needs temp file since QuickJS lacks stdin script mode) | Low (enforce version floor) | **Supported external backend** |
| **External `bun` subprocess** | Yes (host binary) | 0 KB | Fast | Weak (no sandboxing flags; cannot ignore `node_modules`) | High (`yt-dlp` caps Bun at `1.3.14` and notes deprecation) | **Opt-in only, disabled by default** |

### Sandbox Limits (Mandatory for Every Backend)

No JavaScript received from a remote video platform is trusted. Every backend enforces five hard boundaries:

1. **No filesystem access.** Deny reads and writes. (For external `quickjs`, which cannot read script source from `stdin`, write one `0600` temp file in an isolated directory and remove it in `defer`.)
2. **No network access.** Challenge evaluation operates strictly on strings already fetched by `transport.Doer`.
3. **No environment leakage.** Spawn external subprocesses with an empty environment (plus only minimal OS runtime variables if required, never user secrets or API tokens).
4. **Hard CPU timeout.** Default 10 seconds per batch via `context.WithTimeout` and process-group kill on cancellation.
5. **Hard memory ceiling.** Default 128 MiB per solve where the runtime supports it. Cap `stdout` and `stderr` reads at 4 MiB to prevent output floods.

### Subprocess Hardening Reference

External runtime invocations mirror the hardened flags verified in `C:\devel\yt-dlp\yt_dlp\extractor\youtube\jsc\_builtin`:

- **Deno:** `deno run --ext=js --no-code-cache --no-prompt --no-remote --no-lock --node-modules-dir=none --no-config --no-npm --cached-only -`
  - Passing no `--allow-*` flags denies filesystem, network, env, and subprocess permissions by default.
  - Note: never run `npm` or download remote components automatically unless the user explicitly opts in.
- **Node.js:** `node --permission -` (for Node `>= 23.5.0`; `--experimental-permission` for older versions that support it).
  - Never pass `--allow-fs-read`, `--allow-fs-write`, or `--allow-child-process`.
- **QuickJS:** Verify minimum recommended version (`quickjs >= 2025.4.26` or `quickjs-ng >= 0.12.0`). Older builds run AST solvers significantly slower; emit a diagnostic warning in `yt-dlu doctor`.
- **Bun:** Off by default due to missing sandbox flags and inability to isolate `node_modules`. Only enabled when a user explicitly configures it.

### Solver Script Integrity

Any bundled or cached JS solver script (such as a port or compatible build of `yt.solver.core.js`) carries a pinned SHA3-512 (or SHA-256) digest compiled into the binary.

- Verify the digest before passing the script to any backend.
- Reject modified or unverified scripts unless an explicit developer-only override flag is set.
- Never fetch executable solver code silently from the internet at runtime.

### Cross-Platform Build Matrix Impact

Keeping the default `yt-dlu` build **pure Go with zero CGo** preserves simple cross-compilation across `linux`, `darwin`, `windows`, and `freebsd` (`amd64` and `arm64`).

- Default binary ships with: **Native Go fast-path** + **external runtime adapters** (`deno`, `node`, `quickjs`). Zero binary bloat, zero CGo toolchain needed.
- Optional build tag `-tags embeddedjs` can include either pure-Go JS (`sobek`) or `wazero` + QuickJS WASM for zero-dependency environments (containers, embedders, or machines without Deno/Node installed).

---

## 5. Fallback Chain and Error Reporting

`challenge.Director` implements `ChallengeSolver` by chaining registered backends in deterministic priority order:

```mermaid
flowchart LR
    Request["Challenge Request"] --> Native["1. Native Go cache & permutations"]
    Native -->|"Miss"| Embedded["2. Embedded JS backend (if built & enabled)"]
    Embedded -->|"Unavailable or failed"| Deno["3. deno (sandboxed subprocess)"]
    Deno -->|"Unavailable or failed"| Node["4. node (--permission)"]
    Node -->|"Unavailable or failed"| QuickJS["5. quickjs / quickjs-ng"]
    QuickJS -->|"All backends failed"| Err["Fail closed: *media.Error"]
```

### Selection Rules

- **Skip unavailable backends cleanly.** `Available()` uses cached binary discovery (`exec.LookPath` + version probe) with zero network traffic.
- **Stop on context cancellation.** If `ctx.Err() != nil`, return `media.ErrCanceled` immediately without trying the next backend.
- **Distinguish rejection from failure.** If a backend rejects a request because it does not support that `Kind` (or script version), try the next backend quietly at debug level. If a backend crashes, times out, or returns invalid output, record its structured error before continuing.
- **Never fall back to unsandboxed execution.** If every sandboxed backend fails or is missing, stop.

### Fail-Closed Error Contract

When no backend can solve a required challenge, `Director` returns a structured `*media.Error`:

- **`Kind`:** `media.ErrUnsupported` (no runtime available or challenge version unknown) or `media.ErrProtocol` (solver ran but returned malformed output).
- **`Retryable`:** `false` for missing runtime or unsupported player version; `true` only for transient subprocess crashes or timeouts.
- **`Extractor`:** originating site name (for example, `"youtube"`).
- **`Message`:** crisp summary naming the challenge `Kind`, `PlayerID`, and tried backends.
- **`Hint`:** actionable next step, for example:
  - *"Install deno (recommended) or node >= 23.5, or run `yt-dlu doctor` to inspect available JS runtimes."*
  - *"Player version `<id>` may use a newer challenge format. Run `yt-dlu update` to check for a newer release."*

### Diagnostics for Updating

Every failed challenge attaches compact diagnostic fields suitable for `--verbose` logs and bug reports (never full cookies, auth headers, or PO tokens):

```json
{
  "challenge_kind": "n",
  "player_id": "abc12345",
  "backends_tried": [
    {"name": "native-cache", "status": "miss"},
    {"name": "deno", "status": "unavailable"},
    {"name": "node", "status": "failed", "reason": "unknown solver structure"}
  ],
  "script_version": "0.9.0",
  "hint": "Run `yt-dlu update` or inspect runtimes with `yt-dlu doctor`."
}
```

### Handling Partial Format Availability

Some videos expose formats that do **not** require a challenge (for example, progressive or unthrottled client formats) alongside formats that do.

- Extractors emit challenge failures as structured `media.Event` warnings to the caller's observer callback. Where callers need persisted metadata alongside the media item, extractors may also attach a typed `media.Extension` entry (no `Warnings` field exists on `media.Media`).
- Formats whose required `sig` transform failed are **excluded** rather than emitted with broken URLs.
- Formats whose `n` transform failed are flagged so callers can decide whether to skip them or fail strictly (`--strict-challenges` in CLI, option in library).
- If zero playable formats remain, extraction fails closed with `*media.Error` rather than returning an empty `media.Media`.
