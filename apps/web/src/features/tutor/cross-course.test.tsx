import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';
import { CrossCourseROIPanel } from './CrossCourseROIPanel';

it('requires a current mastered source and displays saved transfer hints independently of mastery', async () => {
  const target = { id: 'm1', course_id: 'target', course_code: 'FIN', local_name: 'Portfolio covariance', exam_weight: 75,
    mastery_status: 'mastered', mastery_score: 0.95, due_for_review: true };
  const source = { id: 'm2', course_id: 'source', course_code: 'MATH', local_name: 'Spectral decomposition', exam_weight: 70,
    mastery_status: 'mastered', mastery_score: 0.9, due_for_review: false };
  const cluster = { id: 'cl1', canonical_name: 'Eigenvalues', roi_score: 79, course_count: 2, members: [target, source], transfer_hints: [] };
  const hint = { source_course_id: 'source', source_course_code: 'MATH', source_topic: source.local_name,
    target_course_id: 'target', target_course_code: 'FIN', target_topic: target.local_name, created_at: '2026-12-18T00:00:00Z' };
  const requests: unknown[] = [];
  const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const path = new URL(String(input)).pathname;
    if (path.endsWith('/clusters')) return Response.json({ clusters: [cluster], transfer_shortcuts: [] });
    if (path.endsWith('/study-bridge')) {
      requests.push(JSON.parse(String(init?.body)));
      return Response.json({ note_zh: '已保存 1 条跨课迁移提示。', transfer_hints: [hint], created_count: 1 });
    }
    throw new Error(`Unexpected request ${path}`);
  });

  try {
    const user = userEvent.setup();
    render(<CrossCourseROIPanel endpoint={{ baseUrl: 'http://127.0.0.1:41234', token: 'test' }} />);
    const submit = await screen.findByRole('button', { name: '保存迁移提示' });
    expect(submit).toBeDisabled();
    expect(screen.queryByRole('option', { name: /FIN/ })).toBeNull();
    await user.selectOptions(screen.getByRole('combobox', { name: 'Eigenvalues的迁移来源课程' }), 'source');
    await user.click(submit);
    expect(await screen.findByText(/从 MATH 的「Spectral decomposition」复习 FIN/)).toBeInTheDocument();
    expect(screen.getByText(/FIN: Portfolio covariance.*95%/)).toBeInTheDocument();
    expect(requests).toEqual([{ action: 'soft_sync', primary_course_id: 'source' }]);
  } finally {
    fetch.mockRestore();
  }
});
