import { useEffect, useState } from 'react';
import type { CoreEndpoint } from '../../shared/desktop';
import { formatClock } from '../../shared/formatClock';
import { fetchSnapshotImage, listLectureSnapshots, type SnapshotItem } from '../../shared/studyApi';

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

export function SnapshotTimeline({ endpoint, lectureId, snapshots }: {
  endpoint: CoreEndpoint;
  lectureId: string;
  snapshots: SnapshotItem[];
}) {
  const owned = snapshots.filter(item => item.lecture_id === lectureId);
  if (owned.length === 0) return null;
  return (
    <section className="intel-box" aria-label="黑板截屏时间轴快照">
      <h3>板书及公式快照（{owned.length}）</h3>
      <ul className="item-list">
        {owned.map(snap => (
          <li key={snap.id} className="item outline-item">
            <div className="bm-body">
              <p><code className="time-pill">{formatClock(snap.timestamp_ms)}</code> <span className="hint">{snap.parse_source}</span></p>
              <SnapshotPreview key={JSON.stringify([endpoint.baseUrl, endpoint.token, snap.id])} endpoint={endpoint} snapshot={snap} />
              {snap.ocr_markdown ? <pre className="slide-pre">{snap.ocr_markdown}</pre> : null}
            </div>
          </li>
        ))}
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

  return <>
    <button type="button" className="btn secondary small" aria-expanded={open} onClick={toggle}>
      {open ? '收起板书原图' : '查看板书原图'}
    </button>
    {open && url ? <img src={url} alt={`${formatClock(time)} 的板书原图`} style={{ maxWidth: '100%', display: 'block' }} /> : null}
    {open && error ? <p role="alert">{error}</p> : null}
    {open && !url && !error ? <p role="status">正在读取原图…</p> : null}
  </>;
}
