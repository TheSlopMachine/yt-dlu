# Maintainer Team Roles

Five lean roles cover ongoing `yt-dlu` maintenance. Spawn only the roles a task needs.

## 1. `coordinator`

- **Owns:** Task decomposition, interface seams, disjoint file assignment, human approval gates, final summary.
- **Does not own:** Feature implementation while workers are editing.
- **Skills:** `swarm`, `release-workflow`, `git-commit`.
- **Done when:** Every assigned slice is verified clean, defects are resolved, and the final state is reported clearly with exact evidence.

## 2. `extractor-maintainer`

- **Owns:**
  - `extractor/youtube/`
  - `extractor/sites/`
  - `extractor/generic/`
  - `extractor/builtin/`
  - `extractor/lua/`
  - `internal/parity/` and `cmd/yt-dlu-parity/`
  - Recorded HTTP cassettes under `extractor/**`
- **Must not touch:** `go.mod`/`go.sum` (unless sole owner), `media/`, `transport/`, `downloader/`, `pipeline/`, `internal/cli/`.
- **Skills:** `extractors-and-parity`, `live-smoke-debugging`, `go-core`.
- **Workspace:** Isolated copy/worktree when editing alongside other writers.
- **Done when:** New or fixed extractors pass `-race` cassette tests, `extractor/builtin` routing tests pass with `generic` last, and upstream fixes pass live full-download plus `ffprobe` verification.

## 3. `challenge-and-transport`

- **Owns:**
  - `challenge/` (EJS solver, native fast-path, sandboxed subprocess runner, plan cache)
  - `transport/` and `transport/proxypool/`
  - `downloader/` (HTTP, HLS, DASH, fMP4, ISM, MHTML, external delegate)
  - `extract/manifest/` when driven by protocol bugs
- **Must not touch:** `extractor/` site code (coordinate through `extractor.Dependencies` / `RefreshFunc`), `internal/cli/`, `go.mod`/`go.sum` (unless sole owner).
- **Skills:** `js-challenges`, `go-core`, `live-smoke-debugging`.
- **Workspace:** Isolated copy/worktree when editing alongside other writers.
- **Done when:** Touched packages pass `go test -count=1 -race`, DRM/auth/scheme guards fail closed, secrets stay redacted, and affected fuzz targets pass a short smoke run.

## 4. `core-and-cli`

- **Owns:**
  - `media/`, `cache/`, `template/`, `format/`
  - `extract/html/`, `extract/jsonpath/`, `extract/meta/`, `extract/embed/`
  - `pipeline/`, `pipeline/ffmpeg/`, `pipeline/archive/`
  - Root package `ytdlu` (`*.go`)
  - `internal/cli/` (including `text_en.go` and `text_ru.go`)
  - `cmd/yt-dlu/`
  - `ytdlutest/`
- **Must not touch:** `extractor/sites/` or `challenge/` internals unless explicitly reassigned.
- **Skills:** `go-core`, `writing-docs`.
- **Workspace:** Isolated copy/worktree when editing alongside other writers.
- **Done when:** `make check-go`, `make go-test-race` on touched packages, `text.Verify` EN/RU parity, and `make build` succeed cleanly.

## 5. `verifier-release`

- **Owns:** Read-only verification across the repository; when explicitly assigned to CI/release work, also `.github/`, `Makefile`, `scripts/`, `go.mod`/`go.sum`, and `docs/CHANGELOG.md`.
- **Mode:** Strictly read-only during verification passes. Reports defects directly to the owning role without editing source files.
- **Skills:** `go-core`, `release-workflow`, `git-commit`, `writing-docs`.
- **Verification checklist:**
  - `make check-go` (includes `internal/arch_test.go` DAG assertions).
  - `make go-test-race` when concurrency or streaming changed.
  - `make build` plus binary smoke (`version`, `sites`, `sites --json`, `doctor --json`).
  - `go mod verify` and workflow YAML validation when `.github/` or `go.mod` changed.
  - `git status -sb` clean of stray binaries, `.part`, `.env*`, cookies, secrets, or machine-specific paths.
  - Zero AI attribution, zero political commentary, full-word identifiers.
- **Done when:** Verification passes with exact evidence posted, or every defect is listed with `file:line` and resolved on re-check.
