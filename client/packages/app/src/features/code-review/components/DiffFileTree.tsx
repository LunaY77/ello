import { FileDiff, Minus, Plus, Undo2 } from 'lucide-react';
import { useMemo } from 'react';

import { baseName } from '../model/syntax-highlight';

import { useI18n } from '@/hooks/use-i18n';
import type { DiffFileEntry } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface DiffFileTreeProps {
  diffs: readonly DiffFileEntry[];
  stagedFiles: ReadonlySet<string>;
  untrackedFiles?: ReadonlySet<string>;
  activeFile: string | null;
  onSelectFile: (filePath: string) => void;
  onToggleStageFile?: (filePath: string) => void;
  onRequestDiscardFile?: (filePath: string) => void;
}

interface TreeSection {
  id: 'staged' | 'unstaged' | 'untracked';
  label: string;
  entries: DiffFileEntry[];
}

/**
 * C25 · 24px 高密度变更文件树：
 * - 按 Staged / Unstaged / Untracked 清晰分组
 * - 右端单色 `+N / -M` 与 hover 文件级 Stage/Unstage & Discard 微钮真原位互换（hidden group-hover:flex）
 */
export function DiffFileTree({
  diffs,
  stagedFiles,
  untrackedFiles,
  activeFile,
  onSelectFile,
  onToggleStageFile,
  onRequestDiscardFile,
}: DiffFileTreeProps) {
  const { t, pick } = useI18n();

  const sections = useMemo<TreeSection[]>(() => {
    const staged: DiffFileEntry[] = [];
    const untracked: DiffFileEntry[] = [];
    const unstaged: DiffFileEntry[] = [];

    for (const diff of diffs) {
      if (stagedFiles.has(diff.path)) {
        staged.push(diff);
      } else if (
        untrackedFiles?.has(diff.path) ||
        diff.status === 'untracked'
      ) {
        untracked.push(diff);
      } else {
        unstaged.push(diff);
      }
    }

    const out: TreeSection[] = [];
    if (staged.length > 0) {
      out.push({
        id: 'staged',
        label: pick({ zh: '已暂存', en: 'Staged' }),
        entries: staged,
      });
    }
    if (unstaged.length > 0) {
      out.push({
        id: 'unstaged',
        label: pick({ zh: '未暂存', en: 'Unstaged' }),
        entries: unstaged,
      });
    }
    if (untracked.length > 0) {
      out.push({
        id: 'untracked',
        label: pick({ zh: '未跟踪', en: 'Untracked' }),
        entries: untracked,
      });
    }
    return out;
  }, [diffs, pick, stagedFiles, untrackedFiles]);

  return (
    <nav
      aria-label={t('diff.toggleFilesTree')}
      className="flex w-52 shrink-0 flex-col gap-2 overflow-y-auto border-l border-border bg-card p-1.5 text-xs"
    >
      {sections.map((section) => (
        <div
          key={section.id}
          data-diff-tree-group={section.id}
          className="flex flex-col gap-0.5"
        >
          <div className="flex items-center justify-between px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground">
            <span>{section.label}</span>
            <span className="font-mono tabular-nums">
              {section.entries.length}
            </span>
          </div>
          {section.entries.map((diff) => {
            const isStaged = section.id === 'staged';
            const isActive = activeFile === diff.path;
            const stageLabel = isStaged
              ? pick({ zh: '取消暂存', en: 'Unstage' })
              : pick({ zh: '暂存', en: 'Stage' });
            const discardLabel = pick({
              zh: '丢弃更改',
              en: 'Discard changes',
            });

            return (
              <div
                key={diff.path}
                className={cn(
                  'group flex h-6 w-full items-center gap-1.5 rounded-[5px] px-1.5 transition-colors',
                  isActive
                    ? 'bg-accent font-medium text-accent-foreground'
                    : 'text-foreground/85 hover:bg-accent/55',
                )}
              >
                <button
                  type="button"
                  aria-current={isActive ? 'true' : undefined}
                  title={diff.path}
                  onClick={() => {
                    onSelectFile(diff.path);
                  }}
                  className="flex min-w-0 flex-1 items-center gap-1.5 text-left outline-none focus-visible:underline"
                >
                  <FileDiff
                    aria-hidden
                    className="size-3 shrink-0 text-muted-foreground"
                  />
                  <span className="min-w-0 flex-1 truncate font-mono text-[11px]">
                    {baseName(diff.path)}
                  </span>
                </button>

                {/* Static diff stats — swapped in-place with micro-actions on hover/focus */}
                <span
                  className={cn(
                    'shrink-0 items-center gap-1 font-mono text-[11px] text-muted-foreground tabular-nums',
                    onToggleStageFile || onRequestDiscardFile
                      ? 'flex group-focus-within:hidden group-hover:hidden'
                      : 'flex',
                  )}
                >
                  <span>+{diff.added}</span>
                  <span>-{diff.deleted}</span>
                </span>

                {onToggleStageFile || onRequestDiscardFile ? (
                  <div className="hidden shrink-0 items-center gap-0.5 group-focus-within:flex group-hover:flex">
                    {onToggleStageFile ? (
                      <button
                        type="button"
                        aria-label={`${stageLabel} ${diff.path}`}
                        title={stageLabel}
                        onClick={(event) => {
                          event.stopPropagation();
                          onToggleStageFile(diff.path);
                        }}
                        className="inline-flex size-5 items-center justify-center rounded-[4px] text-muted-foreground transition-colors hover:bg-background hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring"
                      >
                        {isStaged ? (
                          <Minus aria-hidden className="size-3" />
                        ) : (
                          <Plus aria-hidden className="size-3" />
                        )}
                      </button>
                    ) : null}
                    {onRequestDiscardFile ? (
                      <button
                        type="button"
                        aria-label={`${discardLabel} ${diff.path}`}
                        title={discardLabel}
                        onClick={(event) => {
                          event.stopPropagation();
                          onRequestDiscardFile(diff.path);
                        }}
                        className="inline-flex size-5 items-center justify-center rounded-[4px] text-muted-foreground transition-colors hover:bg-destructive/12 hover:text-destructive focus-visible:ring-1 focus-visible:ring-ring"
                      >
                        <Undo2 aria-hidden className="size-3" />
                      </button>
                    ) : null}
                  </div>
                ) : null}
              </div>
            );
          })}
        </div>
      ))}
    </nav>
  );
}
