import type { CitationTarget } from '../stores/WorkspaceContext';
import type { CitationPillClick } from '../ui/MarkdownMath';
import type { HybridHit } from './agentApi';

type Evidence = Omit<HybridHit, 'rrf_score' | 'retrieval_mode'>;

// A slide's source_id identifies its page row, not the document that owns it.
export function citationTarget(c: Evidence): CitationTarget {
  const kind = c.kind === 'transcript' || c.kind === 'snapshot' ? c.kind : 'slide';
  return {
    kind, citation: c.citation, title: c.title, snippet: c.snippet,
    documentId: c.document_id, pageNo: c.page_no, lectureId: c.lecture_id,
    chunkId: c.chunk_id, snapshotId: kind === 'snapshot' ? c.source_id : undefined,
    timestampMs: kind === 'slide' ? undefined : c.timestamp_ms,
  };
}

export function inlineCitationTarget(hit: CitationPillClick, sources: Evidence[]): CitationTarget {
  const matched = sources.find(c => c.citation === hit.raw) ?? sources.find(c =>
    hit.pageNo !== undefined ? c.page_no === hit.pageNo :
      c.kind === 'transcript' && hit.timestampMs !== undefined && c.timestamp_ms !== undefined
        && Math.abs(c.timestamp_ms - hit.timestampMs) < 15000,
  );
  if (!matched) return { kind: hit.pageNo ? 'slide' : 'transcript', citation: hit.raw, pageNo: hit.pageNo, timestampMs: hit.timestampMs };
  const target = citationTarget(matched);
  return { ...target, citation: hit.raw, timestampMs: hit.timestampMs ?? target.timestampMs };
}
