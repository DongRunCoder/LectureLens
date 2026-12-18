<div align="center">

# LectureLens

**面向留学生的本地优先 AI 课堂学习助手与自进化备考教练**

[English](./README.md) | **简体中文**

[![CI](https://github.com/DongRunCoder/LectureLens/actions/workflows/ci.yml/badge.svg)](https://github.com/DongRunCoder/LectureLens/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](./LICENSE)
![Stack](https://img.shields.io/badge/Stack-Electron%20%7C%20React%2019%20%7C%20Go%20%7C%20Python-blue)
![AI](https://img.shields.io/badge/Models-DeepSeek%20%7C%20SiliconFlow%20%7C%20DashScope-6f42c1)
![Protocol](https://img.shields.io/badge/MCP-Codex%20CLI%20%26%20Canvas%20LMS-0ea5e9)
![Storage](https://img.shields.io/badge/Storage-Local--First%20SQLite%20WAL%2BFTS5-10b981)

</div>

**LectureLens** 是一款专为英文授课理工科、CS 与商科定量留学生打造的原生桌面端 AI 学习工作台。它打通 **课前双语预热 → 课中实时双语字幕与救场 → 课后 PPT/PDF 公式 OCR 与字幕防幻觉精修 → 考情预测、CodeAct 验算与 FSRS 自进化刷题 → 跨课程学习性价比（Study ROI）与 Codex MCP 联动** 全链路；所有录音、课件与 API Key 全部本地存储并经系统钥匙串加密。

> **项目历史**：原 Demo 基线已完整归档于分支 `archive/anna-demo` 及历史标签 `v0.1.0` / `v0.1.1`。

---

## 核心能力

### 1. 课前—课中—课后—备考全链路闭环

| 阶段 | 核心能力 |
| :--- | :--- |
| **课前预热** | 上传 `.pdf` / `.pptx` 课件（超长总复习课件自动全文档分层采样），生成 3 分钟中英双语导学，并自动抽取专业英文术语注入课程热词库，显著提升听课转写与翻译准确度。 |
| **课中低打扰听课** | 主工作台 + 置顶透明悬浮双语字幕条（SSE 双端实时同步）；支持麦克风 / 系统内录（Zoom / Teams / Panopto）/ 混合采集，音频每 5 秒原子落盘至本地保险箱（断网/闪退零丢失），三级 ASR 兜底（云端 → 本地 `faster-whisper` → 离线排队）；内置 5 分钟滚动大纲、口头考点/DDL 雷达、`Alt+M` 走神救场卡与 `Alt+S` 黑板截屏 OCR。 |
| **课后 PPT 精修** | `.pdf` / `.pptx` 分层解析（支持文本、表格、演讲者备注、纯扫描件与密集 LaTeX 公式；4 线程并发 Vision OCR + VLM 幻觉退化自动切级容灾 + SHA-256 去重）。基于单调 DP 实现音画对齐，通过 **Diff-Guard** 精准修复教授口音误识别词（`raw_text` 永久不可篡改，独立 Critic Agent 复核，支持单句一键采纳/还原）。 |
| **自进化备考教练** | 增量抽取作业、往年真题（含 100% 纯扫描 PDF）与分周复习资料，构建四维全溯源考点热力图。支持全英文 **选择 + 判断 + 计算/推导大题** 模拟卷（附中英专业术语提示），内置 **CodeAct SymPy/NumPy 计算沙盒** 自动抓错纠偏，支持 AI 批改与 **FSRS v4.5-lite** 遗忘曲线自进化（跳过已掌握项、自动靶向历史错因）。 |

### 2. Multi-Agent 与本地工程亮点

- **三级多厂商无缝容灾（BYOK）**：
  - **推理 / 对话**：DeepSeek 官方（`deepseek-chat` / `deepseek-reasoner`）→ 硅基流动（`DeepSeek-R1` 45s 限时熔断 → `DeepSeek-V3` 快速回退）→ 阿里云百炼（`deepseek-v3` / `deepseek-r1`）→ 本地离线兜底。
  - **视觉 / OCR**：DeepSeek 官方（`deepseek-flash`）→ 硅基流动（`DeepSeek-OCR` → `Qwen2.5-VL-72B`）→ 阿里云百炼（`qwen-vl-plus`）→ 本地 RapidOCR / 纯文本，内置重复循环与乱码幻觉自动检出切级。
  - **云端编码（Embedding）**：硅基流动（`BAAI/bge-m3`，1024 维）/ 阿里云百炼（`text-embedding-v3`）/ 任意 OpenAI 兼容端点 → 本地双语词典 + SQLite FTS5 兜底。
- **Agentic 混合 RAG 与前置概念图谱（GraphRAG）**：云端向量余弦检索与 FTS5 经 RRF 融合，结合课程先修知识图谱（DAG）定位根因，ReAct 工具调用带强制收尾综合与零伪造引用核验护栏（`[Slide N · 文件名]`）。
- **CodeAct Python 隔离计算沙盒**：四层安全沙盒（AST 纯计算白名单、禁网禁 IO、5 秒强杀、内置 `SymPy` / `NumPy`），可自动拦下大模型算术幻觉并触发 Critic 自愈重试，同时支持学生公式/数值符号等价校验。
- **苏格拉底多轮辅导与长期认知记忆**：L0→L3 渐进防剧透追问、长对话自动上下文压缩、持久双语学习偏好记忆，并与 FSRS 掌握度双向同步。
- **跨课程共享知识点与学习性价比引擎（Study ROI）**：自动识别多门课之间的同源数学/算法核心（如强化学习 ↔ 机器学习 ↔ 算法 ↔ 金融计量），按综合权重与掌握缺口排序最高性价比知识点并生成符号对照桥接卡。
- **有界可验证 RSI 自我进化**：自动采集真实失败轨迹、用户精修反馈与高频错因，经 Reflector → Mutator → 安全红线门控迭代学科 `SKILL.md`、双语规则与验算宏，严格执行人工审批晋升（HITL）与一键回滚。
- **双向 MCP 协议（Codex CLI + Canvas LMS）**：Go Core 原生支持 `--mcp-stdio` 与 `POST /mcp`（暴露 8 个只读学习/检索/错因/跨课 ROI 工具供 **Codex CLI** 直连）；支持只读同步 Canvas LMS（附内置 3 门课沙盒一键体验）。
- **AgentOps 可观测与成本账本**：全链路调用树 Trace 检视、8 项 0-Token 离线基准 + 真实 LLM-as-a-Judge 评测台与跨版本对比、一页纸 Cheat Sheet / Anki CSV / 教授英文邮件与 Office Hour 口语提纲导出、DeepSeek 实时余额查询与分功能 Token/缓存/费用台账。

---

## 架构概览

```text
apps/desktop/          Electron 安全桌面壳（contextIsolation/sandbox、双窗口、全局快捷键、OS 钥匙串、系统内录与截屏 IPC）
apps/web/              React 19 + TypeScript + Vite 双入口前端（主工作台 + 置顶透明悬浮字幕条）
services/go-core/      纯 Go 核心后端（CGO_ENABLED=0、SQLite WAL+FTS5 v4、Token/Origin 鉴权、RAG/备考/FSRS/跨课/RSI/MCP）
services/py-worker/    Python 轻量 Worker（uv 管理、PyMuPDF、python-pptx、并发 Vision OCR、SymPy/NumPy AST 沙盒、可选 RapidOCR/Whisper）
scripts/               构建、开发一键启动与三进程联合烟测脚本
.github/workflows/     Windows / macOS / Linux 三平台 CI 与 Release 流水线
```

---

## 快速开始

### 环境要求
- **Node.js** 20+
- **Go** 1.24+
- **uv**（Python 3.11+ 依赖管理）

### 安装、验证与启动

```bash
# 1. 安装前端与桌面端依赖
npm install

# 2. 同步 Python Worker 依赖（可选安装离线扩展：--extra ocr --extra asr）
uv sync --extra dev --directory services/py-worker

# 3. 构建全部组件（Web + Electron Main + Go Core）
npm run build

# 4. 运行全量类型检查与五套自动化测试（Go + Python + Web + Desktop + 三进程烟测）
npm run typecheck
npm test

# 5. 一键启动桌面开发模式
npm run dev
```

---

## 模型与密钥配置（自带 Key，系统钥匙串加密）

所有 API Key 均在桌面端 **设置** 面板填写，通过操作系统钥匙串（Windows DPAPI / macOS Keychain / Linux Secret Service）加密保存，并具备三层“防误填 + 全链路脱敏”护栏，**绝不以明文写入磁盘、数据库或日志**。

| 服务商 | 在三级链路中的角色 | 说明 |
| :--- | :--- | :--- |
| **DeepSeek 官方** *（推荐）* | 一级推理、对话与视觉 OCR | 支持 0-Token 实时余额与一键连通测试 |
| **硅基流动 SiliconFlow** *（推荐）* | 二级推理/OCR 容灾 + `BAAI/bge-m3` 编码模型 | 内置一键预设与 0-Token 模型目录连通探测 |
| **阿里云百炼 DashScope** *（可选）* | 三级推理/OCR/编码兜底 | 仅需兼容 API Key，不收集阿里云 AK/SK |
| **云端 ASR / Canvas LMS** *（可选）* | 实时云端听写 / LMS 只读同步 | 未配置时自动降级本地音频保险箱排队与内置沙盒课 |

> **零 Key 离线可用**：即使不填任何 API Key，PDF/PPTX 解析、双语 FTS5 检索、SymPy 计算沙盒、FSRS 记录、CheatSheet/Anki 导出与离线评测台仍可完整本地运行。

---

## 全局快捷键

| 快捷键 | 功能 |
| :--- | :--- |
| `Ctrl/Cmd + Shift + L` | 显隐置顶透明双语悬浮字幕条 |
| `Alt + 1` / `Alt + 2` / `Alt + 3` | 绑定当前时间戳快速打书签（`❓ 听不懂` / `⭐ 重点` / `📝 作业 DDL`） |
| `Alt + M` | 一键生成最近 2～5 分钟「刚才没听懂」双语救场卡 |
| `Alt + S` | 一键截取黑板/屏幕并自动执行 LaTeX OCR |

---

## 接入 Codex CLI（MCP）

可直接将 **Codex CLI** 连接到你的本地 LectureLens 课程知识库（纯本地 `stdio` 只读协议）：

```bash
codex mcp add lecturelens -- "<路径>/lecture-lens-core" --mcp-stdio --data-dir "<你的 LectureLens 数据目录>"
```

应用内 **MCP / 集成** 面板已自动生成匹配本机路径的一键命令与 `config.toml` 配置段。

---

## 安全与隐私设计

- **本地优先存储**：全部录音分片、课件、笔记、向量与轨迹均保存在本机 SQLite（`WAL + FTS5`）。
- **钥匙串加密 + 三层防误填脱敏**：密钥仅存 OS 钥匙串；非密钥配置栏自动拦截误粘贴的 `sk-...`；所有错误横幅、容灾记录与用量表自动脱敏。
- **回环鉴权与沙盒隔离**：Go Core 仅监听 `127.0.0.1` 并强制校验单次启动随机 Bearer Token 与 Origin 白名单；CodeAct 运行在 AST 受限 Python 沙盒并设 5 秒超时强杀。

---

## 开源协议

本项目基于 [MIT License](./LICENSE) 开源。© 2026 DongRunCoder.
