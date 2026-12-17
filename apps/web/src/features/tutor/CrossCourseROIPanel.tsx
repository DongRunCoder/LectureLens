import { useCallback, useEffect, useState } from 'react';
import {
  analyzeCrossCourseROI,
  applyCrossCourseBridge,
  listCrossCourseClusters,
  type SharedCourseCluster,
  type TutorSession,
} from '../../shared/agentApi';
import type { CoreEndpoint } from '../../shared/desktop';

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
      setNotice(
        `跨课分析完成：扫描 ${rep.scanned_courses} 门课 / ${rep.scanned_concepts} 个概念，发现 ${rep.clusters.length} 组公共高性价比知识点（其中 ${rep.transfer_shortcuts.length} 组具备以熟带生迁移捷径）。`,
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
    setBusy(true);
    try {
      const primary = cl.members[0]?.course_id;
      const res = await applyCrossCourseBridge(endpoint, cl.id, {
        action: 'soft_sync',
        primary_course_id: primary,
        outcome: 'mastered',
      });
      setNotice(res.note_zh ?? '已完成主攻课程更新与兄弟课程软同步。');
      await handleAnalyze();
    } catch (err) {
      setNotice(err instanceof Error ? err.message : '软同步失败');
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
          {clusters.map((cl, idx) => (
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
              </div>
              <div className="override-group">
                <button type="button" className="btn primary small" disabled={busy} onClick={() => void handleStartBridgeTutor(cl)}>
                  联合苏格拉底辅导
                </button>
                <button type="button" className="btn secondary small" disabled={busy} onClick={() => void handleSoftSync(cl)}>
                  ✅ 已吃透（兄弟课软同步）
                </button>
              </div>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
