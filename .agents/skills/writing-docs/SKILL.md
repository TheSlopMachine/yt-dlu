---
name: writing-docs
description: Documentation ownership, change propagation, comment standards, and anti-slop writing rules across docs, README, comments, CLI output, errors, logs, and release notes. Use when writing or editing docs, README, comments, user-facing strings, PR descriptions, or removing filler prose.
---

# Writing and Documentation

Applies to every text surface in `yt-dlu`: docs, README, code comments, CLI help and output, error messages, logs, release notes, PR descriptions, and chat replies. For the full stop list when auditing prose, read [references/slop-checklist.md](references/slop-checklist.md).

## Documentation ownership

Update docs in the same change as the code. Use present simple for current state and past simple for history.

| File | Owns | Never holds |
|---|---|---|
| [README.md](../../../README.md) | Project pitch, quick start, pipe and Go snippets, measured metrics, doc index | Flag-by-flag reference covered by `help`, historical narratives |
| [docs/design/00-overview.md](../../../docs/design/00-overview.md) through [12-roadmap.md](../../../docs/design/12-roadmap.md) | Architecture contracts, package layout, domain types, error sentinels, CLI/lifecycle specs, CI design, roadmap and status | Unverified guesses, duplicated prose owned by another design doc |
| [docs/CHANGELOG.md](../../../docs/CHANGELOG.md) | Dated release entries in past simple | Current-state documentation, internal mechanics |
| [AGENTS.md](../../../AGENTS.md) | Repository rules, routing table, maintainer team roles, verification matrix | Machine-specific paths, usernames, or OS-local setup notes |
| [Makefile](../../../Makefile) | Every build, test, lint, mutation, and agent-init target (`make help`) | Long prose explanations |

- New package, interface, or layer boundary change: update the owning design doc under `docs/design/` and confirm `internal/arch_test.go` enforces it.
- New, renamed, or removed CLI flag, subcommand, exit code, or config key: update `docs/design/09-cli-and-ux.md` or `docs/design/10-configuration-and-lifecycle.md`, plus both `internal/cli/text_en.go` and `internal/cli/text_ru.go`.
- New `Makefile` target or variable: update `Makefile` `help` output and `AGENTS.md` if it belongs in the verification matrix.
- User-visible or behavioral fix, feature, or breaking change: update `docs/CHANGELOG.md` following `release-workflow`.
- Code snippets in `README.md` and `docs/design/` must match real exported package paths, function names, and option names.
- Never commit environment-specific information (local checkout paths, usernames, machine names, or private tokens). Refer to any external `yt-dlp` checkout generically as `<yt-dlp-checkout>`.
- Before finishing any doc edit, re-read the file and search for stale identifiers, flags, or API names.

## Three failure modes to block

### 1. No grep-spraying or session-context leakage

When behavior changes, update only the single doc or section that owns that fact. Delete or simplify stale mentions elsewhere. Never paste session-specific notes into every file a search matches, and never narrate diffs ("now also...") inside permanent docs.

- BAD: Updating six docs with "Now also retries with a bounded range header."
- GOOD: One factual sentence in `docs/design/07-streaming-and-downloaders.md`; unrelated docs stay silent or drop stale claims.

### 2. No internal side effects in user-facing strings

User-facing text (CLI help, errors, README, release notes) answers only what this is, what happened, or what to do next. Internal mechanics belong in design docs or code comments. Keep CLI errors in the three-line format: what happened, `why:`, and `next:`.

- BAD (CLI error): "format selection failed after walking fallback AST and skipping candidate 399"
- GOOD (CLI error): "no playable format matched selector\n  why: all candidates require unsupported DRM\n  next: run `yt-dlu formats <url>` to inspect available streams"

### 3. No feature-cramming in titles and labels

Name the primary concept instead of listing sub-details in headings, titles, or labels. Chat replies may list full details; user-facing headings stay concise.

- BAD (heading): "Streaming Downloader with Reorder Ring, Stall Timer, Resume Sidecar, and Refresh"
- GOOD (heading): "Streaming Downloader"

## Code comment standards

- Comment non-obvious invariants, ordering dependencies, concurrency rules, and upstream quirks ("why", not "what").
- Never narrate obvious code (`// increment counter`), restate function names, or record session history (`// fixed bug where...`).
- Update or remove stale comments in the same change. Leave no commented-out code or `TODO` notes.

## Epistemic honesty

Classify every substantive claim as one of four types:

1. From code or command output you read: state plainly, no hedging.
2. Computed on an assumption: state the assumption in the same sentence.
3. Judgment: label it as an assessment and give the basis, or remove it.
4. Gap: state what is missing once, plainly.

Never invent metrics, timings, parity counts, or examples. Every threshold cites its baseline (for example, `11.41 MiB` against the `18 MiB` target in `docs/design/12-roadmap.md`).

## Anti-slop mechanics and prose

- One idea per sentence. Short sentences. Do not chain clauses with dashes, semicolons, or parentheses.
- Use ASCII punctuation only (`-`, `...`). Avoid em dashes (U+2014). Keep consistent straight quotes.
- Use sentence case in headings. Use bold only where scanning would suffer without it.
- Do not turn short connected prose into bold-label bullet lists.
- Never end with a "Conclusion", "In summary", or "Overall" recap section. End where the facts end.
- Remove filler ("It is worth noting", "In order to", "basically", "simply", "comprehensive", "robust"), copula avoidance ("serves as" -> "is"), synonym cycling (repeat the real noun), mechanical connectives ("Additionally,", "Moreover,"), fake casualness ("Here's the thing:"), and vague slang (`blow up`, `wire`, `sweep`, `spin up`, `juice`, `nuke`, `hack`, `magic`).
- Carry zero AI attribution in docs, comments, code, or commit text.
