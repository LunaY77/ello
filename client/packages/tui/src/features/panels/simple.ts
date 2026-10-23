import type { ConfirmRequest, Message } from '@ello/client';

import { describeError } from './select';

import { LineInput } from '@/components/panel/line-input';
import {
  hintLine,
  ListCursor,
  titleLine,
  type Panel,
  type PanelContext,
  type PanelHost,
  type PanelRender,
} from '@/components/panel/panel';
import { messageText } from '@/features/commands';
import type { KeyEvent } from '@/lib/input/keys';
import { panelVisibleRows } from '@/lib/screen/layout';
import { truncateEnd } from '@/lib/text/ansi';

/** text 参数的界面：预填并全选；Enter 经 validate 后执行，校验失败显示原因并保持打开。 */
export class InputPanel implements Panel {
  readonly id = 'input';
  private readonly input: LineInput;
  private error: string | null = null;
  private busy = false;

  constructor(
    private readonly host: PanelHost,
    private readonly spec: {
      title: string;
      initial: string;
      validate?(value: string): true | Message;
      onSubmit(value: string): Promise<void>;
      onDismiss?(): void;
    },
  ) {
    this.input = new LineInput(spec.initial, true);
  }

  render(ctx: PanelContext): PanelRender {
    const { theme, columns } = ctx;
    const input = this.input.render(theme, columns);
    const lines = [titleLine(theme, columns, this.spec.title), input.line];
    if (this.error) lines.push(theme.error(`  ✗ ${this.error}`));
    lines.push(
      hintLine(
        theme,
        columns,
        this.busy ? `${ctx.spinner} working…` : 'enter confirm · esc cancel',
      ),
    );
    return { lines, cursor: { row: 1, column: input.column } };
  }

  onKey(event: KeyEvent): 'handled' | 'close' | 'pass' {
    if (this.busy) return 'handled';
    if (event.type === 'key' && event.name === 'enter') {
      const value = this.input.text;
      const valid = this.spec.validate ? this.spec.validate(value) : true;
      if (valid !== true) {
        this.error = messageText(valid);
        return 'handled';
      }
      this.busy = true;
      this.spec
        .onSubmit(value)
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
    if (this.input.key(event)) {
      this.error = null;
      return 'handled';
    }
    return 'pass';
  }

  onDismiss(): void {
    this.spec.onDismiss?.();
  }
}

/** host.confirm 的确认行：Enter 或 y 确认，其他任意键取消。 */
export class ConfirmPanel implements Panel {
  readonly id = 'confirm';

  constructor(
    private readonly host: PanelHost,
    private readonly request: ConfirmRequest,
    private readonly resolve: (confirmed: boolean) => void,
  ) {}

  render(ctx: PanelContext): PanelRender {
    const { theme, columns } = ctx;
    const title = messageText(this.request.title);
    return {
      lines: [
        (this.request.destructive ? theme.error : (s: string) => s)(
          theme.bold(truncateEnd(title, columns)),
        ),
        theme.muted(truncateEnd(messageText(this.request.body), columns)),
        hintLine(
          theme,
          columns,
          `enter to ${messageText(this.request.confirmLabel)} · esc to cancel`,
        ),
      ],
    };
  }

  onKey(event: KeyEvent): 'handled' | 'close' | 'pass' {
    const yes =
      (event.type === 'key' && event.name === 'enter') ||
      (event.type === 'text' && event.text.toLowerCase() === 'y');
    this.resolve(yes);
    this.host.close(this);
    return 'handled';
  }

  onDismiss(): void {
    this.resolve(false);
  }
}

export interface HelpGroup {
  title: string;
  rows: readonly [string, string][];
}

/** 帮助：快捷键与命令两组，可滚动；Esc 或 `?` 关闭。 */
export class HelpPanel implements Panel {
  readonly id = 'help';
  private readonly list = new ListCursor();

  constructor(private readonly groups: readonly HelpGroup[]) {}

  render(ctx: PanelContext): PanelRender {
    const { theme, columns } = ctx;
    const rows: string[] = [];
    const keyWidth =
      Math.max(
        ...this.groups.flatMap((group) =>
          group.rows.map(([key]) => key.length),
        ),
      ) + 2;
    for (const group of this.groups) {
      if (rows.length) rows.push('');
      rows.push(theme.bold(`  ${group.title}`));
      for (const [key, description] of group.rows)
        rows.push(
          truncateEnd(
            `  ${theme.accent(key.padEnd(keyWidth))}${theme.muted(description)}`,
            columns,
          ),
        );
    }
    const visible = panelVisibleRows(ctx.rows, 2, ctx.composerRows);
    const [start, end] = this.list.window(rows.length, visible);
    this.list.top = start;
    return {
      lines: [
        titleLine(
          theme,
          columns,
          'Help',
          rows.length > visible ? `${start + 1}-${end} of ${rows.length}` : '',
        ),
        ...rows.slice(start, end),
        hintLine(theme, columns, '↑↓ scroll · esc close'),
      ],
    };
  }

  onKey(event: KeyEvent): 'handled' | 'close' | 'pass' {
    if (event.type === 'text' && event.text === '?') return 'close';
    if (
      event.type === 'key' &&
      (event.name === 'up' ||
        event.name === 'down' ||
        event.name === 'pageup' ||
        event.name === 'pagedown')
    ) {
      // 滚动：把选中项放到窗口边缘
      const delta =
        event.name === 'up'
          ? -1
          : event.name === 'down'
            ? 1
            : event.name === 'pageup'
              ? -8
              : 8;
      this.list.top = Math.max(0, this.list.top + delta);
      this.list.selected = this.list.top;
      return 'handled';
    }
    return 'pass';
  }
}
