# 06 — Networking, Impersonation, Proxies, Cookies, Auth, and Caching

This document defines the HTTP transport layer (`transport`), the optional proxy pool adapter (`transport/proxypool`), cookie and authentication management, and the caching layer (`cache`).

Every network call in `yt-dlu` flows through one small, composable interface. There is no global `http.DefaultClient`, no hidden global cookie jar, and no implicit environment leakage in library mode.

## Reference Baseline

In `yt-dlp`, networking is spread across `yt_dlp/networking/common.py` (608 lines), `_urllib.py` (475 lines), `_requests.py` (426 lines), `_curlcffi.py` (372 lines), `impersonate.py` (155 lines), and `cookies.py` (1,420 lines). `RequestDirector` scores handler classes via global preference callbacks and dispatches requests based on untyped extension dictionaries.

`yt-dlu` replaces that handler-scoring matrix with explicit Go composition:

- One `Doer` interface wraps `net/http` semantics.
- One middleware stack adds cross-cutting policies in a deterministic order.
- Optional adapters plug in TLS fingerprint impersonation, proxy rotation, and browser cookie import without inflating the default pure-Go binary.

## Layer Placement

| Package | Layer | Responsibility |
| --- | --- | --- |
| `cache` | L0 | Bounded TTL/LRU store and singleflight coalescing. Stdlib only. |
| `media` | L0 | `RequestSpec`, `ResponseMeta`, `Header`, and typed `*media.Error`. Stdlib only. |
| `transport` | L1 | `Doer`, `Transport`, middleware stack, `ClientProfile`, `ImpersonationAdapter`, `ProxyProvider`, `CookieJar`, `AuthProvider`, HTTP response cache. |
| `transport/proxypool` | L1 | Optional adapter wrapping `github.com/TheSlopMachine/proxypool/v2` (`v2.1.2`). |

`transport` imports only `media` and `cache` (plus the Go standard library). It never imports `extractor`, `downloader`, `pipeline`, or `internal/cli`.

## Core Transport Interface

`transport` defines two minimal interfaces:

```go
package transport

import (
	"context"
	"net/http"
)

// Doer executes a single HTTP request and returns the response.
// Callers own closing response.Body when error is nil.
type Doer interface {
	Do(request *http.Request) (*http.Response, error)
}

// Middleware wraps a Doer to add one policy or behavior.
type Middleware func(next Doer) Doer

// Transport is the configured client surface passed to extractors and downloaders.
type Transport interface {
	Doer
	DoSpec(ctx context.Context, specification media.RequestSpec) (*http.Response, error)
	CookieJar() CookieJar
	CloseIdleConnections()
}
```

`DoSpec` translates a declarative `media.RequestSpec` (URL, method, headers, body, optional client profile override, optional timeout) into an `*http.Request` and runs it through the middleware stack.

No hidden global state exists. Every `ytdlu.Client` owns its own `Transport`, connection pool, `CookieJar`, rate limiters, circuit breakers, and `cache.Store`. Two clients in the same Go process never share cookies, credentials, or proxy affinity.

### Base Transport Defaults

The default pure-Go `Transport` wraps `*http.Transport` with conservative production defaults:

- TLS 1.2 minimum, standard system certificate pool, explicit `ForceAttemptHTTP2: true`.
- Separate dial timeout (10 s), TLS handshake timeout (10 s), and response header timeout (20 s).
- `Response.Body` reads are never wrapped with a blind global request timeout; the downloader applies per-read stall deadlines so long streams can run indefinitely while dead sockets still fail promptly.
- `DisableCompression: false` for API/HTML requests; forced `Accept-Encoding: identity` on byte-range media requests so `Content-Length` and `Content-Range` offsets always match raw wire bytes.
- Bounded idle connection pool (`MaxIdleConns: 128`, `MaxIdleConnsPerHost: 16`, `IdleConnTimeout: 90s`).
- Optional `InsecureSkipVerify` is allowed only via explicit caller option (`WithInsecureTLS`), never silently enabled on verification failure.

## Composable Middleware Stack

Middleware executes in an explicit, documented order from outermost to innermost. Ordering matters: logging redacts headers before anything hits stderr, retries sit outside rate limiting and circuit breaking so every attempt obeys limits, and cookie attachment happens inside redirect handling so redirected domains receive only matching cookies.

