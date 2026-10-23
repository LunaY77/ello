import type { KeyEvent } from '@/lib/input/keys';
import { padEnd, truncateEnd, width as visibleWidth } from '@/lib/text/ansi';
import type { Theme } from '@/lib/theme/tokens';

export interface PanelContext {
  theme: Theme;
  columns: number;
  rows: number;
  /** composer 当前的可见文本行数：面板的可见行数据此计算。 */
  composerRows: number;
  spinner: string;
  now: number;
}

export interface PanelRender {
  lines: string[];
  /** 过滤行或输入框中的光标（相对面板首行）。 */
  cursor?: { row: number; column: number };
}

/** dock 中的单层面板：行数有上限，打开时独占键盘。 */
export interface Panel {
  readonly id: string;
  render(ctx: PanelContext): PanelRender;
  /** `pass` 时由宿主处理 Esc（关闭）与 Ctrl+C。 */
  onKey(event: KeyEvent): 'handled' | 'close' | 'pass';
  /** 被 Esc 或另一个面板关闭（不是因为完成）。 */
  onDismiss?(): void;
}

/** 面板宿主：请求重绘、关闭当前面板。 */
export interface PanelHost {
  render(): void;
  close(panel: Panel): void;
}

/** 标题行：accent 标题加右侧 muted 的计数。 */
export function titleLine(
  theme: Theme,
  columns: number,
  title: string,
  counter = '',
): string {
  const right = counter ? theme.muted(counter) : '';
  const room = columns - visibleWidth(right) - (right ? 2 : 0);
  const left = theme.accent(truncateEnd(title, room));
  return right ? padEnd(left, columns - visibleWidth(right)) + right : left;
}

export function hintLine(theme: Theme, columns: number, hint: string): string {
  return theme.muted(truncateEnd(`  ${hint}`, columns));
}

/** 窗口化列表的选中项与可见窗口。 */
export class ListCursor {
  selected = 0;
  top = 0;

  move(delta: number, count: number): void {
    if (!count) return;
    this.selected = Math.max(0, Math.min(count - 1, this.selected + delta));
  }

  set(index: number, count: number): void {
    this.selected = Math.max(0, Math.min(Math.max(0, count - 1), index));
  }

  /** 按键：↑↓、PageUp/PageDown、Home/End；返回是否处理。 */
  key(event: KeyEvent, count: number, visible: number): boolean {
    if (event.type !== 'key') return false;
    switch (event.name) {
      case 'up':
        this.move(-1, count);
        return true;
      case 'down':
        this.move(1, count);
        return true;
      case 'pageup':
        this.move(-visible, count);
        return true;
      case 'pagedown':
        this.move(visible, count);
        return true;
      case 'home':
        this.set(0, count);
        return true;
      case 'end':
        this.set(count - 1, count);
        return true;
      default:
        return false;
    }
  }

  window(count: number, visible: number): [number, number] {
    this.selected = Math.max(
      0,
      Math.min(this.selected, Math.max(0, count - 1)),
    );
    if (this.selected < this.top) this.top = this.selected;
    if (this.selected >= this.top + visible)
      this.top = this.selected - visible + 1;
    this.top = Math.max(0, Math.min(this.top, Math.max(0, count - visible)));
    return [this.top, Math.min(count, this.top + visible)];
  }

  label(count: number, visible: number): string {
    if (!count) return '';
    const [start, end] = this.window(count, visible);
    return count > visible
      ? `${start + 1}-${end} of ${count}`
      : `${this.selected + 1}/${count}`;
  }
}

/** 一行列表项：选中项整行 selection 底色并以 accent `›` 标出。 */
export function listRow(
  theme: Theme,
  columns: number,
  selected: boolean,
  content: string,
): string {
  const marker = selected ? theme.accent('› ') : '  ';
  const line = padEnd(truncateEnd(marker + content, columns), columns);
  return selected ? theme.selected(line) : line;
}
