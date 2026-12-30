import {
  ArrowUpRight,
  ChevronDown,
  ChevronRight,
  FileCode2,
  FileJson,
  FileText,
} from 'lucide-react';
import { memo, useMemo, useState } from 'react';

import { parseUnifiedDiffPatch } from '../../model/diff';
import { DiffView } from '../tools/DiffView';

import { openInternalResource } from './transcript-ref-actions';

import { useI18n } from '@/hooks/use-i18n';
import type { Worktree } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface ChangedFileItem {
  path: string;
  changeType?: 'added' | 'modified' | 'deleted' | 'renamed';
  added?: number;
  deleted?: number;
  patch?: string | null;
}

export interface ChangedFilesCardProps {
  files: readonly ChangedFileItem[];
  onOpenFile?: (filePath: string) => void;
  /** 可选：点击 `.html` 行右侧 `[预览 ↗]` 次级按钮时的网页预览回调。 */
  onPreviewHtml?: (filePath: string) => void;
  defaultExpanded?: boolean;
  /** 可选：当前已知工作区列表，供点击文件行解析本地绝对路径（如 `.html` 次级按钮直开内置浏览器）。 */
  worktrees?: readonly Pick<Worktree, 'id' | 'path'>[];
  /** 可选：当前会话绑定的 Worktree ID，用于透传给右分屏代码/文档标签。 */
  worktreeId?: string | null;
  /** 可选：当前会话 ID，用于透传给右分屏代码/文档标签。 */
  sessionId?: string | null;
}

const DEFAULT_VISIBLE_ROWS = 5;
const HTML_FILE_EXT_RE = /\.(html|htm)$/i;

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
 * 单轮内嵌「已修改文件」快照卡（严格绑定单轮 `run.ended.changed_files`）：
 * - 宽度 `w-full min-w-0 max-w-full`，与上方代码块卡片、Composer 左右边线 0px 齐平；
 * - 点击任意已修改文件名（含 `.html`）主行为一律打开 `CodeBrowserPanel` 对应文件的代码 Diff 视图（已删除文件展开本轮补丁）；
 * - 对非删除态 `.html` / `.htm` 文件在行右侧单列次级按钮 `[预览 ↗]`，点击次级按钮才打开内置网页预览面板；
 * - 顶部文件计数与列表可见项/折叠脚严格去重自洽。
 */