```mermaid
flowchart LR
    Caller["Extractor or Downloader"] --> Trace["Logging and Redaction"]
    Trace --> Auth["AuthProvider Injection"]
    Auth --> Retry["Retry and Backoff"]
    Retry --> CacheMW["Conditional HTTP Cache"]
    CacheMW --> Redirect["Redirect Policy"]
    Redirect --> Profile["ClientProfile and Headers"]
    Profile --> Cookies["CookieJar Attach and Store"]
    Cookies --> Breaker["Per-Host Circuit Breaker"]
    Breaker --> Rate["Per-Host Rate Limiter"]
    Rate --> Dial["Proxy / Impersonation / Base Doer"]
```

### Middleware Responsibilities

| Order | Middleware | Key Behavior |
| --- | --- | --- |
| 1 | Logging and redaction | Logs method, host, status, latency, and byte count via structured logger. Strips `Authorization`, `Proxy-Authorization`, `Cookie`, `Set-Cookie`, and query tokens (`signature`, `sig`, `token`, `key`, `api_key`, `access_token`) before emission. |
| 2 | `AuthProvider` injection | Applies bearer tokens, API keys, `.netrc` basic auth, or caller callback headers scoped to allowed hosts. Re-evaluates once on `401 Unauthorized` when the provider supports token refresh. |
| 3 | Retry and backoff | Retries only idempotent requests (or requests with `GetBody`) on retryable transport errors, `408`, `429`, `500`, `502`, `503`, `504`. Respects `Retry-After` (delta seconds or HTTP date). Uses exponential backoff with full jitter and caps total delay. |
| 4 | Conditional HTTP cache | Handles `ETag` / `If-None-Match` and `Last-Modified` / `If-Modified-Since` for API and manifest metadata requests. Bypassed automatically for media byte-range streams. |
| 5 | Redirect policy | Follows up to 10 hops by default. Strips sensitive headers (`Authorization`, `Cookie`, `Proxy-Authorization`) on cross-origin redirects. Blocks `https` to `http` downgrades unless explicitly allowed. Rejects loopback and private-network targets when SSRF guard is enabled. |
| 6 | `ClientProfile` and headers | Applies default `User-Agent`, `Accept`, `Accept-Language`, and client-hint headers (`Sec-CH-UA*`) from the active `ClientProfile`. Per-request headers always win over profile defaults. |
| 7 | `CookieJar` attach and store | Reads cookies matching scheme, host, path, and expiry for each hop. Persists `Set-Cookie` responses back into the isolated session jar. |
| 8 | Per-host circuit breaker | Tracks rolling failure rates per host (`Closed`, `Open`, `HalfOpen`). Opens after consecutive `5xx`/connect failures and fails fast with a retryable `*media.Error` (`Kind: ErrExhausted`) instead of hammering a dead origin. |
| 9 | Per-host rate limiter | Token bucket per host with configurable requests per second and burst. Honors `Retry-After` by temporarily lowering the host bucket budget. Respects `ctx.Done()` while waiting. |
| 10 | Base / proxy / impersonation `Doer` | Sends the wire request over direct `net/http`, a configured proxy, `proxypool/v2`, or an optional TLS impersonation adapter. |

### Retry and Backoff Policy

Retry uses truncated exponential backoff with full jitter:

```text
ceiling = min(maxDelay, baseDelay * 2^attempt)
wait    = random(0, ceiling)
```

When a server sends `Retry-After`, `wait` becomes `max(wait, retryAfter)` up to `maxRetryAfter` (default 60 s). If `retryAfter` exceeds `maxRetryAfter`, the middleware stops retrying immediately and returns `*media.Error` with `Kind: ErrRateLimited`, `Retryable: true`, and `RetryAfter` populated so the caller decides whether to wait or abort.

Never retry `400`, `401` (after one refresh attempt), `403` (unless delegated to the extractor `RefreshFunc` for expired CDN URLs), `404`, `410`, or `451`.

## Client Profiles and TLS/HTTP Impersonation

Some platforms reject requests based on TLS ClientHello (JA3/JA4), ALPN order, HTTP/2 `SETTINGS` / `WINDOW_UPDATE` frames, header order, or HTTP/3 transport parameters. `yt-dlp` handles this by binding to `curl_cffi`.

`yt-dlu` keeps the default binary pure Go and CGo-free. Impersonation is modeled as an optional pluggable adapter behind a clean interface:

