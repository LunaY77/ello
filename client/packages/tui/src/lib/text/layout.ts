import stringWidth from 'string-width';

export interface VisualRow {
  logicalLine: number;
  startOffset: number;
  endOffset: number;
  displayWidth: number;
}

export interface TextLayout {
  rows: VisualRow[];
  cursorRow: number;
  cursorColumn: number;
}

const segmenter = new Intl.Segmenter(undefined, { granularity: 'grapheme' });

/**
 * 多行文本按 grapheme 折成视觉行：加入下一个 grapheme 会超宽时换行，宽字符不拆开；
 * 恰好占满一行且光标在行尾时为光标保留下一行。渲染、上下移动与行数计算都读它。
 */
export function layoutText(
  text: string,
  cursor: number,
  columns: number,
): TextLayout {
  const limit = Math.max(1, columns);
  const rows: VisualRow[] = [];
  let cursorRow = 0;
  let cursorColumn = 0;
  let offset = 0;
  text.split('\n').forEach((line, logicalLine) => {
    let start = offset;
    let used = 0;
    for (const { segment, index } of segmenter.segment(line)) {
      const w = stringWidth(segment);
      if (used + w > limit && used > 0) {
        rows.push({
          logicalLine,
          startOffset: start,
          endOffset: offset + index,
          displayWidth: used,
        });
        start = offset + index;
        used = 0;
      }
      if (offset + index === cursor) {
        cursorRow = rows.length;
        cursorColumn = used;
      }
      used += w;
    }
    const end = offset + line.length;
    if (cursor === end) {
      if (used >= limit) {
        rows.push({
          logicalLine,
          startOffset: start,
          endOffset: end,
          displayWidth: used,
        });
        start = end;
        used = 0;
      }
      cursorRow = rows.length;
      cursorColumn = used;
    }
    rows.push({
      logicalLine,
      startOffset: start,
      endOffset: end,
      displayWidth: used,
    });
    offset = end + 1;
  });
  return { rows, cursorRow, cursorColumn };
}

/** 视觉行中显示列 column 处（向左取整到 grapheme 边界）的偏移。 */
export function offsetAtColumn(
  text: string,
  row: VisualRow,
  column: number,
): number {
  let used = 0;
  for (const { segment, index } of segmenter.segment(
    text.slice(row.startOffset, row.endOffset),
  )) {
    const w = stringWidth(segment);
    if (used + w > column) return row.startOffset + index;
    used += w;
  }
  return row.endOffset;
}
