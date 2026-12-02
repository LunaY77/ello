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

import { searchWorkspaceContents } from '../model/rg-search';
import { baseName } from '../model/syntax-highlight';

import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { useI18n } from '@/hooks/use-i18n';
import type { WorkspaceFile, WorkspaceTreeNode } from '@/lib/api';
import { cn } from '@/utils/cn';

export type CodeDrawerMode = 'files' | 'contents';

export interface CodeTreeDrawerProps {
  tree: readonly WorkspaceTreeNode[];
  files: Record<string, WorkspaceFile>;
  activeFile: string;
  mode?: CodeDrawerMode;
  onModeChange?: (mode: CodeDrawerMode) => void;
  onSelectFile: (filePath: string) => void;
  onSelectMatch?: (filePath: string, line: number) => void;
}

const DEPTH_PADDING: readonly string[] = [
  'pl-2',
  'pl-5',
  'pl-8',
  'pl-11',
  'pl-14',
];

interface TreeEntry {
  node: WorkspaceTreeNode;
  key: string;
  parentKeys: string[];
}

function annotateTree(tree: readonly WorkspaceTreeNode[]): TreeEntry[] {
  const entries: TreeEntry[] = [];
  const dirStack: { depth: number; key: string }[] = [];

  for (let idx = 0; idx < tree.length; idx += 1) {
    const node = tree[idx];
    if (!node) continue;
    while (
      dirStack.length > 0 &&
      (dirStack[dirStack.length - 1]?.depth ?? -1) >= node.depth
    ) {
      dirStack.pop();
    }
    const parentKeys = dirStack.map((item) => item.key);
    const key = node.dir
      ? `dir:${parentKeys.join('/')}/${node.dir}`
      : `file:${node.file ?? idx}`;
    entries.push({ node, key, parentKeys });
    if (node.dir) {
      dirStack.push({ depth: node.depth, key });
    }
  }
  return entries;
}

/** 右侧可折叠工作区抽屉：支持懒加载目录树（Files）与 ripgrep 契约全文搜索（Contents，大小写/全词匹配）。 */
export function CodeTreeDrawer({
  tree,
  files,
  activeFile,
  mode = 'files',
  onModeChange,
  onSelectFile,
  onSelectMatch,
}: CodeTreeDrawerProps) {
  const { t } = useI18n();
  const [internalMode, setInternalMode] = useState<CodeDrawerMode>(mode);
  const [collapsedDirs, setCollapsedDirs] = useState<Record<string, boolean>>(
    {},
  );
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

  const entries = useMemo(() => annotateTree(tree), [tree]);

  const toggleDir = (dirKey: string) => {
    const currentlyCollapsed = Boolean(collapsedDirs[dirKey]);
    if (currentlyCollapsed) {
      setLoadingDir(dirKey);
      window.setTimeout(() => {
        setCollapsedDirs((prev) => ({ ...prev, [dirKey]: false }));
        setLoadingDir((cur) => (cur === dirKey ? null : cur));
      }, 60);
    } else {
      setCollapsedDirs((prev) => ({ ...prev, [dirKey]: true }));
    }
  };

  const searchGroups = useMemo(
    () => searchWorkspaceContents(files, query, { caseSensitive, wholeWord }),
    [files, query, caseSensitive, wholeWord],
  );
  const totalHits = useMemo(
    () => searchGroups.reduce((sum, group) => sum + group.matches.length, 0),
    [searchGroups],
  );

  return (
    <nav
      aria-label={t('code.workspace')}
      className="flex w-60 shrink-0 flex-col border-l border-border bg-sidebar/60 text-xs"
    >
      {/* Files / Contents mode switch */}
      <div className="flex shrink-0 items-center gap-1 border-b border-border p-1.5">
        <div
          role="tablist"
          aria-label={t('code.workspace')}
          className="grid w-full grid-cols-2 rounded-md bg-muted/70 p-0.5"
        >
          <button
            type="button"
            role="tab"
            aria-selected={activeMode === 'files'}
            onClick={() => {
              setMode('files');
            }}
            className={cn(
              'rounded-sm py-1 text-2xs font-medium transition-colors',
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
              'rounded-sm py-1 text-2xs font-medium transition-colors',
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
        <div className="flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto p-2">
          {entries.map(({ node, key, parentKeys }) => {
            if (parentKeys.some((parentKey) => collapsedDirs[parentKey])) {
              return null;
            }
            const padClass =
              DEPTH_PADDING[Math.min(node.depth, DEPTH_PADDING.length - 1)] ??
              'pl-14';
            if (node.dir) {
              const isCollapsed = Boolean(collapsedDirs[key]);
              const isLoading = loadingDir === key;
              return (
                <button
                  key={key}
                  type="button"
                  aria-expanded={!isCollapsed}
                  onClick={() => {
                    toggleDir(key);
                  }}
                  className={cn(
                    'flex w-full items-center gap-1.5 rounded-sm py-1 pr-2 text-left text-muted-foreground transition-colors hover:bg-accent/50 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
                    padClass,
                  )}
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
                  <span className="truncate font-medium">{node.dir}</span>
                </button>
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
                {modified ? (
                  <span
                    className="size-1.5 shrink-0 rounded-full bg-success"
                    aria-label={t('cmt.agentEdits')}
                  />
                ) : null}
              </button>
            );
          })}
        </div>
      ) : (
        /* Contents full-text search (rg contract) */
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
                  className="h-7 pl-7 text-xs"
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

          <div className="min-h-0 flex-1 overflow-y-auto p-2">
            {!query.trim() ? (
              <p className="px-1 py-4 text-center text-2xs text-muted-foreground">
                {t('code.searchEmpty')}
              </p>
            ) : searchGroups.length === 0 ? (
              <p className="px-1 py-4 text-center text-2xs text-muted-foreground">
                {t('code.searchNoHits')}
              </p>
            ) : (
              <div className="space-y-2.5">
                {searchGroups.map((group) => (
                  <div key={group.file} className="space-y-0.5">
                    <div className="flex items-center gap-1.5 px-1 text-2xs font-medium text-muted-foreground">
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
                          className="flex w-full items-baseline gap-1.5 rounded-sm px-1.5 py-1 text-left font-mono text-2xs text-foreground/85 transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
                        >
                          <span className="w-6 shrink-0 text-right text-muted-foreground tabular-nums">
                            {match.line}
                          </span>
                          <span className="min-w-0 flex-1 truncate">
                            {before.trimStart()}
                            <mark className="rounded-[2px] bg-primary/20 px-0.5 text-foreground">
                              {hit}
                            </mark>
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
