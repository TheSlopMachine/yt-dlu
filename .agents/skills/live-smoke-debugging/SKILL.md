---
name: live-smoke-debugging
description: Closed-loop workflow for diagnosing and fixing real-world yt-dlu extraction, challenge, and streaming failures.
---

# Live Smoke Debugging

Use this skill whenever a site fails in live use, returns unexpected HTTP 401/403/429 responses, emits zero bytes when streaming, or produces unplayable output.

## Never Stop at Titles or Partial Reads

A zero exit code from `info --json` or a non-empty prefix from `stream` does **not** prove a site works:

- Title-only extraction can hide missing or expired stream URLs.
- Partial byte reads can hide late HTTP 403 errors, broken range handling, or missing audio tracks.
- Always complete the full download to a temporary directory and inspect the output file with `ffprobe` before calling a fix verified.

## Closed Debug Loop

1. **Check environment.**
   ```text
   yt-dlu doctor --json
   ```
   Confirm `ffmpeg`, `ffprobe`, JS runtimes (`deno`/`node`/`quickjs`), proxy settings, and config validity.

2. **Reproduce metadata extraction.**
   ```text
   yt-dlu info --json --timeout 15s <url>
   ```
   Inspect `extractor`, `formats` (protocols, containers, codecs, heights, `drm_protected`, `headers`), and any typed error `kind` + `hint`.

3. **Full download and `ffprobe` verification.**
   Download into an isolated temporary directory (never pollute the repo tree), then inspect streams and duration:
   ```text
   yt-dlu get --timeout 60s --directory <temp-dir> <url>
   ffprobe -v error -show_entries format=format_name,duration,size -show_entries stream=codec_type,codec_name,width,height,sample_rate <output-file>
   ```
   Confirm:
   - Video and audio streams match expectations (for dual-stream sites, both streams are present).
   - Reported duration matches the item metadata within tolerance.
   - Output file is non-zero and valid (no truncated container or HTML error page saved as media).
   - Delete `<temp-dir>` after verification.

4. **Check pipe streaming when relevant.**
   For `stream` regressions, confirm binary bytes go strictly to `stdout`, diagnostics stay on `stderr`, and closing the reader exits cleanly without hanging or leaking child processes.

5. **Isolate the layer.**
   - `info` fails before HTTP 200 -> URL routing, headers (`User-Agent`/`Referer`), API endpoint change, or SSR payload shape.
   - `info` succeeds with `drm_protected: true` -> expected fail-closed DRM (`media.ErrDRMProtected`). Never attempt to bypass DRM.
   - `info` succeeds but `get`/`stream` gets HTTP 401/403 -> missing `Format.Headers` on media requests, unresolved signed/transcoding URL, expired URL, bare GET vs bounded `Range:` requirement, or stale challenge plan (`PlanCache.Invalidate`).
   - `get` succeeds with video-only or broken timestamps -> format selector or `pipeline/ffmpeg` mux issue.

6. **Capture a redacted cassette.**
   Before editing code, capture the minimal failing HTTP exchange with `ytdlutest` (automatic secret redaction) and write a failing regression test that reproduces the exact bug offline.

7. **Apply the minimal fix and verify.**
   - Fix only the root cause. Keep error handling fail-closed.
   - Run race tests and vet on touched packages:
     ```text
     go test -count=1 -race <touched-packages>
     go vet <touched-packages>
     ```
   - Rebuild the CLI binary with `make build`.
   - Re-run step 2 and step 3 live against the real URL (full download + `ffprobe`).

## Reporting Format

State clearly for every site tested:

- URL tested (redacted if it contained private tokens).
- Command result (exit code).
- Actual `ffprobe` streams, codecs, resolution, and duration (or exact error kind/reason if upstream-blocked or DRM-protected).
- Note honestly when a failure is an upstream limitation (for example, genuine DRM or TLS-fingerprint blocking requiring an optional impersonation adapter) rather than claiming it passed.
