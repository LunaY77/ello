import { useQueryClient } from '@tanstack/react-query';
import {
  Check,
  ChevronRight,
  Copy,
  FileCode2,
  FolderGit2,
  FolderTree,
  MessageSquare,
  Quote,
  RefreshCw,
  Search,
} from 'lucide-react';
import {
  Fragment,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import { toast } from 'sonner';

import {
  baseName,
  formatLineRange,
  tokenizeLine,
  type TokenKind,
} from '../model/syntax-highlight';

import { InlineCommentEditor, SavedCommentCard } from './CodeCommentCard';
import {
  CodeTreeDrawer,
  type CodeDrawerMode,
  type FileGitBadge,
} from './CodeTreeDrawer';

import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  queryKeys,
  useBootstrapWorktrees,
  useBots,
  useCodeComments,
  useResolvedWorkspaceFile,
  useSession,
  useShell,
  useWorktreeGitDiff,
  useWorktreeGitStatus,
  useWorktreeTree,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { CodeComment } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { isMac } from '@/lib/platform';
import { getComposerDraftsActions } from '@/store/composer-drafts';
import {
  useCodeFlash,
  useCodeTreeOpen,
  useWorkbenchActions,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

const NARROW_DRAWER_BREAKPOINT_PX = 480;
const VIRTUALIZE_LINE_THRESHOLD = 500;
const CODE_ROW_HEIGHT_PX = 20;
const VIRTUAL_OVERSCAN_ROWS = 30;

const TOKEN_CLASSES: Record<TokenKind, string> = {
  plain: 'text-foreground',
  kw: 'text-hl-kw',
  str: 'text-hl-str',
  fn: 'text-hl-fn',
  cls: 'text-hl-cls',
  com: 'text-muted-foreground italic',
  num: 'text-hl-num',
};

interface LineSelection {
  anchor: number;
  focus: number;
}

interface EditingRange {
  start: number;
  end: number;
}

export interface CodeBrowserPanelProps {
  file: string;
  sessionId: string | null;
  worktreeId?: string | null;
  onBindWorktree?: () => void;
  /** 点击左侧文件树或全文搜索命中时的导航回调（默认原地更新当前代码 SpaceTab，按住 ⌘/中键新开标签，.html 直开内置浏览器）。 */
  onNavigateFile?: (
    filePath: string,
    options?: { line?: number; openInNewTab?: boolean },
  ) => void;
}

function collapseBreadcrumb(filePath: string): string[] {
  const parts = filePath.split('/').filter(Boolean);
  if (parts.length <= 4) return parts;
  const first = parts[0] ?? '';
  const secondLast = parts[parts.length - 2] ?? '';
  const last = parts[parts.length - 1] ?? '';
  return [first, '…', secondLast, last];
}

function toGitBadge(status: string | undefined): FileGitBadge {
  const normalized = (status ?? '').toLowerCase();
  if (
    normalized === 'added' ||
    normalized === 'a' ||
    normalized === 'untracked'
  ) {
    return 'A';
  }
  if (normalized === 'deleted' || normalized === 'd') {
    return 'D';
  }
  return 'M';
}

/**
 * C22 · 代码浏览器（严格只读 MVP）：
 * - 移除错仓兜底：未绑定工作目录时渲染安静空态并提供单枚「绑定工作目录」入口
 * - 单行 32px 路径面包屑（左抽屉开关 + 过长中段折叠 + 复制路径/全文搜索/刷新）
 * - 动态 ch 行号槽 + whitespace-pre 横向可滚 + 自由拖拽/Shift 选行 + 浮动批注/引用条
 * - 窄右栏（< 460px）目录树自动切换为顶部覆盖层
 */
export function CodeBrowserPanel({
  file,
  sessionId,
  worktreeId: worktreeIdProp,
  onBindWorktree,
  onNavigateFile,
}: CodeBrowserPanelProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();

  const { data: session } = useSession(sessionId);
  const { bots } = useBots({ include_paused: true });
  const bootstrapWorktrees = useBootstrapWorktrees();
  const resolvedFallbackWorktreeId = useMemo(() => {
    if (session?.worktree_id) return session.worktree_id;
    const findPrimaryForProject = (projectId: string | null | undefined) => {
      if (!projectId) return null;
      const projectWts = bootstrapWorktrees.filter(
        (wt) => wt.project_id === projectId,
      );
      const primary = projectWts.find((wt) => wt.is_primary) ?? projectWts[0];
      return primary?.id ?? null;
    };
    const fromSessionProject = findPrimaryForProject(session?.project_id);
    if (fromSessionProject) return fromSessionProject;
    const sessionBot = session?.bot_id
      ? bots.find((b) => b.id === session.bot_id)
      : undefined;
    const fromBotProject = findPrimaryForProject(sessionBot?.project_ids[0]);
    return fromBotProject ?? null;
  }, [
    bootstrapWorktrees,
    bots,
    session?.bot_id,
    session?.project_id,
    session?.worktree_id,
  ]);
  const effectiveWorktreeId =
    worktreeIdProp !== undefined ? worktreeIdProp : resolvedFallbackWorktreeId;

  const fileQuery = useResolvedWorkspaceFile(effectiveWorktreeId, file);
  const displayFilePath = fileQuery.resolvedPath || file;
  const activeWorktreeId = fileQuery.resolvedWorktreeId ?? effectiveWorktreeId;
  const treeQuery = useWorktreeTree(activeWorktreeId);
  const statusQuery = useWorktreeGitStatus(activeWorktreeId);
  const fileDiffQuery = useWorktreeGitDiff(
    activeWorktreeId,
    { path: displayFilePath, include_hunks: true },
    Boolean(activeWorktreeId && displayFilePath && !fileQuery.isReadOnlyLocal),
  );
  const commentsQuery = useCodeComments(
    {
      session_id: sessionId ?? undefined,
      worktree_id: activeWorktreeId ?? undefined,
    },
    Boolean(activeWorktreeId || sessionId),
  );

  const codeTreeOpen = useCodeTreeOpen();
  const toggleCodeTree = useWorkbenchActions().toggleCodeTree;
  const setCodeTreeOpen = useWorkbenchActions().setCodeTreeOpen;
  const openPanelTab = useWorkbenchActions().openPanelTab;
  const codeFlash = useCodeFlash();
  const setCodeFlash = useWorkbenchActions().setCodeFlash;

  const [drawerMode, setDrawerMode] = useState<CodeDrawerMode>('files');
  const [selection, setSelection] = useState<LineSelection | null>(null);
  const [isDragging, setIsDragging] = useState(false);
  const [editing, setEditing] = useState<EditingRange | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [deletingId, setDeletingId] = useState<string | null>(null);
  const [copiedPath, setCopiedPath] = useState(false);
  const [panelWidth, setPanelWidth] = useState(0);
  const [scrollTop, setScrollTop] = useState(0);
  const [flashingRange, setFlashingRange] = useState<{
    start: number;
    end: number;
  } | null>(null);

  const rootRef = useRef<HTMLDivElement>(null);
  const dragAnchorRef = useRef<number | null>(null);
  const scrollContainerRef = useRef<HTMLDivElement>(null);

  const workspaceFile = fileQuery.data ?? null;
  const activeSessionKey = sessionId ?? '__new__';
  const modKey = isMac() ? '⌘' : 'Ctrl+';

  // Observe panel width for narrow overlay drawer (< 460px), with zero-size early exit.
  useEffect(() => {
    const el = rootRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver((entries) => {
      const rect = entries[0]?.contentRect;
      if (!rect || rect.width === 0 || rect.height === 0) return;
      setPanelWidth(Math.floor(rect.width));
    });
    ro.observe(el);
    return () => {
      ro.disconnect();
    };
  }, []);

  // Reset selection & editor when switching file.
  useEffect(() => {
    setSelection(null);
    setEditing(null);
    setIsDragging(false);
    dragAnchorRef.current = null;
  }, [file]);

  // Listen pointerup on window to avoid stuck drag selection.
  useEffect(() => {
    if (!isDragging) return;
    const handlePointerUp = () => {
      setIsDragging(false);
      dragAnchorRef.current = null;
    };
    window.addEventListener('pointerup', handlePointerUp);
    window.addEventListener('pointercancel', handlePointerUp);
    return () => {
      window.removeEventListener('pointerup', handlePointerUp);
      window.removeEventListener('pointercancel', handlePointerUp);
    };
  }, [isDragging]);

  const lines = useMemo(() => {
    if (!workspaceFile || workspaceFile.content === null) return [];
    return workspaceFile.content.replace(/\n$/, '').split('\n');
  }, [workspaceFile]);

  const shouldVirtualize = lines.length > VIRTUALIZE_LINE_THRESHOLD;

  // Scroll & flash target lines when jumped from Composer note chip, terminal link, or search.
  // Wait until file content is loaded so newly-opened tabs never consume codeFlash before DOM lines mount.
  useEffect(() => {
    if (
      !codeFlash ||
      (codeFlash.file !== file && codeFlash.file !== displayFilePath)
    ) {
      return;
    }
    if (!workspaceFile || workspaceFile.is_binary || lines.length === 0) return;
    const range = {
      start: Math.min(codeFlash.start, codeFlash.end),
      end: Math.max(codeFlash.start, codeFlash.end),
    };
    setFlashingRange(range);
    setCodeFlash(null);

    const container = scrollContainerRef.current;
    if (container && shouldVirtualize) {
      const targetTop = Math.max(0, (range.start - 5) * CODE_ROW_HEIGHT_PX);
      container.scrollTop = targetTop;
      setScrollTop(targetTop);
    }

    const scrollTargetRow = () => {
      const row = scrollContainerRef.current?.querySelector<HTMLElement>(
        `.code-line[data-line="${range.start}"]`,
      );
      if (row && typeof row.scrollIntoView === 'function') {
        row.scrollIntoView({ block: 'center', behavior: 'smooth' });
      }
    };
    scrollTargetRow();
    const rafId = window.requestAnimationFrame(scrollTargetRow);

    const timer = window.setTimeout(() => {
      setFlashingRange(null);
    }, 1400);
    return () => {
      window.cancelAnimationFrame(rafId);
      window.clearTimeout(timer);
    };
  }, [
    codeFlash,
    displayFilePath,
    file,
    lines.length,
    setCodeFlash,
    shouldVirtualize,
    workspaceFile,
  ]);

  const gutterCh = useMemo(
    () => Math.max(3, String(Math.max(1, lines.length)).length),
    [lines.length],
  );
  const virtualWindow = useMemo(() => {
    if (!shouldVirtualize) {
      return { startIdx: 0, endIdx: lines.length, topPad: 0, bottomPad: 0 };
    }
    const viewportHeight = scrollContainerRef.current?.clientHeight || 600;
    const startIdx = Math.max(
      0,
      Math.floor(scrollTop / CODE_ROW_HEIGHT_PX) - VIRTUAL_OVERSCAN_ROWS,
    );
    const endIdx = Math.min(
      lines.length,
      Math.ceil((scrollTop + viewportHeight) / CODE_ROW_HEIGHT_PX) +
        VIRTUAL_OVERSCAN_ROWS,
    );
    return {
      startIdx,
      endIdx,
      topPad: startIdx * CODE_ROW_HEIGHT_PX,
      bottomPad: (lines.length - endIdx) * CODE_ROW_HEIGHT_PX,
    };
  }, [lines.length, scrollTop, shouldVirtualize]);

  const fileStatuses = useMemo(() => {
    const map = new Map<string, FileGitBadge>();
    const st = statusQuery.data;
    if (!st) return map;
    for (const item of st.staged ?? []) {
      map.set(item.path, toGitBadge(item.status));
    }
    for (const item of st.unstaged ?? []) {
      map.set(item.path, toGitBadge(item.status));
    }
    for (const untrackedPath of st.untracked ?? []) {
      if (!map.has(untrackedPath)) {
        map.set(untrackedPath, 'A');
      }
    }
    return map;
  }, [statusQuery.data]);

  const modifiedFiles = useMemo(
    () => new Set<string>(fileStatuses.keys()),
    [fileStatuses],
  );

  const modifiedLineSet = useMemo(() => {
    const set = new Set<number>();
    const entry = fileDiffQuery.data?.files?.find((f) => f.path === file);
    if (!entry) return set;
    for (const hunk of entry.hunks ?? []) {
      for (const line of hunk.lines ?? []) {
        if (line.kind === 'add' && typeof line.new_line === 'number') {
          set.add(line.new_line);
        }
      }
    }
    return set;
  }, [fileDiffQuery.data, file]);

  const commentsByEndLine = useMemo(() => {
    const map = new Map<number, CodeComment[]>();
    for (const comment of commentsQuery.comments) {
      if (comment.file_path !== file) continue;
      if (sessionId && comment.session_id !== sessionId) continue;
      const bucket = map.get(comment.end_line) ?? [];
      bucket.push(comment);
      map.set(comment.end_line, bucket);
    }
    return map;
  }, [commentsQuery.comments, file, sessionId]);

  const selBounds = useMemo(() => {
    if (!selection) return null;
    return {
      lo: Math.min(selection.anchor, selection.focus),
      hi: Math.max(selection.anchor, selection.focus),
    };
  }, [selection]);

  const handleRefresh = useCallback(async () => {
    await Promise.all([
      fileQuery.refetch(),
      treeQuery.refetch(),
      statusQuery.refetch(),
      commentsQuery.refetch(),
    ]);
  }, [commentsQuery, fileQuery, statusQuery, treeQuery]);

  const handleCopyPath = useCallback(async () => {
    try {
      await navigator.clipboard.writeText(file);
      setCopiedPath(true);
      toast.success(pick({ zh: '已复制文件路径', en: 'File path copied' }));
      window.setTimeout(() => {
        setCopiedPath(false);
      }, 1400);
    } catch {
      toast.error(pick({ zh: '复制路径失败', en: 'Failed to copy path' }));
    }
  }, [file, pick]);

  const handleBindWorktree = useCallback(() => {
    if (onBindWorktree) {
      onBindWorktree();
      return;
    }
    const trigger = document.querySelector<HTMLElement>(
      '[data-testid="composer-worktree-trigger"], [data-testid="composer-add-project"], [data-testid="composer-worktree-picker"], [data-composer-worktree-trigger]',
    );
    if (trigger) {
      trigger.click();
      return;
    }
    window.dispatchEvent(new CustomEvent('ello:open-worktree-picker'));
  }, [onBindWorktree]);

  const handleQuoteSelection = useCallback(() => {
    if (!selBounds) return;
    const range = formatLineRange(selBounds.lo, selBounds.hi);
    getComposerDraftsActions().addComposerChip(activeSessionKey, {
      id: `file:${file}#L${range}`,
      type: 'file',
      label: `@${baseName(file)}#L${range}`,
    });
    setSelection(null);
    toast.success(t('cmt.quoted'));
  }, [activeSessionKey, file, selBounds, t]);

  const handleStartComment = useCallback(() => {
    if (!selBounds) return;
    setEditing({ start: selBounds.lo, end: selBounds.hi });
  }, [selBounds]);

  const handleSaveComment = useCallback(
    async (text: string) => {
      if (!editing || !shell || !effectiveWorktreeId || submitting) return;
      setSubmitting(true);
      try {
        await shell.api.createCodeComment({
          session_id: sessionId ?? activeSessionKey,
          worktree_id: effectiveWorktreeId,
          project_id: session?.project_id ?? null,
          file_path: file,
          side: 'file',
          start_line: editing.start,
          end_line: editing.end,
          body: text,
        });
        const range = formatLineRange(editing.start, editing.end);
        getComposerDraftsActions().addComposerChip(activeSessionKey, {
          id: `note:${file}#L${range}`,
          type: 'note',
          label: `${baseName(file)}#L${range}`,
        });
        await queryClient.invalidateQueries({
          queryKey: queryKeys.codeCommentsRoot(),
        });
        setEditing(null);
        setSelection(null);
        toast.success(t('cmt.saved'));
      } catch (err) {
        toast.error(describeError(err).text);
      } finally {
        setSubmitting(false);
      }
    },
    [
      activeSessionKey,
      editing,
      effectiveWorktreeId,
      file,
      queryClient,
      session?.project_id,
      sessionId,
      shell,
      submitting,
      t,
    ],
  );

  const handleDeleteComment = useCallback(
    async (id: string) => {
      if (!shell || deletingId) return;
      setDeletingId(id);
      try {
        await shell.api.deleteCodeComment(id);
        await queryClient.invalidateQueries({
          queryKey: queryKeys.codeCommentsRoot(),
        });
      } catch (err) {
        toast.error(describeError(err).text);
      } finally {
        setDeletingId(null);
      }
    },
    [deletingId, queryClient, shell],
  );

  const handleLinePointerDown = (
    event: React.PointerEvent<HTMLDivElement>,
    lineNum: number,
  ) => {
    if (event.button !== 0) return;
    event.preventDefault();
    scrollContainerRef.current?.focus({ preventScroll: true });
    if (event.shiftKey && selection) {
      setSelection({ anchor: selection.anchor, focus: lineNum });
      setEditing(null);
      return;
    }
    if (
      !event.shiftKey &&
      selection &&
      selection.anchor === lineNum &&
      selection.focus === lineNum
    ) {
      setSelection(null);
      setEditing(null);
      return;
    }
    dragAnchorRef.current = lineNum;
    setIsDragging(true);
    setEditing(null);
    setSelection({ anchor: lineNum, focus: lineNum });
  };

  const handleLinePointerEnter = (lineNum: number) => {
    if (!isDragging || dragAnchorRef.current === null) return;
    setSelection({ anchor: dragAnchorRef.current, focus: lineNum });
  };

  const breadcrumbParts = useMemo(
    () => collapseBreadcrumb(displayFilePath),
    [displayFilePath],
  );
  const isNarrowPanel =
    panelWidth > 0 && panelWidth < NARROW_DRAWER_BREAKPOINT_PX;
  const showFloatingPill =
    !isDragging && selBounds !== null && editing === null;
  const pillAnchorLine = selBounds
    ? selBounds.lo <= 2
      ? selBounds.hi
      : selBounds.lo
    : null;
  const pillPlacedBelow = selBounds !== null && selBounds.lo <= 2;

  // Quiet empty state when session has no bound working directory (allow read-only local absolute files on Electron).
  if (!activeWorktreeId && !fileQuery.isReadOnlyLocal) {
    return (
      <div
        ref={rootRef}
        data-testid="code-browser-unbound"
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
              zh: '绑定工作目录后可浏览代码树、检索源码并添加行内批注',
              en: 'Bind a working directory to browse files, search code, and leave inline notes',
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

  return (
    <div
      ref={rootRef}
      data-testid="code-browser-panel"
      className="flex h-full min-h-0 flex-col bg-card"
    >
      {/* Top 32px breadcrumb & light actions */}
      <div className="flex h-8 shrink-0 items-center gap-1 border-b border-border bg-card px-2.5 font-mono text-[11px] text-muted-foreground">
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              variant={codeTreeOpen ? 'secondary' : 'ghost'}
              size="icon-xs"
              aria-pressed={codeTreeOpen}
              aria-label={t('code.toggleTree')}
              onClick={() => {
                if (!codeTreeOpen) setDrawerMode('files');
                toggleCodeTree();
              }}
              className="shrink-0"
            >
              <FolderTree className="size-3.5" />
            </Button>
          </TooltipTrigger>
          <TooltipContent>{t('code.toggleTree')}</TooltipContent>
        </Tooltip>

        <nav
          aria-label={file}
          title={file}
          className="flex min-w-0 flex-1 items-center gap-1 overflow-hidden px-1"
        >
          {breadcrumbParts.map((part, idx) => {
            const isLast = idx === breadcrumbParts.length - 1;
            return (
              <Fragment key={`${part}-${idx}`}>
                {idx > 0 && (
                  <ChevronRight
                    aria-hidden
                    className="size-3 shrink-0 opacity-60"
                  />
                )}
                <span
                  className={cn(
                    'truncate',
                    isLast &&
                      'max-w-[55%] shrink-0 font-medium text-foreground',
                  )}
                >
                  {part}
                </span>
              </Fragment>
            );
          })}
        </nav>

        <div className="flex shrink-0 items-center gap-0.5">
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={pick({ zh: '复制文件路径', en: 'Copy file path' })}
                onClick={() => {
                  void handleCopyPath();
                }}
              >
                {copiedPath ? (
                  <Check className="size-3.5 text-success" />
                ) : (
                  <Copy className="size-3.5" />
                )}
              </Button>
            </TooltipTrigger>
            <TooltipContent>
              {pick({ zh: '复制文件路径', en: 'Copy file path' })}
            </TooltipContent>
          </Tooltip>

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant={
                  codeTreeOpen && drawerMode === 'contents'
                    ? 'secondary'
                    : 'ghost'
                }
                size="icon-xs"
                aria-pressed={codeTreeOpen && drawerMode === 'contents'}
                aria-label={t('code.tabContents')}
                onClick={() => {
                  if (codeTreeOpen && drawerMode === 'contents') {
                    setCodeTreeOpen(false);
                  } else {
                    setDrawerMode('contents');
                    setCodeTreeOpen(true);
                  }
                }}
              >
                <Search className="size-3.5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent>{t('code.tabContents')}</TooltipContent>
          </Tooltip>

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={t('code.refresh')}
                onClick={() => {
                  void handleRefresh();
                }}
              >
                <RefreshCw className="size-3.5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent>{t('code.refresh')}</TooltipContent>
          </Tooltip>
        </div>
      </div>

      {/* Main split: LEFT collapsible resizable file tree (or left-edge overlay when < 480px), RIGHT code viewer */}
      <div className="relative flex min-h-0 flex-1 overflow-hidden bg-background">
        {codeTreeOpen && (
          <CodeTreeDrawer
            worktreeId={activeWorktreeId}
            tree={treeQuery.data?.entries ?? []}
            modifiedFiles={modifiedFiles}
            fileStatuses={fileStatuses}
            activeFile={displayFilePath}
            mode={drawerMode}
            overlay={isNarrowPanel}
            onModeChange={setDrawerMode}
            onSelectFile={(path, opts) => {
              if (onNavigateFile) {
                onNavigateFile(path, { openInNewTab: opts?.openInNewTab });
              } else {
                openPanelTab({
                  id: `file:${path}`,
                  kind: 'code',
                  file: path,
                });
              }
              if (isNarrowPanel) {
                setCodeTreeOpen(false);
              }
            }}
            onSelectMatch={(path, line, opts) => {
              if (onNavigateFile) {
                onNavigateFile(path, {
                  line,
                  openInNewTab: opts?.openInNewTab,
                });
              } else {
                openPanelTab({
                  id: `file:${path}`,
                  kind: 'code',
                  file: path,
                });
                setCodeFlash({ file: path, start: line, end: line });
              }
              if (isNarrowPanel) {
                setCodeTreeOpen(false);
              }
            }}
          />
        )}

        <div
          ref={scrollContainerRef}
          role="region"
          aria-label={baseName(file)}
          tabIndex={0}
          onScroll={
            shouldVirtualize
              ? (event) => {
                  setScrollTop(event.currentTarget.scrollTop);
                }
              : undefined
          }
          onKeyDown={(event) => {
            if (!selBounds || editing) return;
            if (event.key === 'Escape') {
              event.preventDefault();
              setSelection(null);
            } else if (
              !event.metaKey &&
              !event.ctrlKey &&
              !event.altKey &&
              event.key.toLowerCase() === 'c'
            ) {
              event.preventDefault();
              handleStartComment();
            } else if (
              (event.metaKey || event.ctrlKey) &&
              event.key.toLowerCase() === 'l'
            ) {
              event.preventDefault();
              handleQuoteSelection();
            }
          }}
          className="relative min-w-0 flex-1 overflow-auto py-2 font-mono text-xs outline-none select-none"
        >
          {fileQuery.isLoading && !workspaceFile && (
            <div className="px-4 py-8 text-center font-sans text-xs text-muted-foreground">
              {pick({ zh: '正在加载文件…', en: 'Loading file…' })}
            </div>
          )}

          {!fileQuery.isLoading && !workspaceFile && (
            <div className="flex flex-col items-center justify-center gap-2 px-4 py-12 text-center font-sans text-xs text-muted-foreground">
              <FileCode2 className="size-5 opacity-60" />
              <span>
                {pick({ zh: '未找到文件内容', en: 'File not found' })}
              </span>
            </div>
          )}

          {workspaceFile?.is_binary && (
            <div className="flex flex-col items-center justify-center gap-2 px-4 py-12 text-center font-sans text-xs text-muted-foreground">
              <FileCode2 className="size-5 opacity-60" />
              <span>
                {pick({
                  zh: '二进制文件，无法在代码视图中直接预览',
                  en: 'Binary file cannot be previewed in the code viewer',
                })}
              </span>
            </div>
          )}

          {workspaceFile && !workspaceFile.is_binary && (
            <div className="min-w-max">
              {virtualWindow.topPad > 0 && (
                <div
                  aria-hidden="true"
                  style={{ height: `${virtualWindow.topPad}px` }}
                />
              )}
              {lines
                .slice(virtualWindow.startIdx, virtualWindow.endIdx)
                .map((lineText, sliceIndex) => {
                  const index = virtualWindow.startIdx + sliceIndex;
                  const lineNum = index + 1;
                  const isModified = modifiedLineSet.has(lineNum);
                  const isSelected =
                    selBounds !== null &&
                    lineNum >= selBounds.lo &&
                    lineNum <= selBounds.hi;
                  const isFlashing =
                    flashingRange !== null &&
                    lineNum >= flashingRange.start &&
                    lineNum <= flashingRange.end;
                  const lineComments = commentsByEndLine.get(lineNum) ?? [];
                  const tokens = tokenizeLine(lineText, workspaceFile.language);
                  const renderPillHere =
                    showFloatingPill && pillAnchorLine === lineNum;

                  return (
                    <Fragment key={lineNum}>
                      <div
                        data-line={lineNum}
                        data-selected={isSelected ? 'true' : undefined}
                        data-flashing={isFlashing ? 'true' : undefined}
                        onPointerDown={(event) => {
                          handleLinePointerDown(event, lineNum);
                        }}
                        onPointerEnter={() => {
                          handleLinePointerEnter(lineNum);
                        }}
                        className={cn(
                          'code-line group relative flex min-h-5 cursor-pointer items-stretch pr-4 leading-5 transition-colors',
                          isSelected && 'bg-primary/15',
                          !isSelected && isFlashing && 'bg-primary/25',
                          !isSelected && !isFlashing && 'hover:bg-accent/50',
                        )}
                      >
                        <span
                          aria-hidden="true"
                          className={cn(
                            'w-1 shrink-0',
                            isModified ? 'bg-success' : 'bg-transparent',
                          )}
                        />
                        <span
                          data-gutter-ch={gutterCh}
                          style={{ width: `${gutterCh + 1.5}ch` }}
                          className="shrink-0 pr-2.5 text-right text-muted-foreground tabular-nums select-none"
                        >
                          {lineNum}
                        </span>
                        <span className="min-w-0 flex-1 whitespace-pre">
                          {tokens.map((token, tokenIdx) => (
                            <span
                              key={tokenIdx}
                              className={TOKEN_CLASSES[token.kind]}
                            >
                              {token.text}
                            </span>
                          ))}
                        </span>

                        {renderPillHere && (
                          <div
                            role="toolbar"
                            aria-label={`L${formatLineRange(selBounds.lo, selBounds.hi)}`}
                            onPointerDown={(event) => {
                              event.stopPropagation();
                            }}
                            className={cn(
                              'absolute left-14 z-20 inline-flex items-center gap-0.5 rounded-full border border-border bg-popover px-1.5 py-0.5 font-sans text-xs shadow-md',
                              pillPlacedBelow
                                ? 'top-full mt-1'
                                : 'bottom-full mb-1',
                            )}
                          >
                            <Tooltip>
                              <TooltipTrigger asChild>
                                <button
                                  type="button"
                                  onClick={handleStartComment}
                                  className="inline-flex h-6 items-center gap-1 rounded-full px-2 font-medium whitespace-nowrap text-popover-foreground transition-colors hover:bg-accent"
                                >
                                  <MessageSquare className="size-3.5 text-foreground" />
                                  <span>{t('cmt.verb')}</span>
                                </button>
                              </TooltipTrigger>
                              <TooltipContent>{t('cmt.verb')} C</TooltipContent>
                            </Tooltip>
                            <span
                              aria-hidden="true"
                              className="h-3.5 w-px bg-border"
                            />
                            <Tooltip>
                              <TooltipTrigger asChild>
                                <button
                                  type="button"
                                  onClick={handleQuoteSelection}
                                  className="inline-flex h-6 items-center gap-1 rounded-full px-2 font-medium whitespace-nowrap text-popover-foreground transition-colors hover:bg-accent"
                                >
                                  <Quote className="size-3.5 text-muted-foreground" />
                                  <span>{t('cmt.quote')}</span>
                                </button>
                              </TooltipTrigger>
                              <TooltipContent>
                                {t('cmt.quote')} {modKey}L
                              </TooltipContent>
                            </Tooltip>
                          </div>
                        )}
                      </div>

                      {lineComments.map((comment) => (
                        <SavedCommentCard
                          key={comment.id}
                          comment={comment}
                          deleting={deletingId === comment.id}
                          onDelete={(id) => {
                            void handleDeleteComment(id);
                          }}
                        />
                      ))}

                      {editing && editing.end === lineNum && (
                        <InlineCommentEditor
                          startLine={editing.start}
                          endLine={editing.end}
                          submitting={submitting}
                          onSave={(text) => {
                            void handleSaveComment(text);
                          }}
                          onCancel={() => {
                            setEditing(null);
                          }}
                        />
                      )}
                    </Fragment>
                  );
                })}
              {virtualWindow.bottomPad > 0 && (
                <div
                  aria-hidden="true"
                  style={{ height: `${virtualWindow.bottomPad}px` }}
                />
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
