import { useCallback, useEffect, useState } from 'react';
import {
  analyzeCrossCourseROI,
  applyCrossCourseBridge,
  listCrossCourseClusters,
  type SharedCourseCluster,
  type TutorSession,
} from '../../shared/agentApi';
import type { CoreEndpoint } from '../../shared/desktop';
import { labelOf, REASON_LABELS } from '../../shared/labels';

export function CrossCourseROIPanel({
  endpoint,
  onStartTutorSession,
}: {
  endpoint: CoreEndpoint;
  onStartTutorSession?: (session: TutorSession) => void;
}) {
  const [clusters, setClusters] = useState<SharedCourseCluster[]>([]);
  const [shortcuts, setShortcuts] = useState<SharedCourseCluster[]>([]);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [sourceByCluster, setSourceByCluster] = useState<Record<string, string>>({});

  const loadClusters = useCallback(async () => {
    const res = await listCrossCourseClusters(endpoint).catch(() => ({ clusters: [], transfer_shortcuts: [] }));
    setClusters(res.clusters);
    setShortcuts(res.transfer_shortcuts);
  }, [endpoint]);

  useEffect(() => {
    void loadClusters();
  }, [loadClusters]);

  async function handleAnalyze() {
    setBusy(true);
    setNotice(null);
    try {
      const rep = await analyzeCrossCourseROI(endpoint);
      setClusters(rep.clusters);
      setShortcuts(rep.transfer_shortcuts);
      setSourceByCluster({});
      setNotice(
        `跨课分析完成：扫描 ${rep.scanned_courses} 门课 / ${rep.scanned_concepts} 个概念，发现 ${rep.clusters.length} 组公共高性价比知识点（其中 ${rep.transfer_shortcuts.length} 组具备以熟带生迁移捷径）。` +
        (rep.degraded ? `（降级说明：${labelOf(REASON_LABELS, rep.degraded_reason, '使用本地关键词聚类')}）` : ''),
      );
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '跨课分析失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleStartBridgeTutor(cl: SharedCourseCluster) {
    setBusy(true);
    try {
      const res = await applyCrossCourseBridge(endpoint, cl.id, { action: 'start_tutor' });
      if (res.session && onStartTutorSession) {
        onStartTutorSession(res.session);
      } else {
        setNotice(`已为「${cl.canonical_name}」创建跨课联合苏格拉底辅导会话。`);
      }
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '启动跨课辅导失败');
    } finally {
      setBusy(false);
    }
  }

  async function handleSoftSync(cl: SharedCourseCluster) {
    const primary = sourceByCluster[cl.id];
    if (!cl.members.some(member => member.course_id === primary && member.mastery_status === 'mastered' && !member.due_for_review)) return;
    setBusy(true);
    setNotice(null);
    try {
      const res = await applyCrossCourseBridge(endpoint, cl.id, {
        action: 'soft_sync',
        primary_course_id: primary,
      });
      setNotice(res.note_zh ?? '已保存跨课迁移提示。');
      if (res.transfer_hints) {
        const hints = res.transfer_hints;
        setClusters(previous => previous.map(cluster => cluster.id === cl.id ? {
          ...cluster,
          transfer_hints: [...(cluster.transfer_hints ?? []).filter(hint => hint.source_course_id !== primary), ...hints],
        } : cluster));
      }
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '保存迁移提示失败');
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="card" aria-label="跨课程公共知识点与学习性价比地图">
      <div className="section-head">
        <div>
          <h2>跨课程公共知识点 · 学习性价比地图（Study ROI）</h2>
          <p className="hint">
            自动识别 2~4 门课的同源数学/算法/定量内核，按「多课联合考点权重 × FSRS 遗忘紧迫度 × DAG 解锁度 ÷ 迁移耗时」排序，帮你优先学一鱼多吃的最值知识点。
          </p>
        </div>
        <button type="button" className="btn primary small" disabled={busy} onClick={() => void handleAnalyze()}>
          扫描多课公共知识点
        </button>
      </div>

      {notice ? <p role="status" className="banner info">{notice}</p> : null}

      {shortcuts.length > 0 ? (
        <div className="catchup-card">
          <strong>🚀 以熟带生 · 知识迁移捷径（{shortcuts.length} 组）</strong>
          <ul className="catchup-points">
            {shortcuts.map(sc => (
              <li key={sc.id}>
                <strong>{sc.canonical_name}</strong>（ROI {sc.roi_score.toFixed(1)}）— {sc.transfer_tip_zh}
              </li>
            ))}
          </ul>
        </div>
      ) : null}

      {clusters.length === 0 ? (
        <p className="hint">
          暂无跨课公共知识点缓存。确保至少有 2 门课（可在「MCP 与生态」一键同步内置 3 门 Demo Canvas 课程），然后点击上方「扫描多课公共知识点」。
        </p>
      ) : (
        <ul className="item-list">
          {clusters.map((cl, idx) => {
            const sources = cl.members.filter(member => member.mastery_status === 'mastered' && !member.due_for_review);
            const source = sourceByCluster[cl.id] ?? '';
            return (
            <li key={cl.id} className="list-item">
              <div className="stack-sm">
                <div>
                  <strong>#{idx + 1} {cl.canonical_name}</strong>{' '}
                  <span className="badge">ROI {cl.roi_score.toFixed(1)}</span>{' '}
                  <span className="badge">覆盖 {cl.course_count} 门课</span>{' '}
                  {cl.unlock_count > 0 ? <span className="badge">解锁 {cl.unlock_count} 个下游点</span> : null}{' '}
                  {cl.transfer_ready ? <span className="badge warn">🚀 以熟带生 6 折省时</span> : null}
                </div>
                <p className="hint">{cl.essence_zh}</p>
                <div className="diff-chips">
                  {cl.members.map(m => (
                    <span key={m.id} className={m.mastery_status === 'mastered' ? 'diff-chip' : 'diff-chip warn'}>
                      {m.course_code}: {m.local_name}（权重 {m.exam_weight.toFixed(0)} · 掌握 {(m.mastery_score * 100).toFixed(0)}%）
                    </span>
                  ))}
                </div>
                <p className="hint">{cl.transfer_tip_zh}</p>
                {cl.transfer_hints?.length ? (
                  <ul className="catchup-points" aria-label={`${cl.canonical_name}的迁移提示`}>
                    {cl.transfer_hints.map(hint => (
                      <li key={JSON.stringify([hint.source_course_id, hint.source_topic, hint.target_course_id, hint.target_topic])}>
                        从 {hint.source_course_code} 的「{hint.source_topic}」复习 {hint.target_course_code} 的「{hint.target_topic}」，再做一道快检。
                      </li>
                    ))}
                  </ul>
                ) : null}
              </div>
              <div className="override-group">
                <button type="button" className="btn primary small" disabled={busy} onClick={() => void handleStartBridgeTutor(cl)}>
                  联合苏格拉底辅导
                </button>
                <select aria-label={`${cl.canonical_name}的迁移来源课程`} disabled={busy || sources.length === 0} value={source}
                  onChange={event => setSourceByCluster(prev => ({ ...prev, [cl.id]: event.target.value }))}>
                  <option value="">{sources.length ? '选择已掌握的来源课程' : '暂无已掌握且未到期的来源考点'}</option>
                  {sources.map(member => <option key={member.id} value={member.course_id}>{member.course_code} · {member.local_name}</option>)}
                </select>
                <button type="button" className="btn secondary small" disabled={busy || !sources.some(member => member.course_id === source)} onClick={() => void handleSoftSync(cl)}>
                  保存迁移提示
                </button>
              </div>
            </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}
