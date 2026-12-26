import { parsePatchFiles, type FileDiffMetadata } from '@pierre/diffs';
import { diffWords } from 'diff';

import type { DiffHunk as ApiDiffHunk } from '@/lib/api';

/** 单行超过此长度时跳过词级 diff / 高亮，避免超长压缩行阻塞渲染。 */
export const MAX_DIFF_WORD_LENGTH = 1000;

/** 超过此渲染行数时自动启用 `@pierre/diffs` 虚拟化窗口。 */
export const LARGE_DIFF_VIRTUALIZE_THRESHOLD = 120;

/** 与 `session/model/diff.ts` 兼容的轻量 Unified Diff Hunk 结构。 */
export interface SimpleDiffHunk {
  old_start: number;
  old_lines: number;
  new_start: number;
  new_lines: number;
  lines: readonly string[];
  /** 可选：原始 `@@ ... @@` 头部（包含函数上下文提示）。 */
  header?: string;
}

export interface DiffTextSegment {
  text: string;
  changed: boolean;
}

export interface FallbackDiffLine {
  kind: 'context' | 'add' | 'del';
  oldNo: number | null;
  newNo: number | null;
  segments: readonly DiffTextSegment[];
}

export interface SplitDiffRow {
  left: FallbackDiffLine | null;
  right: FallbackDiffLine | null;
}

/** 规范化路径分隔符并剥离前导斜杠，生成合法的 Git `a/` / `b/` 头路径。 */
export function normalizePatchPath(path: string): string {
  const cleaned = path
    .replaceAll('\\', '/')
    .replace(/^\/+/, '')
    .replace(/[\r\n]/g, '');
  return cleaned || 'untitled';
}

/**
 * 计算文本的快速确定性 64-bit 内容指纹（双 32-bit 混合哈希，纯同步微秒级），
 * 用于 `@pierre/diffs` `cacheKeyPrefix` 与 ErrorBoundary `resetKey`，
 * 避免同路径、同长度、同增删行数的 Diff 碰撞导致视图卡死旧内容。
 */
export function hashDiffContent(input: string): string {
  let h1 = 0xdeadbeef ^ input.length;
  let h2 = 0x41c6ce57 ^ input.length;
  for (let i = 0; i < input.length; i += 1) {
    const ch = input.charCodeAt(i);
    h1 = Math.imul(h1 ^ ch, 2654435761);
    h2 = Math.imul(h2 ^ ch, 1597334677);
  }
  h1 =
    Math.imul(h1 ^ (h1 >>> 16), 2246822507) ^
    Math.imul(h2 ^ (h2 >>> 13), 3266489909);
  h2 =
    Math.imul(h2 ^ (h2 >>> 16), 2246822507) ^
    Math.imul(h1 ^ (h1 >>> 13), 3266489909);
  return `${(h2 >>> 0).toString(16).padStart(8, '0')}${(h1 >>> 0).toString(16).padStart(8, '0')}`;
}

/** 构造含全量内容指纹的 `@pierre/diffs` `cacheKeyPrefix`，确保任意 1 字符差异都生成独立键。 */
export function buildDiffCacheKeyPrefix(
  path: string,
  unifiedPatch: string,
  stats: { added: number; removed: number },
  contentHash: string = hashDiffContent(unifiedPatch),
): string {
  return `${path}:${unifiedPatch.length}:${stats.added}:${stats.removed}:${contentHash}`;
}

/** 统计 Hunk 正文实际的旧文件行数（上下文 + 删除）与新文件行数（上下文 + 新增），跳过 `\ No newline` 标记行。 */
export function countHunkBodyLines(lines: readonly string[]): {
  oldCount: number;
  newCount: number;
} {
  let oldCount = 0;
  let newCount = 0;
  for (const line of lines) {
    if (line.startsWith('\\')) continue;
    if (line.startsWith('+')) {
      newCount += 1;
    } else if (line.startsWith('-')) {
      oldCount += 1;
    } else {
      oldCount += 1;
      newCount += 1;
    }
  }
  return { oldCount, newCount };
}

