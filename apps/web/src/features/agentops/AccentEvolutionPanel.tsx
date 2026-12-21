import { Check, RefreshCw, RotateCcw, Volume2 } from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';
import {
  applyAccentCandidate,
  listAccentCandidates,
  rollbackAccentCandidate,
  type AccentCandidate,
} from '../../services/phase3Api';
import type { CoreEndpoint } from '../../shared/desktop';
import { useWorkspace } from '../../stores/WorkspaceContext';
import { Badge, Button, SurfaceCard } from '../../ui/primitives';

export function AccentEvolutionPanel({ endpoint }: { endpoint: CoreEndpoint }) {
  const { activeCourseId } = useWorkspace();
  const [candidates, setCandidates] = useState<AccentCandidate[]>([]);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async () => {
    try {
      const list = await listAccentCandidates(endpoint, activeCourseId);
      setCandidates(list);
    } catch {
      // Older test mocks may not define /rsi/accent-candidates.
    }
  }, [endpoint, activeCourseId]);

  useEffect(() => {
    void load();
  }, [load]);

  async function handleApply(item: AccentCandidate) {
    setBusyId(item.id);
    setError(null);
    setNotice(null);
    try {
      await applyAccentCandidate(endpoint, item.id, item.revision);
      setNotice(`已将「${item.original} → ${item.correction}」沉淀至本课实时热词库与纠偏词典。`);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : '应用口音纠偏失败');
    } finally {
      setBusyId(null);
    }
  }

  async function handleRollback(item: AccentCandidate) {
    setBusyId(item.id);
    setError(null);
    setNotice(null);
    try {
      await rollbackAccentCandidate(endpoint, item.id, item.revision);
      setNotice(`已回滚口音纠偏规则「${item.original} → ${item.correction}」。`);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : '回滚口音纠偏失败');
    } finally {
      setBusyId(null);
    }
  }

  return (
    <SurfaceCard aria-label="教授口音纠偏自进化">
      <div className="flex flex-wrap items-center justify-between gap-2 mb-3">
        <div>
          <h3 className="m-0 text-[15px] font-semibold flex items-center gap-2">
            <Volume2 className="w-4 h-4 text-[var(--ll-accent)]" />
            教授口音与术语纠偏自进化（零 Token 实战 RSI）
          </h3>
          <p className="mt-1 mb-0 text-[12.5px] text-[var(--ll-muted)]">
            自动汇总课后 Diff-Guard 中你人工采纳的口音错词对，应用后直接反哺下节课实时热词库与 RAG 检索同义词。
          </p>
        </div>
        <Button size="xs" variant="secondary" onClick={() => void load()}>
          <RefreshCw className="w-3.5 h-3.5" /> 刷新候选
        </Button>
      </div>

      {error ? <p role="alert" className="banner error mb-2">{error}</p> : null}
      {notice ? <p role="status" className="banner info mb-2">{notice}</p> : null}

      {candidates.length === 0 ? (
        <p className="m-0 text-[12.5px] text-[var(--ll-muted)]">
          暂未积累高频教授口音错词候选。在「课后精修」采纳口音修正后，系统会自动挖掘并展示于此。
        </p>
      ) : (
        <div className="space-y-2">
          {candidates.map(item => (
            <div
              key={item.id}
              className="px-3 py-2.5 rounded-xl bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)] flex flex-wrap items-center justify-between gap-2 text-[12.5px]"
            >
              <div className="min-w-0 space-y-0.5">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="line-through text-[var(--ll-danger)]">{item.original}</span>
                  <span className="text-[var(--ll-muted)]">→</span>
                  <strong className="text-[var(--ll-success)]">{item.correction}</strong>
                  <Badge>频次 {item.frequency}</Badge>
                  <Badge tone={item.status === 'applied' || item.status === 'confirmed' || item.status === 'active' ? 'success' : 'accent'}>
                    {item.status === 'applied' || item.status === 'confirmed' || item.status === 'active' ? '已生效' : `置信度 ${Math.round(item.confidence * 100)}%`}
                  </Badge>
                </div>
                {item.context ? <p className="m-0 text-[11.5px] text-[var(--ll-muted)] truncate">{item.context}</p> : null}
              </div>
              <div className="flex items-center gap-1.5">
                {item.status !== 'applied' && item.status !== 'confirmed' && item.status !== 'active' ? (
                  <Button size="xs" variant="primary" disabled={busyId === item.id} onClick={() => void handleApply(item)}>
                    <Check className="w-3.5 h-3.5" /> 应用
                  </Button>
                ) : (
                  <Button size="xs" variant="secondary" disabled={busyId === item.id} onClick={() => void handleRollback(item)}>
                    <RotateCcw className="w-3.5 h-3.5" /> 回滚
                  </Button>
                )}
              </div>
            </div>
          ))}
        </div>
      )}
    </SurfaceCard>
  );
}