```go
// ClientProfile identifies a browser or client fingerprint preset.
// Empty fields act as wildcards, matching yt-dlp's ImpersonateTarget model.
type ClientProfile struct {
	Client    string // "chrome", "firefox", "safari", "android", "ios"
	Version   string // "131", "133", etc.
	OS        string // "windows", "macos", "linux", "android", "ios"
	OSVersion string
	Headers   []media.Header
}

// ImpersonationAdapter executes HTTP requests using a specific TLS/H2/H3 stack.
type ImpersonationAdapter interface {
	Name() string
	Supports(profile ClientProfile) bool
	Do(request *http.Request, profile ClientProfile) (*http.Response, error)
	CloseIdleConnections()
}
```

### Resolution Tiers

1. **Default (pure Go, zero CGo):** Applies `ClientProfile.Headers` and standard Go `crypto/tls` + `net/http` HTTP/2. Works out of the box on all platforms and satisfies most sites.
2. **Optional pure-Go TLS/H2 adapter (build tag or sub-module):** Wraps a uTLS + custom HTTP/2 framing implementation (no CGo, keeps cross-compilation simple) for sites requiring accurate JA3/JA4 and H2 frame order.
3. **Optional external/CGo adapter (separate Go module):** Wraps native `curl-impersonate` or HTTP/3 QUIC clients when a site enforces strict BoringSSL or QUIC fingerprints. Never imported by default `go.mod`.

When an extractor marks a request with a required `ClientProfile` and no registered adapter satisfies it, the transport fails closed with `*media.Error` (`Kind: ErrUnsupported`, clear `Hint` naming the missing profile adapter) instead of silently downgrading and triggering an account ban or opaque `403`.

When a profile is marked optional (preferred), the transport logs a debug event and falls back to the pure-Go default with the profile's HTTP headers.

## Proxy Support and `proxypool/v2` Integration

`transport` separates single static proxy routing from dynamic pool routing using one small contract:

```go
// ProxyProvider supplies a proxy-aware http.RoundTripper or per-request route decision.
type ProxyProvider interface {
	RoundTripper() http.RoundTripper
	Close() error
}
```

### Direct Static Proxies

Static configuration supports `http://`, `https://`, `socks4://`, `socks4a://`, and `socks5://` (with optional `user:password@` credentials), plus a `NO_PROXY` bypass list matching hosts, suffixes, and CIDR ranges.

- For `http`/`https`/`socks4`/`socks4a`/`socks5` single proxy URLs, `transport/proxypool` can reuse `proxypool.TransportFor(proxyURL, timeout)` directly without duplicating handshake code.
- Without the `proxypool` adapter, pure-Go `transport` uses `http.Transport.Proxy` for HTTP(S) proxies and standard RFC 1928/1929 SOCKS5 dialing.
- Per-request override (`media.RequestSpec`) allows sending metadata extraction through a control proxy while sending bulk CDN media segments directly (or through a different exit region), matching real-world bandwidth needs.

### Optional `github.com/TheSlopMachine/proxypool/v2` Adapter

The optional package `transport/proxypool` integrates cleanly with the sibling library `github.com/TheSlopMachine/proxypool/v2` (`v2.1.2`). It keeps `proxypool` out of L0 and keeps simple callers from pulling it in unless enabled.

Mapping to the real `proxypool/v2` API:

| `yt-dlu` Need | Exact `proxypool/v2` API |
| --- | --- |
| Pool storage | `proxypool.NewPool(cache)` with `proxypool.NewMemoryCache()` or caller `proxypool.CacheSource` |
| Feed ingestion | `pool.RegisterProxySource(source)` (`proxypool.ProxySource`) |
| Network budgets & limits | `pool.SetTimeout(proxypool.TimeoutConfig{...})`, `pool.SetLimits(min, initial, max)` |
| Four-lane background health loop | `pool.Start(ctx)` (`foreground`, `background`, `liveness`, `revival`) |
| Port-less routing adapter | `router := proxypool.NewRouter(pool.AsBackend())` |
| HTTP transport hook | `router.Transport(policyFunction, &proxypool.TransportOptions{Observer: ..., DirectTransport: ...})` |
| Geo selection & fallback | `proxypool.RoutePolicy{Countries: [...], Fallback: proxypool.FallbackFail}` |
| Per-host sticky session | `proxypool.RoutePolicy{StickyKey: host + ":" + sessionID, StickyTTL: 5 * time.Minute}` |
| SSRF / host guard | `proxypool.RoutePolicy{Guard: targetGuard}` |
| Pre-header failover & body-fault tracking | Handled inside `routerRoundTripper`: retries pre-header failures across distinct proxies and wraps `response.Body` with `watchedBody`, calling `ReportFailure(proxyURL, reason, false)` on `FailEOF`, `FailRefused`, and `FailTimeout` |
| Upstream-observed faults | `pool.MarkDead(proxyURL, reason)` (orthogonal to probe `Score` / `Penalty`) and `pool.Suspect(proxyURL, reason)` (immediate recheck) |
| Cleanup | `router.Close()` |

