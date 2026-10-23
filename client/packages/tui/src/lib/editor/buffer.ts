import { layoutText, offsetAtColumn } from '@/lib/text/layout';

const segmenter = new Intl.Segmenter(undefined, { granularity: 'grapheme' });
const PASTE_CHARS = 800;
const PASTE_LINES = 10;
const PLACEHOLDER = /\[Pasted #(\d+) · [^\]\n]+\]/g;

/** composer 的多行文本、光标（UTF-16 偏移）与粘贴表；全部操作都返回新值。 */
export interface Buffer {
  readonly text: string;
  readonly cursor: number;
  /** 占位符序号 → 原文。 */
  readonly pastes: ReadonlyMap<number, string>;
  readonly nextPaste: number;
}

export const EMPTY: Buffer = {
  text: '',
  cursor: 0,
  pastes: new Map(),
  nextPaste: 1,
};

export function fromText(text: string): Buffer {
  return { ...EMPTY, text, cursor: text.length };
}

export function insert(buffer: Buffer, text: string): Buffer {
  const { text: current, cursor } = buffer;
  return {
    ...buffer,
    text: current.slice(0, cursor) + text + current.slice(cursor),
    cursor: cursor + text.length,
  };
}

/** 粘贴：换行统一为 `\n`；超过 800 个字符或 10 行时插入占位符，原文进粘贴表。 */
export function paste(buffer: Buffer, raw: string): Buffer {
  const text = raw.replace(/\r\n?/g, '\n');
  const lines = text.split('\n').length;
  if (text.length <= PASTE_CHARS && lines <= PASTE_LINES)
    return insert(buffer, text);
  const n = buffer.nextPaste;
  const size =
    lines > 1 ? `${lines} lines` : `${(text.length / 1000).toFixed(1)}k chars`;
  const pastes = new Map(buffer.pastes);
  pastes.set(n, text);
  return insert(
    { ...buffer, pastes, nextPaste: n + 1 },
    `[Pasted #${n} · ${size}]`,
  );
}

/** 提交用的文本：按序号展开占位符。 */
export function expand(buffer: Buffer): string {
  return buffer.text.replace(
    PLACEHOLDER,
    (match, n: string) => buffer.pastes.get(Number(n)) ?? match,
  );
}

/** 光标前后的原子单元边界：粘贴占位符整体，其余按 grapheme。 */
function previousBoundary(buffer: Buffer, offset: number): number {
  const placeholder = placeholderAt(buffer, offset, 'before');
  if (placeholder) return placeholder[0];
  let previous = 0;
  for (const { index } of segmenter.segment(buffer.text)) {
    if (index >= offset) break;
    previous = index;
  }
  return previous;
}

function nextBoundary(buffer: Buffer, offset: number): number {
  const placeholder = placeholderAt(buffer, offset, 'after');
  if (placeholder) return placeholder[1];
  for (const { index, segment } of segmenter.segment(buffer.text)) {
    if (index >= offset) return index + segment.length;
  }
  return buffer.text.length;
}

function placeholderAt(
  buffer: Buffer,
  offset: number,
  side: 'before' | 'after',
): [number, number] | null {
  for (const match of buffer.text.matchAll(PLACEHOLDER)) {
    if (!buffer.pastes.has(Number(match[1]))) continue;
    const start = match.index;
    const end = start + match[0].length;
    if (side === 'before' && end === offset) return [start, end];
    if (side === 'after' && start === offset) return [start, end];
    if (offset > start && offset < end) return [start, end];
  }
  return null;
}

export function left(buffer: Buffer): Buffer {
  return buffer.cursor === 0
    ? buffer
    : { ...buffer, cursor: previousBoundary(buffer, buffer.cursor) };
}

export function right(buffer: Buffer): Buffer {
  return buffer.cursor >= buffer.text.length
    ? buffer
    : { ...buffer, cursor: nextBoundary(buffer, buffer.cursor) };
}

export function backspace(buffer: Buffer): Buffer {
  if (buffer.cursor === 0) return buffer;
  const start = previousBoundary(buffer, buffer.cursor);
  return {
    ...buffer,
    text: buffer.text.slice(0, start) + buffer.text.slice(buffer.cursor),
    cursor: start,
  };
}

export function deleteForward(buffer: Buffer): Buffer {
  if (buffer.cursor >= buffer.text.length) return buffer;
  const end = nextBoundary(buffer, buffer.cursor);
  return {
    ...buffer,
    text: buffer.text.slice(0, buffer.cursor) + buffer.text.slice(end),
  };
}

function lineBounds(buffer: Buffer): [number, number] {
  const start = buffer.text.lastIndexOf('\n', buffer.cursor - 1) + 1;
  const end = buffer.text.indexOf('\n', buffer.cursor);
  return [start, end < 0 ? buffer.text.length : end];
}

export function lineStart(buffer: Buffer): Buffer {
  return { ...buffer, cursor: lineBounds(buffer)[0] };
}

export function lineEnd(buffer: Buffer): Buffer {
  return { ...buffer, cursor: lineBounds(buffer)[1] };
}

export function killToEnd(buffer: Buffer): Buffer {
  const [, end] = lineBounds(buffer);
  const cut = end === buffer.cursor && end < buffer.text.length ? end + 1 : end;
  return {
    ...buffer,
    text: buffer.text.slice(0, buffer.cursor) + buffer.text.slice(cut),
  };
}

export function killToStart(buffer: Buffer): Buffer {
  const [start] = lineBounds(buffer);
  const cut = start === buffer.cursor && start > 0 ? start - 1 : start;
  return {
    ...buffer,
    text: buffer.text.slice(0, cut) + buffer.text.slice(buffer.cursor),
    cursor: cut,
  };
}

/** 删除光标前一个词（连同其后的空白）。 */
export function deleteWord(buffer: Buffer): Buffer {
  const before = buffer.text.slice(0, buffer.cursor);
  const match = /(\S+\s*|\s+)$/.exec(before);
  if (!match) return buffer;
  const start = buffer.cursor - match[0].length;
  return {
    ...buffer,
    text: buffer.text.slice(0, start) + buffer.text.slice(buffer.cursor),
    cursor: start,
  };
}

/** 视觉行之间上下移动并保持显示列；已在第一行/最后一行时返回 null（交给输入历史）。 */
export function vertical(
  buffer: Buffer,
  columns: number,
  direction: -1 | 1,
): Buffer | null {
  const layout = layoutText(buffer.text, buffer.cursor, columns);
  const target = layout.cursorRow + direction;
  if (target < 0 || target >= layout.rows.length) return null;
  return {
    ...buffer,
    cursor: offsetAtColumn(
      buffer.text,
      layout.rows[target]!,
      layout.cursorColumn,
    ),
  };
}

export function isAtFirstRow(buffer: Buffer, columns: number): boolean {
  return layoutText(buffer.text, buffer.cursor, columns).cursorRow === 0;
}

export function isAtLastRow(buffer: Buffer, columns: number): boolean {
  const layout = layoutText(buffer.text, buffer.cursor, columns);
  return layout.cursorRow === layout.rows.length - 1;
}
