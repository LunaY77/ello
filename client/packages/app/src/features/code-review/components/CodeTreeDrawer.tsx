import { FileCode2, Folder } from 'lucide-react';

import { baseName } from '../model/syntax-highlight';

import { useI18n } from '@/hooks/use-i18n';
import type { WorkspaceFile, WorkspaceTreeNode } from '@/lib/api';
import { cn } from '@/utils/cn';

interface CodeTreeDrawerProps {
  tree: readonly WorkspaceTreeNode[];
  files: Record<string, WorkspaceFile>;
  activeFile: string;
  onSelectFile: (filePath: string) => void;
}

const DEPTH_PADDING: readonly string[] = [
  'pl-2',
  'pl-5',
  'pl-8',
  'pl-11',
  'pl-14',
];

/** 右侧可折叠工作区文件树抽屉。 */
export function CodeTreeDrawer({
  tree,
  files,
  activeFile,
  onSelectFile,
}: CodeTreeDrawerProps) {
  const { t } = useI18n();

  return (
    <nav
      aria-label={t('code.workspace')}
      className="flex w-52 shrink-0 flex-col gap-0.5 overflow-y-auto border-l border-border bg-sidebar/60 p-2 text-xs"
    >
      {tree.map((node, index) => {
        const padClass =
          DEPTH_PADDING[Math.min(node.depth, DEPTH_PADDING.length - 1)] ??
          'pl-14';
        if (node.dir) {
          return (
            <div
              key={`dir:${node.depth}:${node.dir}:${index}`}
              className={cn(
                'flex items-center gap-1.5 rounded-sm py-1 pr-2 text-muted-foreground select-none',
                padClass,
              )}
            >
              <Folder className="size-3.5 shrink-0 opacity-75" />
              <span className="truncate font-medium">{node.dir}</span>
            </div>
          );
        }
        if (!node.file) return null;
        const filePath = node.file;
        const active = filePath === activeFile;
        const modified = (files[filePath]?.modifiedLines.length ?? 0) > 0;
        return (
          <button
            key={filePath}
            type="button"
            aria-current={active ? 'true' : undefined}
            onClick={() => {
              onSelectFile(filePath);
            }}
            className={cn(
              'flex w-full items-center gap-1.5 rounded-sm py-1 pr-2 text-left transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring',
              padClass,
              active
                ? 'bg-accent font-medium text-accent-foreground'
                : 'text-foreground/85 hover:bg-accent/60',
            )}
          >
            <FileCode2 className="size-3.5 shrink-0 text-muted-foreground" />
            <span className="min-w-0 flex-1 truncate font-mono">
              {baseName(filePath)}
            </span>
            {modified && (
              <span
                className="size-1.5 shrink-0 rounded-full bg-success"
                aria-label={t('cmt.agentEdits')}
              />
            )}
          </button>
        );
      })}
    </nav>
  );
}
