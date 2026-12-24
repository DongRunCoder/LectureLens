import {
  BarChart3,
  ChevronLeft,
  ChevronRight,
  Coins,
  ExternalLink,
  Filter,
  Plus,
  RefreshCw,
  ShieldCheck,
  Trash2,
  Wifi,
} from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  fetchUsageBalance,
  fetchUsageSummary,
  setUsageBudget,
  testProviderConnection,
  type BudgetConfig,
  type CurrencySummary,
  type ProbeProvider,
  type ServiceUsage,
  type SpendGuard,
  type SystemStatus,
  type UsageBalanceResponse,
  type UsageSummary,
} from '../../shared/api';
import type { CoreEndpoint, DesktopBridge } from '../../shared/desktop';
import {
  FEATURE_TAG_LABELS,
  formatDurationCompact,
  formatRelativeDateTime,
  labelOf,
  PRICE_STATUS_LABELS,
  PROVIDER_LABELS,
  USAGE_STATUS_LABELS,
} from '../../shared/labels';
import { useWorkspace } from '../../stores/WorkspaceContext';
import { Badge, Button, EmptyState, SurfaceCard } from '../../ui/primitives';

type DisplayCurrency = 'CNY' | 'USD';

const PROBEABLE_SERVICES: Record<string, ProbeProvider> = {
  deepseek: 'deepseek',
  siliconflow: 'siliconflow',
  qwen: 'qwen',
  dashscope: 'qwen',
  bailian_asr: 'bailian_asr',
  cloud_asr: 'cloud_asr',
  deepgram: 'cloud_asr',
  custom: 'custom',
  embedding: 'embedding',
  local_llm: 'local_llm',
  ollama: 'local_llm',
  canvas: 'canvas',
};

const SOURCE_LABELS: Record<ServiceUsage['source'], string> = {
  live: '官方实时余额',
  ledger: '本机精确账本',
  unsupported: '暂不支持查余额',
};

const PAGE_SIZE = 50;