Two important integration details from `proxypool/v2` `v2.1.2`:

1. `poolBackend.ReportSuccess` is currently a no-op inside `proxypool/v2`; probe scoring drives `Score`, while `ReportFailure` drives `MarkDead` (fatal) and `Suspect` (non-fatal). The adapter exposes `RouteObserver` callbacks (`OnAttempt`, `OnSuccess`, `OnFailure`, `OnBodyFault`) so `yt-dlu` metrics still record per-proxy success latency accurately.
2. `RoutePolicy.Fallback` defaults to `proxypool.FallbackFail`. `yt-dlu` preserves fail-closed behavior by default: when a user requires a proxy or country exit and no matching proxy is alive, the request returns `*media.Error` (`Kind: ErrExhausted`) instead of silently leaking the user's real IP via a direct connection. `FallbackDirect` requires explicit opt-in.

`StickyKey` combines extraction session ID and target host so a signed CDN URL generated via one exit IP continues using that same exit IP for subsequent segment fetches. On fatal proxy failure, `ProxyRouter.evictSticky` clears the binding automatically.

### Proxy Credential Hygiene

Proxy URLs containing `user:password@` are redacted to `scheme://***@host:port` in all logs, progress events, and `*media.Error` values.

## Cookie Jar Architecture

`transport` defines a session-scoped `CookieJar` interface:

```go
// CookieJar stores and retrieves cookies for one isolated client session.
type CookieJar interface {
	http.CookieJar
	Entries() []CookieEntry
	SetEntries(entries []CookieEntry)
	ExportNetscape(writer io.Writer) error
	ExportJSON(writer io.Writer) error
}
```

### Supported Formats and Modes

| Mode / Format | Use Case | Notes |
| --- | --- | --- |
| In-memory isolated jar | Default for all clients | Zero disk access. Distinct per `ytdlu.Client`. |
| Netscape `cookies.txt` | Import/export interoperability with browsers and `yt-dlp` | Supports `#HttpOnly_` prefix, tab-separated 7-field format, expiry `0` for session cookies. Writes use atomic temp-file + rename with `0600` permissions on Unix. |
| Structured JSON | Library state persistence and automation | Schema-versioned array of `CookieEntry` (name, value, domain, path, expires, secure, httpOnly, sameSite). `0600` permissions on write. |
| Browser extraction (optional) | CLI convenience (`--cookies-from-browser`) | Isolated sub-package with strict scope and OS security boundaries. |

### Browser Cookie Extraction Security Boundaries

Browser cookie extraction is **opt-in only** and lives outside the default core library path so library embedders never accidentally link OS keyring dependencies.

Supported browser families match `yt-dlp/yt_dlp/cookies.py`: Chromium-based (`chrome`, `chromium`, `brave`, `edge`, `opera`, `vivaldi`, `whale`), `firefox`, and `safari`.

Strict boundaries:

- **Explicit domain scoping:** Extractors request only cookies matching the target site domains. Unrelated site cookies are never retained in memory or exported.
- **Read-only copy:** SQLite cookie databases are copied to a private temporary file (with `-wal` and `-shm` sidecars when present) before opening read-only, then deleted immediately on close. Running browsers are never modified or locked.
- **Zero persistence of raw keys:** Decrypted OS keyring secrets stay in memory only for the duration of the import call and are never logged or written to disk.
- **Fail closed on unsupported decryptors:** If an OS keyring or App-Bound Encryption blocks reading a cookie value, return `*media.Error` (`Kind: ErrAuthRequired`, actionable `Hint` suggesting Netscape `cookies.txt` export).

OS notes:

| OS | Chromium Storage | Firefox Storage | Safari Storage |
| --- | --- | --- | --- |
| Linux | SQLite + Secret Service (GNOME Keyring / KWallet) or PBKDF2 fallback | Plaintext SQLite (`cookies.sqlite`) | Not applicable |
| macOS | SQLite + Keychain (`Chrome Safe Storage`) | Plaintext SQLite | `Cookies.binarycookies` (requires Full Disk Access) |
| Windows | SQLite + DPAPI-encrypted `Local State` AES-256-GCM key | Plaintext SQLite | Not applicable |

