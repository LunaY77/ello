import { useQueryClient } from '@tanstack/react-query';
import {
  AlertCircle,
  Columns2,
  EyeOff,
  FileDiff,
  FolderTree,
  Rows3,
  Send,
} from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import {
  isTestFile,
  type DiffScopeKind,
  type DiffViewMode,
} from '../model/diff-scopes';

import { DiffFileCard, type DiffReviewNote } from './DiffFileCard';
import { DiffFileTree } from './DiffFileTree';
import { DiffGitActions } from './DiffGitActions';

import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  queryKeys,
  useBootstrapWorktrees,
  useSession,
  useShell,
  useWorktreeGitDiff,
  useWorktreeGitStatus,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { DiffFileEntry } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

const SCOPE_OPTIONS: readonly {
  id: DiffScopeKind;
  labelKey:
    | 'diff.scopeChanges'
    | 'diff.scopeUncommitted'
    | 'diff.scopeLatestTurn'
    | 'diff.scopeTurn'
    | 'diff.scopeCommits';
}[] = [
  { id: 'changes', labelKey: 'diff.scopeChanges' },
  { id: 'uncommitted', labelKey: 'diff.scopeUncommitted' },
  { id: 'latest_turn', labelKey: 'diff.scopeLatestTurn' },
  { id: 'turn', labelKey: 'diff.scopeTurn' },
  { id: 'commits', labelKey: 'diff.scopeCommits' },
];

export interface WorkspaceDiffPanelProps {
  sessionId: string | null;
  worktreeId?: string | null;
  initialScope?: DiffScopeKind;
  initialViewMode?: DiffViewMode;
  diffsOverride?: readonly DiffFileEntry[];
  loadingOverride?: boolean;
  errorOverride?: string | null;
}