export const ChangedFilesCard = memo(function ChangedFilesCard({
  files,
  onOpenFile,
  onPreviewHtml,
  defaultExpanded = true,
  worktrees,
  worktreeId,
  sessionId,
}: ChangedFilesCardProps) {
  const { pick } = useI18n();
  const [expanded, setExpanded] = useState(defaultExpanded);
  const [prevDefaultExpanded, setPrevDefaultExpanded] =
    useState(defaultExpanded);
  const [showAll, setShowAll] = useState(false);
  const [expandedPatches, setExpandedPatches] = useState<
    Record<string, boolean>
  >({});

  // 当新轮次产生修改使本卡片从“最新轮”退化为历史轮（defaultExpanded: true -> false）时同步自动折叠，
  // 同时保留用户在任意轮次上手动点击展开/收起的控制权。
  if (prevDefaultExpanded !== defaultExpanded) {
    setPrevDefaultExpanded(defaultExpanded);
    if (prevDefaultExpanded && !defaultExpanded) {
      setExpanded(false);
    }
  }

  // 按规范化路径去重聚合，确保卡片顶部文件计数与列表展示/折叠脚严格自洽
  const uniqueFiles = useMemo(() => {
    const map = new Map<string, ChangedFileItem>();
    for (const file of files) {
      const key = file.path.trim().replaceAll('\\', '/');
      if (!key) continue;
      const existing = map.get(key);
      if (!existing) {
        map.set(key, file);
      } else {
        map.set(key, {
          ...existing,
          ...file,
          added: (existing.added ?? 0) + (file.added ?? 0) || undefined,
          deleted: (existing.deleted ?? 0) + (file.deleted ?? 0) || undefined,
          patch:
            existing.patch && file.patch
              ? `${existing.patch}\n${file.patch}`
              : (file.patch ?? existing.patch),
        });
      }
    }
    return Array.from(map.values());
  }, [files]);

  const totals = useMemo(() => {
    let added = 0;
    let deleted = 0;
    for (const file of uniqueFiles) {
      if (typeof file.added === 'number' && file.added > 0) {
        added += file.added;
      }
      if (typeof file.deleted === 'number' && file.deleted > 0) {
        deleted += file.deleted;
      }
    }
    return { added, deleted };
  }, [uniqueFiles]);

  if (uniqueFiles.length === 0) return null;

  const visibleFiles = showAll
    ? uniqueFiles
    : uniqueFiles.slice(0, DEFAULT_VISIBLE_ROWS);
  const hiddenCount = Math.max(0, uniqueFiles.length - visibleFiles.length);

  const countLabel = pick({
    zh: `${uniqueFiles.length} 个已修改文件`,
    en:
      uniqueFiles.length === 1
        ? '1 changed file'
        : `${uniqueFiles.length} changed files`,
  });

  const togglePatch = (filePath: string) => {
    setExpandedPatches((prev) => ({ ...prev, [filePath]: !prev[filePath] }));
  };

  return (
    <section
      data-testid="changed-files-card"
      aria-label={countLabel}
      className="mt-2.5 w-full max-w-full min-w-0 overflow-hidden rounded-[10px] border border-border bg-card"
    >
      <button
        type="button"
        data-testid="changed-files-toggle"
        aria-expanded={expanded}
        onClick={() => {
          setExpanded((prev) => !prev);
        }}
        className="flex h-9 w-full cursor-pointer items-center justify-between px-3.5 text-left transition-colors duration-[120ms] ease-[var(--ease-out)] select-none focus-visible:outline-2 focus-visible:outline-ring pointer-hover:hover:bg-accent/45"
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
              const isDeleted = item.changeType === 'deleted';
              const parsedHunks = item.patch
                ? parseUnifiedDiffPatch(item.patch)
                : [];
              const hasPatch = parsedHunks.length > 0;
              const patchOpen = hasPatch && Boolean(expandedPatches[item.path]);
              const isPreviewableHtml =
                !isDeleted && HTML_FILE_EXT_RE.test(item.path);
              const resourceCtx =
                worktrees || worktreeId || sessionId
                  ? {
                      worktrees,
                      activeWorktreeId: worktreeId,
                      activeSessionId: sessionId,
                    }
                  : undefined;

              const handleOpenRow = () => {
                if (isDeleted && hasPatch) {
                  togglePatch(item.path);
                  return;
                }
                if (onOpenFile) {
                  onOpenFile(item.path);
                } else {
                  openInternalResource(
                    { path: item.path, isDir: false },
                    resourceCtx,
                    { preferDiff: true },
                  );
                }
              };

              const handlePreviewHtml = () => {
                if (onPreviewHtml) {
                  onPreviewHtml(item.path);
                } else {
                  openInternalResource(
                    { path: item.path, isDir: false },
                    resourceCtx,
                    { openHtmlPreview: true },
                  );
                }
              };

              return (
                <div key={item.path} className="flex flex-col">
                  <div className="group/file-row flex h-8 w-full items-center rounded-[6px] transition-colors duration-[100ms] ease-[var(--ease-out)] pointer-hover:hover:bg-accent/70">
                    <button
                      type="button"
                      data-testid="changed-file-row"
                      data-file-path={item.path}
                      title={item.path}
                      onClick={handleOpenRow}
                      className="flex h-full min-w-0 flex-1 cursor-pointer items-center gap-2 px-2 text-left focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.99]"
                    >
                      <span className="flex size-5 shrink-0 items-center justify-center rounded-[5px] border border-border/60 bg-secondary">
                        <ChangedFileIcon ext={ext} />
                      </span>
                      <span className="max-w-[48%] shrink-0 truncate font-mono text-[12.5px] font-medium text-foreground">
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
                      {isDeleted ? (
                        <span className="flex shrink-0 items-center gap-1 font-mono text-2xs text-diff-del-fg">
                          {hasDiffCounts && (
                            <span
                              aria-hidden
                              className="text-muted-foreground/45"
                            >
                              ·
                            </span>
                          )}
                          <span>{pick({ zh: '已删除', en: 'Deleted' })}</span>
                        </span>
                      ) : ext ? (
                        <span className="flex shrink-0 items-center gap-1.5">
                          {hasDiffCounts && (
                            <span
                              aria-hidden
                              className="text-muted-foreground/45"
                            >
                              ·
                            </span>
                          )}
                          <span className="min-w-[22px] text-right font-mono text-2xs tracking-[0.03em] text-muted-foreground uppercase">
                            {ext}
                          </span>
                        </span>
                      ) : null}
                      {!hasPatch && !isPreviewableHtml && (
                        <ChevronRight
                          aria-hidden
                          className="size-3.5 shrink-0 text-muted-foreground/60 transition-[color,transform] duration-[120ms] ease-[var(--ease-out)] pointer-hover:group-hover/file-row:translate-x-[1px] pointer-hover:group-hover/file-row:text-foreground"
                        />
                      )}
                    </button>

                    {isPreviewableHtml && (
                      <button
                        type="button"
                        data-testid="changed-file-preview-btn"
                        data-file-path={item.path}
                        aria-label={pick({
                          zh: `预览 ${fileName}`,
                          en: `Preview ${fileName}`,
                        })}
                        onClick={(event) => {
                          event.stopPropagation();
                          handlePreviewHtml();
                        }}
                        className="mr-1 inline-flex h-6 shrink-0 cursor-pointer items-center gap-0.5 rounded-sm border border-border-subtle bg-secondary/70 px-1.5 text-2xs font-medium text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                      >
                        <span>{pick({ zh: '预览', en: 'Preview' })}</span>
                        <ArrowUpRight aria-hidden className="size-3 shrink-0" />
                      </button>
                    )}

                    {hasPatch && (
                      <button
                        type="button"
                        data-testid="changed-file-patch-toggle"
                        data-file-path={item.path}
                        aria-expanded={patchOpen}
                        aria-label={pick({
                          zh: patchOpen
                            ? `收起 ${fileName} 变更详情`
                            : `展开 ${fileName} 变更详情`,
                          en: patchOpen
                            ? `Collapse diff for ${fileName}`
                            : `Expand diff for ${fileName}`,
                        })}
                        onClick={() => {
                          togglePatch(item.path);
                        }}
                        className="mr-1 inline-flex size-6 shrink-0 cursor-pointer items-center justify-center rounded-[5px] text-muted-foreground/70 transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-ring pointer-hover:hover:bg-accent pointer-hover:hover:text-foreground"
                      >
                        <ChevronRight
                          aria-hidden
                          className={cn(
                            'size-3.5 transition-transform duration-[150ms] ease-[var(--ease-out)]',
                            patchOpen && 'rotate-90',
                          )}
                        />
                      </button>
                    )}
                  </div>

                  {patchOpen && (
                    <div
                      data-testid="changed-file-patch-panel"
                      data-file-path={item.path}
                      className="mt-1 mb-1.5 px-1"
                    >
                      <DiffView path={item.path} hunks={parsedHunks} compact />
                    </div>
                  )}
                </div>
              );
            })}

            {!showAll && hiddenCount > 0 && (
              <button
                type="button"
                data-testid="changed-files-show-more"
                onClick={() => {
                  setShowAll(true);
                }}
                className="flex h-7 w-full cursor-pointer items-center px-2.5 text-xs text-muted-foreground transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-ring pointer-hover:hover:text-foreground"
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
