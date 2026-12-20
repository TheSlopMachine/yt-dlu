# AGENTS.md

Rules for contributors and agents in `yt-dlu/`. Every rule here is absolute.

## Project

`yt-dlu` is an independent Go media downloader library (`github.com/TheSlopMachine/yt-dlu`) and streaming-first CLI (`cmd/yt-dlu/`), released into the public domain under The Unlicense (`LICENSE`).

- Library first. The CLI is a thin shell over the root `ytdlu` package.
- Change the shallowest layer that owns the behavior.
- Reference an external `<yt-dlp-checkout>` strictly read-only for platform compatibility facts. Do not copy its architecture or code.

## Routing table

Facts live in one owning file each. Read the owner before editing:

| Need | Owner |
|---|---|
| Design overview and package contracts | `docs/design/00-overview.md` |
| Layer DAG and Go package layout | `docs/design/02-architecture.md` |
| Core types, format selector, and errors | `docs/design/03-core-types-and-errors.md` |
| Extractors, routing, and parity | `docs/design/04-extractors.md` |
| JS runtime and challenge solvers | `docs/design/05-js-runtime-and-challenges.md` |
| Networking, proxies, cookies, and auth | `docs/design/06-networking-and-auth.md` |
| Streaming engine and downloaders | `docs/design/07-streaming-and-downloaders.md` |
| Media pipeline, ffmpeg, and archive | `docs/design/08-media-pipeline-and-muxing.md` |
| CLI UX, flags, and exit codes | `docs/design/09-cli-and-ux.md` |
| Configuration and lifecycle | `docs/design/10-configuration-and-lifecycle.md` |
| Testing, fuzzing, mutation, and CI | `docs/design/11-testing-mutation-and-ci.md` |
| Roadmap and parity tiers | `docs/design/12-roadmap.md` |
| Release history | `docs/CHANGELOG.md` |
| Open and fixed bugs | `docs/BUGS.md` |
| Make targets | `Makefile` |
| License (The Unlicense) | `LICENSE` |
| Go module and version | `go.mod` |

Project skills live under `.agents/skills/<name>/SKILL.md`:

- `swarm` (self-contained multi-agent orchestration across harnesses)
- `go-core` (6-layer DAG, zero global state, error contracts, Go checks)
- `extractors-and-parity` (stateless extractors, cassettes, parity tool)
- `js-challenges` (EJS solver, native fast-path, sandboxed runtimes)
- `live-smoke-debugging` (doctor, info, full download plus ffprobe loop)
- `writing-docs` (doc ownership, comment rules, anti-slop checklist)
- `git-commit` (explicit commits only, zero AI attribution)
- `release-workflow` (approval gate, preflight, CI, 12-platform release)

## Maintainer team

Five lean roles cover ongoing maintenance (full briefs in `.agents/skills/swarm/references/roles.md`):

| Role | Scope |
|---|---|
| `coordinator` | Scopes work, enforces disjoint ownership, runs approval gates |
| `extractor-maintainer` | `extractor/youtube/`, `extractor/sites/`, `extractor/generic/`, `extractor/lua/`, cassettes, parity |
| `challenge-and-transport` | `challenge/`, `transport/`, `downloader/` protocol edge cases |
| `core-and-cli` | `media/`, `cache/`, `template/`, `format/`, `pipeline/`, root `ytdlu`, `internal/cli/`, `cmd/yt-dlu/` |
| `verifier-release` | Read-only DAG/test/build/CI verification, changelog, release preflight |

## Principles

1. Pick the correct design, even when it takes a large refactor. A workaround that keeps the defect class is wrong.
2. One fact, one owner, in code and in docs. Search for an existing helper before writing one.
3. Library first. No `cobra`, `lifecycle`, `os.Exit`, or direct `stdin`/`stdout`/`stderr` access outside `internal/cli/`.
4. Streaming first. Bound memory, respect backpressure, keep media bytes strictly on `stdout`, and keep diagnostics and progress strictly on `stderr`.
5. Fail closed. Unknown or failed state returns an error. Never swallow errors and never invent silent defaults.
6. Errors match with `errors.Is` and `errors.As` on `media` sentinels and `*media.Error`, never by text.
7. Zero global mutable state. No `init()` registration side effects, no dead code, no shims, no commented-out code.
8. Lower packages never import higher ones. Automated checks enforce the DAG.
9. Ask, do not guess. A user question is not permission to edit files.