/** 将后端 OpenAPI `DiffHunk[]` 转换为统一的 `SimpleDiffHunk[]`（以实际正文行校准计数）。 */
export function apiHunksToSimpleHunks(
  apiHunks: readonly ApiDiffHunk[] | null | undefined,
): SimpleDiffHunk[] {
  if (!apiHunks || apiHunks.length === 0) return [];
  return apiHunks.map((hunk) => {
    const rawLines = hunk.lines.map((line) => {
      const prefix =
        line.kind === 'add' ? '+' : line.kind === 'del' ? '-' : ' ';
      return `${prefix}${line.text}`;
    });
    const { oldCount, newCount } = countHunkBodyLines(rawLines);
    return {
      old_start: hunk.old_start,
      old_lines: rawLines.length > 0 ? oldCount : hunk.old_count,
      new_start: hunk.new_start,
      new_lines: rawLines.length > 0 ? newCount : hunk.new_count,
      lines: rawLines,
      header: hunk.header,
    };
  });
}

const HUNK_HEADER_SUFFIX_RE = /^@@ -\d+(?:,\d+)? \+\d+(?:,\d+)? @@(.*)$/;

/**
 * 构造计数严格校准的 `@@ -a,b +c,d @@` 头部（保留原始 `@@` 后的函数上下文后缀）：
 * 防止截断 Diff 或失真 Hunk 计数触发 `@pierre/diffs` `hunk line count mismatch` 静默降级。
 */
export function formatHunkHeader(hunk: SimpleDiffHunk): string {
  const { oldCount, newCount } =
    hunk.lines.length > 0
      ? countHunkBodyLines(hunk.lines)
      : { oldCount: hunk.old_lines, newCount: hunk.new_lines };
  const trimmedHeader = hunk.header?.trim();
  let suffix = '';
  if (trimmedHeader) {
    const match = HUNK_HEADER_SUFFIX_RE.exec(trimmedHeader);
    if (match?.[1]) {
      suffix = match[1];
    }
  }
  return `@@ -${hunk.old_start},${oldCount} +${hunk.new_start},${newCount} @@${suffix}`;
}

/**
 * 将 `SimpleDiffHunk[]` 序列化为标准 Git Unified Diff 字符串，
 * 供 `@pierre/diffs` 解析渲染与后端 Hunk 级暂存/取消暂存/丢弃使用。
 * 对纯新建文件（`old_start === 0 && oldCount === 0`）生成 `--- /dev/null`，
 * 对纯删除文件（`new_start === 0 && newCount === 0`）生成 `+++ /dev/null`。
 */
export function hunksToUnifiedPatch(
  path: string,
  hunks: readonly SimpleDiffHunk[],
  prevPath?: string | null,
): string {
  if (hunks.length === 0) return '';
  const newName = normalizePatchPath(path);
  const oldName = prevPath ? normalizePatchPath(prevPath) : newName;
  const calibrated = hunks.map((hunk) => ({
    hunk,
    counts:
      hunk.lines.length > 0
        ? countHunkBodyLines(hunk.lines)
        : { oldCount: hunk.old_lines, newCount: hunk.new_lines },
  }));
  const isNewFile =
    !prevPath &&
    calibrated.every(
      ({ hunk, counts }) => hunk.old_start === 0 && counts.oldCount === 0,
    );
  const isDeletedFile =
    !isNewFile &&
    calibrated.every(
      ({ hunk, counts }) => hunk.new_start === 0 && counts.newCount === 0,
    );
  const out: string[] = [
    `diff --git a/${oldName} b/${newName}`,
    isNewFile ? '--- /dev/null' : `--- a/${oldName}`,
    isDeletedFile ? '+++ /dev/null' : `+++ b/${newName}`,
  ];
  for (const { hunk } of calibrated) {
    out.push(formatHunkHeader(hunk));
    for (const line of hunk.lines) {
      if (
        line.startsWith('+') ||
        line.startsWith('-') ||
        line.startsWith(' ') ||
        line.startsWith('\\')
      ) {
        out.push(line);
      } else {
        out.push(` ${line}`);
      }
    }
  }
  return `${out.join('\n')}\n`;
}

/** 为单个 Hunk 生成独立可应用的 Git Unified Diff 补丁（供 `git/hunks/{stage,unstage,discard}`）。 */
export function singleHunkToPatch(
  path: string,
  hunk: SimpleDiffHunk,
  prevPath?: string | null,
): string {
  return hunksToUnifiedPatch(path, [hunk], prevPath);
}

const SIMPLE_HUNK_HEADER_RE = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/;

/**
 * 将原始 Unified Diff 补丁字符串解析为 `SimpleDiffHunk[]`：
 * - 通过剩余旧/新行计数状态机精准区分新文件头与正文内以 `-- ` / `++ ` 开头的真实增删代码行；
 * - 供仅传入 `patch` 字符串时的统计、行号宽度计算、计数校准与降级语义表格复用。
 */
