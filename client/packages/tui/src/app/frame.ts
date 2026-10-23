import type { ConnectionState, SessionState } from '@ello/client';

import { layoutFooter, type FooterItem } from '@/features/footer';
import {
  assistantLines,
  type RenderContext,
  renderToolCard,
  toolCard,
} from '@/features/transcript';
import type { LiveContent } from '@/features/transcript';
import type { Buffer } from '@/lib/editor/buffer';
import {
  allocateLive,
  composerMaxRows,
  layoutFrame,
} from '@/lib/screen/layout';
import {
  padEnd,
  truncateEnd,
  truncateMiddle,
  width as visibleWidth,
} from '@/lib/text/ansi';
import { formatDuration } from '@/lib/text/format';
import { layoutText } from '@/lib/text/layout';
import { GLYPHS } from '@/lib/theme/glyphs';

export interface FrameModel {
  ctx: RenderContext;
  rows: number;
  session: SessionState | null;
  live: LiveContent;
  connection: ConnectionState;
  composer: Buffer;
  /** 当前 spinner 字形。 */
  spinner: string;
  now: number;
  /** 状态行：null 时按会话状态推导。 */
  status: string | null;
  footer: readonly FooterItem[];
  /** 面板的行与其中的光标（相对面板首行）。 */
  panel: { lines: readonly string[]; cursor?: { row: number; column: number } };
  suggestions: readonly string[];
  /** 队列中额外的行（运行中发起的 `!` 命令）。 */
  queueExtra: readonly string[];
  /** composer 边框是否为激活色（面板打开时）。 */
  activeBorder: boolean;
  placeholder: string;
}

export interface Frame {
  lines: string[];
  /** 终端光标相对动态帧左上角的位置；null 时隐藏。 */
  cursor: { x: number; y: number } | null;
}

/** 整个动态帧：live 区加 dock；行数满足 frame <= rows - 1（fits 时）。 */
export function renderFrame(model: FrameModel): Frame {
  const { ctx, rows } = model;
  const composer = renderComposer(model);
  const layout = layoutFrame({
    rows,
    panelRows: model.panel.lines.length,
    suggestionRows: model.suggestions.length,
    composerRows: composer.rows.length,
    agentListRows: 0,
  });
  const live = renderLive(model, layout.liveRows);
  const status = model.status ?? '';
  const dock = [
    ...model.panel.lines,
    ...model.suggestions,
    truncateEnd(status, ctx.columns),
    ...composer.lines,
    renderFooter(model),
  ];
  if (model.panel.cursor) {
    return {
      lines: [...live, ...dock],
      cursor: {
        x: model.panel.cursor.column,
        y: live.length + model.panel.cursor.row,
      },
    };
  }
  const cursorY =
    live.length +
    model.panel.lines.length +
    model.suggestions.length +
    1 +
    1 +
    composer.cursorRow;
  return {
    lines: [...live, ...dock],
    cursor: composer.cursorRow < 0 ? null : { x: composer.cursorX, y: cursorY },
  };
}

function renderLive(model: FrameModel, rows: number): string[] {
  const { ctx, session, live } = model;
  const theme = ctx.theme;
  if (!session || rows <= 0) return [];
  const running = session.status.state !== 'idle';
  const thinking =
    live.thinking === null ? null : thinkingPreview(live.thinking, ctx);
  const tail = live.tail
    ? ['', ...assistantLines(live.tail.markdown, live.tail.first, ctx, true)]
    : [];
  const tools = live.tools.map((view) =>
    renderToolCard(toolCard(view), ctx.columns, theme, {
      spinner: model.spinner,
      bodyLimit: 2,
    }),
  );
  const queue = [
    ...(running
      ? session.queue.map((item) => {
          const text =
            typeof item.content === 'string'
              ? item.content
              : item.content
                  .map((c) => (typeof c === 'string' ? c : ''))
                  .join(' ');
          const label = item.kind === 'steer' ? 'steer' : 'next turn';
          const room = ctx.columns - 4 - label.length - 2;
          return `  ${theme.accent(GLYPHS.prompt)} ${padEnd(truncateEnd(text.split('\n')[0] ?? '', room), room)}  ${theme.muted(label)}`;
        })
      : []),
    ...model.queueExtra,
  ];
  return allocateLive(rows, {
    thinking,
    tail,
    tools,
    compacting: session.compacting
      ? theme.muted(`${GLYPHS.notice} Compacting context…`)
      : null,
    queue,
    queueTitle: `  ${theme.muted('Queued')}`,
    moreTools: (count) => `  ${theme.muted(`… +${count} running`)}`,
    moreQueued: (count) => `  ${theme.muted(`… +${count} queued`)}`,
  });
}

/** 思考尾部预览：`✻ ` 加最后一个视觉行，前面截断时以 `…` 开头。 */
function thinkingPreview(text: string, ctx: RenderContext): string {
  const last = text.trimEnd().split('\n').at(-1) ?? '';
  const room = ctx.columns - 2;
  const shown =
    visibleWidth(last) > room
      ? '…' + [...last].slice(-(room - 1)).join('')
      : last;
  return ctx.theme.muted(`${GLYPHS.thinking} ${shown}`);
}

