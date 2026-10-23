import type { Item } from './items';
import {
  renderToolCard,
  shellPreview,
  toolCard,
  type ToolCardModel,
} from './tools/card';

import { renderMarkdown } from '@/lib/markdown/render';
import {
  padEnd,
  truncateEnd,
  width as visibleWidth,
  wrapAnsi,
} from '@/lib/text/ansi';
import { formatDuration, formatTokens, tildify } from '@/lib/text/format';
import { GLYPHS } from '@/lib/theme/glyphs';
import type { Theme } from '@/lib/theme/tokens';

const USER_MAX_LINES = 20;

export interface RenderContext {
  theme: Theme;
  columns: number;
  home: string;
}

/** 一条条目的 scrollback 行；每条以一个空行开头，回合之间因此空一行。 */
export function renderItem(item: Item, ctx: RenderContext): string[] {
  const { theme, columns } = ctx;
  const body = columns - 2;
  switch (item.kind) {
    case 'header':
      return ['', ...header(item, ctx)];
    case 'earlier':
      return [
        '',
        theme.muted(
          `${GLYPHS.notice} Earlier messages not shown · /export to read the whole session`,
        ),
      ];
    case 'user': {
      let lines = item.text
        .replace(/\r\n?/g, '\n')
        .split('\n')
        .flatMap((line) => wrapAnsi(line, body));
      if (lines.length > USER_MAX_LINES)
        lines = [
          ...lines.slice(0, USER_MAX_LINES),
          theme.muted(`… +${lines.length - USER_MAX_LINES} lines`),
        ];
      if (item.images) lines.push(theme.muted(`[image ×${item.images}]`));
      return [
        '',
        ...lines.map((line, i) =>
          i === 0 ? `${theme.accent(GLYPHS.user)} ${line}` : `  ${line}`,
        ),
      ];
    }
    case 'notice-input':
      return [
        '',
        truncateEnd(
          theme.muted(`${GLYPHS.notice} ${item.text.split('\n')[0] ?? ''}`),
          columns,
        ),
      ];
    case 'assistant':
      return ['', ...assistantLines(item.markdown, item.first, ctx)];
    case 'thinking':
      return [
        '',
        theme.muted(
          `${GLYPHS.thinking} Thought · ${item.lines} line${item.lines === 1 ? '' : 's'}`,
        ),
      ];
    case 'tool':
      return ['', ...renderToolCard(toolCard(item.view), columns, theme)];
    case 'compaction':
      return [
        '',
        theme.muted(
          `${GLYPHS.notice} Context compacted · ${formatTokens(item.before)}${item.after === null ? ' tokens before' : ` → ${formatTokens(item.after)} tokens`}`,
        ),
      ];
    case 'compaction-failed':
      return [
        '',
        `${theme.warning(GLYPHS.warning)} ${theme.warning('Compaction failed:')} ${item.message} ${theme.muted(`(${item.code})`)}${item.disabled ? theme.muted(' · auto compaction off') : ''}`,
      ];
    case 'retry':
      return [
        '',
        theme.muted(
          `${GLYPHS.retry} Request retried (attempt ${item.attempt}); output above was discarded`,
        ),
      ];
    case 'run-end':
      return ['', runEnd(item, ctx)];
    case 'shell':
      return ['', ...renderToolCard(shellCard(item), columns, theme)];
    case 'param':
      return ['', theme.muted(`${GLYPHS.notice} ${item.label}: ${item.value}`)];
    case 'output':
      return [
        '',
        theme.accent(theme.bold(item.title)),
        ...renderMarkdown(item.markdown, body, theme).map(
          (line) => `  ${line}`,
        ),
      ];
    case 'local': {
      const paint =
        item.tone === 'error'
          ? theme.error
          : item.tone === 'warning'
            ? theme.warning
            : theme.muted;
      return ['', ...wrapAnsi(paint(item.text), columns)];
    }
  }
}

/** assistant 块：首块 `● ` 后接 Markdown，其余块与续行缩进 2 列。 */
export function assistantLines(
  markdown: string,
  first: boolean,
  ctx: RenderContext,
  streaming = false,
): string[] {
  const lines = renderMarkdown(markdown, ctx.columns - 2, ctx.theme, {
    streaming,
  });
  return lines.map((line, i) =>
    i === 0 && first
      ? `${ctx.theme.text(GLYPHS.assistant)} ${line}`
      : `  ${line}`,
  );
}

function header(
  item: Extract<Item, { kind: 'header' }>,
  ctx: RenderContext,
): string[] {
  const { theme } = ctx;
  const rows: [string, string][] = [
    ['cwd', tildify(item.cwd, ctx.home)],
    ['model', item.model],
    ['agent', item.agent],
    ['session', item.sessionId.slice(0, 8)],
  ];
  const label = 8;
  const inner = Math.min(
    ctx.columns - 4,
    Math.max(
      24,
      ...rows.map(([, v]) => label + visibleWidth(v)),
      visibleWidth(`Ello ${item.version}`),
    ),
  );
  const line = (text: string) =>
    theme.border('│ ') +
    padEnd(truncateEnd(text, inner), inner) +
    theme.border(' │');
  return [
    theme.border(`╭${'─'.repeat(inner + 2)}╮`),
    line(`${theme.bold('Ello')} ${theme.muted(item.version)}`),
    ...rows.map(([key, value]) =>
      line(`${theme.muted(key.padEnd(label))}${value}`),
    ),
    theme.border(`╰${'─'.repeat(inner + 2)}╯`),
  ];
}

function runEnd(
  item: Extract<Item, { kind: 'run-end' }>,
  ctx: RenderContext,
): string {
  const { theme } = ctx;
  switch (item.status) {
    case 'completed': {
      const label =
        item.ms === null ? ' Done ' : ` Worked for ${formatDuration(item.ms)} `;
      return theme.muted(`─${label}─`);
    }
    case 'cancelled':
      return `${theme.muted(GLYPHS.cancelled)} Interrupted`;
    case 'failed':
      return `${theme.error(GLYPHS.failed)} ${item.error?.message ?? 'Run failed'}${item.error ? theme.muted(` (${item.error.code})`) : ''}`;
    case 'interrupted':
      return `${theme.warning(GLYPHS.warning)} Run was interrupted (server restarted)`;
  }
}

/** `!` 命令条目：与 bash 卡片同一渲染；正文去掉说明行、`$ <command>` 行与退出码行。 */
export function shellCard(item: {
  command: string;
  exitCode: number;
  text: string;
}): ToolCardModel {
  const lines = item.text.split('\n');
  const body = lines.filter(
    (line, index) =>
      index > 0 &&
      !line.startsWith('$ ') &&
      !/^\[exit code: -?\d+\]$/.test(line),
  );
  return {
    status: 'ok',
    title: GLYPHS.shell,
    subject: item.command.replace(/\s*\n\s*/g, ' '),
    summary: item.exitCode !== 0 ? `exit code ${item.exitCode}` : null,
    body: shellPreview(body.join('\n'), ''),
  };
}
