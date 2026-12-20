---
name: git-commit
description: Stage changes and create a Conventional Commits commit. Use ONLY when the user explicitly asks to commit changes or invokes git-commit.
---

# Git Commit

Create a Conventional Commits commit from the user's request and current diff. Never auto-commit during other work without explicit user instruction.

Target 2 tool calls in the common case (inspect, then stage + commit + verify). Add a 3rd call only when reading an unfamiliar diff.

## Procedure

1. **Inspect state**:
   - Run `git status --short --branch`, `git diff --cached --stat`, `git diff --stat`, and `git log --oneline -5`.
   - For a user-visible or behavioral `fix`, `feat`, or breaking (`!`) change, check that `docs/CHANGELOG.md` covers the change (in the current diff or the top unreleased entry). Update it following `release-workflow` if missing, or note the gap when committing pre-staged changes only.
   - Stop if there are no changes ("nothing to commit").
   - Stop and ask the user if HEAD is detached, conflict markers exist, or unrelated changes are already staged in the index (never run `git reset`).
   - Read `git diff --cached` or `git diff -- <paths>` for any file not already authored or read in this session.

2. **Compose Conventional Commits message** (`type(scope?): subject`):
   - Allowed `type`: `feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `build`, `ci`, `chore`, `revert`.
   - Omit `scope` unless clear from the diff and recent `git log` (lowercase, no spaces).
   - `subject`: imperative mood, lowercase start, no trailing period, at most 72 characters. Describe what and why, not a list of filenames.
   - Add a commit body only when the subject alone lacks essential context.
   - Carry zero AI attribution (`Co-Authored-By`, `Generated with`, or similar trailers).

3. **Stage, commit, and verify**:
   - Inspect every modified and untracked path before staging. Never stage `.env*`, cookies, credentials, proxy lists, `.part` files, `.part.state` files, built binaries (`bin/`, `dist/`), or unrelated changes. Use `git add -A` only when asked to commit everything and every listed path is verified safe.
   - Stage exact paths with `git add -- <paths>`, commit with `git commit -m "<subject>"`, and verify with `git status --short`.
   - Never use `git commit -a`, `--no-verify`, `--amend`, `rebase`, `reset`, force-push, or `push` (pushing belongs to `release-workflow`).
   - If `git commit` fails (hooks, signing, or empty message), report the error verbatim and stop.
   - Report the commit hash, commit message, and any unstaged or untracked files left behind.
