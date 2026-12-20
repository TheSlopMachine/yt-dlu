---
name: js-challenges
description: Maintaining yt-dlu dynamic JS challenge solving, yt-dlp/ejs verification, PlanCache invalidation, PO tokens, and sandboxed JS runtimes.
---

# JS Challenges and Runtime Sandboxing

Use this skill when updating `challenge/`, debugging YouTube `sig` or `n` transforms, maintaining `yt-dlp/ejs` hashes, adding or adjusting JS runtime adapters, or handling PO tokens.

## Architecture

Keep challenge evaluation completely decoupled from extractors:

- `challenge.ChallengeSolver`: batched deterministic transforms (`KindSignature`, `KindThrottleN`, `KindCustom`).
- `challenge.TokenProvider`: origin attestation tokens (`TokenContextStream`, `TokenContextPlayer`, `TokenContextSubtitle`).
- `challenge.Chain`: deterministic priority fallback:
  1. `native-cache` (`NativeSolver`: cached outputs, cached `sig` permutations, bounded static opcode plans).
  2. Verified `EJSSolver` (`challenge/ejs.go`) running pinned `yt-dlp/ejs` scripts inside a sandboxed local runtime.
  3. Any configured extra/embedded solver.
  4. Fail closed with `*media.Error` (`media.ErrUnsupported` or `media.ErrProtocol`) and an actionable `Hint`.

Never put arbitrary JS interpretation or `eval` inside an extractor package.

## `yt-dlp/ejs` Integrity Rules

- `challenge/ejs.go` pins `EJSScriptVersion` (`0.9.0`) along with SHA3-512 digests (`ejsLibSHA3_512` and `ejsCoreSHA3_512`).
- Always verify both downloaded and cached solver scripts against the pinned digests before passing them to any JS runtime.
- When bumping `EJSScriptVersion`:
  1. Confirm the release tag and exact `yt.solver.lib.min.js` / `yt.solver.core.min.js` SHA3-512 hashes from the upstream release or read-only `<yt-dlp-checkout>`.
  2. Update `EJSScriptVersion` and both digest constants together.
  3. Re-test against a real player script and verify unit tests pass.

## Mandatory Sandbox Limits

Remote player JavaScript is untrusted. Every runtime backend must enforce all five boundaries:

1. **No filesystem access.** Deny reads and writes. (For `quickjs`, which lacks stdin script input, write a single `0600` file inside an isolated temp directory and remove it in `defer`.)
2. **No network access.** Challenge evaluation runs strictly on strings already fetched via `transport.Transport`.
3. **Scrubbed environment.** Use `scrubbedEnvironment()` so user secrets, API tokens, cookies, and proxy credentials never enter the child process.
4. **Hard timeout and process-group kill.** Enforce `context.WithTimeout` (default 10s) and `configureProcessGroup(command)` (`Setpgid: true` + `Kill(-pid)` on Unix, `Process.Kill()` on Windows).
5. **Bounded output.** Cap `stdout` and `stderr` reads (`io.LimitReader`) to prevent memory exhaustion.

### Runtime Policies

- **Deno (preferred):** `--ext=js --no-code-cache --no-prompt --no-remote --no-lock --node-modules-dir=none --no-config --no-npm --cached-only -` (no `--allow-*` flags).
- **Node.js:** `--permission -` on Node >= 23.5.0; `--experimental-permission -` on Node 20 through 23.4.
- **QuickJS / quickjs-ng:** isolated `0600` temp file with `--script`.
- **Bun:** disabled by default (`AllowBun: false`) due to missing sandbox flags and `node_modules` isolation issues. Never enable by default.

## Caching and Invalidation

- `challenge.PlanCache` uses three bounded tiers over `cache.Store`:
  - Result cache (`Kind`, `PlayerID`, input hash).
  - Permutation and plan cache (`schemaVersion`, `solverVersion`, `PlayerID`, `specLength`).
  - Raw player script cache (`PlayerID`, variant, SHA-256 ETag).
- Bump `CacheSchemaVersion` or `SolverVersion` whenever cached plan formats or AST logic change.
- Call `PlanCache.Invalidate(playerID)` on HTTP 403 or sustained CDN throttle detection before retrying once.
- Coalesce concurrent solves with `PlanCache.DoSingleflight`.

## Fail-Closed Error Reporting

- Stop immediately on `ctx.Err() != nil` and return `media.ErrCanceled`.
- Exclude formats whose required `sig` transform failed. Never emit broken URLs silently.
- Emit non-fatal challenge warnings via `challenge.EmitWarning` (`media.Event`), never raw cookies, headers, or PO tokens.
- Include tried backend names, statuses, `PlayerID`, and a clear next step (`yt-dlu doctor` or `yt-dlu update`) in `Hint`.

## Verification

Run after any change to `challenge/` or `extractor/youtube/`:

```text
go test -count=1 -race ./challenge/... ./extractor/youtube/...
go vet ./challenge/... ./extractor/youtube/...
```

Confirm `yt-dlu doctor --json` reports local JS runtime detection cleanly.
