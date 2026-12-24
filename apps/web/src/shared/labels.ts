import type { BookmarkTag } from './api';

export const LECTURE_STATUS_LABELS: Record<string, string> = {
  created: '待开始',
  recording: '录制中',
  paused: '已暂停',
  recorded: '已录制',
  imported: '已导入',
  aligned: '已对齐',
  repaired: '已精修',
  processing: '处理中',
  failed: '异常',
};

export const ASR_MODE_LABELS: Record<string, string> = {
  auto: '自动择优',
  bailian: '阿里云百炼 Fun-ASR',
  bailian_realtime: '百炼实时 ASR',
  deepgram: 'Deepgram Nova-3 实时',
  deepgram_live: 'Deepgram 实时 ASR',
  local_vad: '本地 Whisper + VAD',
  local_whisper: '本地 Whisper',
  cloud: '云端 ASR',
  offline_queued: '离线暂存待转写',
};

export const VISION_STATUS_LABELS: Record<string, string> = {
  vision_api: '云端视觉识别',
  rapidocr: '本地 RapidOCR',
  text_only: '纯文本提取',
  pending: '待识别',
  queued: '排队中',
  running: '识别中',
  failed: '识别失败',
  skipped_overlay: '渐进帧已合并',
};

export const PARSE_SOURCE_LABELS: Record<string, string> = {
  vision_api: '云端视觉 OCR',
  rapidocr: '本地 RapidOCR',
  saved_only: '仅保存原图',
  saved: '原图已保存',
  queued: '排队识别中',
  running: '正在识别',
  paused: '已暂停',
  cancelled: '已取消',
  ready: '识别完成',
  failed: '识别失败（可查看原图）',
  model: 'AI 抽取',
  local: '本地解析',
  local_fallback: '本地降级解析',
};

export const JOB_STATE_LABELS: Record<string, string> = {
  queued: '排队中',
  running: '执行中',
  paused: '已暂停',
  awaiting_confirmation: '待费用确认',
  cancelled: '已取消',
  failed: '执行失败',
  done: '已完成',
};

export const JOB_TYPE_LABELS: Record<string, string> = {
  document_parse: '课件解析',
  document_ocr: '课件视觉 OCR',
  document_process: '课件处理',
  ppt_repair: 'PPT 对齐与字幕精修',
  subtitle_translation: '字幕批量翻译',
  media_split: '音视频分片',
  lecture_repair: 'PPT 对齐与字幕精修',
  lecture_summary: '课后结构化总结',
  mock_exam: '模拟卷生成',
  rag_index: '向量索引构建',
  snapshot_ocr: '板书快照识别',
  media_import: '音视频导入转写',
  subtitle_translate: '字幕批量翻译',
};

export const PROVIDER_LABELS: Record<string, string> = {
  deepseek: 'DeepSeek 官方',
  siliconflow: '硅基流动',
  qwen: '阿里云百炼',
  dashscope: '阿里云百炼',
  bailian: '阿里云百炼',
  bailian_asr: '百炼实时 ASR',
  cloud_asr: 'Deepgram 语音',
  deepgram: 'Deepgram 语音',
  custom: '自定义网关',
  embedding: '向量编码服务',
  rerank: '精排模型',
  local_llm: '本机 Ollama / LM Studio',
  ollama: '本机 Ollama',
  local: '本机引擎',
  local_whisper: '本地 Whisper',
  rapidocr: '本地 RapidOCR',
  canvas: '高校 Canvas LMS',
};

export const FEATURE_TAG_LABELS: Record<string, string> = {
  live_translate: '课堂实时意译',
  live_asr: '课堂实时字幕',
  batch_asr: '音频分片转写',
  asr_vocabulary: 'ASR 术语热词',
  vision_ocr: '课件 / 板书 OCR',
  ocr: '课件 / 板书 OCR',
  repair: 'PPT 字幕精修',
  lecture_repair: 'PPT 字幕精修',
  summary: '课后结构化总结',
  lecture_summary: '课后结构化总结',
  catchup: '课中实时救场',
  live_intel: '5 分钟大纲与考点雷达',
  preclass_prep: '课前预习导读',
  grounded_qa: '全课溯源问答',
  email_draft: '教授英文邮件起草',
  exam_extract: '考题考点抽取',
  exam_profile: '教授出题画像',
  mock_exam: '模拟预测卷生成',
  exam_grade: 'AI 作业批改',
  variant_drill: '错题变式训练',
  socratic_tutor: '苏格拉底 AI 导师',
  agentic_rag: '跨语言 Agentic RAG',
  rag_embed: '课程向量索引',
  rag_rerank: 'RAG 精排重打分',
  concept_graph: '前置知识图谱',
  cross_course: '跨课 ROI 分析',
  eval_judge: '自动化评测 Judge',
  rsi_evolve: 'RSI 自进化引擎',
  exam_sprint: '期末冲刺工作流',
  probe: '连通性探测',
};

