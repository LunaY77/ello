import { memo, useMemo } from 'react';

import { diffStats, hunkLines, type Hunk } from '../../model/diff';

import { cn } from '@/utils/cn';

/** diff 数据直接来自工具 metadata 的 DiffHunk 列表；App 不重新计算。 */
export const DiffView = memo(function DiffView({
  path,
  hunks,
}: {
  path: string;
  hunks: readonly Hunk[];
}) {
  const stats = useMemo(() => diffStats(hunks), [hunks]);
  const parsedHunks = useMemo(
    () => hunks.map((hunk) => ({ hunk, lines: hunkLines(hunk) })),
    [hunks],
  );
  const gutterCh = useMemo(() => {
    let maxLineNo = 0;
    for (const { lines } of parsedHunks) {
      for (const line of lines) {
        if (line.oldNo !== null && line.oldNo > maxLineNo) {
          maxLineNo = line.oldNo;
        }
        if (line.newNo !== null && line.newNo > maxLineNo) {
          maxLineNo = line.newNo;
        }
      }
    }
    return Math.max(3, String(maxLineNo).length);
  }, [parsedHunks]);
  const gutterStyle = useMemo(
    () => ({ width: `${gutterCh + 1}ch`, minWidth: `${gutterCh + 1}ch` }),
    [gutterCh],
  );
  return (
    <div
      data-testid="diff-view"
      data-gutter-ch={gutterCh}
      className="overflow-hidden rounded-md border border-border"
    >
      <div className="flex items-center gap-2 bg-muted px-2 py-1 font-mono text-xs">
        <span className="min-w-0 flex-1 truncate select-all">{path}</span>
        <DiffStats added={stats.added} removed={stats.removed} />
      </div>
      <div
        tabIndex={0}
        className="max-h-[calc(320rem/14)] overflow-auto bg-card focus-visible:outline-2 focus-visible:outline-ring"
      >
        <table className="w-full border-collapse font-mono text-xs leading-[1.6]">
          {parsedHunks.map(({ hunk, lines }, hunkIndex) => (
            <tbody key={hunkIndex}>
              <tr>
                <td
                  colSpan={3}
                  className="px-2 py-0.5 text-muted-foreground select-none"
                >
                  @@ -{hunk.old_start},{hunk.old_lines} +{hunk.new_start},
                  {hunk.new_lines} @@
                </td>
              </tr>
              {lines.map((line, index) => (
                <tr
                  key={index}
                  className={cn(
                    line.kind === 'add' && 'bg-[var(--diff-add-bg)]',
                    line.kind === 'del' && 'bg-[var(--diff-del-bg)]',
                  )}
                >
                  <td
                    style={gutterStyle}
                    className={cn(
                      'px-1 text-right align-top text-muted-foreground tabular-nums select-none',
                      line.kind === 'del' && 'text-[var(--diff-del-fg)]',
                    )}
                  >
                    {line.oldNo ?? ''}
                  </td>
                  <td
                    style={gutterStyle}
                    className={cn(
                      'px-1 text-right align-top text-muted-foreground tabular-nums select-none',
                      line.kind === 'add' && 'text-[var(--diff-add-fg)]',
                    )}
                  >
                    {line.newNo ?? ''}
                  </td>
                  <td className="pr-3 whitespace-pre">
                    <span
                      className={cn(
                        'inline-block w-[2ch] select-none',
                        line.kind === 'add' && 'text-[var(--diff-add-fg)]',
                        line.kind === 'del' && 'text-[var(--diff-del-fg)]',
                      )}
                    >
                      {line.kind === 'add'
                        ? '+'
                        : line.kind === 'del'
                          ? '-'
                          : ' '}
                    </span>
                    {line.segments.map((segment, part) => (
                      <span
                        key={part}
                        className={cn(
                          segment.changed &&
                            line.kind === 'add' &&
                            'rounded-[2px] bg-[var(--diff-add-word)]',
                          segment.changed &&
                            line.kind === 'del' &&
                            'rounded-[2px] bg-[var(--diff-del-word)]',
                        )}
                      >
                        {segment.text}
                      </span>
                    ))}
                  </td>
                </tr>
              ))}
            </tbody>
          ))}
        </table>
      </div>
    </div>
  );
});

export function DiffStats({
  added,
  removed,
}: {
  added: number;
  removed: number;
}) {
  return (
    <span className="shrink-0 font-mono text-xs tabular-nums">
      <span className="text-diff-add-fg">+{added}</span>{' '}
      <span className="text-diff-del-fg">−{removed}</span>
    </span>
  );
}
