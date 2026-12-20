# 01 — yt-dlp Reference Analysis

This document records an evidence-based, read-only audit of `C:\devel\yt-dlp`. It gives `yt-dlu` an accurate technical baseline for platform compatibility, protocol mechanics, and architectural decisions.

## Snapshot Metadata

| Field | Value |
|---|---|
| Source path | `C:\devel\yt-dlp` (read-only) |
| Release version | `2026.12.12` (`yt_dlp/version.py`) |
| Inspected commit | `5069ada7332af7fa0f9ac3c770f402489621cbd7` (`2026-12-18`) |
| License | The Unlicense (`LICENSE`, `pyproject.toml`) |
| Runtime target | Python `>=3.11` (`pyproject.toml`) |
| Total Python files | **1,125** files (**248,301** physical lines) |
| Site entries in `supportedsites.md` | **1,735** entries (`1,742` lines) |
| Default optional dependencies | `brotli`/`brotlicffi`, `certifi`, `mutagen`, `pycryptodomex`, `requests`, `urllib3`, `websockets`, `yt-dlp-ejs==0.9.0` |

> All line counts in this document are physical line counts (`len(text.splitlines())`) excluding `__pycache__`.

---

## Executive Summary

- **Scale:** `yt_dlp/extractor/` accounts for **86.9%** of all production code (`197,064` of `226,885` lines) and **972** of `1,044` package files.
- **Core shape:** Two classes dominate runtime behavior: `YoutubeDL` (`4,584` lines, `124` methods) and `InfoExtractor` (`4,048` lines, `170` methods).
- **Extractor reality:** Most sites are small API or HTML scrapers. **59.0%** call JSON APIs, **67.0%** fetch HTML, **48.5%** parse HLS, and **44.8%** delegate embeds. Only **5** module files involve JS signature/challenge solving.
- **YouTube shift:** yt-dlp itself moved YouTube off its custom `JSInterpreter` onto an external JS runtime architecture (`youtube/jsc/` + `yt-dlp-ejs` + `youtube/pot/`).
- **Streaming gap:** stdout output (`-`) exists as a special-case branch scattered across `YoutubeDL.py` and downloaders. Core abstractions remain file-first (`.part` files, sidecar `.ytdl` state, post-download ffmpeg passes).
- **Key lesson for `yt-dlu`:** Reuse yt-dlp's URL patterns, protocol edge cases, API quirks, and test fixture shapes. Replace its architecture, untyped dictionaries, inheritance hierarchy, option parser, runtime, and file-first streaming model.

---

## 1. Repository Layout and Exact Counts

### Top-Level Python Directories

| Directory | `.py` Files | Lines | Share of Total Lines | Purpose |
|---|---:|---:|---:|---|
| `yt_dlp/` | 1,044 | 226,885 | 91.4% | Core library, CLI, extractors, downloaders, postprocessors |
| `test/` | 56 | 18,729 | 7.5% | Unit, integration, networking, JSC/POT, and URL tests |
| `devscripts/` | 23 | 2,538 | 1.0% | Code generation (`lazy_extractors.py`, `supportedsites.md`, completions) |
| `bundle/` | 2 | 149 | 0.1% | Packaging helpers for standalone binaries |
| **Total** | **1,125** | **248,301** | **100.0%** | Full Python codebase |

### `yt_dlp/` Package Breakdown

| Path | `.py` Files | Lines | Role |
|---|---:|---:|---|
| `yt_dlp/extractor/` | 972 | 197,064 | Site extractors, `InfoExtractor`, `GenericIE`, YouTube `jsc/` and `pot/` |
| `yt_dlp/*.py` (top-level) | 15 | 12,550 | `YoutubeDL`, `options`, `cookies`, `__init__`, `jsinterp`, `update`, etc. |
| `yt_dlp/utils/` | 10 | 7,360 | `_utils.py` (`5,706` lines), `traversal.py`, `_jsruntime.py`, `devalue.py`, exceptions |
| `yt_dlp/downloader/` | 17 | 4,270 | Native protocol downloaders and external binary wrappers |
| `yt_dlp/networking/` | 10 | 2,685 | `RequestDirector` and HTTP/WebSocket/impersonation handlers |
| `yt_dlp/postprocessor/` | 10 | 2,448 | FFmpeg wrappers, metadata/chapter/SponsorBlock/exec processors |
| `yt_dlp/compat/` | 6 | 326 | Compatibility shims and legacy helpers |
| `yt_dlp/dependencies/` | 2 | 140 | Optional dependency detection (`Cryptodome`, `yt_dlp_ejs`, etc.) |
| `yt_dlp/__pyinstaller/` | 2 | 42 | PyInstaller hook metadata |
| **Total `yt_dlp/`** | **1,044** | **226,885** | Production package |

### Top-Level Modules in `yt_dlp/`

