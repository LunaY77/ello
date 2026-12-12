import {
  ChevronDown,
  ChevronRight,
  FileCode2,
  FileJson,
  FileText,
} from 'lucide-react';
import { memo, useMemo, useState } from 'react';

import { openInternalResource } from './transcript-ref-actions';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface ChangedFileItem {
  path: string;
  added?: number;
  deleted?: number;
}

export interface ChangedFilesCardProps {
  files: readonly ChangedFileItem[];
  onOpenFile?: (filePath: string) => void;
  defaultExpanded?: boolean;
}

const DEFAULT_VISIBLE_ROWS = 5;

function splitFilePath(rawPath: string): {
  fileName: string;
  parentDir: string;
  ext: string;
} {
  const normalized = rawPath.replaceAll('\\', '/').replace(/\/+$/, '');
  const slashIdx = normalized.lastIndexOf('/');
  const fileName = slashIdx >= 0 ? normalized.slice(slashIdx + 1) : normalized;
  const parentDir = slashIdx >= 0 ? `${normalized.slice(0, slashIdx)}/` : '';
  const dotIdx = fileName.lastIndexOf('.');
  const ext =
    dotIdx > 0 && dotIdx < fileName.length - 1
      ? fileName.slice(dotIdx + 1).toUpperCase()
      : '';
  return { fileName, parentDir, ext };
}

function ChangedFileIcon({ ext }: { ext: string }) {
  if (ext === 'JSON' || ext === 'JSONC' || ext === 'JSON5') {
    return (
      <FileJson aria-hidden className="size-3 shrink-0 text-muted-foreground" />
    );
  }
  if (ext === 'MD' || ext === 'MDX' || ext === 'TXT' || ext === 'RST') {
    return (
      <FileText aria-hidden className="size-3 shrink-0 text-muted-foreground" />
    );
  }
  return (
    <FileCode2 aria-hidden className="size-3 shrink-0 text-muted-foreground" />
  );
}

/**
 * 会话底部已修改文件汇总卡（冻结规范 §3，1:1 对标 Orca `N changed files +X -Y`）：
 * - 顶栏汇总修改文件数与增删行数，CSS Grid `0fr ↔ 1fr` 平滑折叠（默认展开）；
 * - 单行 6 段：文件图标徽章 + 等宽文件名 + 右对齐截断父目录 + `+n -m` + `· 大写扩展名` + `>`；
 * - 默认展示前 5 行，超出提供紧凑展开行；点击直开右侧分屏对应文件。
 */