## Authentication Providers

Authentication is decoupled from extractors and CLI prompts via `AuthProvider`:

```go
// AuthRequest carries the target host and context for credential lookup.
type AuthRequest struct {
	URL            *url.URL
	Extractor      string
	Realm          string
	IsRetryRefresh bool
}

// AuthResult supplies headers or cookies to attach for a request.
type AuthResult struct {
	Headers     []media.Header
	Cookies     []CookieEntry
	AllowedHost string // Optional host pin preventing leakage across redirects
	ExpiresAt   time.Time
}

// AuthProvider resolves credentials for outbound HTTP requests.
type AuthProvider interface {
	Name() string
	Provide(ctx context.Context, request AuthRequest) (AuthResult, bool, error)
}
```

Built-in providers:

1. **Bearer / API key provider:** Static or dynamically sourced token mapped to an explicit host allowlist (never sent globally to arbitrary hosts).
2. **OAuth device and token-refresh provider:** Supports device-code flow (library supplies an `OnUserCode` callback; CLI prints URL + code to `stderr`) and automatic refresh-token rotation under a mutex so concurrent requests trigger only one refresh.
3. **`.netrc` provider:** Parses RFC-style machine/login/password entries with strict file-permission checks (warns or rejects world-readable files on Unix). Scoped by exact host match.
4. **Callback provider:** Allows library embedders to supply credentials from Vault, OS keychains, or interactive UI without coupling `yt-dlu` to any secret manager.

### Zero Credential Leakage Rule

- `AuthResult` values and raw tokens never appear in `error.Error()`, `fmt.Stringer`, structured logs, `--json` output, or `.part` resume sidecars.
- Cross-origin redirects strip `Authorization`, `Proxy-Authorization`, and `Cookie` headers unconditionally.
- Redaction runs inside the outermost middleware and inside `*media.Error` construction so even a failing downstream adapter cannot leak secrets into error messages.
- In-memory token caches clear overwritten token slices when replaced or closed.

## Caching and Request Coalescing

Package `cache` (L0, stdlib only) provides two primitives used by `transport`, `challenge`, and `extractor`:

```go
// Store is a bounded, concurrency-safe TTL/LRU cache.
type Store interface {
	Get(key string) ([]byte, bool)
	Set(key string, value []byte, timeToLive time.Duration)
	Delete(key string)
	Clear()
}

// Group deduplicates concurrent in-flight operations sharing one key.
type Group interface {
	Do(ctx context.Context, key string, work func(context.Context) ([]byte, error)) ([]byte, bool, error)
}
```

### Bounded Memory and Eviction

- Every cache instance requires both a maximum entry count and a maximum total byte budget.
- Eviction is LRU with lazy expiration on `Get` and periodic sweep on `Set`.
- Default cache instances per subsystem:
  - **Conditional HTTP response cache:** 32 MiB / 1,024 entries. Stores `ETag`, `Last-Modified`, response status, and small response bodies (API JSON, manifests, player metadata). Bodies above 1 MiB are never cached.
  - **Player script and challenge-plan cache:** Managed by `challenge` (see [05-js-runtime-and-challenges.md](05-js-runtime-and-challenges.md)), optionally persisted on disk in the OS cache directory with content-addressed keys.
- `Cache-Control: no-store` and authenticated responses with `Authorization` or `Set-Cookie` are excluded from shared disk caches unless explicitly marked `private` in a single-session memory cache.

### Singleflight Request Coalescing

When 8 concurrent segment workers or multiple playlist entries need the same player config, HLS master playlist, or AES-128 key URL simultaneously, `cache.Group.Do` executes only one upstream HTTP request and shares the result with every waiting caller.

Waiter cancellation is isolated: if one waiter's `ctx` expires, only that waiter receives `ctx.Err()`. The underlying fetch continues until either it finishes or **all** waiters cancel.

## Related Documents

- [02-architecture.md](02-architecture.md) — Layer DAG and package placement.
- [03-core-types-and-errors.md](03-core-types-and-errors.md) — `RequestSpec`, `ResponseMeta`, and `*media.Error`.
- [05-js-runtime-and-challenges.md](05-js-runtime-and-challenges.md) — Player script caching and challenge solving.
- [07-streaming-and-downloaders.md](07-streaming-and-downloaders.md) — Download engine, byte-range requests, and retries.
- [10-configuration-and-lifecycle.md](10-configuration-and-lifecycle.md) — Proxy, cookie, and cache configuration schema.
