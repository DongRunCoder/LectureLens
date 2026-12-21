import { ChevronDown, ChevronRight, Globe, SlidersHorizontal } from 'lucide-react';
import { useState } from 'react';

export interface AdvancedRoutingState {
  deepseekChatModel: string;
  deepseekReasonerModel: string;
  siliconflowChatModel: string;
  siliconflowOcrModel: string;
  dashscopeChatModel: string;
  dashscopeOcrModel: string;
  customBaseUrl: string;
  customApiKey: string;
  customModel: string;
  localEnabled: boolean;
  localBaseUrl: string;
  localModel: string;
  localNumCtx: string;
  rerankEnabled: boolean;
  proxyMode: 'follow_system' | 'direct' | 'custom' | '';
  proxyUrl: string;
}

export const INITIAL_ADVANCED_ROUTING: AdvancedRoutingState = {
  deepseekChatModel: '',
  deepseekReasonerModel: '',
  siliconflowChatModel: '',
  siliconflowOcrModel: '',
  dashscopeChatModel: '',
  dashscopeOcrModel: '',
  customBaseUrl: '',
  customApiKey: '',
  customModel: '',
  localEnabled: true,
  localBaseUrl: '',
  localModel: '',
  localNumCtx: '8192',
  rerankEnabled: true,
  proxyMode: 'follow_system',
  proxyUrl: '',
};