| File | Lines | Responsibility |
|---|---:|---|
| `YoutubeDL.py` | 4,584 | Central orchestrator: extraction, format selection, download dispatch, postprocessing, I/O |
| `options.py` | 2,014 | `optparse` CLI definition (`295` options across `17` groups) |
| `cookies.py` | 1,420 | Netscape jar load/save and browser cookie decryption (9 browsers) |
| `__init__.py` | 1,114 | CLI entry (`main`, `_real_main`), option validation, postprocessor wiring |
| `jsinterp.py` | 971 | Hand-rolled JavaScript interpreter (legacy; 3 non-YouTube extractors remain) |
| `update.py` | 631 | Self-update channels, release asset verification, binary replacement |
| `aes.py` | 551 | Pure-Python AES fallback when `pycryptodomex` is absent |
| `webvtt.py` | 398 | WebVTT parser and merger for subtitle segments |
| `socks.py` | 274 | Built-in SOCKS4/4a/5 client for `urllib` |
| `plugins.py` | 247 | `sys.meta_path` loader for external extractor/postprocessor plugins |
| `minicurses.py` | 182 | ANSI terminal progress rendering |
| `cache.py` | 91 | JSON file cache under `XDG_CACHE_HOME/yt-dlp` |
| `globals.py` | 41 | Mutable process-wide `Indirect` state containers |
| `__main__.py` | 17 | `python -m yt_dlp` entry point |
| `version.py` | 15 | Auto-generated version and commit metadata |

### Component Inventory

| Category | Exact Count | Details |
|---|---:|---|
| Supported site entries | **1,735** | Bullets in `supportedsites.md` (`1,732` `_VALID_URL` assignments in extractor modules) |
| Top-level IE-like classes | **2,063** | Includes base classes (`*BaseIE`), concrete extractors, and aliases across extractor modules |
| Exported symbols in `_extractors.py` | **1,754** | Unique `*IE`-suffixed tokens (`2,475` lines of imports) |
| `SearchInfoExtractor` subclasses | **10** | Bilibili, Google, Niconico (2), PRX (2), Rokfin, SoundCloud, Yahoo, YouTube |
| Downloader classes (`downloader/`) | **27** total | `22` `*FD` classes + `FileDownloader`, `HttpQuietDownloader`, `Features`, `DataTruncatedError`, `FlvReader` |
| Postprocessor classes (`postprocessor/`) | **30** hierarchy | `3` base (`PostProcessor`, `FFmpegPostProcessor`, `FFmpegFixupPostProcessor`) + `27` concrete `*PP` classes |
| Networking handlers (`networking/`) | **4** concrete | `UrllibRH`, `RequestsRH`, `CurlCFFIRH`, `WebsocketsRH` |
| Test classes / methods (`test/`) | **86** / **779** | `56` `.py` files plus `38` fixture files in `test/testdata/` |
| Embedded extractor `_TEST` / `_TESTS` blocks | **1,726** | Inline fixture definitions inside extractor modules (live network tests) |

---

## 2. Core Architecture Teardown

```mermaid
flowchart TD
    CLI["CLI (yt_dlp/__init__.py + options.py)"] --> YDL["YoutubeDL God Object (4,584 lines)"]
    Lib["Python API Caller"] --> YDL

    YDL --> Reg["Extractor Registry (_extractors.py / lazy_extractors.py)"]
    Reg --> IE["InfoExtractor Subclasses (1,172 direct)"]
    IE --> Generic["GenericIE Fallback (1,301 lines)"]
    IE --> YT["YouTube Subsystem (jsc/ + ejs + pot/)"]

    YDL --> Fmt["Format Selector & FormatSorter"]
    YDL --> Dir["RequestDirector (networking/)"]
    Dir --> RH["Handlers: urllib / requests / curl_cffi / websockets"]
    Dir --> CK["Cookies & Auth (cookies.py + .netrc)"]
    YDL --> Cache["JSON File Cache (cache.py)"]

    YDL --> DL["Downloader Registry (PROTOCOL_MAP)"]
    DL --> FD["HttpFD / HlsFD / DashSegmentsFD / IsmFD / ExternalFD"]
    FD --> Disk["Disk File (.part + .ytdl) or '-' stdout"]

    Disk --> PP["PostProcessor Chain (30 classes)"]
    PP --> FF["External ffmpeg / ffprobe"]
```

### 2.1 `YoutubeDL` Orchestrator (`yt_dlp/YoutubeDL.py`)

`YoutubeDL` spans `4,584` lines (`class YoutubeDL` at L204–L4584, docstring alone L205–L597, `__init__` L644–L937, `124` methods). It owns nearly every runtime concern in one class:

- Configuration dictionary (`self.params`, read via `174` `self.params.get(...)` and `49` `self.params[...]` accesses).
- Extractor registration, matching, and recursive `_type` dispatch (`extract_info`, `process_ie_result`, `process_video_result`).
- Format filtering, selector AST compilation, and sorting (`_build_format_filter`, `build_format_selector`, `sort_formats`).
- HTTP opener creation, header assembly, cookie jar ownership, and `urlopen`.
- Output template compilation and filesystem path sanitization (`prepare_filename`).
- Subtitle selection, downloader selection (`dl`), archive tracking, and postprocessor execution (`post_process`, `run_pp`, `run_all_pps`).
- Terminal UI, warning deduplication, error formatting, and JSON printing (`to_stdout`, `to_stderr`, `to_screen`, `report_warning`, `report_error`).

