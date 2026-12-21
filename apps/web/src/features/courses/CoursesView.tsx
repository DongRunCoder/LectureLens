import { useCallback, useEffect, useRef, useState } from 'react';
import {
  createBookmark,
  createCourse,
  createLecture,
  deleteBookmark,
  deleteCourse,
  deleteLecture,
  listBookmarks,
  listCourses,
  listLectures,
  setBookmarkResolved,
  type Bookmark,
  type BookmarkTag,
  type Course,
  type Lecture,
} from '../../shared/api';
import type { CoreEndpoint, DesktopBridge } from '../../shared/desktop';
import { useWorkspace } from '../../stores/WorkspaceContext';
import { LiveClassroomPanel } from '../live/LiveClassroomPanel';

const TAG_META: Record<BookmarkTag, { label: string; icon: string }> = {
  confused: { label: '没听懂', icon: '❓' },
  important: { label: '划重点', icon: '⭐' },
  ddl: { label: '作业/DDL', icon: '📝' },
  idea: { label: '想法', icon: '💡' },
};

function formatClock(ms: number): string {
  const totalSec = Math.max(0, Math.floor(ms / 1000));
  const m = String(Math.floor(totalSec / 60)).padStart(2, '0');
  const s = String(totalSec % 60).padStart(2, '0');
  return `${m}:${s}`;
}