## Writing

Plain and dense: one idea per sentence, short sentences, ASCII-only, no em dashes, no filler. Full words in every identifier, file, flag, variable, and message key (`configuration`, not `config`; `arguments`, not `args`; `result`, not `res`). Accepted as is: `id`, `url`, `http`, `json`, `min`, `max`, `i`/`j` in short loops, `ctx`, `stdin`/`stdout`/`stderr`.

User-facing text answers one question: what is this, what do I do, what happened. Keep localization keys synchronized across every catalog file (`internal/cli/text_en.go` and `internal/cli/text_ru.go`).

Carry no AI attribution anywhere. Include no political commentary or insults. Never commit environment-specific paths, usernames, or machine names.

## Commands

Use the `Makefile` as the entry point (`make <target> VAR=value`):

| Target | Use |
|---|---|
| `make init-agents` | Link `.claude/skills -> ../.agents/skills` (offline, no extra tools) |
| `make go-fmt`, `make go-fmt-check` | Apply or check `gofmt` |
| `make go-vet` | `go vet` for host, Linux, macOS, FreeBSD, and Windows |
| `make go-test` | Tests without cache (`PACKAGE=./path/...` while iterating, then full run) |
| `make go-test-race` | Tests with the race detector |
| `make go-tidy` | `go mod tidy` |
| `make mutation-test` | Gremlins mutation tests (`MUTATION_PACKAGES=`, `MUTATION_DIFF=`, `MUTATION_THRESHOLD=`, `MUTATION_OUTPUT=`) |
| `make check-go` | `go-fmt-check`, `go-vet`, and `go-test` |
| `make build` | Build `bin/yt-dlu` from `./cmd/yt-dlu` (`CGO_ENABLED=0 -trimpath`) |
| `make platforms` | Print release `GOOS/GOARCH` targets |
| `make clean` | Remove `bin/`, `build/`, and `dist/` |

Run every long-running command (tests, builds, vet, mutation, fuzz) once with full output. Never pipe it into `head`, `tail`, `grep`, `sed`, `awk`, `Select-Object`, `Select-String`, `Where-Object`, or discard streams.

## Verification matrix

| Change scope | Required checks |
|---|---|
| Any Go change | `make check-go` (includes `internal/arch_test.go` DAG assertions) |
| Concurrency, streaming, cache, transport | `make go-test-race` |
| Extractor or site change | `go test -count=1 -race ./extractor/...` plus live check per `live-smoke-debugging` |
| Challenge or JS runtime change | `go test -count=1 -race ./challenge/...` |
| Parser, selector, template, cookie, meta change | Short fuzz smoke (`go test -fuzz=<Target> -fuzztime=5s`) |
| Docs, skills, or prose | Check links, naming rules, and `writing-docs` checklist |
| Workflows (`.github/`) | Validate YAML syntax and pinned action SHAs |

## Dependencies and license

- Released into the public domain under The Unlicense (`LICENSE`).
- Keep the core binary pure Go (`CGO_ENABLED=0`) by default.
- Sibling module baselines (update `go.mod` through one owner only):
  - `github.com/TheSlopMachine/lifecycle` `v1.0.1`
  - `github.com/TheSlopMachine/proxypool/v2` `v2.1.2`
  - `github.com/TheSlopMachine/gopher-lua` `v1.2.0`

## Git and compatibility

- Read-only git is allowed. Commit only when explicitly asked (`git-commit`).
- Push, tag, or release only after explicit human approval in chat (`release-workflow`).
- Never run destructive git (`reset`, `amend`, `checkout -f`, `clean`, force-push).
- Never stage secrets, `.env*`, cookie files, `.part` files, binaries, or scratch files.
- Follow strict Semantic Versioning (`MAJOR.MINOR.PATCH`). Breaking exported Go API, CLI flag, exit code, or release contract changes require a major bump (`/vN` module suffix for `N >= 2`).
- A released configuration migration is frozen: never edited, never reused, never removed.
- Release archives follow `lifecycle/packaging`: `yt-dlu_<goos>_<goarch>.zip` with binary at archive root, plus `checksums.txt`.

## Shell environment

Check the active OS, shell, and working directory at session start. Use native toolchain binaries (`make`, `go`, `git`). On Windows, do not invoke WSL `bash.exe` for native builds or tests.
