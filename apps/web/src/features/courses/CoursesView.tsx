import { BookmarkCheck, Camera, Plus, Sparkles, Trash2, Upload } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import {
  createBookmark,
  createCourse,
  createLecture,
  deleteBookmark,
  deleteCourse,
  deleteLecture,
  listBookmarks,
  setBookmarkResolved,
  type Bookmark,
  type BookmarkTag,
} from '../../shared/api';
import type { CoreEndpoint, DesktopBridge } from '../../shared/desktop';
import { formatClock } from '../../shared/formatClock';
import type { CatchupResult } from '../../shared/intelApi';
import { BOOKMARK_TAG_LABELS, labelOf, LECTURE_STATUS_LABELS } from '../../shared/labels';
import { uploadLectureSnapshot, type SnapshotItem } from '../../shared/studyApi';
import { useLiveCapture } from '../../stores/LiveCaptureContext';
import { useWorkspace, WorkspaceProvider } from '../../stores/WorkspaceContext';
import { Badge, Button, EmptyState, Modal } from '../../ui/primitives';
import { LiveClassroomPanel } from '../live/LiveClassroomPanel';
import { LiveIntelPanel } from '../live/LiveIntelPanel';
import { SnapshotTimeline } from '../study/SnapshotTimeline';

type CompanionTab = 'bookmarks' | 'snapshots' | 'intel';

export function CoursesView(props: CoursesProps) {
  const ws = useWorkspace();
  return ws.hasProvider ? <CoursePanel {...props} /> : (
    <WorkspaceProvider endpoint={props.endpoint} courseListVersion={props.courseListVersion}>
      <CoursePanel {...props} />
    </WorkspaceProvider>
  );
}

interface CoursesProps {
  endpoint: CoreEndpoint;
  bridge?: DesktopBridge;
  shortcutEvent: { action: string; seq: number } | null;
  onCaptureLock?: (locked: boolean) => void;
  onRecordingWarning?: (message: string | null) => void;
  courseListVersion?: number;
}

