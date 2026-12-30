import { useQuery, useQueryClient } from '@tanstack/react-query';
import { AlertTriangle, Check, ChevronRight, RefreshCw, X } from 'lucide-react';
import { useEffect, useId, useMemo, useState } from 'react';
import { toast } from 'sonner';

import {
  extractSoulEditProposalFromInbox,
  isSoulEditInboxItem,
  parseUnifiedDiffLines,
  type SoulDiffLine,
  type SoulEditProposalData,
  type SoulEditProposalStatus,
} from '../model/soul-edit';

import { CollapsibleRegion } from '@/components/motion';
import { Button } from '@/components/ui/button';
import { queryKeys, useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { ApiError, createIdempotencyKey, type InboxItem } from '@/lib/api';
import { describeError, isConflict } from '@/lib/errors';
import { cn } from '@/utils/cn';

const DIFF_COLLAPSE_LINE_THRESHOLD = 10;

function isInboxItemRecord(value: unknown): value is InboxItem {
  return (
    typeof value === 'object' &&
    value !== null &&
    typeof (value as { id?: unknown }).id === 'string' &&
    typeof (value as { kind?: unknown }).kind === 'string'
  );
}

/**
 * 安全查找 React Query 缓存中的目标 `InboxItem`：
 * 1. 优先直查 `queryKeys.inboxItem(inboxItemId)`；
 * 2. 遍历 `['inbox']` 前缀缓存时按运行时类型守卫兼容 `useInbox` 的 `InfiniteData`
 *    （`{ pages: InboxListResponse[] }`）、扁平 `InboxListResponse`（`{ items: [...] }`）
 *    以及单条 `InboxItem` / `null` 缓存，彻底杜绝 `undefined.find` 崩溃。
 */
function findCachedInboxItem(
  queryClient: ReturnType<typeof useQueryClient>,
  inboxItemId: string,
): InboxItem | undefined {
  const direct = queryClient.getQueryData(queryKeys.inboxItem(inboxItemId));
  if (isInboxItemRecord(direct) && direct.id === inboxItemId) {
    return direct;
  }

  const entries = queryClient.getQueriesData({
    queryKey: ['inbox'],
  });
  for (const [, raw] of entries) {
    if (!raw || typeof raw !== 'object') continue;
    const record = raw as {
      pages?: unknown;
      items?: unknown;
    };
    if (Array.isArray(record.pages)) {
      for (const page of record.pages) {
        if (!page || typeof page !== 'object') continue;
        const pageItems = (page as { items?: unknown }).items;
        if (!Array.isArray(pageItems)) continue;
        for (const entry of pageItems) {
          if (isInboxItemRecord(entry) && entry.id === inboxItemId) {
            return entry;
          }
        }
      }
      continue;
    }
    if (Array.isArray(record.items)) {
      for (const entry of record.items) {
        if (isInboxItemRecord(entry) && entry.id === inboxItemId) {
          return entry;
        }
      }
      continue;
    }
    if (isInboxItemRecord(raw) && raw.id === inboxItemId) {
      return raw;
    }
  }
  return undefined;
}

export interface SoulEditProposalCardProps {
  proposal: SoulEditProposalData;
  sessionId?: string | null;
  /** 可选外部审批回调（用于 Storybook 或受控容器测试；缺省直接调用 `POST /v1/inbox/:id/resolve`）。 */
  onDecision?: (decision: 'allow' | 'deny') => Promise<void> | void;
  /** 可选刷新回调（用于 409 版本冲突时原位刷新）。 */
  onRefresh?: () => void;
  /** 仅用于 Storybook/测试默认展开全文 Diff。 */
  defaultDiffExpanded?: boolean;
  /** 仅用于 Storybook/测试在终态默认展开历史 Diff。 */
  defaultResolvedExpanded?: boolean;
  /** 仅用于 Storybook/测试预置 409 版本冲突提示。 */
  initialConflictMessage?: string | null;
}

function UnifiedDiffViewport({
  lines,
  expanded,
  onToggleExpand,
  canToggleExpand,
  readOnly = false,
}: {
  lines: readonly SoulDiffLine[];
  expanded: boolean;
  onToggleExpand?: () => void;
  canToggleExpand: boolean;
  readOnly?: boolean;
}) {
  const { pick } = useI18n();

  if (lines.length === 0) {
    return (
      <div className="rounded-[7px] border border-border/80 bg-[var(--sec-code-bg)] px-3 py-2 font-mono text-xs text-muted-foreground">
        {pick({ zh: '暂无差异内容', en: 'No diff content' })}
      </div>
    );
  }

  return (
    <div className="overflow-hidden rounded-[7px] border border-border/80 bg-[var(--sec-code-bg)]">
      <div
        role="region"
        aria-label={pick({
          zh: 'SOUL.md 差异内容',
          en: 'SOUL.md unified diff',
        })}
        tabIndex={0}
        data-testid="soul-diff-viewport"
        data-expanded={expanded ? 'true' : 'false'}
        className={cn(
          'overflow-x-hidden py-1 font-mono text-[12px] leading-[1.55] tabular-nums focus-visible:outline-2 focus-visible:outline-ring',
          !expanded && !readOnly && 'max-h-[220px] overflow-y-auto',
          readOnly && 'max-h-[260px] overflow-y-auto',
        )}
      >
        {lines.map((line, index) => {
          if (line.kind === 'hunk') {
            return (
              <div
                key={`h-${index}`}
                className="bg-muted/50 px-2.5 py-0.5 text-[11px] break-words whitespace-pre-wrap text-muted-foreground/85"
              >
                {line.text}
              </div>
            );
          }
          const lineNum =
            line.kind === 'del' ? line.oldLine : (line.newLine ?? line.oldLine);
          return (
            <div
              key={`l-${index}`}
              data-diff-kind={line.kind}
              className={cn(
                'flex min-w-0 items-baseline',
                line.kind === 'add' &&
                  'bg-[var(--diff-add-bg)] text-[var(--diff-add-fg)]',
                line.kind === 'del' &&
                  'bg-[var(--diff-del-bg)] text-[var(--diff-del-fg)]',
                line.kind === 'context' && 'text-muted-foreground',
              )}
            >
              <span
                aria-hidden
                className="w-[34px] shrink-0 px-1.5 text-right text-[11px] select-none"
              >
                {lineNum ?? ''}
              </span>
              <span
                aria-hidden
                className="w-4 shrink-0 text-center select-none"
              >
                {line.marker}
              </span>
              <span className="min-w-0 flex-1 pr-3 break-words whitespace-pre-wrap">
                {line.text}
              </span>
            </div>
          );
        })}
      </div>

      {canToggleExpand && onToggleExpand ? (
        <div className="border-t border-border/70 bg-muted/25 px-2.5 py-1">
          <button
            type="button"
            data-testid="soul-diff-expand-toggle"
            onClick={onToggleExpand}
            className="text-[11.5px] font-medium text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            {expanded
              ? pick({ zh: '收起 Diff', en: 'Collapse diff' })
              : pick({ zh: '展开全文 Diff', en: 'Expand full diff' })}
          </button>
        </div>
      ) : null}
    </div>
  );
}