export function CoursesView({
  endpoint,
  bridge,
  shortcutEvent,
  onCaptureLock,
  onRecordingWarning,
  courseListVersion,
}: {
  endpoint: CoreEndpoint;
  bridge?: DesktopBridge;
  shortcutEvent: { action: string; seq: number } | null;
  onCaptureLock?: (locked: boolean) => void;
  onRecordingWarning?: (message: string | null) => void;
  courseListVersion?: number;
}) {
  const ws = useWorkspace();
  const [courses, setCourses] = useState<Course[]>([]);
  const [selectedCourseId, setSelectedCourseId] = useState<string>('');
  const [lectures, setLectures] = useState<Lecture[]>([]);
  const [selectedLectureId, setSelectedLectureId] = useState<string>('');
  const [bookmarks, setBookmarks] = useState<Bookmark[]>([]);
  const [liveElapsedMs, setLiveElapsedMs] = useState<number>(0);
  const [captureLocked, setCaptureLocked] = useState(false);
  const captureLockedRef = useRef(false);
  const activeCourseRef = useRef(selectedCourseId);
  activeCourseRef.current = selectedCourseId;
  const lectureRequest = useRef(0);
  const courseRequest = useRef(0);
  const lastBookmarkShortcut = useRef<number | undefined>(undefined);
  const [error, setError] = useState<string | null>(null);
  const [confirmation, setConfirmation] = useState<{ kind: 'course' | 'lecture'; id: string; title: string } | null>(null);
  const [deleting, setDeleting] = useState(false);
  const deletingRef = useRef(false);
  const [deleteNotice, setDeleteNotice] = useState<string | null>(null);

  const [courseCode, setCourseCode] = useState('');
  const [courseTitle, setCourseTitle] = useState('');
  const [courseTerm, setCourseTerm] = useState('');
  const [lectureTitle, setLectureTitle] = useState('');
  const [bookmarkNote, setBookmarkNote] = useState('');

  const refreshCourses = useCallback(async () => {
    const request = ++courseRequest.current;
    try {
      const list = await listCourses(endpoint);
      if (request !== courseRequest.current) return;
      setCourses(list);
      setSelectedCourseId(prev => (captureLockedRef.current || (prev && list.some(c => c.id === prev)) ? prev : list[0]?.id ?? ''));
    } catch (e) {
      if (request === courseRequest.current) setError(e instanceof Error ? e.message : '加载课程失败');
    }
  }, [endpoint]);

  const refreshLectures = useCallback(async (courseId: string) => {
    if (courseId !== activeCourseRef.current || captureLockedRef.current) return;
    const request = ++lectureRequest.current;
    if (!courseId) {
      setLectures([]);
      setSelectedLectureId('');
      return;
    }
    try {
      const list = await listLectures(endpoint, courseId);
      if (request !== lectureRequest.current || courseId !== activeCourseRef.current || captureLockedRef.current) return;
      setLectures(list);
      setSelectedLectureId(prev => (captureLockedRef.current || (prev && list.some(l => l.id === prev)) ? prev : list[0]?.id ?? ''));
    } catch (e) {
      if (request === lectureRequest.current && courseId === activeCourseRef.current) {
        setError(e instanceof Error ? e.message : '加载课时失败');
      }
    }
  }, [endpoint]);

  const refreshBookmarks = useCallback(async (lectureId: string) => {
    if (!lectureId) {
      setBookmarks([]);
      return;
    }
    try {
      setBookmarks(await listBookmarks(endpoint, lectureId));
    } catch (e) {
      setError(e instanceof Error ? e.message : '加载打点失败');
    }
  }, [endpoint]);

  useEffect(() => {
    if (ws.hasProvider && ws.activeCourseId && !captureLockedRef.current && ws.activeCourseId !== selectedCourseId) {
      setSelectedCourseId(ws.activeCourseId);
    }
  }, [ws.hasProvider, ws.activeCourseId, selectedCourseId]);

  useEffect(() => {
    if (ws.hasProvider && selectedCourseId && ws.activeCourseId !== selectedCourseId && !captureLockedRef.current) {
      ws.setActiveCourseId(selectedCourseId);
    }
  }, [ws, selectedCourseId]);

  useEffect(() => {
    if (ws.hasProvider && selectedLectureId && ws.activeLectureId !== selectedLectureId && !captureLockedRef.current) {
      ws.setActiveLectureId(selectedLectureId);
    }
  }, [ws, selectedLectureId]);

  useEffect(() => { void refreshCourses(); }, [refreshCourses, courseListVersion]);
  useEffect(() => { void refreshLectures(selectedCourseId); }, [selectedCourseId, refreshLectures]);
  useEffect(() => { void refreshBookmarks(selectedLectureId); }, [selectedLectureId, refreshBookmarks]);
  const currentLectures = lectures.filter(lecture => lecture.course_id === selectedCourseId);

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
    if (captureLockedRef.current || !courseCode.trim() || !courseTitle.trim()) return;
    setError(null);
    try {
      const created = await createCourse(endpoint, { code: courseCode, title: courseTitle, term: courseTerm });
      setCourseCode('');
      setCourseTitle('');
      setCourseTerm('');
      await refreshCourses();
      if (ws.hasProvider) void ws.refreshCourses();
      if (!captureLockedRef.current) setSelectedCourseId(created.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : '新建课程失败');
    }
  }

  async function handleAddLecture(e: React.FormEvent) {
    e.preventDefault();
    if (captureLockedRef.current || !selectedCourseId || !lectureTitle.trim()) return;
    setError(null);
    try {
      const created = await createLecture(endpoint, selectedCourseId, { title: lectureTitle });
      setLectureTitle('');
      await Promise.all([refreshLectures(selectedCourseId), refreshCourses()]);
      if (ws.hasProvider) void ws.refreshLectures(selectedCourseId);
      if (!captureLockedRef.current) setSelectedLectureId(created.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : '新建课时失败');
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

  return (
    <div className="workspace-stack">
      {error ? <p role="alert" className="banner error">{error}</p> : null}
      {deleteNotice ? <p role="status" className="banner info">{deleteNotice}</p> : null}
      {confirmation ? (
        <section className="card" aria-label="确认删除">
          <h2>删除{confirmation.kind === 'course' ? '课程' : '课时'}「{confirmation.title}」？</h2>
          <p className="hint">将移除关联的学习记录和仅由此处使用的原件。可以先在设置中创建备份。</p>
          <div className="live-controls">
            <button type="button" className="btn secondary" disabled={deleting} onClick={() => setConfirmation(null)}>取消</button>
            <button type="button" className="btn primary" disabled={deleting || captureLocked} onClick={() => void handleConfirmedDelete()}>确认删除</button>
          </div>
        </section>
      ) : null}

      <div className="three-col">
        <section className="card pane" aria-label="课程列表">
          <h2>我的课程</h2>
          <form className="compact-form" onSubmit={e => void handleAddCourse(e)}>
            <input placeholder="课程号（如 CS 229）" value={courseCode} onChange={e => setCourseCode(e.target.value)} aria-label="课程号" />
            <input placeholder="课程名（如 Machine Learning）" value={courseTitle} onChange={e => setCourseTitle(e.target.value)} aria-label="课程名" />
            <input placeholder="学期（可选，如 2026 Fall）" value={courseTerm} onChange={e => setCourseTerm(e.target.value)} aria-label="学期" />
            <button type="submit" className="btn primary" disabled={captureLocked || !courseCode.trim() || !courseTitle.trim()}>新建课程</button>
          </form>
          <ul className="item-list">
            {courses.map(c => (
              <li key={c.id} className={c.id === selectedCourseId ? 'item active' : 'item'}>
                <button type="button" className="item-select" disabled={captureLocked} onClick={() => setSelectedCourseId(c.id)}>
                  <strong>{c.code}</strong>
                  <span>{c.title}</span>
                  <small>{c.lecture_count} 节课时{c.term ? ` · ${c.term}` : ''}</small>
                </button>
                <button type="button" className="icon-del" disabled={captureLocked || deleting} aria-label={`删除课程 ${c.code}`} onClick={() => setConfirmation({ kind: 'course', id: c.id, title: `${c.code} ${c.title}` })}>×</button>
              </li>
            ))}
            {courses.length === 0 ? <li className="hint">还没有课程，先新建一门本学期课程吧。</li> : null}
          </ul>
        </section>

        <section className="card pane" aria-label="课时列表">
          <h2>课时记录</h2>
          <form className="compact-form" onSubmit={e => void handleAddLecture(e)}>
            <input placeholder="课时标题（如 Week 3: Backpropagation）" value={lectureTitle} onChange={e => setLectureTitle(e.target.value)} disabled={!selectedCourseId} aria-label="课时标题" />
            <button type="submit" className="btn primary" disabled={captureLocked || !selectedCourseId || !lectureTitle.trim()}>新建课时</button>
          </form>
          <ul className="item-list">
            {currentLectures.map(l => (
              <li key={l.id} className={l.id === selectedLectureId ? 'item active' : 'item'}>
                <button type="button" className="item-select" disabled={captureLocked} onClick={() => setSelectedLectureId(l.id)}>
                  <strong>{l.title}</strong>
                  <small>状态：{l.status} · 打点 {l.bookmark_count} · 未解 ❓ {l.confused_count}</small>
                </button>
                <button type="button" className="icon-del" disabled={captureLocked || deleting} aria-label={`删除课时 ${l.title}`} onClick={() => setConfirmation({ kind: 'lecture', id: l.id, title: l.title })}>×</button>
              </li>
            ))}
            {selectedCourseId && currentLectures.length === 0 ? <li className="hint">该课程暂无课时，新建一节课开始记录。</li> : null}
            {!selectedCourseId ? <li className="hint">请先在左侧选择或新建一门课程。</li> : null}
          </ul>
        </section>

        <section className="card pane" aria-label="课中一键打点">
          <h2>课中极简打点</h2>
          <p className="hint">单手点击标签（或全局快捷键 Alt+1/2/3）自动绑定当前录音时间戳 <code>{formatClock(liveElapsedMs)}</code>。</p>
          <input
            className="note-input"
            placeholder="可选：补充一句简短备注（如 Hessian matrix 推导）"
            value={bookmarkNote}
            onChange={e => setBookmarkNote(e.target.value)}
            disabled={!selectedLectureId}
            aria-label="打点备注"
          />
          <div className="tag-row">
            {(Object.keys(TAG_META) as BookmarkTag[]).map(tag => (
              <button
                key={tag}
                type="button"
                className="btn secondary"
                disabled={!selectedLectureId}
                onClick={() => void quickBookmark(tag, bookmarkNote)}
              >
                {TAG_META[tag].icon} {TAG_META[tag].label}
              </button>
            ))}
          </div>
          <ul className="item-list">
            {bookmarks.map(b => (
              <li key={b.id} className={b.resolved ? 'item resolved' : 'item'}>
                <div className="bm-body">
                  <span>{TAG_META[b.tag]?.icon} <strong>{TAG_META[b.tag]?.label}</strong> · <code>{formatClock(b.timestamp_ms)}</code></span>
                  {b.note ? <p className="bm-note">{b.note}</p> : null}
                </div>
                <div className="bm-actions">
                  <button
                    type="button"
                    className="btn secondary small"
                    onClick={() => void setBookmarkResolved(endpoint, b.id, !b.resolved).then(() => Promise.all([refreshBookmarks(selectedLectureId), refreshLectures(selectedCourseId)]))}
                  >
                    {b.resolved ? '标为未懂' : '已弄懂'}
                  </button>
                  <button
                    type="button"
                    className="icon-del"
                    aria-label="删除打点"
                    onClick={() => void deleteBookmark(endpoint, b.id).then(() => Promise.all([refreshBookmarks(selectedLectureId), refreshLectures(selectedCourseId)]))}
                  >
                    ×
                  </button>
                </div>
              </li>
            ))}
            {selectedLectureId && bookmarks.length === 0 ? <li className="hint">暂无打点；上课时点一下即可标记疑惑或重点。</li> : null}
          </ul>
        </section>
      </div>

      <LiveClassroomPanel
        key={selectedLectureId}
        endpoint={endpoint}
        bridge={bridge}
        courseId={selectedCourseId}
        lecture={currentLectures.find(l => l.id === selectedLectureId) ?? null}
        shortcutEvent={shortcutEvent}
        onCaptureLock={locked => { captureLockedRef.current = locked; setCaptureLocked(locked); onCaptureLock?.(locked); }}
        onRecordingWarning={onRecordingWarning}
        onElapsedChange={setLiveElapsedMs}
        onLectureUpdated={() => { void refreshLectures(selectedCourseId); }}
        onBookmarksChanged={() => {
          void Promise.all([refreshBookmarks(selectedLectureId), refreshLectures(selectedCourseId)]);
        }}
      />
    </div>
  );
}
