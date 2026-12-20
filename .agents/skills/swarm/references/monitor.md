# Stall Monitor Checklist

Optional lightweight role for long multi-agent sessions. Replaces any dependency on a harness-specific monitor skill.

## Purpose

Detect when an entire team has stalled and nudge the single member who can unstick it. Post only to break a real stall.

## When to check

Run a quick check after an idle window (for example, 3 to 5 minutes with no progress):

1. Read recent board/thread messages since the last check.
2. Check member states (working, waiting, stopped, failed).
3. Check whether any member is still running a long command or build before calling a stall.

## Is it a real stall?

It is **not** a stall if:
- Any member is actively running a tool, build, test, or CI watch.
- A member explicitly parked waiting for human approval (for example, push/tag/release gate).
- All assigned work already posted `[done]`.

It **is** a stall if:
- Everyone is waiting, unfinished work remains, and the last handoff either named nobody, named a stopped/finished member, or asked a question nobody answered.

## Action

Post one short message tagging the single member who can act next:

`@<member> [stall] #<seq> (<short summary>) is waiting on <specific action>.`

Never tag `@all`. Do not repeat status recaps. If the team is already healthy or finished, stay silent.
