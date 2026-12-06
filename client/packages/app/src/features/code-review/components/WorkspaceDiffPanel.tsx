import { useQueryClient } from '@tanstack/react-query';
import {
  AlertCircle,
  AlertTriangle,
  Check,
  Columns2,
  EyeOff,
  FileDiff,
  FolderGit2,
  FolderTree,
  GitBranch,
  GitCommitHorizontal,
  RefreshCw,
  Rows3,
  Send,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from 'react';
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
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Skeleton } from '@/components/ui/skeleton';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  queryKeys,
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

function isEditableElement(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  const tag = target.tagName;
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true;
  if (target.isContentEditable) return true;
  return Boolean(target.closest('[contenteditable="true"]'));
}

export interface WorkspaceDiffPanelProps {
  sessionId: string | null;
  worktreeId?: string | null;
  branchOverride?: string;
  initialScope?: DiffScopeKind;
  initialViewMode?: DiffViewMode;
  initialTreeOpen?: boolean;
  initialCommitDraft?: string;
  diffsOverride?: readonly DiffFileEntry[];
  stagedPathsOverride?: readonly string[];
  loadingOverride?: boolean;
  errorOverride?: string | null;
  commitErrorOverride?: string | null;
  onBindWorktree?: () => void;
  onCommitOverride?: (message: string) => Promise<void> | void;
}

/**
 * C25 · 代码变更审查 Changes / Source Control（严格 MVP）：
 * - 沿用 diff@9.0.0（零新增 npm 包），移除了错仓兜底（未绑定 Worktree 时显安静空态）
 * - 24px 分组变更树（Staged/Unstaged/Untracked）+ hover 真原位互换微钮 + Discard 确认框默认聚焦 Cancel
 * - 行内/并排切换 + 动态 ch 行号槽 + 面板聚焦作用域 n/p 跳 Hunk
 * - 底部紧凑手动 Commit 区（宽锁 loading 态 + 冲突/409 RUN_ACTIVE 保留草稿不清空）
 */
