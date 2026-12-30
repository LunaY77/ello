import type { DiffLineAnnotation, SelectedLineRange } from '@pierre/diffs';
import { useQueryClient } from '@tanstack/react-query';
import {
  Check,
  ChevronDown,
  ChevronRight,
  Code2,
  Columns2,
  Copy,
  FileCode2,
  FolderGit2,
  FolderTree,
  GitCompareArrows,
  MessageSquare,
  MoreHorizontal,
  Quote,
  RefreshCw,
  Rows2,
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

import {
  apiHunksToSimpleHunks,
  computeDiffStats,
  DiffStats,
  PierreDiffViewer,
  type DiffHunkActions,
  type DiffViewMode,
} from '@/components/diff';
import { Button } from '@/components/ui/button';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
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
import type { CodeComment, TreeNode } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { isMac } from '@/lib/platform';
import {
  DRAFT_CODE_COMMENT_PREFIX,
  draftKey,
  getComposerDraftsActions,
  isDraftCodeCommentId,
  useDraftCodeComments,
  type DraftCodeComment,
} from '@/store/composer-drafts';
import { getOverlaysActions } from '@/store/overlays';
import {
  useCodeFlash,
  useCodeTreeOpen,
  useWorkbenchActions,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

const COMPACT_FILE_DROPDOWN_BREAKPOINT_PX = 560;
const NARROW_DRAWER_BREAKPOINT_PX = 820;
const SPLIT_DIFF_MIN_WIDTH_PX = 760;
const DEFAULT_SIDE_DRAWER_WIDTH_PX = 228;
const VIRTUALIZE_LINE_THRESHOLD = 500;
const CODE_ROW_HEIGHT_PX = 20;
const VIRTUAL_OVERSCAN_ROWS = 30;

/** Git Diff 三档基准作用域：未提交、分支累计（`base...HEAD`）与最近提交。 */
export type DiffBaselineScope = 'uncommitted' | 'branch' | 'latest_turn';

function flattenTreeFiles(nodes: readonly TreeNode[] | undefined): string[] {
  if (!nodes || nodes.length === 0) return [];
  const out: string[] = [];
  const walk = (list: readonly TreeNode[]) => {
    for (const node of list) {
      if (node.kind === 'file') {
        out.push(node.path);
      } else if (node.children.length > 0) {
        walk(node.children);
      }
    }
  };
  walk(nodes);
  return out;
}

const TOKEN_CLASSES: Record<TokenKind, string> = {
  plain: 'text-foreground',
  kw: 'text-hl-kw',
  str: 'text-hl-str',
  fn: 'text-hl-fn',
  cls: 'text-hl-cls',
  com: 'text-muted-foreground italic',
  num: 'text-hl-num',
};

type DiffAnnotationSide = 'additions' | 'deletions';

interface LineSelection {
  anchor: number;
  focus: number;
}

interface EditingRange {
  start: number;
  end: number;
  /** 仅 Diff 视图存在：标明批注挂载在新增/上下文侧还是删除侧。 */
  diffSide?: DiffAnnotationSide;
}

type DiffAnnotationPayload =
  | { kind: 'comments'; comments: readonly CodeComment[] }
  | { kind: 'editor'; startLine: number; endLine: number };

export interface CodeBrowserPanelProps {
  file: string;
  sessionId: string | null;
  /** 可选草稿存储键覆盖（例如未物化草稿子会话 `draft:draft:bot_1:1`）。 */
  draftKeyOverride?: string | null;
  worktreeId?: string | null;
  /** 初始视图模式（默认 `'code'`，存在 Diff 时可切至 `'diff'`）。 */
  defaultViewMode?: 'code' | 'diff';
  /** 可选初始 Diff 基准档位（缺省为 `'uncommitted'`，工作区干净且分支有提交变更时自动切至 `'branch'`）。 */
  defaultDiffScope?: DiffBaselineScope;
  /** 仅用于测试/Storybook 覆盖容器实测宽度（px）。 */
  panelWidthOverride?: number;
  onBindWorktree?: () => void;
  /** 点击左侧文件树、窄格下拉或全文搜索命中时的导航回调（默认原地更新当前代码 SpaceTab，按住 ⌘/中键新开标签，Diff 模式内切文件通过 `preserveDiff: true` 保持 Diff 视图）。 */
  onNavigateFile?: (
    filePath: string,
    options?: {
      line?: number;
      openInNewTab?: boolean;
      preserveDiff?: boolean;
    },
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
 * 代码浏览器（只读源码与 Diff 审阅）：
 * - 移除错仓兜底：未绑定工作目录时渲染安静空态并提供单枚「绑定工作目录」入口
 * - 单行 32px 路径面包屑与统一工具栏（Diff 模式下并入 `+N -M` 与 `统一 / 并排`，隐藏重复文件头）
 * - 动态 ch 行号槽 + whitespace-pre 横向可滚 + 自由拖拽/Shift 选行 + 浮动批注/引用条
 * - 面板宽度 `< 820px` 时目录树自动切换为左边缘浮层，代码区 `< 760px` 时自动隐藏并排按钮
 */
export function CodeBrowserPanel({
  file,
  sessionId,
  draftKeyOverride = null,
  worktreeId: worktreeIdProp,
  defaultViewMode = 'code',
  defaultDiffScope,
  panelWidthOverride,
  onBindWorktree,
  onNavigateFile,
}: CodeBrowserPanelProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();

  const { data: session } = useSession(sessionId);
  const sessionWorktreeId = session?.worktree_id;
  const sessionProjectId = session?.project_id;
  const sessionBotId = session?.bot_id;
  const { bots } = useBots({ include_paused: true });
  const bootstrapWorktrees = useBootstrapWorktrees();
  const resolvedFallbackWorktreeId = useMemo(() => {
    if (sessionWorktreeId) return sessionWorktreeId;
    const findPrimaryForProject = (projectId: string | null | undefined) => {
      if (!projectId) return null;
      const projectWts = bootstrapWorktrees.filter(
        (wt) => wt.project_id === projectId,
      );
      const primary = projectWts.find((wt) => wt.is_primary) ?? projectWts[0];
      return primary?.id ?? null;
    };
    const fromSessionProject = findPrimaryForProject(sessionProjectId);
    if (fromSessionProject) return fromSessionProject;
    const sessionBot = sessionBotId
      ? bots.find((b) => b.id === sessionBotId)
      : undefined;
    const fromBotProject = findPrimaryForProject(sessionBot?.project_ids[0]);
    return fromBotProject ?? null;
  }, [
    bootstrapWorktrees,
    bots,
    sessionBotId,
    sessionProjectId,
    sessionWorktreeId,
  ]);
  const effectiveWorktreeId =
    worktreeIdProp !== undefined ? worktreeIdProp : resolvedFallbackWorktreeId;

  const [drawerMode, setDrawerMode] = useState<CodeDrawerMode>('files');
  const [viewMode, setViewMode] = useState<'code' | 'diff'>(defaultViewMode);
  const [diffScope, setDiffScope] = useState<DiffBaselineScope>(
    defaultDiffScope ?? 'uncommitted',
  );
  const [userSelectedScope, setUserSelectedScope] = useState(
    defaultDiffScope !== undefined,
  );
  const [compactFileDropdownOpen, setCompactFileDropdownOpen] = useState(false);
  const [diffStyle, setDiffStyle] = useState<DiffViewMode>('unified');
  const [selection, setSelection] = useState<LineSelection | null>(null);
  const [diffSelection, setDiffSelection] = useState<SelectedLineRange | null>(
    null,
  );
  const [isDragging, setIsDragging] = useState(false);
  const [editing, setEditing] = useState<EditingRange | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [deletingId, setDeletingId] = useState<string | null>(null);
  const [busyHunkIndex, setBusyHunkIndex] = useState<number | null>(null);
  const [copiedPath, setCopiedPath] = useState(false);
  const [panelWidth, setPanelWidth] = useState(0);
  const [panelHeight, setPanelHeight] = useState(600);
  const [scrollTop, setScrollTop] = useState(0);
  const [flashingRange, setFlashingRange] = useState<{
    start: number;
    end: number;
  } | null>(null);

  const fileQuery = useResolvedWorkspaceFile(effectiveWorktreeId, file);
  const displayFilePath = fileQuery.resolvedPath || file;
  const activeWorktreeId = fileQuery.resolvedWorktreeId ?? effectiveWorktreeId;
  const treeQuery = useWorktreeTree(activeWorktreeId);
  const statusQuery = useWorktreeGitStatus(activeWorktreeId);

  const isWorkingTreeClean =
    statusQuery.data !== undefined &&
    statusQuery.data.staged.length === 0 &&
    statusQuery.data.unstaged.length === 0 &&
    statusQuery.data.untracked.length === 0;

  // 智能默认档位探测：当子 Worktree 未提交改动为空且用户未手动锁档时，探测 branch (base...HEAD) 是否有已提交变更
  const branchProbeQuery = useWorktreeGitDiff(
    activeWorktreeId,
    { scope: 'branch', include_hunks: false },
    Boolean(
      activeWorktreeId &&
      isWorkingTreeClean &&
      !userSelectedScope &&
      diffScope === 'uncommitted' &&
      !fileQuery.isReadOnlyLocal,
    ),
  );

  useEffect(() => {
    const branchFiles = branchProbeQuery.data?.files;
    if (
      !userSelectedScope &&
      isWorkingTreeClean &&
      diffScope === 'uncommitted' &&
      branchFiles &&
      branchFiles.length > 0
    ) {
      setDiffScope('branch');
      const currentInBranch = branchFiles.some(
        (entry) => entry.path === displayFilePath || entry.path === file,
      );
      if (
        (viewMode === 'diff' || (!displayFilePath && !file)) &&
        !currentInBranch &&
        branchFiles[0]?.path &&
        onNavigateFile
      ) {
        onNavigateFile(branchFiles[0].path, {
          preserveDiff: viewMode === 'diff',
        });
      }
    }
  }, [
    branchProbeQuery.data?.files,
    diffScope,
    displayFilePath,
    file,
    isWorkingTreeClean,
    onNavigateFile,
    userSelectedScope,
    viewMode,
  ]);

  const fileDiffQuery = useWorktreeGitDiff(
    activeWorktreeId,
    { scope: diffScope, path: displayFilePath, include_hunks: true },
    Boolean(activeWorktreeId && displayFilePath && !fileQuery.isReadOnlyLocal),
  );
  const scopeFilesDiffQuery = useWorktreeGitDiff(
    activeWorktreeId,
    { scope: diffScope, include_hunks: false },
    Boolean(activeWorktreeId && !fileQuery.isReadOnlyLocal),
  );
  const normalizedSessionId =
    sessionId && sessionId !== '__new__' ? sessionId : null;
  const activeSessionKey = draftKeyOverride ?? draftKey(normalizedSessionId);
  const draftCodeComments = useDraftCodeComments(activeSessionKey);
  const commentsQuery = useCodeComments(
    {
      session_id: normalizedSessionId ?? undefined,
      worktree_id: activeWorktreeId ?? undefined,
    },
    Boolean(normalizedSessionId),
  );

  const codeTreeOpen = useCodeTreeOpen();
  const toggleCodeTree = useWorkbenchActions().toggleCodeTree;
  const setCodeTreeOpen = useWorkbenchActions().setCodeTreeOpen;
  const openPanelTab = useWorkbenchActions().openPanelTab;
  const codeFlash = useCodeFlash();
  const setCodeFlash = useWorkbenchActions().setCodeFlash;

  const rootRef = useRef<HTMLDivElement>(null);
  const dragAnchorRef = useRef<number | null>(null);
  const scrollContainerRef = useRef<HTMLDivElement>(null);

  const workspaceFile = fileQuery.data ?? null;
  const modKey = isMac() ? '⌘' : 'Ctrl+';

  // Observe panel width for compact file dropdown (< 560px) and narrow overlay drawer (< 820px), with zero-size early exit.
  useEffect(() => {
    const el = rootRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver((entries) => {
      const rect = entries[0]?.contentRect;
      if (!rect || rect.width === 0 || rect.height === 0) return;
      setPanelWidth(Math.floor(rect.width));
      setPanelHeight(Math.floor(rect.height));
    });
    ro.observe(el);
    return () => {
      ro.disconnect();
    };
  }, []);

  // Reset selection & editor when switching file.
  useEffect(() => {
    setSelection(null);
    setDiffSelection(null);
    setEditing(null);
    setIsDragging(false);
    setBusyHunkIndex(null);
    setViewMode(defaultViewMode);
    dragAnchorRef.current = null;
  }, [defaultViewMode, file]);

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
    if (!workspaceFile || workspaceFile.content == null) return [];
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
    const viewportHeight = panelHeight || 600;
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
  }, [lines.length, panelHeight, scrollTop, shouldVirtualize]);

  const fileStatuses = useMemo(() => {
    const map = new Map<string, FileGitBadge>();
    const st = statusQuery.data;
    if (st) {
      for (const item of st.staged) {
        map.set(item.path, toGitBadge(item.status));
      }
      for (const item of st.unstaged) {
        map.set(item.path, toGitBadge(item.status));
      }
      for (const untrackedPath of st.untracked) {
        if (!map.has(untrackedPath)) {
          map.set(untrackedPath, 'A');
        }
      }
    }
    for (const diffFile of scopeFilesDiffQuery.data?.files ?? []) {
      if (!map.has(diffFile.path)) {
        map.set(diffFile.path, toGitBadge(diffFile.status));
      }
    }
    return map;
  }, [scopeFilesDiffQuery.data?.files, statusQuery.data]);

  const compactFileDropdownItems = useMemo(() => {
    const out: Array<{
      path: string;
      added: number;
      deleted: number;
      changed: boolean;
    }> = [];
    const seen = new Set<string>();
    for (const diffFile of scopeFilesDiffQuery.data?.files ?? []) {
      if (seen.has(diffFile.path)) continue;
      seen.add(diffFile.path);
      out.push({
        path: diffFile.path,
        added: diffFile.added,
        deleted: diffFile.deleted,
        changed: true,
      });
    }
    for (const treePath of flattenTreeFiles(treeQuery.data?.entries)) {
      if (seen.has(treePath)) continue;
      seen.add(treePath);
      out.push({
        path: treePath,
        added: 0,
        deleted: 0,
        changed: fileStatuses.has(treePath),
      });
    }
    if (displayFilePath && !seen.has(displayFilePath)) {
      out.unshift({
        path: displayFilePath,
        added: 0,
        deleted: 0,
        changed: false,
      });
    }
    return out;
  }, [
    displayFilePath,
    fileStatuses,
    scopeFilesDiffQuery.data?.files,
    treeQuery.data?.entries,
  ]);

  const modifiedFiles = useMemo(
    () => new Set<string>(fileStatuses.keys()),
    [fileStatuses],
  );

  const fileDiffEntry = useMemo(
    () =>
      fileDiffQuery.data?.files.find(
        (entry) => entry.path === displayFilePath || entry.path === file,
      ) ?? null,
    [displayFilePath, file, fileDiffQuery.data?.files],
  );

  const diffHunks = useMemo(
    () => apiHunksToSimpleHunks(fileDiffEntry?.hunks),
    [fileDiffEntry?.hunks],
  );

  const diffStats = useMemo(() => computeDiffStats(diffHunks), [diffHunks]);

  const hasFileDiff = diffHunks.length > 0 || Boolean(fileDiffEntry?.is_binary);

  const hunkActionMode = useMemo<'unstaged' | 'staged' | 'mixed'>(() => {
    const st = statusQuery.data;
    if (!st) return 'unstaged';
    const isStaged = st.staged.some(
      (item) => item.path === displayFilePath || item.path === file,
    );
    const isUnstaged = st.unstaged.some(
      (item) => item.path === displayFilePath || item.path === file,
    );
    if (isStaged && isUnstaged) return 'mixed';
    if (isStaged) return 'staged';
    return 'unstaged';
  }, [displayFilePath, file, statusQuery.data]);

  const modifiedLineSet = useMemo(() => {
    const set = new Set<number>();
    if (!fileDiffEntry) return set;
    for (const hunk of fileDiffEntry.hunks) {
      for (const line of hunk.lines) {
        if (line.kind === 'add' && typeof line.new_line === 'number') {
          set.add(line.new_line);
        }
      }
    }
    return set;
  }, [fileDiffEntry]);

  const visibleComments = useMemo<readonly CodeComment[]>(() => {
    if (normalizedSessionId) {
      return commentsQuery.comments;
    }
    return draftCodeComments.map((item: DraftCodeComment): CodeComment => ({
      id: item.id,
      session_id: '',
      worktree_id: item.worktree_id,
      project_id: item.project_id ?? '',
      file_path: item.file_path,
      side: item.side,
      start_line: item.start_line,
      end_line: item.end_line,
      body: item.body,
      status: 'open',
      commit_sha: null,
      revision: 1,
      anchor: {
        kind: 'code_line',
        uri: `file://${item.file_path}#L${item.start_line}${item.end_line !== item.start_line ? `-L${item.end_line}` : ''}`,
      },
      created_at: item.created_at,
      updated_at: item.created_at,
    }));
  }, [commentsQuery.comments, draftCodeComments, normalizedSessionId]);

  const commentsByEndLine = useMemo(() => {
    const map = new Map<number, CodeComment[]>();
    for (const comment of visibleComments) {
      if (comment.file_path !== file) continue;
      if (normalizedSessionId && comment.session_id !== normalizedSessionId) {
        continue;
      }
      if (comment.side === 'old') continue;
      const bucket = map.get(comment.end_line) ?? [];
      bucket.push(comment);
      map.set(comment.end_line, bucket);
    }
    return map;
  }, [file, normalizedSessionId, visibleComments]);

  const diffCommentsBySide = useMemo(() => {
    const additions = new Map<number, CodeComment[]>();
    const deletions = new Map<number, CodeComment[]>();
    for (const comment of visibleComments) {
      if (comment.file_path !== file) continue;
      if (normalizedSessionId && comment.session_id !== normalizedSessionId) {
        continue;
      }
      const target = comment.side === 'old' ? deletions : additions;
      const bucket = target.get(comment.end_line) ?? [];
      bucket.push(comment);
      target.set(comment.end_line, bucket);
    }
    return { additions, deletions };
  }, [file, normalizedSessionId, visibleComments]);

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
      fileDiffQuery.refetch(),
      scopeFilesDiffQuery.refetch(),
      commentsQuery.refetch(),
    ]);
  }, [
    commentsQuery,
    fileDiffQuery,
    fileQuery,
    scopeFilesDiffQuery,
    statusQuery,
    treeQuery,
  ]);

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
    const triggers = document.querySelectorAll<HTMLElement>(
      '[data-testid="composer-worktree-trigger"], [data-testid="composer-add-project"], [data-testid="composer-worktree-picker"], [data-composer-worktree-trigger]',
    );
    const trigger = Array.from(triggers).find((el) => !el.closest('[inert]'));
    if (trigger) {
      trigger.click();
      return;
    }
    getOverlaysActions().requestOpenWorktreePicker();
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

  const activeDiffSide = useMemo<DiffAnnotationSide | undefined>(() => {
    if (viewMode !== 'diff' || !diffSelection) return undefined;
    if (diffSelection.start <= diffSelection.end) {
      return diffSelection.endSide ?? diffSelection.side ?? 'additions';
    }
    return diffSelection.side ?? diffSelection.endSide ?? 'additions';
  }, [diffSelection, viewMode]);

  const handleStartComment = useCallback(() => {
    if (!selBounds) return;
    setEditing({
      start: selBounds.lo,
      end: selBounds.hi,
      diffSide: activeDiffSide,
    });
  }, [activeDiffSide, selBounds]);

  const handleSaveComment = useCallback(
    async (text: string) => {
      if (!editing || !effectiveWorktreeId || submitting) return;
      const commentSide: CodeComment['side'] =
        editing.diffSide === 'deletions'
          ? 'old'
          : editing.diffSide === 'additions'
            ? 'new'
            : 'file';

      // 未物化草稿态（sessionId === null）：服务端 code_comments.session_id 为 NOT NULL，
      // 严禁发送缺 session_id 的 POST /v1/code-comments（会触发 422），改为本地草稿暂存，待首条消息建会话后再持久化关联。
      const targetWorktreeId = activeWorktreeId ?? effectiveWorktreeId;
      const targetProjectId =
        sessionProjectId ??
        bootstrapWorktrees.find((wt) => wt.id === targetWorktreeId)
          ?.project_id ??
        null;
      if (!normalizedSessionId) {
        const draftId = `${DRAFT_CODE_COMMENT_PREFIX}${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 8)}`;
        getComposerDraftsActions().addDraftCodeComment(activeSessionKey, {
          id: draftId,
          worktree_id: targetWorktreeId,
          project_id: targetProjectId,
          file_path: file,
          side: commentSide,
          start_line: editing.start,
          end_line: editing.end,
          body: text,
          created_at: new Date().toISOString(),
        });
        setEditing(null);
        setSelection(null);
        setDiffSelection(null);
        toast.success(t('cmt.saved'));
        return;
      }

      if (!shell) return;
      setSubmitting(true);
      try {
        await shell.api.createCodeComment({
          session_id: normalizedSessionId,
          worktree_id: targetWorktreeId,
          project_id: targetProjectId,
          file_path: file,
          side: commentSide,
          start_line: editing.start,
          end_line: editing.end,
          body: text,
        });
        await queryClient.invalidateQueries({
          queryKey: queryKeys.codeCommentsRoot(),
        });
        setEditing(null);
        setSelection(null);
        setDiffSelection(null);
        toast.success(t('cmt.saved'));
      } catch (err) {
        toast.error(describeError(err).text);
      }
      setSubmitting(false);
    },
    [
      activeSessionKey,
      activeWorktreeId,
      bootstrapWorktrees,
      editing,
      effectiveWorktreeId,
      file,
      normalizedSessionId,
      queryClient,
      sessionProjectId,
      shell,
      submitting,
      t,
    ],
  );

  const handleDeleteComment = useCallback(
    async (id: string) => {
      if (isDraftCodeCommentId(id)) {
        getComposerDraftsActions().removeDraftCodeComment(activeSessionKey, id);
        return;
      }
      if (!shell || deletingId) return;
      setDeletingId(id);
      try {
        await shell.api.deleteCodeComment(id);
        await queryClient.invalidateQueries({
          queryKey: queryKeys.codeCommentsRoot(),
        });
      } catch (err) {
        toast.error(describeError(err).text);
      }
      setDeletingId(null);
    },
    [activeSessionKey, deletingId, queryClient, shell],
  );

  const runHunkMutation = useCallback(
    async (
      hunkIndex: number,
      action: 'stage' | 'unstage' | 'discard',
      patch: string,
    ) => {
      if (!shell || !activeWorktreeId || busyHunkIndex !== null) return;
      setBusyHunkIndex(hunkIndex);
      try {
        if (action === 'stage') {
          await shell.api.stageWorktreeHunk(activeWorktreeId, { patch });
          toast.success(pick({ zh: '已暂存该变更块', en: 'Hunk staged' }));
        } else if (action === 'unstage') {
          await shell.api.unstageWorktreeHunk(activeWorktreeId, { patch });
          toast.success(
            pick({ zh: '已取消暂存该变更块', en: 'Hunk unstaged' }),
          );
        } else {
          await shell.api.discardWorktreeHunk(activeWorktreeId, { patch });
          toast.success(pick({ zh: '已丢弃该变更块', en: 'Hunk discarded' }));
        }
        await Promise.all([
          queryClient.invalidateQueries({
            queryKey: queryKeys.worktreeGitStatus(activeWorktreeId),
          }),
          fileDiffQuery.refetch(),
          statusQuery.refetch(),
        ]);
      } catch (err) {
        toast.error(describeError(err).text);
      }
      setBusyHunkIndex(null);
    },
    [
      activeWorktreeId,
      busyHunkIndex,
      fileDiffQuery,
      pick,
      queryClient,
      shell,
      statusQuery,
    ],
  );

  const hunkActions = useMemo<DiffHunkActions | undefined>(() => {
    if (
      !activeWorktreeId ||
      fileQuery.isReadOnlyLocal ||
      diffScope !== 'uncommitted' ||
      diffHunks.length === 0
    ) {
      return undefined;
    }
    return {
      mode: hunkActionMode,
      busyHunkIndex,
      onStageHunk: (hunkIndex, patch) => {
        void runHunkMutation(hunkIndex, 'stage', patch);
      },
      onUnstageHunk: (hunkIndex, patch) => {
        void runHunkMutation(hunkIndex, 'unstage', patch);
      },
      onDiscardHunk: (hunkIndex, patch) => {
        void runHunkMutation(hunkIndex, 'discard', patch);
      },
    };
  }, [
    activeWorktreeId,
    busyHunkIndex,
    diffHunks.length,
    diffScope,
    fileQuery.isReadOnlyLocal,
    hunkActionMode,
    runHunkMutation,
  ]);

  const handleDiffLineSelected = useCallback(
    (range: SelectedLineRange | null) => {
      setDiffSelection(range);
      if (!range) {
        setSelection(null);
        return;
      }
      setSelection({ anchor: range.start, focus: range.end });
      setEditing(null);
    },
    [],
  );

  const diffAnnotations = useMemo<
    DiffLineAnnotation<DiffAnnotationPayload>[]
  >(() => {
    const out: DiffLineAnnotation<DiffAnnotationPayload>[] = [];
    for (const [endLine, comments] of diffCommentsBySide.deletions.entries()) {
      out.push({
        side: 'deletions',
        lineNumber: endLine,
        metadata: { kind: 'comments', comments },
      });
    }
    for (const [endLine, comments] of diffCommentsBySide.additions.entries()) {
      out.push({
        side: 'additions',
        lineNumber: endLine,
        metadata: { kind: 'comments', comments },
      });
    }
    if (editing) {
      out.push({
        side: editing.diffSide ?? 'additions',
        lineNumber: editing.end,
        metadata: {
          kind: 'editor',
          startLine: editing.start,
          endLine: editing.end,
        },
      });
    }
    return out;
  }, [diffCommentsBySide, editing]);

  const renderDiffAnnotation = useCallback(
    (annotation: DiffLineAnnotation<DiffAnnotationPayload>) => {
      const meta = annotation.metadata;
      if (meta.kind === 'comments') {
        return (
          <div className="bg-card py-0.5">
            {meta.comments.map((comment) => (
              <SavedCommentCard
                key={comment.id}
                comment={comment}
                deleting={deletingId === comment.id}
                onDelete={(id) => {
                  void handleDeleteComment(id);
                }}
              />
            ))}
          </div>
        );
      }
      return (
        <div className="bg-card py-0.5">
          <InlineCommentEditor
            startLine={meta.startLine}
            endLine={meta.endLine}
            submitting={submitting}
            onSave={(text) => {
              void handleSaveComment(text);
            }}
            onCancel={() => {
              setEditing(null);
            }}
          />
        </div>
      );
    },
    [deletingId, handleDeleteComment, handleSaveComment, submitting],
  );

  const renderFallbackDiffAnnotation = useCallback(
    (lineNumber: number, side: DiffAnnotationSide) => {
      const lineComments = diffCommentsBySide[side].get(lineNumber) ?? [];
      const showEditor =
        editing !== null &&
        (editing.diffSide ?? 'additions') === side &&
        editing.end === lineNumber;
      if (lineComments.length === 0 && !showEditor) return null;
      return (
        <div className="bg-card py-0.5">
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
          {showEditor && (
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
        </div>
      );
    },
    [
      deletingId,
      diffCommentsBySide,
      editing,
      handleDeleteComment,
      handleSaveComment,
      submitting,
    ],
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
  const effectivePanelWidth = panelWidthOverride ?? panelWidth;
  const isCompactPane =
    effectivePanelWidth > 0 &&
    effectivePanelWidth < COMPACT_FILE_DROPDOWN_BREAKPOINT_PX;
  const isNarrowPanel =
    effectivePanelWidth > 0 &&
    effectivePanelWidth < NARROW_DRAWER_BREAKPOINT_PX;
  const showPermanentTreeDrawer =
    codeTreeOpen && (!isCompactPane || drawerMode === 'contents');
  const effectiveCodeWidth =
    effectivePanelWidth === 0
      ? 0
      : showPermanentTreeDrawer && !isNarrowPanel
        ? Math.max(0, effectivePanelWidth - DEFAULT_SIDE_DRAWER_WIDTH_PX)
        : effectivePanelWidth;
  const canSplitDiff =
    effectiveCodeWidth === 0 || effectiveCodeWidth >= SPLIT_DIFF_MIN_WIDTH_PX;
  const effectiveDiffStyle: DiffViewMode = canSplitDiff ? diffStyle : 'unified';
  const showToolbarDiffControls =
    viewMode === 'diff' && !fileDiffEntry?.is_binary && diffHunks.length > 0;
  const rawBaseRef =
    fileDiffQuery.data?.base_ref?.trim() ||
    scopeFilesDiffQuery.data?.base_ref?.trim() ||
    'base';
  const activeBaseRef = /^[0-9a-f]{40}$/i.test(rawBaseRef)
    ? rawBaseRef.slice(0, 7)
    : rawBaseRef;
  const hasAnyBranchOrTurnDiff =
    hasFileDiff || (scopeFilesDiffQuery.data?.files.length ?? 0) > 0;
  const handleSelectFileFromPanel = useCallback(
    (targetPath: string) => {
      if (onNavigateFile) {
        onNavigateFile(targetPath, { preserveDiff: viewMode === 'diff' });
      } else {
        openPanelTab({
          id: `file:${targetPath}`,
          kind: 'code',
          file: targetPath,
        });
      }
      setCompactFileDropdownOpen(false);
    },
    [onNavigateFile, openPanelTab, viewMode],
  );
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
      data-compact-pane={isCompactPane ? 'true' : 'false'}
      data-diff-scope={diffScope}
      className="flex h-full min-h-0 flex-col bg-card"
    >
      {/* 单行 36px 仪器工具栏：窄格 <560px 自动切为紧凑文件下拉选择器 + 三档 Diff 基准切换 */}
      <div className="flex h-9 min-w-0 shrink-0 items-center gap-1 overflow-hidden border-b border-border bg-card px-2 font-mono text-xs text-muted-foreground">
        {!isCompactPane ? (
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
        ) : null}

        {isCompactPane ? (
          <Popover
            open={compactFileDropdownOpen}
            onOpenChange={setCompactFileDropdownOpen}
          >
            <PopoverTrigger asChild>
              <button
                type="button"
                data-testid="code-compact-file-dropdown-trigger"
                aria-expanded={compactFileDropdownOpen}
                title={displayFilePath}
                className="inline-flex h-6 max-w-[200px] min-w-[110px] flex-1 cursor-pointer items-center gap-1 rounded-sm border border-border-subtle bg-secondary/50 px-2 font-mono text-xs text-foreground transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
              >
                <FolderTree
                  aria-hidden
                  className="size-3 shrink-0 text-muted-foreground"
                />
                <span className="min-w-0 flex-1 truncate text-left">
                  {baseName(displayFilePath) || displayFilePath}
                </span>
                <ChevronDown
                  aria-hidden
                  className="size-3 shrink-0 text-muted-foreground"
                />
              </button>
            </PopoverTrigger>
            <PopoverContent
              align="start"
              sideOffset={4}
              data-testid="code-compact-file-dropdown"
              className="w-72 overflow-hidden p-1"
            >
              <div className="max-h-64 overflow-y-auto">
                {compactFileDropdownItems.length === 0 ? (
                  <p className="px-2 py-3 text-center font-sans text-xs text-muted-foreground">
                    {pick({ zh: '当前目录暂无文件', en: 'No files available' })}
                  </p>
                ) : (
                  compactFileDropdownItems.map((entry) => {
                    const isActiveEntry = entry.path === displayFilePath;
                    return (
                      <button
                        key={entry.path}
                        type="button"
                        data-testid="code-compact-file-option"
                        data-file-path={entry.path}
                        onClick={() => {
                          handleSelectFileFromPanel(entry.path);
                        }}
                        className={cn(
                          'flex h-7 w-full cursor-pointer items-center gap-1.5 rounded-sm px-2 text-left font-mono text-xs transition-colors hover:bg-accent',
                          isActiveEntry
                            ? 'bg-accent font-medium text-foreground'
                            : 'text-foreground/85',
                        )}
                      >
                        <span className="min-w-0 flex-1 truncate">
                          {entry.path}
                        </span>
                        {(entry.added > 0 || entry.deleted > 0) && (
                          <span className="flex shrink-0 items-center gap-1 text-2xs tabular-nums">
                            {entry.added > 0 && (
                              <span className="text-diff-add-fg">
                                +{entry.added}
                              </span>
                            )}
                            {entry.deleted > 0 && (
                              <span className="text-diff-del-fg">
                                -{entry.deleted}
                              </span>
                            )}
                          </span>
                        )}
                      </button>
                    );
                  })
                )}
              </div>
            </PopoverContent>
          </Popover>
        ) : (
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
        )}

        <div className="flex shrink-0 items-center gap-1">
          {viewMode === 'diff' && !fileQuery.isReadOnlyLocal ? (
            <div
              role="group"
              data-testid="code-diff-scope-switcher"
              aria-label={pick({ zh: 'Diff 基准范围', en: 'Diff baseline' })}
              className="inline-flex h-6 shrink-0 items-center rounded-sm border border-border bg-muted p-0.5 font-sans text-xs"
            >
              {(
                [
                  {
                    value: 'uncommitted',
                    label: pick({ zh: '未提交', en: 'Uncommitted' }),
                    title: pick({
                      zh: '工作区未提交更改',
                      en: 'Uncommitted working tree changes',
                    }),
                  },
                  {
                    value: 'branch',
                    label: isCompactPane
                      ? pick({ zh: '分支累计', en: 'Branch' })
                      : pick({
                          zh: `分支累计 (${activeBaseRef}...HEAD)`,
                          en: `Branch (${activeBaseRef}...HEAD)`,
                        }),
                    title: pick({
                      zh: `分支累计变更 (${rawBaseRef}...HEAD)`,
                      en: `Cumulative branch diff (${rawBaseRef}...HEAD)`,
                    }),
                  },
                  {
                    value: 'latest_turn',
                    label: pick({ zh: '最近提交', en: 'Latest' }),
                    title: pick({
                      zh: '最近一次提交变更',
                      en: 'Latest commit diff',
                    }),
                  },
                ] as const
              ).map((opt) => {
                const selected = diffScope === opt.value;
                return (
                  <button
                    key={opt.value}
                    type="button"
                    data-testid={`diff-scope-${opt.value}`}
                    aria-pressed={selected}
                    title={opt.title}
                    onClick={() => {
                      setUserSelectedScope(true);
                      setDiffScope(opt.value);
                      setDiffSelection(null);
                      setSelection(null);
                    }}
                    className={cn(
                      'inline-flex h-5 cursor-pointer items-center rounded-xs px-1.5 font-medium whitespace-nowrap transition-colors focus-visible:outline-2 focus-visible:outline-ring',
                      selected
                        ? 'bg-background text-foreground'
                        : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    <span
                      className={
                        opt.value === 'branch' && !isCompactPane
                          ? 'max-w-[140px] truncate'
                          : undefined
                      }
                    >
                      {opt.label}
                    </span>
                  </button>
                );
              })}
            </div>
          ) : null}

          {showToolbarDiffControls && (
            <>
              {!isCompactPane && (
                <DiffStats
                  added={diffStats.added}
                  removed={diffStats.removed}
                />
              )}
              {canSplitDiff && (
                <div
                  role="group"
                  data-testid="code-browser-diff-layout-toggle"
                  aria-label={pick({
                    zh: '差异视图模式',
                    en: 'Diff layout mode',
                  })}
                  className="inline-flex h-6 shrink-0 items-center rounded-md border border-border bg-muted p-0.5 font-sans text-xs"
                >
                  <button
                    type="button"
                    aria-pressed={effectiveDiffStyle === 'unified'}
                    data-testid="diff-mode-unified"
                    onClick={() => {
                      setDiffStyle('unified');
                    }}
                    className={cn(
                      'inline-flex h-5 cursor-pointer items-center gap-1 rounded-[var(--radius-sm)] px-1.5 font-medium transition-colors focus-visible:outline-2 focus-visible:outline-ring',
                      effectiveDiffStyle === 'unified'
                        ? 'bg-background text-foreground'
                        : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    <Rows2 aria-hidden className="size-3" />
                    <span>{pick({ zh: '统一', en: 'Unified' })}</span>
                  </button>
                  <button
                    type="button"
                    aria-pressed={effectiveDiffStyle === 'split'}
                    data-testid="diff-mode-split"
                    onClick={() => {
                      setDiffStyle('split');
                    }}
                    className={cn(
                      'inline-flex h-5 cursor-pointer items-center gap-1 rounded-[var(--radius-sm)] px-1.5 font-medium transition-colors focus-visible:outline-2 focus-visible:outline-ring',
                      effectiveDiffStyle === 'split'
                        ? 'bg-background text-foreground'
                        : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    <Columns2 aria-hidden className="size-3" />
                    <span>{pick({ zh: '并排', en: 'Split' })}</span>
                  </button>
                </div>
              )}
            </>
          )}

          {(hasAnyBranchOrTurnDiff || viewMode === 'diff') && (
            <div
              role="tablist"
              data-testid="code-browser-mode-tabs"
              aria-label={pick({ zh: '代码视图模式', en: 'Code view mode' })}
              className="inline-flex h-6 items-center rounded-md border border-border bg-muted p-0.5 font-sans text-xs"
            >
              <button
                type="button"
                role="tab"
                aria-selected={viewMode === 'code'}
                data-testid="code-browser-mode-code"
                onClick={() => {
                  setViewMode('code');
                  setDiffSelection(null);
                }}
                className={cn(
                  'inline-flex h-5 cursor-pointer items-center gap-1 rounded-xs px-1.5 font-medium transition-colors focus-visible:outline-2 focus-visible:outline-ring',
                  viewMode === 'code'
                    ? 'bg-background text-foreground'
                    : 'text-muted-foreground hover:text-foreground',
                )}
              >
                {!isCompactPane && <Code2 aria-hidden className="size-3" />}
                <span>{pick({ zh: '源码', en: 'Code' })}</span>
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={viewMode === 'diff'}
                data-testid="code-browser-mode-diff"
                onClick={() => {
                  setViewMode('diff');
                  setSelection(null);
                  setEditing(null);
                }}
                className={cn(
                  'inline-flex h-5 cursor-pointer items-center gap-1 rounded-xs px-1.5 font-medium transition-colors focus-visible:outline-2 focus-visible:outline-ring',
                  viewMode === 'diff'
                    ? 'bg-background text-foreground'
                    : 'text-muted-foreground hover:text-foreground',
                )}
              >
                {!isCompactPane && (
                  <GitCompareArrows aria-hidden className="size-3" />
                )}
                <span>Diff</span>
              </button>
            </div>
          )}

          {isCompactPane ? (
            <Popover>
              <PopoverTrigger asChild>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  data-testid="code-compact-actions-trigger"
                  aria-label={pick({
                    zh: '更多代码操作',
                    en: 'More code actions',
                  })}
                  className="shrink-0"
                >
                  <MoreHorizontal className="size-3.5" />
                </Button>
              </PopoverTrigger>
              <PopoverContent
                align="end"
                sideOffset={4}
                className="w-40 overflow-hidden p-1 font-sans"
              >
                <button
                  type="button"
                  onClick={() => {
                    void handleCopyPath();
                  }}
                  className="flex h-7 w-full cursor-pointer items-center gap-2 rounded-sm px-2 text-left text-xs text-foreground transition-colors hover:bg-accent"
                >
                  {copiedPath ? (
                    <Check aria-hidden className="size-3.5 text-success" />
                  ) : (
                    <Copy
                      aria-hidden
                      className="size-3.5 text-muted-foreground"
                    />
                  )}
                  <span>
                    {pick({ zh: '复制文件路径', en: 'Copy file path' })}
                  </span>
                </button>
                <button
                  type="button"
                  onClick={() => {
                    if (codeTreeOpen && drawerMode === 'contents') {
                      setCodeTreeOpen(false);
                    } else {
                      setDrawerMode('contents');
                      setCodeTreeOpen(true);
                    }
                  }}
                  className="flex h-7 w-full cursor-pointer items-center gap-2 rounded-sm px-2 text-left text-xs text-foreground transition-colors hover:bg-accent"
                >
                  <Search
                    aria-hidden
                    className="size-3.5 text-muted-foreground"
                  />
                  <span>{t('code.tabContents')}</span>
                </button>
                <button
                  type="button"
                  onClick={() => {
                    void handleRefresh();
                  }}
                  className="flex h-7 w-full cursor-pointer items-center gap-2 rounded-sm px-2 text-left text-xs text-foreground transition-colors hover:bg-accent"
                >
                  <RefreshCw
                    aria-hidden
                    className="size-3.5 text-muted-foreground"
                  />
                  <span>{t('code.refresh')}</span>
                </button>
              </PopoverContent>
            </Popover>
          ) : (
            <div className="flex shrink-0 items-center gap-0.5">
              <Tooltip>
                <TooltipTrigger asChild>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-xs"
                    aria-label={pick({
                      zh: '复制文件路径',
                      en: 'Copy file path',
                    })}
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
          )}
        </div>
      </div>

      {/* Main split: LEFT collapsible file tree (auto-hidden under <560px in favor of compact top-bar dropdown), RIGHT code viewer */}
      <div className="relative flex min-h-0 flex-1 overflow-hidden bg-background">
        {showPermanentTreeDrawer && (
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
                onNavigateFile(path, {
                  openInNewTab: opts?.openInNewTab,
                  preserveDiff: viewMode === 'diff',
                });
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

        {viewMode === 'diff' ? (
          <div
            role="region"
            aria-label={`${baseName(displayFilePath)} Diff`}
            data-testid="code-browser-diff-view"
            className="flex min-h-0 min-w-0 flex-1 flex-col bg-card"
          >
            {selBounds && !editing && (
              <div
                role="toolbar"
                aria-label={`L${formatLineRange(selBounds.lo, selBounds.hi)}`}
                className="flex shrink-0 items-center gap-1.5 border-b border-border bg-muted/45 px-2.5 py-1 font-sans text-xs"
              >
                <span className="font-mono text-2xs text-muted-foreground tabular-nums">
                  L{formatLineRange(selBounds.lo, selBounds.hi)}
                </span>
                <button
                  type="button"
                  onClick={handleStartComment}
                  className="inline-flex h-6 cursor-pointer items-center gap-1 rounded-sm px-2 font-medium text-foreground transition-colors hover:bg-accent"
                >
                  <MessageSquare className="size-3.5" />
                  <span>{t('cmt.verb')}</span>
                </button>
                <button
                  type="button"
                  onClick={handleQuoteSelection}
                  className="inline-flex h-6 cursor-pointer items-center gap-1 rounded-sm px-2 font-medium text-foreground transition-colors hover:bg-accent"
                >
                  <Quote className="size-3.5 text-muted-foreground" />
                  <span>{t('cmt.quote')}</span>
                </button>
              </div>
            )}
            <PierreDiffViewer
              path={displayFilePath}
              prevPath={fileDiffEntry?.old_path}
              hunks={diffHunks}
              compact
              diffStyle={effectiveDiffStyle}
              onDiffStyleChange={setDiffStyle}
              showViewModeToggle={false}
              allowSplit={canSplitDiff}
              isBinary={Boolean(fileDiffEntry?.is_binary)}
              maxHeightClassName="min-h-0 flex-1"
              className="min-h-0 flex-1 rounded-none border-0"
              testId="code-browser-pierre-diff"
              enableLineSelection
              selectedLines={diffSelection}
              onLineSelected={handleDiffLineSelected}
              lineAnnotations={diffAnnotations}
              renderAnnotation={renderDiffAnnotation}
              renderFallbackAnnotation={renderFallbackDiffAnnotation}
              hunkActions={hunkActions}
              emptyLabel={
                diffScope === 'branch'
                  ? pick({
                      zh: '当前文件在当前分支无累计差异',
                      en: 'No cumulative branch diff for this file',
                    })
                  : diffScope === 'latest_turn'
                    ? pick({
                        zh: '当前文件在最近提交中无差异',
                        en: 'No diff in latest commit for this file',
                      })
                    : pick({
                        zh: '当前文件无未提交差异',
                        en: 'No uncommitted diff for this file',
                      })
              }
            />
          </div>
        ) : (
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
                    const tokens = tokenizeLine(
                      lineText,
                      workspaceFile.language,
                    );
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
                                <TooltipContent>
                                  {t('cmt.verb')} C
                                </TooltipContent>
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
        )}
      </div>
    </div>
  );
}
