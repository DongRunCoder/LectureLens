# Changelog

All notable changes to **LectureLens** are documented in this file.

## [0.3.2] - 2026-12-24

### Fixes
- **SQLite Concurrent First-Open WAL Stability**:
  - Eliminated a transient `SQLITE_BUSY` deadlock-avoidance race in `db.Store.configureAndMigrate` when multiple connections concurrently initialize a fresh database and switch `PRAGMA journal_mode = WAL`, by checking current `journal_mode` first and retrying transient `SQLITE_BUSY`/`SQLITE_LOCKED` errors with bounded backoff.

## [0.3.1] - 2026-12-24

### Fixes & Polish
- **macOS CodeAct Sandbox Memory Enforcement**:
  - Replaced `RLIMIT_AS` on Darwin with supported kernel limits (`RLIMIT_CORE`, `RLIMIT_CPU`), unprivileged `libproc.proc_pid_rusage` (`RUSAGE_INFO_V0`) fail-closed telemetry + parent-process memory watchdog, post-exec `ru_maxrss` peak verification, and pre-allocation / live-`weakref` NumPy array memory guards—unblocking Apple Silicon (`macos-latest`) CI and Release builds.
- **Usage Center Card Deduplication**:
  - Aligned provider alias normalization in `UsageView` (`bailian → bailian_asr`, `dashscope → qwen`, `deepgram → cloud_asr`, `ollama/lmstudio → local_llm`, `local_vad/local_whisper → local_asr`) with Go Core so aliased ledger rows never render duplicate service cards.
- **Documentation & Showcase Refresh**:
  - Replaced all desktop showcase screenshots with fresh `v0.3.x` captures (including the new 2-pane Live Classroom Workspace and Full-Stack API Usage & Spend-Guard Center) and updated `README.md` / `README.zh-CN.md`.

## [0.3.0] - 2026-12-24

### Highlights
- **Provider-Centric Credential Center & Multi-Profile Management**:
  - Rebuilt **Settings** into a unified 4-tab credential & routing center (Cloud Reasoning & Vision, Live Speech & Transcription, Local Engine & Shortcuts, Backup & Diagnostics) with full model-override hydration and explicit clear-to-default semantics.
  - Added same-vendor key reuse (DashScope Vision → Bailian Fun-ASR / Embeddings; SiliconFlow → OCR / Embeddings) with persistent opt-out toggles, named configuration **Profiles**, password-encrypted `.llconfig` import/export, development `.env.local` sync, and safe recovery for corrupted key vaults.
- **2-Stage Fast Slide Ingest & Concurrent Vision OCR**:
  - Upgraded PDF/PPTX processing to two-stage fast ingest plus a 4-worker concurrent Vision OCR pool with job pause/resume/cancel, manual per-page HD rescan, and Beamer overlay-frame folding.
  - Added a CNY cost-estimation confirmation dialog for decks over 25 pages (choose full cloud concurrency, custom page ranges, or zero-cost local RapidOCR).
- **Full-Stack API Usage & Monthly Spend-Guard Center**:
  - Replaced single-provider balance display with independent service cards covering all cloud and local providers (DeepSeek, DashScope/Qwen, SiliconFlow, Bailian ASR, Deepgram, Embeddings, Custom HTTPS, Local LLM), CNY primary view with USD toggle, local-timezone midnight rollover (`tz_offset_min`), Prefix Cache hit-rate tracking, explicit unpriced-call badges, feature breakdowns, and a filterable 50-row paginated ledger.
  - Added persistent monthly hard budget caps that pause only background batch jobs without interrupting live subtitles, translation, or classroom catch-up.
- **Immersive Viewport-Locked Workbenches & Structured Post-Class Review**:
  - Redesigned **Courses & Live Classroom** into a 48px compact top bar + viewport-locked 2-pane split layout backed by app-level `LiveCaptureContext` (recording persists cleanly across tab switches, with zero-billing pause/resume and explicit local-audio privacy boundaries).
  - Upgraded **Post-Class Review** into a 3-pane independent-scroll workbench splitting the center pane into **Page Study** (Structured Handout / HD Slide Preview / Raw Text) and **Lecture Summary** (collapsible AI chapter cards + Markdown export), rendered with hardened `MarkdownMath` (GFM tables, copyable code blocks, safe KaTeX fallback) and responsive `@container` layouts.
