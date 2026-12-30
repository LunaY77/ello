import { Fragment, type ReactNode } from 'react';

import { sanitizeMarkdownUrl } from './markdown-url';

const INLINE_MD_RE =
  /(`[^`\n]+`|\*\*[^*\n]+?\*\*|(?<!\*)\*(?!\s)([^*\n]+?)(?<!\s)\*(?!\*)|\[([^\]]+)\]\((https?:\/\/[^\s)]+)\))/g;

/** 渲染用户气泡内单行 Markdown 富文本（粗体、斜体、高对比度行内代码、安全外链）。 */
export function renderInlineUserMarkdown(text: string): ReactNode[] {
  if (!text) return [];
  const out: ReactNode[] = [];
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  INLINE_MD_RE.lastIndex = 0;

  while ((match = INLINE_MD_RE.exec(text)) !== null) {
    if (match.index > lastIndex) {
      out.push(text.slice(lastIndex, match.index));
    }
    const token = match[0];
    const key = `${match.index}:${token.length}`;
    if (token.startsWith('`') && token.endsWith('`')) {
      out.push(
        <code
          key={key}
          className="rounded-[var(--radius-sm)] border border-border/60 bg-background/85 px-1.5 py-[1px] font-mono text-xs break-normal [overflow-wrap:break-word] text-foreground"
        >
          {token.slice(1, -1)}
        </code>,
      );
    } else if (token.startsWith('**') && token.endsWith('**')) {
      out.push(
        <strong key={key} className="font-semibold text-foreground">
          {token.slice(2, -2)}
        </strong>,
      );
    } else if (match[2] !== undefined) {
      out.push(
        <em key={key} className="italic">
          {match[2]}
        </em>,
      );
    } else if (match[3] !== undefined && match[4] !== undefined) {
      const safeHref = sanitizeMarkdownUrl(match[4], 'href');
      if (safeHref) {
        out.push(
          <a
            key={key}
            href={safeHref}
            target="_blank"
            rel="noreferrer"
            className="text-link hover:underline"
          >
            {match[3]}
          </a>,
        );
      } else {
        out.push(match[3]);
      }
    } else {
      out.push(token);
    }
    lastIndex = match.index + token.length;
  }

  if (lastIndex < text.length) {
    out.push(text.slice(lastIndex));
  }
  return out;
}

/** 将纯文本片段按紧凑 Markdown（围栏代码块、有序/无序列表、单换行 `<br/>` 与行内格式）渲染，兼容短消息 `w-fit` 收缩。 */
export function renderCompactUserMarkdown(
  raw: string,
  keyPrefix = 'umd',
): ReactNode {
  if (!raw) return null;
  // 若无换行且无块级前缀，直接返回轻量行内节点，避免多余块级盒拉宽短气泡（如 `hi`）
  if (!raw.includes('\n') && !/^\s*(?:[-*+]|\d+\.|```)\s?/.test(raw)) {
    return <>{renderInlineUserMarkdown(raw)}</>;
  }

  const nodes: ReactNode[] = [];
  const lines = raw.split('\n');
  let i = 0;

  while (i < lines.length) {
    const line = lines[i] ?? '';

    // 围栏代码块
    const fenceMatch = /^\s*```([a-zA-Z0-9_-]*)\s*$/.exec(line);
    if (fenceMatch) {
      const codeLines: string[] = [];
      i += 1;
      while (i < lines.length && !/^\s*```\s*$/.test(lines[i] ?? '')) {
        codeLines.push(lines[i] ?? '');
        i += 1;
      }
      if (i < lines.length) i += 1;
      nodes.push(
        <pre
          key={`${keyPrefix}:pre:${i}`}
          className="my-1.5 overflow-x-auto rounded-[8px] border border-border/70 bg-card px-3 py-2 font-mono text-xs leading-[1.55] text-foreground"
        >
          <code className="bg-transparent p-0 font-mono text-xs text-foreground">
            {codeLines.join('\n')}
          </code>
        </pre>,
      );
      continue;
    }

    // 无序列表
    if (/^\s*[-*+]\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*[-*+]\s+/.test(lines[i] ?? '')) {
        items.push((lines[i] ?? '').replace(/^\s*[-*+]\s+/, ''));
        i += 1;
      }
      nodes.push(
        <ul
          key={`${keyPrefix}:ul:${i}`}
          className="mt-1.5 list-disc space-y-0.5 pl-4 first:mt-0"
        >
          {items.map((itemText, idx) => (
            <li key={idx}>{renderInlineUserMarkdown(itemText)}</li>
          ))}
        </ul>,
      );
      continue;
    }

    // 有序列表
    if (/^\s*\d+\.\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i] ?? '')) {
        items.push((lines[i] ?? '').replace(/^\s*\d+\.\s+/, ''));
        i += 1;
      }
      nodes.push(
        <ol
          key={`${keyPrefix}:ol:${i}`}
          className="mt-1.5 list-decimal space-y-0.5 pl-4 first:mt-0"
        >
          {items.map((itemText, idx) => (
            <li key={idx}>{renderInlineUserMarkdown(itemText)}</li>
          ))}
        </ol>,
      );
      continue;
    }

    // 空行分隔段落
    if (line.trim() === '') {
      i += 1;
      continue;
    }

    // 连续普通文本行保留单换行（breaks: true）
    const paraLines: string[] = [];
    while (
      i < lines.length &&
      (lines[i] ?? '').trim() !== '' &&
      !/^\s*```/.test(lines[i] ?? '') &&
      !/^\s*[-*+]\s+/.test(lines[i] ?? '') &&
      !/^\s*\d+\.\s+/.test(lines[i] ?? '')
    ) {
      paraLines.push(lines[i] ?? '');
      i += 1;
    }
    nodes.push(
      <p key={`${keyPrefix}:p:${i}`} className="mt-1.5 first:mt-0">
        {paraLines.map((pLine, idx) => (
          <Fragment key={idx}>
            {idx > 0 && <br />}
            {renderInlineUserMarkdown(pLine)}
          </Fragment>
        ))}
      </p>,
    );
  }

  return <>{nodes}</>;
}

/** 拆离用户消息头部由引用胶囊拼入的 Markdown `> ...` 引用块与正文，供气泡顶部引用预览块展示。 */
export function splitLeadingUserQuote(raw: string): {
  quotedMarkdown: string | null;
  bodyText: string;
} {
  const lines = raw.split('\n');
  let i = 0;
  const quotedLines: string[] = [];
  while (i < lines.length && /^\s*>\s?/.test(lines[i] ?? '')) {
    quotedLines.push((lines[i] ?? '').replace(/^\s*>\s?/, ''));
    i += 1;
  }
  if (quotedLines.length === 0) {
    return { quotedMarkdown: null, bodyText: raw };
  }
  while (i < lines.length && (lines[i] ?? '').trim() === '') {
    i += 1;
  }
  const rest = lines.slice(i).join('\n');
  if (!rest.trim()) {
    return { quotedMarkdown: null, bodyText: raw };
  }
  return {
    quotedMarkdown: quotedLines.join('\n').trim(),
    bodyText: rest,
  };
}