### 2.2 Options and CLI (`yt_dlp/options.py`, `yt_dlp/__init__.py`)

- `options.py` (`2,014` lines) uses Python's deprecated stdlib `optparse` module rather than `argparse` or a typed config schema.
- It registers **295** `.add_option(...)` calls across **17** `OptionGroup` sections: Aliases, General, Network, Geo-restriction, Video Selection, Authentication, Video Format, Subtitle, Download, Workarounds, Verbosity and Simulation, Filesystem, Thumbnail, Internet Shortcut, Post-Processing, SponsorBlock, and Extractor Options.
- `__init__.py` (`1,114` lines) translates `optparse` values into a flat `ydl_opts` dict, builds the ordered postprocessor spec list (`get_postprocessors`), handles compatibility aliases (`set_compat_opts`), and runs `YoutubeDL(ydl_opts).download(all_urls)`.

### 2.3 `info_dict` Schema and Coupling

Extractors return raw, untyped Python `dict` objects (`info_dict`). Every stage reads, mutates, and appends keys in place:

- **Top-level keys observed most often across `yt_dlp/extractor/` (single-quoted literals):** `'url'` (`8,564`), `'id'` (`6,798`), `'title'` (`6,767`), `'ext'` (`3,832`), `'duration'` (`3,175`), `'uploader'` (`1,529`), `'formats'` (`939`), `'subtitles'` (`500`), `'is_live'` (`415`), `'live_status'` (`361`), `'thumbnails'` (`237`), `'_type'` (`236`), `'chapters'` (`174`), `'http_headers'` (`93`), `'entries'` (`86`).
- **Control keys:** `_type` (`video`, `playlist`, `url`, `url_transparent`, `multi_video`, `compat_list`), `requested_formats`, `requested_downloads`, `__postprocessors`, `_filename`, `_old_archive_ids`.
- **Consequence:** No static contract exists between extractors, downloaders, and postprocessors. A typo or unexpected value type (`None` vs `""` vs `int`) surfaces only at runtime.

### 2.4 Extraction Flow and URL Matching

1. `extractor/extractors.py` imports either the build-time generated `lazy_extractors.py` (when present and `YTDLP_NO_LAZY_EXTRACTORS` is unset) or eagerly imports all modules via `_extractors.py`.
2. `_CLASS_LOOKUP` orders YouTube extractors first for fast matching and appends `GenericIE` last as the catch-all.
3. `YoutubeDL.extract_info` iterates sequentially over registered extractor classes calling `ie.suitable(url)` (compiled `_VALID_URL` regex matching).
4. `ie.extract(url)` runs `_real_extract(url)` and returns an `info_dict`.
5. `process_ie_result` recursively resolves `url`, `url_transparent` (merging parent metadata onto child results), and `playlist` / `multi_video` entries (supporting lazy `PagedList`, `OnDemandPagedList`, and `InAdvancePagedList`).

### 2.5 Format Selection and Sorting

- `build_format_selector` (L2371) parses yt-dlp's DSL (`bestvideo+bestaudio/best`, `[height<=1080]`, `,` multi-download, `+` merge).
- `FormatSorter` in `yt_dlp/utils/_utils.py` applies a configurable tuple-ranking heuristic across fields such as `res`, `fps`, `hdr`, `vcodec`, `acodec`, `tbr`, `proto`, and `ext`.
- Merging separate video and audio formats sets `requested_formats` and defers container muxing to `FFmpegMergerPP` after both files finish downloading to disk.

### 2.6 Networking (`yt_dlp/networking/`)

The networking subsystem (`2,685` lines) is yt-dlp's cleanest recent refactor. It routes every `Request` through `RequestDirector`:

| Handler | File | Lines | Purpose |
|---|---|---:|---|
| `UrllibRH` | `_urllib.py` | 475 | Zero-dependency stdlib HTTP/HTTPS handler with custom redirect/proxy logic |
| `RequestsRH` | `_requests.py` | 426 | Pooled HTTP/1.1 handler via `requests` + `urllib3` + SOCKS manager |
| `CurlCFFIRH` | `_curlcffi.py` | 372 | TLS/HTTP2 browser fingerprint impersonation (`ImpersonateRequestHandler`) |
| `WebsocketsRH` | `_websockets.py` | 212 | WebSocket transport (`WebSocketRequestHandler`) for live fragments/chat |

`RequestDirector.send()` computes a sum of registered preference callbacks (`register_preference`) per handler and request, validates support, and falls through `UnsupportedRequest` errors to the next handler.

### 2.7 Cookies, Authentication, and Cache

