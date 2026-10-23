/* eslint-disable no-control-regex -- 解析终端转义序列需要匹配 ESC、BEL 等控制字符 */
import stringWidth from 'string-width';

/** 显示宽度：去掉 ANSI 序列后按 string-width 计算（与 Ink 一致）。 */
export function width(text: string): number {
  return stringWidth(text);
}

const ANSI = /\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)/y;
const segmenter = new Intl.Segmenter(undefined, { granularity: 'grapheme' });

type Piece = { ansi: string } | { text: string; width: number };

/** 拆成 ANSI 序列与 grapheme。 */
function pieces(line: string): Piece[] {
  const out: Piece[] = [];
  let index = 0;
  let plain = '';
  const flush = () => {
    if (!plain) return;
    for (const { segment } of segmenter.segment(plain))
      out.push({ text: segment, width: stringWidth(segment) });
    plain = '';
  };
  while (index < line.length) {
    if (line.charCodeAt(index) === 0x1b) {
      ANSI.lastIndex = index;
      const match = ANSI.exec(line);
      if (match) {
        flush();
        out.push({ ansi: match[0] });
        index += match[0].length;
        continue;
      }
    }
    plain += line[index];
    index += 1;
  }
  flush();
  return out;
}

/** 当前生效的 SGR：自上一次全部复位以来的全部 SGR 序列，按顺序重放即可恢复状态。 */
class SgrState {
  private codes: string[] = [];

  feed(ansi: string): void {
    if (!ansi.endsWith('m') || !ansi.startsWith('\x1b[')) return;
    const body = ansi.slice(2, -1);
    if (body === '' || body === '0') this.codes = [];
    else this.codes.push(ansi);
  }

  get open(): string {
    return this.codes.join('');
  }

  get active(): boolean {
    return this.codes.length > 0;
  }
}

const RESET = '\x1b[0m';

/**
 * 按显示宽度折行，样式跨行延续：每行末尾复位、下一行开头重放生效的样式。
 * 在空白处断行，超长的词按 grapheme 拆开；行内已有的换行符视为硬换行。
 */
export function wrapAnsi(text: string, columns: number): string[] {
  const limit = Math.max(1, columns);
  const out: string[] = [];
  const state = new SgrState();
  for (const line of text.split('\n')) {
    let current = state.open;
    let currentWidth = 0;
    let word: Piece[] = [];
    let wordWidth = 0;
    let spaces: Piece[] = [];
    let spacesWidth = 0;
    const breakLine = () => {
      out.push(current + (state.active ? RESET : ''));
      current = state.open;
      currentWidth = 0;
    };
    const emit = (piece: Piece) => {
      if ('ansi' in piece) {
        state.feed(piece.ansi);
        current += piece.ansi;
      } else {
        current += piece.text;
        currentWidth += piece.width;
      }
    };
    const placeWord = () => {
      if (!word.length && !spaces.length) return;
      if (currentWidth > 0 && currentWidth + spacesWidth + wordWidth > limit) {
        // 换行处的空白丢弃，其中的样式序列保留
        for (const piece of spaces) if ('ansi' in piece) emit(piece);
        breakLine();
      } else {
        for (const piece of spaces) emit(piece);
      }
      for (const piece of word) {
        if (
          !('ansi' in piece) &&
          currentWidth + piece.width > limit &&
          currentWidth > 0
        )
          breakLine();
        emit(piece);
      }
      word = [];
      wordWidth = 0;
      spaces = [];
      spacesWidth = 0;
    };
    for (const piece of pieces(line)) {
      if ('ansi' in piece) {
        (word.length || !spaces.length ? word : spaces).push(piece);
      } else if (piece.text === ' ' || piece.text === '\t') {
        if (word.length) placeWord();
        spaces.push(piece);
        spacesWidth += piece.width;
      } else {
        word.push(piece);
        wordWidth += piece.width;
      }
    }
    placeWord();
    out.push(current + (state.active ? RESET : ''));
  }
  return out;
}

/** 按显示宽度截断末尾，超出时以 `…` 结尾；保留 ANSI 序列。 */
export function truncateEnd(text: string, columns: number): string {
  if (width(text) <= columns) return text;
  if (columns <= 0) return '';
  let out = '';
  let used = 0;
  let styled = false;
  for (const piece of pieces(text)) {
    if ('ansi' in piece) {
      out += piece.ansi;
      styled = true;
      continue;
    }
    if (used + piece.width > columns - 1) break;
    out += piece.text;
    used += piece.width;
  }
  return out + '…' + (styled ? RESET : '');
}

/** 纯文本的中间截断：`src/…/very_long.py`；末尾保留得比开头多，文件名通常在末尾。 */
export function truncateMiddle(text: string, columns: number): string {
  if (width(text) <= columns) return text;
  if (columns <= 1) return columns === 1 ? '…' : '';
  const graphemes = [...segmenter.segment(text)].map((s) => s.segment);
  let head = '';
  let tail = '';
  let left = 0;
  let right = graphemes.length - 1;
  let budget = columns - 1;
  let turn = 0;
  while (budget > 0 && left <= right) {
    const takeTail = turn % 3 !== 2; // 末尾多保留一些：文件名在末尾
    const segment = takeTail ? graphemes[right]! : graphemes[left]!;
    const w = stringWidth(segment);
    if (w > budget) break;
    if (takeTail) {
      tail = segment + tail;
      right -= 1;
    } else {
      head += segment;
      left += 1;
    }
    budget -= w;
    turn += 1;
  }
  return `${head}…${tail}`;
}

/** 右侧补空格到给定显示宽度。 */
export function padEnd(text: string, columns: number): string {
  return text + ' '.repeat(Math.max(0, columns - width(text)));
}

/** 去掉 ANSI 序列。 */
export function stripAnsi(text: string): string {
  return pieces(text)
    .map((piece) => ('ansi' in piece ? '' : piece.text))
    .join('');
}

export function graphemes(text: string): string[] {
  return [...segmenter.segment(text)].map((s) => s.segment);
}
