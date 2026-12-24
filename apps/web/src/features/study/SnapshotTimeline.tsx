import { Camera } from 'lucide-react';
import { useEffect, useState } from 'react';
import type { CoreEndpoint } from '../../shared/desktop';
import { formatClock } from '../../shared/formatClock';
import { labelOf, PARSE_SOURCE_LABELS, REASON_LABELS } from '../../shared/labels';
import { fetchSnapshotImage, listLectureSnapshots, type SnapshotItem } from '../../shared/studyApi';
import { MarkdownMath } from '../../ui/MarkdownMath';
import { Badge, EmptyState } from '../../ui/primitives';

export function ReviewSnapshots({ endpoint, lectureId }: { endpoint: CoreEndpoint; lectureId: string }) {
  const [snapshots, setSnapshots] = useState<SnapshotItem[]>([]);
  const [error, setError] = useState(false);
  const { baseUrl, token } = endpoint;

  useEffect(() => {
    const request = new AbortController();
    void listLectureSnapshots({ baseUrl, token }, lectureId, request.signal).then(items => {
      if (!request.signal.aborted) setSnapshots(items);
    }).catch(() => {
      if (!request.signal.aborted) setError(true);
    });
    return () => request.abort();
  }, [baseUrl, token, lectureId]);

  if (error) return <p role="alert" className="banner error">加载本节课的板书快照失败。</p>;
  return <SnapshotTimeline endpoint={endpoint} lectureId={lectureId} snapshots={snapshots} />;
}

export function SnapshotTimeline({
  endpoint,
  lectureId,
  snapshots,
  showEmpty = false,
}: {
  endpoint: CoreEndpoint;
  lectureId: string;
  snapshots: SnapshotItem[];
  showEmpty?: boolean;
}) {
  const owned = snapshots.filter(item => item.lecture_id === lectureId);
  if (owned.length === 0) {
    if (!showEmpty) return null;
    return (
      <EmptyState
        icon={<Camera className="w-6 h-6" />}
        title="暂无板书及公式快照"
        description="上课时按 Alt+S 一键截屏或上传手机拍的黑板/白板照片（支持 PNG/JPG/WebP/HEIC），原图即时保存并支持公式 OCR。"
      />
    );
  }
  return (
    <section className="intel-box" aria-label="黑板截屏时间轴快照">
      <h3>板书及公式快照（{owned.length}）</h3>
      <ul className="item-list">
        {owned.map(snap => {
          const statusKey = snap.processing_status || snap.parse_source;
          const statusTone =
            statusKey === 'failed' ? 'danger'
            : statusKey === 'queued' || statusKey === 'running' ? 'accent'
            : statusKey === 'paused' || snap.degraded ? 'warn'
            : 'success';
          return (
            <li key={snap.id} className="item outline-item">
              <div className="bm-body space-y-2">
                <div className="flex flex-wrap items-center gap-1.5">
                  <code className="time-pill ll-mono">{formatClock(snap.timestamp_ms)}</code>
                  <Badge tone={statusTone}>{labelOf(PARSE_SOURCE_LABELS, statusKey)}</Badge>
                  {snap.parse_source && snap.processing_status && snap.parse_source !== snap.processing_status ? (
                    <span className="text-[11.5px] text-[var(--ll-muted)]">{labelOf(PARSE_SOURCE_LABELS, snap.parse_source)}</span>
                  ) : null}
                </div>
                {snap.degraded && snap.degraded_reason ? (
                  <p className="m-0 text-[11.5px] text-[var(--ll-warn)]">
                    降级提示：{labelOf(REASON_LABELS, snap.degraded_reason)}
                  </p>
                ) : null}
                {snap.error_code ? (
                  <p className="m-0 text-[11.5px] text-[var(--ll-danger)]">
                    识别提示：{labelOf(REASON_LABELS, snap.error_code)}（原图已保存，仍可查看）
                  </p>
                ) : null}
                <SnapshotPreview key={JSON.stringify([endpoint.baseUrl, endpoint.token, snap.id])} endpoint={endpoint} snapshot={snap} />
                {snap.ocr_markdown ? (
                  <div className="p-2.5 rounded-lg bg-[var(--ll-surface)] border border-[var(--ll-border)]">
                    <MarkdownMath content={snap.ocr_markdown} />
                  </div>
                ) : null}
              </div>
            </li>
          );
        })}
      </ul>
    </section>
  );
}

function SnapshotPreview({ endpoint, snapshot }: { endpoint: CoreEndpoint; snapshot: SnapshotItem }) {
  const [open, setOpen] = useState(false);
  const [url, setUrl] = useState('');
  const [error, setError] = useState('');
  const { baseUrl, token } = endpoint;
  const { id, lecture_id: lectureId, timestamp_ms: time } = snapshot;

  useEffect(() => {
    if (!open) return;
    const request = new AbortController();
    let objectUrl = '';
    void fetchSnapshotImage({ baseUrl, token }, lectureId, id, request.signal).then(blob => {
      if (request.signal.aborted) return;
      objectUrl = URL.createObjectURL(blob);
      setUrl(objectUrl);
    }).catch(err => {
      if (!request.signal.aborted) setError(err instanceof Error ? err.message : '加载板书原图失败。');
    });
    return () => {
      request.abort();
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [baseUrl, token, id, lectureId, open]);

  function toggle() {
    setUrl('');
    setError('');
    setOpen(!open);
  }

  return (
    <div className="space-y-1.5">
      <button type="button" className="btn secondary small" aria-expanded={open} onClick={toggle}>
        {open ? '收起板书原图' : '查看板书原图'}
      </button>
      {open && url ? (
        <img
          src={url}
          alt={`${formatClock(time)} 的板书原图`}
          className="rounded-lg border border-[var(--ll-border)] max-w-full block"
        />
      ) : null}
      {open && error ? <p role="alert" className="banner error">{error}</p> : null}
      {open && !url && !error ? <p role="status" className="hint">正在读取原图…</p> : null}
    </div>
  );
}