- **Cookies (`yt_dlp/cookies.py`, `1,420` lines):** Custom `YoutubeDLCookieJar` supporting Netscape file format and OS-specific decryption for 9 browsers: `CHROMIUM_BASED_BROWSERS` (`brave`, `chrome`, `chromium`, `edge`, `opera`, `vivaldi`, `whale`) plus `firefox` and `safari`.
- **Auth:** `.netrc` lookup via `_NETRC_MACHINE` (used in `95` extractor files), interactive `_perform_login`, and per-extractor OAuth/token flows (`86` files reference OAuth/bearer/token patterns).
- **Cache (`yt_dlp/cache.py`, `91` lines):** Simple JSON-on-disk store keyed by `(section, urlencoded_key)`. Invalidates by `yt-dlp_version` tuple only (no TTL, no size bound, no singleflight coalescing). `Cache.remove()` uses a substring guard (`'cache'` or `'tmp'` in `cachedir`) before `shutil.rmtree`.
- **Globals & Plugins (`globals.py`, `plugins.py`):** Process-wide mutable `Indirect` singletons hold extractors, postprocessors, plugin registries, `IN_CLI`, `LAZY_EXTRACTORS`, `WINDOWS_VT_MODE`, and supported JS runtimes. Plugins inject via `sys.meta_path`.

### 2.8 JavaScript Evaluation and Challenge Solvers

yt-dlp now operates **two** JS challenge mechanisms:

1. **Legacy `jsinterp.py` (`971` lines):** A pure-Python partial JS AST/interpreter. Only **3** extractor files still import it (`twitter.py`, `vk.py`, `xhamster.py`), plus `utils/jslib/devalue.py`.
2. **Modern YouTube `jsc/` + `pot/` (`2,494` lines combined):**
   - `yt_dlp/extractor/youtube/jsc/` (`12` files, `1,255` lines) defines `JsChallengeProvider` (`sig` and `n` challenges) and `EJSBaseJCP` (`_builtin/ejs.py`), backed by external runtimes in `yt_dlp/utils/_jsruntime.py` (`DenoJsRuntime`, `BunJsRuntime`, `NodeJsRuntime`, `QuickJsRuntime`).
   - `EJSBaseJCP` verifies solver script SHA3-512 hashes against vendored hashes from `yt-dlp-ejs==0.9.0` and caches/loads `lib` and `core` scripts from package, cache, web, or builtin sources.
   - `yt_dlp/extractor/youtube/pot/` (`10` files, `1,239` lines) adds a pluggable Proof-of-Origin Token (`PoTokenProvider`) director and memory cache (`webpo_cachespec.py`).

### 2.9 Downloaders (`yt_dlp/downloader/`)

`downloader/__init__.py` maps protocols through `PROTOCOL_MAP`:

| Protocol Key | Class | File | Lines | Notes |
|---|---|---|---:|---|
| `http`/`https` (default) | `HttpFD` | `http.py` | 376 | Progressive HTTP, optional chunked `Range` loop (`http_chunk_size`) |
| `m3u8_native` | `HlsFD` | `hls.py` | 409 | Native HLS, AES-128 decryption; rejects other `#EXT-X-KEY` methods |
| `m3u8` / `rtmp_ffmpeg` | `FFmpegFD` | `external.py` | 593 | External `ffmpeg` subprocess downloader |
| `http_dash_segments` | `DashSegmentsFD` | `dash.py` | 95 | Subclass of `FragmentFD` (`527` lines) |
| `ism` | `IsmFD` | `ism.py` | 283 | Microsoft Smooth Streaming fragment downloader |
| `f4m` | `F4mFD` | `f4m.py` | 427 | Legacy Adobe HDS/F4M with embedded `FlvReader` |
| `mhtml` | `MhtmlFD` | `mhtml.py` | 174 | Storyboard/MHTML archive assembly |
| `rtmp` / `rtmpe` | `RtmpFD` | `rtmp.py` | 208 | External `rtmpdump` wrapper |
| `websocket_frag` | `WebSocketFragmentFD` | `websocket.py` | 53 | Pipes fragments to `ffmpeg` stdin (`FFmpegSinkFD`) |
| `youtube_live_chat*` | `YoutubeLiveChatFD` | `youtube_live_chat.py` | 228 | Continuation-based JSON chat log downloader |
| Site-specific | `BunnyCdnFD`, `FC2LiveFD`, `NiconicoLiveFD`, `SoopVodFD` | 4 files | 247 | Custom live/VOD transport handlers |
| External tools | `CurlFD`, `AxelFD`, `WgetFD`, `Aria2cFD`, `HttpieFD` | `external.py` | — | Subprocess wrappers inheriting `ExternalFD(FragmentFD)` |

`FragmentFD` (`527` lines) uses `concurrent.futures.ThreadPoolExecutor` when `concurrent_fragment_downloads > 1` and writes `.ytdl` JSON resume state alongside `.part` files.

### 2.10 Postprocessors (`yt_dlp/postprocessor/`)

All `30` hierarchy classes inherit from `PostProcessor` (`common.py`, `215` lines), which uses a metaclass (`PostProcessorMetaClass`) to wrap every subclass `run()` method with progress hooks and `info_dict` copies.

