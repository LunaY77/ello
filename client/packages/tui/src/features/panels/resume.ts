import { matchText, type ElloClient } from '@ello/client';
import type { SessionSummary } from '@ello/protocol';

import { LineInput } from '@/components/panel/line-input';
import {
  hintLine,
  ListCursor,
  listRow,
  titleLine,
  type Panel,
  type PanelContext,
  type PanelHost,
  type PanelRender,
} from '@/components/panel/panel';
import type { KeyEvent } from '@/lib/input/keys';
import { panelVisibleRows } from '@/lib/screen/layout';
import {
  padEnd,
  truncateEnd,
  truncateMiddle,
  width as visibleWidth,
} from '@/lib/text/ansi';
import { formatAgo, tildify } from '@/lib/text/format';

const MAX_ITEMS = 1000;

export interface ResumeCallbacks {
  open(summary: SessionSummary): Promise<void>;
  /** Ctrl+D：确认后删除（运行中的先中断）；返回是否已删除。 */
  remove(summary: SessionSummary): Promise<boolean>;
  notice(text: string): void;
}

/** 回答“我之前在做的那件事在哪”：缺省只看当前目录，按最近活动排序；Ctrl+A 切换全部目录。 */
export class ResumePicker implements Panel {
  readonly id = 'resume';
  private all = false;
  private readonly filter = new LineInput();
  private readonly list = new ListCursor();
  /** 第一次加载时的顺序：之后的 session.changed 只就地更新，不移动选中项。 */
  private order: string[] = [];

  constructor(
    private readonly host: PanelHost,
    private readonly client: ElloClient,
    private readonly scope: {
      cwd: string;
      agent: string | null;
      current: string | null;
      home: string;
    },
    private readonly callbacks: ResumeCallbacks,
  ) {
    this.load();
  }

  private load(): void {
    this.order = [];
    this.list.set(0, 0);
    const filter = {
      ...(this.all ? {} : { cwd: this.scope.cwd }),
      ...(this.scope.agent ? { agent: this.scope.agent } : {}),
    };
    this.client
      .loadSessions(filter)
      .catch(() => undefined)
      .finally(() => this.host.render());
  }

  private items(): SessionSummary[] {
    const list = this.client.getSnapshot().sessionList;
    const byId = new Map(list.items.map((item) => [item.id, item]));
    // 新出现的会话排在最前，已删除的移出；其余保持第一次加载时的顺序
    const fresh = list.items
      .filter((item) => !this.order.includes(item.id))
      .map((item) => item.id);
    this.order = this.order.length
      ? [...fresh, ...this.order.filter((id) => byId.has(id))]
      : fresh;
    const query = this.filter.text.trim();
    return this.order
      .map((id) => byId.get(id)!)
      .filter((item) => !query || matchText(query, item.title ?? '') !== null);
  }

  render(ctx: PanelContext): PanelRender {
    const { theme, columns } = ctx;
    const state = this.client.getSnapshot().sessionList;
    const items = this.items();
    const visible = panelVisibleRows(ctx.rows, 3, ctx.composerRows);
    if (
      items.length < visible &&
      state.nextCursor &&
      !state.loading &&
      state.items.length < MAX_ITEMS
    ) {
      this.client
        .loadMoreSessions()
        .catch(() => undefined)
        .finally(() => this.host.render());
    }
    const title = `Resume · ${this.all ? 'all directories' : 'this directory'}`;
    const filter = this.filter.render(
      theme,
      columns,
      'type to filter',
      `${theme.muted('/')} `,
    );
    const lines = [
      titleLine(theme, columns, title, this.list.label(items.length, visible)),
      filter.line,
    ];
    if (state.loading && !items.length) lines.push(theme.muted('  Loading…'));
    else if (state.error)
      lines.push(
        theme.error(`  ✗ ${state.error.message} (${state.error.code})`),
      );
    else if (!items.length)
      lines.push(
        theme.muted(
          this.filter.text ? '  No sessions match' : '  No sessions yet',
        ),
      );
    const [start, end] = this.list.window(items.length, visible);
    const now = new Date(ctx.now);
    for (let i = start; i < end; i++) {
      const item = items[i]!;
      const glyph =
        item.run_status === 'running'
          ? theme.accent('●')
          : item.run_status === 'failed'
            ? theme.error('✗')
            : item.run_status === 'interrupted'
              ? theme.warning('!')
              : ' ';
      const when = formatAgo(new Date(item.updated_at), now);
      const tag = item.id === this.scope.current ? '  current' : '';
      const right = theme.muted(`${when.padStart(10)}${tag}`);
      const dir = this.all
        ? theme.muted(
            `  ${truncateMiddle(tildify(item.cwd, this.scope.home), 24)}`,
          )
        : '';
      const name = item.title ?? theme.muted('(untitled)');
      const room = columns - 4 - visibleWidth(right) - visibleWidth(dir);
      lines.push(
        listRow(
          theme,
          columns,
          i === this.list.selected,
          `${glyph} ${padEnd(truncateEnd(name, room), room)}${dir}${right}`,
        ),
      );
    }
    const capped =
      state.items.length >= MAX_ITEMS
        ? ` · showing the ${MAX_ITEMS} most recent`
        : '';
    lines.push(
      hintLine(
        theme,
        columns,
        `↑↓ select · enter open · ctrl+a ${this.all ? 'this directory' : 'all directories'} · ctrl+d delete · esc close${capped}`,
      ),
    );
    return { lines, cursor: { row: 1, column: filter.column } };
  }

  onKey(event: KeyEvent): 'handled' | 'close' | 'pass' {
    const items = this.items();
    if (event.type === 'key') {
      if (event.name === 'enter') {
        const item = items[this.list.selected];
        if (!item) return 'handled';
        if (item.id === this.scope.current) return 'close';
        this.callbacks.open(item).catch(() => undefined);
        return 'handled';
      }
      if (event.name === 'ctrl-a') {
        this.all = !this.all;
        this.load();
        return 'handled';
      }
      if (event.name === 'ctrl-d') {
        const item = items[this.list.selected];
        if (!item) return 'handled';
        if (item.id === this.scope.current) {
          this.callbacks.notice('✗ Use /delete to delete the current session');
          return 'handled';
        }
        this.callbacks.remove(item).catch(() => undefined);
        return 'handled';
      }
    }
    if (this.list.key(event, items.length, 8)) return 'handled';
    if (this.filter.key(event)) {
      this.list.set(0, items.length);
      return 'handled';
    }
    return 'pass';
  }
}
