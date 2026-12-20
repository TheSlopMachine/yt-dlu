---
name: go-core
description: Core Go architecture, 6-layer acyclic DAG, error contracts, zero-global-state rules, and verification commands for yt-dlu. Use when creating or modifying Go code anywhere in the repository.
---

# Go Core Rules

Architecture and types live in [docs/design/02-architecture.md](../../../docs/design/02-architecture.md) and [docs/design/03-core-types-and-errors.md](../../../docs/design/03-core-types-and-errors.md). Automated import assertions live in `internal/arch_test.go`.

## 6-layer acyclic DAG

Lower layers never import higher layers:

| Layer | Packages | Allowed imports |
|---|---|---|
| L0 | `media`, `cache`, `template` | Go standard library only |
| L1 | `format`, `transport`, `challenge`, `extract/*` | L0 (plus `transport/proxypool` may import `proxypool/v2`) |
| L2 | `extractor`, `extractor/youtube`, `extractor/generic`, `extractor/sites/*`, `extractor/builtin`, `extractor/lua` | L0, L1 (plus `extractor/lua` may import `gopher-lua`) |
| L3 | `downloader`, `pipeline`, `pipeline/ffmpeg`, `pipeline/archive` | L0, L1 (`transport`, `extract/manifest`) |
| L4 | Root package `ytdlu` | L0, L1, L2, L3 |
| L5 | `internal/cli`, `cmd/yt-dlu` | L0-L4, `cobra`, `lifecycle` (only `internal/cli` imports them) |

Hard boundaries:
- `extract/*` never imports `transport`.
- `downloader` never imports `extractor` (uses `downloader.RefreshFunc`).
- `pipeline` never imports `downloader` or `extractor`.
- Root `ytdlu` never imports `cobra` or `lifecycle`.
- `github.com/TheSlopMachine/proxypool/v2` lives only in `transport/proxypool` (and optional wiring).
- `github.com/TheSlopMachine/gopher-lua` lives only in `extractor/lua`.
- Keep the default binary pure Go (`CGO_ENABLED=0`).

## Zero global state and stream safety

- Zero `func init()` registration side effects.
- Zero `http.DefaultClient`, `http.Get`, `http.Post`, or mutable package-level registries/caches.
- Zero `os.Exit` or direct `stdin`/`stdout`/`stderr` reads/writes outside `internal/cli/` (and thin `cmd/` entrypoints).
- Honor `ctx.Done()` in loops, retries, waits, and subprocesses. Never leak goroutines.
- Bound every buffer, reorder ring, queue, cache, and stderr tail capture.
- Every `io.ReadCloser`, `*ytdlu.Stream`, and `*ytdlu.Client` closes idempotently.

## Errors and redaction

- Define sentinels in `media` (`ErrInvalidInput`, `ErrUnsupported`, `ErrNotFound`, `ErrAuthRequired`, `ErrGeoBlocked`, `ErrDRMProtected`, `ErrRateLimited`, `ErrProtocol`, `ErrExhausted`, `ErrExternalTool`, `ErrCanceled`, `ErrConflict`).
- Return `*media.Error` using `media.New` or `media.Wrap` with actionable `Hint` and accurate `Retryable`.
- Match strictly with `errors.Is` and `errors.As`. Never match errors by substring.
- Redact credentials, cookies, tokens, and secret query parameters before data enters errors, logs, or events (`media.RedactURL`, `media.RedactHeaders`, `transport.RedactProxyURL`).
- Fail closed on DRM (`ErrDRMProtected`), unknown protocols (`ErrUnsupported`), missing external binaries (`ErrExternalTool`), and invalid configuration or flags (`ErrInvalidInput`).

## Lifecycle and CLI isolation

- Only `internal/cli/` imports `github.com/spf13/cobra` and `github.com/TheSlopMachine/lifecycle`.
- Use `lifecycle.New("yt-dlu")` as separate handle statements (`Configure`, `Update`, `Root`, `Command` return feature handles, not `*lifecycle.Program`).
- Keep `internal/cli/text_en.go` and `internal/cli/text_ru.go` in exact key parity (`text.Verify(catalog)`).
- Keep stdout strictly for media bytes or JSON/NDJSON data; keep progress, warnings, and errors strictly on stderr.
- Map `media` sentinels to deterministic exit codes 0-8. Intentional downstream `EPIPE`/`SIGPIPE` exits `0`.

## Naming and comments

- Full words in all identifiers (`configuration`, `arguments`, `result`, `request`, `response`, `buffer`, `options`, `directory`, `extension`, `message`, `value`). Accepted: `id`, `url`, `http`, `json`, `min`, `max`, `i`/`j`, `ctx`, `stdin`/`stdout`/`stderr`, `err`.
- Comment non-obvious invariants, ordering, concurrency rules, and external constraints ("why", never "what").
- Zero dead code, shims, or commented-out blocks.

## Verification

1. While iterating on one package: `make go-test PACKAGE=./path/...`
2. Before finishing any Go change: `make check-go` (runs `go-fmt-check`, cross-OS `go-vet`, and full `go-test` including `internal/arch_test.go`).
3. For concurrency, streaming, cache, transport, downloader, or subprocess changes: `make go-test-race`.
4. For parser, selector, template, cookie, or metadata changes: run a short fuzz smoke (`go test -fuzz=<Target> -fuzztime=5s ./<package>`).
5. Run long commands once with full output. Never pipe them.
