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
import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
} from 'react';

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

const CODE_TREE_WIDTH_STORAGE_KEY = 'ello.workbench.codeTreeWidth';
const DEFAULT_CODE_TREE_WIDTH = 228;
const MIN_CODE_TREE_WIDTH = 200;
const MAX_CODE_TREE_WIDTH = 340;

function readInitialCodeTreeWidth(): number {
  if (typeof window === 'undefined') return DEFAULT_CODE_TREE_WIDTH;
  try {
    const raw = window.localStorage.getItem(CODE_TREE_WIDTH_STORAGE_KEY);
    if (!raw) return DEFAULT_CODE_TREE_WIDTH;
    const parsed = Number.parseInt(raw, 10);
    if (Number.isFinite(parsed)) {
      return Math.max(
        MIN_CODE_TREE_WIDTH,
        Math.min(MAX_CODE_TREE_WIDTH, parsed),
      );
    }
  } catch {
    // Ignore storage failures
  }
  return DEFAULT_CODE_TREE_WIDTH;
}

function persistCodeTreeWidth(width: number): void {
  if (typeof window === 'undefined') return;
  try {
    window.localStorage.setItem(CODE_TREE_WIDTH_STORAGE_KEY, String(width));
  } catch {
    // Ignore storage failures
  }
}

export interface CodeTreeSelectOptions {
  openInNewTab?: boolean;
}

