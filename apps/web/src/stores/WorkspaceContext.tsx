import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from 'react';
import { listCourses, listLectures, type Course, type Lecture } from '../shared/api';
import type { CoreEndpoint } from '../shared/desktop';

export interface CitationTarget {
  kind: 'slide' | 'transcript' | 'snapshot';
  citation: string;
  title?: string;
  snippet?: string;
  documentId?: string;
  pageNo?: number;
  maxPageNo?: number;
  lectureId?: string;
  chunkId?: string;
  snapshotId?: string;
  timestampMs?: number;
}

interface WorkspaceContextValue {
  courses: Course[];
  lectures: Lecture[];
  activeCourseId: string;
  activeLectureId: string;
  activeCourse: Course | null;
  activeLecture: Lecture | null;
  setActiveCourseId: (courseId: string) => void;
  setActiveLectureId: (lectureId: string) => void;
  refreshCourses: () => Promise<Course[]>;
  refreshLectures: (courseId?: string) => Promise<Lecture[]>;
  citationPreview: CitationTarget | null;
  openCitationPreview: (target: CitationTarget) => void;
  closeCitationPreview: () => void;
  recordingActive: boolean;
  hasProvider: boolean;
  loadError?: string | null;
}

const DEFAULT_VALUE: WorkspaceContextValue = {
  courses: [],
  lectures: [],
  activeCourseId: '',
  activeLectureId: '',
  activeCourse: null,
  activeLecture: null,
  setActiveCourseId: () => undefined,
  setActiveLectureId: () => undefined,
  refreshCourses: async () => [],
  refreshLectures: async () => [],
  citationPreview: null,
  openCitationPreview: () => undefined,
  closeCitationPreview: () => undefined,
  recordingActive: false,
  hasProvider: false,
};

const WorkspaceContext = createContext<WorkspaceContextValue>(DEFAULT_VALUE);

export function WorkspaceProvider({
  endpoint,
  courseListVersion = 0,
  recordingActive = false,
  children,
}: {
  endpoint: CoreEndpoint | null;
  courseListVersion?: number;
  recordingActive?: boolean;
  children: ReactNode;
}) {
  const [courses, setCourses] = useState<Course[]>([]);
  const [lectures, setLectures] = useState<Lecture[]>([]);
  const [activeCourseId, setActiveCourseIdState] = useState('');
  const [activeLectureId, setActiveLectureIdState] = useState('');
  const [citationPreview, setCitationPreview] = useState<CitationTarget | null>(null);

  const [courseError, setCourseError] = useState<string | null>(null);
  const [lectureError, setLectureError] = useState<string | null>(null);
  const courseReq = useRef(0);
  const lectureReq = useRef(0);
  const activeCourseRef = useRef(activeCourseId);
  activeCourseRef.current = activeCourseId;
  const recordingRef = useRef(recordingActive);
  recordingRef.current = recordingActive;

  const refreshCourses = useCallback(async () => {
    if (!endpoint) {
      setCourses([]);
      return [];
    }
    const reqId = ++courseReq.current;
    try {
      const list = await listCourses(endpoint);
      if (reqId !== courseReq.current) return list;
      setCourseError(null);
      setCourses(list);
      setActiveCourseIdState(prev =>
        recordingRef.current || (prev && list.some(c => c.id === prev)) ? prev : (list[0]?.id ?? ''),
      );
      return list;
    } catch (err) {
      if (reqId === courseReq.current) setCourseError(err instanceof Error ? err.message : '加载课程失败');
      return [];
    }
  }, [endpoint]);

  const refreshLectures = useCallback(async (explicitCourseId?: string) => {
    const targetCourse = explicitCourseId ?? activeCourseRef.current;
    if (targetCourse !== activeCourseRef.current) return [];
    if (!endpoint || !targetCourse) {
      setLectureError(null);
      setLectures([]);
      if (!recordingRef.current) setActiveLectureIdState('');
      return [];
    }
    const reqId = ++lectureReq.current;
    try {
      const list = await listLectures(endpoint, targetCourse);
      if (reqId !== lectureReq.current || targetCourse !== activeCourseRef.current) return list;
      setLectureError(null);
      setLectures(list);
      setActiveLectureIdState(prev =>
        recordingRef.current || (prev && list.some(l => l.id === prev)) ? prev : (list[0]?.id ?? ''),
      );
      return list;
    } catch (err) {
      if (reqId === lectureReq.current && targetCourse === activeCourseRef.current) {
        setLectureError(err instanceof Error ? err.message : '加载课时失败');
      }
      return [];
    }
  }, [endpoint]);

  useEffect(() => {
    void refreshCourses();
  }, [refreshCourses, courseListVersion]);

  useEffect(() => {
    void refreshLectures(activeCourseId);
  }, [activeCourseId, refreshLectures]);

  const setActiveCourseId = useCallback((courseId: string) => {
    if (recordingRef.current) return;
    setActiveCourseIdState(courseId);
  }, []);

  const setActiveLectureId = useCallback((lectureId: string) => {
    if (recordingRef.current) return;
    setActiveLectureIdState(lectureId);
  }, []);

  const openCitationPreview = useCallback((target: CitationTarget) => {
    setCitationPreview(target);
  }, []);

  const closeCitationPreview = useCallback(() => {
    setCitationPreview(null);
  }, []);

  const activeCourse = courses.find(c => c.id === activeCourseId) ?? null;
  const activeLecture = lectures.find(l => l.id === activeLectureId && l.course_id === activeCourseId) ?? null;

  return (
    <WorkspaceContext.Provider
      value={{
        courses,
        lectures,
        activeCourseId,
        activeLectureId: activeLecture?.id ?? '',
        loadError: courseError ?? lectureError,
        activeCourse,
        activeLecture,
        setActiveCourseId,
        setActiveLectureId,
        refreshCourses,
        refreshLectures,
        citationPreview,
        openCitationPreview,
        closeCitationPreview,
        recordingActive,
        hasProvider: true,
      }}
    >
      {children}
    </WorkspaceContext.Provider>
  );
}

export function useWorkspace(): WorkspaceContextValue {
  return useContext(WorkspaceContext);
}