- **FFmpeg family (`ffmpeg.py`, `1,182` lines):** `17` subclasses covering audio extraction, conversion, remuxing, subtitle embedding/conversion, metadata, dual-file merging, chapter splitting, thumbnail conversion, concat, and 7 container fixup passes (`Stretched`, `M4a`, `M3u8`, `Timestamp`, `CopyStream`, `Duration`, `DuplicateMoov`).
- **Companion processors:** `EmbedThumbnailPP`, `ModifyChaptersPP`, `SponsorBlockPP`, `MetadataParserPP` (+2 subclasses), `MoveFilesAfterDownloadPP`, `XAttrMetadataPP`, `ExecPP` / `ExecAfterDownloadPP`.
- Every processor assumes concrete files on disk and mutates `info_dict['filepath']`.

### 2.11 CLI Progress and Error Handling

- Progress rendering lives inside `FileDownloader` and `minicurses.py` (`182` lines), tightly wired to `ydl.to_screen` and `ydl.params`.
- `yt_dlp/utils/_utils.py` defines a flat-ish exception family under `YoutubeDLError`, mixing domain errors (`ExtractorError`, `GeoRestrictedError`, `UnsupportedError`, `UserNotLive`), transport errors (`RequestError` subtree in `networking/exceptions.py`), and control-flow signals (`DownloadCancelled`, `ExistingVideoReached`, `RejectedVideoReached`, `MaxDownloadsReached`, `ReExtractInfo`, `ThrottledDownload`).

---

## 3. Architectural Problems and Technical Debt

| # | Problem | Evidence in `C:\devel\yt-dlp` | Impact |
|---|---|---|---|
| 1 | **God objects** | `YoutubeDL.py` (`4,584` L, `124` methods); `extractor/common.py::InfoExtractor` (`4,048` L, `170` methods) | Hard to test, reason about, or evolve one concern safely |
| 2 | **Untyped dict contracts** | `info_dict` mutated across every stage; `self.params.get()` called `174` times + `self.params[]` `49` times in `YoutubeDL.py` | Silent typos, implicit coupling, fragile embedding API |
| 3 | **Mixed CLI/UI/library I/O** | `YoutubeDL.to_stdout`, `to_screen`, `report_warning`, `report_error`; `PostProcessor.to_screen`; `FileDownloader` progress printers | Library callers cannot cleanly isolate stdout data from diagnostics |
| 4 | **Non-streaming assumptions** | Special-case `filename == '-'` checks in `YoutubeDL.py` (L1597, L1601, L3337), `http.py` (4 hits), `common.py` (2 hits), `fragment.py` (2 hits), `hls.py` (1 hit) | Dual-stream muxing, postprocessing, and `.ytdl` resume all break when streaming |
| 5 | **Process-wide mutable globals** | `globals.py` holds `Indirect` dicts for extractors, postprocessors, plugins, CLI flags, JS runtimes | Concurrent isolated library instances share mutable state |
| 6 | **Monolithic option surface** | `options.py` (`2,014` L, `295` options, `17` groups) on deprecated `optparse` | Steep learning curve, overlapping flags, hidden precedence quirks |
| 7 | **Brittle deep inheritance** | `InfoExtractor` subclassed directly by `1,172` classes; `ExternalFD(FragmentFD)`; `PostProcessorMetaClass` monkey-wraps `run()` | Subclasses inherit dozens of unrelated helpers and hidden side effects |
| 8 | **Startup & codegen overhead** | `1,754` imported IE tokens; sequential regex matching across `_CLASS_LOOKUP`; build-time `devscripts/make_lazy_extractors.py` (`115` L) inspects source via `inspect.getsource()` | Cold-start latency without generated stubs; fragile build step |
| 9 | **Exceptions as control flow** | `ExistingVideoReached`, `RejectedVideoReached`, `MaxDownloadsReached`, `ReExtractInfo`, `ThrottledDownload` all subclass `YoutubeDLError` | Callers catching errors can accidentally swallow loop transitions |
| 10 | **Ad-hoc cache & safety guards** | `cache.py` L83 checks `'cache' in cachedir or 'tmp' in cachedir`; no TTL, eviction, or singleflight | Unbounded disk growth, version-coarse invalidation, weak safety guarantees |

> **Notable exception:** `yt_dlp/networking/` and `yt_dlp/extractor/youtube/{jsc,pot}/` are well-scoped newer designs using clear handler interfaces, explicit registration, and minimal coupling.

---

## 4. Extractor Taxonomy (945 Site/Platform Module Files)

### File Breakdown Under `yt_dlp/extractor/`

| Subset | `.py` Files | Lines | Notes |
|---|---:|---:|---|
| Top-level site/platform modules | 937 | 178,368 | Includes `generic.py`, `unsupported.py`, `openload.py` |
| YouTube IE modules (`youtube/_*.py`) | 8 | 9,379 | `_video.py`, `_tab.py`, `_base.py`, `_redirect.py`, `_search.py`, `_notifications.py`, `_mistakes.py`, `_clip.py` |
| **Analyzed site/platform modules** | **945** | **187,747** | Denominator for tables below |
| Root infrastructure (`__init__`, `_extractors`, `common`, `extractors`) | 4 | 6,774 | `InfoExtractor` + registry |
| `youtube/__init__.py` | 1 | 49 | Package re-exports |
| `youtube/jsc/` | 12 | 1,255 | JS challenge providers (`ejs`, `deno`, `bun`, `node`, `quickjs`) |
| `youtube/pot/` | 10 | 1,239 | PO token providers and cache |
| **Total `yt_dlp/extractor/`** | **972** | **197,064** | Exact directory total |