/** 5 维作用域 Diff 评审面板：直连 `GET /v1/worktrees/{wid}/git/diff` + `stage/unstage/commit/merge`，支持 Stacked/Split、隐藏测试、文件树与行级批注回传。 */
export function WorkspaceDiffPanel({
  sessionId,
  worktreeId: worktreeIdProp,
  initialScope = 'changes',
  initialViewMode = 'stacked',
  diffsOverride,
  loadingOverride = false,
  errorOverride = null,
}: WorkspaceDiffPanelProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();

  const { data: session } = useSession(sessionId);
  const bootstrapWorktrees = useBootstrapWorktrees();
  const effectiveWorktreeId =
    worktreeIdProp ?? session?.worktree_id ?? bootstrapWorktrees[0]?.id ?? null;

  const [scope, setScope] = useState<DiffScopeKind>(initialScope);
  const [turnRef, setTurnRef] = useState('');
  const [commitRef, setCommitRef] = useState('');
  const [viewMode, setViewMode] = useState<DiffViewMode>(initialViewMode);
  const [hideTests, setHideTests] = useState(false);
  const [treeOpen, setTreeOpen] = useState(false);
  const [activeFile, setActiveFile] = useState<string | null>(null);
  const [localStaged, setLocalStaged] = useState<Set<string>>(() => new Set());
  const [collapsed, setCollapsed] = useState<Record<string, boolean>>({});
  const [notes, setNotes] = useState<DiffReviewNote[]>([]);
  const [editingKey, setEditingKey] = useState<string | null>(null);
  const [draftText, setDraftText] = useState('');
  const [sending, setSending] = useState(false);

  const editorRef = useRef<HTMLTextAreaElement>(null);
  const scrollRef = useRef<HTMLDivElement>(null);

  const apiScope = useMemo(() => {
    if (scope === 'changes') return 'branch';
    if (scope === 'turn' && turnRef.trim()) return `turn:${turnRef.trim()}`;
    if (scope === 'commits' && commitRef.trim())
      return `commit:${commitRef.trim()}`;
    return scope;
  }, [commitRef, scope, turnRef]);

  const diffQuery = useWorktreeGitDiff(
    effectiveWorktreeId,
    {
      scope: apiScope,
      exclude_tests: hideTests,
      include_hunks: true,
    },
    !diffsOverride && Boolean(effectiveWorktreeId),
  );
  const statusQuery = useWorktreeGitStatus(
    effectiveWorktreeId,
    undefined,
    !diffsOverride && Boolean(effectiveWorktreeId),
  );

  useEffect(() => {
    if (editingKey) {
      editorRef.current?.focus({ preventScroll: true });
    }
  }, [editingKey]);

  const stagedFiles = useMemo(() => {
    if (diffsOverride || !statusQuery.data) return localStaged;
    return new Set((statusQuery.data.staged ?? []).map((entry) => entry.path));
  }, [diffsOverride, localStaged, statusQuery.data]);

  const rawDiffs = useMemo(
    () => diffsOverride ?? diffQuery.data?.files ?? [],
    [diffsOverride, diffQuery.data],
  );

  const hiddenTestsCount = useMemo(() => {
    if (!hideTests) return 0;
    if (!diffsOverride && diffQuery.data) {
      return diffQuery.data.excluded_test_files;
    }
    return rawDiffs.filter((item) => isTestFile(item.path)).length;
  }, [diffQuery.data, diffsOverride, hideTests, rawDiffs]);

  const diffs = useMemo(() => {
    if (!hideTests) return rawDiffs;
    return rawDiffs.filter((item) => !isTestFile(item.path));
  }, [hideTests, rawDiffs]);

  const totals = useMemo(() => {
    let added = 0;
    let deleted = 0;
    for (const diff of diffs) {
      added += diff.added;
      deleted += diff.deleted;
    }
    return { added, deleted };
  }, [diffs]);

  const noteByKey = useMemo(() => {
    const map = new Map<string, DiffReviewNote>();
    for (const note of notes) {
      map.set(note.key, note);
    }
    return map;
  }, [notes]);

  const refreshGit = async () => {
    if (!effectiveWorktreeId) return;
    await Promise.all([
      queryClient.invalidateQueries({
        queryKey: queryKeys.worktreeGitStatus(effectiveWorktreeId),
      }),
      queryClient.invalidateQueries({
        queryKey: ['worktree-git-diff', effectiveWorktreeId],
      }),
    ]);
  };

  const toggleFile = (filePath: string) => {
    setCollapsed((prev) => ({ ...prev, [filePath]: !prev[filePath] }));
  };

  const toggleStageFile = async (filePath: string) => {
    const currentlyStaged = stagedFiles.has(filePath);
    if (diffsOverride || !shell || !effectiveWorktreeId) {
      setLocalStaged((prev) => {
        const next = new Set(prev);
        if (next.has(filePath)) next.delete(filePath);
        else next.add(filePath);
        return next;
      });
      return;
    }
    try {
      if (currentlyStaged) {
        await shell.api.unstageWorktreeFiles(effectiveWorktreeId, {
          all_files: false,
          paths: [filePath],
        });
      } else {
        await shell.api.stageWorktreeFiles(effectiveWorktreeId, {
          all_files: false,
          paths: [filePath],
        });
      }
      await refreshGit();
    } catch (err) {
      toast.error(describeError(err).text);
    }
  };

  const stagedInView = useMemo(
    () => diffs.filter((d) => stagedFiles.has(d.path)).length,
    [diffs, stagedFiles],
  );
  const allStaged = diffs.length > 0 && stagedInView === diffs.length;

  const toggleStageAll = async () => {
    if (diffsOverride || !shell || !effectiveWorktreeId) {
      if (allStaged) setLocalStaged(new Set());
      else setLocalStaged(new Set(diffs.map((d) => d.path)));
      return;
    }
    try {
      if (allStaged) {
        await shell.api.unstageWorktreeFiles(effectiveWorktreeId, {
          all_files: true,
        });
      } else {
        await shell.api.stageWorktreeFiles(effectiveWorktreeId, {
          all_files: true,
        });
      }
      await refreshGit();
    } catch (err) {
      toast.error(describeError(err).text);
    }
  };

  const handleCommit = async (message: string) => {
    if (diffsOverride || !shell || !effectiveWorktreeId) {
      setLocalStaged(new Set());
      return;
    }
    await shell.api.commitWorktree(effectiveWorktreeId, {
      message,
      strip_agent_coauthors: true,
      amend: false,
      allow_empty: false,
    });
    await refreshGit();
  };

  const handleMerge = async (
    targetBranch: string,
    stripAiCoAuthors: boolean,
  ) => {
    if (diffsOverride || !shell || !effectiveWorktreeId) {
      setLocalStaged(new Set());
      return;
    }
    await shell.api.mergeWorktree(effectiveWorktreeId, {
      source_branch: targetBranch,
      strategy: 'merge',
      no_ff: false,
      strip_agent_coauthors: stripAiCoAuthors,
    });
    await refreshGit();
  };

  const handleSelectTreeFile = (filePath: string) => {
    setActiveFile(filePath);
    setCollapsed((prev) => ({ ...prev, [filePath]: false }));
    const escaped =
      typeof CSS !== 'undefined' && typeof CSS.escape === 'function'
        ? CSS.escape(filePath)
        : filePath.replace(/["\\]/g, '\\$&');
    const target = scrollRef.current?.querySelector<HTMLElement>(
      `[data-diff-file="${escaped}"]`,
    );
    if (target && typeof target.scrollIntoView === 'function') {
      target.scrollIntoView({ block: 'start', behavior: 'smooth' });
    }
  };

  const openNoteEditor = (key: string) => {
    const existing = noteByKey.get(key);
    setEditingKey(key);
    setDraftText(existing?.text ?? '');
  };

  const saveNote = (key: string, file: string, line: number) => {
    const trimmed = draftText.trim();
    if (!trimmed) return;
    setNotes((prev) => {
      const filtered = prev.filter((item) => item.key !== key);
      return [...filtered, { key, file, line, text: trimmed }];
    });
    setEditingKey(null);
    setDraftText('');
  };

  const removeNote = (key: string) => {
    setNotes((prev) => prev.filter((item) => item.key !== key));
  };

  const handleSendToChat = async () => {
    if (notes.length === 0 || sending) return;
    const formatted = notes
      .map((item) => `- \`${item.file}:L${item.line}\` ${item.text}`)
      .join('\n');

    setSending(true);
    try {
      if (sessionId && shell) {
        await shell.send(sessionId, formatted);
      } else {
        useUiStore.getState().addComposerChip('__new__', {
          id: `diff-review:${Date.now()}`,
          type: 'note',
          label: `${notes.length} ${t('diff.notesCount')}`,
        });
      }
      setNotes([]);
      setEditingKey(null);
      toast.success(t('diff.sentToChat'));
    } catch {
      toast.error(
        pick({ zh: '发送评审意见失败', en: 'Failed to send review notes' }),
      );
    } finally {
      setSending(false);
    }
  };

  const effectiveError =
    errorOverride ??
    (!diffsOverride && diffQuery.error
      ? describeError(diffQuery.error).text
      : null);
  const effectiveLoading =
    loadingOverride ||
    (!diffsOverride && diffQuery.isLoading && rawDiffs.length === 0);

  return (
    <div className="flex h-full min-h-0 flex-col bg-background">
      {/* Top 5-dimension toolbar */}
      <div className="flex shrink-0 flex-wrap items-center gap-1.5 border-b border-border px-3 py-2 text-xs">
        <select
          aria-label={t('diff.scopeLabel')}
          value={scope}
          onChange={(event) => {
            const val = event.target.value;
            if (
              val === 'changes' ||
              val === 'uncommitted' ||
              val === 'latest_turn' ||
              val === 'turn' ||
              val === 'commits'
            ) {
              setScope(val);
            }
          }}
          className="h-7 rounded-md border border-border bg-card px-2 text-xs font-medium text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          {SCOPE_OPTIONS.map((opt) => (
            <option key={opt.id} value={opt.id}>
              {t(opt.labelKey)}
            </option>
          ))}
        </select>

        {scope === 'turn' ? (
          <input
            type="text"
            aria-label={t('diff.scopeTurn')}
            value={turnRef}
            onChange={(event) => {
              setTurnRef(event.target.value);
            }}
            placeholder="turn_id…"
            className="h-7 w-32 rounded-md border border-border bg-card px-2 font-mono text-xs text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          />
        ) : null}

        {scope === 'commits' ? (
          <input
            type="text"
            aria-label={t('diff.scopeCommits')}
            value={commitRef}
            onChange={(event) => {
              setCommitRef(event.target.value);
            }}
            placeholder="commit SHA…"
            className="h-7 w-32 rounded-md border border-border bg-card px-2 font-mono text-xs text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          />
        ) : null}

        {/* Summary counts */}
        <span className="ml-0.5 font-medium text-foreground tabular-nums">
          {diffs.length} {t('diff.files')}
        </span>
        <span className="font-mono font-medium text-diff-add-fg tabular-nums">
          +{totals.added}
        </span>
        <span className="font-mono font-medium text-diff-del-fg tabular-nums">
          -{totals.deleted}
        </span>

        <span className="flex-1" />

        {/* Stacked / Split segmented switch */}
        <div
          role="group"
          aria-label={t('diff.viewStacked')}
          className="inline-flex h-7 items-center rounded-md border border-border bg-muted/60 p-0.5"
        >
          <button
            type="button"
            aria-pressed={viewMode === 'stacked'}
            onClick={() => {
              setViewMode('stacked');
            }}
            className={cn(
              'inline-flex h-6 items-center gap-1 rounded-sm px-2 text-2xs font-medium transition-colors',
              viewMode === 'stacked'
                ? 'bg-background text-foreground shadow-sm'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            <Rows3 aria-hidden className="size-3" />
            <span>{t('diff.viewStacked')}</span>
          </button>
          <button
            type="button"
            aria-pressed={viewMode === 'split'}
            onClick={() => {
              setViewMode('split');
            }}
            className={cn(
              'inline-flex h-6 items-center gap-1 rounded-sm px-2 text-2xs font-medium transition-colors',
              viewMode === 'split'
                ? 'bg-background text-foreground shadow-sm'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            <Columns2 aria-hidden className="size-3" />
            <span>{t('diff.viewSplit')}</span>
          </button>
        </div>

        {/* Hide test files toggle */}
        <Button
          type="button"
          variant={hideTests ? 'secondary' : 'ghost'}
          size="xs"
          aria-pressed={hideTests}
          onClick={() => {
            setHideTests((prev) => !prev);
          }}
          className="h-7 gap-1 px-2 text-2xs"
        >
          <EyeOff aria-hidden className="size-3" />
          <span>{t('diff.hideTests')}</span>
        </Button>

        {/* Collapsible file tree toggle */}
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              variant={treeOpen ? 'secondary' : 'ghost'}
              size="icon-xs"
              aria-pressed={treeOpen}
              aria-label={t('diff.toggleFilesTree')}
              onClick={() => {
                setTreeOpen((prev) => !prev);
              }}
            >
              <FolderTree className="size-3.5" />
            </Button>
          </TooltipTrigger>
          <TooltipContent>{t('diff.toggleFilesTree')}</TooltipContent>
        </Tooltip>

        {/* Stage / Commit / Merge controls */}
        <DiffGitActions
          stagedCount={stagedInView}
          totalCount={diffs.length}
          allStaged={allStaged}
          onToggleStageAll={() => {
            void toggleStageAll();
          }}
          onCommit={handleCommit}
          onMerge={handleMerge}
        />
      </div>

      {/* Main content area with optional collapsible right-side file tree */}
      <div className="flex min-h-0 flex-1 overflow-hidden">
        <div
          ref={scrollRef}
          className="min-h-0 min-w-0 flex-1 space-y-3 overflow-y-auto p-3"
        >
          {hiddenTestsCount > 0 ? (
            <div className="flex items-center justify-between rounded-md border border-border bg-muted/40 px-3 py-1.5 text-2xs text-muted-foreground">
              <span>{t('diff.hiddenTestsBadge', { n: hiddenTestsCount })}</span>
              <button
                type="button"
                onClick={() => {
                  setHideTests(false);
                }}
                className="text-link underline-offset-2 hover:underline"
              >
                {t('diff.hideTests')}
              </button>
            </div>
          ) : null}

          {effectiveError ? (
            <div
              role="alert"
              className="flex flex-col items-center justify-center gap-2 rounded-lg border border-destructive/30 bg-card px-4 py-10 text-center"
            >
              <AlertCircle aria-hidden className="size-5 text-destructive" />
              <p className="text-sm font-medium text-foreground">
                {t('diff.errorTitle')}
              </p>
              <p className="max-w-xs text-xs text-muted-foreground">
                {effectiveError}
              </p>
              <Button
                type="button"
                variant="outline"
                size="xs"
                onClick={() => {
                  void diffQuery.refetch();
                }}
              >
                {t('diff.errorRetry')}
              </Button>
            </div>
          ) : effectiveLoading ? (
            <div className="space-y-3" aria-busy="true">
              {[0, 1].map((idx) => (
                <div
                  key={idx}
                  className="space-y-2 rounded-lg border border-border bg-card p-3"
                >
                  <Skeleton className="h-4 w-48 animate-shimmer bg-muted" />
                  <Skeleton className="h-3.5 w-full animate-shimmer bg-muted" />
                  <Skeleton className="h-3.5 w-5/6 animate-shimmer bg-muted" />
                </div>
              ))}
            </div>
          ) : diffs.length === 0 ? (
            <div className="flex flex-col items-center justify-center gap-2 py-12 text-center">
              <FileDiff
                aria-hidden
                className="size-5 text-muted-foreground opacity-60"
              />
              <p className="text-sm font-medium text-foreground">
                {t('diff.emptyTitle')}
              </p>
              <p className="max-w-xs text-xs text-muted-foreground">
                {t('diff.emptyDesc')}
              </p>
              {hideTests ? (
                <Button
                  type="button"
                  variant="outline"
                  size="xs"
                  onClick={() => {
                    setHideTests(false);
                  }}
                >
                  {t('diff.hideTests')}
                </Button>
              ) : null}
            </div>
          ) : (
            diffs.map((diffFile, fileIdx) => (
              <DiffFileCard
                key={diffFile.path}
                diffFile={diffFile}
                fileIdx={fileIdx}
                viewMode={viewMode}
                isOpen={!collapsed[diffFile.path]}
                isStaged={stagedFiles.has(diffFile.path)}
                noteByKey={noteByKey}
                editingKey={editingKey}
                draftText={draftText}
                editorRef={editorRef}
                onToggleOpen={() => {
                  toggleFile(diffFile.path);
                }}
                onToggleStage={() => {
                  void toggleStageFile(diffFile.path);
                }}
                onOpenNoteEditor={openNoteEditor}
                onDraftChange={setDraftText}
                onSaveNote={saveNote}
                onCancelEdit={() => {
                  setEditingKey(null);
                }}
                onRemoveNote={removeNote}
              />
            ))
          )}
        </div>

        {treeOpen && diffs.length > 0 ? (
          <DiffFileTree
            diffs={diffs}
            stagedFiles={stagedFiles}
            activeFile={activeFile}
            onSelectFile={handleSelectTreeFile}
          />
        ) : null}
      </div>

      {/* Bottom sticky batch CodeComment send-back bar */}
      {notes.length > 0 ? (
        <div className="flex shrink-0 items-center gap-2 border-t border-border bg-card px-3 py-2 text-xs">
          <span className="inline-flex h-5 min-w-5 items-center justify-center rounded-full bg-primary/15 px-1.5 font-medium text-primary tabular-nums">
            {notes.length}
          </span>
          <span className="flex-1 text-muted-foreground">
            {t('diff.notesCount')}
          </span>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            disabled={sending}
            onClick={() => {
              setNotes([]);
              setEditingKey(null);
            }}
          >
            {t('common.clearAll')}
          </Button>
          <Button
            type="button"
            size="xs"
            disabled={sending}
            onClick={() => {
              void handleSendToChat();
            }}
          >
            <Send className="size-3" />
            <span>{t('diff.sendToChat')}</span>
          </Button>
        </div>
      ) : null}
    </div>
  );
}
