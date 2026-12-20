# AGENTS.md

Rules for contributors and agents in `yt-dlu/`. Every rule is absolute.

| Need | Owner |
|---|---|
| Design overview and package contracts | `docs/design/00-overview.md` |
| Make targets | `Makefile` |
| License (The Unlicense) | `LICENSE` |
| Go module and version | `go.mod` |

## 1. Principles

- Pick the correct design, even when it takes a large refactor. A workaround that keeps the defect class is wrong.
- One fact, one owner, in code and in docs. Search for an existing helper before writing one.
- Library first. The CLI is a thin shell over the Go library.
- Streaming first. Bound memory, respect backpressure, keep media bytes strictly on `stdout`, and keep diagnostics and progress strictly on `stderr`.
- Fail closed. Unknown or failed state returns an error. Never swallow errors and never invent silent defaults.
- Errors match with `errors.Is` and `errors.As` on sentinels and typed errors, never by text.
- Zero global mutable state. No dead code, no shims, no commented-out code.
- Lower packages never import higher ones. Only the CLI root package imports cobra.
- Reference `yt-dlp` read-only for platform compatibility facts. Do not copy its architecture or code.

## 2. Writing

Plain and dense: one idea per sentence, short sentences, no filler. Full words in every identifier, file, flag, variable, and message key (`configuration`, not `config`; `arguments`, not `args`; `result`, not `res`). Accepted as is: `id`, `url`, `http`, `json`, `min`, `max`, `i`/`j` in short loops, `ctx`, `stdin`/`stdout`/`stderr`.

User-facing text answers one question: what is this, what do I do, what happened. Keep localization keys synchronized across every catalog file (such as `text_en.go` and `text_ru.go`).

Carry no AI attribution anywhere. Include no political commentary or insults.

## 3. Commands

Use the `Makefile`:

| Target | Use |
|---|---|
| `make go-fmt`, `make go-fmt-check` | Apply or check `gofmt` |
| `make go-vet` | `go vet` for the host, Linux, macOS, FreeBSD, and Windows |
| `make go-test` | Tests without cache (`PACKAGE=./path/...` while iterating, then one full run) |
| `make go-test-race` | Tests with the race detector |
| `make go-tidy` | `go mod tidy` |
| `make mutation-test` | Gremlins mutation tests (`MUTATION_PACKAGES=`, `MUTATION_DIFF=`, `MUTATION_THRESHOLD=`, `MUTATION_OUTPUT=`) |
| `make check-go` | `go-fmt-check`, `go-vet`, and `go-test` |
| `make build` | Build `bin/yt-dlu` from `./cmd/yt-dlu` |
| `make platforms` | Print release `GOOS/GOARCH` targets |
| `make clean` | Remove `bin/`, `build/`, and `dist/` |

Before the first `.go` package lands, Go targets print a skip notice and exit `0`. Every code change ends with `make check-go` clean.

## 4. License and Dependencies

- Released into the public domain under The Unlicense (`LICENSE`).
- Keep the core binary pure Go (`CGO_ENABLED=0`) by default.
- Sibling module tags verified at repository initialization (add to `go.mod` only when code imports them):
  - `github.com/TheSlopMachine/lifecycle` `v1.0.1` (`go 1.27.1`)
  - `github.com/TheSlopMachine/proxypool/v2` `v2.1.2` (`go 1.27.1`)
  - `github.com/TheSlopMachine/gopher-lua` `v1.2.0` (`go 1.23`)

## 5. Git

Read-only git is allowed. Commit only when instructed. Commits carry no AI attribution. Never reset, amend, tag, or push unless instructed.

## 6. Compatibility

- Follow strict Semantic Versioning (`MAJOR.MINOR.PATCH`).
  - Major (`vX.0.0`, with a `/vN` Go module path suffix for `N >= 2`): any breaking change to exported Go APIs, CLI flags, exit codes, or release contracts.
  - Minor (`vX.Y.0`): backwards-compatible features and additions.
  - Patch (`vX.Y.Z`): backwards-compatible bug fixes.
- A released configuration migration is frozen: never edited, never reused, never removed.
- Release archives follow `lifecycle/packaging`: `yt-dlu_<goos>_<goarch>.zip` with the binary at archive root, plus `checksums.txt`.

## 7. Windows Environment

On Windows, run commands with native tools (`make`, `go`, `git`). Never run WSL's `C:\Windows\System32\bash.exe`. Never pipe long-running commands (tests, builds, mutation runs) into `head`, `tail`, `grep`, or similar.
