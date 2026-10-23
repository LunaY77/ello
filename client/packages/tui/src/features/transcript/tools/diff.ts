import type { BuiltinTools } from '@ello/protocol';
import { diffWordsWithSpace } from 'diff';

import { width as visibleWidth, wrapAnsi } from '@/lib/text/ansi';
import type { Theme } from '@/lib/theme/tokens';

export type DiffHunk = BuiltinTools['edit']['output']['patch'][number];

export const DIFF_MAX_LINES = 40;

interface Row {
  sign: ' ' | '-' | '+';
  old: number | null;
  new: number | null;
  text: string;
  /** 词级高亮后的内容；null 时整行着色。 */
  styled: string | null;
}

/** edit 与 write 的 patch：双行号 gutter、整行着色、等量配对行的词级反色，hunk 之间 `⋯`，最多 40 行。 */
export function renderDiff(
  hunks: readonly DiffHunk[],
  columns: number,
  theme: Theme,
  maxLines = DIFF_MAX_LINES,
): string[] {
  const blocks = hunks.map((hunk) => rowsOf(hunk, theme));
  const digits = Math.max(
    1,
    ...blocks
      .flat()
      .map((row) =>
        Math.max(String(row.old ?? '').length, String(row.new ?? '').length),
      ),
  );
  const out: string[] = [];
  blocks.forEach((rows, index) => {
    if (index > 0) out.push('  ' + theme.muted('⋯'));
    for (const row of rows) {
      const gutter = `${pad(row.old, digits)} ${pad(row.new, digits)} ${row.sign} `;
      const paint =
        row.sign === '+'
          ? theme.diffAdded
          : row.sign === '-'
            ? theme.diffRemoved
            : theme.diffContext;
      const content = row.styled ?? paint(row.text);
      const room = Math.max(1, columns - 2 - visibleWidth(gutter));
      wrapAnsi(content, room).forEach((line, i) => {
        out.push(
          '  ' +
            (i === 0 ? theme.muted(gutter) : ' '.repeat(visibleWidth(gutter))) +
            line,
        );
      });
    }
  });
  const total = out.length;
  if (total <= maxLines) return out;
  return [
    ...out.slice(0, maxLines),
    '  ' + theme.muted(`… +${total - maxLines} lines`),
  ];
}

function pad(value: number | null, digits: number): string {
  return (value === null ? '' : String(value)).padStart(digits);
}

function rowsOf(hunk: DiffHunk, theme: Theme): Row[] {
  const rows: Row[] = [];
  let oldLine = hunk.old_start;
  let newLine = hunk.new_start;
  for (const raw of hunk.lines) {
    const sign = (
      raw[0] === '+' || raw[0] === '-' ? raw[0] : ' '
    ) as Row['sign'];
    const text = raw.slice(1).replace(/\t/g, '    ');
    if (sign === '-')
      rows.push({ sign, old: oldLine++, new: null, text, styled: null });
    else if (sign === '+')
      rows.push({ sign, old: null, new: newLine++, text, styled: null });
    else
      rows.push({ sign, old: oldLine++, new: newLine++, text, styled: null });
  }
  // 连续的删除行与紧随其后的等量新增行逐行配对，做词级高亮。
  for (let i = 0; i < rows.length;) {
    if (rows[i]!.sign !== '-') {
      i += 1;
      continue;
    }
    let removedEnd = i;
    while (removedEnd < rows.length && rows[removedEnd]!.sign === '-')
      removedEnd += 1;
    let addedEnd = removedEnd;
    while (addedEnd < rows.length && rows[addedEnd]!.sign === '+')
      addedEnd += 1;
    const count = removedEnd - i;
    if (count > 0 && addedEnd - removedEnd === count) {
      for (let k = 0; k < count; k++)
        highlightPair(rows[i + k]!, rows[removedEnd + k]!, theme);
    }
    i = addedEnd;
  }
  return rows;
}

function highlightPair(removed: Row, added: Row, theme: Theme): void {
  const changes = diffWordsWithSpace(removed.text, added.text);
  let before = '';
  let after = '';
  const first = { removed: true, added: true };
  for (const change of changes) {
    if (change.added) {
      after += mark(change.value, first.added, theme.diffAdded, theme);
      first.added = false;
    } else if (change.removed) {
      before += mark(change.value, first.removed, theme.diffRemoved, theme);
      first.removed = false;
    } else {
      before += theme.diffRemoved(change.value);
      after += theme.diffAdded(change.value);
    }
  }
  removed.styled = before;
  added.styled = after;
}

/** 改动的词反色；首个改动片段的前导空白不反色，缩进不被高亮。 */
function mark(
  value: string,
  first: boolean,
  paint: (s: string) => string,
  theme: Theme,
): string {
  if (!first) return paint(theme.inverse(value));
  const lead = /^\s*/.exec(value)![0];
  return (
    paint(lead) +
    (value.length > lead.length
      ? paint(theme.inverse(value.slice(lead.length)))
      : '')
  );
}