function CoursePanel({ endpoint, bridge, shortcutEvent, onCaptureLock, onRecordingWarning }: CoursesProps) {
  const ws = useWorkspace();
  const liveCapture = useLiveCapture();
  const captureLocked = liveCapture.captureLocked;
  const {
    courses, lectures, activeCourseId: selectedCourseId, activeLectureId: selectedLectureId,
    setActiveCourseId: setSelectedCourseId, setActiveLectureId: setSelectedLectureId,
    refreshCourses, refreshLectures,
  } = ws;
  const [bookmarks, setBookmarks] = useState<Bookmark[]>([]);
  const [snapshots, setSnapshots] = useState<SnapshotItem[]>([]);
  const [incomingCatchup, setIncomingCatchup] = useState<CatchupResult | null>(null);
  const [segmentCount, setSegmentCount] = useState(0);
  const [liveElapsedMs, setLiveElapsedMs] = useState<number>(0);
  const [intelShortcut, setIntelShortcut] = useState<CoursesProps['shortcutEvent']>(null);
  const [companionTab, setCompanionTab] = useState<CompanionTab>('bookmarks');

  const [createCourseOpen, setCreateCourseOpen] = useState(false);
  const [createLectureOpen, setCreateLectureOpen] = useState(false);
  const [confirmation, setConfirmation] = useState<{ kind: 'course' | 'lecture'; id: string; title: string } | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [boardBusy, setBoardBusy] = useState(false);
  const [deleteNotice, setDeleteNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const [courseCode, setCourseCode] = useState('');
  const [courseTitle, setCourseTitle] = useState('');
  const [courseTerm, setCourseTerm] = useState('');
  const [lectureTitle, setLectureTitle] = useState('');
  const [bookmarkNote, setBookmarkNote] = useState('');

  const captureLockedRef = useRef(captureLocked);
  captureLockedRef.current = captureLocked;
  const activeCourseRef = useRef(selectedCourseId);
  activeCourseRef.current = selectedCourseId;
  const bookmarkRequest = useRef(0);
  const [creating, setCreating] = useState(false);
  const creatingRef = useRef(false);
  const deletingRef = useRef(false);
  const lastBookmarkShortcut = useRef(shortcutEvent?.seq);

  useEffect(() => {
    if (companionTab !== 'intel') setIntelShortcut(null);
  }, [companionTab]);

  const refreshBookmarks = useCallback(async (lectureId: string) => {
    const request = ++bookmarkRequest.current;
    if (!lectureId) return;
    try {
      const list = await listBookmarks(endpoint, lectureId);
      if (request === bookmarkRequest.current) setBookmarks(list);
    } catch (e) {
      if (request === bookmarkRequest.current) setError(e instanceof Error ? e.message : '加载打点失败');
    }
  }, [endpoint]);

  useEffect(() => {
    setBookmarks([]);
    setIncomingCatchup(null);
    setIntelShortcut(null);
    setSnapshots([]);
    void refreshBookmarks(selectedLectureId);
  }, [selectedLectureId, refreshBookmarks]);

  const onLectureUpdated = useCallback(() => {
    void refreshLectures(selectedCourseId);
  }, [refreshLectures, selectedCourseId]);

  const onBookmarksChanged = useCallback(() => {
    void refreshBookmarks(selectedLectureId);
    onLectureUpdated();
  }, [refreshBookmarks, selectedLectureId, onLectureUpdated]);

  const onIncomingCatchup = useCallback((res: CatchupResult | null) => {
    setIncomingCatchup(res);
    if (res) setCompanionTab('intel');
  }, []);

  const currentLectures = lectures.filter(lecture => lecture.course_id === selectedCourseId);
  const activeCourse = courses.find(c => c.id === selectedCourseId) ?? null;
  const activeLecture = currentLectures.find(l => l.id === selectedLectureId) ?? null;

  const quickBookmark = useCallback(async (tag: BookmarkTag, note = '') => {
    if (!selectedLectureId) return;
    setError(null);
    try {
      await createBookmark(endpoint, selectedLectureId, { tag, timestamp_ms: liveElapsedMs, note });
      setBookmarkNote('');
      await Promise.all([refreshBookmarks(selectedLectureId), refreshLectures(selectedCourseId)]);
    } catch (e) {
      setError(e instanceof Error ? e.message : '创建打点失败');
    }
  }, [endpoint, selectedLectureId, selectedCourseId, liveElapsedMs, refreshBookmarks, refreshLectures]);

  useEffect(() => {
    if (!shortcutEvent || shortcutEvent.seq === lastBookmarkShortcut.current) return;
    lastBookmarkShortcut.current = shortcutEvent.seq;
    if (!selectedLectureId) return;
    if (shortcutEvent.action === 'live:catchup') {
      setCompanionTab('intel');
      setIntelShortcut(shortcutEvent);
      return;
    }
    const map: Record<string, BookmarkTag> = {
      'bookmark:confused': 'confused',
      'bookmark:important': 'important',
      'bookmark:ddl': 'ddl',
    };
    const tag = map[shortcutEvent.action];
    if (tag) void quickBookmark(tag, '快捷一键打点');
  }, [shortcutEvent, selectedLectureId, quickBookmark]);

  async function handleAddCourse(e: React.FormEvent) {
    e.preventDefault();
    if (creatingRef.current || captureLockedRef.current || !courseCode.trim() || !courseTitle.trim()) return;
    creatingRef.current = true;
    setCreating(true);
    setError(null);
    try {
      const created = await createCourse(endpoint, { code: courseCode.trim(), title: courseTitle.trim(), term: courseTerm.trim() });
      setCourseCode('');
      setCourseTitle('');
      setCourseTerm('');
      setCreateCourseOpen(false);
      await refreshCourses();
      if (!captureLockedRef.current) setSelectedCourseId(created.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : '新建课程失败');
    } finally {
      creatingRef.current = false;
      setCreating(false);
    }
  }

  async function handleAddLecture(e: React.FormEvent) {
    e.preventDefault();
    if (creatingRef.current || captureLockedRef.current || !selectedCourseId || !lectureTitle.trim()) return;
    creatingRef.current = true;
    setCreating(true);
    setError(null);
    try {
      const created = await createLecture(endpoint, selectedCourseId, { title: lectureTitle.trim() });
      setLectureTitle('');
      setCreateLectureOpen(false);
      await Promise.all([refreshLectures(selectedCourseId), refreshCourses()]);
      if (!captureLockedRef.current && activeCourseRef.current === selectedCourseId) setSelectedLectureId(created.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : '新建课时失败');
    } finally {
      creatingRef.current = false;
      setCreating(false);
    }
  }

  async function handleConfirmedDelete() {
    const target = confirmation;
    if (!target || deletingRef.current || captureLockedRef.current) return;
    deletingRef.current = true;
    setDeleting(true);
    setError(null);
    setDeleteNotice(null);
    try {
      const result = target.kind === 'course' ? await deleteCourse(endpoint, target.id) : await deleteLecture(endpoint, target.id);
      setConfirmation(null);
      if (result.cleanup_pending) setDeleteNotice('记录已删除。暂时无法移除的本地文件会在后台重试清理。');
      await refreshCourses();
      if (target.kind === 'lecture') await refreshLectures(activeCourseRef.current);
    } catch (err) {
      setError(err instanceof Error ? err.message : '删除失败');
    } finally {
      deletingRef.current = false;
      setDeleting(false);
    }
  }

  async function handleUploadBoardPhoto(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file || !selectedLectureId) return;
    setBoardBusy(true);
    setError(null);
    try {
      const snap = await uploadLectureSnapshot(endpoint, selectedLectureId, file, liveElapsedMs, file.name, true);
      setSnapshots(prev => [...prev, snap]);
      setCompanionTab('snapshots');
    } catch (err) {
      setError(err instanceof Error ? err.message : '上传黑板照片失败');
    } finally {
      setBoardBusy(false);
    }
  }

  async function handleQuickCaptureScreen() {
    if (!selectedLectureId || !bridge?.captureScreenPng) return;
    setBoardBusy(true);
    setError(null);
    try {
      const cap = await bridge.captureScreenPng();
      if (!cap.ok || !cap.pngBase64) {
        setError('未获取到桌面屏幕画面，可改用「上传照片」按钮。');
        return;
      }
      const bin = atob(cap.pngBase64);
      const bytes = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
      const snap = await uploadLectureSnapshot(endpoint, selectedLectureId, new Blob([bytes], { type: 'image/png' }), liveElapsedMs, 'board.png', true);
      setSnapshots(prev => [...prev, snap]);
      setCompanionTab('snapshots');
    } catch (err) {
      setError(err instanceof Error ? err.message : '截屏 OCR 失败');
    } finally {
      setBoardBusy(false);
    }
  }

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5 overflow-hidden">
      {/* Compact 48px macOS Course & Lecture Context Bar (AUD-31 / D4) */}
      <section
        aria-label="课程与课时切换栏"
        className="shrink-0 rounded-2xl bg-[var(--ll-surface)] border border-[var(--ll-border)] shadow-[var(--ll-shadow-sm)] px-3.5 py-2 flex flex-wrap items-center justify-between gap-2"
      >
        <div className="flex flex-wrap items-center gap-2 min-w-0">
          <div className="flex items-center gap-1">
            <select
              aria-label="选择课程"
              value={selectedCourseId}
              disabled={captureLocked || courses.length === 0}
              onChange={e => setSelectedCourseId(e.target.value)}
              className="px-2.5 py-1 rounded-lg border text-[12.5px] font-medium max-w-[220px] truncate"
            >
              {courses.length === 0 ? <option value="">暂无课程</option> : null}
              {courses.map(c => (
                <option key={c.id} value={c.id}>{c.code} · {c.title}</option>
              ))}
            </select>
            <Button
              size="xs"
              variant="secondary"
              disabled={captureLocked}
              onClick={() => setCreateCourseOpen(true)}
              aria-label="打开新建课程弹窗"
              title="新建课程"
            >
              <Plus className="w-3.5 h-3.5" /> 课程
            </Button>
            {activeCourse ? (
              <button
                type="button"
                className="icon-del"
                disabled={captureLocked || deleting}
                aria-label={`删除课程 ${activeCourse.code}`}
                title={`删除课程 ${activeCourse.code}`}
                onClick={() => setConfirmation({ kind: 'course', id: activeCourse.id, title: `${activeCourse.code} ${activeCourse.title}` })}
              >
                <Trash2 className="w-3.5 h-3.5" />
              </button>
            ) : null}
          </div>

          <span className="text-[var(--ll-border-strong)]">/</span>

          <div className="flex items-center gap-1">
            <select
              aria-label="选择课时"
              value={selectedLectureId}
              disabled={captureLocked || currentLectures.length === 0}
              onChange={e => setSelectedLectureId(e.target.value)}
              className="px-2.5 py-1 rounded-lg border text-[12.5px] font-medium max-w-[260px] truncate"
            >
              {currentLectures.length === 0 ? <option value="">{selectedCourseId ? '暂无课时' : '请先选课程'}</option> : null}
              {currentLectures.map(l => (
                <option key={l.id} value={l.id}>
                  {l.title}（{labelOf(LECTURE_STATUS_LABELS, l.status)} · ❓{l.confused_count}）
                </option>
              ))}
            </select>
            <Button
              size="xs"
              variant="primary"
              disabled={captureLocked || !selectedCourseId}
              onClick={() => setCreateLectureOpen(true)}
              aria-label="打开新建课时弹窗"
              title="新建课时"
            >
              <Plus className="w-3.5 h-3.5" /> 课时
            </Button>
            {activeLecture ? (
              <button
                type="button"
                className="icon-del"
                disabled={captureLocked || deleting}
                aria-label={`删除课时 ${activeLecture.title}`}
                title={`删除课时 ${activeLecture.title}`}
                onClick={() => setConfirmation({ kind: 'lecture', id: activeLecture.id, title: activeLecture.title })}
              >
                <Trash2 className="w-3.5 h-3.5" />
              </button>
            ) : null}
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-1.5 text-[12px]">
          {activeCourse?.term ? <Badge>{activeCourse.term}</Badge> : null}
          {activeLecture ? (
            <Badge tone="accent">{labelOf(LECTURE_STATUS_LABELS, activeLecture.status)}</Badge>
          ) : null}
          {captureLocked ? <Badge tone="danger">录音中（已锁定切换）</Badge> : null}
        </div>
      </section>

      {error || ws.loadError ? <p role="alert" className="banner error shrink-0">{error ?? ws.loadError}</p> : null}
      {deleteNotice ? <p role="status" className="banner info shrink-0">{deleteNotice}</p> : null}

      {/* Main Viewport-Locked 2-Pane Live Workbench (AUD-19, AUD-31, D4) */}
      {courses.length === 0 ? (
        <div className="ll-pane-scroll flex-1">
          <div className="ll-pane-body flex items-center justify-center">
            <EmptyState
              icon={<Plus className="w-8 h-8" />}
              title="还没有课程，先新建一门本学期课程吧"
              description="每门课程拥有独立的课件知识库、专业热词表、考点预测画像与跨课关联图谱。"
              action={
                <Button variant="primary" onClick={() => setCreateCourseOpen(true)}>
                  <Plus className="w-4 h-4" /> 新建第一门课程
                </Button>
              }
            />
          </div>
        </div>
      ) : (
        <div className="ll-split-live">
          {/* Left Main Pane: Live Recording & Virtualized Bilingual Stream */}
          <LiveClassroomPanel
            endpoint={endpoint}
            bridge={bridge}
            courseId={selectedCourseId}
            lecture={activeLecture}
            shortcutEvent={shortcutEvent}
            onCaptureLock={onCaptureLock}
            onRecordingWarning={onRecordingWarning}
            onElapsedChange={setLiveElapsedMs}
            onLectureUpdated={onLectureUpdated}
            onBookmarksChanged={onBookmarksChanged}
            onSnapshotsChange={setSnapshots}
            onIncomingCatchup={onIncomingCatchup}
            onSegmentCountChange={setSegmentCount}
          />

          {/* Right Companion Pane: Tabbed Bookmarks / Board Snapshots / Live Catchup & Outline */}
          <aside className="ll-pane-scroll min-h-0" aria-label="课堂辅助面板">
            <div className="ll-pane-header py-2">
              <div className="nav-tabs w-full justify-between" role="tablist" aria-label="课堂辅助标签">
                <button
                  type="button"
                  role="tab"
                  aria-selected={companionTab === 'bookmarks'}
                  onClick={() => setCompanionTab('bookmarks')}
                  className={`tab flex-1 inline-flex items-center justify-center gap-1 ${companionTab === 'bookmarks' ? 'active' : ''}`}
                >
                  <BookmarkCheck className="w-3.5 h-3.5" />
                  <span>打点 ({bookmarks.length})</span>
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={companionTab === 'snapshots'}
                  onClick={() => setCompanionTab('snapshots')}
                  className={`tab flex-1 inline-flex items-center justify-center gap-1 ${companionTab === 'snapshots' ? 'active' : ''}`}
                >
                  <Camera className="w-3.5 h-3.5" />
                  <span>板书 ({snapshots.filter(s => s.lecture_id === selectedLectureId).length})</span>
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={companionTab === 'intel'}
                  onClick={() => setCompanionTab('intel')}
                  className={`tab flex-1 inline-flex items-center justify-center gap-1 ${companionTab === 'intel' ? 'active' : ''}`}
                >
                  <Sparkles className="w-3.5 h-3.5" />
                  <span>救场与提纲</span>
                </button>
              </div>
            </div>

            <div className="ll-pane-body ll-scrollbar space-y-3">
              {companionTab === 'bookmarks' ? (
                <section className="space-y-3" aria-label="课中一键打点">
                  <div className="space-y-2">
                    <p className="hint">
                      一键标记自动绑定当前时间戳 <code className="ll-mono">{formatClock(liveElapsedMs)}</code>（录音时支持 Alt+1/2/3）。
                    </p>
                    <input
                      className="note-input"
                      placeholder="可选：补充简短备注（如 Hessian matrix 推导）"
                      value={bookmarkNote}
                      onChange={e => setBookmarkNote(e.target.value)}
                      disabled={!selectedLectureId}
                      aria-label="打点备注"
                    />
                    <div className="tag-row">
                      {(Object.keys(BOOKMARK_TAG_LABELS) as BookmarkTag[]).map(tag => (
                        <button
                          key={tag}
                          type="button"
                          className="btn secondary small"
                          disabled={!selectedLectureId}
                          onClick={() => void quickBookmark(tag, bookmarkNote)}
                        >
                          {BOOKMARK_TAG_LABELS[tag].icon} {BOOKMARK_TAG_LABELS[tag].label}
                        </button>
                      ))}
                    </div>
                  </div>

                  <ul className="item-list">
                    {bookmarks.map(b => (
                      <li key={b.id} className={b.resolved ? 'item resolved' : 'item'}>
                        <div className="bm-body">
                          <span>
                            {BOOKMARK_TAG_LABELS[b.tag]?.icon}{' '}
                            <strong>{BOOKMARK_TAG_LABELS[b.tag]?.label ?? b.tag}</strong> ·{' '}
                            <code className="ll-mono">{formatClock(b.timestamp_ms)}</code>
                          </span>
                          {b.note ? <p className="bm-note">{b.note}</p> : null}
                        </div>
                        <div className="bm-actions">
                          <button
                            type="button"
                            className="btn secondary small"
                            onClick={() =>
                              void setBookmarkResolved(endpoint, b.id, !b.resolved).then(() =>
                                Promise.all([refreshBookmarks(selectedLectureId), refreshLectures(selectedCourseId)]),
                              ).catch(err => setError(err instanceof Error ? err.message : '更新打点失败'))
                            }
                          >
                            {b.resolved ? '标为未懂' : '已弄懂'}
                          </button>
                          <button
                            type="button"
                            className="icon-del"
                            aria-label="删除打点"
                            onClick={() =>
                              void deleteBookmark(endpoint, b.id).then(() =>
                                Promise.all([refreshBookmarks(selectedLectureId), refreshLectures(selectedCourseId)]),
                              ).catch(err => setError(err instanceof Error ? err.message : '更新打点失败'))
                            }
                          >
                            ×
                          </button>
                        </div>
                      </li>
                    ))}
                    {selectedLectureId && bookmarks.length === 0 ? (
                      <li className="hint text-center py-4">暂无打点；上课时点一下即可标记疑惑或重点。</li>
                    ) : null}
                  </ul>
                </section>
              ) : null}

              {companionTab === 'snapshots' ? (
                <section className="space-y-3" aria-label="板书快照管理">
                  <div className="flex flex-wrap items-center gap-2">
                    {bridge?.captureScreenPng ? (
                      <Button size="xs" variant="primary" disabled={boardBusy || !selectedLectureId} onClick={() => void handleQuickCaptureScreen()}>
                        <Camera className="w-3.5 h-3.5" /> 截屏黑板 (Alt+S)
                      </Button>
                    ) : null}
                    <label className="btn secondary small file-btn">
                      <Upload className="w-3.5 h-3.5" />
                      上传黑板/公式照片 (含 HEIC)
                      <input
                        type="file"
                        accept="image/png,image/jpeg,image/webp,image/heic,image/heif,.heic,.heif"
                        onChange={e => void handleUploadBoardPhoto(e)}
                        disabled={boardBusy || !selectedLectureId}
                      />
                    </label>
                  </div>
                  {selectedLectureId ? (
                    <SnapshotTimeline endpoint={endpoint} lectureId={selectedLectureId} snapshots={snapshots} showEmpty />
                  ) : (
                    <p className="hint">请先选择课时。</p>
                  )}
                </section>
              ) : null}

              {companionTab === 'intel' ? (
                selectedLectureId ? (
                  <LiveIntelPanel
                    key={selectedLectureId}
                    endpoint={endpoint}
                    lectureId={selectedLectureId}
                    segmentCount={segmentCount}
                    shortcutEvent={intelShortcut}
                    incomingCatchup={incomingCatchup}
                    onBookmarksChanged={onBookmarksChanged}
                    compact
                  />
                ) : (
                  <p className="hint">请先选择课时。</p>
                )
              ) : null}
            </div>
          </aside>
        </div>
      )}

      {/* Create Course Modal (D4 / AUD-31) */}
      <Modal
        open={createCourseOpen}
        onOpenChange={setCreateCourseOpen}
        title="新建课程"
        description="按学科组织课件、录音转写、术语热词与期末考点画像。"
      >
        <form className="compact-form" onSubmit={e => void handleAddCourse(e)}>
          <label className="flex flex-col gap-1 text-[12.5px]">
            <span>课程号</span>
            <input autoFocus placeholder="如 CS 229 / MATH 240" value={courseCode} onChange={e => setCourseCode(e.target.value)} aria-label="课程号" />
          </label>
          <label className="flex flex-col gap-1 text-[12.5px]">
            <span>课程名</span>
            <input placeholder="如 Machine Learning" value={courseTitle} onChange={e => setCourseTitle(e.target.value)} aria-label="课程名" />
          </label>
          <label className="flex flex-col gap-1 text-[12.5px]">
            <span>学期（可选）</span>
            <input placeholder="如 2026 Fall" value={courseTerm} onChange={e => setCourseTerm(e.target.value)} aria-label="学期" />
          </label>
          {error && <p role="alert" className="banner error">{error}</p>}
          <div className="flex justify-end gap-2 pt-2">
            <Button size="sm" variant="secondary" onClick={() => setCreateCourseOpen(false)}>取消</Button>
            <Button type="submit" size="sm" variant="primary" disabled={creating || captureLocked || !courseCode.trim() || !courseTitle.trim()}>
              新建课程
            </Button>
          </div>
        </form>
      </Modal>

      {/* Create Lecture Modal (D4 / AUD-31) */}
      <Modal
        open={createLectureOpen}
        onOpenChange={setCreateLectureOpen}
        title="新建课时"
        description={activeCourse ? `所属课程：${activeCourse.code} · ${activeCourse.title}` : undefined}
      >
        <form className="compact-form" onSubmit={e => void handleAddLecture(e)}>
          <label className="flex flex-col gap-1 text-[12.5px]">
            <span>课时标题</span>
            <input autoFocus placeholder="如 Week 3: Backpropagation" value={lectureTitle} onChange={e => setLectureTitle(e.target.value)} aria-label="课时标题" />
          </label>
          {error && <p role="alert" className="banner error">{error}</p>}
          <div className="flex justify-end gap-2 pt-2">
            <Button size="sm" variant="secondary" onClick={() => setCreateLectureOpen(false)}>取消</Button>
            <Button type="submit" size="sm" variant="primary" disabled={creating || captureLocked || !selectedCourseId || !lectureTitle.trim()}>
              新建课时
            </Button>
          </div>
        </form>
      </Modal>

      {/* Delete Confirmation Modal (AUD-38) */}
      <Modal
        open={Boolean(confirmation)}
        onOpenChange={open => { if (!open && !deleting) setConfirmation(null); }}
        title={confirmation ? `删除${confirmation.kind === 'course' ? '课程' : '课时'}「${confirmation.title}」？` : '确认删除'}
        description="将移除关联的学习记录和仅由此处使用的原件。建议先在「设置 → 系统自检与备份」创建本地备份。"
      >
        <div role="region" aria-label="确认删除" className="space-y-4">
          <h3 className="m-0 text-[14px] font-medium text-[var(--ll-text)]">
            即将删除：{confirmation?.title}
          </h3>
          <div className="flex justify-end gap-2">
            <Button size="sm" variant="secondary" disabled={deleting} onClick={() => setConfirmation(null)}>取消</Button>
            <Button size="sm" variant="danger" disabled={deleting || captureLocked} onClick={() => void handleConfirmedDelete()}>
              {deleting ? '删除中…' : '确认删除'}
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  );
}
