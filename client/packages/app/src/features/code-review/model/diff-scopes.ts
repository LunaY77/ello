import type { DiffFileEntry } from '@/lib/api';

/** Diff 面板的 5 维评审作用域（透传给 `GET /v1/worktrees/{wid}/git/diff?scope=...`）。 */
export type DiffScopeKind =
  'changes' | 'uncommitted' | 'latest_turn' | 'turn' | 'commits';

/** Diff 布局模式：堆叠统一视图或双栏并排视图。 */
export type DiffViewMode = 'stacked' | 'split';

/** 由 OpenAPI `DiffFileEntry.hunks` 扁平化后的可渲染 Diff 行。 */
export interface DisplayDiffLine {
  kind: 'hunk' | 'ctx' | 'add' | 'del';
  oldLine?: number;
  newLine?: number;
  text: string;
}

export interface SplitDiffRow {
  key: string;
  kind: 'hunk' | 'pair';
  hunkText?: string;
  left?: DisplayDiffLine;
  right?: DisplayDiffLine;
  lineNum: number;
}

/** 判断路径是否属于测试文件（供前端统计/覆盖模式过滤使用）。 */
export function isTestFile(filePath: string): boolean {
  return /(?:^|\/)(?:tests?|__tests__)\/|(?:^|\/)test_[^/]+\.py$|\.(?:test|spec)\.[jt]sx?$/i.test(
    filePath,
  );
}

/** 将 v2 `DiffFileEntry`（结构化 `hunks`）展平为统一行列表，供 Stacked 与 Split 视图消费。 */
export function flattenDiffFileLines(entry: DiffFileEntry): DisplayDiffLine[] {
  const out: DisplayDiffLine[] = [];
  for (const hunk of entry.hunks ?? []) {
    out.push({ kind: 'hunk', text: hunk.header });
    for (const line of hunk.lines ?? []) {
      out.push({
        kind: line.kind,
        oldLine: line.old_line ?? undefined,
        newLine: line.new_line ?? undefined,
        text: line.text,
      });
    }
  }
  return out;
}

/** 将统一 Diff 行序列配对为双栏 Split 视图行（对齐同一 Hunk 内的连续删除与新增行）。 */
export function pairSplitLines(
  lines: readonly DisplayDiffLine[],
  fileIdx: number,
): SplitDiffRow[] {
  const rows: SplitDiffRow[] = [];
  let idx = 0;

  while (idx < lines.length) {
    const current = lines[idx];
    if (!current) break;

    if (current.kind === 'hunk') {
      rows.push({
        key: `${fileIdx}:h:${idx}`,
        kind: 'hunk',
        hunkText: current.text,
        lineNum: 0,
      });
      idx += 1;
      continue;
    }

    if (current.kind === 'ctx') {
      rows.push({
        key: `${fileIdx}:${idx}`,
        kind: 'pair',
        left: current,
        right: current,
        lineNum: current.newLine ?? current.oldLine ?? 0,
      });
      idx += 1;
      continue;
    }

    const startIdx = idx;
    const dels: DisplayDiffLine[] = [];
    const adds: DisplayDiffLine[] = [];
    while (idx < lines.length) {
      const next = lines[idx];
      if (!next || next.kind === 'hunk' || next.kind === 'ctx') break;
      if (next.kind === 'del') dels.push(next);
      else adds.push(next);
      idx += 1;
    }
    const maxLen = Math.max(dels.length, adds.length);
    for (let offset = 0; offset < maxLen; offset += 1) {
      const left = dels[offset];
      const right = adds[offset];
      const lineNum = right?.newLine ?? left?.oldLine ?? 0;
      rows.push({
        key: `${fileIdx}:${startIdx + offset}`,
        kind: 'pair',
        left,
        right,
        lineNum,
      });
    }
  }

  return rows;
}