### Multi-Label Feature Prevalence (945 Module Files)

Most extractors combine multiple techniques (for example, fetching HTML for a CSRF token, calling a JSON API, and parsing an HLS manifest).

| Feature Pattern | Files | Share | Representative Modules |
|---|---:|---:|---|
| HTML webpage fetch (`_download_webpage`) | 633 | 67.0% | `abc.py`, `abcnews.py`, `abematv.py`, `academicearth.py` |
| JSON REST/API call (`_download_json`, `_call_api`) | 558 | 59.0% | `abc.py`, `abcotvs.py`, `abematv.py`, `acast.py` |
| HLS manifest (`_extract_m3u8_formats*`) | 458 | 48.5% | `abc.py`, `abcotvs.py`, `abematv.py`, `acfun.py` |
| Embed delegation (`url_result`, `url_transparent`, `_extract_embed_urls`) | 423 | 44.8% | `abc.py`, `abcnews.py`, `abematv.py`, `academicearth.py` |
| Playlists / pagination (`playlist_result`, `PagedList`, `_entries`) | 343 | 36.3% | `abc.py`, `abcnews.py`, `abematv.py`, `acast.py` |
| OpenGraph tags (`_og_search_*`) | 200 | 21.2% | `abc.py`, `abematv.py`, `allocine.py`, `angel.py` |
| Live / DVR status (`is_live`, `live_status`) | 199 | 21.1% | `abc.py`, `abematv.py`, `adobeconnect.py`, `aeonco.py` |
| HTML `<meta>` tags (`_html_search_meta`) | 148 | 15.7% | `abematv.py`, `aenetworks.py`, `aitube.py`, `alphaporno.py` |
| DASH manifest (`_extract_mpd_formats*`) | 109 | 11.5% | `agora.py`, `amazonminitv.py`, `atresplayer.py`, `bbc.py` |
| Login / `.netrc` auth (`_NETRC_MACHINE`, `_perform_login`) | 95 | 10.1% | `abematv.py`, `adn.py`, `adobepass.py`, `afreecatv.py` |
| OAuth / bearer / token keywords | 86 | 9.1% | `abematv.py`, `adn.py`, `adobepass.py`, `agalega.py` |
| Explicit cookie handling (`_get_cookies`, `_set_cookie`, `_verify_age`) | 83 | 8.8% | `amazonminitv.py`, `archiveorg.py`, `ard.py`, `asobistage.py` |
| JSON-LD (`application/ld+json`, `_search_json_ld`) | 57 | 6.0% | `abematv.py`, `aitube.py`, `angel.py`, `antenna.py` |
| Next.js SSR (`__NEXT_DATA__`, `_search_nextjs*`) | 55 | 5.8% | `aitube.py`, `asobichannel.py`, `asobistage.py`, `bbc.py` |
| GraphQL (`graphql`, `persistedQuery`, `operationName`) | 45 | 4.8% | `aenetworks.py`, `aljazeera.py`, `allstar.py`, `amazonminitv.py` |
| Adobe HDS / F4M manifest (`_extract_f4m_formats`) | 43 | 4.6% | `adultswim.py`, `amp.py`, `ard.py`, `audimedia.py` |
| DRM detection / rejection (`has_drm`, `widevine`, `playready`) | 33 | 3.5% | `amcnetworks.py`, `brightcove.py`, `cbs.py`, `ceskatelevize.py` |
| Microsoft Smooth Streaming (`_extract_ism_formats*`) | 14 | 1.5% | `eurosport.py`, `mediasite.py`, `microsoftembed.py`, `nexx.py` |
| Nuxt SSR (`__NUXT__`, `_search_nuxt_data`) | 11 | 1.2% | `amadeustv.py`, `bilibili.py`, `faulio.py`, `iprima.py` |
| JS signature / challenge solving (`JSInterpreter` or YouTube JSC) | 5 | 0.5% | `twitter.py`, `vk.py`, `xhamster.py`, `youtube/_base.py`, `youtube/_video.py` |
| Search extractors (`SearchInfoExtractor`) | 4 | 0.4% | `bilibili.py`, `googlesearch.py`, `rokfin.py`, `yahoo.py` (plus 4 more modules: `niconico.py`, `prx.py`, `soundcloud.py`, `youtube/_search.py` using qualified/aliased definitions — `10` classes total) |

### Primary Archetype Distribution (Mutually Exclusive, 945 Modules)

