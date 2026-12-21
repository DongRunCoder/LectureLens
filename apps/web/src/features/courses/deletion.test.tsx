import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, expect, it, vi } from 'vitest';
import { CoursesView } from './CoursesView';

vi.mock('../live/LiveClassroomPanel', () => ({ LiveClassroomPanel: () => null }));

afterEach(() => vi.restoreAllMocks());

it('sends deletion only after confirmation and keeps the confirmed target across course switches', async () => {
  const courses = ['A', 'B'].map(code => ({ id: code, code, title: `Course ${code}`, lecture_count: 1 }));
  const lectures = ['A', 'B'].map(code => ({ id: `lesson-${code}`, course_id: code, title: `Lesson ${code}` }));
  const deleted: string[] = [];
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const url = new URL(String(input));
    const path = url.pathname;
    if (init?.method === 'DELETE') {
      deleted.push(path);
      return Response.json({ deleted: true, cleanup_pending: false });
    }
    if (path === '/api/v1/courses') return Response.json({ courses });
    const courseId = path.match(/^\/api\/v1\/courses\/([AB])\/lectures$/)?.[1];
    if (courseId) return Response.json({ lectures: lectures.filter(lecture => lecture.course_id === courseId) });
    if (path.endsWith('/bookmarks')) return Response.json({ bookmarks: [] });
    throw new Error(`Unexpected test request to ${path}`);
  });

  const user = userEvent.setup();
  render(<CoursesView endpoint={{ baseUrl: 'http://127.0.0.1:1234', token: 'test' }} shortcutEvent={null} />);
  await user.click(await screen.findByRole('button', { name: '删除课程 A' }));
  let confirmation = within(screen.getByRole('region', { name: '确认删除' }));
  expect(confirmation.getByRole('heading')).toHaveTextContent('Course A');
  expect(deleted).toEqual([]);
  await user.click(confirmation.getByRole('button', { name: '取消' }));
  expect(deleted).toEqual([]);

  await user.click(await screen.findByRole('button', { name: '删除课时 Lesson A' }));
  await user.click(screen.getByRole('button', { name: /Course B/ }));
  expect(await screen.findByRole('button', { name: '删除课时 Lesson B' })).toBeInTheDocument();
  confirmation = within(screen.getByRole('region', { name: '确认删除' }));
  expect(confirmation.getByRole('heading')).toHaveTextContent('Lesson A');
  expect(deleted).toEqual([]);
  await user.click(confirmation.getByRole('button', { name: '确认删除' }));
  await waitFor(() => expect(screen.queryByRole('region', { name: '确认删除' })).not.toBeInTheDocument());
  expect(deleted).toEqual(['/api/v1/lectures/lesson-A']);
});