interface ComposerRender {
  lines: string[];
  rows: string[];
  cursorRow: number;
  cursorX: number;
}

/** composer 的可见文本行数（面板据此计算列表行数）。 */
export function composerRowCount(
  text: string,
  cursor: number,
  columns: number,
  rows: number,
): number {
  if (!text) return 1;
  return Math.min(
    layoutText(text, cursor, Math.max(1, columns - 6)).rows.length,
    composerMaxRows(rows),
  );
}

/** 单边框 composer：首行 `› `，续行缩进 2 列；可见行数有上限，窗口跟随光标。 */
export function renderComposer(model: FrameModel): ComposerRender {
  const { ctx, composer } = model;
  const theme = ctx.theme;
  const inner = Math.max(1, ctx.columns - 4);
  const textWidth = Math.max(1, inner - 2);
  const border = model.activeBorder ? theme.borderActive : theme.border;
  const shell = composer.text.startsWith('!');
  const prompt = shell
    ? theme.warning(GLYPHS.shell)
    : theme.accent(GLYPHS.prompt);
  let rows: string[];
  let cursorRow = 0;
  let cursorColumn = 0;
  if (!composer.text) {
    rows = [
      `${prompt} ${truncateEnd(theme.muted(model.placeholder), textWidth)}`,
    ];
  } else {
    const layout = layoutText(composer.text, composer.cursor, textWidth);
    const max = composerMaxRows(model.rows);
    const top = Math.min(
      Math.max(0, layout.cursorRow - max + 1),
      Math.max(0, layout.rows.length - max),
    );
    const visible = layout.rows.slice(top, top + max);
    rows = visible.map((row, i) => {
      const text = composer.text.slice(row.startOffset, row.endOffset);
      return `${top + i === 0 ? prompt : ' '} ${text}`;
    });
    cursorRow = layout.cursorRow - top;
    cursorColumn = layout.cursorColumn;
  }
  const lines = [
    border(`╭${'─'.repeat(inner + 2)}╮`),
    ...rows.map((row) => `${border('│')} ${padEnd(row, inner)} ${border('│')}`),
    border(`╰${'─'.repeat(inner + 2)}╯`),
  ];
  return { lines, rows, cursorRow, cursorX: 2 + 2 + cursorColumn };
}

function renderFooter(model: FrameModel): string {
  const { ctx } = model;
  const { left, right } = layoutFooter(model.footer, ctx.columns);
  const paint = (pick: { item: FooterItem; text: string }) =>
    (pick.item.tone ? ctx.theme[pick.item.tone] : ctx.theme.muted)(pick.text);
  const leftText = left.map(paint).join(ctx.theme.muted(' · '));
  const rightText = right.map(paint).join(ctx.theme.muted(' · '));
  const gap = Math.max(
    right.length && left.length ? 2 : 0,
    ctx.columns - visibleWidth(leftText) - visibleWidth(rightText),
  );
  return leftText + ' '.repeat(gap) + rightText;
}

/** 状态行（会话部分）：重试、compaction、运行中；停滞时追加提示。 */
export function sessionStatus(
  session: SessionState,
  spinner: string,
  now: number,
  ctx: RenderContext,
  lastActivity: number,
): string {
  const theme = ctx.theme;
  const spin = theme.accent(spinner);
  const retry = session.live?.retry;
  if (retry && retry.at + retry.delay * 1000 > now) {
    const wait = Math.max(
      0,
      Math.ceil((retry.at + retry.delay * 1000 - now) / 1000),
    );
    return `${spin} Retrying in ${wait}s (attempt ${retry.attempt}) · ${theme.muted(retry.error.code)}`;
  }
  if (session.compacting || session.status.state === 'compacting')
    return `${spin} Compacting context…`;
  if (session.status.state === 'idle') return '';
  const started = session.run?.startedAt
    ? Date.parse(session.run.startedAt)
    : null;
  const elapsed = started === null ? '' : ` · ${formatDuration(now - started)}`;
  const quiet = now - lastActivity;
  const stalled =
    quiet >= 30_000
      ? theme.warning(` · no output for ${Math.floor(quiet / 1000)}s`)
      : '';
  return `${spin} Working${elapsed}${stalled} ${theme.muted('· esc to interrupt')}`;
}

export function connectionStatus(
  connection: ConnectionState,
  ctx: RenderContext,
): string | null {
  if (connection.status === 'reconnecting')
    return `${ctx.theme.warning(GLYPHS.alert)} Reconnecting… (attempt ${connection.attempt})`;
  if (connection.status === 'connecting')
    return `${ctx.theme.warning(GLYPHS.alert)} Connecting…`;
  return null;
}

/** 中间截断的命令（状态行与队列）。 */
export function shortCommand(command: string, room: number): string {
  return truncateMiddle(command.replace(/\s*\n\s*/g, ' '), room);
}
