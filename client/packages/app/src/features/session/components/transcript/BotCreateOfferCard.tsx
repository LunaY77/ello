import { useQueryClient } from '@tanstack/react-query';
import {
  ArrowUpRight,
  ChevronDown,
  Folder,
  Pencil,
  Plug,
  Shield,
  Wrench,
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
import { ApiError, type BotOfferStatus, type HarnessId } from '@/lib/api';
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

/**
 * 对话流内嵌 `BotCreateOfferCard`（由 `ello bot create --offer` 产生）：
 * - 严格与消息列 `0px` 左右齐平，纯中性 `1px` 语义卡片（零色值字面量、零大面积琥珀底色、零灰色解释废话）；
 * - 三态状态机：`pending`（待确认 + `CSS Grid 0fr → 1fr` 展开指令 + 重名冲突切「重命名并创建…」）
 *   → `created`（`50px` 紧凑单行回执 + 「打开会话 ↗」，若后续删除则回退中性「已删除」）
 *   → `dismissed`（紧凑单行 + 「撤销」原地恢复 `pending`）。
 */
export function BotCreateOfferCard({
  step,
  sessionId,
  defaultSoulOpen = false,
  botDeletedOverride,
}: BotCreateOfferCardProps) {
  const { pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();
  const { bots, isLoading: botsLoading, isFetching: botsFetching } = useBots();
  const { projects } = useProjects();
  const { connectors } = useConnectors();

  const [soulOpen, setSoulOpen] = useState(defaultSoulOpen);
  const [busy, setBusy] = useState(false);
  const [optimistic, setOptimistic] = useState<{
    status: BotOfferStatus;
    createdBotId: string | null;
    createdBotName: string | null;
    createdBotAvatarRef: string | null;
  } | null>(null);

  // 服务端记录刷新后同步清空本地乐观态。
  useEffect(() => {
    setOptimistic(null);
  }, [step.status, step.createdBotId, step.createdBotName]);

  const status = optimistic?.status ?? step.status;
  const createdBotId = optimistic?.createdBotId ?? step.createdBotId;
  const createdBotName = optimistic?.createdBotName ?? step.createdBotName;
  const createdBotAvatarRef =
    optimistic?.createdBotAvatarRef ?? step.createdBotAvatarRef;

  const proposal = step.proposal;
  const engine: HarnessId = proposal.default_harness_id ?? 'native';
  const perm = proposal.default_permission_mode ?? 'accept_edits';
  const rawTools = proposal.tools_config ?? {
    web: true,
    browser: true,
    terminal: true,
  };
  const toolCount = [rawTools.web, rawTools.browser, rawTools.terminal].filter(
    Boolean,
  ).length;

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
    (status === 'created' &&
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
      proposerBotId: step.proposerBotId,
      proposerBotName: step.proposerBotName,
      proposal,
      focusNameOnConflict,
    });
  };

  const handleDirectCreate = async () => {
    if (nameTaken) {
      openEditDialog(true);
      return;
    }
    if (!shell || busy) return;
    setBusy(true);
    try {
      let finalBotId: string | null = null;
      let finalBotName: string | null = null;
      let finalBotAvatarRef: string | null = null;
      let shouldFallbackLegacy = false;

      try {
        // 优先单次调用服务端原子批准契约（`action: 'accept'`，绝不预写 `status: 'created'`）：
        // - 升级后端（单事务原子创建）会建 Bot + 授予 `connector_ids` ACL + 落盘 `accepted` + 空闲唤醒并返回 `created_bot_id`；
        // - 旧版后端（严格 JSON 绑定）会在业务逻辑前零副作用返回 HTTP 400/422，仅此时才走分步降级；
        // - 409 Conflict / 5xx / 网络错误等直接抛给外层 toast 并保留 `pending`，绝不双写或损毁 Offer 状态。
        const atomicResolved = await shell.api.resolveBotOffer(
          sessionId,
          step.offerId,
          { action: 'accept' },
        );
        finalBotId = atomicResolved.created_bot_id?.trim() || null;
        finalBotName = atomicResolved.created_bot_name?.trim() || null;
        finalBotAvatarRef = atomicResolved.created_bot_avatar_ref ?? null;
      } catch (atomicError: unknown) {
        if (
          atomicError instanceof ApiError &&
          (atomicError.status === 400 || atomicError.status === 422)
        ) {
          shouldFallbackLegacy = true;
        } else {
          throw atomicError;
        }
      }

      if (shouldFallbackLegacy) {
        const created = await shell.api.createBot({
          name: proposal.name,
          role: proposal.role?.trim() || proposal.name,
          icon: 'spark',
          color: 'indigo',
          avatar_ref: proposal.avatar_ref ?? null,
          default_harness_id: engine,
          default_model: proposal.default_model ?? null,
          default_effort: proposal.default_effort ?? 'medium',
          default_fast: proposal.default_fast ?? false,
          default_permission_mode: perm,
          computer_target: 'local',
          who_can_ask: 'owner_only',
          allowed_skills: [],
          enabled: true,
          muted: false,
          paused: false,
          project_ids: proposal.project_ids ?? [],
          tools_config: {
            web: rawTools.web,
            browser: rawTools.browser,
            terminal: rawTools.terminal,
            computer_use: false,
          },
          initial_soul: (() => {
            const trimmedSoul = proposal.initial_soul?.trim() ?? '';
            if (!trimmedSoul) return `# ${proposal.name}\n\n`;
            if (/^#\s+/.test(trimmedSoul)) return `${trimmedSoul}\n`;
            return `# ${proposal.name}\n\n${trimmedSoul}\n`;
          })(),
        });
        const connectorIds = proposal.connector_ids ?? [];
        if (connectorIds.length > 0) {
          await Promise.allSettled(
            connectorIds.map((cid) =>
              shell.api.grantConnectorBotAcl(cid, created.id),
            ),
          );
        }
        await shell.api.resolveBotOffer(sessionId, step.offerId, {
          status: 'created',
          created_bot_id: created.id,
          created_bot_name: created.name,
          created_bot_avatar_ref: created.avatar_ref ?? null,
        });
        finalBotId = created.id;
        finalBotName = created.name;
        finalBotAvatarRef = created.avatar_ref ?? null;
      }

      const resolvedName = finalBotName || proposal.name;
      setOptimistic({
        status: 'created',
        createdBotId: finalBotId,
        createdBotName: resolvedName,
        createdBotAvatarRef: finalBotAvatarRef,
      });
      void queryClient.invalidateQueries({ queryKey: queryKeys.bots() });
      void queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() });
      void queryClient.invalidateQueries({
        queryKey: queryKeys.transcript(sessionId),
      });
      if ((proposal.connector_ids ?? []).length > 0) {
        void queryClient.invalidateQueries({ queryKey: ['connectors'] });
      }
      toast(`${pick(BOT_OFFER_COPY.createdToastPrefix)} ${resolvedName}`);
    } catch (error: unknown) {
      setOptimistic(null);
      toast.error(describeError(error).text);
    } finally {
      setBusy(false);
    }
  };

  const handleTransition = async (nextStatus: 'dismissed' | 'pending') => {
    if (!shell || busy) return;
    setBusy(true);
    setOptimistic({
      status: nextStatus,
      createdBotId: null,
      createdBotName: null,
      createdBotAvatarRef: null,
    });
    try {
      await shell.api.resolveBotOffer(sessionId, step.offerId, {
        status: nextStatus,
      });
      void queryClient.invalidateQueries({
        queryKey: queryKeys.transcript(sessionId),
      });
    } catch (error: unknown) {
      setOptimistic(null);
      toast.error(describeError(error).text);
    } finally {
      setBusy(false);
    }
  };

  if (status === 'created') {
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

  if (status === 'dismissed') {
    const avatarSrc = resolveBotAvatarWithFallback(
      proposal.avatar_ref,
      proposal.name,
    );
    return (
      <div
        data-testid="bot-create-offer-card"
        data-offer-id={step.offerId}
        data-offer-state="dismissed"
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
              {pick(BOT_OFFER_COPY.dismissed)} · {proposal.name}
            </span>
          </div>
          <button
            type="button"
            disabled={busy}
            data-testid="bot-offer-undo"
            onClick={() => {
              void handleTransition('pending');
            }}
            className="inline-flex h-7 shrink-0 items-center rounded-[7px] px-2.5 text-[12.5px] font-medium text-muted-foreground transition-[background-color,color,transform] duration-[110ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring active:scale-[0.97] disabled:opacity-50 pointer-hover:bg-accent pointer-hover:text-foreground"
          >
            {pick(BOT_OFFER_COPY.undo)}
          </button>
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

            <span className="inline-flex h-6 items-center gap-1.5 rounded-[6px] border border-border bg-popover px-2 text-[11.5px] font-medium whitespace-nowrap text-foreground tabular-nums">
              <Wrench
                aria-hidden="true"
                className="size-3 shrink-0 text-muted-foreground"
              />
              <span>
                {pick(BOT_OFFER_COPY.tools)} · {toolCount}/3
              </span>
            </span>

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
              void handleTransition('dismissed');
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