Each file is assigned one dominant archetype using static AST and regex heuristics (precedence: fallback/unsupported, JS solver, GraphQL, SSR JSON, pure JSON REST, hybrid HTML+API, manifest wrapper, HTML metadata, embed delegator, playlist/feed, raw HTML regex, alias/other).

```mermaid
flowchart LR
    All["945 Extractor Modules"] --> API["JSON REST API: 389 (41.2%)"]
    All --> Man["Manifest Wrapper: 103 (10.9%)"]
    All --> Meta["HTML Metadata: 96 (10.2%)"]
    All --> Hyb["Hybrid HTML+API: 90 (9.5%)"]
    All --> Emb["Embed Delegator: 78 (8.3%)"]
    All --> SSR["SSR Next/Nuxt: 61 (6.5%)"]
    All --> GQL["GraphQL API: 44 (4.7%)"]
    All --> Rest["Regex/Playlist/JS/Generic/Other: 84 (8.9%)"]
```

| Primary Archetype | Files | Share | Core Pattern |
|---|---:|---:|---|
| **JSON REST API** | 389 | 41.2% | Match ID from URL, call REST endpoint(s), map JSON to formats |
| **Manifest Wrapper (HTML + HLS/DASH/ISM/F4M)** | 103 | 10.9% | Locate `.m3u8`/`.mpd`/`.ism`/`.f4m` URL in HTML and expand formats |
| **HTML Metadata Scraping** | 96 | 10.2% | Extract JSON-LD, OpenGraph, or `<meta>` tags from page HTML |
| **Hybrid HTML + API** | 90 | 9.5% | Fetch HTML for bootstrap config/tokens, then query JSON API |
| **Embed Delegator** | 78 | 8.3% | Detect iframe/player widget URLs and delegate via `url_result` / `url_transparent` |
| **SSR Framework JSON** | 61 | 6.5% | Parse embedded `__NEXT_DATA__` or `__NUXT__` hydration blobs |
| **GraphQL API** | 44 | 4.7% | POST GraphQL queries or persisted query hashes |
| **HTML Regex Scraping** | 36 | 3.8% | Extract stream URLs and metadata with custom page regexes |
| **Alias / Base / Other** | 22 | 2.3% | Thin domain subclasses, helper bases (`openload.py`), legacy stubs |
| **Playlist / Channel / Feed** | 19 | 2.0% | Pure feed/list modules returning lazy or paged entry lists |
| **JS Challenge Solver** | 5 | 0.5% | Execute platform player JS (`youtube/jsc/` or `JSInterpreter`) |
| **Generic Fallback** | 1 | 0.1% | `generic.py` (`1,301` lines): probes direct files, manifests, HTML5, embeds |
| **Unsupported URL Registry** | 1 | 0.1% | `unsupported.py` (`353` lines, ~`197` patterns): known dead or unsupported sites |
| **Total** | **945** | **100.0%** | Complete extractor module set |

### Special Archetype Notes

- **Lazy extractor codegen:** `devscripts/make_lazy_extractors.py` (`115` lines) is run at build time to generate `yt_dlp/extractor/lazy_extractors.py` (not checked into git). It copies `IE_NAME`, `_ENABLED`, `_VALID_URL`, `_WORKING`, and class methods via `inspect.getsource()` so URL matching avoids importing all `945` modules.
- **Multi-domain base classes:** A handful of white-label platforms power dozens of subclasses: `DiscoveryPlusBaseIE` (`18`), `ZattooPlatformBaseIE` (`13`), `YoutubeBaseInfoExtractor` (`13`), `MTVServicesBaseIE` (`12`), `ZingMp3BaseIE` (`10`), `AdobePassIE` (`8`), `BilibiliBaseIE` (`7`), `NetEaseMusicBaseIE` (`7`), `VimeoBaseInfoExtractor` (`7`).
- **DRM & signed URLs:** `33` modules check DRM flags (`has_drm`, Widevine, PlayReady) and fail loudly or skip DRM formats. Signed URLs typically combine expiring CDN query params with `Referer`/`Origin` headers or cookies (`smuggle_url` passes hidden per-request hints across `56` modules).
- **Generic fallback (`generic.py`, `1,301` lines):** Handles direct media URLs, `.m3u8`/`.mpd`/`.f4m`/`.ism`, RSS/Atom, JSON-LD, OpenGraph, HTML5 `<video>`/`<audio>`, and embedded players from known hosts.

### Top 20 Largest Extractor Files

