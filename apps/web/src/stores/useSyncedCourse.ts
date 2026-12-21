import { useEffect, useState } from 'react';
import { listCourses, type Course } from '../shared/api';
import type { CoreEndpoint } from '../shared/desktop';
import { useWorkspace } from './WorkspaceContext';

/**
 * Syncs course selection with the global Sidebar WorkspaceProvider when mounted inside App,
 * while remaining self-contained when a feature view is rendered standalone in unit tests.
 */
export function useSyncedCourse(endpoint: CoreEndpoint) {
  const ws = useWorkspace();
  const [localCourses, setLocalCourses] = useState<Course[]>([]);
  const [localCourseId, setLocalCourseId] = useState('');
  const [courseError, setCourseError] = useState<string | null>(null);

  useEffect(() => {
    if (ws.hasProvider) return;
    let current = true;
    void listCourses(endpoint)
      .then(list => {
        if (!current) return;
        setLocalCourses(list);
        setCourseError(null);
        setLocalCourseId(prev => (prev && list.some(c => c.id === prev) ? prev : list[0]?.id ?? ''));
      })
      .catch(e => {
        if (current) setCourseError(e instanceof Error ? e.message : '加载课程失败');
      });
    return () => { current = false; };
  }, [endpoint, ws.hasProvider]);

  if (ws.hasProvider) {
    return {
      courses: ws.courses,
      courseId: ws.activeCourseId,
      setCourseId: ws.setActiveCourseId,
      courseError: null as string | null,
      refreshCourses: ws.refreshCourses,
    };
  }

  return {
    courses: localCourses,
    courseId: localCourseId,
    setCourseId: setLocalCourseId,
    courseError,
    refreshCourses: async () => localCourses,
  };
}
