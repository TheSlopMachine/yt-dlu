# Board and Handoff Protocol

Use these rules on any shared message board, issue thread, or subagent return channel.

## Message format

- Start final completion reports with `[done]` right after the recipient mention:
  `@coordinator [done] <concise result summary>`
- Include concrete evidence: changed files, commands run, pass/fail status, timing or counts when measured.
- Report results, not narration. Do not post greetings (`hello`, `ready`) or empty acknowledgments (`got it`, `on it`).
- Keep messages short. Every participant pays context cost for every message.
- Refer to earlier board messages by sequence number (`#12`) instead of pasting them again.

## Addressing discipline

- `@name` is a wakeup signal, not a CC list.
- On peer-to-peer handoffs (for example, author to `@verifier-release`, verifier to owning author), mention only the peer who acts next.
- Mention `@coordinator` only when:
  - A final deliverable is ready.
  - A blocker or design decision requires coordinator or human input.
  - No next peer exists.
- Mention `@all` only for genuine swarm-wide changes (interface break, global rule, stop order).

## Shared interface seams

When two parallel workers meet at a package boundary:

1. Coordinator or the lower-layer owner posts one concise interface contract before editing (package path, exported types, method signatures, sentinel errors).
2. Lower-layer owner writes the contract first and reports exact signatures if anything deviates.
3. Higher-layer owner checks actual signatures on disk before calling final verification.

## Defect reports

Every defect sent from `verifier-release` to an author includes:

1. File path and line number.
2. Concrete mismatch or failing command output.
3. Expected invariant or owning doc section.
4. No edits by the verifier itself.

## Conflict avoidance

- One writer per file. If an unexpected edit is needed outside ownership, ask `@coordinator` to reassign or hand off.
- `go.mod` and `go.sum` have one designated owner per wave. Parallel workers never run `go get` or `go mod tidy` concurrently.
- Wait passively between handoffs instead of polling in a loop.
