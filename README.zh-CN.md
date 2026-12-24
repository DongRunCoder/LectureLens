<div align="center">

# LectureLens

**面向留学生的本地优先 AI 课堂学习助手与自进化备考教练**

*实时双语悬浮字幕 · Diff-Guard 课件对齐与口音精修 · Agentic 混合 RAG 与前置图谱 · CodeAct SymPy 数学验算 · 可断点续跑的多 Agent 期末冲刺 · Codex MCP*

[English](./README.md) | **简体中文**

[![CI](https://github.com/DongRunCoder/LectureLens/actions/workflows/ci.yml/badge.svg)](https://github.com/DongRunCoder/LectureLens/actions/workflows/ci.yml)
[![Release](https://img.shields.io/badge/Release-v0.3.2-2563eb)](https://github.com/DongRunCoder/LectureLens/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](./LICENSE)
![Platform](https://img.shields.io/badge/Platform-Windows%20%7C%20macOS%20%7C%20Linux-475569)
![Stack](https://img.shields.io/badge/Stack-Electron%20%7C%20React%2019%20%7C%20Go%20%7C%20Python-0ea5e9)
![Storage](https://img.shields.io/badge/Storage-Local--First%20SQLite%20WAL%2BFTS5-10b981)
![Protocol](https://img.shields.io/badge/MCP-Codex%20CLI%20%26%20Canvas%20LMS-7c3aed)

[为什么做 LectureLens](#为什么做-lecturelens) · [界面效果](#界面效果一览) · [系统架构](#系统架构与-agent-工程) · [实测指标](#实测性能与稳定性v030) · [快速开始](#快速开始) · [Codex MCP](#接入-codex-climcp)

<br />

<img src="./docs/screenshots/01-review-workbench-light.png" alt="LectureLens v0.3.0 课后精修三栏独立滚动工作台" width="96%" />

*全新 macOS 质感浅色/深色桌面工作台：视口锁定三栏独立滚动课后精修、结构化 KaTeX 讲义排版与右侧 Diff-Guard 口音纠偏和双语对照。*

</div>

---

## 为什么做 LectureLens

海外全英文理工科、CS 与商科定量课程节奏极快，教授口音重、PPT 公式密集、期末复习资料零散；而普通套壳聊天工具往往在数学推导上产生幻觉、校园网断连丢录音，并把个人课件锁在云端 SaaS 中。

| 留学生与工程痛点 | LectureLens 的真实解法 |
| :--- | :--- |
| **语速快、口音重、走神就跟不上** | 置顶毛玻璃 **悬浮双语字幕条 v2**（双行防闪烁中英字幕、防死锁点击穿透 + `Ctrl/Cmd+Shift+U` 紧急解锁）、跨页切换不中断的持久化录音与暂停零计费、`Alt+M` 一键回溯近 3 分钟 **「刚才漏听了什么」**、课后 **Diff-Guard** 对齐课件修正口音误词（原始 `raw_text` 永久不可篡改）。 |
| **密集公式 PPT 与纯扫描真题难整理** | `.pdf` / `.pptx` 两阶段极速入库 + 4 并发 Vision OCR 队列，超 25 页提供人民币预估确认弹窗（全量并发 / 指定页码 / 零费用离线 **RapidOCR**），支持暂停续跑、单页高清重扫、Beamer 渐进帧折叠、结构化「本页精读 / 整课章节总结」与双模原页侧抽屉核对。 |
| **AI 做题爱编公式、引用张冠李戴** | **Agentic 混合 RAG + GraphRAG + 可选精排** 严格核验本地证据来源；**CodeAct** 在 AST 受限 Python 沙盒（5 秒超时强杀）内用 SymPy/NumPy 独立验算标量答案、基本算术与单变量多项式求导。 |
| **多平台密钥零散、账单不透明与单点波动** | **集中式服务商凭据中心**（同厂商 Key 一键复用、命名 Profile、密码加密 `.llconfig` 导入导出、`.env.local` 同步）、**全栈 API 用量与月度硬预算中心**（全部云端/本地独立卡片、人民币/美元切换、本地午夜账本、后台批任务硬预算保护）、**四级容灾路由** + 回环 **Ollama / LM Studio** + **零 Key 纯离线可用**。 |
| **多 Agent 失控烧钱、崩溃重头跑** | SQLite 持久化的 **期末冲刺多 Agent 工作流** 先出规划等待 **HITL 人工审批**（并发审批 HTTP 409 防重），崩溃重启自动恢复为 `paused_recovered`，硬性限制调用次数与费用上限（默认 25 次 / \$0.15），并支持 **OpenTelemetry OTLP JSON** 导出。 |

---

## 界面效果一览

| **沉浸式双栏课堂实时工作区（浅色）** | **全栈 API 用量、余额与月度硬预算中心（浅色）** |
| :---: | :---: |
| <img src="./docs/screenshots/07-live-workspace-light.png" alt="沉浸式双栏课堂实时工作区" width="100%" /> | <img src="./docs/screenshots/06-usage-budget-center-light.png" alt="全栈 API 用量与月度硬预算中心" width="100%" /> |
| **自进化考点预测与多 Agent 期末冲刺 HITL 审批（深色）** | **集中式服务商凭据中心、命名 Profile 与密钥托管（深色）** |
| <img src="./docs/screenshots/02-exam-sprint-dark.png" alt="考点预测与多 Agent 期末冲刺工作流" width="100%" /> | <img src="./docs/screenshots/04-settings-routing-dark.png" alt="集中式服务商凭据中心与 Profile 管理" width="100%" /> |
| **AgentOps · 8 项离线基准 100% 与黄金评测台（浅色）** | **置顶透明双语悬浮字幕条 v2 与近 3 分钟 AI 救场** |
| <img src="./docs/screenshots/03-agentops-observability-light.png" alt="AgentOps 评测台与黄金数据集" width="100%" /> | <img src="./docs/screenshots/05-floating-overlay-v2.png" alt="置顶双语悬浮字幕条 v2 与 AI 救场" width="100%" /> |

---

## 核心能力

### 1. 课前—课中—课后—备考全链路闭环

| 阶段 | 核心能力 |
| :--- | :--- |
| **课前双语预热** | 上传 `.pdf` / `.pptx` 课件（超长复习课件自动全文档分层采样），生成 3 分钟中英双语导学，并自动提取专业术语注入课程 ASR 热词库。 |
| **课中低打扰听课** | 实时 ASR 支持切换 `bailian` / `deepgram` / `local_vad` / `auto`，句末预览与流式译文通过 SSE 独立推送；音频按约 5 秒分片本地持久化落盘，断网或重启后自动续传。配合 `Alt+1/2/3` 书签、`Alt+M` 救场卡与 `Alt+S` 黑板公式截屏 OCR。 |
| **课后课件精修** | 单调 DP 实现音画与 PPT 页码对齐，**Diff-Guard** 结合课程术语精准纠偏口音误识别词（保留原音按句回听、Critic Agent 复核、一键采纳/还原）。重复采纳的修正通过 **零 Token 教授口音 RSI** 自动反哺下节课实时热词。 |
| **自进化备考教练** | 增量抽取作业、往年真题（含纯扫描 PDF）与复习提纲构建四维全溯源考点热力图，生成带双语术语提示的全英文模拟卷（**选择 + 判断 + 计算/推导大题**），结合 **CodeAct 验算** 与 **FSRS v4.5-lite** 自适应复习调度。 |
| **跨课程 Study ROI** | 自动发现多门课之间的同源数学/算法核心（如 ML ↔ 线性代数 ↔ 算法 ↔ 金融计量），按综合权重与掌握缺口排序最高性价比复习节点，并桥接跨课符号差异。 |

### 2. 生产级 Agent 与桌面工程亮点

- **四级多厂商容灾与熔断器**：覆盖 DeepSeek 官方、硅基流动、阿里云百炼、自定义公网 HTTPS 网关及回环 Ollama / LM Studio，端点冷却状态实时呈现在 `routes_health` 与侧边栏健康指示灯中。
- **上下文工程与流式体验**：导师、课程问答与课堂救场全面支持 SSE 流式输出（可随时中断、折叠展示推理思考链），显式计量槽位 Token 预算、裁剪记录与服务商缓存命中率。
- **可断点续跑的 HITL 多 Agent 工作流**：期末冲刺流水线（`Planner → 人工审批 → Retriever → Author → CodeAct 验算 → Coach`）逐步落盘 SQLite (`v30`)，支持崩溃续跑，配合持久化月度后台硬预算保护（绝不中断课上实时字幕与翻译）。
- **黄金集回归门禁与 OTel 可观测**：支持将真实提问/轨迹一键沉淀为课程黄金用例，开展 `golden` / `golden_ab` 四维回归对比（Skill 晋升前强制门禁）并导出标准 **OTLP JSON**。
- **原生桌面打磨与沉浸式多栏工作区**：无边框自定义标题栏、可折叠侧边栏 + 统一全局课程切换器、`Ctrl/Cmd+K` 全局命令面板、3 步首次启动引导向导、视口锁定独立滚动的课堂双栏与精修三栏（`@container` 自适应断点）、快捷键自定义与冲突提示、浅色/深色/跟随系统三态与本地打包 KaTeX 渲染。

> 完整架构与模块设计解析见 **[docs/ARCHITECTURE.md](./docs/ARCHITECTURE.md)** · 版本更新记录见 **[CHANGELOG.md](./CHANGELOG.md)**

---

## 系统架构与 Agent 工程

```mermaid
flowchart LR
  UI["Electron + React 19<br/>Tailwind v4 · Radix · KaTeX<br/>主工作台 + 悬浮字幕条 v2"]
  Core["Go Core (127.0.0.1)<br/>SQLite WAL+FTS5 v30 · SSE/WS<br/>RAG · FSRS · 工作流 · MCP"]
  Py["Python 3.12 Worker<br/>PyMuPDF · python-pptx · RapidOCR<br/>ONNX VAD · faster-whisper · SymPy"]
  LLM["四级云端容灾 + 本机模型<br/>DeepSeek · 硅基流动 · 百炼<br/>自定义 HTTPS · 回环 Ollama"]

  UI <-- "Bearer + Origin 鉴权" --> Core
  Core <-- "受托管本地 RPC" --> Py
  Core --> LLM
```

```text
apps/desktop/          Electron 安全桌面壳（contextIsolation/sandbox、双窗口、全局快捷键、OS 钥匙串、录音持久化）
apps/web/              React 19、TypeScript、Vite、Tailwind v4、Radix UI、Lucide、本地 KaTeX（工作台与悬浮字幕条 v2）
services/go-core/      Go 1.24+、SQLite WAL+FTS5 v30、WS/SSE 流式推送、混合 RAG、FSRS、多 Agent 工作流、黄金评测、RSI 与 MCP
services/py-worker/    Python 3.12+、PyMuPDF、python-pptx、RapidOCR、ONNX Silero VAD、faster-whisper (int8)、CodeAct AST 沙盒
scripts/               构建、三进程冒烟与并发压测、Windows x64 事务型打包与升级验收脚本
docs/                  技术架构深度文档与真实高清产品截图
.github/workflows/     Windows / macOS / Linux 三平台 CI 与自动 Release 流水线
```

---

## 实测性能与稳定性（`v0.3.0`）

在 Windows x64 上通过 `node scripts/test-sprint-recovery.mjs --stress` 驱动 **真实 Go Core、真实 SQLite v30 与真实 Python Worker**，在三门课程上并发运行 12 个读取客户端与 3 个冲刺工作流客户端（含并发审批 HTTP 409 防重断言与 36 题 CodeAct 验算）：

| 测量项 | 样本数 | P95 |
| :--- | ---: | ---: |
| 混合 RAG 检索 | 1,200 | 25 ms |
| 救场流式 SSE 首段正文 | 1,200 | 16 ms |
| 救场流式 SSE 完整响应 | 1,200 | 45 ms |
| 端到端多 Agent 期末冲刺 | 12 | 3,551 ms |

*说明：压测采用本机回环模拟模型以隔离引擎本身开销，不包含外部云厂商推理时延、公网波动或费用。*

**全仓自动化验证门禁**：Go Core（24 个测试包 / 520+ 测试用例）· Python Worker（62 个 pytest 用例）· Web 前端（18 个测试文件 / 86 用例）· Desktop 主进程（36 用例）· 三进程强杀恢复与内容管线冒烟 + Windows 空白目录安装版 E2E 与 `v19 → v30` 升级回滚实测。

---

## 快速开始

### 方式一 · 安装 Windows x64 发行版（推荐，零门槛）

1. 前往 **[Releases](https://github.com/DongRunCoder/LectureLens/releases)** 下载 `lecture-lens-windows-x64.zip` 并完整解压。
2. 双击运行 **`Install LectureLens.exe`**，安装至当前用户的 `%LOCALAPPDATA%\Programs\LectureLens` 并自动创建开始菜单快捷方式（也可直接运行解压目录中的 `app\LectureLens.exe`）。
3. 学习资料独立存放在 `%APPDATA%\LectureLens\data`，覆盖升级与回滚均不删数据。

> **内置精简离线运行时**：Windows 安装包已自带 Electron、Go Core、Python 3.12、**RapidOCR**、**ONNX Silero VAD** 与 CPU `int8` 版 **`faster-whisper`**（刻意剔除 PyTorch、CUDA、cuDNN 与语音权重以保持精简）。离线转写前可在 **设置 → 本地离线模型中心** 按需一键下载 Whisper 模型（支持断点续传与 SHA-256 校验）。

<details>
<summary><strong>事务型升级、自动备份与一键回滚说明（Windows）</strong></summary>

- 覆盖安装前请先退出 LectureLens 及连接同一工作区的 MCP 客户端。
- 首次启动遇到数据库结构升级时，应用会先在工作区同级生成已校验的 `data.before-upgrade-v*.zip`（排除 `models/` 与 `cache/`），再在单个 SQLite 事务内原子迁移。
- 安装中断后，只需用相同安装目录和资料目录重新运行新版安装器即可无缝续装。
- 如需切回保留的兼容程序版本（完整保留当前数据），退出应用后在解压目录执行 PowerShell：
  ```powershell
  & '.\Install LectureLens.exe' --silent --destination '<安装目录>' --rollback
  ```
  *（自定义资料路径请补加 `--data-dir '<资料目录>\data'`。）*

</details>

### 方式二 · 从源码构建、测试与运行（Windows / macOS / Linux）

**环境要求**：Node.js `22.22.2+`（22.x LTS）· Go `1.24+` · `uv` 与 Python `3.12+`

```bash
# 1. 安装前端与桌面端依赖
npm ci

# 2. 同步 Python Worker 依赖（如需本地 OCR/Whisper 离线能力，附加 --extra ocr --extra asr）
uv sync --locked --extra dev --directory services/py-worker

# 3. 构建全部组件（Web + Electron Main + Go Core）
npm run build

# 4. 运行类型检查与全量五套自动化测试
npm run typecheck
npm test

# 5. 启动桌面开发模式
npm run dev
```

*（在 Windows x64 构建机上运行 `npm run package:windows` 与 `npm run test:windows-package` 即可构建并实机验证完整发行包。）*

---

## 模型与密钥配置（BYOK）及零 Key 离线模式

所有 API Key 均在桌面端 **设置** 页面按需填写，使用操作系统钥匙串（Windows DPAPI / macOS Keychain / Linux Secret Service）加密保管，**绝不以明文写入磁盘、SQLite 或日志**。

| 服务商 | 定位 | 说明 |
| :--- | :--- | :--- |
| **DeepSeek 官方** *（推荐）* | 一级对话与深度推理（`deepseek-chat` / `deepseek-reasoner`） | 支持 0-Token 实时余额查询与连通测试 |
| **硅基流动 SiliconFlow** *（推荐）* | 二级对话/视觉 OCR 容灾 + `BAAI/bge-m3` 向量与精排 | 内置一键预设、同厂商 Key 复用与 0-Token 模型目录探测 |
| **阿里云百炼 DashScope** *（可选）* | 三级对话 / Qwen-VL 并发视觉 OCR / 向量与百炼 Fun-ASR | 仅需 OpenAI 兼容 API Key（不收集 AK/SK），同 Key 一键复用 |
| **自定义 HTTPS / 本机 Ollama** | 四级网关或本机轻量路由 | 公网 HTTPS 兼容网关或仅回环访问的 Ollama / LM Studio |
| **百炼 / Deepgram ASR · Canvas LMS** | 实时云端听写 / LMS 只读同步 | 未配置时自动启用本地录音缓冲队列与三门课演示沙盒 |

> **零 Key 纯离线可用**：不配置任何 API Key 也可开箱启动——`.pdf`/`.pptx` 解析、RapidOCR、双语 FTS5 本地检索、SymPy CodeAct 计算沙盒、FSRS 复习追踪、Cheat Sheet / Anki CSV 导出以及 8 项离线评测基准全部 100% 本地运行。

---

## 全局快捷键

| 快捷键 | 功能 |
| :--- | :--- |
| `Ctrl/Cmd + K` | 唤起全局命令面板（秒切课程、页面与高频动作） |
| `Ctrl/Cmd + Shift + L` | 显隐置顶透明双语悬浮字幕条 v2 |
| `Ctrl/Cmd + Shift + U` | 紧急解除悬浮字幕条的点击穿透锁定 |
| `Alt + 1` / `Alt + 2` / `Alt + 3` | 绑定当前课堂时间戳快速打书签（`❓ 听不懂` / `⭐ 重点` / `📝 作业 DDL`） |
| `Alt + M` | 一键生成近 2～5 分钟「刚才漏听了什么」双语救场卡 |
| `Alt + S` | 一键截取黑板/屏幕并自动执行 LaTeX OCR |

---

## 接入 Codex CLI（MCP）

可直接将 **Codex CLI**（或任意 stdio/HTTP MCP 客户端）连接至本地 LectureLens 知识库，暴露 **8 个只读学习工具**：

```bash
codex mcp add lecturelens -- "<路径>/lecture-lens-core" --mcp-stdio --data-dir "<你的 LectureLens 数据目录>"
```

在应用内 **MCP 与生态** 面板中可一键复制匹配当前本机路径的命令与 `config.toml`，并直接执行 stdio 协议自检。

---

## 安全、隐私与本地备份

- **本地优先存储**：录音与课件原件保存在本地目录，学习记录、检索索引、FSRS 日程与调用轨迹存于本地 SQLite（`WAL + FTS5`，结构 `v30`）。仅在调用你主动配置的云端能力时才向对应服务商发送所需片段。
- **三层密钥护栏**：OS 钥匙串托管（`safeStorage`）、非密钥字段误粘贴拦截，以及错误横幅、调用日志与 OTLP 导出的全链路 `sk-...` / `Bearer ...` 自动脱敏。
- **进程与沙盒隔离**：Electron 启用 `contextIsolation: true`、`sandbox: true` 与严格 CSP；Go Core 仅监听 `127.0.0.1` 并强制校验单次启动随机 Bearer Token 与 Origin 白名单；CodeAct 运行在 AST 受限 Python 沙盒并设 5 秒超时强杀。
- **安全 ZIP 备份与恢复**：在 **设置** 中一键备份或恢复完整工作区（自动排除 `models/` 与 `cache/`）。恢复先在临时目录验签，再切换并保留原工作区以支持一键找回。

<details>
<summary><strong>数据库迁移与历史版本说明</strong></summary>

- 当前源码版本 **`0.3.2`** · SQLite 结构 **`v30`**（可通过 `GET /api/v1/system/status` 核对运行版本、功能开关、路由熔断健康度与本机模型探测结果）。
- 从早期结构（`v5` / `v7` / `v8`）升级：旧版无端点归属的向量缓存会在升级时安全清理（原始课件与转写完整保留，可在 **AI 导师与图谱** 一键重建）；精修确认按修订版本绑定；跨课复习提示按课程独立保存。
- 早期演示原型基线归档在分支 `archive/anna-demo` 及标签 `v0.1.0` / `v0.1.1`。

</details>

---

## 开源协议

本项目基于 [MIT License](./LICENSE) 开源。© 2026 DongRunCoder.

如果 LectureLens 帮你扛过了语速飞快的全英文课堂，或者为你的本地优先 Multi-Agent 工程提供了参考，欢迎点一颗 ⭐ 支持！