export const ChangedFilesCard = memo(function ChangedFilesCard({
  files,
  onOpenFile,
  defaultExpanded = true,
}: ChangedFilesCardProps) {
  const { pick } = useI18n();
  const [expanded, setExpanded] = useState(defaultExpanded);
  const [showAll, setShowAll] = useState(false);

  const totals = useMemo(() => {
    let added = 0;
    let deleted = 0;
    for (const file of files) {
      if (typeof file.added === 'number' && file.added > 0) {
        added += file.added;
      }
      if (typeof file.deleted === 'number' && file.deleted > 0) {
        deleted += file.deleted;
      }
    }
    return { added, deleted };
  }, [files]);

  if (files.length === 0) return null;

  const visibleFiles = showAll ? files : files.slice(0, DEFAULT_VISIBLE_ROWS);
  const hiddenCount = Math.max(0, files.length - DEFAULT_VISIBLE_ROWS);

  const countLabel = pick({
    zh: `${files.length} 个已修改文件`,
    en: files.length === 1 ? '1 changed file' : `${files.length} changed files`,
  });

  return (
    <section
      data-testid="changed-files-card"
      aria-label={countLabel}
      className="mt-3 w-full max-w-[min(72ch,100%)] overflow-hidden rounded-[10px] border border-border bg-card"
    >
      <button
        type="button"
        data-testid="changed-files-toggle"
        aria-expanded={expanded}
        onClick={() => {
          setExpanded((prev) => !prev);
        }}
        className="pointer-hover:hover:bg-accent/40 flex h-9 w-full cursor-pointer items-center justify-between px-3.5 text-left transition-colors duration-[120ms] ease-[var(--ease-out)] focus-visible:outline-2 focus-visible:outline-ring"
      >
        <span className="flex min-w-0 items-center gap-2">
          <span className="truncate text-xs font-medium text-muted-foreground">
            {countLabel}
          </span>
          {(totals.added > 0 || totals.deleted > 0) && (
            <span className="flex shrink-0 items-center gap-1.5 font-mono text-xs tabular-nums">
              {totals.added > 0 && (
                <span className="text-diff-add-fg">+{totals.added}</span>
              )}
              {totals.deleted > 0 && (
                <span className="text-diff-del-fg">-{totals.deleted}</span>
              )}
            </span>
          )}
        </span>
        <ChevronDown
          aria-hidden
          className={cn(
            'size-3.5 shrink-0 text-muted-foreground/75 transition-transform duration-[150ms] ease-[var(--ease-out)]',
            !expanded && '-rotate-90',
          )}
        />
      </button>

      <div
        className={cn(
          'grid transition-[grid-template-rows] ease-[var(--ease-out)]',
          expanded
            ? 'grid-rows-[1fr] duration-[200ms]'
            : 'grid-rows-[0fr] duration-[150ms]',
        )}
      >
        <div className="overflow-hidden">
          <div className="flex flex-col gap-0.5 px-1.5 pb-1.5">
            {visibleFiles.map((item) => {
              const { fileName, parentDir, ext } = splitFilePath(item.path);
              const added = item.added ?? 0;
              const deleted = item.deleted ?? 0;
              const hasDiffCounts = added > 0 || deleted > 0;
              return (
                <button
                  key={item.path}
                  type="button"
                  data-testid="changed-file-row"
                  data-file-path={item.path}
                  title={item.path}
                  onClick={() => {
                    if (onOpenFile) {
                      onOpenFile(item.path);
                    } else {
                      openInternalResource(
                        { path: item.path, isDir: false },
                        undefined,
                      );
                    }
                  }}
                  className="group pointer-hover:hover:bg-accent/70 flex h-8 w-full cursor-pointer items-center gap-2.5 rounded-[6px] px-2 text-left transition-[background-color,transform] duration-[100ms] ease-[var(--ease-out)] focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.99]"
                >
                  <span className="flex size-5 shrink-0 items-center justify-center rounded-[5px] border border-border/60 bg-secondary">
                    <ChangedFileIcon ext={ext} />
                  </span>
                  <span className="max-w-[54%] shrink-0 truncate font-mono text-[12.5px] font-medium text-foreground">
                    {fileName}
                  </span>
                  <span className="min-w-0 flex-1 truncate text-right font-mono text-xs text-muted-foreground">
                    {parentDir}
                  </span>
                  {hasDiffCounts && (
                    <span className="flex shrink-0 items-center gap-1 font-mono text-xs tabular-nums">
                      {added > 0 && (
                        <span className="text-diff-add-fg">+{added}</span>
                      )}
                      {deleted > 0 && (
                        <span className="text-diff-del-fg">-{deleted}</span>
                      )}
                    </span>
                  )}
                  {ext && (
                    <span className="flex shrink-0 items-center gap-1.5">
                      {hasDiffCounts && (
                        <span aria-hidden className="text-muted-foreground/45">
                          ·
                        </span>
                      )}
                      <span className="min-w-[22px] text-right font-mono text-2xs tracking-[0.03em] text-muted-foreground uppercase">
                        {ext}
                      </span>
                    </span>
                  )}
                  <ChevronRight
                    aria-hidden
                    className="pointer-hover:group-hover:translate-x-[1px] pointer-hover:group-hover:text-foreground size-3.5 shrink-0 text-muted-foreground/60 transition-[color,transform] duration-[120ms] ease-[var(--ease-out)]"
                  />
                </button>
              );
            })}

            {!showAll && hiddenCount > 0 && (
              <button
                type="button"
                data-testid="changed-files-show-more"
                onClick={() => {
                  setShowAll(true);
                }}
                className="pointer-hover:hover:text-foreground flex h-7 w-full cursor-pointer items-center px-2.5 text-xs text-muted-foreground transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-ring"
              >
                {pick({
                  zh: `展开其余 ${hiddenCount} 个文件`,
                  en:
                    hiddenCount === 1
                      ? 'Show 1 more file'
                      : `Show ${hiddenCount} more files`,
                })}
              </button>
            )}
          </div>
        </div>
      </div>
    </section>
  );
});
