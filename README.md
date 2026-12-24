<div align="center">

# LectureLens

**Local-First AI Lecture Companion & Self-Evolving Exam Coach for International Students**

*Real-time bilingual captions · Diff-Guard slide-aligned transcript repair · Agentic Hybrid RAG & GraphRAG · CodeAct SymPy math verification · Durable HITL multi-agent exam sprints · Codex MCP*

**English** | [简体中文](./README.zh-CN.md)

[![CI](https://github.com/DongRunCoder/LectureLens/actions/workflows/ci.yml/badge.svg)](https://github.com/DongRunCoder/LectureLens/actions/workflows/ci.yml)
[![Release](https://img.shields.io/badge/Release-v0.3.2-2563eb)](https://github.com/DongRunCoder/LectureLens/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](./LICENSE)
![Platform](https://img.shields.io/badge/Platform-Windows%20%7C%20macOS%20%7C%20Linux-475569)
![Stack](https://img.shields.io/badge/Stack-Electron%20%7C%20React%2019%20%7C%20Go%20%7C%20Python-0ea5e9)
![Storage](https://img.shields.io/badge/Storage-Local--First%20SQLite%20WAL%2BFTS5-10b981)
![Protocol](https://img.shields.io/badge/MCP-Codex%20CLI%20%26%20Canvas%20LMS-7c3aed)

[Why LectureLens](#why-lecturelens) · [Screenshots](#visual-showcase) · [Architecture](#architecture--agentic-engineering) · [Benchmarks](#verified-local-performance-v030) · [Quick Start](#quick-start) · [MCP](#codex-cli-mcp-integration)

<br />

<img src="./docs/screenshots/01-review-workbench-light.png" alt="LectureLens v0.3.0 Viewport-Locked 3-Column Review Workbench" width="96%" />

*macOS-craft Light & Dark desktop workbench: viewport-locked 3-column independent-scroll post-class review with structured KaTeX handouts, Diff-Guard accent repair, and bilingual translations.*

</div>

---

## Why LectureLens?

Non-native English students in STEM, CS, and Quantitative Finance courses struggle with fast lectures, unfamiliar accents, formula-heavy slides, and high-stakes finals—while generic cloud chat wrappers hallucinate equations, drop audio on campus Wi-Fi, and lock study files in SaaS silos.

| Student & Engineering Pain Point | How LectureLens Solves It |
| :--- | :--- |
| **Fast lectures & heavy accents** | Always-on-top translucent **Floating Caption Overlay v2** with dual-line anti-flash EN+ZH subtitles, click-through lock (`Ctrl/Cmd+Shift+U` emergency unlock), cross-tab persistent recording with zero-billing pause/resume, `Alt+M` instant 3-minute **"Catch Me Up"** recap, and **Diff-Guard** slide-aligned accent repair (original `raw_text` stays immutable). |
| **Dense math PDFs & scanned exams** | Two-stage fast `.pdf` / `.pptx` ingest + 4-worker concurrent Vision OCR pool with >25-page CNY cost confirmation (full cloud / page range / offline **RapidOCR**), manual per-page HD rescan, Beamer overlay folding, structured Page Study & AI Chapter Summary views, and authenticated PNG / structured PPTX side-drawer previews. |
| **Hallucinated AI math & citations** | **Agentic Hybrid RAG + GraphRAG + optional Reranker** verifies every citation against local course files; **CodeAct** executes SymPy/NumPy checks inside an AST-restricted Python sandbox (5s hard timeout) to verify arithmetic and polynomial calculations locally. |
| **Scattered keys, hidden costs & cloud lock-in** | **Provider-Centric Credential Center** (same-vendor key reuse, named Profiles, encrypted `.llconfig` import/export, `.env.local` sync), **Full-Stack Usage & Monthly Budget Guard** (all cloud/local service cards, CNY/USD toggle, local-midnight ledger, background-only hard cap), **4-tier failover routing** with circuit breakers + loopback **Ollama / LM Studio** + **Zero-Key Offline Mode**. |
| **Uncontrolled multi-agent loops** | **Durable SQLite-backed Exam Sprint workflow** pauses at Human-in-the-Loop approval (`waiting_approval`), survives crashes (`paused_recovered`), enforces hard call/cost caps (25 calls / \$0.15 default), and exports **OpenTelemetry OTLP JSON** traces. |

---

## Visual Showcase

| **Immersive 2-Pane Live Classroom Workspace (Light)** | **Full-Stack API Usage & Monthly Spend-Guard Center (Light)** |
| :---: | :---: |
| <img src="./docs/screenshots/07-live-workspace-light.png" alt="Immersive 2-Pane Live Classroom Workspace" width="100%" /> | <img src="./docs/screenshots/06-usage-budget-center-light.png" alt="Full-Stack API Usage and Monthly Spend-Guard Center" width="100%" /> |
| **Exam Coach & Durable HITL Multi-Agent Sprint (Dark)** | **Provider-Centric Credential Center & Profiles (Dark)** |
| <img src="./docs/screenshots/02-exam-sprint-dark.png" alt="Exam Coach and Durable HITL Multi-Agent Sprint" width="100%" /> | <img src="./docs/screenshots/04-settings-routing-dark.png" alt="Provider-Centric Credential Center and Profiles" width="100%" /> |
| **AgentOps · 8 Offline CI Benchmarks (100%) & Golden Eval (Light)** | **Floating Bilingual Caption Overlay v2 & AI Catch-Up** |
| <img src="./docs/screenshots/03-agentops-observability-light.png" alt="AgentOps Benchmarks and Golden Eval" width="100%" /> | <img src="./docs/screenshots/05-floating-overlay-v2.png" alt="Floating Bilingual Caption Overlay v2 and AI Catch-Up" width="100%" /> |

---

## Core Capabilities

### 1. End-to-End Lecture-to-Exam Learning Loop

| Stage | Capabilities |
| :--- | :--- |
| **Pre-Class Prep** | Upload `.pdf` / `.pptx` decks to generate a 3-minute bilingual study preview and auto-extract domain terminology into the course ASR hotword glossary. |
| **In-Class Live Mode** | Selectable real-time ASR (`bailian`, `deepgram`, `local_vad`, `auto`) with decoupled SSE sentence previews & streaming translation alongside crash-safe ~5-second local audio checkpoints. Drop timestamped bookmarks (`Alt+1/2/3`), summon `Alt+M` catch-up cards, or capture blackboard equations (`Alt+S`). |
| **Post-Class Repair** | Monotonic DP slide-audio alignment + **Diff-Guard** accent repair (immutable `raw_text`, Critic Agent verification, one-click accept/revert, per-sentence audio replay). Repeated accepted corrections feed the course vocabulary via **real Professor Accent RSI**. |
| **Self-Evolving Exam Coach** | Extracts homework, past exams (including pure scanned PDFs), and review guides into a 4D Exam Heatmap. Generates all-English mock exams (**MCQ + True/False + Calculation/Proof** with bilingual glossary hints), verifies solutions via **CodeAct**, and schedules retention with **FSRS v4.5-lite**. |
| **Cross-Course Study ROI** | Detects shared math/algorithm foundations across courses (e.g., ML ↔ Linear Algebra ↔ Algorithms ↔ Quant Finance), ranks highest-leverage concepts by ROI, and bridges notation differences. |

### 2. Production Agentic Engineering Highlights

- **4-Tier Model Failover & Circuit Breakers**: Configurable routing across DeepSeek Official, SiliconFlow, Alibaba Cloud DashScope, and custom public HTTPS OpenAI-compatible endpoints, plus optional loopback-only Ollama / LM Studio for lightweight tasks—with live cooldown monitoring in `routes_health`.
- **Context Engineering & Streaming**: Progressive SSE streaming (with abort and collapsible reasoning chains) across Socratic Tutor, Grounded Q&A, and Catch-Up, backed by explicit token slot budgets, clipping telemetry, and provider cache-hit accounting.
- **Durable Multi-Agent Workflows (HITL)**: Exam sprints checkpoint every stage in SQLite (`v30`), pause for user plan approval (HTTP 409 duplicate-approval guard), recover gracefully after crashes (`paused_recovered`), and enforce hard call/cost ceilings alongside persistent monthly background spend caps.
- **Golden Eval Gates & OTel Observability**: Replay curated course Golden Datasets (`golden` / `golden_ab`) across tool trajectory, citations, correctness, latency, and cost; require regression checks before Skill promotion; export **OTLP JSON** metadata for traces and eval runs.
- **Native Desktop Craft & Viewport-Locked Split Workbenches**: Frameless custom TitleBar, collapsible Sidebar with unified Course Switcher, `Ctrl/Cmd+K` Command Palette, 3-step First-Launch Wizard, independent-scroll 2-pane Live & 3-pane Review layouts (`@container` responsive), custom shortcut remapping, Light/Dark/System themes, and local KaTeX typesetting.

> Deep-dive technical documentation: **[docs/ARCHITECTURE.md](./docs/ARCHITECTURE.md)** · Release history: **[CHANGELOG.md](./CHANGELOG.md)**

---

## Architecture & Agentic Engineering

```mermaid
flowchart LR
  UI["Electron + React 19<br/>Tailwind v4 · Radix · KaTeX<br/>Workbench + Overlay v2"]
  Core["Go Core (127.0.0.1)<br/>SQLite WAL+FTS5 v30 · SSE/WS<br/>RAG · FSRS · Workflows · MCP"]
  Py["Python 3.12 Worker<br/>PyMuPDF · python-pptx · RapidOCR<br/>ONNX VAD · faster-whisper · SymPy"]
  LLM["BYOK 4-Tier Cloud + Local<br/>DeepSeek · SiliconFlow · DashScope<br/>Custom HTTPS · Loopback Ollama"]

  UI <-- "Bearer + Origin Auth" --> Core
  Core <-- "Supervised Local RPC" --> Py
  Core --> LLM
```

```text
apps/desktop/          Electron shell (contextIsolation/sandbox, dual windows, shortcuts, OS Keychain, audio spool)
apps/web/              React 19, TypeScript, Vite, Tailwind v4, Radix UI, Lucide, local KaTeX (workbench & overlay v2)
services/go-core/      Go 1.24+, SQLite WAL+FTS5 v30, WS/SSE streaming, Hybrid RAG, FSRS, Durable Workflows, Golden Eval, RSI, MCP
services/py-worker/    Python 3.12+, PyMuPDF, python-pptx, RapidOCR, ONNX Silero VAD, faster-whisper (int8), CodeAct AST sandbox
scripts/               Cross-platform build, smoke & stress harness, transactional Windows x64 packager & upgrade tests
docs/                  Architecture deep-dive and real UI screenshots
.github/workflows/     Windows / macOS / Linux CI and automated Release pipelines
```

---

## Verified Local Performance (`v0.3.0`)

Measured on Windows x64 via `node scripts/test-sprint-recovery.mjs --stress` running **real Go Core, real SQLite v30, and real Python Worker** across 3 courses (12 concurrent reader clients + 3 concurrent exam-sprint clients with duplicate-approval HTTP 409 assertions and 36 CodeAct math checks):

| Workload | Samples | P95 |
| :--- | ---: | ---: |
| Hybrid RAG Retrieval | 1,200 | 25 ms |
| Streaming Catch-Up SSE First Content Chunk | 1,200 | 16 ms |
| Streaming Catch-Up SSE Full Response | 1,200 | 45 ms |
| End-to-End Multi-Agent Exam Sprint | 12 | 3,551 ms |

*Disclosure: Stress timings use a local loopback model fixture to isolate engine latency and exclude external cloud inference time, network jitter, and provider billing.*

**Automated Verification Gate**: Go Core (24 test packages / 520+ tests) · Python Worker (62 pytest cases) · Web UI (18 Vitest files / 86 tests) · Electron Desktop (36 tests) · Three-process crash-recovery & content-pipeline smoke + clean-profile Windows installer E2E & `v19 → v30` upgrade verification.

---

## Quick Start

### Option 1 · Install on Windows x64 (Zero-Friction)

1. Download `lecture-lens-windows-x64.zip` from **[Releases](https://github.com/DongRunCoder/LectureLens/releases)** and extract the full archive.
2. Run **`Install LectureLens.exe`** to install for the current user (`%LOCALAPPDATA%\Programs\LectureLens`) with a Start Menu shortcut—or launch `app\LectureLens.exe` directly.
3. Study data is stored separately under `%APPDATA%\LectureLens\data`.

> **Self-Contained Offline Runtime**: The Windows build bundles Electron, Go Core, Python 3.12, **RapidOCR**, **ONNX Silero VAD**, and CPU `int8` **`faster-whisper`** (excluding PyTorch, CUDA, cuDNN, and speech weights to keep the package lean). Download Whisper weights on demand inside **Settings → Local Model Center** for offline transcription.

<details>
<summary><strong>Transactional Upgrades, Pre-Upgrade Backups & Rollback (Windows)</strong></summary>

- Close LectureLens and any connected MCP clients before upgrading over an existing installation.
- On schema migration, LectureLens automatically creates a verified `data.before-upgrade-v*.zip` archive beside your workspace (excluding `models/` and `cache/`) before migrating SQLite in a single transaction.
- Interrupted installations resume cleanly by re-running the new installer with the same destination and data paths.
- To roll back binaries while keeping your study data intact, run in PowerShell from the extracted release folder:
  ```powershell
  & '.\Install LectureLens.exe' --silent --destination '<installation folder>' --rollback
  ```
  *(Pass `--data-dir '<profile>\data'` if using a custom data directory.)*

</details>

### Option 2 · Build & Run from Source (Windows / macOS / Linux)

**Prerequisites**: Node.js `22.22.2+` (22.x LTS) · Go `1.24+` · `uv` with Python `3.12+`

```bash
# 1. Install frontend & desktop dependencies
npm ci

# 2. Sync Python Worker dependencies (add --extra ocr --extra asr for local OCR/Whisper)
uv sync --locked --extra dev --directory services/py-worker

# 3. Build Web, Electron Main, and Go Core
npm run build

# 4. Run typecheck and all 5 automated test suites
npm run typecheck
npm test

# 5. Start the desktop app in development mode
npm run dev
```

*(On Windows x64, run `npm run package:windows` and `npm run test:windows-package` to build and verify a clean-profile release ZIP.)*

---

## Model Providers (BYOK) & Zero-Key Offline Mode

Configure optional API keys inside **Settings**—encrypted via OS Keychain (Windows DPAPI / macOS Keychain / Linux Secret Service) and never written in plaintext to SQLite or logs.

| Provider | Role | Notes |
| :--- | :--- | :--- |
| **DeepSeek Official** *(Recommended)* | Tier 1 Chat & Reasoning (`deepseek-chat` / `deepseek-reasoner`) | 0-Token live balance & connectivity probe |
| **SiliconFlow** *(Recommended)* | Tier 2 Chat / Vision OCR + `BAAI/bge-m3` Embeddings & Reranker | 1-click preset, single-key reuse & 0-Token catalog check |
| **Alibaba Cloud DashScope** *(Optional)* | Tier 3 Chat / Qwen-VL Vision OCR / Embedding & Bailian Fun-ASR | OpenAI-compatible API key only (no AK/SK); single-key reuse |
| **Custom HTTPS / Local Ollama** | Tier 4 / Local lightweight routing | Public HTTPS custom gateway or loopback Ollama / LM Studio |
| **Bailian / Deepgram ASR · Canvas LMS** | Live cloud captions / Read-only LMS sync | Graceful local spool & 3-course Canvas demo included |

> **Zero-Key Offline Mode**: LectureLens launches and works cleanly with **zero API keys**—PDF/PPTX parsing, RapidOCR, bilingual SQLite FTS5 search, SymPy CodeAct sandbox, FSRS scheduling, Cheat Sheet / Anki CSV exports, and all 8 offline benchmarks run 100% locally.

---

## Global Shortcuts

| Shortcut | Action |
| :--- | :--- |
| `Ctrl/Cmd + K` | Open global Command Palette (jump views, courses, actions) |
| `Ctrl/Cmd + Shift + L` | Toggle always-on-top Floating Bilingual Caption Overlay v2 |
| `Ctrl/Cmd + Shift + U` | Emergency unlock for overlay click-through mode |
| `Alt + 1` / `Alt + 2` / `Alt + 3` | Drop timestamped bookmark (`❓ Confused` / `⭐ Important` / `📝 DDL`) |
| `Alt + M` | Generate 2–5 min **"Catch Me Up"** bilingual recap card |
| `Alt + S` | Capture blackboard / screen snapshot with instant LaTeX OCR |

---

## Codex CLI MCP Integration

Connect **Codex CLI** (or any stdio/HTTP MCP client) directly to your local LectureLens knowledge base via **8 read-only study tools**:

```bash
codex mcp add lecturelens -- "<path-to>/lecture-lens-core" --mcp-stdio --data-dir "<your-lecturelens-data-dir>"
```

Copy the exact OS-specific command and `config.toml` block—and run a live stdio handshake test—inside the in-app **MCP & Ecosystem** panel.

---

## Security, Privacy & Local Backup

- **Local-First Storage**: Audio recordings and slides stay as local files; study records, indexes, FSRS schedules, and traces live in SQLite (`WAL + FTS5`, schema `v30`). Data is sent to external providers only when you invoke configured cloud features.
- **3-Layer Secret Protection**: OS Keychain storage (`safeStorage`), misplacement rejection on non-secret fields, and automatic redaction of `sk-...` / `Bearer ...` patterns across logs, traces, and OTLP exports.
- **Hardened Boundaries**: Electron runs with `contextIsolation: true`, `sandbox: true`, and strict CSP; Go Core binds strictly to `127.0.0.1` with a per-launch Bearer token and Origin check; CodeAct executes in an AST-restricted Python sandbox with a 5-second hard timeout.
- **Safe ZIP Backup & Restore**: Create or restore full workspace ZIP backups from **Settings** (excluding `models/` and `cache/`). Restore validates in a staging directory first and retains your prior workspace for one-click recovery.

<details>
<summary><strong>Schema Migration & Legacy History Notes</strong></summary>

- Current source version: **`0.3.2`** · SQLite schema **`v30`** (inspect live runtime capabilities via `GET /api/v1/system/status`).
- Upgrading from early schemas (`v5` / `v7` / `v8`): legacy unattributed vector caches are cleared cleanly while preserving all source slides/transcripts (rebuild cloud vectors from **AI Tutor & Graph**); repaired transcript approvals are version-bound per revision; cross-course transfer hints are tracked independently per course.
- The original demo baseline is archived on branch `archive/anna-demo` (`v0.1.0` / `v0.1.1`).

</details>

---

## License

Released under the [MIT License](./LICENSE). © 2026 DongRunCoder.

If LectureLens helps you survive fast English lectures or inspires your local-first multi-agent architecture, consider giving it a ⭐ on GitHub!
