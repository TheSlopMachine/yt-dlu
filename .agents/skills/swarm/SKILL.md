---
name: swarm
description: Self-contained multi-agent orchestration workflow for maintaining yt-dlu across any coding harness. Use when splitting a task across parallel workers, running independent verification, or coordinating the 5-role maintainer team.
---

# Swarm Orchestration

This skill is self-contained. It does not depend on any built-in harness swarm or monitor skill. It runs identically on harnesses with native message boards, subagent-only harnesses, and single-agent sequential sessions.

Reference files:
- Roles and file ownership: [references/roles.md](references/roles.md)
- Board and handoff protocol: [references/board-protocol.md](references/board-protocol.md)
- Stall monitor checklist: [references/monitor.md](references/monitor.md)

## When to use

- Use parallel workers when a task splits cleanly into disjoint packages (for example, extractor fixes plus CLI flags plus doc updates).
- Always use a separate read-only verifier (`verifier-release`) before milestone commits, releases, or cross-layer refactors.
- Skip orchestration for a small one-file fix. Do it directly and run the relevant checks.

## Harness adapter table

Pick the row matching the active harness. Keep the exact same role boundaries, briefs, and `[done]` handoff contract in every mode.

| Harness | Instruction file | Skill discovery | Execution mode |
|---|---|---|---|
| Antigravity (AGY) | `AGENTS.md` | `.agents/skills/` (native) | Native board/swarm tools when active, or subagents |
| Codex CLI | `AGENTS.md` | `.agents/skills/` (native) | Subagents with isolated worktrees/branches, or sequential |
| OpenCode | `AGENTS.md` | `.agents/skills/` (native) | Subagents when available, or sequential |
| Claude Code | `CLAUDE.md` (`@AGENTS.md`) | `.claude/skills/` (via `make init-agents`) | Subagents / Task tool with isolated worktrees, or sequential |
| Gemini CLI | `GEMINI.md` (`@AGENTS.md`) | `.agents/skills/` (native) | Subagents when available, or sequential |
| Single-agent harness | `AGENTS.md` | Read `SKILL.md` directly | Sequential role passes (author, then read-only verify pass) |

## Core workflow

1. **Frame the task.** Identify which of the 5 roles are actually needed (stay lean; do not spawn idle workers).
2. **Assign disjoint files.** No two editing workers may touch the same file. `go.mod` and `go.sum` always have a single owner per wave.
3. **Publish self-contained briefs.** Workers start fresh without prior chat context. Every brief must state:
   - Exact files or packages owned (and forbidden paths).
   - Shared type/interface seam if two workers meet at a boundary.
   - Exact verification commands to run before reporting done.
   - Required `[done]` report format.
4. **Integrate and verify.** When writers finish, assign `verifier-release` read-only to check the DAG (`internal/arch_test.go`), `make check-go`, `make go-test-race`, build smoke, and diff hygiene.
5. **Fix loop.** Route concrete defects (`file:line`, expected vs actual) directly to the owning role. Re-verify until clean.
6. **Close out.** Stop or dismiss finished workers. Commit or push only when explicitly asked by the human (`git-commit`, `release-workflow`).

## Sequential fallback (no parallel workers)

When a harness has no board or subagent spawning:

1. Run each needed role as a separate mental pass in order: domain/library author, then caller/CLI wiring, then `verifier-release` audit.
2. Perform the verifier pass with read-only checks (`make check-go`, `make go-test-race`, `git diff`, `git status -sb`) before reporting completion.
3. Note any unrun live or optional checks explicitly instead of claiming they passed.

## Non-negotiable guardrails

- External `<yt-dlp-checkout>` is strictly read-only.
- Never commit environment-specific paths, usernames, or machine names.
- Never pipe long-running commands (`go test`, `make check-go`, `make build`, `make mutation-test`).
- Never auto-commit, auto-tag, or auto-push without explicit human instruction.
- Never include AI attribution or political commentary in code, docs, or commits.
