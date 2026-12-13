import { type InfiniteData, useQueryClient } from '@tanstack/react-query';
import {
  AlertCircle,
  ArrowLeft,
  ArrowUp,
  ArrowUpRight,
  Check,
  ChevronDown,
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
  X,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type MouseEvent,
} from 'react';
import { useNavigate } from 'react-router';
import { toast } from 'sonner';

import {
  botInitials,
  buildHonestRelayChain,
  extractReadOnlyChecklist,
  findOpenAskComment,
  MVP_STATUS_MENU_ITEMS,
  parseCommentAttachment,
} from './item-detail-helpers';
import {
  computeChildrenProgress,
  formatCompactAge,
  formatWorkItemNum,
  pureBotName,
  toBotItemStatusIcon,
} from './items-helpers';

import { BotAvatar } from '@/components/bot-avatar';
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

function extractCommand(payload: Record<string, unknown>): string | undefined {
  if (typeof payload.command === 'string') return payload.command;
  if (typeof payload.command_or_args === 'string') {
    return payload.command_or_args;
  }
  return undefined;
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

function MiniAvatar({ label, size = 18 }: { label: string; size?: 18 | 20 }) {
  return (
    <span
      aria-hidden
      className={cn(
        'inline-flex shrink-0 items-center justify-center rounded-[5px] border border-border bg-secondary font-semibold tracking-tight text-foreground',
        size === 18 ? 'size-[18px] text-[8.5px]' : 'size-5 text-[9px]',
      )}
    >
      {label}
    </span>
  );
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

  const [updatingStatus, setUpdatingStatus] = useState(false);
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

  // Ask / Reply interaction state
  const [answeredAskIds, setAnsweredAskIds] = useState<Set<string>>(
    () => new Set(),
  );
  const [expandedAnsweredIds, setExpandedAnsweredIds] = useState<Set<string>>(
    () => new Set(),
  );
  const [otherDraft, setOtherDraft] = useState('');
  const [replyDraft, setReplyDraft] = useState('');
  const [replyStripHidden, setReplyStripHidden] = useState(false);
  const [submittingReply, setSubmittingReply] = useState(false);
  const [highlightedCommentId, setHighlightedCommentId] = useState<
    string | null
  >(null);

  const rootRef = useRef<HTMLDivElement>(null);
  const descRef = useRef<HTMLParagraphElement>(null);
  const replyInputRef = useRef<HTMLTextAreaElement>(null);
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
    setAnsweredAskIds(new Set());
    setExpandedAnsweredIds(new Set());
    setOtherDraft('');
    if (mode === 'panel') {
      rootRef.current?.focus();
    }
  }, [initialItem.id, mode]);

  useEffect(() => {
    return () => {
      if (highlightTimerRef.current !== null) {
        window.clearTimeout(highlightTimerRef.current);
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
    async (nextStatus: WorkItemStatus) => {
      if (nextStatus === item.status || updatingStatus || !shell) return;
      setUpdatingStatus(true);
      setConflictNotice(null);
      try {
        const updated = await shell.api.patchWorkItem(item.id, {
          status: nextStatus,
          expected_revision: item.revision,
        });
        syncDetailCache(updated);
        onItemUpdated?.(updated);
      } catch (err) {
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
    const payload: InboxResolveRequest =
      inboxItem.kind === 'browser_write'
        ? { kind: 'browser_write', decision, decided_via: 'app' }
        : inboxItem.kind === 'computer_foreground'
          ? { kind: 'computer_foreground', decision, decided_via: 'app' }
          : {
              kind: 'cmd',
              decision,
              remember_scope: rememberScope,
              decided_via: 'app',
            };
    try {
      await shell.api.resolveInboxItem(inboxItem.id, payload);
      if (decision === 'deny' && denyReason?.trim()) {
        await shell.api
          .createWorkItemComment(
            item.id,
            {
              body: pick({
                zh: `拒绝原因：${denyReason.trim()}`,
                en: `Denial reason: ${denyReason.trim()}`,
              }),
              author_kind: 'user',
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
    () => findOpenAskComment(comments, answeredAskIds),
    [answeredAskIds, comments],
  );

  const submitAnswerOrComment = useCallback(
    async (text: string, replyToAskId?: string, _replyToQuestion?: string) => {
      const trimmed = text.trim();
      if (!trimmed || submittingReply || !shell) return;
      setSubmittingReply(true);
      try {
        const created = await shell.api.createWorkItemComment(
          item.id,
          { body: trimmed, author_kind: 'user' },
          { idempotencyKey: createIdempotencyKey() },
        );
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
        if (replyToAskId) {
          setAnsweredAskIds((prev) => {
            const next = new Set(prev);
            next.add(replyToAskId);
            return next;
          });
          if (item.status === 'needs_you') {
            void handleStatusChange('in_progress');
          }
        }
        setReplyDraft('');
        setOtherDraft('');
      } catch (err) {
        toast.error(describeError(err).text);
      } finally {
        setSubmittingReply(false);
      }
    },
    [
      handleStatusChange,
      item.id,
      item.status,
      queryClient,
      shell,
      submittingReply,
    ],
  );

  const handleOptionClick = useCallback(
    (
      event: MouseEvent<HTMLButtonElement>,
      optionLabel: string,
      askCommentId: string,
      askQuestion: string,
    ) => {
      if (event.shiftKey || event.altKey) {
        setReplyDraft(`${optionLabel} — `);
        requestAnimationFrame(() => {
          replyInputRef.current?.focus();
        });
        return;
      }
      void submitAnswerOrComment(optionLabel, askCommentId, askQuestion);
    },
    [submitAnswerOrComment],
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
        document.activeElement === replyInputRef.current &&
        replyDraft.trim().length > 0
      ) {
        event.preventDefault();
        replyInputRef.current?.blur();
        return;
      }
      if (isEditableTarget(event.target)) {
        (event.target as HTMLElement).blur();
        return;
      }
      event.preventDefault();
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

    // 1–9 quick select on active Needs you ask card
    if (openAsk && /^[1-9]$/.test(event.key)) {
      const idx = Number.parseInt(event.key, 10) - 1;
      const option = openAsk.ask.options[idx];
      if (option) {
        event.preventDefault();
        void submitAnswerOrComment(
          option.label,
          openAsk.comment.id,
          openAsk.ask.question,
        );
      }
    }
  };

  const visibleLinks = useMemo(
    () =>
      (item.links ?? []).filter(
        (l) => l.link_kind !== 'inbox_item' && l.link_kind !== 'session',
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
    : children.length > 0 || (effectiveProgress?.total ?? 0) > 0;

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
  const compactCreatedAge = formatCompactAge(item.created_at);
  const chatSessionId = sessionLink?.target_ref ?? item.session_id;
  const chatTitle = sessionLink?.label || `${ownerName} chat`;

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
              className="w-[184px] rounded-[10px] border border-border bg-popover p-1 shadow-popover"
            >
              {MVP_STATUS_MENU_ITEMS.map((entry) => {
                const isCurrent = entry.key === item.status;
                return (
                  <DropdownMenuItem
                    key={entry.key}
                    onClick={() => {
                      void handleStatusChange(entry.key);
                    }}
                    className={cn(
                      'flex h-[29px] cursor-pointer items-center gap-2 rounded-[6px] px-2 text-[12.5px]',
                      isCurrent ? 'text-muted-foreground' : 'text-foreground',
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
            {compactCreatedAge ? ` · ${compactCreatedAge}` : ''}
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
        </dl>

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
                done={effectiveProgress?.done ?? 0}
                total={effectiveProgress?.total ?? 0}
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
                {effectiveProgress?.done ?? 0}/{effectiveProgress?.total ?? 0}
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

            {/* Quick add sub-item row: only in panel mode (drawer is strictly form-free) */}
            {!isDrawer ? (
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
                  placeholder="添加子步骤…"
                  aria-label="添加子步骤…"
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

        {/* Projected pending security approvals (.security-surface -> POST /v1/inbox/{id}/resolve) */}
        {inboxItems.length > 0 ? (
          <div className="space-y-2">
            {inboxItems.map((inboxItem) => {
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
              {comments.map((comment) => {
                const meta = parseCommentAttachment(comment.attachments_json);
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

                // Card 1: System single-line event card
                if (comment.author_kind === 'system') {
                  return (
                    <div
                      key={comment.id}
                      ref={(node) => {
                        if (node) commentRefs.current.set(comment.id, node);
                        else commentRefs.current.delete(comment.id);
                      }}
                      className="flex items-center gap-2 rounded-[11px] border border-border bg-foreground/[0.02] px-3 py-2 text-[12px] text-muted-foreground"
                    >
                      <MiniAvatar label={botInitials(authorName)} size={20} />
                      <span className="min-w-0 flex-1 truncate">
                        {comment.body}
                      </span>
                      <span className="shrink-0 text-[11px] tabular-nums">
                        <RelativeTime value={comment.created_at} />
                      </span>
                    </div>
                  );
                }

                // Card 3 & 5: Bot Ask card (open Needs you OR collapsed Answered)
                if (meta?.ask) {
                  const isAnswered =
                    Boolean(meta.ask.answered) ||
                    answeredAskIds.has(comment.id);
                  const isExpanded = expandedAnsweredIds.has(comment.id);

                  if (isAnswered && !isExpanded) {
                    return (
                      <div
                        key={comment.id}
                        ref={(node) => {
                          if (node) commentRefs.current.set(comment.id, node);
                          else commentRefs.current.delete(comment.id);
                        }}
                        className={cn(
                          'rounded-[11px] border border-border bg-foreground/[0.02] px-3 py-2 transition-colors',
                          isHighlighted && 'border-[var(--ring)]',
                        )}
                      >
                        <div className="flex min-w-0 items-center gap-2">
                          {renderBotAvatar(
                            comment.author_bot_id ?? item.owner_bot_id,
                            authorName,
                            20,
                          )}
                          <strong className="min-w-0 truncate text-[12.5px] font-medium text-foreground">
                            {authorName}
                          </strong>
                          <span className="ml-auto shrink-0 text-[11px] text-muted-foreground tabular-nums">
                            <RelativeTime value={comment.created_at} />
                          </span>
                        </div>
                        <button
                          type="button"
                          onClick={() => {
                            setExpandedAnsweredIds((prev) => {
                              const next = new Set(prev);
                              next.add(comment.id);
                              return next;
                            });
                          }}
                          className="mt-1 text-left text-[12.5px] text-muted-foreground hover:text-foreground"
                        >
                          {pick({ zh: '已答复', en: 'Answered' })}{' '}
                          <strong className="font-medium text-foreground">
                            {meta.ask.question}
                          </strong>
                        </button>
                      </div>
                    );
                  }

                  return (
                    <div
                      key={comment.id}
                      data-testid={`ask-card-${comment.id}`}
                      ref={(node) => {
                        if (node) commentRefs.current.set(comment.id, node);
                        else commentRefs.current.delete(comment.id);
                      }}
                      className={cn(
                        'rounded-[11px] border border-border bg-foreground/[0.03] px-3 py-2.5 transition-colors',
                        isHighlighted && 'border-[var(--ring)]',
                      )}
                    >
                      <div className="flex min-w-0 items-center gap-2">
                        {renderBotAvatar(
                          comment.author_bot_id ?? item.owner_bot_id,
                          authorName,
                          20,
                        )}
                        <strong className="min-w-0 truncate text-[12.5px] font-medium text-foreground">
                          {authorName}
                        </strong>
                        {!isAnswered ? (
                          <span
                            data-testid="needs-you-pill"
                            className="inline-flex h-[18px] shrink-0 items-center gap-1.5 rounded-full bg-warning/15 px-2 text-[11px] font-semibold text-warning"
                          >
                            <span
                              aria-hidden
                              className="size-1.5 rounded-full bg-warning-dot"
                            />
                            {pick({ zh: '待你处理', en: 'Needs you' })}
                          </span>
                        ) : (
                          <button
                            type="button"
                            onClick={() => {
                              setExpandedAnsweredIds((prev) => {
                                const next = new Set(prev);
                                next.delete(comment.id);
                                return next;
                              });
                            }}
                            className="shrink-0 text-[11px] text-muted-foreground hover:text-foreground"
                          >
                            {pick({ zh: '收起', en: 'Collapse' })}
                          </button>
                        )}
                        <span className="ml-auto shrink-0 text-[11px] text-muted-foreground tabular-nums">
                          <RelativeTime value={comment.created_at} />
                        </span>
                      </div>

                      {comment.body ? (
                        <p className="mt-1.5 text-[12.5px] leading-relaxed whitespace-pre-wrap text-muted-foreground">
                          {comment.body}
                        </p>
                      ) : null}

                      {meta.ask.question ? (
                        <div className="mt-1.5 text-[12.5px] font-semibold text-foreground">
                          {meta.ask.question}
                        </div>
                      ) : null}

                      {!isAnswered && meta.ask.options.length > 0 ? (
                        <div className="mt-2 flex flex-col gap-0.5 rounded-[9px] border border-border bg-foreground/[0.035] p-1">
                          {meta.ask.options.map((opt, optIdx) => (
                            <button
                              key={`${comment.id}-opt-${String(optIdx)}`}
                              type="button"
                              data-ask-option={String(optIdx + 1)}
                              onClick={(event) => {
                                handleOptionClick(
                                  event,
                                  opt.label,
                                  comment.id,
                                  meta.ask?.question ?? '',
                                );
                              }}
                              className={cn(
                                'flex min-h-[31px] w-full items-center gap-2 rounded-[6px] px-2 py-1 text-left text-[12.5px] text-foreground transition-colors hover:bg-accent/70 focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none',
                                opt.recommended &&
                                  'border border-border bg-popover',
                              )}
                            >
                              <span className="inline-flex size-[18px] shrink-0 items-center justify-center rounded-[4px] border border-border bg-muted text-[10.5px] text-muted-foreground tabular-nums">
                                {optIdx + 1}
                              </span>
                              <span className="min-w-0 flex-1">
                                {opt.label}
                              </span>
                              {opt.recommended ? (
                                <span
                                  aria-label="Recommended"
                                  className="shrink-0 text-link"
                                >
                                  ★
                                </span>
                              ) : null}
                            </button>
                          ))}

                          {/* Inline Other… row */}
                          <div className="flex min-h-[31px] items-center gap-2 rounded-[6px] px-2 py-1">
                            <span className="inline-flex size-[18px] shrink-0 items-center justify-center rounded-[4px] border border-border bg-muted text-[10.5px] text-muted-foreground tabular-nums">
                              {meta.ask.options.length + 1}
                            </span>
                            <input
                              type="text"
                              value={otherDraft}
                              onChange={(event) => {
                                setOtherDraft(event.target.value);
                              }}
                              onKeyDown={(event) => {
                                if (
                                  event.key === 'Enter' &&
                                  !event.nativeEvent.isComposing &&
                                  otherDraft.trim()
                                ) {
                                  event.preventDefault();
                                  void submitAnswerOrComment(
                                    otherDraft,
                                    comment.id,
                                    meta.ask?.question ?? '',
                                  );
                                }
                              }}
                              placeholder={pick({ zh: '其他…', en: 'Other…' })}
                              aria-label={pick({ zh: '其他…', en: 'Other…' })}
                              className="min-w-0 flex-1 border-none bg-transparent text-[12px] text-foreground placeholder:text-muted-foreground focus:outline-none"
                            />
                          </div>
                        </div>
                      ) : null}
                    </div>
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
                      'rounded-[11px] border border-border bg-foreground/[0.03] px-3 py-2.5',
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
                        <MiniAvatar
                          label={pick({ zh: '我', en: 'You' })}
                          size={20}
                        />
                      )}
                      <strong className="min-w-0 truncate text-[12.5px] font-medium text-foreground">
                        {authorName}
                      </strong>
                      <span className="ml-auto shrink-0 text-[11px] text-muted-foreground tabular-nums">
                        <RelativeTime value={comment.created_at} />
                      </span>
                    </div>

                    {meta?.replyToCommentId ? (
                      <button
                        type="button"
                        onClick={() => {
                          if (meta.replyToCommentId) {
                            scrollToAndHighlightComment(meta.replyToCommentId);
                          }
                        }}
                        className="mt-1 inline-flex max-w-full items-center gap-1 text-[11.5px] text-muted-foreground hover:text-foreground"
                      >
                        <CornerDownRight
                          aria-hidden
                          className="size-3 shrink-0"
                        />
                        <span className="truncate">
                          {meta.replyToLabel ||
                            pick({ zh: '引用消息', en: 'Quoted message' })}
                        </span>
                      </button>
                    ) : null}

                    <p className="mt-1.5 text-[12.5px] leading-relaxed whitespace-pre-wrap text-foreground">
                      {comment.body}
                    </p>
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
        <div className="flex flex-col gap-1.5 rounded-[11px] border border-border bg-popover px-2 pt-1.5 pb-1.5 focus-within:border-[var(--input)]">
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
                  scrollToAndHighlightComment(openAsk.comment.id);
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
                aria-label={pick({
                  zh: '隐藏回复提示',
                  en: 'Hide reply target',
                })}
                onClick={() => {
                  setReplyStripHidden(true);
                }}
                className="inline-flex size-5 shrink-0 items-center justify-center rounded hover:bg-accent hover:text-foreground"
              >
                <X aria-hidden className="size-3" />
              </button>
            </div>
          ) : null}

          <textarea
            ref={replyInputRef}
            aria-label={pick({ zh: '添加评论', en: 'Add comment' })}
            value={replyDraft}
            onChange={(event) => {
              setReplyDraft(event.target.value);
            }}
            onKeyDown={(event) => {
              if (
                event.key === 'Enter' &&
                !event.shiftKey &&
                !event.nativeEvent.isComposing &&
                replyDraft.trim()
              ) {
                event.preventDefault();
                void submitAnswerOrComment(
                  replyDraft,
                  showReplyStrip ? openAsk?.comment.id : undefined,
                  showReplyStrip ? openAsk?.ask.question : undefined,
                );
              }
            }}
            rows={1}
            placeholder={
              showReplyStrip
                ? t('itemDetail.replyOrPickPlaceholder')
                : t('itemDetail.addCommentPlaceholder')
            }
            className="w-full resize-none border-none bg-transparent px-1 py-0.5 text-[12.5px] text-foreground placeholder:text-muted-foreground focus:outline-none"
          />

          <div className="flex items-center justify-between">
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={pick({ zh: '添加附件', en: 'Add attachment' })}
              onClick={() => {
                toast(
                  pick({
                    zh: '暂不支持附件上传',
                    en: 'Attachments coming soon',
                  }),
                );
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
                disabled={!replyDraft.trim() || submittingReply}
                aria-label={pick({ zh: '发送', en: 'Send' })}
                onClick={() => {
                  void submitAnswerOrComment(
                    replyDraft,
                    showReplyStrip ? openAsk?.comment.id : undefined,
                    showReplyStrip ? openAsk?.ask.question : undefined,
                  );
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
