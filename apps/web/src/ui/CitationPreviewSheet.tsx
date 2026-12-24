import { Camera, ChevronLeft, ChevronRight, FileText, Headphones, Loader2, Play, Square, ZoomIn, ZoomOut } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import {
  fetchDocumentPagePreview,
  fetchProtectedImageBlob,
  type DocumentPagePreview,
} from '../services/streamingApi';
import type { CoreEndpoint } from '../shared/desktop';
import { formatClock } from '../shared/formatClock';
import { fetchAudioChunkBlob } from '../shared/liveApi';
import { fetchSnapshotImage } from '../shared/studyApi';
import type { CitationTarget } from '../stores/WorkspaceContext';
import { MarkdownMath } from './MarkdownMath';
import { Badge, Button, Sheet } from './primitives';

export function CitationPreviewSheet({
  endpoint,
  target,
  onClose,
}: {
  endpoint: CoreEndpoint | null;
  target: CitationTarget | null;
  onClose: () => void;
}) {
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [preview, setPreview] = useState<DocumentPagePreview | null>(null);
  const [pdfImageUrl, setPdfImageUrl] = useState<string | null>(null);
  const [snapshotImageUrl, setSnapshotImageUrl] = useState<string | null>(null);
  const [pptxImages, setPptxImages] = useState<string[]>([]);
  const [pageOffset, setPageOffset] = useState(0);
  const [zoom, setZoom] = useState<1 | 1.5 | 2>(1);
  const [playingAudio, setPlayingAudio] = useState(false);
  const audioRef = useRef<HTMLAudioElement | null>(null);
  const audioUrlRef = useRef<string | null>(null);

  useEffect(() => {
    setPageOffset(0);
    setZoom(1);
  }, [target]);

  const currentPageNo = target?.pageNo ? Math.max(1, target.pageNo + pageOffset) : undefined;

  useEffect(() => {
    const urlsToRevoke: string[] = [];
    const controller = new AbortController();
    setPreview(null);
    setPdfImageUrl(null);
    setSnapshotImageUrl(null);
    setPptxImages([]);
    setError(null);

    if (!endpoint || !target) {
      setLoading(false);
      return;
    }

    if (target.kind === 'snapshot' && target.lectureId && target.snapshotId) {
      setLoading(true);
      void (async () => {
        try {
          const blob = await fetchSnapshotImage(endpoint, target.lectureId!, target.snapshotId!, controller.signal);
          if (controller.signal.aborted) return;
          const objectUrl = URL.createObjectURL(blob);
          urlsToRevoke.push(objectUrl);
          setSnapshotImageUrl(objectUrl);
        } catch (err) {
          if (!controller.signal.aborted) {
            setError(err instanceof Error ? err.message : '加载板书原图失败');
          }
        } finally {
          if (!controller.signal.aborted) setLoading(false);
        }
      })();
      return () => {
        controller.abort();
        for (const u of urlsToRevoke) URL.revokeObjectURL(u);
      };
    }

    if (target.kind !== 'slide' || !target.documentId || !currentPageNo) {
      setLoading(false);
      return;
    }

    setLoading(true);
    void (async () => {
      try {
        const res = await fetchDocumentPagePreview(endpoint, target.documentId!, currentPageNo, controller.signal);
        if (controller.signal.aborted) return;
        setPreview(res);
        if (res.render_kind === 'pdf_image' && res.image_url) {
          const blob = await fetchProtectedImageBlob(endpoint, res.image_url, controller.signal);
          if (controller.signal.aborted) return;
          const objectUrl = URL.createObjectURL(blob);
          urlsToRevoke.push(objectUrl);
          setPdfImageUrl(objectUrl);
        } else if (res.render_kind === 'pptx_structured' && res.image_urls?.length) {
          const loaded: string[] = [];
          for (const rel of res.image_urls.slice(0, 6)) {
            if (controller.signal.aborted) break;
            try {
              const blob = await fetchProtectedImageBlob(endpoint, rel, controller.signal);
              const objectUrl = URL.createObjectURL(blob);
              urlsToRevoke.push(objectUrl);
              loaded.push(objectUrl);
            } catch {
              // Skip broken slide asset without failing text preview.
            }
          }
          if (!controller.signal.aborted) setPptxImages(loaded);
        }
      } catch (err) {
        if (!controller.signal.aborted) {
          setError(err instanceof Error ? err.message : '加载课件预览失败');
        }
      } finally {
        if (!controller.signal.aborted) setLoading(false);
      }
    })();

    return () => {
      controller.abort();
      for (const u of urlsToRevoke) URL.revokeObjectURL(u);
    };
  }, [endpoint, target, currentPageNo]);

  useEffect(() => {
    return () => {
      audioRef.current?.pause();
      if (audioUrlRef.current) URL.revokeObjectURL(audioUrlRef.current);
    };
  }, [target]);

  async function toggleAudioPlayback() {
    if (!endpoint || !target?.lectureId || !target.chunkId) return;
    if (playingAudio && audioRef.current) {
      audioRef.current.pause();
      setPlayingAudio(false);
      return;
    }
    setError(null);
    try {
      const controller = new AbortController();
      const { blob, startMs } = await fetchAudioChunkBlob(endpoint, target.lectureId, target.chunkId, controller.signal);
      if (audioUrlRef.current) URL.revokeObjectURL(audioUrlRef.current);
      const url = URL.createObjectURL(blob);
      audioUrlRef.current = url;
      const audio = new Audio(url);
      audioRef.current = audio;
      const offsetSec = target.timestampMs !== undefined ? Math.max(0, (target.timestampMs - startMs) / 1000) : 0;
      audio.onloadedmetadata = () => {
        if (offsetSec > 0 && Number.isFinite(audio.duration) && offsetSec < audio.duration) {
          audio.currentTime = offsetSec;
        }
      };
      audio.onended = () => setPlayingAudio(false);
      await audio.play();
      setPlayingAudio(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : '播放原声失败');
    }
  }

  const canPrev = target?.kind === 'slide' && Boolean(currentPageNo && currentPageNo > 1);
  const canNext = target?.kind === 'slide' && Boolean(currentPageNo && (!target.maxPageNo || currentPageNo < target.maxPageNo));
  const hasZoomableImage = Boolean(pdfImageUrl || snapshotImageUrl);

  return (
    <Sheet
      open={Boolean(target)}
      onOpenChange={open => { if (!open) onClose(); }}
      title={target ? `${target.citation}${target.title ? ` · ${target.title}` : ''}` : '引用溯源预览'}
      description={
        target?.kind === 'transcript' && target.timestampMs !== undefined
          ? `课堂原声时间戳 ${formatClock(target.timestampMs)}`
          : target?.kind === 'snapshot'
            ? `板书快照原图${target.timestampMs !== undefined ? ` · ${formatClock(target.timestampMs)}` : ''}`
            : currentPageNo
              ? `课件第 ${currentPageNo} 页原件溯源`
              : '本地知识库证据预览'
      }
    >
      {!target ? null : (
        <div className="space-y-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <Badge tone="accent">
                {target.kind === 'slide' ? <FileText className="w-3 h-3" /> : target.kind === 'snapshot' ? <Camera className="w-3 h-3" /> : <Headphones className="w-3 h-3" />}
                {target.kind === 'slide' ? '课件原页' : target.kind === 'snapshot' ? '板书快照' : '课堂原声'}
              </Badge>
              {currentPageNo ? <Badge>第 {currentPageNo} 页</Badge> : null}
              {target.timestampMs !== undefined ? <Badge className="ll-mono">{formatClock(target.timestampMs)}</Badge> : null}
            </div>

            <div className="flex items-center gap-1">
              {target.kind === 'slide' && currentPageNo ? (
                <>
                  <Button size="xs" variant="secondary" disabled={!canPrev || loading} onClick={() => setPageOffset(o => o - 1)} aria-label="上一页">
                    <ChevronLeft className="w-3.5 h-3.5" /> 上一页
                  </Button>
                  <Button size="xs" variant="secondary" disabled={!canNext || loading} onClick={() => setPageOffset(o => o + 1)} aria-label="下一页">
                    下一页 <ChevronRight className="w-3.5 h-3.5" />
                  </Button>
                </>
              ) : null}
              {hasZoomableImage ? (
                <>
                  <Button size="xs" variant="ghost" disabled={zoom === 1} onClick={() => setZoom(z => (z === 2 ? 1.5 : 1))} aria-label="缩小原图">
                    <ZoomOut className="w-3.5 h-3.5" />
                  </Button>
                  <span className="ll-mono text-[11px] text-[var(--ll-muted)]">{Math.round(zoom * 100)}%</span>
                  <Button size="xs" variant="ghost" disabled={zoom === 2} onClick={() => setZoom(z => (z === 1 ? 1.5 : 2))} aria-label="放大原图">
                    <ZoomIn className="w-3.5 h-3.5" />
                  </Button>
                </>
              ) : null}
            </div>
          </div>

          {error ? <p role="alert" className="banner error">{error}</p> : null}

          {loading ? (
            <div className="flex items-center gap-2 py-8 justify-center text-[var(--ll-muted)]">
              <Loader2 className="w-4 h-4 animate-spin" />
              <span>正在安全加载原件预览…</span>
            </div>
          ) : null}

          {snapshotImageUrl ? (
            <div className="rounded-xl overflow-auto border border-[var(--ll-border)] bg-[var(--ll-surface-subtle)] max-h-[60vh]">
              <img
                src={snapshotImageUrl}
                alt="板书快照原图"
                style={{ width: `${zoom * 100}%`, maxWidth: 'none' }}
                className="h-auto block"
              />
            </div>
          ) : null}

          {preview?.render_kind === 'pdf_image' && pdfImageUrl ? (
            <div className="rounded-xl overflow-auto border border-[var(--ll-border)] bg-[var(--ll-surface-subtle)] max-h-[60vh]">
              <img
                src={pdfImageUrl}
                alt={`PDF 第 ${preview.page_no} 页`}
                style={{ width: `${zoom * 100}%`, maxWidth: 'none' }}
                className="h-auto block"
              />
            </div>
          ) : null}

          {preview?.render_kind === 'pptx_structured' ? (
            <div className="rounded-2xl border border-[var(--ll-border)] bg-[var(--ll-surface-subtle)] p-4 space-y-3">
              {preview.title ? <h3 className="m-0 text-[15px] font-semibold text-[var(--ll-text)]">{preview.title}</h3> : null}
              {preview.bullets && preview.bullets.length > 0 ? (
                <ul className="m-0 pl-4 space-y-1.5 text-[13px] text-[var(--ll-text)]">
                  {preview.bullets.map((b, idx) => (
                    <li key={idx} style={{ marginLeft: `${Math.min(b.level, 3) * 12}px` }}>
                      <MarkdownMath content={b.text} />
                    </li>
                  ))}
                </ul>
              ) : null}
              {preview.formulas && preview.formulas.length > 0 ? (
                <div className="space-y-1.5 pt-2 border-t border-[var(--ll-border)]">
                  <p className="m-0 text-[11.5px] font-semibold text-[var(--ll-muted)]">原生公式提取</p>
                  {preview.formulas.map((f, idx) => (
                    <MarkdownMath key={idx} content={f.includes('$') ? f : `$$${f}$$`} />
                  ))}
                </div>
              ) : null}
              {preview.charts && preview.charts.length > 0 ? (
                <div className="space-y-1 pt-2 border-t border-[var(--ll-border)]">
                  <p className="m-0 text-[11.5px] font-semibold text-[var(--ll-muted)]">图表信息</p>
                  {preview.charts.map((c, idx) => <MarkdownMath key={idx} content={c} />)}
                </div>
              ) : null}
              {preview.smart_art && preview.smart_art.length > 0 ? (
                <div className="space-y-1 pt-2 border-t border-[var(--ll-border)]">
                  <p className="m-0 text-[11.5px] font-semibold text-[var(--ll-muted)]">SmartArt 结构</p>
                  {preview.smart_art.map((s, idx) => <MarkdownMath key={idx} content={s} />)}
                </div>
              ) : null}
              {preview.tables?.map((tbl, tIdx) => (
                <div key={tIdx} className="overflow-x-auto">
                  <table className="data-table">
                    <tbody>
                      {tbl.map((row, rIdx) => (
                        <tr key={rIdx}>
                          {row.map((cell, cIdx) => (
                            rIdx === 0 ? <th key={cIdx}>{cell}</th> : <td key={cIdx}>{cell}</td>
                          ))}
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              ))}
              {pptxImages.length > 0 ? (
                <div className="grid grid-cols-1 gap-2">
                  {pptxImages.map((src, i) => (
                    <img key={i} src={src} alt={`幻灯片插图 ${i + 1}`} className="w-full rounded-lg border border-[var(--ll-border)]" />
                  ))}
                </div>
              ) : null}
              {preview.missing_reasons && preview.missing_reasons.length > 0 ? (
                <p className="m-0 text-[11.5px] text-[var(--ll-warn)]">提示：{preview.missing_reasons.join('；')}</p>
              ) : null}
              {preview.notes ? (
                <div className="pt-2 border-t border-[var(--ll-border)]">
                  <p className="m-0 text-[11.5px] font-semibold text-[var(--ll-muted)]">演讲者备注</p>
                  <MarkdownMath content={preview.notes} className="mt-1 text-[12.5px] text-[var(--ll-text-secondary)]" />
                </div>
              ) : null}
            </div>
          ) : null}

          {target.kind === 'transcript' && target.lectureId && target.chunkId ? (
            <div className="flex items-center gap-2">
              <Button variant="primary" size="sm" onClick={() => void toggleAudioPlayback()}>
                {playingAudio ? <Square className="w-3.5 h-3.5" /> : <Play className="w-3.5 h-3.5" />}
                {playingAudio ? '停止播放原声' : '播放对应课堂原声'}
              </Button>
            </div>
          ) : null}

          {target.snippet ? (
            <div className="rounded-xl border border-[var(--ll-border)] bg-[var(--ll-surface-subtle)] p-3.5">
              <p className="m-0 mb-1.5 text-[11.5px] font-semibold uppercase tracking-wide text-[var(--ll-muted)]">匹配原文摘录</p>
              <MarkdownMath content={target.snippet} />
            </div>
          ) : null}
        </div>
      )}
    </Sheet>
  );
}