- **Proxy Compatibility, Anki MathJax & End-to-End QA Hardening**:
  - Upgraded SQLite schema from `v23` to `v30` with verified pre-upgrade backup and atomic migration; added MathJax + UTF-8 BOM support for Anki CSV exports and custom global shortcut remapping with conflict alerts.
  - Enabled built-in official DashScope/SiliconFlow Embedding & Reranker endpoints to work reliably under TUN/Fake-IP proxies while keeping strict public-endpoint validation for custom gateways, and resolved 19 cross-view UI/IPC/state-sync defects verified across 82 real Electron UI scenarios and live cloud API smoke tests.

## [0.2.4] - 2026-12-21

### Highlights
- **macOS-Craft Desktop UI & Overlay v2**:
  - Rebuilt frontend with Tailwind CSS v4, Radix UI, Lucide icons, local KaTeX rendering, Light/Dark/System themes, frameless custom TitleBar, collapsible Sidebar with global Course Switcher, `Ctrl/Cmd+K` Command Palette, and 3-step First-Launch Onboarding Wizard.
  - Upgraded Floating Bilingual Caption Overlay v2 with anti-flash dual-line subtitles, live translation latency badge, hover opacity/font controls, click-through lock with global `Ctrl/Cmd+Shift+U` emergency unlock, and streaming "Catch Me Up" drawer.
  - Added unified clickable citation pills opening the right-hand dual-mode **Citation Preview Sheet** (authenticated PNG Blob previews for PDFs, structured slide/formula/table/notes cards for PPTX, and inline audio clip playback).
- **Decoupled Low-Latency ASR & Offline Runtime**:
  - Added selectable live ASR providers (`bailian`, `deepgram`, `local_vad`, `auto`) with decoupled SSE `asr_final_preview` and incremental `asr_translation_delta` delivery alongside crash-safe 5-second local audio spooling.
  - Bundled self-contained Python 3.12 runtime with RapidOCR, ONNX Silero VAD, and CPU `int8` `faster-whisper` (zero PyTorch/CUDA/cuDNN bloat) plus in-app Local Model Center with SSE download progress.
- **4-Tier Failover, Context Engineering & Streaming**:
  - Upgraded LLM/VLM routing to 4-tier failover (DeepSeek → SiliconFlow → DashScope → Custom HTTPS) + loopback-only Ollama / LM Studio support with per-endpoint circuit breakers (`routes_health`).
  - Added SSE streaming with abort support across Socratic Tutor, Grounded Q&A, and Catch-Up, plus explicit Context Engineering token slot budgets and provider cache telemetry.
- **Durable Multi-Agent Workflows, Golden Eval & Real Accent RSI**:
  - Implemented SQLite-backed Durable Exam Sprint workflows (`v23`) with HITL plan approval (`waiting_approval`, HTTP 409 conflict guard), crash recovery (`paused_recovered`), and hard model-call/cost caps (25 calls / \$0.15 default).
  - Added course-scoped Golden Evaluation Datasets (`golden` / `golden_ab`), OpenTelemetry OTLP JSON export, and real Professor Accent RSI (mining repeated verified Diff-Guard repairs with one-click promote & rollback).
- **Transactional Windows x64 Packaging & Upgrades**:
  - Delivered `Install LectureLens.exe` with interrupted-install recovery, verified pre-upgrade workspace backups (`data.before-upgrade-v*.zip`), atomic SQLite schema migrations (`v19`/`v20` → `v23`), and `--rollback` support.

## [0.2.1] - 2026-12-19
- Added MIT License and hardened cross-platform CI & release bundle packaging.

## [0.2.0] - 2026-12-18
- Initial multi-agent STEM learning workbench release: 3-tier failover, parallel Vision OCR with hallucination guard, Agentic Hybrid RAG, CodeAct SymPy sandbox, FSRS v4.5-lite adaptive exam coach, Cross-Course Study ROI, and Codex MCP stdio/HTTP server.

## [0.1.1] / [0.1.0]
- Initial desktop prototype baseline (archived on branch `archive/anna-demo`).
