import {
  AlertCircle,
  ArrowLeft,
  ChevronDown,
  ChevronUp,
  Clock,
  ExternalLink,
  FolderGit2,
  GitPullRequest,
  Globe,
  Link2,
  MessageSquare,
  Send,
  ShieldAlert,
  Sparkles,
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

import { toBotItemStatusIcon } from './items-helpers';

import { BotItemStatusIcon } from '@/components/status';
import { RelativeTime } from '@/components/time';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Textarea } from '@/components/ui/textarea';
import { useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  ApiError,
  createIdempotencyKey,
  type InboxItem,
  type InboxResolveRequest,
  type WorkItemComment,
  type WorkItemLink,
  type WorkItemStatus,
  type WorkItemView,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { useUiStore } from '@/store/ui';

const STATUS_OPTIONS: readonly WorkItemStatus[] = [
  'needs_you',
  'in_progress',
  'waiting',
  'planned',
  'done',
  'cancelled',
];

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

export interface ItemDetailViewProps {
  item: WorkItemView;
  canStepPrev: boolean;
  canStepNext: boolean;
  onBack: () => void;
  onStepPrev: () => void;
  onStepNext: () => void;
  onItemUpdated?: (updated: WorkItemView) => void;
  commentsOverride?: readonly WorkItemComment[];
  inboxItemsOverride?: readonly InboxItem[];
  conflictNoticeOverride?: string | null;
}

/**
 * C26 · 原地钻取 ItemDetail：
 * - 顶部 h-9 返回栏（Esc / ⌘[ 返回）+ 同分组上下步进（聚焦作用域内 [ / ]，不占全局 ⌥）
 * - 状态切换 ui/select 强制携带 expected_revision（409 REVISION_CONFLICT 自动刷新并轻提示）
 * - 关联资源胶囊条（work_item_links）
 * - 零双轨审批投影：pending_inbox_ids 渲染隔离 .security-surface 审批卡，直走 POST /v1/inbox/{id}/resolve
 * - 评论流游标分页 + 底部回复框（Idempotency-Key + ⌘Enter 提交）
 */
export function ItemDetailView({
  item: initialItem,
  canStepPrev,
  canStepNext,
  onBack,
  onStepPrev,
  onStepNext,
  onItemUpdated,
  commentsOverride,
  inboxItemsOverride,
  conflictNoticeOverride = null,
}: ItemDetailViewProps) {
  const { pick } = useI18n();
  const shell = useShell();
  const openPanelTab = useUiStore((s) => s.openPanelTab);

  const [item, setItem] = useState<WorkItemView>(initialItem);
  const [updatingStatus, setUpdatingStatus] = useState(false);
  const [conflictNotice, setConflictNotice] = useState<string | null>(
    conflictNoticeOverride,
  );

  // Projected pending inbox items (read-only projection, resolved via /v1/inbox/{id}/resolve)
  const [inboxItems, setInboxItems] = useState<InboxItem[]>(() =>
    inboxItemsOverride ? [...inboxItemsOverride] : [],
  );
  const [resolvingInboxId, setResolvingInboxId] = useState<string | null>(null);

  // Comments cursor pagination
  const [comments, setComments] = useState<WorkItemComment[]>(() =>
    commentsOverride ? [...commentsOverride] : [],
  );
  const [commentsCursor, setCommentsCursor] = useState<string | null>(null);
  const [commentsHasMore, setCommentsHasMore] = useState(false);
  const [loadingComments, setLoadingComments] = useState(false);
  const [replyDraft, setReplyDraft] = useState('');
  const [submittingReply, setSubmittingReply] = useState(false);

  const rootRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    setItem(initialItem);
  }, [initialItem]);

  useEffect(() => {
    setConflictNotice(conflictNoticeOverride);
  }, [conflictNoticeOverride, initialItem.id]);

  useEffect(() => {
    if (commentsOverride) {
      setComments([...commentsOverride]);
      setCommentsHasMore(false);
      setCommentsCursor(null);
      return;
    }
    if (!shell) return;
    let cancelled = false;
    setLoadingComments(true);
    shell.api
      .listWorkItemComments(initialItem.id, { limit: 50 })
      .then((res) => {
        if (cancelled) return;
        setComments(res.items);
        setCommentsCursor(res.next_cursor);
        setCommentsHasMore(res.has_more);
      })
      .catch(() => {
        if (!cancelled) setComments([]);
      })
      .finally(() => {
        if (!cancelled) setLoadingComments(false);
      });
    return () => {
      cancelled = true;
    };
  }, [commentsOverride, initialItem.id, shell]);

  useEffect(() => {
    if (inboxItemsOverride) {
      setInboxItems([...inboxItemsOverride]);
      return;
    }
    if (!shell || item.pending_inbox_ids.length === 0) {
      setInboxItems([]);
      return;
    }
    let cancelled = false;
    void Promise.all(
      item.pending_inbox_ids.map((id) =>
        shell.api.getInboxItem(id).catch(() => null),
      ),
    ).then((loaded) => {
      if (cancelled) return;
      setInboxItems(
        loaded.filter(
          (entry): entry is InboxItem =>
            entry !== null && entry.state === 'pending',
        ),
      );
    });
    return () => {
      cancelled = true;
    };
  }, [inboxItemsOverride, item.pending_inbox_ids, shell]);

  const statusLabel = useCallback(
    (status: WorkItemStatus) => {
      switch (status) {
        case 'needs_you':
          return pick({ zh: '待你处理', en: 'Needs you' });
        case 'in_progress':
          return pick({ zh: '进行中', en: 'In progress' });
        case 'waiting':
          return pick({ zh: '等待中', en: 'Waiting' });
        case 'planned':
          return pick({ zh: '计划中', en: 'Planned' });
        case 'done':
          return pick({ zh: '已完成', en: 'Done' });
        case 'cancelled':
          return pick({ zh: '已取消', en: 'Cancelled' });
      }
    },
    [pick],
  );

  const handleStatusChange = async (nextStatus: WorkItemStatus) => {
    if (nextStatus === item.status || updatingStatus) return;
    if (!shell) {
      const updated = {
        ...item,
        status: nextStatus,
        revision: item.revision + 1,
      };
      setItem(updated);
      onItemUpdated?.(updated);
      return;
    }
    setUpdatingStatus(true);
    setConflictNotice(null);
    try {
      const updated = await shell.api.patchWorkItem(item.id, {
        status: nextStatus,
        expected_revision: item.revision,
      });
      setItem(updated);
      onItemUpdated?.(updated);
    } catch (err) {
      const isConflict =
        err instanceof ApiError &&
        (err.status === 409 || err.code === 'REVISION_CONFLICT');
      if (isConflict) {
        const notice = pick({
          zh: '工作项已被其他端更新（409 REVISION_CONFLICT），已自动刷新最新状态。',
          en: 'Item was updated concurrently (409 REVISION_CONFLICT). Refreshed to latest revision.',
        });
        setConflictNotice(notice);
        toast.warning(notice);
        try {
          const latest = await shell.api.getWorkItem(item.id);
          setItem(latest);
          onItemUpdated?.(latest);
        } catch {
          // ignore refresh failure
        }
      } else {
        toast.error(describeError(err).text);
      }
    } finally {
      setUpdatingStatus(false);
    }
  };

  const handleResolveInbox = async (
    inboxItem: InboxItem,
    decision: 'allow' | 'deny',
  ) => {
    if (resolvingInboxId) return;
    setResolvingInboxId(inboxItem.id);
    const payload: InboxResolveRequest =
      inboxItem.kind === 'browser_write'
        ? { kind: 'browser_write', decision, decided_via: 'app' }
        : inboxItem.kind === 'computer_foreground'
          ? { kind: 'computer_foreground', decision, decided_via: 'app' }
          : {
              kind: 'cmd',
              decision,
              remember_scope: 'once',
              decided_via: 'app',
            };
    try {
      if (shell) {
        await shell.api.resolveInboxItem(inboxItem.id, payload);
        const refreshed = await shell.api.getWorkItem(item.id);
        setItem(refreshed);
        onItemUpdated?.(refreshed);
      }
      setInboxItems((prev) => prev.filter((x) => x.id !== inboxItem.id));
      toast.success(
        decision === 'deny'
          ? pick({ zh: '已拒绝审批请求', en: 'Approval denied' })
          : pick({ zh: '已批准请求', en: 'Approval granted' }),
      );
    } catch (err) {
      toast.error(describeError(err).text);
    } finally {
      setResolvingInboxId(null);
    }
  };

  const handleLoadMoreComments = async () => {
    if (!shell || !commentsCursor || loadingComments) return;
    setLoadingComments(true);
    try {
      const res = await shell.api.listWorkItemComments(item.id, {
        cursor: commentsCursor,
        limit: 50,
      });
      setComments((prev) => [...prev, ...res.items]);
      setCommentsCursor(res.next_cursor);
      setCommentsHasMore(res.has_more);
    } catch (err) {
      toast.error(describeError(err).text);
    } finally {
      setLoadingComments(false);
    }
  };

  const handleSubmitReply = async () => {
    const trimmed = replyDraft.trim();
    if (!trimmed || submittingReply) return;
    setSubmittingReply(true);
    try {
      if (shell) {
        const created = await shell.api.createWorkItemComment(
          item.id,
          { body: trimmed, author_kind: 'user' },
          { idempotencyKey: createIdempotencyKey() },
        );
        setComments((prev) => [...prev, created]);
      } else {
        setComments((prev) => [
          ...prev,
          {
            id: `wicmt_local_${Date.now()}`,
            item_id: item.id,
            author_kind: 'user',
            author_bot_id: null,
            author_handle: 'Owner',
            body: trimmed,
            created_at: new Date().toISOString(),
          },
        ]);
      }
      setReplyDraft('');
    } catch (err) {
      toast.error(describeError(err).text);
    } finally {
      setSubmittingReply(false);
    }
  };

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
      openPanelTab({ id: 'diff', kind: 'diff' });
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
    } else if (event.key === ']' && canStepNext) {
      event.preventDefault();
      onStepNext();
    }
  };

  const visibleLinks = useMemo(
    () => (item.links ?? []).filter((l) => l.link_kind !== 'inbox_item'),
    [item.links],
  );

  const originText = item.origin_bot_id
    ? `from @${item.origin_bot_handle ?? item.origin_bot_id}`
    : 'from Owner';

  return (
    <div
      ref={rootRef}
      tabIndex={-1}
      onKeyDown={handleKeyDown}
      data-testid="item-detail-view"
      className="flex h-full min-h-0 flex-col bg-card outline-none"
    >
      {/* Top h-9 back & step bar */}
      <div className="flex h-9 shrink-0 items-center justify-between border-b border-border px-3">
        <button
          type="button"
          onClick={onBack}
          className="inline-flex items-center gap-1.5 rounded-[5px] px-1.5 py-1 text-xs font-medium text-muted-foreground transition-colors hover:bg-accent/60 hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring"
        >
          <ArrowLeft aria-hidden className="size-3.5" />
          <span>{pick({ zh: '工作项', en: 'Items' })}</span>
        </button>

        <div className="flex items-center gap-0.5">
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
        </div>
      </div>

      {/* Scrollable body */}
      <div className="min-h-0 flex-1 space-y-4 overflow-y-auto overscroll-contain px-3.5 py-3">
        {conflictNotice ? (
          <div
            role="alert"
            data-testid="item-revision-conflict"
            className="flex items-start gap-2 rounded-md border border-warning/40 bg-warning/10 px-2.5 py-2 text-xs text-foreground"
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

        {/* Status, title & attribution */}
        <div className="space-y-2">
          <div className="flex items-start gap-2">
            <span className="mt-1.5 shrink-0">
              <BotItemStatusIcon
                status={toBotItemStatusIcon(
                  item.status,
                  item.pending_inbox_count,
                )}
              />
            </span>
            <h2 className="min-w-0 flex-1 text-sm leading-snug font-semibold text-foreground">
              {item.title}
            </h2>
          </div>

          <div className="flex flex-wrap items-center gap-2 text-[11px] text-muted-foreground">
            <span className="truncate font-mono">
              @{item.owner_bot_handle} · {originText}
            </span>
            {item.parent_title ? (
              <span className="truncate">↳ {item.parent_title}</span>
            ) : null}
            <span className="ml-auto font-mono tabular-nums">
              rev.{item.revision}
            </span>
          </div>

          <div className="flex flex-wrap items-center gap-2 pt-1">
            <Select
              value={item.status}
              disabled={updatingStatus}
              onValueChange={(val) => {
                void handleStatusChange(val as WorkItemStatus);
              }}
            >
              <SelectTrigger
                size="sm"
                aria-label={pick({ zh: '工作项状态', en: 'Item status' })}
                className="h-7 min-w-32 bg-background text-xs"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {STATUS_OPTIONS.map((st) => (
                  <SelectItem key={st} value={st} className="text-xs">
                    {statusLabel(st)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>

            <span className="inline-flex items-center gap-1 text-[11px] text-muted-foreground tabular-nums">
              <Clock aria-hidden className="size-3" />
              <RelativeTime value={item.updated_at} />
            </span>
          </div>
        </div>

        {/* Done means & Waiting note */}
        {item.done_means ? (
          <div className="space-y-1 border-t border-border pt-3">
            <div className="text-[11px] font-medium text-muted-foreground">
              {pick({ zh: '完成标准', en: 'Done means' })}
            </div>
            <p className="text-xs leading-relaxed text-foreground/90">
              {item.done_means}
            </p>
          </div>
        ) : null}

        {item.status === 'waiting' && item.waiting_note ? (
          <div className="rounded-md border border-border bg-muted/40 px-2.5 py-2 text-xs text-muted-foreground">
            <span className="font-medium text-foreground">
              {pick({ zh: '等待原因：', en: 'Waiting on: ' })}
            </span>
            {item.waiting_note}
          </div>
        ) : null}

        {item.description ? (
          <div className="space-y-1 border-t border-border pt-3">
            <div className="text-[11px] font-medium text-muted-foreground">
              {pick({ zh: '说明', en: 'Description' })}
            </div>
            <p className="text-xs leading-relaxed whitespace-pre-wrap text-foreground/90">
              {item.description}
            </p>
          </div>
        ) : null}

        {/* Linked resources pills (work_item_links) */}
        {visibleLinks.length > 0 ? (
          <div className="space-y-1.5 border-t border-border pt-3">
            <div className="text-[11px] font-medium text-muted-foreground">
              {pick({ zh: '关联资源', en: 'Linked resources' })}
            </div>
            <div className="flex flex-wrap gap-1.5">
              {visibleLinks.map((link) => (
                <button
                  key={link.id}
                  type="button"
                  onClick={() => {
                    handleOpenLink(link);
                  }}
                  className="inline-flex max-w-full items-center gap-1 rounded-[5px] border border-border bg-background px-2 py-0.5 text-[11px] text-foreground transition-colors hover:bg-accent/60 focus-visible:ring-1 focus-visible:ring-ring"
                >
                  <LinkKindIcon kind={link.link_kind} />
                  <span className="truncate">
                    {link.label || link.target_ref}
                  </span>
                  {link.link_kind === 'url' ? (
                    <ExternalLink
                      aria-hidden
                      className="size-2.5 shrink-0 text-muted-foreground"
                    />
                  ) : null}
                </button>
              ))}
            </div>
          </div>
        ) : null}

        {/* Zero dual-track approval projection: isolated .security-surface -> POST /v1/inbox/{id}/resolve */}
        {inboxItems.length > 0 ? (
          <div className="space-y-2 border-t border-border pt-3">
            <div className="flex items-center gap-1.5 text-[11px] font-medium text-muted-foreground">
              <ShieldAlert aria-hidden className="size-3.5 text-warning" />
              <span>
                {pick({
                  zh: `待审批投影 (${inboxItems.length})`,
                  en: `Pending approvals (${inboxItems.length})`,
                })}
              </span>
            </div>
            {inboxItems.map((inboxItem) => {
              const command = extractCommand(inboxItem.payload);
              const busy = resolvingInboxId === inboxItem.id;
              return (
                <article
                  key={inboxItem.id}
                  data-testid={`projected-inbox-${inboxItem.id}`}
                  className="security-surface space-y-2.5 rounded-lg border border-[var(--sec-border)] p-3"
                >
                  <div className="flex items-start justify-between gap-2">
                    <h3 className="text-xs leading-snug font-semibold text-foreground">
                      {inboxItem.title}
                    </h3>
                    <span className="shrink-0 font-mono text-[10px] text-muted-foreground">
                      {inboxItem.kind}
                    </span>
                  </div>
                  {command ? (
                    <pre className="overflow-x-auto rounded-md border border-border bg-background/80 px-2.5 py-1.5 font-mono text-[11px] text-foreground">
                      $ {command}
                    </pre>
                  ) : null}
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
                </article>
              );
            })}
          </div>
        ) : null}

        {/* Progress comments stream */}
        <div className="space-y-2.5 border-t border-border pt-3">
          <div className="text-[11px] font-medium text-muted-foreground">
            {pick({
              zh: `进展评论 (${comments.length})`,
              en: `Comments (${comments.length})`,
            })}
          </div>

          {comments.length === 0 && !loadingComments ? (
            <p className="text-xs text-muted-foreground">
              {pick({ zh: '暂无进展评论', en: 'No comments yet' })}
            </p>
          ) : (
            <div className="space-y-2">
              {comments.map((comment) => (
                <div
                  key={comment.id}
                  className="space-y-1 rounded-md border border-border/70 bg-background/60 px-2.5 py-2 text-xs"
                >
                  <div className="flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
                    <span className="font-mono font-medium text-foreground">
                      {comment.author_kind === 'bot'
                        ? `@${comment.author_handle ?? comment.author_bot_id ?? 'bot'}`
                        : comment.author_handle || 'Owner'}
                    </span>
                    <span className="tabular-nums">
                      <RelativeTime value={comment.created_at} />
                    </span>
                  </div>
                  <p className="leading-relaxed whitespace-pre-wrap text-foreground/90">
                    {comment.body}
                  </p>
                </div>
              ))}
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
              className="w-full"
            >
              {pick({ zh: '加载更多评论', en: 'Load more comments' })}
            </Button>
          ) : null}
        </div>
      </div>

      {/* Bottom reply composer (Idempotency-Key + ⌘Enter) */}
      <div className="shrink-0 border-t border-border bg-card p-2.5">
        <div className="flex flex-col gap-1.5">
          <Textarea
            aria-label={pick({ zh: '添加评论', en: 'Add comment' })}
            value={replyDraft}
            onChange={(event) => {
              setReplyDraft(event.target.value);
            }}
            onKeyDown={(event) => {
              if (
                (event.metaKey || event.ctrlKey) &&
                event.key === 'Enter' &&
                !event.nativeEvent.isComposing
              ) {
                event.preventDefault();
                void handleSubmitReply();
              }
            }}
            rows={2}
            placeholder={pick({
              zh: '写下进展或决策说明…（⌘Enter 发送）',
              en: 'Write an update or decision… (⌘Enter to send)',
            })}
            className="min-h-14 resize-none text-xs"
          />
          <div className="flex justify-end">
            <Button
              type="button"
              size="xs"
              loading={submittingReply}
              disabled={!replyDraft.trim()}
              onClick={() => {
                void handleSubmitReply();
              }}
            >
              <Send aria-hidden className="size-3" />
              <span>{pick({ zh: '回复', en: 'Reply' })}</span>
            </Button>
          </div>
        </div>
      </div>
    </div>
  );
}