export function parsePatchToSimpleHunks(patch: string): SimpleDiffHunk[] {
  if (!patch.trim()) return [];
  const rawLines = patch.split(/\r?\n/);
  const hunks: SimpleDiffHunk[] = [];
  let current: {
    old_start: number;
    old_lines: number;
    new_start: number;
    new_lines: number;
    oldRemaining: number;
    newRemaining: number;
    hasExplicitCounts: boolean;
    header?: string;
    lines: string[];
  } | null = null;

  const isSubsequentFileHeader = (index: number): boolean => {
    const line = rawLines[index] ?? '';
    if (line.startsWith('diff --git ') || line.startsWith('index ')) {
      return true;
    }
    const nextLine = rawLines[index + 1];
    const nextNextLine = rawLines[index + 2];
    const hunkExhausted =
      current !== null &&
      current.hasExplicitCounts &&
      current.oldRemaining <= 0 &&
      current.newRemaining <= 0;

    if (line.startsWith('--- ')) {
      if (hunkExhausted) return true;
      if (
        nextLine !== undefined &&
        nextLine.startsWith('+++ ') &&
        (nextNextLine === undefined || SIMPLE_HUNK_HEADER_RE.test(nextNextLine))
      ) {
        return true;
      }
    }
    if (line.startsWith('+++ ')) {
      if (hunkExhausted) return true;
      if (nextLine !== undefined && SIMPLE_HUNK_HEADER_RE.test(nextLine)) {
        return true;
      }
    }
    return false;
  };

  for (let i = 0; i < rawLines.length; i += 1) {
    const line = rawLines[i] ?? '';
    const match = SIMPLE_HUNK_HEADER_RE.exec(line);
    if (match) {
      if (current) hunks.push(current);
      const oldLines = match[2] !== undefined ? Number(match[2]) : 1;
      const newLines = match[4] !== undefined ? Number(match[4]) : 1;
      current = {
        old_start: Number(match[1] ?? 1),
        old_lines: oldLines,
        new_start: Number(match[3] ?? 1),
        new_lines: newLines,
        oldRemaining: oldLines,
        newRemaining: newLines,
        hasExplicitCounts: true,
        header: line,
        lines: [],
      };
      continue;
    }
    if (!current) {
      if (
        line.startsWith('diff --git ') ||
        line.startsWith('index ') ||
        line.startsWith('--- ') ||
        line.startsWith('+++ ')
      ) {
        continue;
      }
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
        if (line.startsWith('-')) {
          current.oldRemaining -= 1;
        } else if (line.startsWith('+')) {
          current.newRemaining -= 1;
        } else if (line.startsWith(' ')) {
          current.oldRemaining -= 1;
          current.newRemaining -= 1;
        }
      }
    }
  }
  if (current) hunks.push(current);

  return hunks.map((hunk) => {
    const { oldCount, newCount } = countHunkBodyLines(hunk.lines);
    return {
      old_start: hunk.old_start,
      old_lines: hunk.lines.length > 0 ? oldCount : hunk.old_lines,
      new_start: hunk.new_start,
      new_lines: hunk.lines.length > 0 ? newCount : hunk.new_lines,
      header: hunk.header,
      lines: hunk.lines,
    };
  });
}

/** 计算全部 Hunk 的总新增与删除行数。 */
export function computeDiffStats(hunks: readonly SimpleDiffHunk[]): {
  added: number;
  removed: number;
} {
  let added = 0;
  let removed = 0;
  for (const hunk of hunks) {
    for (const line of hunk.lines) {
      if (line.startsWith('+')) added += 1;
      else if (line.startsWith('-')) removed += 1;
    }
  }
  return { added, removed };
}

/** 计算全部 Hunk 中最大行号对应的等宽槽位宽度（最少 3 位）。 */
export function computeGutterCh(hunks: readonly SimpleDiffHunk[]): number {
  let maxLineNo = 0;
  for (const hunk of hunks) {
    const oldEnd = hunk.old_start + Math.max(0, hunk.old_lines - 1);
    const newEnd = hunk.new_start + Math.max(0, hunk.new_lines - 1);
    if (oldEnd > maxLineNo) maxLineNo = oldEnd;
    if (newEnd > maxLineNo) maxLineNo = newEnd;
  }
  return Math.max(3, String(maxLineNo).length);
}

