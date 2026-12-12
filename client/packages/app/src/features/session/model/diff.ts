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

const HUNK_HEADER_RE = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/;

/**
 * 将后端 `RunEndedData.changed_files[].patch` 落盘的 unified diff 文本解析为结构化 `Hunk[]`，
 * 供 `ChangedFilesCard` 原地展开并复用 `<DiffView />` 渲染整行红/绿对比视图。
 *
 * 兼容同一文件在单轮内多次编辑拼接而成的多段 unified diff（含重复的 `diff --git` /
 * `index` / `--- ` / `+++ ` 文件头），通过追踪每个 hunk 的剩余旧/新行计数精准区分
 * 新段文件头与 hunk 内部以 `--` 开头的真实删除代码行，避免渲染出假红绿文件头。
 */
export function parseUnifiedDiffPatch(patch: string): Hunk[] {
  const rawLines = patch.split(/\r?\n/);
  const hunks: Hunk[] = [];
  let current: {
    old_start: number;
    old_lines: number;
    new_start: number;
    new_lines: number;
    oldRemaining: number;
    newRemaining: number;
    hasExplicitCounts: boolean;
    lines: string[];
  } | null = null;

  const isDiffMetaHeader = (line: string): boolean =>
    line.startsWith('diff --git ') || line.startsWith('index ');

  const isSubsequentFileHeader = (index: number): boolean => {
    const line = rawLines[index] ?? '';
    if (isDiffMetaHeader(line)) return true;
    const nextLine = rawLines[index + 1];
    const nextNextLine = rawLines[index + 2];
    const hunkExhausted =
      current !== null &&
      current.hasExplicitCounts &&
      current.oldRemaining <= 0 &&
      current.newRemaining <= 0;

    if (line.startsWith('--- ')) {
      if (hunkExhausted) return true;
      // 即使上一段无显式计数，紧跟 `+++ ` 且其后为 `@@ ` 亦明确为新段文件头
      if (
        nextLine !== undefined &&
        nextLine.startsWith('+++ ') &&
        (nextNextLine === undefined || HUNK_HEADER_RE.test(nextNextLine))
      ) {
        return true;
      }
    }
    if (line.startsWith('+++ ')) {
      if (hunkExhausted) return true;
      if (nextLine !== undefined && HUNK_HEADER_RE.test(nextLine)) {
        return true;
      }
    }
    return false;
  };

  for (let i = 0; i < rawLines.length; i += 1) {
    const line = rawLines[i] ?? '';
    const match = HUNK_HEADER_RE.exec(line);
    if (match) {
      if (current) hunks.push(current);
      const oldStart = Number(match[1] ?? 1);
      const oldLines = match[2] !== undefined ? Number(match[2]) : 1;
      const newStart = Number(match[3] ?? 1);
      const newLines = match[4] !== undefined ? Number(match[4]) : 1;
      current = {
        old_start: oldStart,
        old_lines: oldLines,
        new_start: newStart,
        new_lines: newLines,
        oldRemaining: oldLines,
        newRemaining: newLines,
        hasExplicitCounts: true,
        lines: [],
      };
      continue;
    }
    if (!current) {
      if (
        line.startsWith('--- ') ||
        line.startsWith('+++ ') ||
        isDiffMetaHeader(line)
      ) {
        continue;
      }
      // 无 @@ 头的简版 +/- 补丁兜底归入单个 hunk
      if (
        line.startsWith('+') ||
        line.startsWith('-') ||
        line.startsWith(' ')
      ) {
        current = {
          old_start: 1,
          old_lines: 0,
          new_start: 1,
          new_lines: 0,
          oldRemaining: 0,
          newRemaining: 0,
          hasExplicitCounts: false,
          lines: [line],
        };
      }
      continue;
    }
    if (isSubsequentFileHeader(i)) {
      hunks.push(current);
      current = null;
      continue;
    }
    if (
      line.startsWith('+') ||
      line.startsWith('-') ||
      line.startsWith(' ') ||
      line.startsWith('\\')
    ) {
      current.lines.push(line);
      if (current.hasExplicitCounts) {
        if (line.startsWith(' ')) {
          current.oldRemaining -= 1;
          current.newRemaining -= 1;
        } else if (line.startsWith('-')) {
          current.oldRemaining -= 1;
        } else if (line.startsWith('+')) {
          current.newRemaining -= 1;
        }
      }
    }
  }
  if (current) hunks.push(current);

  return hunks.map((hunk) => {
    const oldCount = hunk.lines.filter(
      (l) => l.startsWith('-') || l.startsWith(' '),
    ).length;
    const newCount = hunk.lines.filter(
      (l) => l.startsWith('+') || l.startsWith(' '),
    ).length;
    return {
      old_start: hunk.old_start,
      old_lines: hunk.old_lines || oldCount,
      new_start: hunk.new_start,
      new_lines: hunk.new_lines || newCount,
      lines: hunk.lines,
    };
  });
}
