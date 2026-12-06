import {
  CaseSensitive,
  ChevronDown,
  ChevronRight,
  FileCode2,
  Folder,
  FolderOpen,
  Loader2,
  Search,
  WholeWord,
} from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';

import { groupSearchMatches } from '../model/rg-search';
import { baseName } from '../model/syntax-highlight';

import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { useShell, useWorktreeSearch } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { TreeNode } from '@/lib/api';
import { cn } from '@/utils/cn';

export type CodeDrawerMode = 'files' | 'contents';
export type FileGitBadge = 'M' | 'A' | 'D';

export interface CodeTreeDrawerProps {
  worktreeId: string | null;
  tree: readonly TreeNode[];
  modifiedFiles?: ReadonlySet<string>;
  fileStatuses?: ReadonlyMap<string, FileGitBadge>;
  activeFile: string;
  mode?: CodeDrawerMode;
  overlay?: boolean;
  onModeChange?: (mode: CodeDrawerMode) => void;
  onSelectFile: (filePath: string) => void;
  onSelectMatch?: (filePath: string, line: number) => void;
}

interface FlatTreeRow {
  node: TreeNode;
  depth: number;
}

function flattenTree(
  nodes: readonly TreeNode[],
  collapsedDirs: Record<string, boolean>,
  loadedChildren: Record<string, readonly TreeNode[]>,
  depth = 0,
): FlatTreeRow[] {
  const rows: FlatTreeRow[] = [];
  for (const node of nodes) {
    rows.push({ node, depth });
    if (node.kind === 'dir' && !collapsedDirs[node.path]) {
      const children = loadedChildren[node.path] ?? node.children ?? [];
      if (children.length > 0) {
        rows.push(
          ...flattenTree(children, collapsedDirs, loadedChildren, depth + 1),
        );
      }
    }
  }
  return rows;
}

const BADGE_CLASS: Record<FileGitBadge, string> = {
  M: 'text-muted-foreground',
  A: 'text-success',
  D: 'text-destructive',
};

/**
 * C22 · 高密度 24px 可折叠目录树与全文搜索抽屉（严格只读 MVP）：
 * - 默认 220px 侧栏；窄右栏（< 460px）自动切换为顶部覆盖层避免挤扁代码区
 * - 支持任意深层缩进（上限 10 级视觉夹紧）+ 完整路径 Tooltip
 * - 行尾仅克制单字母状态微标（M / A / D），绝不染整行底色
 * - 复用既有后端 `GET /v1/worktrees/{wid}/search` 全文检索
 */
