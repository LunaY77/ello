import { rankItems, type Message, type ParamOption } from '@ello/client';
import { messageText } from '../commands/labels.js';
import { formatAgo } from '../text/format.js';
import type { KeyEvent } from '../input/keys.js';
import { panelVisibleRows } from '../screen/layout.js';

import { LineInput } from './filter.js';
import { hintLine, ListCursor, listRow, titleLine, type Panel, type PanelContext, type PanelHost, type PanelRender } from './panel.js';

const ISO_TIME = /^\d{4}-\d\d-\d\dT\d\d:\d\d/;

/** 选项的标题与说明：Message 经文案表渲染；ISO 时间显示为相对时间。 */
export const text = (value: string | Message | undefined): string => {
  if (value === undefined) return '';
  if (typeof value !== 'string') return messageText(value);
  return ISO_TIME.test(value) ? formatAgo(new Date(value)) : value;
};

export interface SelectOptions {
  title: string;
  load(signal: AbortSignal): Promise<readonly ParamOption[]> | readonly ParamOption[];
  filter?: string;
  /** 加载中显示的文案（缺省 `Loading…`）。 */
  loading?: string;
  onSelect(value: string): Promise<void>;
  onDismiss?(): void;
}

/** choice 参数的通用界面：过滤行、当前值标记、disabled 原因；Enter 以选中项执行，失败时保持打开。 */
export class SelectPanel implements Panel {
  readonly id = 'select';
  private options: readonly ParamOption[] | null = null;
  private error: string | null = null;
  private busy = false;
  private readonly filter: LineInput;
  private readonly list = new ListCursor();
  private readonly controller = new AbortController();
  private initial = true;

  constructor(
    private readonly host: PanelHost,
    private readonly spec: SelectOptions,
  ) {
    this.filter = new LineInput(spec.filter ?? '');
    Promise.resolve()
      .then(() => spec.load(this.controller.signal))
      .then((options) => {
        this.options = options;
        host.render();
      })
      .catch((error: unknown) => {
        if (this.controller.signal.aborted) return;
        this.error = describeError(error);
        host.render();
      });
  }

  private visible(): ParamOption[] {
    const options = this.options ?? [];
    const query = this.filter.text.trim();
    const ranked = rankItems(
      options.map((option, order) => ({ key: option.value, title: `${text(option.title)} ${option.value}`, order, option })),
      query,
    ).map((r) => r.item.option);
    if (this.initial) {
      this.initial = false;
      const current = ranked.findIndex((option) => option.current);
      if (current >= 0) this.list.set(current, ranked.length);
    }
    return ranked;
  }

  render(ctx: PanelContext): PanelRender {
    const { theme, columns } = ctx;
    const visibleRows = panelVisibleRows(ctx.rows, 3, ctx.composerRows);
    const options = this.visible();
    const filter = this.filter.render(theme, columns, 'type to filter', `${theme.muted('/')} `);
    const lines = [titleLine(theme, columns, this.spec.title, this.list.label(options.length, visibleRows)), filter.line];
    if (this.options === null && !this.error) lines.push(theme.muted(`  ${this.spec.loading ?? 'Loading…'}`));
    else if (this.options !== null && !options.length) lines.push(theme.muted('  No matches'));
    else {
      const [start, end] = this.list.window(options.length, visibleRows);
      for (let index = start; index < end; index++) {
        const option = options[index]!;
        const title = text(option.title);
        const detail = option.disabled ? text(option.disabled) : text(option.detail);
        const tag = option.current ? theme.accent('  current') : '';
        const body = option.disabled
          ? theme.muted(`${title}${detail ? `  ${detail}` : ''}`)
          : `${title}${detail ? theme.muted(`  ${detail}`) : ''}${tag}`;
        lines.push(listRow(theme, columns, index === this.list.selected, body));
      }
    }
    if (this.error) lines.push(theme.error(`  ✗ ${this.error}`));
    lines.push(hintLine(theme, columns, this.busy ? `${ctx.spinner} working…` : '↑↓ select · enter choose · esc close'));
    return { lines, cursor: { row: 1, column: filter.column } };
  }

  onKey(event: KeyEvent): 'handled' | 'close' | 'pass' {
    if (this.busy) return event.type === 'key' && event.name === 'escape' ? 'pass' : 'handled';
    const options = this.visible();
    if (event.type === 'key' && event.name === 'enter') {
      const option = options[this.list.selected];
      if (!option || option.disabled) return 'handled';
      this.busy = true;
      this.error = null;
      this.spec
        .onSelect(option.value)
        .then(() => this.host.close(this))
        .catch((error: unknown) => {
          this.error = describeError(error);
        })
        .finally(() => {
          this.busy = false;
          this.host.render();
        });
      return 'handled';
    }
    if (this.list.key(event, options.length, 8)) return 'handled';
    if (this.filter.key(event)) {
      this.list.set(0, options.length);
      return 'handled';
    }
    return 'pass';
  }

  onDismiss(): void {
    this.controller.abort();
    this.spec.onDismiss?.();
  }
}

export function describeError(error: unknown): string {
  if (error && typeof error === 'object' && 'code' in error && 'message' in error) {
    return `${(error as { message: string }).message} (${(error as { code: string }).code})`;
  }
  return error instanceof Error ? error.message : String(error);
}