function fmtTokens(n: number): string {
  if (!n) return '0';
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}K`;
  return String(n);
}

function fmtMoney(amount: number, currency: DisplayCurrency | string): string {
  const symbol = currency === 'CNY' ? '¥' : '$';
  if (amount === 0) return `${symbol}0.00`;
  if (amount < 0.01) return `${symbol}${amount.toFixed(4)}`;
  return `${symbol}${amount.toFixed(2)}`;
}

function resolveDisplayCost(
  item: (CurrencySummary & { estimated_cost?: number; currency?: string }) | undefined,
  displayCurrency: DisplayCurrency,
  cnyPerUsd: number,
): number {
  if (!item) return 0;
  if (displayCurrency === 'CNY') {
    if (item.estimated_cost_cny !== undefined) return item.estimated_cost_cny;
    if (item.currency === 'CNY' && item.estimated_cost !== undefined) return item.estimated_cost;
    return (item.estimated_cost_usd ?? item.estimated_cost ?? 0) * cnyPerUsd;
  }
  if (item.estimated_cost_usd !== undefined) return item.estimated_cost_usd;
  if (item.currency === 'CNY' && item.estimated_cost !== undefined) return item.estimated_cost / cnyPerUsd;
  return item.estimated_cost ?? 0;
}

export function UsageView({
  endpoint,
  bridge,
  status,
  onRefreshStatus,
}: {
  endpoint: CoreEndpoint;
  bridge?: DesktopBridge;
  status?: SystemStatus | null;
  onRefreshStatus?: () => Promise<void>;
}) {
  const { courses } = useWorkspace();
  const [summary, setSummary] = useState<UsageSummary | null>(null);
  const [balance, setBalance] = useState<UsageBalanceResponse | null>(null);
  const [displayCurrency, setDisplayCurrency] = useState<DisplayCurrency>('CNY');
  const [courseFilter, setCourseFilter] = useState('');
  const [providerFilter, setProviderFilter] = useState('');
  const [featureFilter, setFeatureFilter] = useState('');
  const [statusFilter, setStatusFilter] = useState('');
  const [offset, setOffset] = useState(0);

  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [testNotice, setTestNotice] = useState<string | null>(null);
  const [testingKey, setTestingKey] = useState('');

  // Budget & custom rates (C6 / D8)
  const [guard, setGuard] = useState<SpendGuard | null>(status?.spend_guard ?? null);
  const [softCny, setSoftCny] = useState<string>(String(status?.spend_guard?.monthly_soft_cny ?? 50));
  const [hardCny, setHardCny] = useState<string>(String(status?.spend_guard?.monthly_hard_cny ?? 0));
  const [customRates, setCustomRates] = useState<NonNullable<BudgetConfig['custom_rates']>>(
    status?.spend_guard?.custom_rates ?? [],
  );
  const [ratesExpanded, setRatesExpanded] = useState(false);
  const [budgetSaving, setBudgetSaving] = useState(false);
  const [budgetNotice, setBudgetNotice] = useState<string | null>(null);

  useEffect(() => {
    if (!status?.spend_guard) return;
    setGuard(status.spend_guard);
    setSoftCny(String(status.spend_guard.monthly_soft_cny ?? 0));
    setHardCny(String(status.spend_guard.monthly_hard_cny ?? 0));
    setCustomRates(status.spend_guard.custom_rates ?? []);
  }, [status?.spend_guard]);

  const tzOffsetMin = useMemo(() => -new Date().getTimezoneOffset(), []);

  const loadRequest = useRef(0);
  const [probeRevision, setProbeRevision] = useState(0);
  const loadAll = useCallback(async (forceBalance = false) => {
    const request = ++loadRequest.current;
    setLoading(true);
    setError(null);
    try {
      const [sum, bal] = await Promise.all([
        fetchUsageSummary(endpoint, courseFilter, {
          tz_offset_min: tzOffsetMin,
          provider: providerFilter || undefined,
          feature: featureFilter || undefined,
          status: statusFilter || undefined,
          limit: PAGE_SIZE,
          offset,
        }),
        fetchUsageBalance(endpoint, forceBalance),
      ]);
      if (request !== loadRequest.current) return;
      setSummary(sum);
      setBalance(bal);
    } catch (e) {
      if (request === loadRequest.current) setError(e instanceof Error ? e.message : '加载 API 用量数据失败');
    } finally {
      if (request === loadRequest.current) setLoading(false);
    }
  }, [endpoint, courseFilter, tzOffsetMin, providerFilter, featureFilter, statusFilter, offset]);

  useEffect(() => {
    void loadAll(false);
    return () => { loadRequest.current++; };
  }, [loadAll, probeRevision]);

  async function handleTestService(serviceKey: string) {
    const provider = PROBEABLE_SERVICES[serviceKey];
    if (!provider) return;
    const label = labelOf(PROVIDER_LABELS, serviceKey);
    setTestingKey(serviceKey);
    setTestNotice(`正在探测 ${label} 连通性…`);
    try {
      const res = await testProviderConnection(endpoint, provider);
      if (res.error_code === 'network_login_required') {
        setTestNotice(`⚠️ ${label}：当前网络可能需要校园网或 Wi-Fi 认证登录。`);
      } else if (res.ok) {
        setTestNotice(`✅ ${label}：${res.detail ?? '连通性正常'}${res.latency_ms ? `（${res.latency_ms}ms）` : ''}`);
        setProbeRevision(n => n + 1);
      } else {
        setTestNotice(`❌ ${label} 测试未通过：${res.error_message ?? '请检查设置中的密钥配置'}`);
      }
    } catch (e) {
      setTestNotice(e instanceof Error ? e.message : '连通性探测失败');
    } finally {
      setTestingKey('');
    }
  }

  async function handleSaveBudget(e: React.FormEvent) {
    e.preventDefault();
    setBudgetSaving(true);
    setBudgetNotice(null);
    try {
      const payload: BudgetConfig = {
        monthly_hard_cny: Math.max(0, Number(hardCny) || 0),
        monthly_soft_cny: Math.max(0, Number(softCny) || 0),
        daily_hard_cny: 0,
        custom_rates: customRates.filter(r => r.model.trim()),
      };
      const updated = await setUsageBudget(endpoint, payload);
      setGuard(updated);
      setBudgetNotice(
        updated.monthly_hard_cny > 0
          ? `已启用月度后台硬预算 ¥${updated.monthly_hard_cny.toFixed(2)}（账期 ${updated.billing_month}，参考汇率 1 USD = ${updated.cny_per_usd} CNY）。`
          : '已保存预算设置（月度后台硬上限已关闭）。',
      );
      await onRefreshStatus?.();
    } catch (err) {
      setBudgetNotice(err instanceof Error ? err.message : '保存预算配置失败');
    } finally {
      setBudgetSaving(false);
    }
  }

  const cnyPerUsd = summary?.cny_per_usd ?? guard?.cny_per_usd ?? 7.0;

  // Build unified list of service cards from balance.services + backward-compatible fallback
  const serviceCards = useMemo(() => {
    const map = new Map<string, ServiceUsage & { key: string }>();
    if (balance?.services) {
      for (const [key, svc] of Object.entries(balance.services)) {
        map.set(key, { key, ...svc });
      }
    }
    if (!map.has('deepseek')) {
      const ds = summary?.by_provider.find(p => p.key === 'deepseek');
      map.set('deepseek', {
        key: 'deepseek',
        configured: Boolean(balance?.deepseek.configured),
        source: balance?.deepseek.live_balance_supported ? 'live' : 'ledger',
        audio_seconds: ds?.audio_seconds ?? 0,
        requests: ds?.requests ?? 0,
        estimated_cost_usd: resolveDisplayCost(ds, 'USD', cnyPerUsd),
        estimated_cost_cny: resolveDisplayCost(ds, 'CNY', cnyPerUsd),
        unpriced_requests: ds?.unpriced_requests ?? 0,
      });
    }
    if (!map.has('qwen') && !map.has('dashscope')) {
      const qw = summary?.by_provider.find(p => p.key === 'qwen' || p.key === 'dashscope');
      map.set('qwen', {
        key: 'qwen',
        configured: Boolean(balance?.qwen.configured),
        source: 'ledger',
        console_url: balance?.qwen.console_url,
        audio_seconds: qw?.audio_seconds ?? 0,
        requests: qw?.requests ?? 0,
        estimated_cost_usd: resolveDisplayCost(qw, 'USD', cnyPerUsd),
        estimated_cost_cny: resolveDisplayCost(qw, 'CNY', cnyPerUsd),
        unpriced_requests: qw?.unpriced_requests ?? 0,
      });
    }
    // Include any additional providers seen in ledger (align aliases with Core's usageServices map)
    const providerAlias: Record<string, string> = {
      dashscope: 'qwen',
      bailian: 'bailian_asr',
      deepgram: 'cloud_asr',
      ollama: 'local_llm',
      lmstudio: 'local_llm',
      local_vad: 'local_asr',
      local_whisper: 'local_asr',
    };
    for (const row of summary?.by_provider ?? []) {
      const mapped = providerAlias[row.key];
      const normalized = mapped && map.has(mapped) ? mapped : row.key;
      if (!map.has(normalized)) {
        map.set(normalized, {
          key: normalized,
          configured: true,
          source: 'ledger',
          audio_seconds: row.audio_seconds ?? 0,
          requests: row.requests,
          estimated_cost_usd: resolveDisplayCost(row, 'USD', cnyPerUsd),
          estimated_cost_cny: resolveDisplayCost(row, 'CNY', cnyPerUsd),
          unpriced_requests: row.unpriced_requests ?? 0,
        });
      }
    }
    // Show configured or active services first, then unconfigured key cloud services
    return [...map.values()].sort((a, b) => {
      if (a.key === 'deepseek') return -1;
      if (b.key === 'deepseek') return 1;
      const aActive = a.configured || a.requests > 0 || a.audio_seconds > 0 ? 1 : 0;
      const bActive = b.configured || b.requests > 0 || b.audio_seconds > 0 ? 1 : 0;
      if (aActive !== bActive) return bActive - aActive;
      return b.requests - a.requests;
    });
  }, [balance, summary, cnyPerUsd]);

  const todayCost = resolveDisplayCost(summary?.today, displayCurrency, cnyPerUsd);
  const monthCost = resolveDisplayCost(summary?.month, displayCurrency, cnyPerUsd);
  const monthCny = resolveDisplayCost(summary?.month, 'CNY', cnyPerUsd);
  const cacheRate = summary?.all_time.llm_cache_hit_rate ?? summary?.all_time.cache_hit_rate ?? 0;

  const featureRows = useMemo(() => {
    const items = [...(summary?.by_feature ?? [])];
    items.sort((a, b) => resolveDisplayCost(b, 'CNY', cnyPerUsd) - resolveDisplayCost(a, 'CNY', cnyPerUsd) || b.requests - a.requests);
    return items;
  }, [summary?.by_feature, cnyPerUsd]);
  const maxFeatureCost = Math.max(0.0001, ...featureRows.map(f => resolveDisplayCost(f, displayCurrency, cnyPerUsd)));

  const totalLedger = summary?.total ?? summary?.recent.length ?? 0;
  const softLimitNum = Number(softCny) || 0;
  const hardLimitNum = Number(hardCny) || 0;
  const monthUsedForGuard = guard?.used_cny ?? monthCny;

  return (
    <div className="space-y-4">
      {/* Header & Global Controls */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="m-0 text-[18px] font-semibold flex items-center gap-2">
            <Coins className="w-5 h-5 text-[var(--ll-accent)]" />
            API 用量、余额与预算风控中心
          </h2>
          <p className="mt-0.5 mb-0 text-[12.5px] text-[var(--ll-muted)]">
            全云端与本机服务透明记账（按原币分组聚合后折算 · 参考汇率 1 USD ≈ ¥{cnyPerUsd.toFixed(2)} · 本地时区 0 点切日）
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="nav-tabs" role="group" aria-label="主显示币种切换">
            <button
              type="button"
              onClick={() => setDisplayCurrency('CNY')}
              className={`tab ${displayCurrency === 'CNY' ? 'active' : ''}`}
            >
              人民币 CNY (¥)
            </button>
            <button
              type="button"
              onClick={() => setDisplayCurrency('USD')}
              className={`tab ${displayCurrency === 'USD' ? 'active' : ''}`}
            >
              美元 USD ($)
            </button>
          </div>

          {courses.length > 0 ? (
            <select
              aria-label="按课程筛选用量"
              value={courseFilter}
              onChange={e => { setCourseFilter(e.target.value); setOffset(0); }}
              className="px-2.5 py-1.5 rounded-lg border text-[12.5px]"
            >
              <option value="">全部课程汇总</option>
              {courses.map(c => <option key={c.id} value={c.id}>{c.code} · {c.title}</option>)}
            </select>
          ) : null}

          <Button size="sm" variant="primary" disabled={loading} onClick={() => void loadAll(true)}>
            <RefreshCw className={`w-3.5 h-3.5 ${loading ? 'animate-spin' : ''}`} />
            {loading ? '刷新中…' : '刷新官方余额与账本'}
          </Button>
        </div>
      </div>

      {error ? <p role="alert" className="banner error">{error}</p> : null}
      {testNotice ? <p role="status" className="banner info">{testNotice}</p> : null}
      {summary?.write_failures ? (
        <p role="status" className="banner warn">
          提示：本次会话有 {summary.write_failures} 条本地账本写入失败（不影响功能运行）。
        </p>
      ) : null}
      {guard?.paused ? (
        <p role="alert" className="banner warn">
          已触发月度后台硬预算上限（已用 ¥{guard.used_cny.toFixed(2)} / 上限 ¥{guard.monthly_hard_cny.toFixed(2)}，预留 ¥{guard.reserved_cny.toFixed(2)}）。后台 OCR/建库/精修/模拟卷已暂停，课上实时字幕、实时翻译与救场继续正常运行。
        </p>
      ) : (softLimitNum > 0 && monthUsedForGuard >= softLimitNum * 0.8) ? (
        <p role="alert" className="banner warn">
          本月估算消费已达 ¥{monthUsedForGuard.toFixed(2)}（已接近或超过月度软提醒 ¥{softLimitNum.toFixed(2)}）。
        </p>
      ) : null}

      {/* 4 KPI Summary Cards */}
      <section className="grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4 gap-3" aria-label="本地精确 Token 与费用总览">
        <SurfaceCard>
          <p className="m-0 text-[12px] font-medium text-[var(--ll-muted)]">今日估算消费（本地 0 点起）</p>
          <p className="mt-1.5 mb-1 text-[22px] font-bold ll-mono text-[var(--ll-accent)]">
            {fmtMoney(todayCost, displayCurrency)}
          </p>
          <p className="m-0 text-[12px] text-[var(--ll-muted)]">
            {summary?.today.requests ?? 0} 次调用 · {fmtTokens((summary?.today.prompt_tokens ?? 0) + (summary?.today.completion_tokens ?? 0))} Tokens
            {summary?.today.audio_seconds ? ` · 语音 ${formatDurationCompact(summary.today.audio_seconds)}` : ''}
          </p>
          {summary?.today.unpriced_requests ? (
            <Badge tone="warn" className="mt-1.5">含 {summary.today.unpriced_requests} 次未计价调用</Badge>
          ) : null}
        </SurfaceCard>

        <SurfaceCard>
          <p className="m-0 text-[12px] font-medium text-[var(--ll-muted)]">本月估算消费</p>
          <p className="mt-1.5 mb-1 text-[22px] font-bold ll-mono text-[var(--ll-accent)]">
            {fmtMoney(monthCost, displayCurrency)}
          </p>
          <p className="m-0 text-[12px] text-[var(--ll-muted)]">
            {summary?.month.requests ?? 0} 次调用 · {fmtTokens((summary?.month.prompt_tokens ?? 0) + (summary?.month.completion_tokens ?? 0))} Tokens
            {guard?.reserved_cny ? ` · 预留 ¥${guard.reserved_cny.toFixed(2)}` : ''}
          </p>
          {hardLimitNum > 0 ? (
            <div className="mt-2 space-y-1">
              <div className="h-1.5 rounded-full bg-[var(--ll-border-strong)] overflow-hidden">
                <div
                  className="h-full rounded-full transition-all"
                  style={{
                    width: `${Math.min(100, Math.round((monthUsedForGuard / hardLimitNum) * 100))}%`,
                    background: monthUsedForGuard >= hardLimitNum ? 'var(--ll-danger)' : 'var(--ll-accent)',
                  }}
                />
              </div>
              <p className="m-0 text-[11px] ll-mono text-[var(--ll-muted)]">
                硬上限进度 ¥{monthUsedForGuard.toFixed(2)} / ¥{hardLimitNum.toFixed(2)}
              </p>
            </div>
          ) : null}
        </SurfaceCard>

        <SurfaceCard>
          <p className="m-0 text-[12px] font-medium text-[var(--ll-muted)]">Prefix Cache 命中率（云端对话）</p>
          <p className="mt-1.5 mb-1 text-[22px] font-bold ll-mono text-[var(--ll-success)]">
            {`${(cacheRate * 100).toFixed(1)}%`}
          </p>
          <p className="m-0 text-[12px] text-[var(--ll-muted)]">
            累计命中缓存 {fmtTokens(summary?.all_time.cache_hit_tokens ?? 0)} Prompt Tokens
          </p>
        </SurfaceCard>

        <SurfaceCard>
          <p className="m-0 text-[12px] font-medium text-[var(--ll-muted)]">累计深度推理 & 语音转写</p>
          <p className="mt-1.5 mb-1 text-[22px] font-bold ll-mono text-[var(--ll-text)]">
            {fmtTokens(summary?.all_time.reasoning_tokens ?? 0)}
          </p>
          <p className="m-0 text-[12px] text-[var(--ll-muted)]">
            总请求 {summary?.all_time.requests ?? 0} 次
            {summary?.all_time.audio_seconds ? ` · 累计语音 ${formatDurationCompact(summary.all_time.audio_seconds)}` : ''}
          </p>
        </SurfaceCard>
      </section>

      {/* All Cloud & Local Services Independent Cards Grid (AUD-14) */}
      <section aria-label="全部云端与本机服务用量与余额">
        <div className="flex items-center justify-between mb-2">
          <h3 className="m-0 text-[15px] font-semibold">全服务提供商状态与独立账本（{serviceCards.length} 项）</h3>
        </div>
        <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-3">
          {serviceCards.map(svc => {
            const isDeepSeek = svc.key === 'deepseek';
            const isQwen = svc.key === 'qwen' || svc.key === 'dashscope';
            const providerRow = summary?.by_provider.find(p => p.key === svc.key || (isQwen && (p.key === 'qwen' || p.key === 'dashscope')));
            const costDisplay = displayCurrency === 'CNY' ? svc.estimated_cost_cny : svc.estimated_cost_usd;
            const probeTarget = PROBEABLE_SERVICES[svc.key];
            const consoleUrl = svc.console_url || (isQwen ? balance?.qwen.console_url : undefined);

            return (
              <SurfaceCard key={svc.key} className="flex flex-col justify-between gap-2.5">
                <div className="space-y-2">
                  <div className="flex items-center justify-between gap-2">
                    <strong className="text-[14px] truncate">{labelOf(PROVIDER_LABELS, svc.key)}</strong>
                    <div className="flex items-center gap-1 shrink-0">
                      <Badge tone={svc.configured ? 'success' : 'neutral'}>
                        {svc.configured ? '已配置' : '未配置'}
                      </Badge>
                      <Badge tone={svc.source === 'live' ? 'accent' : 'neutral'}>
                        {SOURCE_LABELS[svc.source] ?? svc.source}
                      </Badge>
                    </div>
                  </div>

                  {isDeepSeek && balance?.deepseek.balance ? (
                    <div className="space-y-1">
                      {balance.deepseek.balance.balance_infos.map(info => (
                        <div key={info.currency}>
                          <div className="text-[19px] font-bold ll-mono text-[var(--ll-accent)]">
                            {info.currency} {info.total_balance}
                          </div>
                          <p className="m-0 text-[11.5px] text-[var(--ll-muted)]">
                            充值 {info.topped_up_balance} · 赠金 {info.granted_balance} · {balance.deepseek.balance!.is_available ? '可用' : '不可用'} · {balance.deepseek.balance!.cached ? '5 分钟缓存' : '实时'}
                          </p>
                        </div>
                      ))}
                    </div>
                  ) : isDeepSeek && balance?.deepseek.error_message ? (
                    <p role="alert" className="m-0 text-[12px] text-[var(--ll-danger)]">{balance.deepseek.error_message}</p>
                  ) : (
                    <div>
                      <div className="text-[18px] font-bold ll-mono text-[var(--ll-text)]">
                        {svc.requests === 0 && svc.audio_seconds === 0
                          ? '尚无本机记录'
                          : svc.unpriced_requests > 0 && costDisplay === 0
                            ? '未计价'
                            : fmtMoney(costDisplay, displayCurrency)}
                      </div>
                      <p className="m-0 text-[11.5px] text-[var(--ll-muted)]">
                        {svc.requests} 次请求
                        {providerRow?.total_tokens ? ` · ${fmtTokens(providerRow.total_tokens)} Tokens` : ''}
                        {svc.audio_seconds > 0 ? ` · 语音 ${formatDurationCompact(svc.audio_seconds)}` : ''}
                      </p>
                    </div>
                  )}

                  {isDeepSeek && (svc.requests > 0 || (providerRow?.requests ?? 0) > 0) ? (
                    <p className="m-0 text-[11.5px] text-[var(--ll-muted)]">
                      本机账本：{svc.requests || providerRow?.requests || 0} 次 · 约 {fmtMoney(costDisplay, displayCurrency)}
                    </p>
                  ) : null}

                  {svc.unpriced_requests > 0 ? (
                    <Badge tone="warn">含 {svc.unpriced_requests} 次未计价（非免费）</Badge>
                  ) : null}

                  {isQwen && balance?.qwen.notice ? (
                    <p className="m-0 text-[11.5px] text-[var(--ll-muted)]">{balance.qwen.notice}</p>
                  ) : null}
                </div>

                <div className="flex flex-wrap items-center gap-1.5 pt-2 border-t border-[var(--ll-border)]">
                  {probeTarget ? (
                    <Button
                      size="xs"
                      variant="secondary"
                      disabled={Boolean(testingKey)}
                      onClick={() => void handleTestService(svc.key)}
                    >
                      <Wifi className="w-3 h-3" />
                      {testingKey === svc.key ? '探测中…' : '测通'}
                    </Button>
                  ) : null}
                  {consoleUrl ? (
                    <Button
                      size="xs"
                      variant="secondary"
                      disabled={!bridge?.openExternal}
                      onClick={async () => {
                        setError(null);
                        try {
                          const result = await bridge?.openExternal?.(consoleUrl);
                          if (!result?.opened) setError('无法打开官方账单，请检查桌面端的链接权限。');
                        } catch {
                          setError('无法打开官方账单，请检查系统默认浏览器。');
                        }
                      }}
                    >
                      <ExternalLink className="w-3 h-3" />
                      {isQwen ? '前往阿里云百炼控制台查看账单' : '打开官方账单'}
                    </Button>
                  ) : null}
                </div>
              </SurfaceCard>
            );
          })}
        </div>
      </section>

      {/* Feature Breakdown & Monthly Hard Budget Guard (D3, D8, C6) */}
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-3.5">
        <SurfaceCard aria-label="功能场景费用分布" className="space-y-3">
          <h3 className="m-0 text-[14.5px] font-semibold flex items-center gap-2">
            <BarChart3 className="w-4 h-4 text-[var(--ll-accent)]" />
            各功能场景消耗分布
          </h3>
          {featureRows.length === 0 ? (
            <p className="hint">暂无按功能统计的数据，使用实时翻译、课件 OCR 或刷题批改后将自动聚合。</p>
          ) : (
            <div className="space-y-2.5">
              {featureRows.slice(0, 10).map(item => {
                const cost = resolveDisplayCost(item, displayCurrency, cnyPerUsd);
                const pct = Math.max(4, Math.round((cost / maxFeatureCost) * 100));
                return (
                  <div key={item.key} className="space-y-1">
                    <div className="flex items-center justify-between gap-2 text-[12px]">
                      <span className="font-medium truncate">{labelOf(FEATURE_TAG_LABELS, item.key)}</span>
                      <span className="ll-mono text-[var(--ll-muted)] shrink-0">
                        {item.requests} 次 · {item.audio_seconds ? formatDurationCompact(item.audio_seconds) : `${fmtTokens(item.total_tokens)} tok`} ·{' '}
                        <strong className="text-[var(--ll-text)]">
                          {item.unpriced_requests && cost === 0 ? '未计价' : fmtMoney(cost, displayCurrency)}
                        </strong>
                      </span>
                    </div>
                    <div className="h-1.5 rounded-full bg-[var(--ll-border)] overflow-hidden">
                      <div className="h-full rounded-full bg-[var(--ll-accent)]" style={{ width: `${pct}%` }} />
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </SurfaceCard>

        <SurfaceCard aria-label="月度预算与后台风控护栏" className="space-y-3">
          <div className="flex items-center justify-between gap-2">
            <h3 className="m-0 text-[14.5px] font-semibold flex items-center gap-2">
              <ShieldCheck className="w-4 h-4 text-[var(--ll-accent)]" />
              月度预算护栏与自定义模型费率
            </h3>
            {guard ? (
              <Badge tone={guard.paused ? 'danger' : guard.monthly_hard_cny > 0 ? 'success' : 'neutral'}>
                {guard.paused ? '已触发硬上限' : guard.monthly_hard_cny > 0 ? '护栏已开启' : '硬上限未启用'}
              </Badge>
            ) : null}
          </div>
          <p className="m-0 text-[12px] text-[var(--ll-muted)]">
            月度硬上限<strong>仅控制本机可核算的后台批任务</strong>（课件 OCR、向量建库、PPT 精修、模拟卷）；绝不中断课上实时字幕、实时翻译与救场。其他客户端与厂商延迟扣费仍可能使官方账单高于此值。
          </p>

          <form className="space-y-3" onSubmit={e => void handleSaveBudget(e)}>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 text-[12.5px]">
              <label className="flex flex-col gap-1">
                <span>月度软提醒阈值（CNY，0 关闭）</span>
                <input
                  type="number"
                  min={0}
                  step={1}
                  value={softCny}
                  onChange={e => setSoftCny(e.target.value)}
                  className="px-2.5 py-1.5 rounded-lg border ll-mono"
                />
              </label>
              <label className="flex flex-col gap-1">
                <span>月度后台硬上限（CNY，0 关闭）</span>
                <input
                  type="number"
                  min={0}
                  step={1}
                  value={hardCny}
                  onChange={e => setHardCny(e.target.value)}
                  className="px-2.5 py-1.5 rounded-lg border ll-mono"
                />
              </label>
            </div>

            <div className="space-y-2">
              <button
                type="button"
                onClick={() => setRatesExpanded(v => !v)}
                className="text-[12px] font-medium text-[var(--ll-accent)] bg-transparent border-0 p-0 cursor-pointer"
              >
                {ratesExpanded ? '▾ 收起自定义 / Embedding 模型费率表' : `▸ 配置自定义 / Embedding 模型费率（${customRates.length} 条）`}
              </button>

              {ratesExpanded ? (
                <div className="space-y-2 p-2.5 rounded-xl bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)]">
                  {customRates.map((rate, idx) => (
                    <div key={idx} className="grid grid-cols-2 sm:grid-cols-6 gap-1.5 items-center text-[11.5px]">
                      <select
                        value={rate.provider}
                        onChange={e => setCustomRates(prev => prev.map((r, i) => (i === idx ? { ...r, provider: e.target.value as 'custom' | 'embedding' } : r)))}
                        className="px-1.5 py-1 rounded border"
                      >
                        <option value="custom">自定义网关</option>
                        <option value="embedding">向量模型</option>
                      </select>
                      <input
                        value={rate.model}
                        placeholder="模型名"
                        onChange={e => setCustomRates(prev => prev.map((r, i) => (i === idx ? { ...r, model: e.target.value } : r)))}
                        className="px-1.5 py-1 rounded border ll-mono sm:col-span-2"
                      />
                      <select
                        value={rate.currency}
                        onChange={e => setCustomRates(prev => prev.map((r, i) => (i === idx ? { ...r, currency: e.target.value as 'CNY' | 'USD' } : r)))}
                        className="px-1.5 py-1 rounded border"
                      >
                        <option value="CNY">CNY</option>
                        <option value="USD">USD</option>
                      </select>
                      <input
                        type="number"
                        step="0.01"
                        title="每 1M 输入（未命中缓存）单价"
                        value={rate.input_cache_miss_per_1m}
                        onChange={e => setCustomRates(prev => prev.map((r, i) => (i === idx ? { ...r, input_cache_miss_per_1m: Number(e.target.value) || 0 } : r)))}
                        className="px-1.5 py-1 rounded border ll-mono"
                      />
                      <div className="flex items-center gap-1">
                        <input
                          type="number"
                          step="0.01"
                          title="每 1M 输出单价"
                          value={rate.output_per_1m}
                          onChange={e => setCustomRates(prev => prev.map((r, i) => (i === idx ? { ...r, output_per_1m: Number(e.target.value) || 0 } : r)))}
                          className="w-full px-1.5 py-1 rounded border ll-mono"
                        />
                        <button
                          type="button"
                          aria-label="删除自定义费率"
                          onClick={() => setCustomRates(prev => prev.filter((_, i) => i !== idx))}
                          className="p-1 bg-transparent border-0 text-[var(--ll-danger)] cursor-pointer"
                        >
                          <Trash2 className="w-3.5 h-3.5" />
                        </button>
                      </div>
                    </div>
                  ))}
                  <Button
                    size="xs"
                    variant="secondary"
                    onClick={() => setCustomRates(prev => [
                      ...prev,
                      { provider: 'custom', model: '', currency: 'CNY', input_cache_hit_per_1m: 0.5, input_cache_miss_per_1m: 2, output_per_1m: 8 },
                    ])}
                  >
                    <Plus className="w-3 h-3" /> 添加费率条目
                  </Button>
                </div>
              ) : null}
            </div>

            <div className="flex items-center gap-2">
              <Button type="submit" size="sm" variant="primary" disabled={budgetSaving}>
                {budgetSaving ? '保存中…' : '保存预算与费率'}
              </Button>
            </div>
            {budgetNotice ? <p role="status" className="banner info">{budgetNotice}</p> : null}
          </form>
        </SurfaceCard>
      </div>

      {/* Filterable & Paginated Ledger Table (AUD-18) */}
      <SurfaceCard aria-label="近期 API 调用账本" className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h3 className="m-0 text-[15px] font-semibold">调用明细账本（零正文 / 零密钥脱敏）</h3>
            <p className="m-0 text-[12px] text-[var(--ll-muted)]">共 {totalLedger} 条记录 · 每页 {PAGE_SIZE} 条</p>
          </div>
          <div className="flex flex-wrap items-center gap-2 text-[12px]">
            <Filter className="w-3.5 h-3.5 text-[var(--ll-muted)]" />
            <select
              aria-label="按厂商筛选账本"
              value={providerFilter}
              onChange={e => { setProviderFilter(e.target.value); setOffset(0); }}
              className="px-2 py-1 rounded-lg border"
            >
              <option value="">全部厂商</option>
              {Object.entries(PROVIDER_LABELS).slice(0, 12).map(([k, v]) => (
                <option key={k} value={k}>{v}</option>
              ))}
            </select>
            <select
              aria-label="按场景筛选账本"
              value={featureFilter}
              onChange={e => { setFeatureFilter(e.target.value); setOffset(0); }}
              className="px-2 py-1 rounded-lg border"
            >
              <option value="">全部功能场景</option>
              {Object.entries(FEATURE_TAG_LABELS).map(([k, v]) => (
                <option key={k} value={k}>{v}</option>
              ))}
            </select>
            <select
              aria-label="按状态筛选账本"
              value={statusFilter}
              onChange={e => { setStatusFilter(e.target.value); setOffset(0); }}
              className="px-2 py-1 rounded-lg border"
            >
              <option value="">全部状态</option>
              <option value="ok">成功</option>
              <option value="error">失败</option>
              <option value="timeout">超时</option>
              <option value="rate_limited">限流</option>
            </select>
          </div>
        </div>

        {summary && summary.recent.length > 0 ? (
          <>
            <div className="table-wrap">
              <table className="usage-table">
                <thead>
                  <tr>
                    <th>时间</th>
                    <th>提供商 / 模型</th>
                    <th>功能场景</th>
                    <th>输入 / 缓存 / 输出 / 语音</th>
                    <th>估算费用</th>
                    <th>耗时 / 状态</th>
                  </tr>
                </thead>
                <tbody>
                  {summary.recent.map(row => {
                    const isUnpriced = row.price_status === 'unknown' || row.price_status === 'unpriced';
                    const rowCost = row.currency === displayCurrency
                      ? row.estimated_cost
                      : displayCurrency === 'CNY'
                        ? row.estimated_cost * cnyPerUsd
                        : row.estimated_cost / cnyPerUsd;
                    return (
                      <tr key={row.id}>
                        <td className="ll-mono text-[11.5px] whitespace-nowrap text-[var(--ll-muted)]">
                          {formatRelativeDateTime(row.created_at)}
                        </td>
                        <td>
                          <div className="flex flex-wrap items-center gap-1.5">
                            <strong>{labelOf(PROVIDER_LABELS, row.provider)}</strong>
                            <span className="ll-mono text-[11.5px] text-[var(--ll-muted)]">{row.model || '-'}</span>
                            {row.is_probe ? <Badge>探测</Badge> : null}
                          </div>
                        </td>
                        <td>{labelOf(FEATURE_TAG_LABELS, row.feature_tag)}</td>
                        <td className="ll-mono text-[12px] whitespace-nowrap">
                          {row.audio_seconds && row.audio_seconds > 0
                            ? `语音 ${formatDurationCompact(row.audio_seconds)}`
                            : `${fmtTokens(row.prompt_tokens)} / ${fmtTokens(row.cache_hit_tokens)} / ${fmtTokens(row.completion_tokens)}`}
                        </td>
                        <td className="ll-mono whitespace-nowrap">
                          {isUnpriced ? (
                            <Badge tone="warn" title={labelOf(PRICE_STATUS_LABELS, row.price_status)}>未计价</Badge>
                          ) : (
                            <span title={`原币 ${row.currency} ${row.estimated_cost.toFixed(5)}`}>
                              {fmtMoney(rowCost, displayCurrency)}
                            </span>
                          )}
                        </td>
                        <td className="whitespace-nowrap">
                          <span className="ll-mono text-[11.5px] text-[var(--ll-muted)] mr-1.5">{row.latency_ms}ms</span>
                          <Badge tone={row.status === 'ok' ? 'success' : row.status === 'rate_limited' ? 'warn' : 'danger'}>
                            {labelOf(USAGE_STATUS_LABELS, row.status)}
                          </Badge>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>

            {totalLedger > PAGE_SIZE ? (
              <div className="flex items-center justify-between pt-2 text-[12px]">
                <span className="text-[var(--ll-muted)]">
                  显示第 {offset + 1}–{Math.min(totalLedger, offset + summary.recent.length)} 条，共 {totalLedger} 条
                </span>
                <div className="flex items-center gap-1.5">
                  <Button size="xs" variant="secondary" disabled={offset === 0 || loading} onClick={() => setOffset(o => Math.max(0, o - PAGE_SIZE))}>
                    <ChevronLeft className="w-3.5 h-3.5" /> 上一页
                  </Button>
                  <Button size="xs" variant="secondary" disabled={offset + PAGE_SIZE >= totalLedger || loading} onClick={() => setOffset(o => o + PAGE_SIZE)}>
                    下一页 <ChevronRight className="w-3.5 h-3.5" />
                  </Button>
                </div>
              </div>
            ) : null}
          </>
        ) : (
          <EmptyState
            icon={<Coins className="w-7 h-7" />}
            title="暂无符合条件的调用记录"
            description="开启课堂实时双语翻译、课件视觉 OCR、全课溯源问答或模拟卷批改后，每次 Token、语音时长与费用都会透明记录于此。"
          />
        )}
      </SurfaceCard>
    </div>
  );
}
