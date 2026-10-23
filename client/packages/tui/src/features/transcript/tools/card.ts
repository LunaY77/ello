import type { ToolView } from '@ello/client';

import { renderDiff, type DiffHunk } from './diff';

import {
  truncateEnd,
  truncateMiddle,
  width as visibleWidth,
  wrapAnsi,
} from '@/lib/text/ansi';
import { GLYPHS } from '@/lib/theme/glyphs';
import type { Theme } from '@/lib/theme/tokens';

export type ToolBody =
  | { kind: 'diff'; hunks: readonly DiffHunk[] }
  | {
      kind: 'preview';
      lines: readonly {
        text: string;
        stream: 'stdout' | 'stderr' | 'content';
      }[];
      omitted: number;
      numbered?: boolean;
    }
  | { kind: 'error'; message: string; code: string };

export interface ToolCardModel {
  status: ToolView['status'];
  title: string;
  subject: string;
  summary: string | null;
  body: ToolBody | null;
}

const PREVIEW_LINES = 6;
const WRITE_PREVIEW_LINES = 8;

/** ToolView 的终端排版模型：live 与 scrollback 共用。 */
export function toolCard(view: ToolView): ToolCardModel {
  const base = {
    status: view.status,
    title: view.title,
    subject: view.subject.replace(/\s*\n\s*/g, ' '),
    summary: view.summary,
  };
  if (view.status === 'failed' && view.error) {
    return {
      ...base,
      body: {
        kind: 'error',
        message: view.error.message,
        code: view.error.code,
      },
    };
  }
  const builtin = view.builtin;
  if (view.status !== 'ok' || !builtin || !builtin.output)
    return { ...base, body: null };
  switch (builtin.name) {
    case 'edit':
      return {
        ...base,
        body: builtin.output.patch.length
          ? { kind: 'diff', hunks: builtin.output.patch }
          : null,
      };
    case 'write':
      if (!builtin.output.created)
        return {
          ...base,
          body: builtin.output.patch?.length
            ? { kind: 'diff', hunks: builtin.output.patch }
            : null,
        };
      return { ...base, body: contentPreview(builtin.input.content) };
    case 'bash':
      return {
        ...base,
        body: shellPreview(builtin.output.stdout, builtin.output.stderr),
      };
    default:
      return { ...base, body: null };
  }
}

/** stdout 前 6 个非空行，stderr 跟在后面；两者共用 6 行预算。 */
export function shellPreview(
  stdout: string,
  stderr: string,
  budget = PREVIEW_LINES,
): ToolBody | null {
  const out = nonEmpty(stdout).map((text) => ({
    text,
    stream: 'stdout' as const,
  }));
  const err = nonEmpty(stderr).map((text) => ({
    text,
    stream: 'stderr' as const,
  }));
  const all = [...out, ...err];
  if (!all.length) return null;
  return {
    kind: 'preview',
    lines: all.slice(0, budget),
    omitted: Math.max(0, all.length - budget),
  };
}

function contentPreview(content: string): ToolBody | null {
  const lines = content.replace(/\n$/, '').split('\n');
  if (!content) return null;
  return {
    kind: 'preview',
    lines: lines
      .slice(0, WRITE_PREVIEW_LINES)
      .map((text) => ({ text, stream: 'content' as const })),
    omitted: Math.max(0, lines.length - WRITE_PREVIEW_LINES),
    numbered: true,
  };
}

function nonEmpty(text: string): string[] {
  return text.split('\n').filter((line) => line.trim());
}

export interface CardOptions {
  /** running 状态的 spinner 帧。 */
  spinner?: string;
  /** live 区中的终态卡片：body 至多 2 行。 */
  bodyLimit?: number;
}

/** headline 加 body 的行；正文从第 3 列开始。 */
export function renderToolCard(
  card: ToolCardModel,
  columns: number,
  theme: Theme,
  options: CardOptions = {},
): string[] {
  const lines = [
    headline(card, columns, theme, options.spinner ?? GLYPHS.assistant),
  ];
  let body = card.body ? renderBody(card.body, columns, theme) : [];
  if (options.bodyLimit !== undefined && body.length > options.bodyLimit)
    body = body.slice(0, options.bodyLimit);
  return [...lines, ...body];
}

function headline(
  card: ToolCardModel,
  columns: number,
  theme: Theme,
  spinner: string,
): string {
  if (card.title === GLYPHS.shell) {
    // `!` 命令：headline 就是 `! <command>`，非零退出时追加退出码
    const tail = card.summary ? theme.muted(` · ${card.summary}`) : '';
    return `${theme.warning(GLYPHS.shell)} ${truncateMiddle(card.subject, Math.max(4, columns - 2 - visibleWidth(tail)))}${tail}`;
  }
  const glyph = {
    running: theme.accent(spinner),
    ok: theme.success(GLYPHS.ok),
    failed: theme.error(GLYPHS.failed),
    retry: theme.warning(GLYPHS.retry),
    cancelled: theme.muted(GLYPHS.cancelled),
  }[card.status];
  const summary =
    card.status === 'retry'
      ? 'invalid arguments, retrying'
      : card.status === 'cancelled'
        ? 'cancelled'
        : card.status === 'failed'
          ? card.body?.kind === 'error'
            ? null
            : card.summary
          : card.summary;
  const title = card.title;
  const head = (subject: string, tail: string | null) =>
    `${glyph} ${theme.bold(title)}${subject ? ` ${subject}` : ''}${tail ? theme.muted(` · ${tail}`) : ''}`;
  const fixed = 2 + visibleWidth(title) + (card.subject ? 1 : 0);
  const tail = summary ? ` · ${summary}` : '';
  if (fixed + visibleWidth(card.subject) + visibleWidth(tail) <= columns)
    return head(card.subject, summary);
  const roomWithSummary = columns - fixed - visibleWidth(tail);
  if (card.subject && roomWithSummary >= 8)
    return head(truncateMiddle(card.subject, roomWithSummary), summary);
  const room = columns - fixed;
  if (room <= 0) return truncateEnd(head('', null), columns);
  return head(card.subject ? truncateMiddle(card.subject, room) : '', null);
}

function renderBody(body: ToolBody, columns: number, theme: Theme): string[] {
  switch (body.kind) {
    case 'diff':
      return renderDiff(body.hunks, columns, theme);
    case 'error':
      return wrapAnsi(
        `${theme.error(body.message)} ${theme.muted(`(${body.code})`)}`,
        Math.max(1, columns - 2),
      ).map((l) => `  ${l}`);
    case 'preview': {
      const digits = String(body.lines.length).length;
      const out = body.lines.map((line, index) => {
        const paint = line.stream === 'stderr' ? theme.error : theme.muted;
        const number = body.numbered
          ? theme.muted(`${String(index + 1).padStart(digits)} `)
          : '';
        return (
          '  ' +
          number +
          truncateEnd(
            paint(line.text.replace(/\t/g, '    ')),
            Math.max(1, columns - 2 - (body.numbered ? digits + 1 : 0)),
          )
        );
      });
      if (body.omitted)
        out.push('  ' + theme.muted(`… +${body.omitted} lines`));
      return out;
    }
  }
}