export interface CodeTreeDrawerProps {
  worktreeId: string | null;
  tree: readonly TreeNode[];
  modifiedFiles?: ReadonlySet<string>;
  fileStatuses?: ReadonlyMap<string, FileGitBadge>;
  activeFile: string;
  mode?: CodeDrawerMode;
  overlay?: boolean;
  onModeChange?: (mode: CodeDrawerMode) => void;
  onSelectFile: (filePath: string, options?: CodeTreeSelectOptions) => void;
  onSelectMatch?: (
    filePath: string,
    line: number,
    options?: CodeTreeSelectOptions,
  ) => void;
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
      const children = loadedChildren[node.path] ?? node.children;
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
 * C22 · 左置高密度 24px 可拖拽调宽目录树与全文搜索抽屉：
 * - 位于代码查看器左侧（`border-r`），与顶栏最左 `FolderTree` 按钮垂直对齐；
 * - 默认 `228px`，可拖拽范围 `200px–340px`（受限于容器 `45%`），`0ms` 跟手并持久化至 `ello.workbench.codeTreeWidth`，双击复位；
 * - 窄于 `820px` 自动切换为贴左边缘浮层抽屉（不挤压代码区宽度），点击文件后自动收起；
 * - 复用后端 `GET /v1/worktrees/{wid}/search` 全文检索。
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
  const [drawerWidth, setDrawerWidth] = useState<number>(
    readInitialCodeTreeWidth,
  );
  const [resizing, setResizing] = useState(false);
  const navRef = useRef<HTMLElement>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);

  const handleResizePointerDown = (
    event: ReactPointerEvent<HTMLDivElement>,
  ) => {
    if (event.button !== 0 || overlay) return;
    event.preventDefault();
    const handleEl = event.currentTarget;
    const navEl = navRef.current;
    const parentWidth =
      navEl?.parentElement?.getBoundingClientRect().width ?? 0;
    const maxAllowed =
      parentWidth > 0
        ? Math.max(
            MIN_CODE_TREE_WIDTH,
            Math.min(MAX_CODE_TREE_WIDTH, Math.floor(parentWidth * 0.45)),
          )
        : MAX_CODE_TREE_WIDTH;
    const startX = event.clientX;
    const startWidth = drawerWidth;
    const pointerId = event.pointerId;
    let latestWidth = startWidth;

    if (typeof handleEl.setPointerCapture === 'function') {
      try {
        handleEl.setPointerCapture(pointerId);
      } catch {
        // Ignore in synthetic test environments
      }
    }

    setResizing(true);

    const onMove = (moveEvent: PointerEvent) => {
      if (moveEvent.pointerId !== pointerId) return;
      const next = Math.max(
        MIN_CODE_TREE_WIDTH,
        Math.min(
          maxAllowed,
          Math.round(startWidth + (moveEvent.clientX - startX)),
        ),
      );
      latestWidth = next;
      if (navEl) {
        navEl.style.width = `${String(next)}px`;
      }
    };

    const onEnd = (endEvent: PointerEvent) => {
      if (endEvent.pointerId !== pointerId) return;
      if (typeof handleEl.releasePointerCapture === 'function') {
        try {
          handleEl.releasePointerCapture(pointerId);
        } catch {
          // Ignore if already released
        }
      }
      setResizing(false);
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onEnd);
      window.removeEventListener('pointercancel', onEnd);
      setDrawerWidth(latestWidth);
      persistCodeTreeWidth(latestWidth);
    };

    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onEnd);
    window.addEventListener('pointercancel', onEnd);
  };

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
      (loadedChildren[dirPath]?.length ?? 0) > 0 || node.children.length > 0;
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
      ref={navRef}
      aria-label={t('code.workspace')}
      data-testid="code-tree-drawer"
      data-drawer-layout={overlay ? 'overlay' : 'side'}
      data-drawer-side="left"
      style={
        overlay
          ? undefined
          : { width: `${String(drawerWidth)}px`, maxWidth: '45%' }
      }
      className={cn(
        'relative flex shrink-0 flex-col text-[12px] transition-none',
        overlay
          ? 'absolute inset-y-0 left-0 z-20 w-[228px] border-r border-border bg-popover shadow-md'
          : 'border-r border-border bg-sidebar/60',
      )}
    >
      {/* Compact segmented mode switch: Files | Search */}
      <div className="flex h-8 shrink-0 items-center border-b border-border px-1.5">
        <div
          role="tablist"
          aria-label={t('code.workspace')}
          className="grid h-6 w-full grid-cols-2 gap-0.5 rounded-[6px] bg-muted/80 p-0.5"
        >
          <button
            type="button"
            role="tab"
            aria-selected={activeMode === 'files'}
            onClick={() => {
              setMode('files');
            }}
            className={cn(
              'rounded-[var(--r-sm)] text-xs font-medium transition-none',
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
              'rounded-[var(--r-sm)] text-xs font-medium transition-none',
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
                  className="flex h-6 w-full shrink-0 items-center gap-1.5 rounded-[var(--r-sm)] pr-2 text-left text-xs text-muted-foreground transition-colors hover:bg-accent/50 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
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
                onClick={(event) => {
                  onSelectFile(filePath, {
                    openInNewTab: event.metaKey || event.ctrlKey,
                  });
                }}
                onAuxClick={(event) => {
                  if (event.button === 1) {
                    event.preventDefault();
                    onSelectFile(filePath, { openInNewTab: true });
                  }
                }}
                className={cn(
                  'flex h-6 w-full shrink-0 items-center gap-1.5 rounded-[var(--r-sm)] pr-2 text-left text-xs transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring',
                  active
                    ? 'bg-accent font-medium text-accent-foreground'
                    : 'text-foreground/85 hover:bg-accent/60',
                )}
              >
                <FileCode2
                  aria-hidden
                  className="size-3.5 shrink-0 text-muted-foreground"
                />
                <span className="min-w-0 flex-1 truncate font-mono text-xs">
                  {node.name || baseName(filePath)}
                </span>
                {statusBadge ? (
                  <span
                    data-git-status={statusBadge}
                    aria-label={t('cmt.agentEdits')}
                    className={cn(
                      'shrink-0 font-mono text-2xs font-medium tabular-nums',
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
                          onClick={(event) => {
                            const opts = {
                              openInNewTab: event.metaKey || event.ctrlKey,
                            };
                            if (onSelectMatch) {
                              onSelectMatch(match.file, match.line, opts);
                            } else {
                              onSelectFile(match.file, opts);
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

      {/* 右边缘 1px + 左右各 5px 隐形可拖拽调宽热区（双击恢复 228px） */}
      {!overlay ? (
        <div
          role="separator"
          aria-orientation="vertical"
          aria-label={t('code.toggleTree')}
          data-testid="code-tree-resize-handle"
          onPointerDown={handleResizePointerDown}
          onDoubleClick={() => {
            setDrawerWidth(DEFAULT_CODE_TREE_WIDTH);
            persistCodeTreeWidth(DEFAULT_CODE_TREE_WIDTH);
            if (navRef.current) {
              navRef.current.style.width = `${String(DEFAULT_CODE_TREE_WIDTH)}px`;
            }
          }}
          className={cn(
            'absolute inset-y-0 -right-[5px] z-20 w-[10px] cursor-col-resize select-none',
            resizing && 'bg-ring/15',
          )}
        />
      ) : null}
    </nav>
  );
}