/** 统计全部 Hunk 的总可见行数（含 hunk 头部），用于判断是否启用虚拟化。 */
export function countDiffRenderedLines(
  hunks: readonly SimpleDiffHunk[],
): number {
  let total = 0;
  for (const hunk of hunks) {
    total += 1 + hunk.lines.length;
  }
  return total;
}

/**
 * 安全解析 Unified Diff 文本为 `@pierre/diffs` 的 `FileDiffMetadata`：
 * 使用 `throwOnError: true` + `try/catch` 彻底避免非法/空补丁触发内部 `console.error`。
 */
export function safeParsePierreFileDiff(
  patch: string,
  cacheKey?: string,
): FileDiffMetadata | null {
  const trimmed = patch.trim();
  if (!trimmed) return null;
  try {
    const parsed = parsePatchFiles(
      patch,
      cacheKey
        ? { cacheKeyPrefix: cacheKey, throwOnError: true }
        : { throwOnError: true },
    );
    const firstFile = parsed[0]?.files[0];
    if (!firstFile || firstFile.hunks.length === 0) {
      return null;
    }
    return firstFile;
  } catch {
    return null;
  }
}

/**
 * 为降级表格视图构建单个 Hunk 的结构化行列表（含配对行词级差异高亮与超长行保护）。
 */
export function buildFallbackHunkLines(
  hunk: SimpleDiffHunk,
): FallbackDiffLine[] {
  const out: FallbackDiffLine[] = [];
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
        index += 1, cur = lines[index]
      ) {
        dels.push(cur.slice(1));
      }
      for (
        let cur = lines[index];
        cur?.startsWith('+');
        index += 1, cur = lines[index]
      ) {
        adds.push(cur.slice(1));
      }
      const paired = Math.min(dels.length, adds.length);
      const delSegments = dels.map((text): DiffTextSegment[] => [
        { text, changed: false },
      ]);
      const addSegments = adds.map((text): DiffTextSegment[] => [
        { text, changed: false },
      ]);
      for (let pair = 0; pair < paired; pair += 1) {
        const delText = dels[pair];
        const addText = adds[pair];
        if (delText === undefined || addText === undefined) continue;
        if (
          delText.length > MAX_DIFF_WORD_LENGTH ||
          addText.length > MAX_DIFF_WORD_LENGTH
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
          .map((part) => ({
            text: part.value,
            changed: part.added,
          }));
      }
      for (const segments of delSegments) {
        out.push({ kind: 'del', oldNo: oldNo++, newNo: null, segments });
      }
      for (const segments of addSegments) {
        out.push({ kind: 'add', oldNo: null, newNo: newNo++, segments });
      }
      continue;
    }
    const text = line.startsWith(' ') ? line.slice(1) : line;
    const isMarker = line.startsWith('\\');
    out.push({
      kind: 'context',
      oldNo: isMarker ? null : oldNo++,
      newNo: isMarker ? null : newNo++,
      segments: [{ text, changed: false }],
    });
    index += 1;
  }

  return out;
}

/** 将统一行序列配对为并排 Split 视图行（供无 Worker/jsdom 降级模式与单测复用）。 */
export function buildFallbackSplitRows(
  lines: readonly FallbackDiffLine[],
): SplitDiffRow[] {
  const rows: SplitDiffRow[] = [];
  let index = 0;
  while (index < lines.length) {
    const line = lines[index];
    if (!line) break;
    if (line.kind === 'context') {
      rows.push({ left: line, right: line });
      index += 1;
      continue;
    }
    const dels: FallbackDiffLine[] = [];
    const adds: FallbackDiffLine[] = [];
    while (index < lines.length && lines[index]?.kind === 'del') {
      const delLine = lines[index];
      if (delLine) dels.push(delLine);
      index += 1;
    }
    while (index < lines.length && lines[index]?.kind === 'add') {
      const addLine = lines[index];
      if (addLine) adds.push(addLine);
      index += 1;
    }
    const count = Math.max(dels.length, adds.length);
    for (let offset = 0; offset < count; offset += 1) {
      rows.push({
        left: dels[offset] ?? null,
        right: adds[offset] ?? null,
      });
    }
  }
  return rows;
}

/**
 * 解析 `@pierre/diffs` 渲染中实际存在 `<slot name="hunk-separator-...">` 的有效变更块索引：
 * - 仅返回 `collapsedBefore > 0` 的真实变更块索引（`collapsedBefore === 0` 的首块由顶部齐平 React 行头承载）；
 * - 严格截断在 `effectiveHunkCount` 内，跳过文件尾部未改动折叠槽（`hunkIndex >= effectiveHunkCount`）。
 */