export function WorkspaceDiffPanel({
  sessionId,
  worktreeId: worktreeIdProp,
  branchOverride,
  initialScope = 'changes',
  initialViewMode = 'stacked',
  initialTreeOpen = false,
  initialCommitDraft = '',
  diffsOverride,
  stagedPathsOverride,
  loadingOverride = false,
  errorOverride = null,
  commitErrorOverride = null,
  onBindWorktree,
  onCommitOverride,
}: WorkspaceDiffPanelProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();

  const { data: session } = useSession(sessionId);
  // No cross-repo fallback: unbound session stays null and renders quiet empty state.
  const effectiveWorktreeId = worktreeIdProp ?? session?.worktree_id ?? null;

  const [scope, setScope] = useState<DiffScopeKind>(initialScope);
  const [turnRef, setTurnRef] = useState('');
  const [commitRef, setCommitRef] = useState('');
  const [viewMode, setViewMode] = useState<DiffViewMode>(initialViewMode);
  const [hideTests, setHideTests] = useState(false);
  const [treeOpen, setTreeOpen] = useState(initialTreeOpen);
  const [activeFile, setActiveFile] = useState<string | null>(null);
  const [activeHunkKey, setActiveHunkKey] = useState<string | null>(null);
  const [localStaged, setLocalStaged] = useState<Set<string>>(
    () => new Set(stagedPathsOverride ?? []),
  );
  const [localDiscarded, setLocalDiscarded] = useState<Set<string>>(
    () => new Set(),
  );
  const [collapsed, setCollapsed] = useState<Record<string, boolean>>({});
  const [notes, setNotes] = useState<DiffReviewNote[]>([]);
  const [editingKey, setEditingKey] = useState<string | null>(null);
  const [draftText, setDraftText] = useState('');
  const [sending, setSending] = useState(false);

  // Bottom compact manual Commit section state
  const [commitDraft, setCommitDraft] = useState(initialCommitDraft);
  const [stageAllOnCommit, setStageAllOnCommit] = useState(false);
  const [committing, setCommitting] = useState(false);
  const [commitError, setCommitError] = useState<string | null>(
    commitErrorOverride,
  );
  const [commitHasConflict, setCommitHasConflict] = useState(
    Boolean(commitErrorOverride && /conflict|冲突/i.test(commitErrorOverride)),
  );

  // File-level Discard confirm dialog state (defaults focus to Cancel)
  const [pendingDiscardPath, setPendingDiscardPath] = useState<string | null>(
    null,
  );
  const [discarding, setDiscarding] = useState(false);
  const cancelDiscardBtnRef = useRef<HTMLButtonElement>(null);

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

  const untrackedFiles = useMemo(() => {
    if (diffsOverride || !statusQuery.data) return new Set<string>();
    return new Set(statusQuery.data.untracked ?? []);
  }, [diffsOverride, statusQuery.data]);

  const rawDiffs = useMemo(() => {
    const base = diffsOverride ?? diffQuery.data?.files ?? [];
    if (localDiscarded.size === 0) return base;
    return base.filter((entry) => !localDiscarded.has(entry.path));
  }, [diffQuery.data, diffsOverride, localDiscarded]);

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

  const allHunks = useMemo(() => {
    const list: { key: string; filePath: string }[] = [];
    for (const diff of diffs) {
      const hunks = diff.hunks ?? [];
      hunks.forEach((_hunk, idx) => {
        list.push({
          key: `${diff.path}::hunk:${idx}`,
          filePath: diff.path,
        });
      });
    }
    return list;
  }, [diffs]);

  const currentBranch =
    branchOverride ??
    statusQuery.data?.branch ??
    pick({ zh: '未检出分支', en: 'detached' });

  const refreshGit = useCallback(async () => {
    if (!effectiveWorktreeId) return;
    await Promise.all([
      queryClient.invalidateQueries({
        queryKey: queryKeys.worktreeGitStatus(effectiveWorktreeId),
      }),
      queryClient.invalidateQueries({
        queryKey: ['worktree', effectiveWorktreeId, 'git', 'diff'],
      }),
    ]);
  }, [effectiveWorktreeId, queryClient]);

  const handleBindWorktree = () => {
    if (onBindWorktree) {
      onBindWorktree();
      return;
    }
    useUiStore.getState().openLauncher();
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

  const confirmDiscardFile = async () => {
    if (!pendingDiscardPath || discarding) return;
    const targetPath = pendingDiscardPath;
    if (diffsOverride || !shell || !effectiveWorktreeId) {
      setLocalDiscarded((prev) => new Set(prev).add(targetPath));
      setLocalStaged((prev) => {
        const next = new Set(prev);
        next.delete(targetPath);
        return next;
      });
      setPendingDiscardPath(null);
      toast.success(
        pick({
          zh: `已丢弃 ${targetPath} 的未提交更改`,
          en: `Discarded changes in ${targetPath}`,
        }),
      );
      return;
    }
    setDiscarding(true);
    try {
      await shell.api.discardWorktreeFiles(effectiveWorktreeId, {
        paths: [targetPath],
      });
      await refreshGit();
      setPendingDiscardPath(null);
      toast.success(
        pick({
          zh: `已丢弃 ${targetPath} 的未提交更改`,
          en: `Discarded changes in ${targetPath}`,
        }),
      );
    } catch (err) {
      toast.error(describeError(err).text);
    } finally {
      setDiscarding(false);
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
    if (onCommitOverride) {
      await onCommitOverride(message);
      return;
    }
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

  const submitBottomCommit = async () => {
    const trimmed = commitDraft.trim();
    if (!trimmed || committing) return;
    if (stagedInView === 0 && !stageAllOnCommit) return;

    setCommitting(true);
    setCommitError(null);
    setCommitHasConflict(false);
    try {
      if (stagedInView === 0 && stageAllOnCommit) {
        if (diffsOverride || !shell || !effectiveWorktreeId) {
          setLocalStaged(new Set(diffs.map((d) => d.path)));
        } else {
          await shell.api.stageWorktreeFiles(effectiveWorktreeId, {
            all_files: true,
          });
        }
      }
      await handleCommit(trimmed);
      const count = stagedInView > 0 ? stagedInView : diffs.length;
      toast.success(t('diff.committedToast', { n: count }));
      setCommitDraft('');
      setCommitError(null);
      setCommitHasConflict(false);
    } catch (err) {
      // Preserve commitDraft untouched on conflict / 409 RUN_ACTIVE / permission error
      const desc = describeError(err);
      const combined =
        desc.detail && desc.detail !== desc.text
          ? `${desc.text} (${desc.detail})`
          : desc.text;
      setCommitError(combined);
      setCommitHasConflict(/conflict|冲突|merge/i.test(combined));
    } finally {
      setCommitting(false);
    }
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

  const jumpHunk = useCallback(
    (delta: 1 | -1) => {
      if (allHunks.length === 0) return;
      const currentIdx = activeHunkKey
        ? allHunks.findIndex((h) => h.key === activeHunkKey)
        : -1;
      const nextIdx =
        currentIdx === -1
          ? delta === 1
            ? 0
            : allHunks.length - 1
          : (currentIdx + delta + allHunks.length) % allHunks.length;
      const targetHunk = allHunks[nextIdx];
      if (!targetHunk) return;

      setActiveHunkKey(targetHunk.key);
      setActiveFile(targetHunk.filePath);
      setCollapsed((prev) => ({ ...prev, [targetHunk.filePath]: false }));

      requestAnimationFrame(() => {
        const escaped =
          typeof CSS !== 'undefined' && typeof CSS.escape === 'function'
            ? CSS.escape(targetHunk.key)
            : targetHunk.key.replace(/["\\]/g, '\\$&');
        const el = scrollRef.current?.querySelector<HTMLElement>(
          `[data-diff-hunk="${escaped}"]`,
        );
        if (el && typeof el.scrollIntoView === 'function') {
          el.scrollIntoView({ block: 'nearest', behavior: 'smooth' });
        }
      });
    },
    [activeHunkKey, allHunks],
  );

  const handlePanelKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.metaKey || event.ctrlKey || event.altKey) return;
    if (isEditableElement(event.target)) return;
    if (event.key === 'n') {
      event.preventDefault();
      jumpHunk(1);
    } else if (event.key === 'p') {
      event.preventDefault();
      jumpHunk(-1);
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
    (!diffsOverride &&
      Boolean(effectiveWorktreeId) &&
      diffQuery.isLoading &&
      rawDiffs.length === 0);

  // Quiet empty state when session has no bound working directory (no cross-repo fallback).
  if (
    !diffsOverride &&
    !effectiveWorktreeId &&
    !loadingOverride &&
    !errorOverride
  ) {
    return (
      <div
        data-testid="diff-panel-unbound"
        className="flex h-full min-h-0 flex-col items-center justify-center gap-3 bg-card p-6 text-center"
      >
        <div className="inline-grid size-10 place-items-center rounded-lg border border-border bg-muted/40 text-muted-foreground">
          <FolderGit2 aria-hidden className="size-5" />
        </div>
        <div className="space-y-1">
          <p className="text-sm font-medium text-foreground">
            {pick({
              zh: '当前会话未绑定工作目录',
              en: 'No working directory bound to this session',
            })}
          </p>
          <p className="text-xs text-muted-foreground">
            {pick({
              zh: '绑定工作目录后可查看 Git 变更、暂存文件并手动提交',
              en: 'Bind a working directory to review Git changes, stage files, and commit',
            })}
          </p>
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={handleBindWorktree}
        >
          {pick({ zh: '绑定工作目录', en: 'Bind working directory' })}
        </Button>
      </div>
    );
  }

  const canCommitBottom =
    Boolean(commitDraft.trim()) &&
    diffs.length > 0 &&
    (stagedInView > 0 || stageAllOnCommit);

  return (
    <div
      tabIndex={-1}
      onKeyDown={handlePanelKeyDown}
      data-testid="workspace-diff-panel"
      className="flex h-full min-h-0 flex-col bg-background outline-none"
    >
      {/* Top 5-dimension toolbar */}
      <div className="flex shrink-0 flex-wrap items-center gap-1.5 border-b border-border px-3 py-2 text-xs">
        <Select
          value={scope}
          onValueChange={(val) => {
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
        >
          <SelectTrigger
            size="sm"
            aria-label={t('diff.scopeLabel')}
            className="h-7 min-w-28 bg-card font-medium"
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {SCOPE_OPTIONS.map((opt) => (
              <SelectItem key={opt.id} value={opt.id} className="text-xs">
                {t(opt.labelKey)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>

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

        {/* Summary counts (suppressed when diff failed to load) */}
        {!effectiveError ? (
          <>
            <span className="ml-0.5 font-medium text-foreground tabular-nums">
              {diffs.length} {t('diff.files')}
            </span>
            <span className="font-mono font-medium text-diff-add-fg tabular-nums">
              +{totals.added}
            </span>
            <span className="font-mono font-medium text-diff-del-fg tabular-nums">
              -{totals.deleted}
            </span>
          </>
        ) : null}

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
                ? 'bg-background text-foreground'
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
                ? 'bg-background text-foreground'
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
          stagedCount={effectiveError ? 0 : stagedInView}
          totalCount={effectiveError ? 0 : diffs.length}
          allStaged={!effectiveError && allStaged}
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
                activeHunkKey={activeHunkKey}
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
                onRequestDiscard={() => {
                  setPendingDiscardPath(diffFile.path);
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
            untrackedFiles={untrackedFiles}
            activeFile={activeFile}
            onSelectFile={handleSelectTreeFile}
            onToggleStageFile={(filePath) => {
              void toggleStageFile(filePath);
            }}
            onRequestDiscardFile={(filePath) => {
              setPendingDiscardPath(filePath);
            }}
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
            loading={sending}
            onClick={() => {
              void handleSendToChat();
            }}
          >
            <Send className="size-3" />
            <span>{t('diff.sendToChat')}</span>
          </Button>
        </div>
      ) : null}

      {/* Bottom compact manual Commit box (strict MVP — no AI draft; hidden on diff load error) */}
      {!effectiveError ? (
        <form
          data-testid="diff-commit-footer"
          onSubmit={(event) => {
            event.preventDefault();
            void submitBottomCommit();
          }}
          className="shrink-0 space-y-2 border-t border-border bg-card p-2.5"
        >
          {/* Branch micro-bar */}
          <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground">
            <div className="flex min-w-0 items-center gap-1.5">
              <GitBranch aria-hidden className="size-3 shrink-0" />
              <span className="truncate font-mono text-foreground">
                {currentBranch}
              </span>
              <span className="font-mono tabular-nums">
                ({stagedInView}/{diffs.length}{' '}
                {pick({ zh: '已暂存', en: 'staged' })})
              </span>
            </div>

            <button
              type="button"
              role="checkbox"
              aria-checked={stageAllOnCommit}
              onClick={() => {
                setStageAllOnCommit((prev) => !prev);
              }}
              className="inline-flex items-center gap-1.5 rounded-[5px] px-1 py-0.5 text-[11px] text-muted-foreground transition-colors hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring"
            >
              <span
                className={cn(
                  'grid size-3.5 shrink-0 place-items-center rounded-[3px] border transition-colors',
                  stageAllOnCommit
                    ? 'border-transparent bg-primary text-primary-foreground'
                    : 'border-muted-foreground/60 bg-transparent text-transparent',
                )}
              >
                <Check aria-hidden className="size-2.5 stroke-[2.5]" />
              </span>
              <span>{pick({ zh: '提交时暂存全部', en: 'Stage all' })}</span>
            </button>
          </div>

          {/* Inline persistent error banner (preserves commitDraft on failure) */}
          {commitError ? (
            <div
              role="alert"
              data-testid="diff-commit-error"
              className="flex items-start gap-2 rounded-md border border-destructive/30 bg-destructive/8 px-2.5 py-2 text-xs text-foreground"
            >
              <AlertTriangle
                aria-hidden
                className="mt-0.5 size-3.5 shrink-0 text-destructive"
              />
              <div className="min-w-0 flex-1 space-y-1.5">
                <p className="text-xs leading-snug break-words">
                  {commitError}
                </p>
                <div className="flex flex-wrap items-center gap-1.5">
                  <Button
                    type="button"
                    variant="outline"
                    size="xs"
                    onClick={() => {
                      void submitBottomCommit();
                    }}
                  >
                    <RefreshCw aria-hidden className="size-3" />
                    <span>{pick({ zh: '重试', en: 'Retry' })}</span>
                  </Button>
                  {commitHasConflict ? (
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      onClick={() => {
                        setScope('uncommitted');
                        setTreeOpen(true);
                      }}
                    >
                      <span>
                        {pick({ zh: '查看冲突', en: 'View conflicts' })}
                      </span>
                    </Button>
                  ) : null}
                </div>
              </div>
            </div>
          ) : null}

          {/* Commit summary input + width-locked loading Commit button */}
          <div className="flex items-center gap-1.5">
            <Input
              aria-label={t('diff.commitTitle')}
              value={commitDraft}
              onChange={(event) => {
                setCommitDraft(event.target.value);
              }}
              placeholder={t('diff.commitPh')}
              className="h-7 min-w-0 flex-1 border-border bg-background text-xs hover:border-[var(--input)]"
            />
            <Button
              type="submit"
              size="sm"
              loading={committing}
              disabled={!canCommitBottom}
              className="h-7 shrink-0"
            >
              <GitCommitHorizontal aria-hidden className="size-3.5" />
              <span>{t('diff.commitBtn')}</span>
            </Button>
          </div>
        </form>
      ) : null}

      {/* File-level Discard confirmation Dialog (auto-focuses Cancel to prevent data loss) */}
      <Dialog
        open={pendingDiscardPath !== null}
        onOpenChange={(open) => {
          if (!open && !discarding) setPendingDiscardPath(null);
        }}
      >
        <DialogContent
          showCloseButton={false}
          onOpenAutoFocus={(event) => {
            event.preventDefault();
            cancelDiscardBtnRef.current?.focus();
          }}
          className="sm:max-w-md"
        >
          <DialogHeader>
            <DialogTitle>
              {pick({
                zh: '确认丢弃未提交更改？',
                en: 'Discard uncommitted changes?',
              })}
            </DialogTitle>
            <DialogDescription>
              {pick({
                zh: `此操作将永久还原 ${pendingDiscardPath ?? ''} 的本地修改，无法撤销。`,
                en: `This will permanently revert local changes in ${pendingDiscardPath ?? ''} and cannot be undone.`,
              })}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              ref={cancelDiscardBtnRef}
              type="button"
              variant="outline"
              size="sm"
              disabled={discarding}
              onClick={() => {
                setPendingDiscardPath(null);
              }}
            >
              {t('common.cancel')}
            </Button>
            <Button
              type="button"
              variant="destructive"
              size="sm"
              loading={discarding}
              onClick={() => {
                void confirmDiscardFile();
              }}
            >
              {pick({ zh: '丢弃更改', en: 'Discard' })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
