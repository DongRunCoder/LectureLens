# Changelog

All notable changes to **LectureLens** are documented in this file.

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
