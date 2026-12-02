import type { WorkspaceFile } from '@/lib/api';

/** 全文检索（rg 契约）匹配选项。 */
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

const MAX_MATCHES_PER_FILE = 40;
const MAX_TOTAL_MATCHES = 200;

function escapeRegex(raw: string): string {
  return raw.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

/** 在工作区文件中执行与 ripgrep 语义一致的全文检索，支持区分大小写与全词匹配。 */
export function searchWorkspaceContents(
  files: Record<string, WorkspaceFile>,
  query: string,
  options: RgSearchOptions,
): RgFileGroup[] {
  const trimmed = query.trim();
  if (!trimmed) return [];

  const escaped = escapeRegex(trimmed);
  const pattern = options.wholeWord ? `\\b${escaped}\\b` : escaped;
  const regex = new RegExp(pattern, options.caseSensitive ? 'g' : 'gi');

  const groups: RgFileGroup[] = [];
  let totalHits = 0;

  for (const filePath of Object.keys(files).sort()) {
    if (totalHits >= MAX_TOTAL_MATCHES) break;
    const file = files[filePath];
    if (!file) continue;

    const lines = file.source.split('\n');
    const matches: RgMatch[] = [];

    for (let idx = 0; idx < lines.length; idx += 1) {
      if (
        matches.length >= MAX_MATCHES_PER_FILE ||
        totalHits >= MAX_TOTAL_MATCHES
      ) {
        break;
      }
      const lineText = lines[idx] ?? '';
      regex.lastIndex = 0;
      const found = regex.exec(lineText);
      if (found) {
        matches.push({
          file: filePath,
          line: idx + 1,
          column: found.index + 1,
          matchStart: found.index,
          matchEnd: found.index + found[0].length,
          lineText,
        });
        totalHits += 1;
      }
    }

    if (matches.length > 0) {
      groups.push({ file: filePath, matches });
    }
  }

  return groups;
}
