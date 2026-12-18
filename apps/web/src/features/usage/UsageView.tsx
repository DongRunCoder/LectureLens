import { useCallback, useEffect, useState } from 'react';
import {
  fetchUsageBalance,
  fetchUsageSummary,
  testProviderConnection,
  type UsageBalanceResponse,
  type UsageSummary,
} from '../../shared/api';
import type { CoreEndpoint, DesktopBridge } from '../../shared/desktop';

function fmtTokens(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}K`;
  return String(n);
}

function fmtCost(amount: number, currency = 'USD'): string {
  const symbol = currency === 'CNY' ? '¥' : '$';
  return `${symbol}${amount.toFixed(4)}`;
}

export function UsageView({ endpoint, bridge }: { endpoint: CoreEndpoint; bridge?: DesktopBridge }) {
  const [summary, setSummary] = useState<UsageSummary | null>(null);
  const [balance, setBalance] = useState<UsageBalanceResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [testNotice, setTestNotice] = useState<string | null>(null);
  const [budgetUSD, setBudgetUSD] = useState<number>(10);

  const loadAll = useCallback(async (forceBalance = false) => {
    setLoading(true);
    setError(null);
    try {
      const [sum, bal] = await Promise.all([
        fetchUsageSummary(endpoint),
        fetchUsageBalance(endpoint, forceBalance),
      ]);
      setSummary(sum);
      setBalance(bal);
    } catch (e) {
      setError(e instanceof Error ? e.message : '加载 API 用量数据失败');
    } finally {
      setLoading(false);
    }
  }, [endpoint]);

  useEffect(() => { void loadAll(false); }, [loadAll]);

  async function handleTestProvider(provider: 'deepseek' | 'siliconflow' | 'embedding') {
    const label = provider === 'deepseek' ? 'DeepSeek 官方' : provider === 'siliconflow' ? '硅基流动' : '编码模型 (Embedding)';
    setTestNotice(`正在探测 ${label} 连通性…`);
    try {
      const res = await testProviderConnection(endpoint, provider);
      setTestNotice(res.ok ? (res.detail ?? `${label} 连通性正常。`) : `测试未通过：${res.error_message ?? '请检查配置'}`);
      if (res.ok) await loadAll(false);
    } catch (e) {
      setTestNotice(e instanceof Error ? e.message : '连通性探测失败');
    }
  }

  const qwenRow = summary?.by_provider.find(p => p.key === 'qwen');
  const dsRow = summary?.by_provider.find(p => p.key === 'deepseek');
  const sfRow = summary?.by_provider.find(p => p.key === 'siliconflow');
  const monthCost = summary?.month.estimated_cost ?? 0;
  const budgetRatio = budgetUSD > 0 ? monthCost / budgetUSD : 0;

  return (
    <div className="workspace-stack">
      <div className="section-row">
        <div>
          <h2>API 用量与账户余额</h2>
          <p className="hint">透明追踪 DeepSeek 与 Qwen 的每次 Token 消耗、Prefix Cache 缓存节省与估算费用。</p>
        </div>
        <div className="topbar-actions">
          <button type="button" className="btn secondary" onClick={() => void handleTestProvider('deepseek')}>
            测试 DeepSeek（0 Token）
          </button>
          <button type="button" className="btn secondary" onClick={() => void handleTestProvider('siliconflow')}>
            测试硅基流动
          </button>
          <button type="button" className="btn secondary" onClick={() => void handleTestProvider('embedding')}>
            测试编码模型
          </button>
          <button type="button" className="btn primary" onClick={() => void loadAll(true)} disabled={loading}>
            {loading ? '刷新中…' : '刷新官方余额与账本'}
          </button>
        </div>
      </div>

      {error ? <p role="alert" className="banner error">{error}</p> : null}
      {testNotice ? <p role="status" className="banner info">{testNotice}</p> : null}
      {budgetRatio >= 0.8 ? (
        <p role="alert" className="banner warn">
          本月估算消费已达 {fmtCost(monthCost)}（预算提醒阈值 ${budgetUSD.toFixed(2)}），可随时在设置中调整或优先使用本地离线模式。
        </p>
      ) : null}

      <section className="two-col" aria-label="模型提供商余额状态">
        <article className="card">
          <h3>DeepSeek 官方账户余额</h3>
          {!balance?.deepseek.configured ? (
            <p className="hint">尚未配置 DeepSeek API Key，请先前往「设置与系统自检」页通过 OS 钥匙串加密保存。</p>
          ) : balance.deepseek.error_message ? (
            <p role="alert" className="hint">{balance.deepseek.error_message}</p>
          ) : balance.deepseek.balance ? (
            <div className="balance-list">
              {balance.deepseek.balance.balance_infos.map(info => (
                <div key={info.currency} className="balance-item">
                  <span className="metric">{info.currency} {info.total_balance}</span>
                  <span className="hint">充值 {info.topped_up_balance} · 赠金 {info.granted_balance}</span>
                </div>
              ))}
              <p className="hint">
                账户状态：{balance.deepseek.balance.is_available ? '可用' : '不可用'} ·
                {balance.deepseek.balance.cached ? ' 5 分钟缓存' : ' 实时拉取'} · 本地累计请求 {dsRow?.requests ?? 0} 次
              </p>
            </div>
          ) : (
            <p className="hint">正在查询 DeepSeek 官方余额…</p>
          )}
        </article>

        <article className="card">
          <h3>Qwen（阿里云百炼 / 视觉与兜底）& 硅基流动用量</h3>
          <p className="metric">
            百炼：{qwenRow ? `${fmtTokens(qwenRow.total_tokens)} Tokens · 约 ${fmtCost(qwenRow.estimated_cost, qwenRow.currency)}` : '尚无记录'}
          </p>
          <p className="hint">
            硅基流动：{sfRow ? `${sfRow.requests} 次 · ${fmtTokens(sfRow.total_tokens)} Tokens · 约 ${fmtCost(sfRow.estimated_cost, sfRow.currency)}` : '本机尚无调用记录'}
          </p>
          <p className="hint">百炼状态：{balance?.qwen.configured ? '已配置兜底/视觉 Key' : '未配置（OCR 将降级 DeepSeek/硅基/本地）'}</p>
          <p className="hint">{balance?.qwen.notice}</p>
          {balance?.qwen.console_url ? (
            <button
              type="button"
              className="btn secondary small"
              onClick={() => void bridge?.openExternal?.(balance.qwen.console_url)}
              disabled={!bridge?.openExternal}
            >
              前往阿里云百炼控制台查看账单
            </button>
          ) : null}
        </article>
      </section>

      <section className="grid" aria-label="本地精确 Token 统计">
        <article className="card">
          <h3>今日估算消费</h3>
          <p className="metric">{fmtCost(summary?.today.estimated_cost ?? 0)}</p>
          <p className="hint">{summary?.today.requests ?? 0} 次调用 · {fmtTokens((summary?.today.prompt_tokens ?? 0) + (summary?.today.completion_tokens ?? 0))} Tokens</p>
        </article>
        <article className="card">
          <h3>本月估算消费</h3>
          <p className="metric">{fmtCost(monthCost)}</p>
          <label className="budget-control">
            月度软预算提醒（USD）
            <input
              type="number"
              min={1}
              max={1000}
              step={1}
              value={budgetUSD}
              onChange={e => setBudgetUSD(Math.max(1, Number(e.target.value) || 1))}
            />
          </label>
        </article>
        <article className="card">
          <h3>Prefix Cache 命中率</h3>
          <p className="metric">{`${((summary?.all_time.cache_hit_rate ?? 0) * 100).toFixed(1)}%`}</p>
          <p className="hint">累计命中缓存 {fmtTokens(summary?.all_time.cache_hit_tokens ?? 0)} Prompt Tokens</p>
        </article>
        <article className="card">
          <h3>累计推理（Reasoner）</h3>
          <p className="metric">{fmtTokens(summary?.all_time.reasoning_tokens ?? 0)}</p>
          <p className="hint">累计总请求 {summary?.all_time.requests ?? 0} 次</p>
        </article>
      </section>

      <section className="card" aria-label="近期 API 调用账本">
        <h3>近期调用明细（零正文/零密钥脱敏账本）</h3>
        {summary && summary.recent.length > 0 ? (
          <div className="table-wrap">
            <table className="usage-table">
              <thead>
                <tr>
                  <th>提供商 / 模型</th>
                  <th>功能场景</th>
                  <th>Prompt / 缓存命中</th>
                  <th>Completion</th>
                  <th>估算费用</th>
                  <th>耗时 / 状态</th>
                </tr>
              </thead>
              <tbody>
                {summary.recent.map(row => (
                  <tr key={row.id}>
                    <td><strong>{row.provider}</strong> · {row.model}</td>
                    <td>{row.feature_tag}</td>
                    <td>{fmtTokens(row.prompt_tokens)} / {fmtTokens(row.cache_hit_tokens)}</td>
                    <td>{fmtTokens(row.completion_tokens)}</td>
                    <td>{fmtCost(row.estimated_cost, row.currency)}</td>
                    <td>{row.latency_ms}ms · {row.status}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <p className="hint">暂无本地调用记录。后续开启实时双语翻译、PPT 精修或真题预测后，每次 Token 与费用将自动记录在此。</p>
        )}
      </section>
    </div>
  );
}
