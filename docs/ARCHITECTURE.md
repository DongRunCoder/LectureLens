# LectureLens Technical Architecture

> **Version**: `0.2.4` · **SQLite Schema**: `v23` · **Runtime**: Electron + React 19 + Go 1.24 + Python 3.12

LectureLens is a **local-first, three-process desktop AI workbench** designed to deliver sub-second bilingual lecture assistance, verifiable STEM tutoring, and production-grade multi-agent workflows without locking student data into a cloud SaaS.

---

## 1. High-Level System Topology

```mermaid
flowchart TB
  subgraph Desktop["Electron Desktop Shell (apps/desktop + apps/web)"]
    MainWin["Main Workbench<br/>React 19 · Tailwind v4 · Radix · KaTeX"]
    OverlayWin["Floating Caption Overlay v2<br/>Anti-Flash Dual-Line · Click-Through Lock"]
    Preload["Preload Bridge (contextIsolation + sandbox)"]
    Keychain["OS Keychain (DPAPI / Keychain / Secret Service)"]
    Spool["Durable 5s Audio Spool"]
    MainWin & OverlayWin --> Preload
    Preload --> Keychain & Spool
  end

  subgraph Core["Go Core Sidecar (services/go-core · 127.0.0.1)"]
    Auth["Per-Launch Bearer Token + Origin Allowlist"]
    Live["Live ASR Router (WS / Local VAD) + Streaming SSE"]
    Router["4-Tier LLM/VLM Failover + Circuit Breaker"]
    Ctx["Context Engineering Compiler + OTel Tracer"]
    RAG["Agentic Hybrid RAG (Vector + FTS5 + GraphRAG + Reranker)"]
    WF["Durable Multi-Agent Workflow Engine (HITL + Budgets)"]
    RSI["Golden Eval Regression Gate + Real Accent RSI"]
    MCP["MCP Server (--mcp-stdio & POST /mcp · 8 Tools)"]
    DB[("SQLite WAL + FTS5 (Schema v23)<br/>Courses · Slides · Transcripts · FSRS · Traces")]
    Auth --> Live & Router & Ctx & RAG & WF & RSI
    Live & RAG & WF & RSI & MCP --> DB
  end

  subgraph Worker["Python 3.12 Worker (services/py-worker)"]
    DocParse["PyMuPDF + python-pptx + RapidOCR"]
    LocalASR["ONNX Silero VAD + faster-whisper (CPU int8)"]
    CodeAct["CodeAct AST Sandbox (SymPy / NumPy · 5s Kill)"]
  end

  subgraph Providers["BYOK Cloud & Local Loopback Models"]
    Cloud["DeepSeek · SiliconFlow · DashScope · Custom HTTPS"]
    CloudASR["Bailian / Deepgram WebSocket ASR"]
    LocalLLM["Loopback Ollama / LM Studio"]
  end

  Preload -- "HTTP / SSE / WS" --> Auth
  Core -- "Supervised Local RPC" --> Worker
  Router --> Cloud & LocalLLM
  Live --> CloudASR & LocalASR
```

---

## 2. Three-Process Lifecycle & Security Boundaries

| Process | Responsibility | Isolation & Recovery |
| :--- | :--- | :--- |
| **Electron Main & Preload** (`apps/desktop`) | Window chrome, frameless titlebar, overlay click-through (`setIgnoreMouseEvents`), global shortcuts, OS Keychain encryption, local audio spooling, ZIP backup/restore | Renderer runs with `contextIsolation: true`, `sandbox: true`, `nodeIntegration: false`, and strict CSP (`font-src 'self' data:` for local KaTeX). `SidecarManager` supervises Go Core and rotates credentials on restart. |
| **Go Core** (`services/go-core`) | Single-binary (`CGO_ENABLED=0`) local API server, SQLite WAL+FTS5 persistence, SSE/WS streaming, RAG, FSRS, durable workflows, MCP server | Binds strictly to `127.0.0.1:<ephemeral>` with a per-launch random Bearer token and Origin check. Supervises Python Worker and tears it down cleanly on exit (verified zero orphan processes). |
| **Python Worker** (`services/py-worker`) | Document parsing (`.pdf`/`.pptx`), RapidOCR, local ONNX Silero VAD + `faster-whisper` CPU int8 ASR, CodeAct math verification sandbox | Bundled as an isolated self-contained Python 3.12 runtime in Windows releases (no PyTorch, CUDA, or cuDNN bloat). Automatically restarted by Go Core on crash. |

