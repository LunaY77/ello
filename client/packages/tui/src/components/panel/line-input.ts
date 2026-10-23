import * as buffer from '@/lib/editor/buffer';
import type { KeyEvent } from '@/lib/input/keys';
import { truncateEnd, width as visibleWidth } from '@/lib/text/ansi';
import type { Theme } from '@/lib/theme/tokens';

/** 面板中的单行输入（过滤行、输入框）：复用 composer 的缓冲区。 */
export class LineInput {
  value: buffer.Buffer;
  /** 预填后全选：第一次输入替换全部。 */
  private selectedAll: boolean;

  constructor(initial = '', selectAll = false) {
    this.value = buffer.fromText(initial);
    this.selectedAll = selectAll && initial.length > 0;
  }

  get text(): string {
    return this.value.text;
  }

  /** 处理编辑按键；返回是否处理。 */
  key(event: KeyEvent): boolean {
    if (event.type === 'text') {
      const text = event.text.replace(/[\r\n]+/g, ' ');
      this.value = buffer.insert(
        this.selectedAll ? buffer.EMPTY : this.value,
        text,
      );
      this.selectedAll = false;
      return true;
    }
    const before = this.value;
    switch (event.name) {
      case 'backspace':
        this.value = this.selectedAll
          ? buffer.EMPTY
          : event.meta
            ? buffer.deleteWord(before)
            : buffer.backspace(before);
        break;
      case 'delete':
        this.value = this.selectedAll
          ? buffer.EMPTY
          : buffer.deleteForward(before);
        break;
      case 'left':
        this.value = buffer.left(before);
        break;
      case 'right':
        this.value = buffer.right(before);
        break;
      case 'ctrl-a':
      case 'home':
        this.value = buffer.lineStart(before);
        break;
      case 'ctrl-e':
      case 'end':
        this.value = buffer.lineEnd(before);
        break;
      case 'ctrl-u':
        this.value = buffer.killToStart(before);
        break;
      case 'ctrl-k':
        this.value = buffer.killToEnd(before);
        break;
      case 'ctrl-w':
        this.value = buffer.deleteWord(before);
        break;
      default:
        return false;
    }
    this.selectedAll = false;
    return true;
  }

  /** prompt 缺省为 accent `›`；过滤行用 muted `/`，与列表的选中标记区分。 */
  render(
    theme: Theme,
    columns: number,
    placeholder = '',
    prompt = `${theme.accent('›')} `,
  ): { line: string; column: number } {
    const room = Math.max(1, columns - 2);
    if (!this.value.text)
      return {
        line: prompt + theme.muted(truncateEnd(placeholder, room)),
        column: 2,
      };
    const before = this.value.text.slice(0, this.value.cursor);
    const shown = this.selectedAll
      ? theme.inverse(this.value.text)
      : this.value.text;
    return {
      line: prompt + truncateEnd(shown, room),
      column: 2 + Math.min(room, visibleWidth(before)),
    };
  }
}
