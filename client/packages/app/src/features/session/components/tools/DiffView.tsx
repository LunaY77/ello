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
  return (
    <div className="overflow-hidden rounded-md border border-border">
      <div className="flex items-center gap-2 bg-muted px-2 py-1 font-mono text-xs">
        <span className="min-w-0 flex-1 truncate select-all">{path}</span>
        <DiffStats added={stats.added} removed={stats.removed} />
      </div>
      <div className="max-h-[calc(320rem/14)] overflow-auto bg-card">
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
                    line.kind === 'add' && 'bg-diff-add-bg',
                    line.kind === 'del' && 'bg-diff-del-bg',
                  )}
                >
                  <td
                    className={cn(
                      'w-[4ch] min-w-[4ch] px-1 text-right align-top text-muted-foreground tabular-nums select-none',
                      line.kind === 'del' && 'text-diff-del-fg',
                    )}
                  >
                    {line.oldNo ?? ''}
                  </td>
                  <td
                    className={cn(
                      'w-[4ch] min-w-[4ch] px-1 text-right align-top text-muted-foreground tabular-nums select-none',
                      line.kind === 'add' && 'text-diff-add-fg',
                    )}
                  >
                    {line.newNo ?? ''}
                  </td>
                  <td className="pr-3 whitespace-pre">
                    <span
                      className={cn(
                        'inline-block w-[2ch] select-none',
                        line.kind === 'add' && 'text-diff-add-fg',
                        line.kind === 'del' && 'text-diff-del-fg',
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
                            'rounded-[2px] bg-diff-add-word',
                          segment.changed &&
                            line.kind === 'del' &&
                            'rounded-[2px] bg-diff-del-word',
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
