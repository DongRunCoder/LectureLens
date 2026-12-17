import { useCallback, useEffect, useState } from 'react';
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
}: {
  endpoint: CoreEndpoint;
  bridge?: DesktopBridge;
  shortcutEvent: { action: string; seq: number } | null;
}) {
  const [courses, setCourses] = useState<Course[]>([]);
  const [selectedCourseId, setSelectedCourseId] = useState<string>('');
  const [lectures, setLectures] = useState<Lecture[]>([]);
  const [selectedLectureId, setSelectedLectureId] = useState<string>('');
  const [bookmarks, setBookmarks] = useState<Bookmark[]>([]);
  const [liveElapsedMs, setLiveElapsedMs] = useState<number>(0);
  const [error, setError] = useState<string | null>(null);

  const [courseCode, setCourseCode] = useState('');
  const [courseTitle, setCourseTitle] = useState('');
  const [courseTerm, setCourseTerm] = useState('');
  const [lectureTitle, setLectureTitle] = useState('');
  const [bookmarkNote, setBookmarkNote] = useState('');

  const refreshCourses = useCallback(async () => {
    try {
      const list = await listCourses(endpoint);
      setCourses(list);
      setSelectedCourseId(prev => (prev && list.some(c => c.id === prev) ? prev : list[0]?.id ?? ''));
    } catch (e) {
      setError(e instanceof Error ? e.message : '加载课程失败');
    }
  }, [endpoint]);

  const refreshLectures = useCallback(async (courseId: string) => {
    if (!courseId) {
      setLectures([]);
      setSelectedLectureId('');
      return;
    }
    try {
      const list = await listLectures(endpoint, courseId);
      setLectures(list);
      setSelectedLectureId(prev => (prev && list.some(l => l.id === prev) ? prev : list[0]?.id ?? ''));
    } catch (e) {
      setError(e instanceof Error ? e.message : '加载课时失败');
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

  useEffect(() => { void refreshCourses(); }, [refreshCourses]);
  useEffect(() => { void refreshLectures(selectedCourseId); }, [selectedCourseId, refreshLectures]);
  useEffect(() => { void refreshBookmarks(selectedLectureId); }, [selectedLectureId, refreshBookmarks]);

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
    if (!shortcutEvent || !selectedLectureId) return;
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
    if (!courseCode.trim() || !courseTitle.trim()) return;
    setError(null);
    try {
      const created = await createCourse(endpoint, { code: courseCode, title: courseTitle, term: courseTerm });
      setCourseCode('');
      setCourseTitle('');
      setCourseTerm('');
      await refreshCourses();
      setSelectedCourseId(created.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : '新建课程失败');
    }
  }

  async function handleAddLecture(e: React.FormEvent) {
    e.preventDefault();
    if (!selectedCourseId || !lectureTitle.trim()) return;
    setError(null);
    try {
      const created = await createLecture(endpoint, selectedCourseId, { title: lectureTitle });
      setLectureTitle('');
      await Promise.all([refreshLectures(selectedCourseId), refreshCourses()]);
      setSelectedLectureId(created.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : '新建课时失败');
    }
  }

  return (
    <div className="workspace-stack">
      {error ? <p role="alert" className="banner error">{error}</p> : null}

      <div className="three-col">
        <section className="card pane" aria-label="课程列表">
          <h2>我的课程</h2>
          <form className="compact-form" onSubmit={e => void handleAddCourse(e)}>
            <input placeholder="课程号（如 CS 229）" value={courseCode} onChange={e => setCourseCode(e.target.value)} aria-label="课程号" />
            <input placeholder="课程名（如 Machine Learning）" value={courseTitle} onChange={e => setCourseTitle(e.target.value)} aria-label="课程名" />
            <input placeholder="学期（可选，如 2026 Fall）" value={courseTerm} onChange={e => setCourseTerm(e.target.value)} aria-label="学期" />
            <button type="submit" className="btn primary" disabled={!courseCode.trim() || !courseTitle.trim()}>新建课程</button>
          </form>
          <ul className="item-list">
            {courses.map(c => (
              <li key={c.id} className={c.id === selectedCourseId ? 'item active' : 'item'}>
                <button type="button" className="item-select" onClick={() => setSelectedCourseId(c.id)}>
                  <strong>{c.code}</strong>
                  <span>{c.title}</span>
                  <small>{c.lecture_count} 节课时{c.term ? ` · ${c.term}` : ''}</small>
                </button>
                <button type="button" className="icon-del" aria-label={`删除课程 ${c.code}`} onClick={() => void deleteCourse(endpoint, c.id).then(refreshCourses)}>×</button>
              </li>
            ))}
            {courses.length === 0 ? <li className="hint">还没有课程，先新建一门本学期课程吧。</li> : null}
          </ul>
        </section>

        <section className="card pane" aria-label="课时列表">
          <h2>课时记录</h2>
          <form className="compact-form" onSubmit={e => void handleAddLecture(e)}>
            <input placeholder="课时标题（如 Week 3: Backpropagation）" value={lectureTitle} onChange={e => setLectureTitle(e.target.value)} disabled={!selectedCourseId} aria-label="课时标题" />
            <button type="submit" className="btn primary" disabled={!selectedCourseId || !lectureTitle.trim()}>新建课时</button>
          </form>
          <ul className="item-list">
            {lectures.map(l => (
              <li key={l.id} className={l.id === selectedLectureId ? 'item active' : 'item'}>
                <button type="button" className="item-select" onClick={() => setSelectedLectureId(l.id)}>
                  <strong>{l.title}</strong>
                  <small>状态：{l.status} · 打点 {l.bookmark_count} · 未解 ❓ {l.confused_count}</small>
                </button>
                <button type="button" className="icon-del" aria-label={`删除课时 ${l.title}`} onClick={() => void deleteLecture(endpoint, l.id).then(() => Promise.all([refreshLectures(selectedCourseId), refreshCourses()]))}>×</button>
              </li>
            ))}
            {selectedCourseId && lectures.length === 0 ? <li className="hint">该课程暂无课时，新建一节课开始记录。</li> : null}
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
        endpoint={endpoint}
        bridge={bridge}
        courseId={selectedCourseId}
        lecture={lectures.find(l => l.id === selectedLectureId) ?? null}
        shortcutEvent={shortcutEvent}
        onElapsedChange={setLiveElapsedMs}
        onLectureUpdated={() => { void refreshLectures(selectedCourseId); }}
        onBookmarksChanged={() => {
          void Promise.all([refreshBookmarks(selectedLectureId), refreshLectures(selectedCourseId)]);
        }}
      />
    </div>
  );
}
