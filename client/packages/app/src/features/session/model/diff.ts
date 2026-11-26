import { diffWords } from 'diff';

/** 超过该长度的单行跳过词级 diff，防止大单行阻塞主线程。 */
export const MAX_WORD_DIFF_LENGTH = 1000;

export interface Hunk {
  old_start: number;
  old_lines: number;
  new_start: number;
  new_lines: number;
  lines: readonly string[];
}

export interface Segment {
  text: string;
  changed: boolean;
}

export interface DiffLine {
  kind: 'context' | 'add' | 'del';
  oldNo: number | null;
  newNo: number | null;
  /** 不含前缀的行内容；配对行带词级高亮的分段。 */
  segments: readonly Segment[];
}

/** 一个 hunk 的显示行：双行号；相邻的删除行与新增行按顺序配对，配对行内做词级比较。 */
export function hunkLines(hunk: Hunk): DiffLine[] {
  const out: DiffLine[] = [];
  let oldNo = hunk.old_start;
  let newNo = hunk.new_start;
  let index = 0;
  const lines = hunk.lines;
  while (index < lines.length) {
    const line = lines[index];
    if (line === undefined) break;
    if (line.startsWith('-') || line.startsWith('+')) {
      const dels: string[] = [];
      const adds: string[] = [];
      for (
        let cur = lines[index];
        cur?.startsWith('-');
        index++, cur = lines[index]
      )
        dels.push(cur.slice(1));
      for (
        let cur = lines[index];
        cur?.startsWith('+');
        index++, cur = lines[index]
      )
        adds.push(cur.slice(1));
      const paired = Math.min(dels.length, adds.length);
      const delSegments = dels.map((text): Segment[] => [
        { text, changed: false },
      ]);
      const addSegments = adds.map((text): Segment[] => [
        { text, changed: false },
      ]);
      for (let pair = 0; pair < paired; pair++) {
        const delText = dels[pair];
        const addText = adds[pair];
        if (delText === undefined || addText === undefined) continue;
        if (
          delText.length > MAX_WORD_DIFF_LENGTH ||
          addText.length > MAX_WORD_DIFF_LENGTH
        ) {
          continue;
        }
        const words = diffWords(delText, addText);
        delSegments[pair] = words
          .filter((part) => !part.added)
          .map((part) => ({
            text: part.value,
            changed: part.removed,
          }));
        addSegments[pair] = words
          .filter((part) => !part.removed)
          .map((part) => ({ text: part.value, changed: part.added }));
      }
      for (const segments of delSegments)
        out.push({ kind: 'del', oldNo: oldNo++, newNo: null, segments });
      for (const segments of addSegments)
        out.push({ kind: 'add', oldNo: null, newNo: newNo++, segments });
      continue;
    }
    // 上下文行以空格开头；`\ No newline at end of file` 之类的标记行原样作为上下文显示。
    const text = line.startsWith(' ') ? line.slice(1) : line;
    const isMarker = line.startsWith('\\');
    out.push({
      kind: 'context',
      oldNo: isMarker ? null : oldNo++,
      newNo: isMarker ? null : newNo++,
      segments: [{ text, changed: false }],
    });
    index++;
  }
  return out;
}

/** 全部 hunk 的增删行数。 */
export function diffStats(hunks: readonly Hunk[]): {
  added: number;
  removed: number;
} {
  let added = 0;
  let removed = 0;
  for (const hunk of hunks) {
    for (const line of hunk.lines) {
      if (line.startsWith('+')) added++;
      else if (line.startsWith('-')) removed++;
    }
  }
  return { added, removed };
}