### Credential & Privacy Guardrails
- **OS-Encrypted Secrets**: API keys are stored via Electron `safeStorage` and synced to Go Core memory over the authenticated loopback channel—never persisted in plaintext in SQLite or logs.
- **3-Layer Scrubbing Guard**: Non-secret form inputs reject pasted `sk-...` tokens; outbound error banners, trace records, and usage ledgers automatically redact secret patterns (`sk-...`, `Bearer ...`).
- **Dual-Mode Authenticated Previews**: PDF slide renders return authenticated PNGs decoded via in-memory `Blob` ObjectURLs (revoked on sheet close) under renderer CSP; PPTX decks return structured titles, LaTeX bullets, tables, speaker notes, and authenticated embedded images.

---

## 3. Decoupled Real-Time Lecture Pipeline

To keep live classroom captions responsive without risking recording loss during unstable campus Wi-Fi:

1. **Fast Lane (Sub-second Captions)**: Audio frames stream to Bailian / Deepgram WebSocket ASR or local ONNX Silero VAD + `faster-whisper` (`int8`). Go Core immediately pushes `asr_final_preview` and incremental `asr_translation_delta` / `asr_translation_final` events over SSE to both the Main Workbench and Floating Overlay v2.
2. **Durable Lane (Crash-Safe Recording)**: Independently of live captions, Electron spools audio to disk in ~5-second checkpoints (`recordingSpool.ts`). Chunks are acknowledged via SHA-256 commit records; any unsubmitted chunks survive Core crashes or app restarts and finish uploading automatically.
3. **Anti-Flash Overlay v2**: The floating window pins the previous completed EN+ZH pair above the active streaming draft/translation, offers hover opacity & font controls, and prevents lock-out under click-through mode via a global `Ctrl/Cmd + Shift + U` emergency unlock hotkey.

---

## 4. Production Agentic Engineering Pillars

### 4.1 4-Tier Failover & Circuit Breaker Routing
Every cloud route tracks failure streaks and cooldown timers in `routes_health` (visible live in **Settings** and via the sidebar status dot):
- **Chat & Reasoning**: DeepSeek Official → SiliconFlow → DashScope → Custom HTTPS OpenAI-compatible gateway (public HTTPS enforced), plus optional **loopback-only Ollama / LM Studio** for lightweight tasks (translation, quick catch-up).
- **Vision / OCR**: DeepSeek Official (`deepseek-flash`) → SiliconFlow (`Qwen3-VL-8B-Instruct` → `DeepSeek-OCR`) → DashScope (`qwen-vl-plus`) → local RapidOCR → text extraction, with automatic cutover on truncated or corrupted output.
- **Embeddings**: Cloud vectors (`BAAI/bge-m3` 1024-dim / `text-embedding-v3` / custom OpenAI-compatible) → zero-cost local bilingual FTS5 fallback.

### 4.2 Context Engineering & Streaming Architecture
- Streaming SSE endpoints cover Socratic tutoring, grounded course Q&A, and live catch-up. Streamed `content_delta` tokens (plus collapsible reasoning deltas where supported) are rendered progressively while the final verified `done` frame remains authoritative.
- A dedicated **Context Compiler** (`internal/contexteng`) enforces explicit token slot budgets across system/skill prompt, course glossary, long-term cognitive memory, retrieved evidence, and conversation history, logging clipping events and provider-reported cache hits into every trace.