| Rank | Lines | File | Notable Complexity |
|---:|---:|---|---|
| 1 | 4,760 | `youtube/_video.py` | Multi-client InnerTube API, formats, chapters, captions, JSC/POT |
| 2 | 2,677 | `bilibili.py` | Multiple content types, DASH/audio/danmaku, WBI signing |
| 3 | 2,582 | `youtube/_tab.py` | Channels, playlists, shorts, live tabs, continuation pagination |
| 4 | 2,298 | `vimeo.py` | Embed configs, OAuth tokens, progressive/HLS/DASH, showcases |
| 5 | 1,878 | `adobepass.py` | MVPD cable-provider login and SAML/auth flows (`8` subclasses) |
| 6 | 1,841 | `bbc.py` | iPlayer/Sounds API, geo checks, DASH/HLS, chapters, subtitles |
| 7 | 1,839 | `twitter.py` | GraphQL/guest tokens, legacy `JSInterpreter` reference |
| 8 | 1,772 | `peertube.py` | Federated instance API, playlists, channels |
| 9 | 1,749 | `tiktok.py` | Web/mobile API, SSR hydration, collections |
| 10 | 1,402 | `youtube/_base.py` | InnerTube client profiles, auth, shared helpers |
| 11 | 1,360 | `soundcloud.py` | Transcodings API, HLS/progressive, client ID discovery |
| 12 | 1,306 | `dplay.py` | White-label base (`DiscoveryPlusBaseIE`, `18` subclasses) |
| 13 | 1,301 | `generic.py` | Catch-all HTTP/HTML/manifest/embed extractor |
| 14 | 1,289 | `twitch.py` | GraphQL persisted queries, playback access tokens, VOD/live/clips |
| 15 | 1,231 | `facebook.py` | HTML/Relay JSON extraction, live/DASH/progressive |
| 16 | 1,212 | `niconico.py` | Session/DMS API, playlists, search, live chat |
| 17 | 1,134 | `archiveorg.py` | Metadata API, multi-file items, playlists |
| 18 | 1,108 | `nbc.py` | Network brands, AdobePass integration, playlists |
| 19 | 1,105 | `cbc.py` | Gem/player APIs, geo checks, HLS |
| 20 | 963 | `vk.py` | Page/API extraction, `JSInterpreter` usage |

---

## 5. What `yt-dlu` Should Reuse Conceptually vs Replace Completely

| Concern | Decision | Rationale | `yt-dlu` Target |
|---|---|---|---|
| **URL match patterns & canonical IDs** | Reuse conceptually | Years of real-world edge cases across `1,735` sites | `extractor/sites/*`, `extractor.Matcher` |
| **Platform API & quirk knowledge** | Reuse conceptually | InnerTube client profiles, WBI signing, GraphQL hashes, pagination cursors, geo/age headers | `extractor/youtube`, `extractor/sites/*` |
| **Protocol edge cases** | Reuse conceptually | HLS AES-128/discontinuities, DASH templates, byte-range chunking, container fixups | `downloader`, `extract/manifest`, `pipeline` |
| **Test fixture shapes** | Reuse conceptually | `_TEST`/`_TESTS` metadata assertions capture real edge cases | `ytdlutest` recorded HTTP cassettes |
| **External JS runtime insight** | Reuse conceptually | yt-dlp proved external/sandboxed runtimes beat a hand-rolled JS interpreter | `challenge` (`ChallengeSolver` interface) |
| **Core orchestration (`YoutubeDL`)** | **Replace completely** | Eliminate `4,584`-line god object and global mutable state | Root `ytdlu.Client` + small acyclic packages |
| **`info_dict` & `params` dicts** | **Replace completely** | Replace untyped dicts with immutable, strongly typed structs and explicit errors | `media` (`Media`, `Format`, `StreamPlan`, `*media.Error`) |
| **Inheritance hierarchy (`InfoExtractor`, `PostProcessorMetaClass`)** | **Replace completely** | Replace `170`-method base class with tiny interfaces and composable helpers | `extractor`, `extract/*`, `pipeline` |
| **CLI & option surface (`optparse`, 295 flags)** | **Replace completely** | Replace flag soup with subcommands, full-word flags, and strict stdout/stderr split | `internal/cli` (`cobra` + `lifecycle`) |
| **File-first download model** | **Replace completely** | Replace scattered `filename == '-'` branches with streaming-first `io.ReadCloser` + bounded buffers | `downloader` (`StreamReader`, dual pipe/file mode) |
| **Cache & config persistence** | **Replace completely** | Replace version-only JSON cache with bounded TTL/LRU + singleflight and typed config | `cache`, `internal/cli` (`lifecycle`) |
| **Runtime & distribution** | **Replace completely** | Replace Python + optional C-extension wheel matrix with a single Go binary (zero global state, fast cold start) | `cmd/yt-dlu` + `github.com/TheSlopMachine/yt-dlu` |

### Porting Guidance

1. Treat `yt-dlp` as a **field specification**, never as a source tree to translate line by line.
2. Convert common patterns into composable `extract/*` primitives first: JSON API + HTML meta + SSR JSON + HLS/DASH cover over **80%** of all `945` modules.
3. Isolate `ChallengeSolver` behind an interface from day one because only **5** modules require JS execution, and YouTube evolves fastest.
4. Keep `yt-dlp`'s `smuggle_url` pattern out of `yt-dlu`; pass typed per-request headers and cookies explicitly via `media.RequestSpec`.
5. Keep `unsupported.py` knowledge as a clean, typed unsupported-host table returning `*media.Error` (`Kind: media.ErrUnsupported`) with clear user hints.

---

**Next:** [02 — Architecture](02-architecture.md) | **Previous:** [00 — Overview](00-overview.md)