export function resolveSlottedPierreHunkIndices(
  pierreHunks: readonly { collapsedBefore?: number }[],
  effectiveHunkCount: number,
): number[] {
  const limit = Math.min(pierreHunks.length, Math.max(0, effectiveHunkCount));
  const indices: number[] = [];
  for (let idx = 0; idx < limit; idx += 1) {
    if ((pierreHunks[idx]?.collapsedBefore ?? 0) > 0) {
      indices.push(idx);
    }
  }
  return indices;
}

/**
 * 注入 `@pierre/diffs` Shadow DOM `@layer unsafe` 的纯 Token 样式覆盖：
 * - 100% 绑定 Ello 语义 CSS 自定义属性（零硬编码色值字面量）；
 * - 严格同步 Light / Dark 双主题与 WCAG AA 对比度契约；
 * - 确保行号槽、增删整行底色、词级高亮与自定义 Hunk 行头分隔条与宿主界面视觉一致。
 */
export const ELLO_PIERRE_UNSAFE_CSS = [
  ':host {',
  '  --diffs-bg: var(--card);',
  '  --diffs-fg: var(--foreground);',
  '  --diffs-fg-number-override: var(--muted-foreground);',
  '  --diffs-addition-color-override: var(--diff-add-fg);',
  '  --diffs-deletion-color-override: var(--diff-del-fg);',
  '  --diffs-bg-addition-emphasis-override: var(--diff-add-word);',
  '  --diffs-bg-deletion-emphasis-override: var(--diff-del-word);',
  '  --diffs-bg-separator-override: var(--muted);',
  '  --diffs-bg-context-override: var(--card);',
  '  --diffs-bg-context-gutter-override: var(--card);',
  '  --diffs-font-family: var(--font-mono);',
  '  --diffs-header-font-family: var(--font-sans);',
  '  --diffs-font-size: 12px;',
  '  --diffs-line-height: 20px;',
  '  --diffs-gap-block: 4px;',
  '}',
  '[data-code] {',
  '  background-color: var(--card);',
  '}',
  '[data-gutter] {',
  '  background-color: var(--card);',
  '}',
  '[data-background] [data-line][data-line-type="change-addition"],',
  '[data-background] [data-no-newline][data-line-type="change-addition"] {',
  '  --diffs-computed-diff-line-bg: var(--diff-add-bg);',
  '}',
  '[data-background] [data-column-number][data-line-type="change-addition"],',
  '[data-background] [data-gutter-buffer][data-line-type="change-addition"] {',
  '  --diffs-computed-diff-line-bg: var(--diff-add-gutter);',
  '  color: var(--diff-add-fg);',
  '}',
  '[data-background] [data-line][data-line-type="change-deletion"],',
  '[data-background] [data-no-newline][data-line-type="change-deletion"] {',
  '  --diffs-computed-diff-line-bg: var(--diff-del-bg);',
  '}',
  '[data-background] [data-column-number][data-line-type="change-deletion"],',
  '[data-background] [data-gutter-buffer][data-line-type="change-deletion"] {',
  '  --diffs-computed-diff-line-bg: var(--diff-del-gutter);',
  '  color: var(--diff-del-fg);',
  '}',
  '[data-line-type="change-addition"] [data-diff-span],',
  '[data-line-type="change-addition"] [data-diff-span] span,',
  '[data-line-type="change-deletion"] [data-diff-span],',
  '[data-line-type="change-deletion"] [data-diff-span] span {',
  '  color: var(--foreground);',
  '}',
  '[data-separator="metadata"] [data-separator-wrapper],',
  '[data-separator="line-info"] [data-separator-content],',
  '[data-separator="line-info-basic"] [data-separator-content] {',
  '  background-color: var(--muted);',
  '  color: var(--muted-foreground);',
  '}',
  '[data-separator="custom"] {',
  '  position: relative;',
  '  height: 28px;',
  '  min-height: 28px;',
  '  box-sizing: border-box;',
  '  background-color: var(--muted);',
  '  color: var(--muted-foreground);',
  '  border-top: 1px solid var(--border);',
  '  border-bottom: 1px solid var(--border);',
  '}',
  '[data-separator="custom"][data-separator-last] {',
  '  display: none;',
  '}',
  '[data-gutter] [data-separator="custom"] {',
  '  z-index: 4;',
  '  overflow: visible;',
  '}',
  '[data-annotation-content] {',
  '  font-family: var(--font-sans);',
  '}',
].join('\n');
