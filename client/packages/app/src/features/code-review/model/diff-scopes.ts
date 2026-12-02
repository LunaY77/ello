import type { WorkspaceDiffFile, WorkspaceDiffLine } from '@/lib/api';

/** Diff 面板的 5 维评审作用域。 */
export type DiffScopeKind =
  'changes' | 'uncommitted' | 'latest_turn' | 'turn' | 'commits';

/** Diff 布局模式：堆叠统一视图或双栏并排视图。 */
export type DiffViewMode = 'stacked' | 'split';

export interface DiffTurnOption {
  id: string;
  label: string;
  summary: string;
}

export interface DiffCommitOption {
  sha: string;
  message: string;
  author: string;
}

export interface SplitDiffRow {
  key: string;
  kind: 'hunk' | 'pair';
  hunkText?: string;
  left?: WorkspaceDiffLine;
  right?: WorkspaceDiffLine;
  lineNum: number;
}

export const DIFF_TURNS: readonly DiffTurnOption[] = [
  { id: 'turn-3', label: 'Turn 3', summary: 'Filter tools in resolve()' },
  {
    id: 'turn-2',
    label: 'Turn 2',
    summary: 'Add permission unit tests',
  },
  { id: 'turn-1', label: 'Turn 1', summary: 'Introduce PermissionMode enum' },
];

export const DIFF_COMMITS: readonly DiffCommitOption[] = [
  {
    sha: 'a91e4c2',
    message: 'feat(agents): enforce explicit tool allowlist in resolve',
    author: 'dev-lead',
  },
  {
    sha: '7f30d1b',
    message: 'test(agents): cover ASK vs DEFAULT approval gates',
    author: 'dev-lead',
  },
];

const TEST_FILE_DIFF: WorkspaceDiffFile = {
  file: 'python/tests/test_permissions.py',
  added: 5,
  deleted: 1,
  lines: [
    {
      kind: 'hunk',
      text: '@@ -12,5 +12,9 @@ def test_ask_mode_blocks_write():',
    },
    {
      kind: 'ctx',
      oldLine: 12,
      newLine: 12,
      text: '    policy = Permission.for_mode(PermissionMode.ASK)',
    },
    {
      kind: 'del',
      oldLine: 13,
      text: '    assert policy.allows("edit") is True',
    },
    {
      kind: 'add',
      newLine: 13,
      text: '    assert policy.allows("edit") is False',
    },
    {
      kind: 'add',
      newLine: 14,
      text: '    assert policy.allows("read") is True',
    },
    {
      kind: 'add',
      newLine: 15,
      text: '    assert policy.requires_approval("terminal") is True',
    },
  ],
};

/** 判断路径是否属于测试文件（供 Hide test files 过滤使用）。 */
export function isTestFile(filePath: string): boolean {
  return /(?:^|\/)(?:tests?|__tests__)\/|(?:^|\/)test_[^/]+\.py$|\.(?:test|spec)\.[jt]sx?$/i.test(
    filePath,
  );
}

/** 按当前 5 维作用域解析对应的 Diff 文件集合。 */
export function resolveScopedDiffs(
  scope: DiffScopeKind,
  baseDiffs: readonly WorkspaceDiffFile[],
  selectedTurnId: string,
  selectedCommitSha: string,
): WorkspaceDiffFile[] {
  if (baseDiffs.length === 0) return [];
  switch (scope) {
    case 'changes':
      return [...baseDiffs];
    case 'uncommitted':
      return [baseDiffs[0], TEST_FILE_DIFF].filter(
        (item): item is WorkspaceDiffFile => item !== undefined,
      );
    case 'latest_turn':
      return baseDiffs.slice(0, 1);
    case 'turn':
      if (selectedTurnId === 'turn-2') {
        return [TEST_FILE_DIFF, ...baseDiffs.slice(1)];
      }
      if (selectedTurnId === 'turn-1') {
        return baseDiffs.slice(1);
      }
      return baseDiffs.slice(0, 1);
    case 'commits':
      if (selectedCommitSha === '7f30d1b') {
        return [TEST_FILE_DIFF];
      }
      return [...baseDiffs, TEST_FILE_DIFF];
  }
}

/** 将统一 Diff 行序列配对为双栏 Split 视图行（对齐同一 Hunk 内的连续删除与新增行）。 */
export function pairSplitLines(
  lines: readonly WorkspaceDiffLine[],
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

    // Collect contiguous del/add block and pair side-by-side
    const startIdx = idx;
    const dels: WorkspaceDiffLine[] = [];
    const adds: WorkspaceDiffLine[] = [];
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
