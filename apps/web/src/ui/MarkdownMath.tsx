import katex from 'katex';
import { Fragment, type ReactNode } from 'react';

export interface CitationPillClick {
  raw: string;
  pageNo?: number;
  timestampMs?: number;
}

function renderKatexHtml(expr: string, displayMode: boolean): string {
  try {
    return katex.renderToString(expr.trim(), {
      displayMode,
      throwOnError: false,
      strict: false,
      trust: false,
    });
  } catch {
    return expr;
  }
}

function parseClockToMs(mm: string, ss: string): number {
  return (Number(mm) * 60 + Number(ss)) * 1000;
}

const INLINE_RE =
  /(\$\$[\s\S]+?\$\$|\\\[[\s\S]+?\\\]|\\\([\s\S]+?\\\)|\$(?!\s)(?:\\.|[^$\n])+?(?<!\s)\$|`[^`\n]+`|\*\*[^*\n]+\*\*|\[(?:Slide|P|Page)\s*(\d+)\]|\[(\d{1,3}):(\d{2})\])/gi;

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
      nodes.push(
        <span
          key={key++}
          dangerouslySetInnerHTML={{ __html: renderKatexHtml(token.slice(1, -1), false) }}
        />,
      );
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
          {token.slice(2, -2)}
        </strong>,
      );
    } else if (match[2]) {
      const pageNo = Number(match[2]);
      nodes.push(
        <button
          key={key++}
          type="button"
          onClick={() => onCitationClick?.({ raw: token, pageNo })}
          className="inline-flex items-center px-1.5 py-0.5 mx-0.5 rounded-md text-[11.5px] font-medium bg-[var(--ll-accent-soft)] text-[var(--ll-accent)] border-0 cursor-pointer hover:opacity-85"
        >
          {token}
        </button>,
      );
    } else if (match[3] && match[4]) {
      const timestampMs = parseClockToMs(match[3], match[4]);
      nodes.push(
        <button
          key={key++}
          type="button"
          onClick={() => onCitationClick?.({ raw: token, timestampMs })}
          className="inline-flex items-center px-1.5 py-0.5 mx-0.5 rounded-md text-[11.5px] font-medium ll-mono bg-[var(--ll-accent-soft)] text-[var(--ll-accent)] border-0 cursor-pointer hover:opacity-85"
        >
          {token}
        </button>,
      );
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
  const blocks = content.replace(/\r\n/g, '\n').split(/\n\n+/);

  return (
    <div className={`space-y-2 text-[13.5px] leading-relaxed text-[var(--ll-text)] ${className}`}>
      {blocks.map((rawBlock, idx) => {
        const block = rawBlock.trim();
        if (!block) return null;
        if (block.startsWith('```') && block.endsWith('```')) {
          const inner = block.replace(/^```[^\n]*\n?/, '').replace(/\n?```$/, '');
          return (
            <pre
              key={idx}
              className="ll-mono text-[12px] p-3 rounded-xl bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)] overflow-x-auto m-0"
            >
              <code>{inner}</code>
            </pre>
          );
        }
        if (block.startsWith('$$') && block.endsWith('$$')) {
          return (
            <div
              key={idx}
              className="my-2 overflow-x-auto"
              dangerouslySetInnerHTML={{ __html: renderKatexHtml(block.slice(2, -2), true) }}
            />
          );
        }
        const lines = block.split('\n');
        if (lines.every(line => /^\s*[-*•]\s+/.test(line))) {
          return (
            <ul key={idx} className="list-disc pl-5 space-y-1 my-1">
              {lines.map((line, i) => (
                <li key={i}>{renderInline(line.replace(/^\s*[-*•]\s+/, ''), onCitationClick)}</li>
              ))}
            </ul>
          );
        }
        if (lines.every(line => /^\s*\d+\.\s+/.test(line))) {
          return (
            <ol key={idx} className="list-decimal pl-5 space-y-1 my-1">
              {lines.map((line, i) => (
                <li key={i}>{renderInline(line.replace(/^\s*\d+\.\s+/, ''), onCitationClick)}</li>
              ))}
            </ol>
          );
        }
        if (lines.length === 1 && /^#{1,3}\s+/.test(block)) {
          const text = block.replace(/^#{1,3}\s+/, '');
          return (
            <h4 key={idx} className="m-0 pt-1 text-[14px] font-semibold text-[var(--ll-text)]">
              {renderInline(text, onCitationClick)}
            </h4>
          );
        }
        return (
          <p key={idx} className="m-0 whitespace-pre-wrap">
            {lines.map((line, i) => (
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
