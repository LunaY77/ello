import type { SearchMatchItem } from '@/lib/api';

/** 全文检索（`GET /v1/worktrees/{wid}/search`）匹配选项。 */
export interface RgSearchOptions {
  caseSensitive: boolean;
  wholeWord: boolean;
}

/** 单条代码行匹配结果。 */
export interface RgMatch {
  file: string;
  line: number;
  column: number;
  matchStart: number;
  matchEnd: number;
  lineText: string;
}

/** 按文件分组的检索结果。 */
export interface RgFileGroup {
  file: string;
  matches: RgMatch[];
}

/** 将后端 `GET /v1/worktrees/{wid}/search` 返回的扁平匹配列表按文件分组。 */
export function groupSearchMatches(
  items: readonly SearchMatchItem[],
): RgFileGroup[] {
  const byFile = new Map<string, RgMatch[]>();
  for (const item of items) {
    const lineText = item.line_text ?? '';
    const sub = item.submatches?.[0];
    const matchStart = sub?.start ?? 0;
    const matchEnd = sub?.end ?? Math.min(lineText.length, matchStart);
    const match: RgMatch = {
      file: item.path,
      line: item.line_number ?? 1,
      column: matchStart + 1,
      matchStart,
      matchEnd,
      lineText,
    };
    const list = byFile.get(item.path);
    if (list) list.push(match);
    else byFile.set(item.path, [match]);
  }
  return Array.from(byFile.entries()).map(([file, matches]) => ({
    file,
    matches,
  }));
}