export function AdvancedRoutingFields({
  value,
  onChange,
}: {
  value: AdvancedRoutingState;
  onChange: (patch: Partial<AdvancedRoutingState>) => void;
}) {
  const [open, setOpen] = useState(false);

  return (
    <div className="rounded-xl border border-[var(--ll-border)] bg-[var(--ll-surface-subtle)] p-3">
      <button
        type="button"
        onClick={() => setOpen(v => !v)}
        className="w-full flex items-center justify-between gap-2 text-left bg-transparent border-0 cursor-pointer text-[13px] font-semibold text-[var(--ll-text)]"
      >
        <span className="flex items-center gap-2">
          <SlidersHorizontal className="w-4 h-4 text-[var(--ll-accent)]" />
          高级模型覆盖、自定义 OpenAI 兼容端点、本机 Ollama 与网络代理
        </span>
        {open ? <ChevronDown className="w-4 h-4 text-[var(--ll-muted)]" /> : <ChevronRight className="w-4 h-4 text-[var(--ll-muted)]" />}
      </button>

      {open ? (
        <div className="mt-3 pt-3 border-t border-[var(--ll-border)] space-y-3">
          <div className="grid grid-cols-1 md:grid-cols-2 gap-3 text-[12.5px]">
            <label className="flex flex-col gap-1">
              <span>自定义 OpenAI 兼容 Base URL（强制 HTTPS）</span>
              <input
                value={value.customBaseUrl}
                onChange={e => onChange({ customBaseUrl: e.target.value })}
                placeholder="https://openrouter.ai/api/v1"
                className="px-2.5 py-1.5 rounded-lg border"
              />
            </label>
            <label className="flex flex-col gap-1">
              <span>自定义网关 API Key</span>
              <input
                type="password"
                value={value.customApiKey}
                onChange={e => onChange({ customApiKey: e.target.value })}
                placeholder="sk-..."
                autoComplete="off"
                className="px-2.5 py-1.5 rounded-lg border"
              />
            </label>
            <label className="flex flex-col gap-1">
              <span>自定义网关模型 ID</span>
              <input
                value={value.customModel}
                onChange={e => onChange({ customModel: e.target.value })}
                placeholder="deepseek/deepseek-chat"
                className="px-2.5 py-1.5 rounded-lg border"
              />
            </label>
            <label className="flex flex-col gap-1">
              <span>DeepSeek Chat / Reasoner 模型覆盖（留空用默认）</span>
              <div className="grid grid-cols-2 gap-2">
                <input
                  value={value.deepseekChatModel}
                  onChange={e => onChange({ deepseekChatModel: e.target.value })}
                  placeholder="deepseek-chat"
                  className="px-2.5 py-1.5 rounded-lg border"
                />
                <input
                  value={value.deepseekReasonerModel}
                  onChange={e => onChange({ deepseekReasonerModel: e.target.value })}
                  placeholder="deepseek-reasoner"
                  className="px-2.5 py-1.5 rounded-lg border"
                />
              </div>
            </label>
            <label className="flex flex-col gap-1">
              <span>硅基流动 Chat / OCR 模型覆盖</span>
              <div className="grid grid-cols-2 gap-2">
                <input
                  value={value.siliconflowChatModel}
                  onChange={e => onChange({ siliconflowChatModel: e.target.value })}
                  placeholder="DeepSeek-V3 / Flash"
                  className="px-2.5 py-1.5 rounded-lg border"
                />
                <input
                  value={value.siliconflowOcrModel}
                  onChange={e => onChange({ siliconflowOcrModel: e.target.value })}
                  placeholder="Qwen3-VL / DeepSeek-OCR"
                  className="px-2.5 py-1.5 rounded-lg border"
                />
              </div>
            </label>
            <label className="flex flex-col gap-1">
              <span>阿里云百炼 Chat / OCR 模型覆盖</span>
              <div className="grid grid-cols-2 gap-2">
                <input
                  value={value.dashscopeChatModel}
                  onChange={e => onChange({ dashscopeChatModel: e.target.value })}
                  placeholder="deepseek-v4.1-flash"
                  className="px-2.5 py-1.5 rounded-lg border"
                />
                <input
                  value={value.dashscopeOcrModel}
                  onChange={e => onChange({ dashscopeOcrModel: e.target.value })}
                  placeholder="qwen-vl-plus"
                  className="px-2.5 py-1.5 rounded-lg border"
                />
              </div>
            </label>
          </div>

          <div className="grid grid-cols-1 md:grid-cols-3 gap-3 text-[12.5px] pt-2 border-t border-[var(--ll-border)]">
            <label className="flex flex-col gap-1">
              <span>本机 Ollama / LM Studio 地址（仅回环）</span>
              <input
                value={value.localBaseUrl}
                onChange={e => onChange({ localBaseUrl: e.target.value })}
                placeholder="http://127.0.0.1:11434/v1"
                className="px-2.5 py-1.5 rounded-lg border"
              />
            </label>
            <label className="flex flex-col gap-1">
              <span>本机兜底模型名</span>
              <input
                value={value.localModel}
                onChange={e => onChange({ localModel: e.target.value })}
                placeholder="qwen3:8b"
                className="px-2.5 py-1.5 rounded-lg border"
              />
            </label>
            <label className="flex flex-col gap-1">
              <span>本机上下文窗口 num_ctx</span>
              <input
                type="number"
                min={2048}
                max={131072}
                value={value.localNumCtx}
                onChange={e => onChange({ localNumCtx: e.target.value })}
                className="px-2.5 py-1.5 rounded-lg border ll-mono"
              />
            </label>
          </div>

          <div className="flex flex-wrap items-center gap-4 text-[12.5px] pt-2 border-t border-[var(--ll-border)]">
            <label className="inline-flex items-center gap-2 cursor-pointer">
              <input
                type="checkbox"
                checked={value.localEnabled}
                onChange={e => onChange({ localEnabled: e.target.checked })}
              />
              <span>启用本机 Ollama / LM Studio 第四级自动兜底</span>
            </label>
            <label className="inline-flex items-center gap-2 cursor-pointer">
              <input
                type="checkbox"
                checked={value.rerankEnabled}
                onChange={e => onChange({ rerankEnabled: e.target.checked })}
              />
              <span>启用 RAG Reranker 精排（BGE-Reranker）</span>
            </label>
          </div>

          <div className="grid grid-cols-1 md:grid-cols-2 gap-3 text-[12.5px] pt-2 border-t border-[var(--ll-border)]">
            <label className="flex flex-col gap-1">
              <span className="flex items-center gap-1.5"><Globe className="w-3.5 h-3.5" /> 网络代理模式</span>
              <select
                value={value.proxyMode}
                onChange={e => onChange({ proxyMode: e.target.value as AdvancedRoutingState['proxyMode'] })}
                className="px-2.5 py-1.5 rounded-lg border"
              >
                <option value="follow_system">跟随 Windows / macOS 系统代理（推荐）</option>
                <option value="direct">直连（不使用代理）</option>
                <option value="custom">自定义代理地址</option>
              </select>
            </label>
            {value.proxyMode === 'custom' ? (
              <label className="flex flex-col gap-1">
                <span>自定义代理 URL（HTTP / HTTPS / SOCKS5）</span>
                <input
                  value={value.proxyUrl}
                  onChange={e => onChange({ proxyUrl: e.target.value })}
                  placeholder="http://127.0.0.1:7890"
                  className="px-2.5 py-1.5 rounded-lg border ll-mono"
                />
              </label>
            ) : null}
          </div>
        </div>
      ) : null}
    </div>
  );
}
