<div align="center">

# LectureLens

**Local-First AI Lecture Companion & Self-Evolving Exam Coach for International Students**

**English** | [简体中文](./README.zh-CN.md)

[![CI](https://github.com/DongRunCoder/LectureLens/actions/workflows/ci.yml/badge.svg)](https://github.com/DongRunCoder/LectureLens/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](./LICENSE)
![Stack](https://img.shields.io/badge/Stack-Electron%20%7C%20React%2019%20%7C%20Go%20%7C%20Python-blue)
![AI](https://img.shields.io/badge/Models-DeepSeek%20%7C%20SiliconFlow%20%7C%20DashScope-6f42c1)
![Protocol](https://img.shields.io/badge/MCP-Codex%20CLI%20%26%20Canvas%20LMS-0ea5e9)
![Storage](https://img.shields.io/badge/Storage-Local--First%20SQLite%20WAL%2BFTS5-10b981)

</div>

**LectureLens** is a native desktop AI study workbench built for non-native English university students taking STEM, CS, and Quantitative Finance courses. It covers the entire academic loop — **live bilingual lecture captions**, **post-class PPT/PDF transcript repair & LaTeX OCR**, **verified Agentic RAG & Socratic tutoring**, **FSRS adaptive exam prep with CodeAct math verification**, and **cross-course Study ROI discovery** — while keeping all lecture recordings, slides, and API keys 100% local and encrypted on your machine.

> **Project history**: The legacy demo baseline is archived on branch `archive/anna-demo` (`v0.1.0` / `v0.1.1`).

---

## Core Capabilities

### 1. Full Lecture-to-Exam Learning Loop

| Stage | What LectureLens Does |
| :--- | :--- |
| **Pre-Class Prep** | Upload `.pdf` / `.pptx` decks to generate a 3-minute bilingual study preview and auto-inject domain terminology into the course ASR hotword glossary. |
| **In-Class Live Mode** | Main workbench + always-on-top transparent bilingual caption bar synced via SSE. Captures mic / system audio (Zoom, Teams, Panopto) into a crash-safe 5-second local audio vault (`Deepgram → local faster-whisper → offline queue`), plus 5-minute rolling outlines, Exam-Cue / DDL radar, `Alt+M` live catch-up cards, and `Alt+S` blackboard OCR. |
| **Post-Class Slide Repair** | Parses `.pdf` & `.pptx` (text, tables, speaker notes, scanned pages & dense LaTeX formulas via 4-worker parallel Vision OCR with hallucination auto-failover & SHA-256 deduplication). Aligns lecture audio to slides via monotonic DP and repairs accent-misheard terms with **Diff-Guard** (immutable `raw_text`, Critic Agent audit, one-click revert). |
| **Self-Evolving Exam Coach** | Extracts homework, past exams (including 100% scanned PDFs), and multi-week study guides into a 4D Exam Heatmap. Generates all-English mock exams (**MCQ + True/False + Calculation/Proof** with Chinese-English glossary hints), verifies solutions in a **CodeAct SymPy/NumPy sandbox**, grades answers with AI, and evolves mastery via **FSRS v4.5-lite** spaced repetition. |

### 2. Multi-Agent & Local-First Engineering Highlights

- **3-Tier Multi-Provider Failover (BYOK)**:
  - **Chat / Reasoning**: DeepSeek Official (`deepseek-chat` / `deepseek-reasoner`) → SiliconFlow (`DeepSeek-R1` bounded 45s → `DeepSeek-V3`) → Alibaba Cloud DashScope (`deepseek-v3` / `deepseek-r1`) → offline fallback.
  - **Vision / OCR**: DeepSeek Official (`deepseek-flash`) → SiliconFlow (`DeepSeek-OCR` → `Qwen2.5-VL-72B`) → DashScope (`qwen-vl-plus`) → local RapidOCR / text-only, with automatic VLM degeneration/hallucination detection.
  - **Cloud Embeddings**: SiliconFlow (`BAAI/bge-m3`, 1024-dim) / DashScope (`text-embedding-v3`) / custom OpenAI-compatible endpoint → zero-cost bilingual FTS5 fallback.
- **Agentic Hybrid RAG & Concept Graph (GraphRAG)**: Fuses cloud vector cosine similarity with SQLite FTS5 via RRF, traces prerequisite concept DAGs, executes bounded ReAct tool calls with mandatory grounded synthesis, and enforces a deterministic zero-fabrication citation verifier (`[Slide N · File.pdf]`).
- **CodeAct Python Verification Sandbox**: 4-layer isolated Python sandbox (AST pure-compute allowlist, no network/file I/O, 5-second hard kill, `SymPy` + `NumPy`) that catches LLM math hallucinations, triggers self-healing critic refinement, and verifies student symbolic/numeric answer equivalence.
- **Socratic Tutor & Long-Term Cognitive Memory**: L0→L3 non-spoiling progressive hints, automatic context compaction, persistent bilingual study preferences, and two-way FSRS mastery sync.
- **Cross-Course Study ROI Engine**: Aligns shared mathematical/algorithmic concepts across courses (e.g., RL ↔ ML ↔ Algorithms ↔ Quant Finance), ranks highest-leverage study topics by ROI, and bridges notation differences.
- **Bounded & Eval-Gated RSI Self-Evolution**: Collects real failure traces, user repair diffs, and FSRS error patterns to iteratively refine discipline `SKILL.md` profiles, bilingual rules, and CodeAct macros behind a Hard Safety Floor, budget cap, HITL approval, and one-click rollback.
- **Bidirectional MCP (Codex CLI + Canvas LMS)**: Exposes 8 read-only study/RAG/ROI tools over `--mcp-stdio` and `POST /mcp` for external coding agents like **Codex CLI**, plus read-only Canvas LMS sync (with a built-in 3-course demo sandbox).
- **AgentOps Observability & Cost Control**: Built-in Trace Inspector, 8 offline CI benchmarks + live LLM-as-a-Judge eval suite with run comparison, one-click cheat sheet / Anki CSV / professor email & Office Hour script exports, real-time DeepSeek balance lookup, and per-feature token/cache/cost ledger.

---

## Architecture

```text
apps/desktop/          Electron shell (contextIsolation/sandbox, dual windows, shortcuts, OS Keychain, loopback audio & screenshot IPC)
apps/web/              React 19 + TypeScript + Vite dual-entry UI (main workbench + floating caption overlay)
services/go-core/      Pure-Go core backend (CGO_ENABLED=0, SQLite WAL + FTS5 v4, Token/Origin auth, RAG/Exam/FSRS/Cross-Course/RSI/MCP)
services/py-worker/    Python worker (uv, PyMuPDF, python-pptx, parallel Vision OCR, SymPy/NumPy AST sandbox, optional RapidOCR & faster-whisper)
scripts/               Build, dev launcher, and three-process end-to-end smoke scripts
.github/workflows/     Cross-platform CI (Windows / macOS / Linux) and release workflows
```

---

## Quick Start

### Prerequisites
- **Node.js** 20+
- **Go** 1.24+
- **uv** (Python 3.11+ environment manager)

### Install, Test & Run

```bash
# 1. Install frontend & desktop dependencies
npm install

# 2. Sync Python worker dependencies (optional offline extras: --extra ocr --extra asr)
uv sync --extra dev --directory services/py-worker

# 3. Build all components (Web + Electron Main + Go Core)
npm run build

# 4. Run full typecheck & automated test suite (Go + Python + Web + Desktop + 3-process Smoke)
npm run typecheck
npm test

# 5. Launch the desktop app in dev mode
npm run dev
```

---

## Model & Provider Setup (BYOK)

All API keys are entered inside **Settings** in the desktop app, encrypted via your OS Keychain (Windows DPAPI / macOS Keychain / Linux Secret Service), protected by a 3-layer misplacement & log-scrubbing guard, and **never written in plaintext to disk or SQLite**.

| Provider | Role in 3-Tier Chain | Notes |
| :--- | :--- | :--- |
| **DeepSeek Official** *(Recommended)* | Tier 1 Chat, Reasoning & Vision OCR | Supports 0-Token live balance & connectivity check |
| **SiliconFlow (硅基流动)** *(Recommended)* | Tier 2 Chat/R1/OCR failover + `BAAI/bge-m3` Embeddings | 1-click presets, 0-Token catalog connectivity probe |
| **Alibaba Cloud DashScope (百炼)** *(Optional)* | Tier 3 Chat/OCR/Embedding fallback | Compatible API Key only (no AK/SK required) |
| **Cloud ASR / Canvas LMS** *(Optional)* | Real-time cloud transcription / read-only LMS sync | Graceful local offline queue & demo sandbox included |

> **Zero-Key Offline Mode**: LectureLens starts and runs cleanly even with **no API keys configured** (FTS5 bilingual search, PDF/PPTX parsing, SymPy CodeAct sandbox, FSRS tracking, CheatSheet/Anki export, and offline evals all work locally).

---

## Global Shortcuts

| Shortcut | Action |
| :--- | :--- |
| `Ctrl/Cmd + Shift + L` | Toggle always-on-top transparent bilingual caption bar |
| `Alt + 1` / `Alt + 2` / `Alt + 3` | Drop timestamped bookmark (`❓ Confused` / `⭐ Important` / `📝 DDL`) |
| `Alt + M` | Generate 2–5 min "Catch Me Up" bilingual recap card |
| `Alt + S` | Capture screen/blackboard snapshot with instant LaTeX OCR |

---

## Codex CLI MCP Integration

Connect **Codex CLI** directly to your local LectureLens knowledge base (read-only over `stdio`):

```bash
codex mcp add lecturelens -- "<path-to>/lecture-lens-core" --mcp-stdio --data-dir "<your-lecturelens-data-dir>"
```

You can copy the exact ready-to-run command and `config.toml` block from the in-app **MCP / Integrations** panel.

---

## Security & Privacy

- **Local-First Storage**: All audio chunks, slides, notes, embeddings, and traces stay on your device in SQLite (`WAL + FTS5`).
- **OS-Encrypted Secrets + Scrubbing Guard**: Keys live in OS Keychain (`safeStorage`), non-secret config fields reject accidentally pasted tokens, and all error messages/logs/usage tables mask `sk-...` / `Bearer ...` patterns.
- **Loopback Auth & Sandboxed Execution**: Go Core binds strictly to `127.0.0.1` with a per-launch random Bearer token and Origin allowlist; CodeAct executes inside an AST-restricted Python sandbox with a 5-second hard timeout.

---

## License

Released under the [MIT License](./LICENSE). © 2026 DongRunCoder.