export const QUESTION_TYPE_LABELS: Record<string, string> = {
  multiple_choice: '选择题',
  true_false: '判断题',
  short_answer: '简答题',
  calculation: '计算题',
  proof: '证明题',
  long_question: '综合大题',
  coding: '编程题',
  essay: '论述题',
};

export const DIFFICULTY_LABELS: Record<string, string> = {
  easy: '基础',
  medium: '标准',
  hard: '进阶',
};

export const CIRCUIT_STATE_LABELS: Record<string, string> = {
  healthy: '健康',
  degraded: '降级观察',
  open: '熔断冷却',
};

export const AGENT_TYPE_LABELS: Record<string, string> = {
  agentic_rag: '跨语言 RAG',
  socratic_tutor: '苏格拉底导师',
  codeact_verifier: 'CodeAct 验算',
  repair_critic: '字幕精修校验',
  mcp_server: 'Codex MCP 服务',
  canvas_sync: 'Canvas 同步',
  eval_judge: '评测裁判',
  rsi_evolve: 'RSI 自进化',
  exam_sprint: '期末冲刺流',
};

export const RSI_STATUS_LABELS: Record<string, string> = {
  draft: '草稿',
  pending_approval: '待人工审批',
  promoted: '已发布生效',
  rejected: '门禁拦截',
  rolled_back: '已回滚',
  running: '进化中',
  completed: '已完成',
};

export const BOOKMARK_TAG_LABELS: Record<BookmarkTag, { label: string; icon: string }> = {
  confused: { label: '没听懂', icon: '❓' },
  important: { label: '划重点', icon: '⭐' },
  ddl: { label: '作业/DDL', icon: '📝' },
  idea: { label: '想法', icon: '💡' },
};

export const USAGE_STATUS_LABELS: Record<string, string> = {
  ok: '成功',
  error: '失败',
  timeout: '超时',
  rate_limited: '限流',
  fallback: '已兜底',
  probe: '探测',
};

export const PRICE_STATUS_LABELS: Record<string, string> = {
  known: '已按价目表计价',
  estimated: '估算计价',
  custom: '自定义费率',
  unknown: '未计价',
  unpriced: '未计价',
  free: '本机免费',
};

export const REASON_LABELS: Record<string, string> = {
  spend_cap_reached: '已触发月度后台预算上限（不影响课上实时字幕与翻译）',
  monthly_hard_cap: '已达月度硬预算上限，后台批任务已自动暂停',
  ocr_unavailable: '未配置可用的云端视觉或本地 RapidOCR 服务',
  ocr_confirmation_required: '待上云视觉识别页数超过 25 页，请先确认预估费用',
  missing_api_key: '未配置对应云端模型 API Key，已降级为本地处理',
  provider_timeout: '云端模型响应超时，已降级为本地结果',
  rate_limited: '云端接口触发限流（429），已自动退避或降级',
  network_login_required: '当前网络可能需要校园网 / Wi-Fi 门户认证登录',
  auth_failed: '密钥认证未通过，请在设置中更新配置',
  circuit_open: '主模型路由正在熔断冷却中，已切换兜底链路',
  worker_unavailable: 'Python 解析服务暂未就绪',
  repair_recording_active: '当前课时仍在录音中，请先结束录制',
  repair_no_pages: '请先上传包含有效页面的课件',
  repair_no_transcript: '请先完成转写或导入字幕',
  repair_missing_api_key: '请配置对话模型 API Key 后重试',
  repair_inputs_changed: '精修期间新增了字幕，请重试以纳入新内容',
  repair_invalid_response: '模型未返回完整结构化精修结果，请重试',
  llm_repair_partial: '部分页面精修请求失败，可继续重试补齐',
  credential_changed: '密钥配置已变更，请重试',
  user_paused: '已由用户手动暂停',
  user_cancelled: '已由用户取消',
};

export function labelOf(map: Record<string, string>, raw?: string | null, fallback = ''): string {
  if (!raw) return fallback;
  const key = raw.trim();
  return map[key] ?? map[key.toLowerCase()] ?? (fallback || key);
}

export function formatDurationCompact(seconds?: number): string {
  if (!seconds || seconds <= 0) return '0 秒';
  const total = Math.round(seconds);
  if (total < 60) return `${total} 秒`;
  const mins = Math.floor(total / 60);
  const rem = total % 60;
  if (mins < 60) return rem > 0 ? `${mins} 分 ${rem} 秒` : `${mins} 分钟`;
  const hrs = Math.floor(mins / 60);
  const remMin = mins % 60;
  return remMin > 0 ? `${hrs} 小时 ${remMin} 分` : `${hrs} 小时`;
}

export function formatRelativeDateTime(iso?: string): string {
  if (!iso) return '-';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false,
  });
}