### 4.3 Agentic Hybrid RAG, GraphRAG & CodeAct Verification
- **Hybrid Grounding**: Combines incremental cloud vector indexing, SQLite FTS5 with bilingual term expansion, optional cross-encoder reranking, and course prerequisite graphs (`GraphRAG`). Citations that fail verification are replaced with verified local excerpts.
- **CodeAct Python Sandbox**: Executes SymPy/NumPy verification scripts inside an AST-restricted Python worker subprocess with a 5-second hard timeout, rejecting unsafe imports (`os`, `subprocess`, filesystem/network I/O). Supported scalar answers, arithmetic, and polynomial derivatives return locally verified verdicts.

### 4.4 Durable Multi-Agent Exam Sprint (HITL + Budgets)
```mermaid
stateDiagram-v2
  [*] --> planning
  planning --> waiting_approval: Emit study plan (0 LLM calls if offline)
  waiting_approval --> retrieving: User approves / edits plan (HTTP 409 on duplicate)
  retrieving --> generating: Gather slide & transcript evidence
  generating --> verifying: Draft bilingual-glossed exam items
  verifying --> publishing: CodeAct SymPy/NumPy check
  publishing --> completed: Publish mock paper & study plan
  retrieving --> paused_recovered: Process crash / restart
  generating --> paused_recovered: Process crash / restart
  paused_recovered --> retrieving: Explicit user resume
```
- **Hard Guardrails**: Default budget caps at **25 model calls** and **\$0.15 estimated cost**; completed steps persist across budget exhaustion or process restarts (`paused_recovered`).

### 4.5 Golden Evaluation Gates, OTel Export & Real Accent RSI
- **Golden Eval**: Curated course-level regression cases replay tool usage, citation coverage, correctness, latency, and estimated cost (`golden` & `golden_ab` comparisons). Skill promotions require passing regression gates.
- **Observability**: Traces and evaluation runs export OpenTelemetry-compatible **OTLP JSON** metadata (redacted of secrets).
- **Real Professor Accent RSI**: Mines repeated user-verified Diff-Guard transcript corrections to surface real course-specific accent alias candidates, supporting one-click promotion to the course ASR glossary and one-click rollback.

### 4.6 Model Context Protocol (MCP) & Canvas LMS
- Exposes **8 read-only study tools** via `--mcp-stdio` (for Codex CLI / MCP clients) and `POST /mcp`, verified end-to-end by an in-app stdio self-test.
- Read-only Canvas LMS integration fetches full paginated courses, assignments, and deadlines (plus a 3-course demo fixture).

---

## 5. Persistence, Safe Upgrades & Verified Load Profile

### SQLite WAL + FTS5 (`v23`) & Transactional Releases
- Schema upgrades automatically generate a verified pre-upgrade archive (`data.before-upgrade-v*.zip`, excluding `models/` and `cache/`) alongside the workspace before executing atomic single-transaction migrations.
- The Windows installer (`Install LectureLens.exe`) supports interrupted-install recovery and `--rollback` to a retained compatible binary without deleting user study data.

### Verified Local Concurrency Profile (`v0.2.4`)
Measured via `node scripts/test-sprint-recovery.mjs --stress` on Windows x64 against **real Go Core, real SQLite v23, and real Python Worker** (using a loopback mock LLM fixture; timings reflect local engine overhead and exclude external cloud latency):

| Workload | Samples | P50 | P95 | Max |
| :--- | ---: | ---: | ---: | ---: |
| Hybrid RAG Retrieval (12 concurrent readers across 3 courses) | 1,200 | 5 ms | 15 ms | 25 ms |
| Streaming Catch-Up SSE First Content Chunk | 1,200 | 3 ms | 11 ms | 17 ms |
| Streaming Catch-Up SSE Full Response | 1,200 | 19 ms | 33 ms | 63 ms |
| End-to-End Exam Sprint (3 concurrent workflows, 36 CodeAct checks, 409 guard) | 12 | 4,020 ms | 4,047 ms | 4,047 ms |
