import {
  type InfiniteData,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query';
import {
  AlertCircle,
  ArrowLeft,
  ArrowUp,
  ArrowUpRight,
  Check,
  ChevronDown,
  ChevronRight,
  ChevronUp,
  CornerDownRight,
  ExternalLink,
  FolderGit2,
  GitPullRequest,
  Globe,
  Link2,
  MessageSquare,
  Plus,
  ShieldAlert,
  Sparkles,
  User,
  X,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ClipboardEvent,
  type DragEvent,
  type KeyboardEvent,
  type MouseEvent,
} from 'react';
import { useNavigate } from 'react-router';
import { toast } from 'sonner';

import { ITEM_DETAIL_COPY } from './item-detail-copy';
import {
  buildHonestRelayChain,
  classifySystemEventTone,
  extractCommentReplyQuote,
  extractLinkedSwarmId,
  extractReadOnlyChecklist,
  extractSwarmDispatches,
  findOpenAskComment,
  groupActivityComments,
  isLegalManualStatusTransition,
  localizeSystemCommentBody,
  MVP_STATUS_MENU_ITEMS,
  revokePendingAttachmentPreview,
  uploadAttachmentFiles,
  type ActivityTimelineEntry,
  type AskOptionItem,
  type PendingAttachmentItem,
  type SwarmDispatchEntry,
  type SwarmEntryStatus,
  type SystemEventTone,
} from './item-detail-helpers';
import { ItemDetailViewAskCard } from './ItemDetailViewAskCard';
import {
  CommentAttachmentsList,
  PendingAttachmentStrip,
} from './ItemDetailViewAttachments';
import {
  computeChildrenProgress,
  formatWorkItemNum,
  pureBotName,
  toBotItemStatusIcon,
} from './items-helpers';

import { BotAvatar } from '@/components/bot-avatar';
import { CollapsibleRegion } from '@/components/motion';
import { BotItemStatusIcon } from '@/components/status';
import { RelativeTime } from '@/components/time';
import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { paths } from '@/config/paths';
import {
  invalidateWorkItemQueries,
  queryKeys,
  useBots,
  useShell,
  useWorkItemCommentsQuery,
  useWorkItemDetailQuery,
  useWorkItemPendingInboxQueries,
  workItemQueryKeys,
} from '@/features/connection';
import { WorkItemPrBadge } from '@/features/mission-control';
import { useI18n } from '@/hooks/use-i18n';
import {
  ApiError,
  createIdempotencyKey,
  isBotColorToken,
  isBotIconName,
  type Bot,
  type InboxItem,
  type InboxResolveRequest,
  type WorkItemComment,
  type WorkItemCommentListResponse,
  type WorkItemDetailView,
  type WorkItemLink,
  type WorkItemStatus,
  type WorkItemView,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { getPrefsActions } from '@/store/prefs';
import { useWorkbenchActions, getWorkbenchActions } from '@/store/workbench';
import { cn } from '@/utils/cn';

function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  const tag = target.tagName;
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true;
  if (target.isContentEditable) return true;
  return Boolean(target.closest('[contenteditable="true"]'));
}

const OPEN_OVERLAY_SELECTOR =
  '[role="menu"], [role="listbox"], [role="dialog"], [role="alertdialog"]';

function hasOpenInteractiveOverlay(target: EventTarget | null): boolean {
  if (
    target instanceof Element &&
    Boolean(
      target.closest(
        `${OPEN_OVERLAY_SELECTOR}, [data-radix-popper-content-wrapper]`,
      ),
    )
  ) {
    return true;
  }
  if (document.querySelector(OPEN_OVERLAY_SELECTOR)) {
    return true;
  }
  const poppers = document.querySelectorAll(
    '[data-radix-popper-content-wrapper]',
  );
  for (const popper of poppers) {
    if (!popper.querySelector('[data-slot="tooltip-content"]')) {
      return true;
    }
  }
  return false;
}

function extractCommand(payload: Record<string, unknown>): string | undefined {
  if (typeof payload.command === 'string') return payload.command;
  if (typeof payload.command_or_args === 'string') {
    return payload.command_or_args;
  }
  return undefined;
}

function swarmStatusMeta(
  status: SwarmEntryStatus,
  pick: (labels: { zh: string; en: string }) => string,
): { label: string; dotClass: string } {
  switch (status) {
    case 'running':
      return {
        label: pick({ zh: '运行中', en: 'Running' }),
        dotClass: 'bg-running',
      };
    case 'needs_you':
      return {
        label: pick({ zh: '待确认', en: 'Needs you' }),
        dotClass: 'bg-warning-dot',
      };
    case 'waiting':
      return {
        label: pick({ zh: '等待中', en: 'Waiting' }),
        dotClass: 'bg-muted-foreground/70',
      };
    case 'submitted':
      return {
        label: pick({ zh: '已提交', en: 'Submitted' }),
        dotClass: 'bg-primary',
      };
    case 'done':
      return {
        label: pick({ zh: '已完成', en: 'Done' }),
        dotClass: 'bg-success',
      };
    case 'failed':
      return {
        label: pick({ zh: '失败', en: 'Failed' }),
        dotClass: 'bg-destructive',
      };
    case 'cancelled':
      return {
        label: pick({ zh: '已取消', en: 'Cancelled' }),
        dotClass: 'bg-muted-foreground/50',
      };
    case 'queued':
      return {
        label: pick({ zh: '排队中', en: 'Queued' }),
        dotClass: 'bg-muted-foreground/60',
      };
  }
}

function LinkKindIcon({ kind }: { kind: WorkItemLink['link_kind'] }) {
  switch (kind) {
    case 'github_pr':
      return <GitPullRequest aria-hidden className="size-3 shrink-0" />;
    case 'worktree':
      return <FolderGit2 aria-hidden className="size-3 shrink-0" />;
    case 'browser_tab':
      return <Globe aria-hidden className="size-3 shrink-0" />;
    case 'session':
      return <MessageSquare aria-hidden className="size-3 shrink-0" />;
    case 'swarm_task':
    case 'swarm_dispatch':
      return <Sparkles aria-hidden className="size-3 shrink-0" />;
    default:
      return <Link2 aria-hidden className="size-3 shrink-0" />;
  }
}

function MicroProgressRing({ done, total }: { done: number; total: number }) {
  const r = 5.2;
  const circumference = 2 * Math.PI * r;
  const ratio = total > 0 ? Math.min(1, Math.max(0, done / total)) : 0;
  return (
    <svg
      width={14}
      height={14}
      viewBox="0 0 14 14"
      aria-hidden="true"
      className="shrink-0 -rotate-90"
    >
      <circle
        cx={7}
        cy={7}
        r={r}
        fill="none"
        stroke="var(--border)"
        strokeWidth={1.6}
      />
      <circle
        cx={7}
        cy={7}
        r={r}
        fill="none"
        stroke="var(--foreground)"
        strokeWidth={1.6}
        strokeDasharray={circumference}
        strokeDashoffset={circumference * (1 - ratio)}
        strokeLinecap="round"
      />
    </svg>
  );
}

function UserAvatar({ size = 20 }: { size?: 18 | 20 }) {
  return (
    <span
      aria-hidden="true"
      data-testid="user-comment-avatar"
      className={cn(
        'inline-flex shrink-0 items-center justify-center rounded-[5px] border border-border bg-secondary text-foreground',
        size === 18 ? 'size-[18px]' : 'size-5',
      )}
    >
      <User
        aria-hidden="true"
        className={size === 18 ? 'size-2.5' : 'size-3'}
      />
    </span>
  );
}

function systemEventDotClass(tone: SystemEventTone): string {
  switch (tone) {
    case 'positive':
      return 'bg-emerald-500/80';
    case 'danger':
      return 'bg-destructive/80';
    case 'warning':
      return 'bg-amber-500/80';
    case 'accent':
      return 'bg-primary/70';
    default:
      return 'bg-muted-foreground/50';
  }
}

export interface ItemDetailViewProps {
  item: WorkItemView;
  /** 'panel' = 单会话右栏（Batch 7B 默认）；'drawer' = Mission Control 同层共享抽屉（Batch 8 v3）。 */
  mode?: 'panel' | 'drawer';
  canStepPrev: boolean;
  canStepNext: boolean;
  stepIndex?: number;
  stepTotal?: number;
  onBack: () => void;
  onStepPrev: () => void;
  onStepNext: () => void;
  onItemUpdated?: (updated: WorkItemView) => void;
  onSelectChildItem?: (child: WorkItemView) => void;
  /** 查看委派子项时，父项元信息（方案 B 元数据表 Parent 行）。 */
  parentItem?: { id: string; title: string; status?: WorkItemStatus } | null;
  onSelectParentItem?: (parentId: string) => void;
  /** 点击抽屉顶栏 `打开会话 ↗` 或协作链跳转时的回调。 */
  onOpenSession?: (item: WorkItemView) => void;
  /** 审批通过/拒绝成功后回调（通知上层立即失效并刷新列表）。 */
  onInboxResolved?: (inboxId: string, itemId: string) => void;
}

/**
 * C26 · 方案 A+ 终版 ItemDetail：
 * - 顶部 ← Home（有草稿首次 Esc 仅失焦）+ Sticky Header + MVP 6 态几何图标下拉框（无 Snooze）
 * - 描述 line-clamp-2 折叠 + 3 行元数据表（Assignee 纯名 / Chat ↗ / Done means）
 * - 诚实可跳协作链（零 @ 前缀，无交接自动隐藏，仅真实 planned 下游显虚线不可跳）
 * - 跨 Harness 原生 Sub-items 进度清单（100% 消费 work_items.parent_item_id，total===0 自动隐藏，实时 PATCH 与 POST）
 * - 中性卡片化 Activity 时间线（5 类卡 + 1–9 速选 + Shift+点选 + .security-surface 审批）+ 吸底 Replying to 回复条
 */
export function ItemDetailView({
  item: initialItem,
  mode = 'panel',
  canStepPrev,
  canStepNext,
  stepIndex = 1,
  stepTotal = 1,
  onBack,
  onStepPrev,
  onStepNext,
  onItemUpdated,
  onSelectChildItem,
  parentItem = null,
  onSelectParentItem,
  onOpenSession,
  onInboxResolved,
}: ItemDetailViewProps) {
  const { t, pick } = useI18n();
  const systemLang: 'zh' | 'en' =
    pick({ zh: 'zh', en: 'en' }) === 'en' ? 'en' : 'zh';
  const shell = useShell();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const openPanelTab = useWorkbenchActions().openPanelTab;

  // 服务端详情、子项、评论与待审投影统一走共享 TanStack Query 缓存
  const detailQuery = useWorkItemDetailQuery(initialItem.id);
  const commentsQuery = useWorkItemCommentsQuery(initialItem.id);
  const { bots } = useBots({ include_paused: true, include_archived: true });

  const item: WorkItemView = detailQuery.data ?? initialItem;
  const children = useMemo<WorkItemView[]>(
    () => detailQuery.data?.children ?? [],
    [detailQuery.data?.children],
  );
  const comments = commentsQuery.comments;
  const commentsHasMore = commentsQuery.hasMore;
  const loadingComments =
    commentsQuery.isLoading || commentsQuery.isFetchingNextPage;
  const inboxItems = useWorkItemPendingInboxQueries(item.pending_inbox_ids);
  const securityInboxItems = useMemo(
    () => inboxItems.filter((entry) => entry.kind !== 'choice'),
    [inboxItems],
  );
  const dependencies = useMemo(
    () => detailQuery.data?.dependencies ?? [],
    [detailQuery.data?.dependencies],
  );

  const linkedSwarmId = useMemo(
    () => extractLinkedSwarmId(item, children),
    [children, item],
  );
  const swarmTasksQuery = useQuery({
    queryKey: linkedSwarmId
      ? queryKeys.swarmTasks(linkedSwarmId)
      : (['swarm', 'none', 'tasks'] as const),
    queryFn: ({ signal }) =>
      shell && linkedSwarmId
        ? shell.api.listSwarmTasks(linkedSwarmId, signal)
        : Promise.resolve({ items: [], has_more: false, next_cursor: null }),
    enabled: Boolean(shell && linkedSwarmId),
    staleTime: 10_000,
    retry: false,
  });

  const swarmDispatches = useMemo<SwarmDispatchEntry[]>(
    () => extractSwarmDispatches(item, children, swarmTasksQuery.data?.items),
    [children, item, swarmTasksQuery.data?.items],
  );

  const [updatingStatus, setUpdatingStatus] = useState(false);
  const [forceDoneOpen, setForceDoneOpen] = useState(false);
  const [forceDoneReason, setForceDoneReason] = useState('');
  const [forceDoneGateMsg, setForceDoneGateMsg] = useState<string | null>(null);
  const [togglingChildId, setTogglingChildId] = useState<string | null>(null);
  const [newSubTitle, setNewSubTitle] = useState('');
  const [creatingSub, setCreatingSub] = useState(false);
  const [descExpanded, setDescExpanded] = useState(false);
  const [descTruncatable, setDescTruncatable] = useState(false);
  const [conflictNotice, setConflictNotice] = useState<string | null>(null);

  const [resolvingInboxId, setResolvingInboxId] = useState<string | null>(null);
  const [morphModeByInboxId, setMorphModeByInboxId] = useState<
    Record<string, 'idle' | 'allow' | 'deny' | 'deny-reason'>
  >({});
  const [denyReasonByInboxId, setDenyReasonByInboxId] = useState<
    Record<string, string>
  >({});

  // Ask / Reply / Attachment interaction state
  const [answeredAskIds, setAnsweredAskIds] = useState<Set<string>>(
    () => new Set(),
  );
  const [expandedAnsweredIds, setExpandedAnsweredIds] = useState<Set<string>>(
    () => new Set(),
  );
  const [prefilledOption, setPrefilledOption] = useState<{
    id: string;
    prefix: string;
  } | null>(null);
  const [replyDraft, setReplyDraft] = useState('');
  const [replyStripHidden, setReplyStripHidden] = useState(false);
  const [submittingReply, setSubmittingReply] = useState(false);
  const [pendingAttachments, setPendingAttachments] = useState<
    PendingAttachmentItem[]
  >([]);
  const [uploadingCount, setUploadingCount] = useState(0);
  const uploadingAttachments = uploadingCount > 0;
  const [expandedSupersededRunIds, setExpandedSupersededRunIds] = useState<
    Set<string>
  >(() => new Set());
  const [expandedSystemRunIds, setExpandedSystemRunIds] = useState<Set<string>>(
    () => new Set(),
  );
  const pendingAttachmentsRef = useRef<PendingAttachmentItem[]>([]);
  pendingAttachmentsRef.current = pendingAttachments;
  const mountedRef = useRef(true);
  const activeItemIdRef = useRef(item.id);
  activeItemIdRef.current = item.id;
  const [highlightedCommentId, setHighlightedCommentId] = useState<
    string | null
  >(null);

  const rootRef = useRef<HTMLDivElement>(null);
  const suppressEscapeOnceRef = useRef(false);
  const descRef = useRef<HTMLParagraphElement>(null);
  const replyInputRef = useRef<HTMLTextAreaElement>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const commentRefs = useRef<Map<string, HTMLDivElement>>(new Map());
  const highlightTimerRef = useRef<number | null>(null);

  const botById = useMemo(() => {
    const map = new Map<string, Bot>();
    for (const bot of bots) {
      map.set(bot.id, bot);
    }
    return map;
  }, [bots]);

  const botNameById = useMemo(() => {
    const map = new Map<string, string>();
    for (const bot of bots) {
      const display = pureBotName(bot.name);
      if (display) map.set(bot.id, display);
    }
    return map;
  }, [bots]);

  const renderBotAvatar = (
    botId: string | null | undefined,
    fallbackName: string,
    size: 18 | 20 = 18,
  ) => {
    const bot = botId ? botById.get(botId) : undefined;
    return (
      <BotAvatar
        botId={bot?.id ?? botId ?? undefined}
        avatar={bot?.avatar_ref ?? undefined}
        icon={bot?.icon && isBotIconName(bot.icon) ? bot.icon : undefined}
        color={bot?.color && isBotColorToken(bot.color) ? bot.color : undefined}
        name={fallbackName}
        size="xs"
        className={size === 20 ? 'size-5 rounded-[5px]' : undefined}
      />
    );
  };

  useEffect(() => {
    setDescExpanded(false);
    setReplyStripHidden(false);
    setConflictNotice(null);
    setForceDoneOpen(false);
    setForceDoneReason('');
    setForceDoneGateMsg(null);
    setAnsweredAskIds(new Set());
    setExpandedAnsweredIds(new Set());
    setExpandedSupersededRunIds(new Set());
    setExpandedSystemRunIds(new Set());
    setPrefilledOption(null);
    for (const att of pendingAttachmentsRef.current) {
      revokePendingAttachmentPreview(att.previewUrl);
    }
    setPendingAttachments([]);
    setUploadingCount(0);
    if (mode === 'panel') {
      rootRef.current?.focus();
    }
  }, [initialItem.id, mode]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (highlightTimerRef.current !== null) {
        window.clearTimeout(highlightTimerRef.current);
      }
      for (const att of pendingAttachmentsRef.current) {
        revokePendingAttachmentPreview(att.previewUrl);
      }
    };
  }, []);

  const syncDetailCache = useCallback(
    (updated: WorkItemView, nextChildren?: WorkItemView[]) => {
      queryClient.setQueryData<WorkItemDetailView>(
        workItemQueryKeys.detail(updated.id),
        (prev) => {
          const updatedDetail =
            'children' in updated && 'dependencies' in updated
              ? (updated as WorkItemDetailView)
              : null;
          return {
            ...updated,
            links: updated.links ?? prev?.links ?? [],
            children:
              nextChildren ?? updatedDetail?.children ?? prev?.children ?? [],
            dependencies:
              updatedDetail?.dependencies ?? prev?.dependencies ?? [],
          };
        },
      );
      invalidateWorkItemQueries(queryClient, updated.id);
    },
    [queryClient],
  );

  const scrollToAndHighlightComment = useCallback((commentId: string) => {
    const el = commentRefs.current.get(commentId);
    if (el) {
      el.scrollIntoView({ behavior: 'smooth', block: 'center' });
    }
    setHighlightedCommentId(commentId);
    if (highlightTimerRef.current !== null) {
      window.clearTimeout(highlightTimerRef.current);
    }
    highlightTimerRef.current = window.setTimeout(() => {
      setHighlightedCommentId(null);
    }, 1500);
  }, []);

  const handleStatusChange = useCallback(
    async (
      nextStatus: WorkItemStatus,
      forceOpts?: { force: true; reason: string },
    ) => {
      if (nextStatus === item.status || updatingStatus || !shell) return;
      setUpdatingStatus(true);
      setConflictNotice(null);
      try {
        const updated = await shell.api.patchWorkItem(item.id, {
          status: nextStatus,
          expected_revision: item.revision,
          ...(forceOpts
            ? { force: true, force_reason: forceOpts.reason.trim() }
            : {}),
        });
        setForceDoneOpen(false);
        setForceDoneReason('');
        setForceDoneGateMsg(null);
        syncDetailCache(updated);
        onItemUpdated?.(updated);
      } catch (err) {
        if (
          nextStatus === 'done' &&
          !forceOpts &&
          err instanceof ApiError &&
          err.code === 'WORK_ITEM_GATE_FAILED'
        ) {
          setForceDoneGateMsg(describeError(err).text);
          setForceDoneOpen(true);
          return;
        }
        const isConflict =
          err instanceof ApiError &&
          (err.status === 409 || err.code === 'REVISION_CONFLICT');
        if (isConflict) {
          const notice = pick({
            zh: '工作项已被其他端更新（409），已自动刷新最新状态。',
            en: 'Item was updated concurrently (409). Refreshed to latest revision.',
          });
          setConflictNotice(notice);
          toast.warning(notice);
          try {
            const latest = await shell.api.getWorkItem(item.id);
            syncDetailCache(latest, latest.children);
            onItemUpdated?.(latest);
          } catch {
            invalidateWorkItemQueries(queryClient, item.id);
          }
        } else {
          toast.error(describeError(err).text);
        }
      } finally {
        setUpdatingStatus(false);
      }
    },
    [
      item.id,
      item.revision,
      item.status,
      onItemUpdated,
      pick,
      queryClient,
      shell,
      syncDetailCache,
      updatingStatus,
    ],
  );

  const handleToggleSubItem = useCallback(
    async (child: WorkItemView) => {
      if (togglingChildId || !shell) return;
      const nextStatus: WorkItemStatus =
        child.status === 'done' ? 'in_progress' : 'done';
      setTogglingChildId(child.id);
      try {
        const updatedChild = await shell.api.patchWorkItem(child.id, {
          status: nextStatus,
          expected_revision: child.revision,
        });
        const nextChildren = children.map((c) =>
          c.id === updatedChild.id ? updatedChild : c,
        );
        const nextProgress = computeChildrenProgress(nextChildren);
        const nextParent: WorkItemView = { ...item, progress: nextProgress };
        syncDetailCache(nextParent, nextChildren);
        onItemUpdated?.(nextParent);
      } catch (err) {
        toast.error(describeError(err).text);
      } finally {
        setTogglingChildId(null);
      }
    },
    [children, item, onItemUpdated, shell, syncDetailCache, togglingChildId],
  );

  const handleCreateSubItem = useCallback(async () => {
    const trimmed = newSubTitle.trim();
    if (!trimmed || creatingSub || !shell) return;
    setCreatingSub(true);
    try {
      const created = await shell.api.createWorkItem({
        owner_bot_id: item.owner_bot_id,
        parent_item_id: item.id,
        title: trimmed,
        status: 'planned',
        project_id: item.project_id,
        worktree_id: item.worktree_id,
        session_id: item.session_id,
      });
      const nextChildren = [...children, created];
      const nextProgress = computeChildrenProgress(nextChildren);
      const nextParent: WorkItemView = { ...item, progress: nextProgress };
      syncDetailCache(nextParent, nextChildren);
      onItemUpdated?.(nextParent);
      setNewSubTitle('');
    } catch (err) {
      toast.error(describeError(err).text);
    } finally {
      setCreatingSub(false);
    }
  }, [
    children,
    creatingSub,
    item,
    newSubTitle,
    onItemUpdated,
    shell,
    syncDetailCache,
  ]);

  const handleResolveInbox = async (
    inboxItem: InboxItem,
    decision: 'allow' | 'deny',
    rememberScope: 'once' | 'session' = 'once',
    denyReason?: string,
  ) => {
    if (resolvingInboxId || !shell) return;
    setResolvingInboxId(inboxItem.id);
    const trimmedDenyNote =
      decision === 'deny' && denyReason?.trim() ? denyReason.trim() : undefined;
    const commonGuards = {
      decided_via: 'app' as const,
      expected_revision: inboxItem.revision,
      expected_args_hash: inboxItem.args_hash ?? undefined,
      note: trimmedDenyNote,
    };
    const payload: InboxResolveRequest =
      inboxItem.kind === 'browser_write'
        ? { kind: 'browser_write', decision, ...commonGuards }
        : inboxItem.kind === 'computer_foreground'
          ? { kind: 'computer_foreground', decision, ...commonGuards }
          : {
              kind: 'cmd',
              decision,
              remember_scope: rememberScope,
              ...commonGuards,
            };
    try {
      await shell.api.resolveInboxItem(inboxItem.id, payload);
      if (trimmedDenyNote) {
        await shell.api
          .createWorkItemComment(
            item.id,
            {
              body: pick({
                zh: `拒绝原因：${trimmedDenyNote}`,
                en: `Denial reason: ${trimmedDenyNote}`,
              }),
              author_kind: 'user',
              plain: true,
            },
            { idempotencyKey: createIdempotencyKey() },
          )
          .catch(() => undefined);
      }
      const refreshed = await shell.api.getWorkItem(item.id);
      syncDetailCache(refreshed, refreshed.children);
      void queryClient.invalidateQueries({
        queryKey: queryKeys.inboxItem(inboxItem.id),
      });
      void queryClient.invalidateQueries({ queryKey: queryKeys.inbox() });
      onItemUpdated?.(refreshed);
      setMorphModeByInboxId((prev) => ({
        ...prev,
        [inboxItem.id]: 'idle',
      }));
      onInboxResolved?.(inboxItem.id, item.id);
      toast.success(
        decision === 'deny'
          ? pick({ zh: '已拒绝审批请求', en: 'Approval denied' })
          : rememberScope === 'session'
            ? pick({
                zh: '已在本会话内允许执行',
                en: 'Allowed for this session',
              })
            : pick({ zh: '已批准请求', en: 'Approval granted' }),
      );
    } catch (err) {
      toast.error(describeError(err).text);
    } finally {
      setResolvingInboxId(null);
    }
  };

  const handleLoadMoreComments = async () => {
    if (!commentsHasMore || loadingComments) return;
    try {
      await commentsQuery.fetchNextPage();
    } catch (err) {
      toast.error(describeError(err).text);
    }
  };

  const openAsk = useMemo(
    () => findOpenAskComment(comments, answeredAskIds, item.active_ask),
    [answeredAskIds, comments, item.active_ask],
  );

  const handleFilesSelected = useCallback(
    async (files: FileList | File[] | null) => {
      if (!files || files.length === 0 || !shell) return;
      const list = Array.from(files);
      const targetItemId = item.id;
      setUploadingCount((prev) => prev + list.length);
      try {
        const uploaded = await uploadAttachmentFiles(
          shell.api,
          targetItemId,
          list,
        );
        // 异步上传完成前若已切换工作项或卸载组件，立即回收 blob: 预览 URL 并丢弃结果防串单
        if (!mountedRef.current || activeItemIdRef.current !== targetItemId) {
          for (const att of uploaded) {
            revokePendingAttachmentPreview(att.previewUrl);
          }
          return;
        }
        setPendingAttachments((prev) => [...prev, ...uploaded]);
      } catch (err) {
        if (mountedRef.current && activeItemIdRef.current === targetItemId) {
          toast.error(describeError(err).text);
        }
      } finally {
        if (mountedRef.current && activeItemIdRef.current === targetItemId) {
          setUploadingCount((prev) => Math.max(0, prev - list.length));
        }
      }
    },
    [item.id, shell],
  );

  const handleReplyPaste = useCallback(
    (event: ClipboardEvent<HTMLTextAreaElement>) => {
      const { files } = event.clipboardData;
      if (files.length > 0) {
        event.preventDefault();
        void handleFilesSelected(files);
      }
    },
    [handleFilesSelected],
  );

  const handleDockDrop = useCallback(
    (event: DragEvent<HTMLDivElement>) => {
      const { files } = event.dataTransfer;
      if (files.length > 0) {
        event.preventDefault();
        void handleFilesSelected(files);
      }
    },
    [handleFilesSelected],
  );

  const focusBottomReplyForAsk = useCallback(() => {
    setReplyStripHidden(false);
    requestAnimationFrame(() => {
      replyInputRef.current?.focus();
    });
  }, []);

  const submitAnswerOrComment = useCallback(
    async (params: {
      text: string;
      replyToAskId?: string;
      selectedOptionId?: string;
      selectedOptionLabel?: string;
      plainOverride?: boolean;
    }) => {
      const trimmed = params.text.trim();
      const attachmentUris = pendingAttachments.map((att) => att.uri);
      if (
        (!trimmed && !params.selectedOptionId && attachmentUris.length === 0) ||
        submittingReply ||
        uploadingAttachments ||
        !shell
      ) {
        return;
      }

      let effectiveSelectedId = params.selectedOptionId;
      let effectiveBody = trimmed;
      if (
        !effectiveSelectedId &&
        params.replyToAskId &&
        prefilledOption &&
        trimmed.startsWith(prefilledOption.prefix.trim())
      ) {
        effectiveSelectedId = prefilledOption.id;
        effectiveBody = trimmed.slice(prefilledOption.prefix.length).trim();
      }

      const isPlainWhileOpenAsk = Boolean(
        params.plainOverride ?? (!params.replyToAskId && openAsk),
      );

      setSubmittingReply(true);
      try {
        const buildCommentPayload = (bodyText: string) => ({
          body: bodyText,
          author_kind: 'user' as const,
          attachments: attachmentUris,
          ...(params.replyToAskId
            ? {
                reply_to_ask_id: params.replyToAskId,
                ...(effectiveSelectedId
                  ? { selected_option_id: effectiveSelectedId }
                  : {}),
              }
            : {}),
          ...(isPlainWhileOpenAsk ? { plain: true } : {}),
        });

        let created;
        try {
          created = await shell.api.createWorkItemComment(
            item.id,
            buildCommentPayload(effectiveBody),
            { idempotencyKey: createIdempotencyKey() },
          );
        } catch (firstErr) {
          // Mock FakeBackend still requires non-empty body (error code A0005);
          // real ello-server accepts body="" alongside selected_option_id or
          // attachments directly.
          const fallbackNonEmptyBody =
            params.selectedOptionLabel ||
            (attachmentUris.length > 0
              ? pendingAttachments.map((att) => att.filename).join(', ') ||
                'attachments'
              : '');
          if (
            firstErr instanceof ApiError &&
            firstErr.status === 422 &&
            firstErr.code === 'A0005' &&
            effectiveBody === '' &&
            fallbackNonEmptyBody
          ) {
            created = await shell.api.createWorkItemComment(
              item.id,
              buildCommentPayload(fallbackNonEmptyBody),
              { idempotencyKey: createIdempotencyKey() },
            );
          } else {
            throw firstErr;
          }
        }
        queryClient.setQueryData<InfiniteData<WorkItemCommentListResponse>>(
          workItemQueryKeys.comments(item.id),
          (prev) => {
            if (!prev || prev.pages.length === 0) {
              return {
                pageParams: [null],
                pages: [
                  {
                    items: [created],
                    has_more: false,
                    next_cursor: null,
                  },
                ],
              };
            }
            const alreadyExists = prev.pages.some((page) =>
              page.items.some((entry) => entry.id === created.id),
            );
            if (alreadyExists) return prev;
            const lastIdx = prev.pages.length - 1;
            return {
              ...prev,
              pages: prev.pages.map((page, idx) =>
                idx === lastIdx
                  ? { ...page, items: [...page.items, created] }
                  : page,
              ),
            };
          },
        );
        invalidateWorkItemQueries(queryClient, item.id);
        if (params.replyToAskId) {
          setAnsweredAskIds((prev) => {
            const next = new Set(prev);
            next.add(params.replyToAskId ?? '');
            return next;
          });
          void queryClient.invalidateQueries({ queryKey: queryKeys.inbox() });
          try {
            const latest = await shell.api.getWorkItem(item.id);
            if (created.kind !== 'answer' && latest.status === 'needs_you') {
              const patched = await shell.api.patchWorkItem(item.id, {
                status: 'in_progress',
                expected_revision: latest.revision,
              });
              syncDetailCache(patched, latest.children);
              onItemUpdated?.(patched);
            } else {
              syncDetailCache(latest, latest.children);
              onItemUpdated?.(latest);
            }
          } catch {
            invalidateWorkItemQueries(queryClient, item.id);
          }
        }
        setReplyDraft('');
        setPrefilledOption(null);
        for (const att of pendingAttachments) {
          revokePendingAttachmentPreview(att.previewUrl);
        }
        setPendingAttachments([]);
      } catch (err) {
        if (
          params.replyToAskId &&
          err instanceof ApiError &&
          (err.status === 409 || err.code === 'INBOX_ALREADY_RESOLVED')
        ) {
          toast.warning(pick(ITEM_DETAIL_COPY.askAlreadyHandled));
          invalidateWorkItemQueries(queryClient, item.id);
          void queryClient.invalidateQueries({ queryKey: queryKeys.inbox() });
        } else {
          toast.error(describeError(err).text);
        }
      } finally {
        setSubmittingReply(false);
      }
    },
    [
      item.id,
      onItemUpdated,
      openAsk,
      pendingAttachments,
      pick,
      prefilledOption,
      queryClient,
      shell,
      submittingReply,
      syncDetailCache,
      uploadingAttachments,
    ],
  );

  const handleOptionClick = useCallback(
    (
      event: MouseEvent<HTMLButtonElement>,
      option: AskOptionItem,
      askCommentId: string,
      _askQuestion: string,
    ) => {
      if (event.shiftKey || event.altKey) {
        const prefix = `${option.label} — `;
        setPrefilledOption({ id: option.id, prefix });
        setReplyDraft(prefix);
        setReplyStripHidden(false);
        requestAnimationFrame(() => {
          replyInputRef.current?.focus();
        });
        return;
      }
      void submitAnswerOrComment({
        text: '',
        replyToAskId: askCommentId,
        selectedOptionId: option.id,
        selectedOptionLabel: option.label,
      });
    },
    [submitAnswerOrComment],
  );

  const handleSubmitMultiSelect = useCallback(
    async (params: {
      askCommentId: string;
      inboxItemId?: string;
      selectedOptionIds: string[];
      selectedLabels: string[];
    }) => {
      const trimmedNote = replyDraft.trim();
      const hasAttachments = pendingAttachments.length > 0;
      if (
        (params.selectedOptionIds.length === 0 &&
          !trimmedNote &&
          !hasAttachments) ||
        submittingReply ||
        uploadingAttachments ||
        !shell
      ) {
        return;
      }

      // 未勾选预设选项但填写了补充说明或上传了附件：走统一答复评论接口，完整保留附件与文字。
      if (params.selectedOptionIds.length === 0) {
        await submitAnswerOrComment({
          text: trimmedNote,
          replyToAskId: params.askCommentId,
        });
        return;
      }

      const pendingChoiceInboxes = inboxItems.filter(
        (entry) => entry.kind === 'choice' && entry.state === 'pending',
      );
      const fallbackChoiceInbox =
        pendingChoiceInboxes.find(
          (entry) =>
            typeof entry.payload.comment_id === 'string' &&
            entry.payload.comment_id === params.askCommentId,
        ) ?? pendingChoiceInboxes[0];
      const targetInboxId =
        params.inboxItemId?.trim() || fallbackChoiceInbox?.id || '';

      if (!targetInboxId) {
        const fallbackBody = [params.selectedLabels.join(', '), trimmedNote]
          .filter(Boolean)
          .join('\n');
        await submitAnswerOrComment({
          text: fallbackBody,
          replyToAskId: params.askCommentId,
        });
        return;
      }

      setSubmittingReply(true);
      try {
        // 同时勾选多选项并携带待发附件时，先以 plain: true 落地附件评论（失败直接中止，
        // 绝不静默销毁 pendingAttachments）；后端 collectPlainUserNotesSinceInTx 会把这些
        // 附件一并带入随后 resolveInboxItem 触发的工作项回答唤醒报文。
        if (hasAttachments) {
          const attachmentUris = pendingAttachments.map((att) => att.uri);
          const attachmentFallbackBody = pendingAttachments
            .map((att) => att.filename)
            .join(', ');
          try {
            await shell.api.createWorkItemComment(
              item.id,
              {
                body: '',
                author_kind: 'user',
                attachments: attachmentUris,
                plain: true,
              },
              { idempotencyKey: createIdempotencyKey() },
            );
          } catch (attErr) {
            if (
              attErr instanceof ApiError &&
              attErr.status === 422 &&
              attErr.code === 'A0005'
            ) {
              await shell.api.createWorkItemComment(
                item.id,
                {
                  body: attachmentFallbackBody || 'attachments',
                  author_kind: 'user',
                  attachments: attachmentUris,
                  plain: true,
                },
                { idempotencyKey: createIdempotencyKey() },
              );
            } else {
              throw attErr;
            }
          }
          for (const att of pendingAttachments) {
            revokePendingAttachmentPreview(att.previewUrl);
          }
          setPendingAttachments([]);
        }

        const payload: InboxResolveRequest = {
          kind: 'choice',
          decision: 'selected',
          selected_option_ids: params.selectedOptionIds,
          decided_via: 'app',
          ...(trimmedNote ? { note: trimmedNote } : {}),
        };
        await shell.api.resolveInboxItem(targetInboxId, payload);
        setAnsweredAskIds((prev) => {
          const next = new Set(prev);
          next.add(params.askCommentId);
          return next;
        });
        invalidateWorkItemQueries(queryClient, item.id);
        void queryClient.invalidateQueries({
          queryKey: queryKeys.inboxItem(targetInboxId),
        });
        void queryClient.invalidateQueries({ queryKey: queryKeys.inbox() });
        try {
          const latest = await shell.api.getWorkItem(item.id);
          syncDetailCache(latest, latest.children);
          onItemUpdated?.(latest);
        } catch {
          invalidateWorkItemQueries(queryClient, item.id);
        }
        onInboxResolved?.(targetInboxId, item.id);
        setReplyDraft('');
        setPrefilledOption(null);
      } catch (err) {
        if (
          err instanceof ApiError &&
          (err.status === 409 || err.code === 'INBOX_ALREADY_RESOLVED')
        ) {
          toast.warning(pick(ITEM_DETAIL_COPY.askAlreadyHandled));
          invalidateWorkItemQueries(queryClient, item.id);
          void queryClient.invalidateQueries({ queryKey: queryKeys.inbox() });
        } else {
          toast.error(describeError(err).text);
        }
      } finally {
        setSubmittingReply(false);
      }
    },
    [
      item.id,
      inboxItems,
      onInboxResolved,
      onItemUpdated,
      pendingAttachments,
      pick,
      queryClient,
      replyDraft,
      shell,
      submitAnswerOrComment,
      submittingReply,
      syncDetailCache,
      uploadingAttachments,
    ],
  );

  const handleOpenSwarmDispatch = useCallback(
    (entry: SwarmDispatchEntry) => {
      if (entry.sessionId) {
        void navigate(paths.session.getHref(entry.sessionId));
        return;
      }
      if (entry.childItem) {
        onSelectChildItem?.(entry.childItem);
      }
    },
    [navigate, onSelectChildItem],
  );

  const handleOpenLink = (link: WorkItemLink) => {
    if (link.link_kind === 'github_pr') {
      openPanelTab({
        id: `pr:${link.target_ref}`,
        kind: 'pr',
        pr: link.target_ref,
      });
      return;
    }
    if (link.link_kind === 'worktree') {
      openPanelTab({ id: 'code', kind: 'code' });
      return;
    }
    if (link.link_kind === 'session' && link.target_ref) {
      void navigate(paths.session.getHref(link.target_ref));
      return;
    }
    if (
      link.link_kind === 'swarm_dispatch' ||
      link.link_kind === 'swarm_task'
    ) {
      const matched = swarmDispatches.find(
        (entry) =>
          entry.id === link.id || entry.ref.trim() === link.target_ref.trim(),
      );
      if (matched) {
        handleOpenSwarmDispatch(matched);
      }
      return;
    }
    if (link.link_kind === 'browser_tab' || link.link_kind === 'url') {
      if (/^https?:\/\//i.test(link.target_ref)) {
        window.open(link.target_ref, '_blank', 'noopener,noreferrer');
      } else {
        openPanelTab({ id: 'browser', kind: 'browser' });
      }
    }
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key === 'Escape') {
      if (
        event.defaultPrevented ||
        suppressEscapeOnceRef.current ||
        (event.target instanceof Node &&
          rootRef.current !== null &&
          !rootRef.current.contains(event.target)) ||
        hasOpenInteractiveOverlay(event.target)
      ) {
        suppressEscapeOnceRef.current = false;
        return;
      }
      event.preventDefault();
      event.stopPropagation();
      event.nativeEvent.stopPropagation();
      if (
        document.activeElement === replyInputRef.current &&
        (replyDraft.trim().length > 0 || pendingAttachments.length > 0)
      ) {
        replyInputRef.current?.blur();
        return;
      }
      if (isEditableTarget(event.target)) {
        (event.target as HTMLElement).blur();
        return;
      }
      onBack();
      return;
    }
    if ((event.metaKey || event.ctrlKey) && event.key === '[') {
      event.preventDefault();
      onBack();
      return;
    }
    if (event.metaKey || event.ctrlKey || event.altKey) return;
    if (isEditableTarget(event.target)) return;

    if (event.key === '[' && canStepPrev) {
      event.preventDefault();
      onStepPrev();
      return;
    }
    if (event.key === ']' && canStepNext) {
      event.preventDefault();
      onStepNext();
      return;
    }

    // 1–9 quick select on active Needs you ask card (N+1 focuses bottom reply box)
    if (openAsk && /^[1-9]$/.test(event.key)) {
      const idx = Number.parseInt(event.key, 10) - 1;
      if (idx === openAsk.ask.options.length) {
        event.preventDefault();
        focusBottomReplyForAsk();
        return;
      }
      const option = openAsk.ask.options[idx];
      if (option) {
        event.preventDefault();
        void submitAnswerOrComment({
          text: '',
          replyToAskId: openAsk.commentId,
          selectedOptionId: option.id,
          selectedOptionLabel: option.label,
        });
      }
    }
  };

  const visibleLinks = useMemo(
    () =>
      (item.links ?? []).filter(
        (l) =>
          l.link_kind !== 'inbox_item' &&
          l.link_kind !== 'session' &&
          l.link_kind !== 'swarm_dispatch' &&
          l.link_kind !== 'swarm_task',
      ),
    [item.links],
  );

  const sessionLink = useMemo(
    () => (item.links ?? []).find((l) => l.link_kind === 'session') ?? null,
    [item.links],
  );

  const relayChain = useMemo(
    () => buildHonestRelayChain(item, children),
    [children, item],
  );

  const isDrawer = mode === 'drawer';

  const parsedChecklist = useMemo(
    () => extractReadOnlyChecklist(item.description),
    [item.description],
  );
  const checklistSteps = parsedChecklist.steps;
  const checklistDoneCount = useMemo(
    () => checklistSteps.filter((s) => s.done).length,
    [checklistSteps],
  );
  const displayDescription = parsedChecklist.cleanDescription;

  useEffect(() => {
    if (!displayDescription) {
      setDescTruncatable(false);
      return;
    }
    const el = descRef.current;
    if (el && el.clientHeight > 0) {
      setDescTruncatable(el.scrollHeight > el.clientHeight + 1);
      return;
    }
    const lines = displayDescription.split('\n');
    setDescTruncatable(lines.length > 2 || displayDescription.length > 96);
  }, [displayDescription, descExpanded]);

  const effectiveProgress = useMemo(
    () =>
      children.length > 0 ? computeChildrenProgress(children) : item.progress,
    [children, item.progress],
  );

  const showSubItemsCard = isDrawer
    ? children.length > 0
    : children.length > 0 || effectiveProgress.total > 0;

  const showDrawerRelayCard =
    isDrawer && (Boolean(relayChain) || children.length > 0);
  const showPanelRelayCard = !isDrawer && Boolean(relayChain);

  const parentCrumbId = item.parent_item_id ?? parentItem?.id ?? null;
  const parentCrumbTitle =
    parentItem?.title ?? item.parent_title ?? parentCrumbId ?? '';
  const parentCrumbStatus: WorkItemStatus = parentItem?.status ?? 'in_progress';

  const currentStatusMeta =
    MVP_STATUS_MENU_ITEMS.find((entry) => entry.key === item.status) ??
    MVP_STATUS_MENU_ITEMS[1];

  const ownerName =
    pureBotName(item.owner_bot_name) ||
    botNameById.get(item.owner_bot_id) ||
    pureBotName(item.owner_bot_id);
  const itemNum = formatWorkItemNum(item.id);
  const hasValidCreatedAt = Number.isFinite(Date.parse(item.created_at));
  const chatSessionId = sessionLink?.target_ref ?? item.session_id;
  const chatTitle =
    sessionLink?.label ||
    pick({ zh: `${ownerName} 会话`, en: `${ownerName} chat` });

  const activityEntries = useMemo<ActivityTimelineEntry[]>(
    () => groupActivityComments(comments, answeredAskIds),
    [answeredAskIds, comments],
  );

  const showReplyStrip = Boolean(openAsk && !replyStripHidden);

  const handleOpenBoundChat = useCallback(() => {
    if (!chatSessionId) return;
    if (onOpenSession) {
      onOpenSession(item);
      return;
    }
    const wb = getWorkbenchActions();
    wb.setPendingItemDetailId(item.id);
    wb.setActiveTab('info');
    getPrefsActions().setRightPanelOpen(true);
    void navigate(paths.session.getHref(chatSessionId));
  }, [chatSessionId, item, navigate, onOpenSession]);

  return (
    <div
      ref={rootRef}
      tabIndex={-1}
      onKeyDown={handleKeyDown}
      data-testid="item-detail-view"
      className="@container flex h-full min-h-0 flex-col bg-card outline-none"
    >
      {/* Panel-only pure top return bar (`← Home`); Drawer mode omits top bar & aligns × with title */}
      {!isDrawer ? (
        <div className="flex h-[34px] shrink-0 items-center justify-between gap-2 px-2.5">
          <button
            type="button"
            onClick={onBack}
            className="inline-flex items-center gap-1.5 rounded-[5px] px-1.5 py-1 text-[12px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
          >
            <ArrowLeft aria-hidden className="size-3.5" />
            <span>{pick({ zh: '返回概览', en: 'Home' })}</span>
          </button>
        </div>
      ) : null}

      {/* Sticky Detail Header (Scheme B: clean top, drawer × aligned to title first line) */}
      <div
        className={cn(
          'sticky top-0 z-10 shrink-0 border-b border-border/70 bg-card px-3.5 pb-2.5',
          isDrawer ? 'pt-3' : 'pt-0.5',
        )}
      >
        <div className="flex items-start justify-between gap-2">
          <h2 className="line-clamp-2 min-w-0 flex-1 text-[14.5px] leading-[20px] font-semibold text-foreground">
            <span className="mr-1 font-mono font-normal text-muted-foreground tabular-nums">
              {itemNum}
            </span>
            {item.title}
          </h2>
          {isDrawer ? (
            <button
              type="button"
              aria-label={pick({ zh: '关闭详情', en: 'Close detail' })}
              onClick={onBack}
              className="-mr-1 inline-flex size-6 shrink-0 items-center justify-center rounded-[6px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
            >
              <X aria-hidden className="size-3.5" />
            </button>
          ) : null}
        </div>

        {/* MVP 6-State Geometric Icon Dropdown (strictly NO P1 Snooze) + source/time */}
        <div className="mt-1.5 flex items-center gap-1.5">
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <button
                type="button"
                disabled={updatingStatus}
                title={pick({ zh: '工作项状态', en: 'Item status' })}
                data-testid="item-status-trigger"
                className="-ml-1.5 inline-flex h-6 shrink-0 items-center gap-1.5 rounded-[6px] px-1.5 text-[12px] font-medium text-foreground transition-colors hover:bg-accent focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
              >
                <BotItemStatusIcon
                  status={toBotItemStatusIcon(
                    item.status,
                    item.pending_inbox_count,
                  )}
                />
                <span>
                  {currentStatusMeta
                    ? pick({
                        zh: currentStatusMeta.zhButtonLabel,
                        en: currentStatusMeta.buttonLabel,
                      })
                    : pick({ zh: '进行中', en: 'In progress' })}
                </span>
                <ChevronDown
                  aria-hidden
                  className="size-3 text-muted-foreground"
                />
              </button>
            </DropdownMenuTrigger>
            <DropdownMenuContent
              align="start"
              data-testid="item-status-menu"
              onEscapeKeyDown={(event) => {
                event.stopPropagation();
                suppressEscapeOnceRef.current = true;
                window.setTimeout(() => {
                  suppressEscapeOnceRef.current = false;
                }, 0);
              }}
              className="w-[184px] rounded-[10px] border border-border bg-popover p-1 shadow-popover"
            >
              {MVP_STATUS_MENU_ITEMS.map((entry) => {
                const isCurrent = entry.key === item.status;
                const isAllowed = isLegalManualStatusTransition(
                  item.status,
                  entry.key,
                  Boolean(openAsk),
                );
                return (
                  <DropdownMenuItem
                    key={entry.key}
                    disabled={!isAllowed}
                    onClick={() => {
                      if (!isAllowed) return;
                      void handleStatusChange(entry.key);
                    }}
                    className={cn(
                      'flex h-[29px] cursor-pointer items-center gap-2 rounded-[6px] px-2 text-[12.5px]',
                      isCurrent ? 'text-muted-foreground' : 'text-foreground',
                      !isAllowed && 'cursor-not-allowed opacity-45',
                    )}
                  >
                    <span className="inline-flex w-[15px] justify-center">
                      <BotItemStatusIcon
                        status={toBotItemStatusIcon(entry.key, 0)}
                      />
                    </span>
                    <span className="flex-1 truncate">
                      {pick({ zh: entry.zhLabel, en: entry.label })}
                    </span>
                    {isCurrent ? (
                      <Check
                        aria-hidden
                        className="size-3.5 shrink-0 text-muted-foreground"
                      />
                    ) : null}
                  </DropdownMenuItem>
                );
              })}
            </DropdownMenuContent>
          </DropdownMenu>

          <span
            data-testid="item-status-meta"
            className="min-w-0 truncate text-[11.5px] text-muted-foreground tabular-nums"
          >
            ·{' '}
            {pick({
              zh: `工作项 ${itemNum.replace('#', '')}`,
              en: `Item ${itemNum.replace('#', '')}`,
            })}
            {hasValidCreatedAt ? (
              <>
                {' · '}
                <RelativeTime value={item.created_at} mode="ago" />
              </>
            ) : null}
          </span>
        </div>

        {/* Linked resource pills (PR / worktree -> Files tab) */}
        {visibleLinks.length > 0 ? (
          <div className="mt-2 flex flex-wrap gap-1.5">
            {visibleLinks.map((link) => (
              <button
                key={link.id}
                type="button"
                onClick={() => {
                  handleOpenLink(link);
                }}
                className="inline-flex h-[22px] max-w-full items-center gap-1 rounded-[6px] border border-border bg-secondary px-2 font-mono text-[11px] text-foreground transition-colors hover:border-[var(--input)] hover:bg-accent focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
              >
                <LinkKindIcon kind={link.link_kind} />
                <span className="truncate">
                  {link.label || link.target_ref}
                </span>
                {link.github_snapshot ? (
                  <WorkItemPrBadge snapshot={link.github_snapshot} compact />
                ) : null}
                {link.link_kind === 'url' ? (
                  <ExternalLink
                    aria-hidden
                    className="size-2.5 shrink-0 text-muted-foreground"
                  />
                ) : null}
              </button>
            ))}
          </div>
        ) : null}
      </div>

      {/* Scrollable Body */}
      <div className="min-h-0 flex-1 space-y-3 overflow-y-auto overscroll-contain px-3.5 py-3">
        {conflictNotice ? (
          <div
            role="alert"
            data-testid="item-revision-conflict"
            className="flex items-start gap-2 rounded-lg border border-border bg-foreground/[0.03] px-2.5 py-2 text-xs text-foreground"
          >
            <AlertCircle
              aria-hidden
              className="mt-0.5 size-3.5 shrink-0 text-warning"
            />
            <span className="min-w-0 flex-1 leading-snug">
              {conflictNotice}
            </span>
          </div>
        ) : null}

        {forceDoneOpen ? (
          <div
            role="region"
            data-testid="force-done-prompt"
            className="space-y-2 rounded-[9px] border border-border bg-foreground/[0.03] p-2.5 text-xs text-foreground"
          >
            <div className="flex items-start gap-1.5">
              <AlertCircle
                aria-hidden
                className="mt-0.5 size-3.5 shrink-0 text-warning"
              />
              <div className="min-w-0 flex-1 space-y-0.5">
                <p className="font-medium text-foreground">
                  {pick(ITEM_DETAIL_COPY.forceDoneBanner)}
                </p>
                {forceDoneGateMsg ? (
                  <p className="text-[11px] text-muted-foreground">
                    {forceDoneGateMsg}
                  </p>
                ) : null}
              </div>
            </div>
            <input
              type="text"
              data-testid="force-done-reason-input"
              value={forceDoneReason}
              onChange={(event) => {
                setForceDoneReason(event.target.value);
              }}
              placeholder={pick(ITEM_DETAIL_COPY.forceDoneReasonPlaceholder)}
              className="h-7 w-full rounded-[6px] border border-border bg-background px-2 text-xs text-foreground placeholder:text-muted-foreground focus:border-[var(--input)] focus:outline-none"
            />
            <div className="flex items-center justify-end gap-1.5">
              <Button
                type="button"
                variant="ghost"
                size="xs"
                onClick={() => {
                  setForceDoneOpen(false);
                  setForceDoneReason('');
                }}
              >
                {pick(ITEM_DETAIL_COPY.cancelAction)}
              </Button>
              <Button
                type="button"
                size="xs"
                disabled={!forceDoneReason.trim() || updatingStatus}
                data-testid="force-done-confirm-btn"
                onClick={() => {
                  void handleStatusChange('done', {
                    force: true,
                    reason: forceDoneReason.trim(),
                  });
                }}
              >
                {pick(ITEM_DETAIL_COPY.forceDoneConfirm)}
              </Button>
            </div>
          </div>
        ) : null}

        {/* Description (line-clamp-2 + Show more/less only when actually truncated) */}
        {displayDescription ? (
          <div>
            <p
              ref={descRef}
              className={cn(
                'text-[12.5px] leading-[18px] whitespace-pre-wrap text-muted-foreground',
                !descExpanded && 'line-clamp-2',
              )}
            >
              {displayDescription}
            </p>
            {descTruncatable || descExpanded ? (
              <button
                type="button"
                onClick={() => {
                  setDescExpanded((prev) => !prev);
                }}
                className="mt-0.5 text-[11.5px] font-medium text-muted-foreground hover:text-foreground hover:underline"
              >
                {descExpanded
                  ? t('itemDetail.showLess')
                  : t('itemDetail.showMore')}
              </button>
            ) : null}
          </div>
        ) : null}

        {/* Shared Metadata Table (Scheme B): Assignee / Chat / Parent / Done means */}
        <dl className="grid grid-cols-[76px_minmax(0,1fr)] items-center gap-x-2.5 gap-y-2 text-[12px]">
          <dt className="self-start pt-0.5 text-muted-foreground">
            {pick({ zh: '负责人', en: 'Assignee' })}
          </dt>
          <dd className="flex min-w-0 items-center gap-1.5 text-foreground">
            {renderBotAvatar(item.owner_bot_id, ownerName, 18)}
            <span className="truncate">{ownerName}</span>
          </dd>

          {chatSessionId ? (
            <>
              <dt className="self-start pt-0.5 text-muted-foreground">
                {pick({ zh: '会话', en: 'Chat' })}
              </dt>
              <dd className="flex min-w-0 items-center">
                <button
                  type="button"
                  data-testid="item-chat-row"
                  title={chatTitle}
                  onClick={handleOpenBoundChat}
                  className="group inline-flex max-w-full min-w-0 items-center gap-1.5 rounded-[5px] py-0.5 pr-1 text-left text-foreground transition-colors focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
                >
                  <MessageSquare
                    aria-hidden
                    className="size-[13px] shrink-0 text-muted-foreground transition-colors group-hover:text-foreground"
                  />
                  <span className="min-w-0 truncate underline-offset-2 group-hover:underline">
                    {chatTitle}
                  </span>
                  <ExternalLink
                    aria-hidden
                    className="size-3 shrink-0 text-muted-foreground/75 transition-colors group-hover:text-foreground"
                  />
                </button>
              </dd>
            </>
          ) : null}

          {parentCrumbId ? (
            <>
              <dt className="self-start pt-0.5 text-muted-foreground">
                {pick({ zh: '父项', en: 'Parent' })}
              </dt>
              <dd className="flex min-w-0 items-center">
                <button
                  type="button"
                  data-testid="item-parent-row"
                  title={`${formatWorkItemNum(parentCrumbId)} ${parentCrumbTitle}`}
                  onClick={() => {
                    onSelectParentItem?.(parentCrumbId);
                  }}
                  className="group inline-flex max-w-full min-w-0 items-center gap-1.5 rounded-[5px] py-0.5 pr-1 text-left text-foreground transition-colors focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
                >
                  <span className="inline-flex shrink-0 items-center justify-center">
                    <BotItemStatusIcon
                      status={toBotItemStatusIcon(parentCrumbStatus, 0)}
                    />
                  </span>
                  <span className="min-w-0 truncate underline-offset-2 group-hover:underline">
                    <span className="mr-1 font-mono text-[11px] text-muted-foreground tabular-nums">
                      {formatWorkItemNum(parentCrumbId)}
                    </span>
                    {parentCrumbTitle}
                  </span>
                  <ArrowUpRight
                    aria-hidden
                    className="size-3 shrink-0 text-muted-foreground/75 transition-colors group-hover:text-foreground"
                  />
                </button>
              </dd>
            </>
          ) : null}

          {item.done_means ? (
            <>
              <dt className="self-start pt-0.5 text-muted-foreground">
                {pick({ zh: '完成标准', en: 'Done means' })}
              </dt>
              <dd className="min-w-0 text-foreground">{item.done_means}</dd>
            </>
          ) : null}

          {item.blocked_by_item_ids.length > 0 ? (
            <>
              <dt className="self-start pt-0.5 text-muted-foreground">
                {pick(ITEM_DETAIL_COPY.blockedByLabel)}
              </dt>
              <dd
                data-testid="item-blocked-by-row"
                className="flex flex-wrap items-center gap-1"
              >
                {item.blocked_by_item_ids.map((depId) => (
                  <button
                    key={depId}
                    type="button"
                    onClick={() => {
                      onSelectParentItem?.(depId);
                    }}
                    className="inline-flex h-5 items-center rounded-[5px] border border-border bg-secondary px-1.5 font-mono text-[11px] text-warning hover:bg-accent"
                  >
                    {formatWorkItemNum(depId)}
                  </button>
                ))}
              </dd>
            </>
          ) : dependencies.length > 0 ? (
            <>
              <dt className="self-start pt-0.5 text-muted-foreground">
                {pick(ITEM_DETAIL_COPY.dependsOnLabel)}
              </dt>
              <dd
                data-testid="item-depends-on-row"
                className="flex flex-wrap items-center gap-1"
              >
                {dependencies.map((dep) => (
                  <button
                    key={dep.depends_on_item_id}
                    type="button"
                    onClick={() => {
                      onSelectParentItem?.(dep.depends_on_item_id);
                    }}
                    className="inline-flex h-5 items-center rounded-[5px] border border-border bg-secondary px-1.5 font-mono text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground"
                  >
                    {formatWorkItemNum(dep.depends_on_item_id)}
                  </button>
                ))}
              </dd>
            </>
          ) : null}
        </dl>

        {/* Lightweight restrained Swarm / dispatch:<id> status pills with direct child-session jump */}
        {swarmDispatches.length > 0 ? (
          <section
            data-testid="item-swarm-dispatches"
            className="flex flex-col gap-1.5 rounded-[9px] border border-border bg-foreground/[0.02] px-2.5 py-2"
          >
            <div className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
              <Sparkles aria-hidden className="size-3 shrink-0" />
              <span>{pick({ zh: 'Swarm 派发', en: 'Swarm dispatches' })}</span>
              <span className="font-mono tabular-nums">
                {swarmDispatches.length}
              </span>
            </div>
            <div className="flex flex-wrap items-center gap-1.5">
              {swarmDispatches.map((entry) => {
                const statusMeta = swarmStatusMeta(entry.status, pick);
                const clickable = Boolean(entry.sessionId || entry.childItem);
                const pillContent = (
                  <>
                    <span
                      aria-hidden="true"
                      className={cn(
                        'size-1.5 shrink-0 rounded-full',
                        statusMeta.dotClass,
                      )}
                    />
                    {entry.botName ? (
                      <span className="shrink-0 font-medium text-foreground">
                        {entry.botName}
                      </span>
                    ) : null}
                    <span className="min-w-0 truncate">{entry.label}</span>
                    <span className="shrink-0 text-[10.5px] text-muted-foreground">
                      {statusMeta.label}
                    </span>
                    {entry.sessionId ? (
                      <ArrowUpRight
                        aria-hidden="true"
                        className="size-3 shrink-0 text-muted-foreground"
                      />
                    ) : null}
                  </>
                );
                if (clickable) {
                  return (
                    <button
                      key={entry.id}
                      type="button"
                      data-testid={`swarm-dispatch-pill-${entry.id}`}
                      title={
                        entry.sessionId
                          ? `${entry.ref} -> ${entry.sessionId}`
                          : entry.ref
                      }
                      onClick={() => {
                        handleOpenSwarmDispatch(entry);
                      }}
                      className="inline-flex h-6 max-w-full items-center gap-1.5 rounded-[6px] border border-border bg-secondary px-2 text-[11.5px] text-foreground transition-colors hover:border-[var(--input)] hover:bg-accent focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
                    >
                      {pillContent}
                    </button>
                  );
                }
                return (
                  <span
                    key={entry.id}
                    data-testid={`swarm-dispatch-pill-${entry.id}`}
                    title={entry.ref}
                    className="inline-flex h-6 max-w-full items-center gap-1.5 rounded-[6px] border border-dashed border-border px-2 text-[11.5px] text-muted-foreground"
                  >
                    {pillContent}
                  </span>
                );
              })}
            </div>
          </section>
        ) : null}

        {/* Honest Click-to-Jump Collaboration Relay Strip (auto-hidden when single-bot) */}
        {showPanelRelayCard || showDrawerRelayCard ? (
          <section
            data-testid="honest-relay-strip"
            className="flex flex-col gap-1.5 rounded-[9px] border border-border bg-foreground/[0.02] px-2.5 py-2"
          >
            <div className="flex items-center text-[11px] text-muted-foreground">
              <span>{pick({ zh: '协作链', en: 'Collaboration' })}</span>
            </div>
            <div className="flex flex-wrap items-center gap-1">
              {relayChain?.upstream ? (
                <>
                  <button
                    type="button"
                    data-testid="relay-upstream-node"
                    title={relayChain.upstream.sessionLabel}
                    onClick={() => {
                      const target = relayChain.upstream;
                      if (!target) return;
                      // 1) In drawer mode with parent itemId -> switch in-place to parent ItemDetail
                      if (isDrawer && parentCrumbId) {
                        onSelectParentItem?.(parentCrumbId);
                        return;
                      }
                      // 2) In panel mode with parent itemId -> same bot switches in-place; cross-bot pins pendingItemDetailId
                      if (!isDrawer && parentCrumbId) {
                        if (target.botId === item.owner_bot_id) {
                          onSelectParentItem?.(parentCrumbId);
                          return;
                        }
                        const wb = getWorkbenchActions();
                        wb.setPendingItemDetailId(parentCrumbId);
                        wb.setActiveTab('info');
                        getPrefsActions().setRightPanelOpen(true);
                      }
                      if (target.sessionId) {
                        void navigate(paths.session.getHref(target.sessionId));
                      } else {
                        void navigate(paths.bot.getHref(target.botId));
                      }
                    }}
                    className="inline-flex h-6 items-center gap-1.5 rounded-[6px] border border-border bg-secondary pr-2 pl-1 text-[12px] text-foreground transition-colors hover:border-[var(--input)] hover:bg-accent focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
                  >
                    {renderBotAvatar(
                      relayChain.upstream.botId,
                      relayChain.upstream.name,
                      18,
                    )}
                    <span>{relayChain.upstream.name}</span>
                    <ArrowUpRight
                      aria-hidden
                      className="size-3 text-muted-foreground"
                    />
                  </button>
                  <span
                    aria-hidden
                    className="text-[11px] text-muted-foreground/65"
                  >
                    →
                  </span>
                </>
              ) : null}

              <span className="inline-flex h-6 items-center gap-1.5 rounded-[6px] border border-[var(--ring)] bg-background pr-2 pl-1 text-[12px] font-semibold text-foreground">
                {renderBotAvatar(item.owner_bot_id, ownerName, 18)}
                <span>{ownerName}</span>
              </span>

              {isDrawer && children.length > 0 ? (
                <>
                  <span
                    aria-hidden
                    className="text-[11px] text-muted-foreground/65"
                  >
                    →
                  </span>
                  {children.map((child) => {
                    const childOwner = pureBotName(
                      child.owner_bot_name || child.owner_bot_id,
                    );
                    return (
                      <button
                        key={child.id}
                        type="button"
                        data-testid={`relay-child-${child.id}`}
                        onClick={() => {
                          onSelectChildItem?.(child);
                        }}
                        className="inline-flex h-6 items-center gap-1.5 rounded-[6px] border border-border bg-secondary pr-2 pl-1 text-[12px] text-foreground transition-colors hover:border-[var(--input)] hover:bg-accent focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
                      >
                        {renderBotAvatar(child.owner_bot_id, childOwner, 18)}
                        <span>{childOwner}</span>
                        <span className="font-mono text-[10.5px] text-muted-foreground tabular-nums">
                          {formatWorkItemNum(child.id)}
                        </span>
                      </button>
                    );
                  })}
                </>
              ) : (
                (relayChain?.plannedDownstream ?? []).map((node) => (
                  <span
                    key={node.itemId}
                    className="inline-flex items-center gap-1"
                  >
                    <span
                      aria-hidden
                      className="text-[11px] text-muted-foreground/45"
                    >
                      ⇢
                    </span>
                    <span
                      data-testid={`relay-planned-${node.botId}`}
                      title={pick({
                        zh: '尚未开始，暂无会话',
                        en: 'Not started yet, no session',
                      })}
                      className="inline-flex h-6 cursor-default items-center gap-1.5 rounded-[6px] border border-dashed border-border px-2 text-[12px] text-muted-foreground"
                    >
                      <BotItemStatusIcon status="planned" />
                      <span>{node.name}</span>
                      <span className="text-[10px]">
                        {pick({ zh: '待开始', en: 'Planned' })}
                      </span>
                    </span>
                  </span>
                ))
              )}
            </div>
          </section>
        ) : null}

        {/* Delegated Sub-items Card (drawer: navigation-only; panel: interactive C26) */}
        {showSubItemsCard ? (
          <section
            data-testid="sub-items-card"
            className="flex flex-col gap-1 rounded-[10px] border border-border bg-foreground/[0.02] px-2.5 py-2"
          >
            <div className="flex items-center gap-1.5 pb-0.5 text-[12px] font-semibold text-foreground">
              <MicroProgressRing
                done={effectiveProgress.done}
                total={effectiveProgress.total}
              />
              <span>
                {isDrawer
                  ? pick({ zh: '委派子项', en: 'Delegated items' })
                  : pick({ zh: '子项', en: 'Sub-items' })}
              </span>
              <span
                data-testid="sub-items-ratio"
                className="font-normal text-muted-foreground tabular-nums"
              >
                {effectiveProgress.done}/{effectiveProgress.total}
              </span>
            </div>

            <div className="flex flex-col gap-0.5">
              {children.map((child) => {
                const isDone = child.status === 'done';
                const childOwner = pureBotName(
                  child.owner_bot_name || child.owner_bot_id,
                );
                if (isDrawer) {
                  return (
                    <button
                      key={child.id}
                      type="button"
                      data-sub-item-id={child.id}
                      data-testid={`drawer-delegated-child-${child.id}`}
                      onClick={() => {
                        onSelectChildItem?.(child);
                      }}
                      className="flex min-h-[28px] w-full items-center gap-2 rounded-[6px] px-1.5 text-left text-[12px] transition-colors hover:bg-accent focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
                    >
                      <BotItemStatusIcon
                        status={toBotItemStatusIcon(
                          child.status,
                          child.pending_inbox_count,
                        )}
                      />
                      <span className="shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums">
                        {formatWorkItemNum(child.id)}
                      </span>
                      <span
                        className={cn(
                          'min-w-0 flex-1 truncate',
                          isDone ? 'text-muted-foreground' : 'text-foreground',
                        )}
                      >
                        {child.title}
                      </span>
                      <span className="shrink-0 text-[11px] text-muted-foreground">
                        {childOwner}
                      </span>
                    </button>
                  );
                }
                return (
                  <div
                    key={child.id}
                    data-sub-item-id={child.id}
                    className="flex min-h-[28px] items-center gap-2 rounded-[6px] px-1.5 text-[12px] transition-colors hover:bg-accent"
                  >
                    <button
                      type="button"
                      disabled={togglingChildId === child.id}
                      aria-label={pick({
                        zh: `切换 ${child.title} 完成状态`,
                        en: `Toggle ${child.title}`,
                      })}
                      onClick={() => {
                        void handleToggleSubItem(child);
                      }}
                      className="inline-flex size-[18px] shrink-0 items-center justify-center rounded hover:bg-background/60 focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
                    >
                      <BotItemStatusIcon
                        status={toBotItemStatusIcon(
                          child.status,
                          child.pending_inbox_count,
                        )}
                      />
                    </button>
                    <button
                      type="button"
                      onClick={() => {
                        onSelectChildItem?.(child);
                      }}
                      className={cn(
                        'min-w-0 flex-1 truncate text-left focus-visible:outline-none',
                        isDone
                          ? 'text-muted-foreground line-through'
                          : 'text-foreground',
                      )}
                    >
                      {child.title}
                    </button>
                    <span className="shrink-0 text-[11px] text-muted-foreground">
                      {childOwner}
                    </span>
                  </div>
                );
              })}
            </div>

            {/* Quick add sub-item row: only in panel mode when depth < 3 (depth === 3 is max tree depth) */}
            {!isDrawer && item.depth < 3 ? (
              <div className="flex items-center gap-1.5 px-1.5 pt-0.5">
                <Plus
                  aria-hidden
                  className="size-3 shrink-0 text-muted-foreground"
                />
                <input
                  type="text"
                  value={newSubTitle}
                  disabled={creatingSub}
                  onChange={(event) => {
                    setNewSubTitle(event.target.value);
                  }}
                  onKeyDown={(event) => {
                    if (
                      event.key === 'Enter' &&
                      !event.nativeEvent.isComposing &&
                      newSubTitle.trim()
                    ) {
                      event.preventDefault();
                      void handleCreateSubItem();
                    }
                  }}
                  placeholder={pick({
                    zh: '添加子步骤…',
                    en: 'Add sub-step…',
                  })}
                  aria-label={pick({
                    zh: '添加子步骤…',
                    en: 'Add sub-step…',
                  })}
                  className="h-6 min-w-0 flex-1 border-none bg-transparent text-[11.5px] text-foreground placeholder:text-muted-foreground focus:outline-none"
                />
              </div>
            ) : null}
          </section>
        ) : null}

        {/* Purely Read-Only Execution Checklist Card (never a button, never mutates status, auto-hidden when 0 steps) */}
        {checklistSteps.length > 0 ? (
          <section
            data-testid="readonly-checklist-card"
            className="flex flex-col gap-1 rounded-[10px] border border-border bg-foreground/[0.02] px-2.5 py-2"
          >
            <div className="flex items-center gap-1.5 pb-0.5 text-[12px] font-semibold text-foreground">
              <MicroProgressRing
                done={checklistDoneCount}
                total={checklistSteps.length}
              />
              <span>{pick({ zh: '检查清单', en: 'Checklist' })}</span>
              <span
                data-testid="readonly-checklist-ratio"
                className="font-normal text-muted-foreground tabular-nums"
              >
                {checklistDoneCount}/{checklistSteps.length}
              </span>
            </div>
            <div className="flex flex-col gap-0.5">
              {checklistSteps.map((step, idx) => (
                <div
                  key={`${String(idx)}-${step.text}`}
                  data-testid="readonly-checklist-row"
                  className={cn(
                    'flex min-h-[25px] cursor-default items-center gap-2 px-1 py-0.5 text-[12px] select-text',
                    step.done ? 'text-muted-foreground' : 'text-foreground',
                  )}
                >
                  <BotItemStatusIcon
                    status={step.done ? 'done' : 'in_progress'}
                  />
                  <span className="min-w-0 flex-1 leading-snug">
                    {step.text}
                  </span>
                </div>
              ))}
            </div>
          </section>
        ) : null}

        {/* Projected pending security approvals (.security-surface -> POST /v1/inbox/{id}/resolve; choice excluded) */}
        {securityInboxItems.length > 0 ? (
          <div className="space-y-2">
            {securityInboxItems.map((inboxItem) => {
              const command = extractCommand(inboxItem.payload);
              const busy = resolvingInboxId === inboxItem.id;
              return (
                <article
                  key={inboxItem.id}
                  data-testid={`projected-inbox-${inboxItem.id}`}
                  className="security-surface space-y-2.5 rounded-[11px] border border-[var(--sec-border)] p-3"
                >
                  <div className="flex items-start justify-between gap-2">
                    <div className="flex items-center gap-1.5">
                      <ShieldAlert
                        aria-hidden
                        className="size-3.5 shrink-0 text-warning"
                      />
                      <h3 className="text-xs leading-snug font-semibold text-foreground">
                        {inboxItem.title}
                      </h3>
                    </div>
                    <span className="shrink-0 text-[10.5px] text-muted-foreground">
                      {inboxItem.kind === 'cmd'
                        ? pick({ zh: '命令', en: 'Command' })
                        : inboxItem.kind === 'browser_write'
                          ? pick({ zh: '浏览器', en: 'Browser' })
                          : inboxItem.kind === 'computer_foreground'
                            ? pick({ zh: '桌面操作', en: 'Desktop' })
                            : pick({ zh: '审批', en: 'Approval' })}
                    </span>
                  </div>
                  {command ? (
                    <pre
                      tabIndex={0}
                      className="overflow-x-auto rounded-md border border-border bg-background/80 px-2.5 py-1.5 font-mono text-[11px] text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
                    >
                      $ {command}
                    </pre>
                  ) : null}
                  {isDrawer ? (
                    (() => {
                      const morph = morphModeByInboxId[inboxItem.id] ?? 'idle';
                      const reasonText =
                        denyReasonByInboxId[inboxItem.id] ?? '';
                      if (morph === 'allow') {
                        return (
                          <div
                            key={`${inboxItem.id}:allow`}
                            data-testid={`morph-allow-${inboxItem.id}`}
                            className="ello-enter-morph flex items-center gap-1.5"
                          >
                            <Button
                              type="button"
                              size="xs"
                              loading={busy}
                              onClick={() => {
                                void handleResolveInbox(
                                  inboxItem,
                                  'allow',
                                  'once',
                                );
                              }}
                            >
                              {pick({ zh: '仅此次', en: 'Once' })}
                            </Button>
                            <Button
                              type="button"
                              variant="outline"
                              size="xs"
                              loading={busy}
                              onClick={() => {
                                void handleResolveInbox(
                                  inboxItem,
                                  'allow',
                                  'session',
                                );
                              }}
                            >
                              {pick({
                                zh: '本会话允许',
                                en: 'Allow in session',
                              })}
                            </Button>
                            <Button
                              type="button"
                              variant="ghost"
                              size="icon-xs"
                              aria-label={pick({ zh: '收起', en: 'Cancel' })}
                              onClick={() => {
                                setMorphModeByInboxId((prev) => ({
                                  ...prev,
                                  [inboxItem.id]: 'idle',
                                }));
                              }}
                            >
                              <X aria-hidden className="size-3" />
                            </Button>
                          </div>
                        );
                      }
                      if (morph === 'deny') {
                        return (
                          <div
                            key={`${inboxItem.id}:deny`}
                            data-testid={`morph-deny-${inboxItem.id}`}
                            className="ello-enter-morph flex items-center gap-1.5"
                          >
                            <Button
                              type="button"
                              variant="ghost"
                              size="icon-xs"
                              aria-label={pick({ zh: '收起', en: 'Cancel' })}
                              onClick={() => {
                                setMorphModeByInboxId((prev) => ({
                                  ...prev,
                                  [inboxItem.id]: 'idle',
                                }));
                              }}
                            >
                              <X aria-hidden className="size-3" />
                            </Button>
                            <Button
                              type="button"
                              variant="outline"
                              size="xs"
                              loading={busy}
                              className="text-destructive hover:text-destructive"
                              onClick={() => {
                                void handleResolveInbox(inboxItem, 'deny');
                              }}
                            >
                              {pick({ zh: '确认拒绝', en: 'Confirm deny' })}
                            </Button>
                            <Button
                              type="button"
                              variant="outline"
                              size="xs"
                              onClick={() => {
                                setMorphModeByInboxId((prev) => ({
                                  ...prev,
                                  [inboxItem.id]: 'deny-reason',
                                }));
                              }}
                            >
                              {pick({
                                zh: '附原因拒绝',
                                en: 'Deny with reason',
                              })}
                            </Button>
                          </div>
                        );
                      }
                      if (morph === 'deny-reason') {
                        return (
                          <div
                            key={`${inboxItem.id}:deny-reason`}
                            className="ello-enter-morph space-y-1.5"
                          >
                            <input
                              type="text"
                              value={reasonText}
                              onChange={(event) => {
                                const val = event.target.value;
                                setDenyReasonByInboxId((prev) => ({
                                  ...prev,
                                  [inboxItem.id]: val,
                                }));
                              }}
                              onKeyDown={(event) => {
                                if (
                                  event.key === 'Enter' &&
                                  !event.nativeEvent.isComposing
                                ) {
                                  event.preventDefault();
                                  void handleResolveInbox(
                                    inboxItem,
                                    'deny',
                                    'once',
                                    reasonText,
                                  );
                                }
                              }}
                              placeholder={pick({
                                zh: '输入拒绝原因…',
                                en: 'Reason for denying…',
                              })}
                              className="h-7 w-full rounded-[6px] border border-border bg-background px-2 text-xs text-foreground placeholder:text-muted-foreground focus:border-[var(--input)] focus:outline-none"
                            />
                            <div className="flex items-center gap-1.5">
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon-xs"
                                aria-label={pick({ zh: '收起', en: 'Cancel' })}
                                onClick={() => {
                                  setMorphModeByInboxId((prev) => ({
                                    ...prev,
                                    [inboxItem.id]: 'idle',
                                  }));
                                }}
                              >
                                <X aria-hidden className="size-3" />
                              </Button>
                              <Button
                                type="button"
                                variant="outline"
                                size="xs"
                                loading={busy}
                                className="text-destructive hover:text-destructive"
                                onClick={() => {
                                  void handleResolveInbox(
                                    inboxItem,
                                    'deny',
                                    'once',
                                    reasonText,
                                  );
                                }}
                              >
                                {pick({ zh: '确认拒绝', en: 'Confirm deny' })}
                              </Button>
                            </div>
                          </div>
                        );
                      }
                      return (
                        <div
                          key={`${inboxItem.id}:idle`}
                          className="ello-enter-morph ello-enter-morph--return flex items-center gap-1.5"
                        >
                          <Button
                            type="button"
                            size="xs"
                            loading={busy}
                            onClick={() => {
                              setMorphModeByInboxId((prev) => ({
                                ...prev,
                                [inboxItem.id]: 'allow',
                              }));
                            }}
                          >
                            {pick({ zh: '允许执行', en: 'Allow' })}
                          </Button>
                          <Button
                            type="button"
                            variant="outline"
                            size="xs"
                            loading={busy}
                            onClick={() => {
                              setMorphModeByInboxId((prev) => ({
                                ...prev,
                                [inboxItem.id]: 'deny',
                              }));
                            }}
                          >
                            {pick({ zh: '拒绝', en: 'Deny' })}
                          </Button>
                        </div>
                      );
                    })()
                  ) : (
                    <div className="flex items-center justify-end gap-1.5">
                      <Button
                        type="button"
                        variant="outline"
                        size="xs"
                        loading={busy}
                        onClick={() => {
                          void handleResolveInbox(inboxItem, 'deny');
                        }}
                      >
                        {pick({ zh: '拒绝', en: 'Deny' })}
                      </Button>
                      <Button
                        type="button"
                        size="xs"
                        loading={busy}
                        onClick={() => {
                          void handleResolveInbox(inboxItem, 'allow');
                        }}
                      >
                        {pick({ zh: '允许本次', en: 'Allow once' })}
                      </Button>
                    </div>
                  )}
                </article>
              );
            })}
          </div>
        ) : null}

        {/* Activity Neutral Cardized Timeline */}
        <div>
          <div className="mb-1.5 text-[12px] font-medium text-muted-foreground">
            {pick({ zh: '动态', en: 'Activity' })}
          </div>

          {comments.length === 0 && !loadingComments ? (
            <p className="text-xs text-muted-foreground">
              {pick({ zh: '暂无动态', en: 'No activity yet' })}
            </p>
          ) : (
            <div className="flex flex-col gap-[7px]">
              {activityEntries.map((entry) => {
                // Consecutive superseded / voided asks folded cleanly without repeating avatar cards
                if (entry.kind === 'superseded-ask-run') {
                  if (entry.items.length === 1 && entry.items[0]) {
                    const single = entry.items[0];
                    const singlePrefix =
                      single.ask.state === 'voided'
                        ? pick({ zh: '已作废', en: 'Voided' })
                        : pick({ zh: '已取代', en: 'Superseded' });
                    return (
                      <div
                        key={entry.id}
                        ref={(node) => {
                          if (node) {
                            commentRefs.current.set(single.comment.id, node);
                          } else {
                            commentRefs.current.delete(single.comment.id);
                          }
                        }}
                        data-testid={`ask-card-${single.comment.id}`}
                        data-ask-state={single.ask.state}
                        className="flex min-h-[28px] w-full items-center gap-1.5 rounded-[7px] bg-foreground/[0.02] px-2.5 py-1 text-[12px] text-muted-foreground"
                      >
                        <span className="shrink-0">{singlePrefix} ·</span>
                        <span className="min-w-0 flex-1 truncate">
                          {single.ask.question}
                        </span>
                        <span className="shrink-0 text-[11px] tabular-nums">
                          <RelativeTime value={single.comment.created_at} />
                        </span>
                      </div>
                    );
                  }

                  const isRunExpanded = expandedSupersededRunIds.has(entry.id);
                  const count = entry.items.length;
                  const collapsedLabel = entry.hasVoided
                    ? pick({
                        zh: `${String(count)} 条旧提问已取代或作废`,
                        en: `${String(count)} superseded or voided questions`,
                      })
                    : pick({
                        zh: `${String(count)} 条旧提问已被新提问取代`,
                        en: `${String(count)} older questions superseded`,
                      });
                  const expandedLabel = pick({
                    zh: `收起 ${String(count)} 条旧提问`,
                    en: `Collapse ${String(count)} older questions`,
                  });
                  const runRegionId = `superseded-run-region-${entry.id}`;

                  return (
                    <div
                      key={entry.id}
                      data-testid="item-superseded-ask-run"
                      data-superseded-count={String(count)}
                      className="flex flex-col"
                    >
                      <button
                        type="button"
                        data-testid="item-superseded-ask-run-toggle"
                        aria-expanded={isRunExpanded}
                        aria-controls={runRegionId}
                        onClick={() => {
                          setExpandedSupersededRunIds((prev) => {
                            const next = new Set(prev);
                            if (next.has(entry.id)) next.delete(entry.id);
                            else next.add(entry.id);
                            return next;
                          });
                        }}
                        className="flex min-h-[30px] w-full cursor-pointer items-center gap-1.5 rounded-[8px] border border-dashed border-border/80 bg-foreground/[0.015] px-2.5 py-1 text-left text-[12px] text-muted-foreground transition-colors hover:bg-foreground/[0.04] hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
                      >
                        <ChevronRight
                          aria-hidden
                          className={cn(
                            'size-3 shrink-0 transition-transform duration-[150ms] ease-[var(--ease-out)]',
                            isRunExpanded && 'rotate-90',
                          )}
                        />
                        <span className="min-w-0 flex-1 truncate">
                          {isRunExpanded ? expandedLabel : collapsedLabel}
                        </span>
                        <span className="shrink-0 text-[11px] tabular-nums">
                          <RelativeTime value={entry.latestCreatedAt} />
                        </span>
                      </button>

                      <CollapsibleRegion
                        id={runRegionId}
                        open={isRunExpanded}
                        slot="item-superseded-asks"
                      >
                        <div
                          data-testid="item-superseded-ask-run-list"
                          className="mt-1 rounded-[8px] border border-border/70 bg-foreground/[0.015] px-2.5"
                        >
                          {entry.items.map(({ comment: runComment, ask }) => {
                            const statusPrefix =
                              ask.state === 'voided'
                                ? pick({ zh: '已作废', en: 'Voided' })
                                : pick({ zh: '已取代', en: 'Superseded' });
                            return (
                              <div
                                key={runComment.id}
                                ref={(node) => {
                                  if (node) {
                                    commentRefs.current.set(
                                      runComment.id,
                                      node,
                                    );
                                  } else {
                                    commentRefs.current.delete(runComment.id);
                                  }
                                }}
                                data-testid={`ask-card-${runComment.id}`}
                                data-ask-state={ask.state}
                                className="flex items-center gap-1.5 border-t border-border/50 py-1.5 text-[12px] text-muted-foreground first:border-t-0"
                              >
                                <span className="shrink-0">
                                  {statusPrefix} ·
                                </span>
                                <span className="min-w-0 flex-1 truncate">
                                  {ask.question}
                                </span>
                                <span className="shrink-0 text-[11px] tabular-nums">
                                  <RelativeTime value={runComment.created_at} />
                                </span>
                              </div>
                            );
                          })}
                        </div>
                      </CollapsibleRegion>
                    </div>
                  );
                }

                const renderSystemEventRow = (
                  sysComment: WorkItemComment,
                  highlighted: boolean,
                ) => {
                  const localizedBody = localizeSystemCommentBody(
                    sysComment.body,
                    systemLang,
                  );
                  const tone = classifySystemEventTone(localizedBody);
                  return (
                    <div
                      key={sysComment.id}
                      ref={(node) => {
                        if (node) commentRefs.current.set(sysComment.id, node);
                        else commentRefs.current.delete(sysComment.id);
                      }}
                      data-testid={`system-event-row-${sysComment.id}`}
                      data-system-event="true"
                      className={cn(
                        'flex items-start gap-2 px-1 py-0.5 text-[12px] leading-[1.45] text-muted-foreground',
                        highlighted &&
                          'rounded-[6px] bg-foreground/[0.04] text-foreground',
                      )}
                    >
                      <span
                        aria-hidden="true"
                        className={cn(
                          'mt-[6px] size-1.5 shrink-0 rounded-full',
                          systemEventDotClass(tone),
                        )}
                      />
                      <span className="min-w-0 flex-1 break-words">
                        {localizedBody}
                      </span>
                      <span className="shrink-0 pt-[1px] text-[11px] text-muted-foreground tabular-nums">
                        <RelativeTime value={sysComment.created_at} />
                      </span>
                    </div>
                  );
                };

                // Consecutive >4 pure system events fold earlier rows into an expandable compact toggle
                if (entry.kind === 'system-event-run') {
                  const isSysExpanded = expandedSystemRunIds.has(entry.id);
                  const count = entry.items.length;
                  const collapsedLabel = pick({
                    zh: `${String(count)} 条早期系统动态`,
                    en: `${String(count)} earlier system events`,
                  });
                  const expandedLabel = pick({
                    zh: `收起 ${String(count)} 条早期系统动态`,
                    en: `Hide ${String(count)} earlier system events`,
                  });
                  const sysRegionId = `system-run-region-${entry.id}`;

                  return (
                    <div
                      key={entry.id}
                      data-testid="item-system-event-run"
                      data-system-event-count={String(count)}
                      className="flex flex-col"
                    >
                      <button
                        type="button"
                        data-testid="item-system-event-run-toggle"
                        aria-expanded={isSysExpanded}
                        aria-controls={sysRegionId}
                        onClick={() => {
                          setExpandedSystemRunIds((prev) => {
                            const next = new Set(prev);
                            if (next.has(entry.id)) next.delete(entry.id);
                            else next.add(entry.id);
                            return next;
                          });
                        }}
                        className="flex min-h-[24px] w-full cursor-pointer items-center gap-1.5 rounded-[6px] px-1 py-0.5 text-left text-[12px] text-muted-foreground transition-colors hover:bg-foreground/[0.03] hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
                      >
                        <ChevronRight
                          aria-hidden
                          className={cn(
                            'size-3 shrink-0 transition-transform duration-[150ms] ease-[var(--ease-out)]',
                            isSysExpanded && 'rotate-90',
                          )}
                        />
                        <span className="min-w-0 flex-1 break-words">
                          {isSysExpanded ? expandedLabel : collapsedLabel}
                        </span>
                        <span className="shrink-0 text-[11px] text-muted-foreground tabular-nums">
                          <RelativeTime value={entry.latestCreatedAt} />
                        </span>
                      </button>

                      <CollapsibleRegion
                        id={sysRegionId}
                        open={isSysExpanded}
                        slot="item-system-events"
                      >
                        <div
                          data-testid="item-system-event-run-list"
                          className="mt-0.5 ml-[5px] flex flex-col gap-1 border-l border-border/60 pl-2.5"
                        >
                          {entry.items.map((sysComment) =>
                            renderSystemEventRow(
                              sysComment,
                              highlightedCommentId === sysComment.id,
                            ),
                          )}
                        </div>
                      </CollapsibleRegion>
                    </div>
                  );
                }

                const { comment, ask: askPayload } = entry;
                const replyQuote = extractCommentReplyQuote(comment);
                const resolvedBotName = comment.author_bot_id
                  ? botNameById.get(comment.author_bot_id)
                  : undefined;
                const ownerFallback =
                  comment.author_bot_id &&
                  comment.author_bot_id === item.owner_bot_id
                    ? pureBotName(item.owner_bot_name)
                    : '';
                const authorName =
                  comment.author_kind === 'bot'
                    ? resolvedBotName ||
                      pureBotName(comment.author_handle) ||
                      ownerFallback ||
                      pureBotName(comment.author_bot_id) ||
                      ownerName
                    : comment.author_kind === 'user'
                      ? pureBotName(comment.author_handle) ||
                        pick({ zh: '我', en: 'You' })
                      : pick({ zh: '系统', en: 'System' });
                const isHighlighted = highlightedCommentId === comment.id;

                // System lifecycle event: borderless compact timeline row
                if (comment.author_kind === 'system') {
                  return renderSystemEventRow(comment, isHighlighted);
                }

                // Card 3 & 5: Bot Ask card (open Needs you / collapsed Answered)
                if (askPayload) {
                  const isExpanded = expandedAnsweredIds.has(comment.id);
                  return (
                    <ItemDetailViewAskCard
                      key={comment.id}
                      comment={comment}
                      ask={askPayload}
                      authorName={authorName}
                      avatarNode={renderBotAvatar(
                        comment.author_bot_id ?? item.owner_bot_id,
                        authorName,
                        20,
                      )}
                      isExpanded={isExpanded}
                      isHighlighted={isHighlighted}
                      submittingReply={submittingReply}
                      replyStripHidden={replyStripHidden}
                      hasSupplementNote={
                        replyDraft.trim().length > 0 ||
                        pendingAttachments.length > 0
                      }
                      onToggleExpand={(cid, expand) => {
                        setExpandedAnsweredIds((prev) => {
                          const next = new Set(prev);
                          if (expand) next.add(cid);
                          else next.delete(cid);
                          return next;
                        });
                      }}
                      onOptionClick={handleOptionClick}
                      onSubmitMultiSelect={(multiParams) => {
                        void handleSubmitMultiSelect(multiParams);
                      }}
                      onFocusBottomReply={focusBottomReplyForAsk}
                      registerRef={(node) => {
                        if (node) commentRefs.current.set(comment.id, node);
                        else commentRefs.current.delete(comment.id);
                      }}
                    />
                  );
                }

                // Card 2 & 4: Normal comment or User quoted reply card
                return (
                  <div
                    key={comment.id}
                    ref={(node) => {
                      if (node) commentRefs.current.set(comment.id, node);
                      else commentRefs.current.delete(comment.id);
                    }}
                    className={cn(
                      'min-w-0 overflow-hidden rounded-[11px] border border-border bg-foreground/[0.03] px-3 py-2.5',
                      isHighlighted && 'border-[var(--ring)]',
                    )}
                  >
                    <div className="flex min-w-0 items-center gap-2">
                      {comment.author_kind === 'bot' ? (
                        renderBotAvatar(
                          comment.author_bot_id ?? item.owner_bot_id,
                          authorName,
                          20,
                        )
                      ) : (
                        <UserAvatar size={20} />
                      )}
                      <strong className="min-w-0 truncate text-[12.5px] font-medium text-foreground">
                        {authorName}
                      </strong>
                      <span className="ml-auto shrink-0 text-[11px] text-muted-foreground tabular-nums">
                        <RelativeTime value={comment.created_at} />
                      </span>
                    </div>

                    {replyQuote ? (
                      <button
                        type="button"
                        data-testid={`reply-quote-${replyQuote.replyToCommentId}`}
                        onClick={() => {
                          scrollToAndHighlightComment(
                            replyQuote.replyToCommentId,
                          );
                        }}
                        className="mt-1 inline-flex max-w-full items-center gap-1 text-[11.5px] text-muted-foreground hover:text-foreground"
                      >
                        <CornerDownRight
                          aria-hidden
                          className="size-3 shrink-0"
                        />
                        <span className="truncate">
                          {replyQuote.replyToLabel ||
                            pick({ zh: '引用消息', en: 'Quoted message' })}
                        </span>
                      </button>
                    ) : null}

                    {comment.body ? (
                      <p className="mt-1.5 min-w-0 text-[12.5px] leading-relaxed [overflow-wrap:anywhere] break-words whitespace-pre-wrap text-foreground">
                        {comment.body}
                      </p>
                    ) : null}

                    <CommentAttachmentsList
                      itemId={comment.item_id || item.id}
                      attachments={comment.attachments}
                    />
                  </div>
                );
              })}
            </div>
          )}

          {commentsHasMore ? (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              loading={loadingComments}
              onClick={() => {
                void handleLoadMoreComments();
              }}
              className="mt-2 w-full"
            >
              {pick({ zh: '加载更多评论', en: 'Load more comments' })}
            </Button>
          ) : null}
        </div>
      </div>

      {/* Sticky Bottom Conversational Reply Dock */}
      <div className="shrink-0 border-t border-border bg-card px-2.5 pt-1.5 pb-2.5">
        <input
          ref={fileInputRef}
          type="file"
          multiple
          data-testid="item-attachment-file-input"
          onChange={(event) => {
            void handleFilesSelected(event.target.files);
            event.target.value = '';
          }}
          className="hidden"
        />
        <div
          data-testid="item-reply-dock"
          onDragOver={(event) => {
            if (event.dataTransfer.types.includes('Files')) {
              event.preventDefault();
            }
          }}
          onDrop={handleDockDrop}
          className="flex flex-col gap-1.5 rounded-[11px] border border-border bg-popover px-2 pt-1.5 pb-1.5 focus-within:border-[var(--input)]"
        >
          {showReplyStrip && openAsk ? (
            <div
              data-testid="replying-to-strip"
              className="flex h-[22px] items-center gap-1.5 rounded-[6px] bg-foreground/[0.06] pr-1 pl-2 text-[11px] text-muted-foreground"
            >
              <span
                aria-hidden
                className="size-1.5 shrink-0 rounded-full bg-warning-dot"
              />
              <button
                type="button"
                onClick={() => {
                  scrollToAndHighlightComment(openAsk.commentId);
                }}
                className="min-w-0 flex-1 truncate text-left hover:text-foreground"
              >
                {pick({ zh: '回复：', en: 'Replying to: ' })}
                <strong className="font-medium text-foreground">
                  {openAsk.ask.question}
                </strong>
              </button>
              <button
                type="button"
                data-testid="dismiss-reply-strip-btn"
                aria-label={pick({
                  zh: '隐藏回复提示',
                  en: 'Hide reply target',
                })}
                onClick={() => {
                  setReplyStripHidden(true);
                  setPrefilledOption(null);
                }}
                className="inline-flex size-5 shrink-0 items-center justify-center rounded hover:bg-accent hover:text-foreground"
              >
                <X aria-hidden className="size-3" />
              </button>
            </div>
          ) : null}

          <PendingAttachmentStrip
            attachments={pendingAttachments}
            uploading={uploadingAttachments}
            uploadingCount={uploadingCount}
            onRemove={(uri) => {
              setPendingAttachments((prev) => {
                const target = prev.find((att) => att.uri === uri);
                if (target) {
                  revokePendingAttachmentPreview(target.previewUrl);
                }
                return prev.filter((att) => att.uri !== uri);
              });
            }}
          />

          <textarea
            ref={replyInputRef}
            data-testid="item-reply-textarea"
            aria-label={pick({ zh: '添加评论', en: 'Add comment' })}
            value={replyDraft}
            onPaste={handleReplyPaste}
            onChange={(event) => {
              setReplyDraft(event.target.value);
            }}
            onKeyDown={(event) => {
              if (
                event.key === 'Enter' &&
                !event.shiftKey &&
                !event.nativeEvent.isComposing &&
                (replyDraft.trim() || pendingAttachments.length > 0)
              ) {
                event.preventDefault();
                void submitAnswerOrComment({
                  text: replyDraft,
                  replyToAskId: showReplyStrip ? openAsk?.commentId : undefined,
                  plainOverride: Boolean(openAsk && replyStripHidden),
                });
              }
            }}
            rows={1}
            placeholder={
              showReplyStrip
                ? t('itemDetail.replyOrPickPlaceholder')
                : openAsk && replyStripHidden
                  ? pick(ITEM_DETAIL_COPY.plainCommentPlaceholder)
                  : t('itemDetail.addCommentPlaceholder')
            }
            className="w-full resize-none border-none bg-transparent px-1 py-0.5 text-[12.5px] text-foreground placeholder:text-muted-foreground focus:outline-none"
          />

          <div className="flex items-center justify-between">
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              disabled={uploadingAttachments || submittingReply}
              data-testid="add-attachment-btn"
              aria-label={pick({ zh: '添加附件', en: 'Add attachment' })}
              onClick={() => {
                fileInputRef.current?.click();
              }}
              className="text-muted-foreground hover:text-foreground"
            >
              <Plus aria-hidden className="size-3.5" />
            </Button>

            <div className="flex items-center gap-1">
              <span className="text-[11px] text-muted-foreground tabular-nums">
                {stepIndex} / {stepTotal}
              </span>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                disabled={!canStepPrev}
                aria-label={pick({ zh: '上一项 ([)', en: 'Previous item ([)' })}
                title={pick({ zh: '上一项 ([)', en: 'Previous item ([)' })}
                onClick={onStepPrev}
              >
                <ChevronUp aria-hidden className="size-3.5" />
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                disabled={!canStepNext}
                aria-label={pick({ zh: '下一项 (])', en: 'Next item (])' })}
                title={pick({ zh: '下一项 (])', en: 'Next item (])' })}
                onClick={onStepNext}
              >
                <ChevronDown aria-hidden className="size-3.5" />
              </Button>
              <button
                type="button"
                data-testid="submit-reply-btn"
                disabled={
                  (!replyDraft.trim() && pendingAttachments.length === 0) ||
                  submittingReply ||
                  uploadingAttachments
                }
                aria-label={pick({ zh: '发送', en: 'Send' })}
                onClick={() => {
                  void submitAnswerOrComment({
                    text: replyDraft,
                    replyToAskId: showReplyStrip
                      ? openAsk?.commentId
                      : undefined,
                    plainOverride: Boolean(openAsk && replyStripHidden),
                  });
                }}
                className="inline-flex size-[26px] shrink-0 items-center justify-center rounded-full bg-primary text-primary-foreground transition-opacity disabled:cursor-default disabled:opacity-35"
              >
                <ArrowUp aria-hidden className="size-3.5" />
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
