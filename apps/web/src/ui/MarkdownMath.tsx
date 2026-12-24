import katex from 'katex';
import { Check, Copy } from 'lucide-react';
import { Fragment, useState, type ReactNode } from 'react';

export interface CitationPillClick {
  raw: string;
  pageNo?: number;
  timestampMs?: number;
}

function escapeHtml(raw: string): string {
  return raw
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function renderKatexHtml(expr: string, displayMode: boolean): string {
  try {
    return katex.renderToString(expr.trim(), {
      displayMode,
      throwOnError: false,
      strict: false,
      trust: false,
      maxExpand: 500,
      maxSize: 20,
    });
  } catch {
    return `<code class="ll-mono">${escapeHtml(expr)}</code>`;
  }
}

function parseClockToMs(mm: string, ss: string): number {
  return (Number(mm) * 60 + Number(ss)) * 1000;
}

// AUD-27 & AUD-47:
// - Display math: $$...$$ or \[...\]
// - Inline math: \(...\) or $...$ (closing $ must NOT be immediately followed by a digit so tight currency ranges like $5-$10 or $5/$10 stay plain text)
// - Inline code, bold, italic, strikethrough, slide/page/timestamp citations
const INLINE_RE =
  /(\$\$[\s\S]+?\$\$|\\\[[\s\S]+?\\\]|\\\([\s\S]+?\\\)|(?<![\\A-Za-z0-9])\$(?!\s)(?:\\.|[^$\n])+?(?<!\s)\$(?![0-9])|`[^`\n]+`|\*\*[^*\n]+\*\*|~~[^~\n]+~~|(?<!\*)\*(?!\s)(?:[^*\n]+?)(?<!\s)\*(?!\*)|\[(?:Slide|P|Page)\s*(\d+)\]|\[(\d{1,3}):(\d{2})\])/gi;

function renderInline(text: string, onCitationClick?: (hit: CitationPillClick) => void): ReactNode[] {
  const nodes: ReactNode[] = [];
  let lastIndex = 0;
  let key = 0;

  for (const match of text.matchAll(INLINE_RE)) {
    const idx = match.index ?? 0;
    if (idx > lastIndex) {
      nodes.push(<Fragment key={key++}>{text.slice(lastIndex, idx)}</Fragment>);
    }
    const token = match[0];
    if (token.startsWith('$$') && token.endsWith('$$')) {
      nodes.push(
        <span
          key={key++}
          className="block my-2 overflow-x-auto"
          dangerouslySetInnerHTML={{ __html: renderKatexHtml(token.slice(2, -2), true) }}
        />,
      );
    } else if (token.startsWith('\\[') && token.endsWith('\\]')) {
      nodes.push(
        <span
          key={key++}
          className="block my-2 overflow-x-auto"
          dangerouslySetInnerHTML={{ __html: renderKatexHtml(token.slice(2, -2), true) }}
        />,
      );
    } else if (token.startsWith('\\(') && token.endsWith('\\)')) {
      nodes.push(
        <span
          key={key++}
          dangerouslySetInnerHTML={{ __html: renderKatexHtml(token.slice(2, -2), false) }}
        />,
      );
    } else if (token.startsWith('$') && token.endsWith('$')) {
      const inner = token.slice(1, -1);
      // Extra currency guard: pure money/number fragment like "$5-" before another token
      if (/^\d+(?:[.,]\d+)?(?:\s*[-–—/]\s*)?$/.test(inner)) {
        nodes.push(<Fragment key={key++}>{token}</Fragment>);
      } else {
        nodes.push(
          <span
            key={key++}
            dangerouslySetInnerHTML={{ __html: renderKatexHtml(inner, false) }}
          />,
        );
      }
    } else if (token.startsWith('`') && token.endsWith('`')) {
      nodes.push(
        <code
          key={key++}
          className="ll-mono px-1.5 py-0.5 rounded-md bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)] text-[12px]"
        >
          {token.slice(1, -1)}
        </code>,
      );
    } else if (token.startsWith('**') && token.endsWith('**')) {
      nodes.push(
        <strong key={key++} className="font-semibold text-[var(--ll-text)]">
          {renderInline(token.slice(2, -2), onCitationClick)}
        </strong>,
      );
    } else if (token.startsWith('~~') && token.endsWith('~~')) {
      nodes.push(
        <del key={key++} className="text-[var(--ll-muted)]">
          {renderInline(token.slice(2, -2), onCitationClick)}
        </del>,
      );
    } else if (token.startsWith('*') && token.endsWith('*') && token.length > 2) {
      nodes.push(
        <em key={key++} className="italic">
          {renderInline(token.slice(1, -1), onCitationClick)}
        </em>,
      );
    } else if (match[2]) {
      const pageNo = Number(match[2]);
      if (onCitationClick) {
        nodes.push(
          <button
            key={key++}
            type="button"
            onClick={() => onCitationClick({ raw: token, pageNo })}
            className="inline-flex items-center px-1.5 py-0.5 mx-0.5 rounded-md text-[11.5px] font-medium bg-[var(--ll-accent-soft)] text-[var(--ll-accent)] border-0 cursor-pointer hover:opacity-85"
          >
            {token}
          </button>,
        );
      } else {
        nodes.push(
          <span
            key={key++}
            className="inline-flex items-center px-1.5 py-0.5 mx-0.5 rounded-md text-[11.5px] font-medium bg-[var(--ll-surface-subtle)] text-[var(--ll-text-secondary)] border border-[var(--ll-border)]"
          >
            {token}
          </span>,
        );
      }
    } else if (match[3] && match[4]) {
      const timestampMs = parseClockToMs(match[3], match[4]);
      if (onCitationClick) {
        nodes.push(
          <button
            key={key++}
            type="button"
            onClick={() => onCitationClick({ raw: token, timestampMs })}
            className="inline-flex items-center px-1.5 py-0.5 mx-0.5 rounded-md text-[11.5px] font-medium ll-mono bg-[var(--ll-accent-soft)] text-[var(--ll-accent)] border-0 cursor-pointer hover:opacity-85"
          >
            {token}
          </button>,
        );
      } else {
        nodes.push(
          <span
            key={key++}
            className="inline-flex items-center px-1.5 py-0.5 mx-0.5 rounded-md text-[11.5px] font-medium ll-mono bg-[var(--ll-surface-subtle)] text-[var(--ll-text-secondary)] border border-[var(--ll-border)]"
          >
            {token}
          </span>,
        );
      }
    } else {
      nodes.push(<Fragment key={key++}>{token}</Fragment>);
    }
    lastIndex = idx + token.length;
  }
  if (lastIndex < text.length) {
    nodes.push(<Fragment key={key++}>{text.slice(lastIndex)}</Fragment>);
  }
  return nodes;
}

function CodeBlock({ lang, code }: { lang: string; code: string }) {
  const [copied, setCopied] = useState(false);
  const [copyFailed, setCopyFailed] = useState(false);

  async function copyCode() {
    try {
      setCopyFailed(false);
      await navigator.clipboard.writeText(code);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      setCopyFailed(true);
    }
  }

  return (
    <div className="rounded-xl border border-[var(--ll-border)] overflow-hidden bg-[var(--ll-surface-subtle)] my-1.5">
      <div className="flex items-center justify-between px-3 py-1.5 border-b border-[var(--ll-border)] text-[11px] text-[var(--ll-muted)]">
        <span className="ll-mono uppercase">{lang || 'code'}</span>
        <button
          type="button"
          onClick={() => void copyCode()}
          className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded bg-transparent border-0 text-[var(--ll-muted)] hover:text-[var(--ll-text)] cursor-pointer text-[11px]"
        >
          {copied ? <Check className="w-3 h-3 text-[var(--ll-success)]" /> : <Copy className="w-3 h-3" />}
          <span>{copyFailed ? '复制失败，请手动选择' : copied ? '已复制' : '复制'}</span>
        </button>
      </div>
      <pre className="ll-mono text-[12px] p-3 overflow-x-auto m-0 text-[var(--ll-text)]">
        <code>{code}</code>
      </pre>
    </div>
  );
}

type MdBlock =
  | { kind: 'code'; lang: string; code: string }
  | { kind: 'math'; expr: string }
  | { kind: 'heading'; level: number; text: string }
  | { kind: 'hr' }
  | { kind: 'quote'; lines: string[] }
  | { kind: 'table'; headers: string[]; rows: string[][] }
  | { kind: 'ul'; items: string[] }
  | { kind: 'ol'; items: string[] }
  | { kind: 'paragraph'; lines: string[] };

function isTableSeparator(line: string): boolean {
  const trimmed = line.trim();
  if (!trimmed.includes('-')) return false;
  return /^\|?(?:\s*:?-{3,}:?\s*\|)+\s*:?-{3,}:?\s*\|?$/.test(trimmed);
}

function splitTableRow(line: string): string[] {
  const trimmed = line.trim().replace(/^\|/, '').replace(/\|$/, '');
  return trimmed.split('|').map(cell => cell.trim());
}

function parseBlocks(content: string): MdBlock[] {
  const lines = content.replace(/\r\n/g, '\n').split('\n');
  const blocks: MdBlock[] = [];
  let i = 0;

  while (i < lines.length) {
    const rawLine = lines[i];
    const trimmed = rawLine.trim();
    if (!trimmed) {
      i++;
      continue;
    }

    // Fenced code block
    const fenceMatch = trimmed.match(/^```([^\s`]*)\s*$/);
    if (fenceMatch) {
      const lang = fenceMatch[1] ?? '';
      const buf: string[] = [];
      i++;
      while (i < lines.length && !lines[i].trim().startsWith('```')) {
        buf.push(lines[i]);
        i++;
      }
      if (i < lines.length) i++;
      blocks.push({ kind: 'code', lang, code: buf.join('\n') });
      continue;
    }

    // Display math block ($$...$$ or \[...\])
    if (trimmed.startsWith('$$')) {
      if (trimmed.endsWith('$$') && trimmed.length > 4) {
        blocks.push({ kind: 'math', expr: trimmed.slice(2, -2) });
        i++;
        continue;
      }
      const buf: string[] = [trimmed.slice(2)];
      i++;
      while (i < lines.length) {
        const cur = lines[i].trim();
        if (cur.endsWith('$$')) {
          buf.push(cur.slice(0, -2));
          i++;
          break;
        }
        buf.push(lines[i]);
        i++;
      }
      blocks.push({ kind: 'math', expr: buf.join('\n') });
      continue;
    }

    if (trimmed === '\\[') {
      const buf: string[] = [];
      i++;
      while (i < lines.length && lines[i].trim() !== '\\]') {
        buf.push(lines[i]);
        i++;
      }
      if (i < lines.length) i++;
      blocks.push({ kind: 'math', expr: buf.join('\n') });
      continue;
    }

    // Horizontal rule
    if (/^(?:---+|\*\*\*+|___+)$/.test(trimmed)) {
      blocks.push({ kind: 'hr' });
      i++;
      continue;
    }

    // ATX heading (# to ####)
    const headingMatch = trimmed.match(/^(#{1,4})\s+(.+)$/);
    if (headingMatch) {
      blocks.push({ kind: 'heading', level: headingMatch[1].length, text: headingMatch[2] });
      i++;
      continue;
    }

    // Blockquote
    if (trimmed.startsWith('>')) {
      const buf: string[] = [];
      while (i < lines.length && lines[i].trim().startsWith('>')) {
        buf.push(lines[i].trim().replace(/^>\s?/, ''));
        i++;
      }
      blocks.push({ kind: 'quote', lines: buf });
      continue;
    }

    // GFM table
    if (trimmed.includes('|') && i + 1 < lines.length && isTableSeparator(lines[i + 1])) {
      const headers = splitTableRow(rawLine);
      i += 2;
      const rows: string[][] = [];
      while (i < lines.length && lines[i].trim() && lines[i].includes('|')) {
        rows.push(splitTableRow(lines[i]));
        i++;
      }
      blocks.push({ kind: 'table', headers, rows });
      continue;
    }

    // Unordered list
    if (/^\s*[-*•]\s+/.test(rawLine)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*[-*•]\s+/.test(lines[i])) {
        items.push(lines[i].replace(/^\s*[-*•]\s+/, ''));
        i++;
      }
      blocks.push({ kind: 'ul', items });
      continue;
    }

    // Ordered list
    if (/^\s*\d+\.\s+/.test(rawLine)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) {
        items.push(lines[i].replace(/^\s*\d+\.\s+/, ''));
        i++;
      }
      blocks.push({ kind: 'ol', items });
      continue;
    }

    // Paragraph (stop when encountering a new block syntax even on a single newline!)
    const para: string[] = [rawLine];
    i++;
    while (i < lines.length) {
      const next = lines[i];
      const nt = next.trim();
      if (
        !nt ||
        /^```/.test(nt) ||
        nt.startsWith('$$') ||
        nt === '\\[' ||
        /^#{1,4}\s+/.test(nt) ||
        nt.startsWith('>') ||
        /^(?:---+|\*\*\*+|___+)$/.test(nt) ||
        /^\s*[-*•]\s+/.test(next) ||
        /^\s*\d+\.\s+/.test(next) ||
        (nt.includes('|') && i + 1 < lines.length && isTableSeparator(lines[i + 1]))
      ) {
        break;
      }
      para.push(next);
      i++;
    }
    blocks.push({ kind: 'paragraph', lines: para });
  }

  return blocks;
}

export function MarkdownMath({
  content,
  className = '',
  onCitationClick,
}: {
  content: string;
  className?: string;
  onCitationClick?: (hit: CitationPillClick) => void;
}) {
  if (!content) return null;
  const blocks = parseBlocks(content);

  return (
    <div className={`space-y-2 text-[13.5px] leading-relaxed text-[var(--ll-text)] ${className}`}>
      {blocks.map((block, idx) => {
        if (block.kind === 'code') {
          return <CodeBlock key={idx} lang={block.lang} code={block.code} />;
        }
        if (block.kind === 'math') {
          return (
            <div
              key={idx}
              className="my-2 overflow-x-auto"
              dangerouslySetInnerHTML={{ __html: renderKatexHtml(block.expr, true) }}
            />
          );
        }
        if (block.kind === 'hr') {
          return <hr key={idx} className="my-2 border-0 border-t border-[var(--ll-border)]" />;
        }
        if (block.kind === 'heading') {
          const sizeClass =
            block.level === 1 ? 'text-[16px] font-bold pt-1'
            : block.level === 2 ? 'text-[15px] font-semibold pt-1'
            : block.level === 3 ? 'text-[14px] font-semibold pt-0.5'
            : 'text-[13.5px] font-semibold text-[var(--ll-text-secondary)]';
          return (
            <h4 key={idx} className={`m-0 text-[var(--ll-text)] ${sizeClass}`}>
              {renderInline(block.text, onCitationClick)}
            </h4>
          );
        }
        if (block.kind === 'quote') {
          return (
            <blockquote
              key={idx}
              className="m-0 pl-3 py-1 border-l-2 border-[var(--ll-accent)] bg-[var(--ll-surface-subtle)]/70 rounded-r-lg text-[var(--ll-text-secondary)]"
            >
              {block.lines.map((line, i) => (
                <Fragment key={i}>
                  {i > 0 ? <br /> : null}
                  {renderInline(line, onCitationClick)}
                </Fragment>
              ))}
            </blockquote>
          );
        }
        if (block.kind === 'table') {
          return (
            <div key={idx} className="table-wrap rounded-xl border border-[var(--ll-border)] overflow-x-auto">
              <table className="data-table m-0">
                <thead>
                  <tr>
                    {block.headers.map((h, ci) => (
                      <th key={ci}>{renderInline(h, onCitationClick)}</th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {block.rows.map((row, ri) => (
                    <tr key={ri}>
                      {block.headers.map((_, ci) => (
                        <td key={ci}>{renderInline(row[ci] ?? '', onCitationClick)}</td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          );
        }
        if (block.kind === 'ul') {
          return (
            <ul key={idx} className="list-disc pl-5 space-y-1 my-1">
              {block.items.map((item, i) => (
                <li key={i}>{renderInline(item, onCitationClick)}</li>
              ))}
            </ul>
          );
        }
        if (block.kind === 'ol') {
          return (
            <ol key={idx} className="list-decimal pl-5 space-y-1 my-1">
              {block.items.map((item, i) => (
                <li key={i}>{renderInline(item, onCitationClick)}</li>
              ))}
            </ol>
          );
        }
        return (
          <p key={idx} className="m-0 whitespace-pre-wrap">
            {block.lines.map((line, i) => (
              <Fragment key={i}>
                {i > 0 ? <br /> : null}
                {renderInline(line, onCitationClick)}
              </Fragment>
            ))}
          </p>
        );
      })}
    </div>
  );
}
