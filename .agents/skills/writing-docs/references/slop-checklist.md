# Anti-Slop Checklist and Stop Lists

Run this check when editing docs, `README.md`, release notes, or long prose. Ask one question for every hit: what concrete fact does this phrase state? If none, delete it.

## Banned words and habits

- Filler: `It's worth noting`, `Please note`, `Note that`, `In order to`, `As you can see`, `basically`, `simply`, `High-level description:`, `comprehensive`, `robust`.
- Casual or vague slang (code, comments, commits, logs, docs): `blow up`, `wire`, `sweep`, `spin up`, `juice`, `nuke`, `hack`, `magic`.
- Formatting: no em dashes (U+2014), no curly quotes mixed with straight quotes, no title-case prose headings, no emoji in technical docs, no leaked chat text or `[TODO]` placeholders.
- Portability: no local checkout paths, usernames, machine names, or hardcoded OS directories. Use `<yt-dlp-checkout>` for any external reference checkout.
- Attribution: zero AI attribution or generator trailers.

## Rhetorical patterns to cut

| Category | Markers | Fix |
|---|---|---|
| Inflated significance | `stands as a testament`, `plays a vital/key role`, `underscores importance`, `pivotal moment`, `cannot be overstated` | Replace with numbers, dates, or direct consequences; delete if no fact exists |
| Promotional tone | `boasts a`, `rich history`, `cutting-edge`, `seamlessly`, `effortlessly`, `wide range of` | Neutral concrete statement |
| Negative parallelisms | `not just X, but Y`, `It's not X, it's Y`, `prioritizing X rather than Y` | State Y directly with evidence; omit X |
| Forced rule of three | `fast, simple, and reliable`; `plan, track, and analyze` | Pick the exact items that exist |
| Superficial `-ing` analysis | `..., highlighting/ensuring/reflecting/showcasing ...` | Split into two sentences: fact, then concrete consequence |
| Vague attributions | `experts argue`, `observers note`, `widely regarded as` | Name the exact file, test, or output, or drop the claim |
| Didactic disclaimers | `it's important/crucial to note`, `keep in mind that` | Delete the opener, keep the fact |
| Abstract buzzwords | `delve`, `tapestry`, `landscape` (abstract), `intricate`, `meticulous`, `garner`, `bolster`, `foster`, `interplay`, `underscore` | Use plain words (`explore`, `detailed`, `support`, `show`) |
| Copula avoidance | `serves as`, `stands as`, `marks`, `features`, `refers to` (in definitions) | Use `is`, `are`, `has` |
| Synonym cycling | Rotating labels (`the gateway`, `the utility`, `the downloader tool`) | Repeat the exact noun or use a clear pronoun |
| Mechanical connectives | Sentence-initial `Additionally,`, `Moreover,`, `Furthermore,`, `Consequently,`, `When it comes to` | Use `and`, `but`, `so`, or start with the next thought |
| Fake casualness | `Honestly,`, `Here's the thing:`, `Let's be real`, `Spoiler:` | Delete and state the thought plainly |
| Self-summary / wrap-up | `In summary`, `Overall`, `Despite these challenges...`, closing moral | Delete; end on the last real fact or next action |
| Empty merisms | `from hobbyists to enterprises`, `from concept to launch` | Name the actual supported targets |
| Overgeneralized sourcing | Pluralizing one example into `multiple cases` or `users report` | State the exact count |

## Portable phrase check

Run on markdown files before finishing:

```sh
grep -nE 'not just|not only|important to note|worth noting|Additionally,|Moreover|Furthermore|delve|tapestry|testament|serves as|stands as|boasts|In summary|Overall,|That.s not |Here.s the thing|spin up|blow up|nuke|magic' <file>
```

## Final audit

1. Every concrete detail traces to code, command output, or user input.
2. Every threshold or metric cites its baseline and measurement scope.
3. No paragraph ends by restating itself.
4. No stale symbol names, flags, removed APIs, or local machine paths remain.
5. Titles and CLI labels name the primary concept without cramming internal details.
6. Every relative markdown link resolves to an existing file in the repository.
