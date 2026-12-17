# LectureLens

> 面向留学生的原生桌面端 AI 课堂学习助手（Electron + React 19/TS + Go Core + Python Worker + DeepSeek 双模型）

> 原 Anna App 笔试提交基线已完整归档于本地分支 `archive/anna-demo` 及历史标签 `v0.1.0` / `v0.1.1`。

## 核心能力（已完成 Phase 0 → Phase 10 全栈 Agentic + RSI 闭环）

- **课前预热与热词注入**：上传课件自动生成 3 分钟中文导读，并抽取专业英文术语表自动注入课程热词库，提升上课语音识别与翻译准确率。
- **课中低打扰听课**：
  - 主工作台 + 置顶透明悬浮字幕条双窗口 SSE 实时同步；
  - 麦克风 / 系统内录（Zoom / Panopto / 网课）/ 混合采集，每 5 秒原子落盘至本地音频保险箱后再转写（断网/闪退零丢失，启动自动恢复）；
  - 云端流式 ASR（Deepgram）→ 本地 `faster-whisper` → 离线分片队列三级兜底，支持 `.vtt / .srt` 字幕与录音文件一键导入；
  - 全局快捷键：`Ctrl/Cmd+Shift+L`（显隐悬浮条）、`Alt+1/2/3`（`❓/⭐/📝` 绑定真实录音时间戳）、`Alt+M`（最近 2~5 分钟「刚才没听懂」双端救场卡）、`Alt+S`（黑板截屏 OCR 挂时间轴）；
  - 5 分钟实时滚动大纲与口头考点 / DDL 行政雷达。
- **课后 PPT 二次精修**：PPTX/PDF 分层解析（魔数 + Zip-Slip/Zip-Bomb + ≤300 页防护；纯文本极速提取 → 扫描/公式页按需 Qwen-VL / 本地 RapidOCR 兜底）、SHA-256 去重、单调 DP 音画对齐、DeepSeek 防幻觉 Diff Guard（`raw_text` 永久不可篡改、改动 >45% 或置信度 <0.7 黄标提示 + 独立 Diff-Guard Critic Agent 复核、一键还原原声词）、前 5 秒原声变速回听与隐私音频自动清理开关。
- **期中/期末考点预测与自进化刷题教练**：
  - 作业/往年真题增量抽取 `exam_items` + 四维全溯源考点热力图（往年真题 40% + 作业 30% + 课堂口头考点 20% + 个人 `❓` 10%）；
  - **FSRS v4.5-lite 遗忘曲线 + 知识掌握度自进化闭环**：支持一键自评与 DeepSeek 自动批改，薄弱冲刺严格跳过已掌握项，已掌握但临近遗忘拐点自动抬升复习优先级。
- **面向理工科 / CS / 商科定量的 Multi-Agent 学习系统（v2 新增）**：
  - **自主式跨语言 Agentic RAG + 课程前置知识图谱（Hybrid + GraphRAG）**：云端 Embedding（默认兼容阿里云百炼并复用 Qwen Key + 任意 OpenAI 兼容端点，无 Key 时自动降级为中英学术扩展 + FTS5）+ 纯 Go RRF 融合 + 概念前置依赖图（DAG）根因溯源 + 确定性零伪造引用核验护栏；
  - **多 Agent 协作 + CodeAct Python 隔离计算沙盒**：Python Worker 四层纵深防护沙盒（AST 纯计算白名单 + 禁网禁 IO + 5 秒超时强杀，内置 `SymPy` / `NumPy`），支撑出题自动验算打回重写与学生公式/数值符号等效校验；
  - **学科可插拔 Skills 架构（`SKILL.md`）**：内置 CS 算法系统、数学分析线代概率、商科定量金融计量、通用学术 4 套 Skill，支持自定义 `SKILL.md` 与按需渐进披露及工具白名单隔离；
  - **苏格拉底多轮辅导 Agent + 长期认知记忆**：L0→L3 四级渐进脚手架防剧透引导、长对话自动上下文压缩（Context Compaction）、跨课学习画像记忆与 FSRS 双向回写；
  - **跨课程公共知识点与学习性价比引擎（Study ROI，v3 新增）**：三层跨课概念对齐（STEM/CS/商科定量同源词表 + 云端语义聚类 + DeepSeek 符号对照卡）、量化 Study ROI 排序（多课权重 × FSRS 紧迫度 × DAG 解锁度 ÷ 迁移耗时）、「以熟带生」知识迁移捷径卡与兄弟课程软同步先验；
  - **有界可验证 RSI 递归自我进化引擎（Bounded & Eval-Gated RSI，v3 新增）**：自动采集失败 Trace、用户人工核验精修差异与 FSRS 高频错因，通过 Reflector → Mutator → Eval Gate（安全零退化红线 + 帕累托增益 + 最多 3 代 / \$0.05 预算熔断）迭代 `SKILL.md`、跨语言双语规则（0-Token 实时提准 RAG）与 CodeAct 验算宏，支持 HITL 人工审批晋升与任意版本一键回滚；
  - **双向 MCP 协议引擎（Codex + Canvas LMS）**：Go Core 支持 `--mcp-stdio` 与 `POST /mcp`（暴露 8 大课程/错因/图谱/跨课 ROI 工具并附 Codex 一键配置向导）；Canvas LMS 支持 HTTPS 只读 PAT 直连同步与内置 3 门课 Demo Canvas 沙盒一键演示；
  - **AgentOps 轨迹追踪（Trace Inspector）+ 双层自动化评测台（Eval Harness）**：全量 Agent 调用树瀑布流可视化、8 项 0-Token 离线回归基准（已接入 CI）+ 按需 DeepSeek Judge 评分 + 跨版本/Skill 历史差值对比面板。
- **溯源问答、教授邮件、考前导出与 API 成本账本**：教授邮件 / Office Hour 提纲、一页纸 Cheat Sheet / Anki CSV、DeepSeek 官方余额查询（0 Token 连通性测试）+ 全链路 Token / Prefix Cache 命中率 / 费用账本。

## 架构概览

```text
apps/desktop/          Electron 安全桌面壳（contextIsolation/sandbox、双窗口、全局快捷键、OS 钥匙串、系统内录与截屏 IPC）
apps/web/              React 19 + TypeScript + Vite 双入口前端（主工作台 + 置顶悬浮字幕条）
services/go-core/      纯 Go 核心服务（CGO_ENABLED=0 + modernc.org/sqlite WAL+FTS5 v4 + Token/Origin 鉴权 + 全部业务引擎）
services/py-worker/    Python 轻量 Worker（uv 管理，python-pptx / PyMuPDF / SymPy / NumPy / AST 计算沙盒 / 可选 Qwen-VL & RapidOCR & faster-whisper）
scripts/               构建、开发启动与三进程联合烟测脚本
.github/workflows/     Windows / macOS / Linux 三平台 CI 与 Release 流水线
```

## 快速开发与验证

```powershell
# 1. 安装前端与桌面端依赖
npm install

# 2. 同步 Python Worker 依赖（可选安装离线扩展：--extra ocr --extra asr）
uv sync --extra dev --directory services/py-worker

# 3. 构建全部组件（Web + Electron Main + Go Core）
npm run build

# 4. 运行全量类型检查与测试（Go + Python + Web + Desktop Sidecar + 三进程联合烟测）
npm run typecheck
npm test

# 5. 一键启动桌面开发模式
npm run dev
```