export function CodeTreeDrawer({
  worktreeId,
  tree,
  modifiedFiles,
  fileStatuses,
  activeFile,
  mode = 'files',
  overlay = false,
  onModeChange,
  onSelectFile,
  onSelectMatch,
}: CodeTreeDrawerProps) {
  const { t } = useI18n();
  const shell = useShell();
  const [internalMode, setInternalMode] = useState<CodeDrawerMode>(mode);
  const [collapsedDirs, setCollapsedDirs] = useState<Record<string, boolean>>(
    {},
  );
  const [loadedChildren, setLoadedChildren] = useState<
    Record<string, readonly TreeNode[]>
  >({});
  const [loadingDir, setLoadingDir] = useState<string | null>(null);
  const [query, setQuery] = useState('');
  const [caseSensitive, setCaseSensitive] = useState(false);
  const [wholeWord, setWholeWord] = useState(false);
  const searchInputRef = useRef<HTMLInputElement>(null);

  const activeMode = onModeChange ? mode : internalMode;
  const setMode = (next: CodeDrawerMode) => {
    if (onModeChange) onModeChange(next);
    else setInternalMode(next);
  };

  useEffect(() => {
    if (activeMode === 'contents') {
      searchInputRef.current?.focus();
    }
  }, [activeMode]);

  const rows = useMemo(
    () => flattenTree(tree, collapsedDirs, loadedChildren),
    [tree, collapsedDirs, loadedChildren],
  );

  const toggleDir = async (node: TreeNode) => {
    const dirPath = node.path;
    const isCollapsed = Boolean(collapsedDirs[dirPath]);
    if (!isCollapsed) {
      setCollapsedDirs((prev) => ({ ...prev, [dirPath]: true }));
      return;
    }

    const alreadyHasChildren =
      (loadedChildren[dirPath]?.length ?? 0) > 0 ||
      (node.children?.length ?? 0) > 0;
    if (!alreadyHasChildren && node.has_children && shell && worktreeId) {
      setLoadingDir(dirPath);
      try {
        const res = await shell.api.getWorktreeTree(worktreeId, {
          path: dirPath,
          depth: 2,
        });
        setLoadedChildren((prev) => ({ ...prev, [dirPath]: res.entries }));
      } catch {
        // Ignore transient directory expand failures; user can retry.
      } finally {
        setLoadingDir((cur) => (cur === dirPath ? null : cur));
      }
    }
    setCollapsedDirs((prev) => ({ ...prev, [dirPath]: false }));
  };

  const searchQuery = useWorktreeSearch(
    worktreeId,
    {
      mode: 'contents',
      q: query.trim(),
      case_sensitive: caseSensitive,
      whole_word: wholeWord,
    },
    activeMode === 'contents' && query.trim().length > 0,
  );

  const searchGroups = useMemo(
    () => groupSearchMatches(searchQuery.data?.items ?? []),
    [searchQuery.data],
  );
  const totalHits = useMemo(
    () => searchGroups.reduce((sum, group) => sum + group.matches.length, 0),
    [searchGroups],
  );

  return (
    <nav
      aria-label={t('code.workspace')}
      data-testid="code-tree-drawer"
      data-drawer-layout={overlay ? 'overlay' : 'side'}
      className={cn(
        'flex shrink-0 flex-col text-[12px]',
        overlay
          ? 'absolute inset-x-0 top-0 z-30 max-h-[65%] border-b border-border bg-card shadow-md'
          : 'w-[220px] border-l border-border bg-sidebar/60',
      )}
    >
      {/* Compact segmented mode switch: Files | Search */}
      <div className="flex shrink-0 items-center gap-1 border-b border-border p-1.5">
        <div
          role="tablist"
          aria-label={t('code.workspace')}
          className="grid w-full grid-cols-2 rounded-[6px] bg-muted/70 p-0.5"
        >
          <button
            type="button"
            role="tab"
            aria-selected={activeMode === 'files'}
            onClick={() => {
              setMode('files');
            }}
            className={cn(
              'rounded-[5px] py-1 text-2xs font-medium transition-colors',
              activeMode === 'files'
                ? 'bg-background text-foreground shadow-sm'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            {t('code.tabFiles')}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeMode === 'contents'}
            onClick={() => {
              setMode('contents');
            }}
            className={cn(
              'rounded-[5px] py-1 text-2xs font-medium transition-colors',
              activeMode === 'contents'
                ? 'bg-background text-foreground shadow-sm'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            {t('code.tabContents')}
          </button>
        </div>
      </div>

      {activeMode === 'files' ? (
        <div className="flex min-h-0 flex-1 flex-col gap-px overflow-y-auto p-1.5">
          {rows.map(({ node, depth }) => {
            const indentStyle = {
              paddingLeft: `${8 + Math.min(depth, 10) * 12}px`,
            };

            if (node.kind === 'dir') {
              const isCollapsed = Boolean(collapsedDirs[node.path]);
              const isLoading = loadingDir === node.path;
              return (
                <button
                  key={`dir:${node.path}`}
                  type="button"
                  title={node.path}
                  aria-expanded={!isCollapsed}
                  style={indentStyle}
                  onClick={() => {
                    void toggleDir(node);
                  }}
                  className="flex h-6 w-full shrink-0 items-center gap-1.5 rounded-[5px] pr-2 text-left text-[12px] text-muted-foreground transition-colors hover:bg-accent/50 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  {isLoading ? (
                    <Loader2
                      aria-label={t('code.loadingDir')}
                      className="size-3 shrink-0 animate-spin"
                    />
                  ) : isCollapsed ? (
                    <ChevronRight aria-hidden className="size-3 shrink-0" />
                  ) : (
                    <ChevronDown aria-hidden className="size-3 shrink-0" />
                  )}
                  {isCollapsed ? (
                    <Folder
                      aria-hidden
                      className="size-3.5 shrink-0 opacity-75"
                    />
                  ) : (
                    <FolderOpen
                      aria-hidden
                      className="size-3.5 shrink-0 opacity-75"
                    />
                  )}
                  <span className="min-w-0 flex-1 truncate font-medium">
                    {node.name}
                  </span>
                </button>
              );
            }

            const filePath = node.path;
            const active = filePath === activeFile;
            const statusBadge: FileGitBadge | null =
              fileStatuses?.get(filePath) ??
              (modifiedFiles?.has(filePath) ? 'M' : null);

            return (
              <button
                key={`file:${filePath}`}
                type="button"
                title={filePath}
                aria-current={active ? 'true' : undefined}
                style={indentStyle}
                onClick={() => {
                  onSelectFile(filePath);
                }}
                className={cn(
                  'flex h-6 w-full shrink-0 items-center gap-1.5 rounded-[5px] pr-2 text-left text-[12px] transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring',
                  active
                    ? 'bg-accent font-medium text-accent-foreground'
                    : 'text-foreground/85 hover:bg-accent/60',
                )}
              >
                <FileCode2
                  aria-hidden
                  className="size-3.5 shrink-0 text-muted-foreground"
                />
                <span className="min-w-0 flex-1 truncate font-mono text-[11px]">
                  {node.name || baseName(filePath)}
                </span>
                {statusBadge ? (
                  <span
                    data-git-status={statusBadge}
                    aria-label={t('cmt.agentEdits')}
                    className={cn(
                      'shrink-0 font-mono text-[10px] font-medium tabular-nums',
                      BADGE_CLASS[statusBadge],
                    )}
                  >
                    {statusBadge}
                  </span>
                ) : null}
              </button>
            );
          })}
        </div>
      ) : (
        /* Contents full-text search (backend /v1/worktrees/{wid}/search) */
        <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
          <div className="flex shrink-0 flex-col gap-1.5 border-b border-border p-2">
            <div className="flex items-center gap-1">
              <div className="relative min-w-0 flex-1">
                <Search
                  aria-hidden
                  className="pointer-events-none absolute top-1/2 left-2 size-3.5 -translate-y-1/2 text-muted-foreground"
                />
                <Input
                  ref={searchInputRef}
                  type="search"
                  value={query}
                  onChange={(event) => {
                    setQuery(event.target.value);
                  }}
                  aria-label={t('code.searchPh')}
                  placeholder={t('code.searchPh')}
                  className="h-7 border-border pl-7 text-[12px] hover:border-[var(--input)]"
                />
              </div>
              <Button
                type="button"
                variant={caseSensitive ? 'secondary' : 'ghost'}
                size="icon-xs"
                aria-pressed={caseSensitive}
                aria-label={t('code.caseSensitive')}
                title={t('code.caseSensitive')}
                onClick={() => {
                  setCaseSensitive((prev) => !prev);
                }}
              >
                <CaseSensitive className="size-3.5" />
              </Button>
              <Button
                type="button"
                variant={wholeWord ? 'secondary' : 'ghost'}
                size="icon-xs"
                aria-pressed={wholeWord}
                aria-label={t('code.wholeWord')}
                title={t('code.wholeWord')}
                onClick={() => {
                  setWholeWord((prev) => !prev);
                }}
              >
                <WholeWord className="size-3.5" />
              </Button>
            </div>
            {query.trim() ? (
              <div className="text-2xs text-muted-foreground tabular-nums">
                {t('code.searchMatches', {
                  files: searchGroups.length,
                  hits: totalHits,
                })}
              </div>
            ) : null}
          </div>

          <div className="min-h-0 flex-1 overflow-y-auto p-1.5">
            {!query.trim() ? (
              <p className="px-1 py-4 text-center text-2xs text-muted-foreground">
                {t('code.searchEmpty')}
              </p>
            ) : searchQuery.isLoading ? (
              <div className="flex items-center justify-center py-6 text-muted-foreground">
                <Loader2 className="size-4 animate-spin" />
              </div>
            ) : searchGroups.length === 0 ? (
              <p className="px-1 py-4 text-center text-2xs text-muted-foreground">
                {t('code.searchNoHits')}
              </p>
            ) : (
              <div className="space-y-2.5">
                {searchGroups.map((group) => (
                  <div key={group.file} className="space-y-0.5">
                    <div
                      title={group.file}
                      className="flex items-center gap-1.5 px-1 text-2xs font-medium text-muted-foreground"
                    >
                      <FileCode2 aria-hidden className="size-3 shrink-0" />
                      <span className="min-w-0 flex-1 truncate font-mono text-foreground">
                        {baseName(group.file)}
                      </span>
                      <span className="shrink-0 font-mono tabular-nums">
                        {group.matches.length}
                      </span>
                    </div>
                    {group.matches.map((match) => {
                      const before = match.lineText.slice(0, match.matchStart);
                      const hit = match.lineText.slice(
                        match.matchStart,
                        match.matchEnd,
                      );
                      const after = match.lineText.slice(match.matchEnd);
                      return (
                        <button
                          key={`${match.file}:${match.line}:${match.column}`}
                          type="button"
                          onClick={() => {
                            if (onSelectMatch) {
                              onSelectMatch(match.file, match.line);
                            } else {
                              onSelectFile(match.file);
                            }
                          }}
                          className="flex h-6 w-full items-center gap-1.5 rounded-[5px] px-1.5 text-left font-mono text-2xs text-foreground/85 transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
                        >
                          <span className="w-6 shrink-0 text-right text-muted-foreground tabular-nums">
                            {match.line}
                          </span>
                          <span className="min-w-0 flex-1 truncate">
                            {before.trimStart()}
                            {hit ? (
                              <mark className="rounded-[2px] bg-primary/20 px-0.5 text-foreground">
                                {hit}
                              </mark>
                            ) : null}
                            {after}
                          </span>
                        </button>
                      );
                    })}
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      )}
    </nav>
  );
}
