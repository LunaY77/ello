import { useQueryClient } from '@tanstack/react-query';
import {
  ExternalLink,
  GitPullRequest,
  Link2,
  Lock,
  MessageSquare,
  Send,
  ShieldAlert,
  X,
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
  formatShortItemId,
  isTerminalWorkItemStatus,
} from '../model/work-item-helpers';
import {
  useWorkItemCommentsQuery,
  useWorkItemDetailQuery,
  workItemQueryKeys,
} from '../model/work-item-queries';

import { WorkItemStatusGlyph } from './WorkItemStatusGlyph';

import { RelativeTime } from '@/components/time';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Skeleton } from '@/components/ui/skeleton';
import { Textarea } from '@/components/ui/textarea';
import { paths } from '@/config/paths';
import { queryKeys, useInbox, useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  ApiError,
  createIdempotencyKey,
  type InboxItem,
  type InboxResolveRequest,
  type WorkItemStatus,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { navigateTo } from '@/lib/navigation';
import { cn } from '@/utils/cn';

const ALL_STATUSES: WorkItemStatus[] = [
  'needs_you',
  'in_progress',
  'planned',
  'waiting',
  'done',
  'cancelled',
];

export interface MissionControlDetailPanelProps {
  itemId: string;
  onClose: () => void;
  onSelectItem: (itemId: string) => void;
  /** 每次 `e` 阻断误结触发时递增，驱动详情自动聚焦待审批/阻塞区。 */
  focusBlockerToken?: number;
  containerRef?: (el: HTMLElement | null) => void;
}

/**
 * 右侧 `ItemDetail` 面板（100% 对齐 `C26` `ItemDetail` 规格与 `/v1/items/{id}` 契约）：
 * - 状态 `ui/select` 乐观锁更新（强带 `expected_revision`，409 自动刷新轻提示）；
 * - 若 `pending_inbox_count > 0`，内嵌 Batch 1 `.security-surface` 只读投影审批卡，
 *   决议 `200` 后立即主动失效刷新 `workItems` 与当前详情，并与 SSE 双保险同步；
 * - 关联资源 `work_item_links` 胶囊、子项摘要与游标分页评论流（`⌘Enter` + `Idempotency-Key`）。
 */
export function MissionControlDetailPanel({
  itemId,
  onClose,
  onSelectItem,
  focusBlockerToken = 0,
  containerRef,
}: MissionControlDetailPanelProps) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const { t, pick } = useI18n();

  const detailQuery = useWorkItemDetailQuery(itemId);
  const commentsQuery = useWorkItemCommentsQuery(itemId);
  const inboxQuery = useInbox({ limit: 100 });

  const detail = detailQuery.data;
  const [statusBusy, setStatusBusy] = useState(false);
  const [replyBody, setReplyBody] = useState('');
  const [replyBusy, setReplyBusy] = useState(false);
  const [resolvingInboxId, setResolvingInboxId] = useState<string | null>(null);

  const blockerSectionRef = useRef<HTMLDivElement | null>(null);
  const subitemsSectionRef = useRef<HTMLDivElement | null>(null);
  const replyIdempotencyRef = useRef<string | null>(null);

  useEffect(() => {
    if (focusBlockerToken > 0) {
      const target = blockerSectionRef.current ?? subitemsSectionRef.current;
      target?.focus();
      target?.scrollIntoView({ block: 'nearest' });
    }
  }, [focusBlockerToken]);

  const projectedInboxItems = useMemo(() => {
    if (!detail || detail.pending_inbox_ids.length === 0) return [];
    const idSet = new Set(detail.pending_inbox_ids);
    return inboxQuery.items.filter(
      (i) => idSet.has(i.id) && i.state === 'pending',
    );
  }, [detail, inboxQuery.items]);

  const comments = useMemo(
    () => commentsQuery.data?.pages.flatMap((p) => p.items) ?? [],
    [commentsQuery.data],
  );

  const handleStatusChange = useCallback(
    async (nextStatus: WorkItemStatus) => {
      if (!shell || !detail || statusBusy || nextStatus === detail.status) {
        return;
      }
      setStatusBusy(true);
      try {
        await shell.api.updateWorkItem(detail.id, {
          status: nextStatus,
          expected_revision: detail.revision,
        });
        await Promise.all([
          queryClient.invalidateQueries({
            queryKey: workItemQueryKeys.detail(detail.id),
          }),
          queryClient.invalidateQueries({ queryKey: workItemQueryKeys.all() }),
        ]);
      } catch (error: unknown) {
        if (error instanceof ApiError && error.status === 409) {
          toast.info(t('mc.revisionConflict'));
          await Promise.all([
            queryClient.invalidateQueries({
              queryKey: workItemQueryKeys.detail(detail.id),
            }),
            queryClient.invalidateQueries({
              queryKey: workItemQueryKeys.all(),
            }),
          ]);
        } else {
          toast.error(describeError(error).text);
        }
      } finally {
        setStatusBusy(false);
      }
    },
    [detail, queryClient, shell, statusBusy, t],
  );

  const handleResolveInbox = useCallback(
    async (inboxItem: InboxItem, payload: InboxResolveRequest) => {
      if (!shell || resolvingInboxId) return;
      setResolvingInboxId(inboxItem.id);
      const idempotencyKey = createIdempotencyKey();
      try {
        await shell.resolveInboxItem(
          inboxItem.id,
          {
            ...payload,
            expected_revision: inboxItem.revision,
            ...(inboxItem.args_hash && !payload.expected_args_hash
              ? { expected_args_hash: inboxItem.args_hash }
              : {}),
            decided_via: 'app',
          },
          idempotencyKey,
        );
        // 200 返回后立即主动失效刷新 workItems 与当前详情 + inbox（与 SSE 双保险收敛）
        await Promise.all([
          queryClient.invalidateQueries({ queryKey: workItemQueryKeys.all() }),
          queryClient.invalidateQueries({
            queryKey: workItemQueryKeys.detail(itemId),
          }),
          queryClient.invalidateQueries({ queryKey: queryKeys.inbox() }),
        ]);
        toast.success(
          pick({
            zh: `已处理审批 · ${inboxItem.title}`,
            en: `Resolved approval · ${inboxItem.title}`,
          }),
        );
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      } finally {
        setResolvingInboxId(null);
      }
    },
    [itemId, pick, queryClient, resolvingInboxId, shell],
  );

  const handleSubmitComment = useCallback(async () => {
    if (!shell || !detail || replyBusy) return;
    const trimmed = replyBody.trim();
    if (!trimmed) return;
    setReplyBusy(true);
    const idempotencyKey =
      replyIdempotencyRef.current ?? createIdempotencyKey();
    replyIdempotencyRef.current = idempotencyKey;
    try {
      await shell.api.createWorkItemComment(
        detail.id,
        {
          author_kind: 'user',
          body: trimmed,
          attachments: [],
        },
        undefined,
        idempotencyKey,
      );
      replyIdempotencyRef.current = null;
      setReplyBody('');
      await queryClient.invalidateQueries({
        queryKey: workItemQueryKeys.comments(detail.id),
      });
    } catch (error: unknown) {
      toast.error(describeError(error).text);
    } finally {
      setReplyBusy(false);
    }
  }, [detail, queryClient, replyBody, replyBusy, shell]);

  const handleReplyKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if ((event.metaKey || event.ctrlKey) && event.key === 'Enter') {
      event.preventDefault();
      void handleSubmitComment();
    }
  };

  return (
    <aside
      ref={containerRef}
      tabIndex={-1}
      aria-label={detail?.title ?? 'Work item detail'}
      data-testid="mc-detail-panel"
      className="flex h-full min-h-0 flex-col bg-card text-card-foreground outline-none"
    >
      {/* 顶部栏：状态选择器 + 关闭按钮 */}
      <div className="flex h-11 shrink-0 items-center justify-between gap-2 border-b border-border px-4">
        {detail ? (
          <div className="flex min-w-0 items-center gap-2">
            <Select
              value={detail.status}
              disabled={statusBusy}
              onValueChange={(val) => {
                void handleStatusChange(val as WorkItemStatus);
              }}
            >
              <SelectTrigger
                size="sm"
                aria-label="Work item status"
                data-testid="mc-detail-status-select"
                className="h-7 min-w-[116px]"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {ALL_STATUSES.map((st) => (
                  <SelectItem key={st} value={st}>
                    <span className="inline-flex items-center gap-1.5">
                      <WorkItemStatusGlyph status={st} pendingInboxCount={0} />
                      <span>{detailStatusLabel(st, t)}</span>
                    </span>
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <span className="font-mono text-[11px] text-muted-foreground tabular-nums">
              #{formatShortItemId(detail.id)} · r{detail.revision}
            </span>
          </div>
        ) : (
          <Skeleton className="h-6 w-32" />
        )}

        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          aria-label={t('common.close')}
          data-testid="mc-detail-close"
          onClick={onClose}
          className="size-7 shrink-0"
        >
          <X aria-hidden="true" className="size-3.5" />
        </Button>
      </div>

      {/* 主体滚动区 */}
      <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 py-4">
        {detailQuery.isLoading && !detail ? (
          <div className="flex flex-col gap-3" aria-hidden="true">
            <Skeleton className="h-6 w-3/4" />
            <Skeleton className="h-16 w-full" />
            <Skeleton className="h-24 w-full" />
          </div>
        ) : detailQuery.error && !detail ? (
          <div
            role="alert"
            className="rounded-lg border border-destructive/30 bg-background px-3 py-2 text-xs text-destructive"
          >
            {describeError(detailQuery.error).text}
          </div>
        ) : detail ? (
          <>
            {/* 标题与归属元信息 */}
            <div className="flex flex-col gap-1.5">
              <h2
                data-testid="mc-detail-title"
                className={cn(
                  'text-[15px] leading-snug font-semibold text-foreground',
                  detail.status === 'cancelled' &&
                    'text-muted-foreground line-through',
                )}
              >
                {detail.title}
              </h2>
              <div className="flex flex-wrap items-center gap-x-2 gap-y-1 font-mono text-[11px] text-muted-foreground">
                <span className="text-foreground/85">
                  @{detail.owner_bot_handle}
                </span>
                {detail.origin_bot_handle && (
                  <span>· from @{detail.origin_bot_handle}</span>
                )}
                <span>·</span>
                <span className="uppercase">{detail.priority}</span>
                <span>·</span>
                <span className="tabular-nums">
                  <RelativeTime value={detail.updated_at} mode="ago" />
                </span>
              </div>
            </div>

            {detail.description && (
              <p className="text-[13px] leading-relaxed whitespace-pre-wrap text-foreground/90">
                {detail.description}
              </p>
            )}

            {/* 完成定义与等待说明 */}
            {(detail.done_means || detail.waiting_note) && (
              <div className="flex flex-col gap-2 rounded-lg border border-border bg-background/70 p-3 text-[12px]">
                {detail.done_means && (
                  <div className="flex flex-col gap-0.5">
                    <span className="text-[11px] font-medium text-muted-foreground">
                      {t('mc.detailDoneMeans')}
                    </span>
                    <span className="text-foreground">{detail.done_means}</span>
                  </div>
                )}
                {detail.waiting_note && (
                  <div className="flex flex-col gap-0.5">
                    <span className="text-[11px] font-medium text-muted-foreground">
                      {t('mc.detailWaitingNote')}
                    </span>
                    <span className="text-foreground">
                      {detail.waiting_note}
                    </span>
                  </div>
                )}
              </div>
            )}

            {/* 待审批只读投影（Batch 1 .security-surface，严格消费 --sec-*） */}
            {(detail.pending_inbox_count > 0 ||
              (!isTerminalWorkItemStatus(detail.status) &&
                detail.blocked_by_item_ids.length > 0)) && (
              <div
                ref={blockerSectionRef}
                tabIndex={-1}
                data-testid="mc-detail-blocker-section"
                className="flex flex-col gap-2.5 outline-none"
              >
                {detail.pending_inbox_count > 0 && (
                  <div className="flex flex-col gap-2">
                    <div className="flex items-center gap-1.5 text-[11px] font-medium text-muted-foreground">
                      <ShieldAlert
                        aria-hidden="true"
                        className="size-3.5 text-warning"
                      />
                      <span>
                        {t('mc.detailApprovals')} ({detail.pending_inbox_count})
                      </span>
                    </div>
                    {projectedInboxItems.length > 0 ? (
                      projectedInboxItems.map((inb) => (
                        <ProjectedApprovalCard
                          key={inb.id}
                          item={inb}
                          busy={resolvingInboxId === inb.id}
                          onResolve={handleResolveInbox}
                        />
                      ))
                    ) : (
                      <div
                        data-testid="mc-approval-projection-placeholder"
                        className="security-surface rounded-lg border border-[var(--sec-border-amber)] bg-[var(--sec-surface-amber)] p-3 text-[12px]"
                      >
                        <div className="font-medium text-[var(--sec-warning)]">
                          {pick({
                            zh: `存在 ${detail.pending_inbox_count} 条待确认审批`,
                            en: `${detail.pending_inbox_count} pending approval(s)`,
                          })}
                        </div>
                        <div className="mt-1 font-mono text-[11px] text-[var(--sec-muted)]">
                          {detail.pending_inbox_ids.join(', ')}
                        </div>
                      </div>
                    )}
                  </div>
                )}

                {!isTerminalWorkItemStatus(detail.status) &&
                  detail.blocked_by_item_ids.length > 0 && (
                    <div className="flex flex-col gap-1.5 rounded-lg border border-border bg-background/70 p-3">
                      <div className="flex items-center gap-1.5 text-[11px] font-medium text-muted-foreground">
                        <Lock aria-hidden="true" className="size-3" />
                        <span>
                          {pick({ zh: '前置阻塞依赖', en: 'Blocked by' })}
                        </span>
                      </div>
                      <div className="flex flex-wrap gap-1.5">
                        {detail.blocked_by_item_ids.map((depId) => (
                          <button
                            key={depId}
                            type="button"
                            onClick={() => {
                              onSelectItem(depId);
                            }}
                            className="inline-flex items-center gap-1 rounded border border-border bg-muted/60 px-2 py-0.5 font-mono text-[11px] text-foreground transition-colors hover:bg-accent"
                          >
                            #{formatShortItemId(depId)}
                          </button>
                        ))}
                      </div>
                    </div>
                  )}
              </div>
            )}

            {/* 关联资源 work_item_links 胶囊 */}
            {detail.links.length > 0 && (
              <div className="flex flex-col gap-1.5">
                <span className="text-[11px] font-medium text-muted-foreground">
                  {t('mc.detailLinks')}
                </span>
                <div className="flex flex-wrap gap-1.5">
                  {detail.links.map((link) => {
                    const isExternalUrl =
                      link.target_ref.startsWith('http://') ||
                      link.target_ref.startsWith('https://');
                    const isSession = link.link_kind === 'session';
                    const label = link.label || link.target_ref;
                    if (isExternalUrl) {
                      return (
                        <a
                          key={link.id}
                          href={link.target_ref}
                          target="_blank"
                          rel="noreferrer"
                          className="inline-flex items-center gap-1 rounded-full border border-border bg-background px-2.5 py-0.5 text-[11px] text-foreground transition-colors hover:bg-accent"
                        >
                          {link.link_kind === 'github_pr' ? (
                            <GitPullRequest
                              aria-hidden="true"
                              className="size-3 text-muted-foreground"
                            />
                          ) : (
                            <ExternalLink
                              aria-hidden="true"
                              className="size-3 text-muted-foreground"
                            />
                          )}
                          <span className="max-w-[180px] truncate">
                            {label}
                          </span>
                        </a>
                      );
                    }
                    return (
                      <button
                        key={link.id}
                        type="button"
                        onClick={() => {
                          if (isSession) {
                            navigateTo(paths.session.getHref(link.target_ref));
                          }
                        }}
                        className="inline-flex items-center gap-1 rounded-full border border-border bg-background px-2.5 py-0.5 text-[11px] text-foreground transition-colors hover:bg-accent"
                      >
                        <Link2
                          aria-hidden="true"
                          className="size-3 text-muted-foreground"
                        />
                        <span className="max-w-[180px] truncate">{label}</span>
                      </button>
                    );
                  })}
                </div>
              </div>
            )}

            {/* 子项列表 */}
            {detail.children.length > 0 && (
              <div
                ref={subitemsSectionRef}
                tabIndex={-1}
                data-testid="mc-detail-subitems-section"
                className="flex flex-col gap-1.5 outline-none"
              >
                <span className="text-[11px] font-medium text-muted-foreground">
                  {t('mc.detailSubitems')} ({detail.children.length})
                </span>
                <div className="flex flex-col gap-1">
                  {detail.children.map((child) => (
                    <button
                      key={child.id}
                      type="button"
                      onClick={() => {
                        onSelectItem(child.id);
                      }}
                      className="flex items-center gap-2 rounded-[6px] border border-border/70 bg-background px-2.5 py-1.5 text-left text-[12px] transition-colors hover:bg-accent/55"
                    >
                      <WorkItemStatusGlyph
                        status={child.status}
                        pendingInboxCount={child.pending_inbox_count}
                      />
                      <span
                        className={cn(
                          'min-w-0 flex-1 truncate',
                          child.status === 'cancelled' &&
                            'text-muted-foreground line-through',
                        )}
                      >
                        {child.title}
                      </span>
                      <span className="shrink-0 font-mono text-[11px] text-muted-foreground">
                        @{child.owner_bot_handle}
                      </span>
                    </button>
                  ))}
                </div>
              </div>
            )}

            {/* 游标分页评论流 */}
            <div className="flex flex-col gap-2">
              <div className="flex items-center gap-1.5 text-[11px] font-medium text-muted-foreground">
                <MessageSquare aria-hidden="true" className="size-3" />
                <span>
                  {t('mc.detailComments')} ({comments.length})
                </span>
              </div>

              {comments.length > 0 && (
                <div className="flex flex-col gap-2">
                  {comments.map((cmt) => (
                    <div
                      key={cmt.id}
                      className="flex flex-col gap-1 rounded-lg border border-border/80 bg-background px-3 py-2 text-[12px]"
                    >
                      <div className="flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
                        <span className="font-mono font-medium text-foreground/85">
                          {cmt.author_kind === 'user'
                            ? pick({ zh: '你', en: 'You' })
                            : cmt.author_kind === 'system'
                              ? 'system'
                              : `@${cmt.author_bot_id ?? 'bot'}`}
                        </span>
                        <span className="tabular-nums">
                          <RelativeTime value={cmt.created_at} mode="ago" />
                        </span>
                      </div>
                      <p className="leading-relaxed whitespace-pre-wrap text-foreground">
                        {cmt.body}
                      </p>
                    </div>
                  ))}
                </div>
              )}

              {commentsQuery.hasNextPage && (
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  disabled={commentsQuery.isFetchingNextPage}
                  onClick={() => {
                    void commentsQuery.fetchNextPage();
                  }}
                  className="h-7 self-start text-[12px]"
                >
                  {t('mc.loadMore')}
                </Button>
              )}
            </div>
          </>
        ) : null}
      </div>

      {/* 底部 ⌘Enter 评论回复框 */}
      <div className="shrink-0 border-t border-border bg-background/60 p-3">
        <div className="flex flex-col gap-2">
          <Textarea
            value={replyBody}
            onChange={(event) => {
              setReplyBody(event.target.value);
            }}
            onKeyDown={handleReplyKeyDown}
            placeholder={t('mc.commentPlaceholder')}
            aria-label={t('mc.commentPlaceholder')}
            data-testid="mc-detail-comment-input"
            rows={2}
            className="min-h-[56px] resize-none text-[12px]"
          />
          <div className="flex justify-end">
            <Button
              type="button"
              size="sm"
              disabled={replyBusy || !replyBody.trim() || !detail}
              data-testid="mc-detail-comment-send"
              onClick={() => {
                void handleSubmitComment();
              }}
              className="h-7 gap-1.5 text-[12px]"
            >
              <Send aria-hidden="true" className="size-3" />
              <span>{t('mc.commentSend')}</span>
            </Button>
          </div>
        </div>
      </div>
    </aside>
  );
}

function ProjectedApprovalCard({
  item,
  busy,
  onResolve,
}: {
  item: InboxItem;
  busy: boolean;
  onResolve: (item: InboxItem, payload: InboxResolveRequest) => Promise<void>;
}) {
  const { t, pick } = useI18n();
  const payload = item.payload as Record<string, unknown>;
  const command =
    typeof payload.command === 'string'
      ? payload.command
      : typeof payload.command_or_args === 'string'
        ? payload.command_or_args
        : null;

  const isDecisionKind =
    item.kind === 'cmd' ||
    item.kind === 'browser_write' ||
    item.kind === 'computer_foreground';

  const makeDecisionPayload = (
    decision: 'allow' | 'deny',
  ): InboxResolveRequest => {
    const argsHashField = item.args_hash
      ? { expected_args_hash: item.args_hash }
      : {};
    if (item.kind === 'cmd') {
      return {
        kind: 'cmd',
        decision,
        remember_scope: 'once',
        decided_via: 'app',
        ...argsHashField,
      };
    }
    if (item.kind === 'browser_write') {
      return {
        kind: 'browser_write',
        decision,
        decided_via: 'app',
        ...argsHashField,
      };
    }
    return {
      kind: 'computer_foreground',
      decision,
      decided_via: 'app',
      ...argsHashField,
    };
  };

  return (
    <article
      data-testid={`mc-security-approval-${item.id}`}
      className="security-surface flex flex-col gap-2.5 rounded-lg border border-[var(--sec-border-amber)] bg-[var(--sec-surface-amber)] p-3 text-[12px]"
    >
      <div className="flex items-center justify-between gap-2 text-[11px] text-[var(--sec-warning)]">
        <span className="font-medium">
          {pick({ zh: '安全审批投影', en: 'Security approval' })}
        </span>
        <span className="font-mono text-[var(--sec-muted)] tabular-nums">
          <RelativeTime value={item.created_at} mode="ago" />
        </span>
      </div>
      <div className="font-medium text-[var(--sec-fg)]">{item.title}</div>
      {command && (
        <pre
          tabIndex={0}
          className="overflow-x-auto rounded border border-[var(--sec-border)] bg-[var(--sec-surface)] px-2.5 py-1.5 font-mono text-[11px] text-[var(--sec-fg)] outline-none focus-visible:ring-1 focus-visible:ring-ring"
        >
          $ {command}
        </pre>
      )}
      <div className="flex items-center justify-end gap-1.5 pt-0.5">
        {isDecisionKind ? (
          <>
            <button
              type="button"
              disabled={busy}
              data-testid={`mc-approval-deny-${item.id}`}
              onClick={() => {
                void onResolve(item, makeDecisionPayload('deny'));
              }}
              className="h-7 rounded-[6px] border border-[var(--sec-border)] bg-[var(--sec-bg)] px-2.5 text-[12px] font-medium text-[var(--sec-fg)] transition-opacity hover:opacity-85 disabled:opacity-50"
            >
              {t('home.reject')}
            </button>
            <button
              type="button"
              disabled={busy}
              data-testid={`mc-approval-allow-${item.id}`}
              onClick={() => {
                void onResolve(item, makeDecisionPayload('allow'));
              }}
              className="h-7 rounded-[6px] bg-[var(--sec-primary-bg)] px-2.5 text-[12px] font-medium text-[var(--sec-primary-fg)] transition-opacity hover:opacity-90 disabled:opacity-50"
            >
              {t('home.allow')}
            </button>
          </>
        ) : (
          <button
            type="button"
            disabled={busy}
            data-testid={`mc-approval-allow-${item.id}`}
            onClick={() => {
              const req: InboxResolveRequest =
                item.kind === 'memory_candidate'
                  ? {
                      kind: 'memory_candidate',
                      action: 'accept',
                      decided_via: 'app',
                    }
                  : item.kind === 'browser_handoff'
                    ? {
                        kind: 'browser_handoff',
                        action: 'completed',
                        decided_via: 'app',
                      }
                    : { kind: 'fail', action: 'retry', decided_via: 'app' };
              void onResolve(item, req);
            }}
            className="h-7 rounded-[6px] bg-[var(--sec-primary-bg)] px-2.5 text-[12px] font-medium text-[var(--sec-primary-fg)] transition-opacity hover:opacity-90 disabled:opacity-50"
          >
            {t('home.allow')}
          </button>
        )}
      </div>
    </article>
  );
}

function detailStatusLabel(
  status: WorkItemStatus,
  t: (key: Parameters<ReturnType<typeof useI18n>['t']>[0]) => string,
): string {
  switch (status) {
    case 'planned':
      return t('mc.statusPlanned');
    case 'in_progress':
      return t('mc.statusInProgress');
    case 'needs_you':
      return t('mc.statusNeedsYou');
    case 'waiting':
      return t('mc.statusWaiting');
    case 'done':
      return t('mc.statusDone');
    case 'cancelled':
      return t('mc.statusCancelled');
  }
}
