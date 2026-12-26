import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ArrowUpRight,
  ChevronDown,
  Folder,
  Pencil,
  Plug,
  Shield,
} from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { toast } from 'sonner';

import type { BotCreateOfferStep } from '../../model/step-types';

import {
  BOT_OFFER_COPY,
  OFFER_HARNESS_NAMES,
  OFFER_PERM_LABELS,
} from './bot-offer-copy';

import {
  HarnessIcon,
  resolveBotAvatarWithFallback,
} from '@/components/bot-avatar';
import {
  queryKeys,
  useBots,
  useConnectors,
  useProjects,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  ApiError,
  type BotOfferStatus,
  type HarnessId,
  type InboxItem,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { navigateBot } from '@/lib/navigation';
import { getOverlaysActions } from '@/store/overlays';
import { normalizeBotNameKey } from '@/utils/bot-name';
import { cn } from '@/utils/cn';

export interface BotCreateOfferCardProps {
  step: BotCreateOfferStep;
  sessionId: string;
  /** Storybook / 单元测试可选：初始展开指令预览区。 */
  defaultSoulOpen?: boolean;
  /** Storybook / 单元测试可选：强制模拟该 Bot 已被删除态。 */
  botDeletedOverride?: boolean;
}

interface HydratedOfferInboxState {
  status: BotOfferStatus;
  createdBotId: string | null;
  createdBotName: string | null;
  createdBotAvatarRef: string | null;
}

function readOptionalString(
  obj: Record<string, unknown> | null | undefined,
  key: string,
): string | null {
  if (!obj) return null;
  const val = obj[key];
  return typeof val === 'string' && val.trim().length > 0 ? val.trim() : null;
}

function mapInboxItemToOfferState(item: InboxItem): HydratedOfferInboxState {
  const resolution =
    item.resolution && typeof item.resolution === 'object'
      ? (item.resolution as Record<string, unknown>)
      : null;
  const resStatus = readOptionalString(resolution, 'status');
  const createdBotId = readOptionalString(resolution, 'created_bot_id');
  const createdBotName = readOptionalString(resolution, 'created_bot_name');
  const createdBotAvatarRef = readOptionalString(
    resolution,
    'created_bot_avatar_ref',
  );

  let status: BotOfferStatus;
  switch (item.state) {
    case 'pending':
      status = 'pending';
      break;
    case 'approved':
    case 'resolved':
      if (resStatus === 'dismissed' || item.outcome === 'dismissed') {
        status = 'dismissed';
      } else if (resStatus === 'rejected' || item.outcome === 'denied') {
        status = 'rejected';
      } else {
        status = 'created';
      }
      break;
    case 'rejected':
      status = resStatus === 'dismissed' ? 'dismissed' : 'rejected';
      break;
    case 'cancelled':
      status = 'cancelled';
      break;
    case 'expired':
      status = 'expired';
      break;
    case 'superseded':
      status = 'superseded';
      break;
    case 'ignored':
      status = 'dismissed';
      break;
    default:
      status = 'cancelled';
      break;
  }

  return {
    status,
    createdBotId: status === 'created' ? createdBotId : null,
    createdBotName: status === 'created' ? createdBotName : null,
    createdBotAvatarRef: status === 'created' ? createdBotAvatarRef : null,
  };
}

function isCreatedOfferStatus(status: BotOfferStatus): boolean {
  return status === 'created' || status === 'accepted' || status === 'approved';
}

function terminalOfferCopy(status: BotOfferStatus) {
  switch (status) {
    case 'cancelled':
      return BOT_OFFER_COPY.cancelled;
    case 'rejected':
      return BOT_OFFER_COPY.rejected;
    case 'expired':
      return BOT_OFFER_COPY.expired;
    case 'superseded':
      return BOT_OFFER_COPY.superseded;
    default:
      return BOT_OFFER_COPY.dismissed;
  }
}

/**
 * 对话流内嵌 `BotCreateOfferCard`（由 `ello bot create --offer` 产生，绑定 SQLite `inbox_items` 原子状态机）：
 * - 严格与消息列 `0px` 左右齐平，纯中性 `1px` 语义卡片（零色值字面量、零大面积琥珀底色、零灰色解释废话）；
 * - 订阅 `queryKeys.inboxItem(inboxItemId)` 与 Global SSE 实时同步取消、拒绝、过期或替代终态；
 * - 单向终态：`pending`（待确认 + `CSS Grid 0fr → 1fr` 展开指令 + 重名冲突切「重命名并创建…」）
 *   → `created`（`50px` 紧凑单行回执 + 「打开会话 ↗」，若后续删除则回退中性「已删除」）
 *   → 不可操作终态条（`cancelled` / `rejected` / `dismissed` / `expired` / `superseded`）。
 */
export function BotCreateOfferCard({
  step,
  sessionId,
  defaultSoulOpen = false,
  botDeletedOverride,
}: BotCreateOfferCardProps) {
  const { locale, pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();
  const { bots, isLoading: botsLoading, isFetching: botsFetching } = useBots();
  const { projects } = useProjects();
  const { connectors } = useConnectors();

  const inboxItemId = step.inboxItemId?.trim() || step.offerId;
  const liveInboxQuery = useQuery<InboxItem | null>({
    queryKey: queryKeys.inboxItem(inboxItemId),
    queryFn: async ({ signal }) => {
      if (!shell || !inboxItemId) return null;
      try {
        return await shell.api.getInboxItem(inboxItemId, signal);
      } catch (error: unknown) {
        if (error instanceof ApiError && error.status === 404) {
          return null;
        }
        throw error;
      }
    },
    enabled: Boolean(shell && inboxItemId),
    retry: false,
  });
  const liveInbox = liveInboxQuery.data ?? null;
  const liveInboxState = useMemo(
    () => (liveInbox ? mapInboxItemToOfferState(liveInbox) : null),
    [liveInbox],
  );

  const [soulOpen, setSoulOpen] = useState(defaultSoulOpen);
  const [busy, setBusy] = useState(false);
  const [optimistic, setOptimistic] = useState<{
    status: BotOfferStatus;
    createdBotId: string | null;
    createdBotName: string | null;
    createdBotAvatarRef: string | null;
  } | null>(null);

  // 服务端记录或实时 Inbox 状态刷新后清空本地乐观态。
  useEffect(() => {
    setOptimistic(null);
  }, [
    step.status,
    step.createdBotId,
    step.createdBotName,
    liveInbox?.state,
    liveInbox?.revision,
  ]);

  // SQLite inbox_items 的非 pending 终态具有最高真源优先级，确保取消后按钮即时锁定。
  const status: BotOfferStatus =
    liveInboxState && liveInboxState.status !== 'pending'
      ? liveInboxState.status
      : (optimistic?.status ?? step.status);
  const createdBotId =
    (liveInboxState && isCreatedOfferStatus(liveInboxState.status)
      ? liveInboxState.createdBotId
      : null) ??
    optimistic?.createdBotId ??
    step.createdBotId;
  const createdBotName =
    (liveInboxState && isCreatedOfferStatus(liveInboxState.status)
      ? liveInboxState.createdBotName
      : null) ??
    optimistic?.createdBotName ??
    step.createdBotName;
  const createdBotAvatarRef =
    (liveInboxState && isCreatedOfferStatus(liveInboxState.status)
      ? liveInboxState.createdBotAvatarRef
      : null) ??
    optimistic?.createdBotAvatarRef ??
    step.createdBotAvatarRef;

  const expectedRevision =
    typeof liveInbox?.revision === 'number' ? liveInbox.revision : undefined;
  const expectedArgsHash =
    typeof liveInbox?.args_hash === 'string' &&
    liveInbox.args_hash.trim().length > 0
      ? liveInbox.args_hash
      : undefined;

  const proposal = step.proposal;
  const engine: HarnessId = proposal.default_harness_id ?? 'native';
  const perm = proposal.default_permission_mode ?? 'accept_edits';

  const projectNames = useMemo(() => {
    const map = new Map(projects.map((p) => [p.id, p.name]));
    return (proposal.project_ids ?? []).map((pid) => map.get(pid) ?? pid);
  }, [projects, proposal.project_ids]);

  const connectorItems = useMemo(() => {
    const map = new Map(connectors.map((c) => [c.id, c.name.trim() || c.id]));
    return (proposal.connector_ids ?? []).map((cid) => ({
      id: cid,
      label: map.get(cid) ?? cid,
    }));
  }, [connectors, proposal.connector_ids]);

  const nameTaken = useMemo(() => {
    const key = normalizeBotNameKey(proposal.name);
    if (!key) return false;
    return bots.some((b) => normalizeBotNameKey(b.name) === key);
  }, [bots, proposal.name]);

  const liveCreatedBot = useMemo(() => {
    if (!createdBotId) return null;
    return bots.find((b) => b.id === createdBotId) ?? null;
  }, [bots, createdBotId]);

  const isCreatedBotDeleted =
    botDeletedOverride ??
    (isCreatedOfferStatus(status) &&
      Boolean(createdBotId) &&
      !botsLoading &&
      !botsFetching &&
      bots.length > 0 &&
      liveCreatedBot === null &&
      optimistic === null);

  const openEditDialog = (focusNameOnConflict = false) => {
    getOverlaysActions().openNewBotDialogFromOffer({
      sessionId,
      offerId: step.offerId,
      inboxItemId,
      expectedRevision: expectedRevision ?? null,
      expectedArgsHash: expectedArgsHash ?? null,
      proposerBotId: step.proposerBotId,
      proposerBotName: step.proposerBotName,
      proposal,
      focusNameOnConflict,
    });
  };

  const syncOfferQueries = () => {
    void queryClient.invalidateQueries({ queryKey: ['inbox'] });
    void queryClient.invalidateQueries({
      queryKey: queryKeys.transcript(sessionId),
    });
  };

  /**
   * 409 冲突恢复：在 TanStack Query v5 中，若首轮 `GET /v1/inbox/:id` 仍在飞行且
   * `state.data === undefined`，仅调 `invalidateQueries` 会复用旧 Promise 而令卡片卡在
   * `pending`。因此必须先 `cancelQueries` 取消旧请求，再直拉权威终态写入缓存。
   */
  const refreshOfferOnConflict = async () => {
    const itemKey = queryKeys.inboxItem(inboxItemId);
    await queryClient.cancelQueries({ queryKey: itemKey });
    let hydrated = false;
    if (shell && inboxItemId) {
      try {
        const latest = await shell.api.getInboxItem(inboxItemId);
        queryClient.setQueryData(itemKey, latest);
        hydrated = true;
      } catch (fetchErr: unknown) {
        if (fetchErr instanceof ApiError && fetchErr.status === 404) {
          queryClient.setQueryData(itemKey, null);
          hydrated = true;
        }
      }
    }
    void queryClient.invalidateQueries({ queryKey: queryKeys.bots() });
    void queryClient.invalidateQueries({
      queryKey: queryKeys.transcript(sessionId),
    });
    void queryClient.invalidateQueries({
      queryKey: ['inbox'],
      predicate: hydrated
        ? (query) =>
            !(
              query.queryKey[0] === 'inbox' &&
              query.queryKey[1] === 'item' &&
              query.queryKey[2] === inboxItemId
            )
        : undefined,
    });
  };

  const handleDirectCreate = async () => {
    if (nameTaken) {
      openEditDialog(true);
      return;
    }
    if (!shell || busy || status !== 'pending') return;
    setBusy(true);
    try {
      const atomicResolved = await shell.api.resolveBotOffer(
        sessionId,
        step.offerId,
        {
          action: 'accept',
          expected_revision: expectedRevision,
          expected_args_hash: expectedArgsHash,
        },
      );
      const finalBotId = atomicResolved.created_bot_id?.trim() || null;
      const finalBotName = atomicResolved.created_bot_name?.trim() || null;
      const finalBotAvatarRef = atomicResolved.created_bot_avatar_ref ?? null;
      const resolvedName = finalBotName || proposal.name;
      setOptimistic({
        status: 'created',
        createdBotId: finalBotId,
        createdBotName: resolvedName,
        createdBotAvatarRef: finalBotAvatarRef,
      });
      void queryClient.invalidateQueries({ queryKey: queryKeys.bots() });
      void queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() });
      syncOfferQueries();
      if ((proposal.connector_ids ?? []).length > 0) {
        void queryClient.invalidateQueries({ queryKey: ['connectors'] });
      }
      toast(`${pick(BOT_OFFER_COPY.createdToastPrefix)} ${resolvedName}`);
    } catch (error: unknown) {
      setOptimistic(null);
      if (error instanceof ApiError && error.status === 409) {
        await refreshOfferOnConflict();
      }
      toast.error(describeError(error, locale).text);
    } finally {
      setBusy(false);
    }
  };

  const handleDismiss = async () => {
    if (!shell || busy || status !== 'pending') return;
    setBusy(true);
    setOptimistic({
      status: 'dismissed',
      createdBotId: null,
      createdBotName: null,
      createdBotAvatarRef: null,
    });
    try {
      await shell.api.resolveBotOffer(sessionId, step.offerId, {
        action: 'dismiss',
        expected_revision: expectedRevision,
        expected_args_hash: expectedArgsHash,
      });
      syncOfferQueries();
    } catch (error: unknown) {
      setOptimistic(null);
      if (error instanceof ApiError && error.status === 409) {
        await refreshOfferOnConflict();
      }
      toast.error(describeError(error, locale).text);
    } finally {
      setBusy(false);
    }
  };

  if (isCreatedOfferStatus(status)) {
    const displayName = liveCreatedBot?.name ?? createdBotName ?? proposal.name;
    const displayAvatar = resolveBotAvatarWithFallback(
      liveCreatedBot?.avatar_ref ?? createdBotAvatarRef ?? proposal.avatar_ref,
      liveCreatedBot?.id ?? createdBotId ?? displayName,
    );
    const targetBotId = liveCreatedBot?.id ?? createdBotId;
    return (
      <div
        data-testid="bot-create-offer-card"
        data-offer-id={step.offerId}
        data-offer-state="created"
        className="w-full overflow-hidden rounded-[12px] border border-border bg-card shadow-xs transition-[opacity,transform] duration-160 ease-[var(--ease-out)]"
      >
        <div className="flex min-h-[50px] items-center justify-between gap-3 px-3.5 py-2.5">
          <div className="flex min-w-0 items-center gap-2.5">
            <img
              src={displayAvatar}
              alt=""
              draggable={false}
              className={cn(
                'size-7 shrink-0 rounded-[7px] object-cover ring-1 ring-foreground/10 ring-inset',
                isCreatedBotDeleted && 'opacity-60 grayscale',
              )}
            />
            <span className="truncate text-[14px] font-semibold tracking-[-0.012em] text-foreground">
              {displayName}
            </span>
            {isCreatedBotDeleted ? (
              <span className="inline-flex shrink-0 items-center gap-1.5 text-[11.5px] font-medium text-muted-foreground">
                <span
                  aria-hidden="true"
                  className="size-1.5 rounded-full bg-muted-foreground/60"
                />
                <span>{pick(BOT_OFFER_COPY.deleted)}</span>
              </span>
            ) : (
              <span className="inline-flex shrink-0 items-center gap-1.5 text-[11.5px] font-medium text-success">
                <span
                  aria-hidden="true"
                  className="size-1.5 rounded-full bg-success"
                />
                <span>{pick(BOT_OFFER_COPY.created)}</span>
              </span>
            )}
          </div>
          {!isCreatedBotDeleted && targetBotId && (
            <button
              type="button"
              data-testid="bot-offer-open-chat"
              onClick={() => {
                navigateBot(targetBotId);
              }}
              className="inline-flex h-7 shrink-0 items-center gap-1.5 rounded-[7px] border border-border bg-popover px-2.5 text-xs font-medium text-foreground transition-[background-color,border-color,transform] duration-[110ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring active:scale-[0.97] pointer-hover:border-foreground/20 pointer-hover:bg-accent/70"
            >
              <span>{pick(BOT_OFFER_COPY.openChat)}</span>
              <ArrowUpRight aria-hidden="true" className="size-[13px]" />
            </button>
          )}
        </div>
      </div>
    );
  }

  if (status !== 'pending') {
    const avatarSrc = resolveBotAvatarWithFallback(
      proposal.avatar_ref,
      proposal.name,
    );
    return (
      <div
        data-testid="bot-create-offer-card"
        data-offer-id={step.offerId}
        data-offer-state={status}
        className="w-full overflow-hidden rounded-[12px] border border-border bg-card shadow-xs transition-[opacity,transform] duration-160 ease-[var(--ease-out)]"
      >
        <div className="flex min-h-[50px] items-center justify-between gap-3 px-3.5 py-2.5">
          <div className="flex min-w-0 items-center gap-2.5">
            <img
              src={avatarSrc}
              alt=""
              draggable={false}
              className="size-7 shrink-0 rounded-[7px] object-cover opacity-70 ring-1 ring-foreground/10 grayscale-[0.6] ring-inset"
            />
            <span className="truncate text-[12.5px] text-muted-foreground">
              {pick(terminalOfferCopy(status))} · {proposal.name}
            </span>
          </div>
        </div>
      </div>
    );
  }

  // Pending state
  const avatarSrc = resolveBotAvatarWithFallback(
    proposal.avatar_ref,
    proposal.name,
  );
  const hasSoul = Boolean(proposal.initial_soul?.trim());

  return (
    <div
      data-testid="bot-create-offer-card"
      data-offer-id={step.offerId}
      data-offer-state="pending"
      className="w-full overflow-hidden rounded-[12px] border border-border bg-card shadow-xs transition-[opacity,transform] duration-160 ease-[var(--ease-out)]"
    >
      <div className="flex items-start gap-3 px-4 py-3.5">
        <img
          src={avatarSrc}
          alt=""
          draggable={false}
          className="size-10 shrink-0 rounded-[10px] object-cover ring-1 ring-foreground/10 ring-inset"
        />
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <div className="flex items-center justify-between gap-2.5">
            <div className="inline-flex min-w-0 items-center gap-2">
              <span className="truncate text-[14px] font-semibold tracking-[-0.012em] text-foreground">
                {proposal.name}
              </span>
              <span className="shrink-0 rounded-[5px] border border-border/75 bg-secondary px-1.5 py-px text-[11px] font-medium text-muted-foreground">
                {pick(BOT_OFFER_COPY.badge)}
              </span>
            </div>
            <span className="inline-flex shrink-0 items-center gap-1.5 text-[11.5px] font-medium text-muted-foreground">
              <span
                aria-hidden="true"
                className="size-1.5 rounded-full bg-running"
              />
              <span>{pick(BOT_OFFER_COPY.pending)}</span>
            </span>
          </div>

          {proposal.role && (
            <div className="text-[13px] leading-[1.48] text-foreground/80">
              {proposal.role}
            </div>
          )}

          <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
            <span className="inline-flex h-6 items-center gap-1.5 rounded-[6px] border border-border bg-popover px-2 text-[11.5px] font-medium whitespace-nowrap text-foreground">
              <HarnessIcon engine={engine} size={12} />
              <span>{OFFER_HARNESS_NAMES[engine]}</span>
              {proposal.default_model && (
                <span className="font-normal text-muted-foreground">
                  · {proposal.default_model}
                </span>
              )}
            </span>

            <span className="inline-flex h-6 items-center gap-1.5 rounded-[6px] border border-border bg-popover px-2 text-[11.5px] font-medium whitespace-nowrap text-foreground">
              <Shield
                aria-hidden="true"
                className="size-3 shrink-0 text-muted-foreground"
              />
              <span>{pick(OFFER_PERM_LABELS[perm])}</span>
            </span>

            {projectNames.map((proj) => (
              <span
                key={proj}
                className="inline-flex h-6 items-center gap-1.5 rounded-[6px] border border-border bg-popover px-2 font-mono text-[11px] font-medium whitespace-nowrap text-foreground"
              >
                <Folder
                  aria-hidden="true"
                  className="size-3 shrink-0 text-muted-foreground"
                />
                <span>{proj}</span>
              </span>
            ))}

            {connectorItems.length > 0 && (
              <span
                data-testid="bot-offer-connectors"
                className="inline-flex flex-wrap items-center gap-1.5"
              >
                {connectorItems.map((item) => (
                  <span
                    key={item.id}
                    data-testid={`bot-offer-connector-${item.id}`}
                    className="inline-flex h-6 items-center gap-1.5 rounded-[6px] border border-border bg-popover px-2 text-[11.5px] font-medium whitespace-nowrap text-foreground"
                  >
                    <Plug
                      aria-hidden="true"
                      className="size-3 shrink-0 text-muted-foreground"
                    />
                    <span className="text-muted-foreground">
                      {pick(BOT_OFFER_COPY.connectorsPending)}
                    </span>
                    <span aria-hidden="true" className="text-muted-foreground">
                      ·
                    </span>
                    <span>{item.label}</span>
                  </span>
                ))}
              </span>
            )}
          </div>

          {hasSoul && (
            <>
              <button
                type="button"
                aria-expanded={soulOpen}
                data-testid="bot-offer-soul-toggle"
                onClick={() => {
                  setSoulOpen((prev) => !prev);
                }}
                className="mt-1.5 inline-flex items-center gap-1 self-start py-0.5 text-[11.5px] font-medium text-muted-foreground transition-colors duration-[110ms] outline-none focus-visible:text-foreground pointer-hover:text-foreground"
              >
                <span>{pick(BOT_OFFER_COPY.soulToggle)}</span>
                <ChevronDown
                  aria-hidden="true"
                  className={cn(
                    'size-3 transition-transform duration-150 ease-[var(--ease-out)]',
                    soulOpen && 'rotate-180',
                  )}
                />
              </button>
              <div
                className={cn(
                  'grid transition-[grid-template-rows] duration-200 ease-[var(--ease-out)]',
                  soulOpen ? 'grid-rows-[1fr]' : 'grid-rows-[0fr]',
                )}
              >
                <div className="overflow-hidden">
                  <div className="mt-2 rounded-lg border border-border/75 bg-muted/55 px-3 py-2 text-[12.5px] leading-[1.55] whitespace-pre-wrap text-foreground/85 dark:bg-background/60">
                    {proposal.initial_soul}
                  </div>
                </div>
              </div>
            </>
          )}
        </div>
      </div>

      <div className="flex items-center justify-between gap-2.5 border-t border-border/75 py-[9px] pr-3.5 pl-4">
        <button
          type="button"
          disabled={busy}
          data-testid="bot-offer-edit"
          onClick={() => {
            openEditDialog(false);
          }}
          className="inline-flex h-7 items-center gap-1.5 rounded-[7px] px-2.5 text-[12.5px] font-medium text-muted-foreground transition-[background-color,color,transform] duration-[110ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring active:scale-[0.97] disabled:opacity-50 pointer-hover:bg-accent pointer-hover:text-foreground"
        >
          <Pencil aria-hidden="true" className="size-3" />
          <span>{pick(BOT_OFFER_COPY.edit)}</span>
        </button>

        <div className="inline-flex items-center gap-2">
          <button
            type="button"
            disabled={busy}
            data-testid="bot-offer-dismiss"
            onClick={() => {
              void handleDismiss();
            }}
            className="inline-flex h-7 items-center rounded-[7px] px-2.5 text-[12.5px] font-medium text-muted-foreground transition-[background-color,color,transform] duration-[110ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring active:scale-[0.97] disabled:opacity-50 pointer-hover:bg-accent pointer-hover:text-foreground"
          >
            {pick(BOT_OFFER_COPY.dismiss)}
          </button>

          <button
            type="button"
            disabled={busy}
            data-testid="bot-offer-create"
            onClick={() => {
              void handleDirectCreate();
            }}
            className="inline-flex h-7 items-center gap-1.5 rounded-[7px] bg-primary px-3 text-[12.5px] font-medium text-primary-foreground transition-[opacity,transform] duration-[110ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-1 active:scale-[0.97] disabled:cursor-default disabled:opacity-55 pointer-hover:not-disabled:opacity-90"
          >
            {busy
              ? pick(BOT_OFFER_COPY.creating)
              : nameTaken
                ? pick(BOT_OFFER_COPY.renameAndCreate)
                : pick(BOT_OFFER_COPY.create)}
          </button>
        </div>
      </div>
    </div>
  );
}