/**
 * `SOUL.md` 人设变更提议 Diff 审批确认卡：
 * - 严格挂载 `.security-surface` 中性底 + `7px bg-warning-dot`（零大面积琥珀铺底）；
 * - 展示纯 Bot 名微芯片（零 `@` 前缀）、`+N -M` 变更统计、可选 `变更原因` 行与嵌入式 Unified Diff 视口；
 * - 当会话流 `bot.soul_proposal` 通知不含完整 `unified_diff` 时，自动从 Inbox 缓存或 `GET /v1/inbox/:id`
 *   回填 `unifiedDiff`、`oldContent`、`proposedContent` 与最新终态，确保待审批态与已坍缩回看态均完整呈现差异；
 * - 批准/拒绝调用 `POST /v1/inbox/:inbox_id/resolve`（`{ kind: 'soul_edit', decision: 'allow' | 'deny' }`），
 *   遇 409 版本冲突展示原位刷新条，处理完成后以 `.ello-enter-morph` 平滑坍缩为 `34px` 单行并支持展开回看历史 Diff。
 */
export function SoulEditProposalCard({
  proposal,
  sessionId,
  onDecision,
  onRefresh,
  defaultDiffExpanded = false,
  defaultResolvedExpanded = false,
  initialConflictMessage = null,
}: SoulEditProposalCardProps) {
  const { locale, pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();
  const resolvedPanelId = useId();

  const [optimisticStatus, setOptimisticStatus] =
    useState<SoulEditProposalStatus | null>(null);
  const [submitting, setSubmitting] = useState<'allow' | 'deny' | null>(null);
  const [conflictMsg, setConflictMsg] = useState<string | null>(
    initialConflictMessage,
  );
  const [diffExpanded, setDiffExpanded] = useState(defaultDiffExpanded);
  const [resolvedOpen, setResolvedOpen] = useState(defaultResolvedExpanded);

  const hasInboxItemId = Boolean(proposal.inboxItemId.trim());

  const cachedInboxItem = useMemo<InboxItem | undefined>(() => {
    if (!hasInboxItemId) return undefined;
    return findCachedInboxItem(queryClient, proposal.inboxItemId);
  }, [hasInboxItemId, proposal.inboxItemId, queryClient]);

  const hydratedInboxQuery = useQuery<InboxItem | null>({
    queryKey: queryKeys.inboxItem(proposal.inboxItemId),
    queryFn: async ({ signal }) => {
      if (!shell) return null;
      try {
        return await shell.api.getInboxItem(proposal.inboxItemId, signal);
      } catch (error: unknown) {
        if (error instanceof ApiError && error.status === 404) {
          return null;
        }
        throw error;
      }
    },
    enabled: shell !== null && hasInboxItemId,
    placeholderData: cachedInboxItem,
    staleTime: 10_000,
    retry: false,
  });

  const hydratedInboxItem = hydratedInboxQuery.data ?? cachedInboxItem ?? null;

  const effectiveProposal = useMemo<SoulEditProposalData>(() => {
    if (!hydratedInboxItem || !isSoulEditInboxItem(hydratedInboxItem)) {
      return proposal;
    }
    const fromInbox = extractSoulEditProposalFromInbox(hydratedInboxItem);
    const mergedUnifiedDiff = proposal.unifiedDiff.trim()
      ? proposal.unifiedDiff
      : fromInbox.unifiedDiff;
    const resolvedStatus: SoulEditProposalStatus =
      fromInbox.status !== 'pending' ? fromInbox.status : proposal.status;
    return {
      ...proposal,
      botId: proposal.botId || fromInbox.botId,
      botName: proposal.botName || fromInbox.botName,
      baseSha256: proposal.baseSha256 || fromInbox.baseSha256,
      proposedSha256: proposal.proposedSha256 || fromInbox.proposedSha256,
      oldContent: proposal.oldContent ?? fromInbox.oldContent,
      proposedContent: proposal.proposedContent ?? fromInbox.proposedContent,
      unifiedDiff: mergedUnifiedDiff,
      addedLines:
        proposal.addedLines > 0 ? proposal.addedLines : fromInbox.addedLines,
      removedLines:
        proposal.removedLines > 0
          ? proposal.removedLines
          : fromInbox.removedLines,
      reason: proposal.reason ?? fromInbox.reason,
      status: resolvedStatus,
      revision: fromInbox.revision ?? proposal.revision,
      argsHash: fromInbox.argsHash ?? proposal.argsHash ?? null,
    };
  }, [hydratedInboxItem, proposal]);

  useEffect(() => {
    setOptimisticStatus(null);
  }, [effectiveProposal.status, effectiveProposal.inboxItemId]);

  const effectiveStatus: SoulEditProposalStatus =
    optimisticStatus ?? effectiveProposal.status;
  const pureBotName =
    effectiveProposal.botName.trim().replace(/^@+/, '') ||
    effectiveProposal.botId;
  const diffLines = useMemo(
    () => parseUnifiedDiffLines(effectiveProposal.unifiedDiff),
    [effectiveProposal.unifiedDiff],
  );
  const canToggleExpand = diffLines.length > DIFF_COLLAPSE_LINE_THRESHOLD;

  const invalidateRelatedQueries = async (skipSingleInboxItem = false) => {
    const itemId = effectiveProposal.inboxItemId;
    await Promise.all([
      queryClient.invalidateQueries({
        queryKey: ['inbox'],
        predicate: skipSingleInboxItem
          ? (query) =>
              !(
                query.queryKey[0] === 'inbox' &&
                query.queryKey[1] === 'item' &&
                query.queryKey[2] === itemId
              )
          : undefined,
      }),
      queryClient.invalidateQueries({ queryKey: queryKeys.bots() }),
      queryClient.invalidateQueries({
        queryKey: queryKeys.botDetail(effectiveProposal.botId),
      }),
      queryClient.invalidateQueries({
        queryKey: queryKeys.botSoul(effectiveProposal.botId),
      }),
      ...(sessionId
        ? [
            queryClient.invalidateQueries({
              queryKey: queryKeys.transcript(sessionId),
            }),
          ]
        : []),
    ]);
  };

  /**
   * 409 冲突或手动刷新：先 `cancelQueries` 终止仍在飞行的首轮 `GET /v1/inbox/:id`，
   * 再直拉服务端最新终态写入 `queryKeys.inboxItem(id)`，避免 TanStack Query v5 在
   * `state.data === undefined` 时复用陈旧请求导致卡片卡在 `pending`。
   */
  const refreshSoulInboxState = async () => {
    const itemId = effectiveProposal.inboxItemId;
    let hydrated = false;
    if (hasInboxItemId) {
      const itemKey = queryKeys.inboxItem(itemId);
      await queryClient.cancelQueries({ queryKey: itemKey });
      if (shell) {
        try {
          const latest = await shell.api.getInboxItem(itemId);
          queryClient.setQueryData(itemKey, latest);
          hydrated = true;
        } catch (fetchErr: unknown) {
          if (fetchErr instanceof ApiError && fetchErr.status === 404) {
            queryClient.setQueryData(itemKey, null);
            hydrated = true;
          }
        }
      }
    }
    await invalidateRelatedQueries(hydrated);
  };

  const canSubmit = Boolean(onDecision || shell);

  const handleResolve = async (decision: 'allow' | 'deny') => {
    if (submitting || !canSubmit) return;
    setSubmitting(decision);
    setConflictMsg(null);
    try {
      if (onDecision) {
        await onDecision(decision);
      } else if (shell) {
        const expectedRevision =
          hydratedInboxItem?.revision ?? effectiveProposal.revision;
        const expectedArgsHash =
          hydratedInboxItem?.args_hash ?? effectiveProposal.argsHash ?? null;
        await shell.api.requestJson(
          'POST',
          `/v1/inbox/${encodeURIComponent(effectiveProposal.inboxItemId)}/resolve`,
          {
            body: {
              kind: 'soul_edit',
              decision,
              ...(expectedRevision !== undefined
                ? { expected_revision: expectedRevision }
                : {}),
              ...(expectedArgsHash
                ? { expected_args_hash: expectedArgsHash }
                : {}),
            },
            headers: { 'Idempotency-Key': createIdempotencyKey() },
          },
        );
      }
      setOptimisticStatus(decision === 'allow' ? 'approved' : 'rejected');
      void invalidateRelatedQueries();
      toast.success(
        decision === 'allow'
          ? pick({
              zh: `已更新 ${pureBotName} 的 SOUL.md`,
              en: `Updated ${pureBotName}'s SOUL.md`,
            })
          : pick({
              zh: `已拒绝 ${pureBotName} 的 SOUL.md 变更`,
              en: `Rejected ${pureBotName}'s SOUL.md edit`,
            }),
      );
    } catch (error: unknown) {
      if (isConflict(error)) {
        await refreshSoulInboxState();
        setConflictMsg(
          pick({
            zh: 'SOUL.md 变更提议已过期、被取消或版本已变化，请刷新后查看最新状态',
            en: 'SOUL.md proposal is no longer pending or changed concurrently; refresh to review latest state',
          }),
        );
      } else {
        toast.error(describeError(error, locale).text);
      }
    } finally {
      setSubmitting(null);
    }
  };

  const handleRefresh = () => {
    setConflictMsg(null);
    if (onRefresh) {
      onRefresh();
    } else {
      void refreshSoulInboxState();
    }
  };

  // Terminal state (approved / rejected / cancelled / ignored / expired / superseded):
  // in-place 34px collapsed read-only strip with expandable historical diff
  if (effectiveStatus !== 'pending') {
    const isApproved = effectiveStatus === 'approved';
    const summaryText = (() => {
      switch (effectiveStatus) {
        case 'approved':
          return pick({
            zh: `已批准更新 ${pureBotName} 的 SOUL.md (+${String(effectiveProposal.addedLines)} -${String(effectiveProposal.removedLines)})`,
            en: `Approved SOUL.md update for ${pureBotName} (+${String(effectiveProposal.addedLines)} -${String(effectiveProposal.removedLines)})`,
          });
        case 'cancelled':
          return pick({
            zh: `已取消 ${pureBotName} 的 SOUL.md 变更提议`,
            en: `Cancelled SOUL.md update proposal for ${pureBotName}`,
          });
        case 'expired':
          return pick({
            zh: `${pureBotName} 的 SOUL.md 变更提议已过期`,
            en: `Expired SOUL.md update proposal for ${pureBotName}`,
          });
        case 'superseded':
          return pick({
            zh: `${pureBotName} 的 SOUL.md 变更提议已被取代`,
            en: `Superseded SOUL.md update proposal for ${pureBotName}`,
          });
        case 'ignored':
          return pick({
            zh: `已忽略 ${pureBotName} 的 SOUL.md 变更提议`,
            en: `Dismissed SOUL.md update proposal for ${pureBotName}`,
          });
        case 'rejected':
        default:
          return pick({
            zh: `已拒绝更新 ${pureBotName} 的 SOUL.md`,
            en: `Rejected SOUL.md update for ${pureBotName}`,
          });
      }
    })();

    return (
      <section
        aria-label={summaryText}
        data-testid="soul-edit-proposal-resolved"
        data-proposal-status={effectiveStatus}
        data-inbox-id={effectiveProposal.inboxItemId}
        className="ello-enter-morph my-1 flex flex-col gap-1"
      >
        <button
          type="button"
          aria-expanded={resolvedOpen}
          aria-controls={resolvedPanelId}
          data-testid="soul-edit-resolved-toggle"
          onClick={() => {
            setResolvedOpen((prev) => !prev);
          }}
          className="ello-press-subtle flex h-[34px] w-full min-w-0 items-center gap-2 rounded-[8px] bg-foreground/[0.025] px-3 text-left text-[12.5px] transition-colors hover:bg-foreground/[0.05] focus-visible:outline-2 focus-visible:outline-ring"
        >
          {isApproved ? (
            <Check
              aria-hidden
              className="size-3.5 shrink-0 text-[var(--success)]"
            />
          ) : (
            <X
              aria-hidden
              className="size-3.5 shrink-0 text-muted-foreground"
            />
          )}
          <span className="min-w-0 flex-1 truncate font-medium text-foreground">
            {summaryText}
          </span>
          <ChevronRight
            aria-hidden
            className={cn(
              'size-3.5 shrink-0 text-muted-foreground transition-transform duration-[150ms] ease-[var(--ease-out)]',
              resolvedOpen && 'rotate-90',
            )}
          />
        </button>

        <CollapsibleRegion
          id={resolvedPanelId}
          open={resolvedOpen}
          slot="soul-edit-resolved-diff"
        >
          <div className="pt-1">
            <UnifiedDiffViewport
              lines={diffLines}
              expanded
              canToggleExpand={false}
              readOnly
            />
          </div>
        </CollapsibleRegion>
      </section>
    );
  }

  // Pending state: .security-surface neutral card with 7px warning-dot + embedded Unified Diff
  return (
    <section
      aria-label={pick({
        zh: `提议更新 ${pureBotName} 的 SOUL.md`,
        en: `Proposed SOUL.md update for ${pureBotName}`,
      })}
      data-testid="soul-edit-proposal-card"
      data-security-surface="true"
      data-proposal-status="pending"
      data-inbox-id={effectiveProposal.inboxItemId}
      className="security-surface my-1 rounded-[10px] border border-[var(--sec-border)] bg-[var(--sec-surface)] px-4 py-3.5 text-[var(--sec-fg)] shadow-[var(--sec-shadow)]"
    >
      {/* Header row */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <span
            aria-hidden
            data-testid="soul-proposal-warning-dot"
            className="size-[7px] shrink-0 rounded-full bg-warning-dot"
          />
          <span className="text-[13.5px] font-semibold tracking-[-0.01em] text-[var(--sec-fg)]">
            {pick({ zh: '提议更新 SOUL.md', en: 'Proposed SOUL.md update' })}
          </span>
          <span
            data-testid="soul-proposal-bot-chip"
            className="inline-flex h-5 max-w-[140px] shrink-0 items-center truncate rounded-[5px] border border-border bg-secondary px-1.5 text-[11.5px] font-medium text-foreground"
          >
            {pureBotName}
          </span>
        </div>

        <div
          data-testid="soul-proposal-diff-stats"
          className="ml-auto flex shrink-0 items-center gap-1.5 font-mono text-[11.5px] font-medium tabular-nums"
        >
          <span className="text-[var(--diff-add-fg)]">
            +{effectiveProposal.addedLines}
          </span>
          <span className="text-[var(--diff-del-fg)]">
            -{effectiveProposal.removedLines}
          </span>
        </div>
      </div>

      {/* Optional reason line (max 2 lines, frameless) */}
      {effectiveProposal.reason ? (
        <p
          data-testid="soul-proposal-reason"
          className="mt-2 line-clamp-2 text-[12.5px] leading-[1.5] text-[var(--sec-muted)]"
        >
          <span>{pick({ zh: '变更原因：', en: 'Reason: ' })}</span>
          <span className="text-[var(--sec-fg)]/90">
            {effectiveProposal.reason}
          </span>
        </p>
      ) : null}

      {/* Embedded Unified Diff viewport */}
      <div className="mt-2.5">
        <UnifiedDiffViewport
          lines={diffLines}
          expanded={diffExpanded}
          canToggleExpand={canToggleExpand}
          onToggleExpand={() => {
            setDiffExpanded((prev) => !prev);
          }}
        />
      </div>

      {/* Inline 409 conflict notice */}
      {conflictMsg ? (
        <div
          role="alert"
          data-testid="soul-proposal-conflict"
          className="mt-2.5 flex items-center justify-between gap-2 rounded-[7px] border border-destructive/35 bg-destructive/10 px-2.5 py-1.5 text-xs text-destructive"
        >
          <div className="flex min-w-0 items-center gap-1.5">
            <AlertTriangle aria-hidden className="size-3.5 shrink-0" />
            <span className="min-w-0 break-words">{conflictMsg}</span>
          </div>
          <Button
            type="button"
            variant="outline"
            size="xs"
            data-testid="soul-proposal-refresh-btn"
            onClick={handleRefresh}
            className="shrink-0"
          >
            <RefreshCw aria-hidden className="size-3" />
            <span>{pick({ zh: '刷新', en: 'Refresh' })}</span>
          </Button>
        </div>
      ) : null}

      {/* Action buttons */}
      <div className="mt-3 flex items-center justify-end gap-2">
        <Button
          type="button"
          variant="outline"
          size="xs"
          disabled={submitting !== null || !canSubmit}
          loading={submitting === 'deny'}
          data-testid="soul-proposal-deny-btn"
          onClick={() => {
            void handleResolve('deny');
          }}
        >
          {pick({ zh: '拒绝', en: 'Reject' })}
        </Button>
        <Button
          type="button"
          variant="default"
          size="xs"
          disabled={submitting !== null || !canSubmit}
          loading={submitting === 'allow'}
          data-testid="soul-proposal-approve-btn"
          onClick={() => {
            void handleResolve('allow');
          }}
          className="bg-[var(--sec-primary-bg)] text-[var(--sec-primary-fg)] hover:opacity-90"
        >
          {pick({
            zh: '批准并更新 SOUL.md',
            en: 'Approve & update SOUL.md',
          })}
        </Button>
      </div>
    </section>
  );
}
