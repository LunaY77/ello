import { Check, FileDiff } from 'lucide-react';

import { baseName } from '../model/syntax-highlight';

import { useI18n } from '@/hooks/use-i18n';
import type { WorkspaceDiffFile } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface DiffFileTreeProps {
  diffs: readonly WorkspaceDiffFile[];
  stagedFiles: ReadonlySet<string>;
  activeFile: string | null;
  onSelectFile: (filePath: string) => void;
}

/** Diff 面板内的可折叠变更文件树：展示增删行数与暂存标记，点击定位并展开对应文件。 */
export function DiffFileTree({
  diffs,
  stagedFiles,
  activeFile,
  onSelectFile,
}: DiffFileTreeProps) {
  const { t } = useI18n();

  return (
    <nav
      aria-label={t('diff.toggleFilesTree')}
      className="flex w-48 shrink-0 flex-col gap-0.5 overflow-y-auto border-l border-border bg-sidebar/60 p-2 text-xs"
    >
      {diffs.map((diff) => {
        const isStaged = stagedFiles.has(diff.file);
        const isActive = activeFile === diff.file;
        return (
          <button
            key={diff.file}
            type="button"
            aria-current={isActive ? 'true' : undefined}
            title={diff.file}
            onClick={() => {
              onSelectFile(diff.file);
            }}
            className={cn(
              'flex w-full items-center gap-1.5 rounded-sm px-2 py-1.5 text-left transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring',
              isActive
                ? 'bg-accent font-medium text-accent-foreground'
                : 'text-foreground/85 hover:bg-accent/60',
            )}
          >
            <FileDiff
              aria-hidden
              className="size-3.5 shrink-0 text-muted-foreground"
            />
            <span className="min-w-0 flex-1 truncate font-mono text-2xs">
              {baseName(diff.file)}
            </span>
            {isStaged ? (
              <Check
                aria-label={t('diff.staged')}
                className="size-3 shrink-0 text-success"
              />
            ) : null}
            <span className="shrink-0 font-mono text-2xs tabular-nums">
              <span className="text-diff-add-fg">+{diff.added}</span>{' '}
              <span className="text-diff-del-fg">-{diff.deleted}</span>
            </span>
          </button>
        );
      })}
    </nav>
  );
}
