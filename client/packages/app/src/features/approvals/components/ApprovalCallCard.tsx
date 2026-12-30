import {
  ChevronRight,
  ShieldCheck,
  ShieldQuestion,
  ShieldX,
} from 'lucide-react';
import { useId, useState } from 'react';
import { Link } from 'react-router';

import { actionView, BASH_DEFAULT_TIMEOUT, headline } from '../model/action';
import {
  extractMemoryCandidateFromInbox,
  isMemoryCandidateInboxItem,
} from '../model/memory-candidate';
import {
  extractSoulEditProposalFromInbox,
  isSoulEditInboxItem,
} from '../model/soul-edit';
import {
  approvalArgumentsOf,
  approvalStatusOf,
  approvalToolOf,
} from '../model/status';
import { ALREADY_ANSWERED_KEY } from '../model/use-answer';
import { findApproval, useWatchApprovals } from '../model/use-approvals';

import { ActionDetail } from './ActionDetail';
import { AnswerButtons } from './AnswerButtons';
import { LiveDecisionCard } from './decision';
import { MemoryCandidateCard } from './MemoryCandidateCard';
import { ResultBlock } from './ResultBlock';
import { SoulEditProposalCard } from './SoulEditProposalCard';
import { StatusBadge } from './StatusBadge';

import { CollapsibleRegion } from '@/components/motion';
import { paths } from '@/config/paths';
import { useI18n } from '@/hooks/use-i18n';
import { useNow } from '@/hooks/use-now';
import type { InboxItem } from '@/lib/api';
import { cn } from '@/utils/cn';
import { channelName, timeOfDay } from '@/utils/format';

function formatPausedElapsed(
  createdAt: string | undefined,
  nowMs: number,
): string | null {
  if (!createdAt) return null;
  const parsed = Date.parse(createdAt);
  if (!Number.isFinite(parsed)) return null;
  const diffMs = Math.max(0, nowMs - parsed);
  if (diffMs < 1000) return '<1s';
  const totalSec = Math.floor(diffMs / 1000);
  if (totalSec < 60) return `${totalSec}s`;
  const mins = Math.floor(totalSec / 60);
  const secs = totalSec % 60;
  if (mins < 60) {
    return `${mins}m ${String(secs).padStart(2, '0')}s`;
  }
  const hrs = Math.floor(mins / 60);
  const remMins = mins % 60;
  return `${hrs}h ${String(remMins).padStart(2, '0')}m`;
}

export function ApprovalCallCard({
  approvalId,
  tool,
  args,
  workItemTitle,
  highlighted = false,
  shortcutsAllowed,
  variant = 'card',
  botName,
  permissionPolicyLabel,
  queuePosition,
}: {
  approvalId: string;
  tool: string;
  args: string;
  workItemTitle?: string | null;
  highlighted?: boolean;
  /**
   * 由外层 `Transcript` 传入的单卡快捷键归属权（确保同会话多张待决决策卡仅最新可视卡持有 `1–9`）；
   * 独立渲染省略时按 `lists.pending` 状态 Fail-Closed + 同会话最新待决项自仲裁。
   */
  shortcutsAllowed?: boolean;
  /** 渲染形态：`card` 为独立审批卡；`docked` 为无缝嵌于 Composer 顶部的 Docked Rim 安全槽。 */
  variant?: 'card' | 'docked';
  /** 可选当前会话 Bot 纯名称（供 Docked Rim 底栏策略说明展示）。 */
  botName?: string | null;
  /** 可选当前权限策略说明（供 Docked Rim 底栏左侧展示）。 */
  permissionPolicyLabel?: string | null;
  /** 同会话存在多条挂起命令审批时的顺序计数（如 `1 / 2`）。 */
  queuePosition?: { index: number; total: number } | null;
}) {
  const { t, pick } = useI18n();
  const lists = useWatchApprovals();
  const approval = findApproval(lists, approvalId);
  if (!approval) {
    const failed =
      lists.pending.status === 'error' || lists.history.status === 'error';
    const loading =
      !failed &&
      (lists.pending.status === 'loading' ||
        lists.history.status === 'loading');
    const itemLabel = t('approval.itemAria', { id: approvalId });
    return (
      <div
        role="group"
        aria-label={itemLabel}
        className="flex flex-wrap items-center gap-2 py-1 text-xs text-muted-foreground"
      >
        <ShieldQuestion aria-hidden className="size-3.5" />
        <span>{itemLabel}</span>
        {loading && (
          <span>{pick({ zh: '正在读取状态…', en: 'Loading status…' })}</span>
        )}
        {failed && (
          <>
            <span>
              {pick({
                zh: '没读到这条审批的状态',
                en: 'Could not load approval status',
              })}
            </span>
            <button
              type="button"
              onClick={lists.reload}
              className="underline underline-offset-2 hover:text-foreground"
            >
              {t('approval.retry')}
            </button>
          </>
        )}
        {!loading && !failed && (
          <>
            <span>{pick({ zh: '已经处理过了', en: 'Already handled' })}</span>
            <Link
              to={paths.missionControl.getHref()}
              className="underline underline-offset-2 hover:text-foreground"
            >
              {pick({ zh: '去待办查看', en: 'View in Inbox' })}
            </Link>
          </>
        )}
      </div>
    );
  }
  // 安全互斥 Fail-Closed：待处理审批列表未就绪前默认禁用 `1–9`，
  // 同会话存在任一高危命令授权（.security-surface）时同步隐藏键帽并禁键。
  const pendingListReady = lists.pending.status === 'ready';
  const hasPendingSecuritySurfaceInSession = lists.pending.items.some(
    (item) =>
      item.state === 'pending' &&
      item.session_id === approval.session_id &&
      item.kind === 'cmd',
  );
  // 独立渲染（未由 Transcript 显式裁决归属）时，仅允许同会话最新一条 pending choice 持有 1–9 键帽
  let standaloneLatestChoiceAllowed = true;
  if (
    shortcutsAllowed === undefined &&
    pendingListReady &&
    approval.kind === 'choice' &&
    approval.state === 'pending'
  ) {
    const sameSessionChoices = lists.pending.items.filter(
      (item) =>
        item.state === 'pending' &&
        item.kind === 'choice' &&
        item.session_id === approval.session_id,
    );
    if (sameSessionChoices.length > 1) {
      const latestChoice = sameSessionChoices.reduce((latest, cur) => {
        const latestMs = Date.parse(latest.created_at);
        const curMs = Date.parse(cur.created_at);
        if (Number.isFinite(curMs) && Number.isFinite(latestMs)) {
          return curMs >= latestMs ? cur : latest;
        }
        return cur;
      });
      standaloneLatestChoiceAllowed = latestChoice.id === approval.id;
    }
  }
  const shortcutsEnabled =
    pendingListReady &&
    !hasPendingSecuritySurfaceInSession &&
    (shortcutsAllowed ?? standaloneLatestChoiceAllowed);
  return (
    <Card
      key={approval.id}
      approval={approval}
      tool={tool}
      args={args}
      shortcutsEnabled={shortcutsEnabled}
      workItemTitle={workItemTitle}
      highlighted={highlighted}
      variant={variant}
      botName={botName}
      permissionPolicyLabel={permissionPolicyLabel}
      queuePosition={queuePosition}
    />
  );
}

function decidedViaLabel(approval: InboxItem): string | null {
  const res = approval.resolution as { decided_via?: unknown } | null;
  if (!res || typeof res.decided_via !== 'string' || !res.decided_via) {
    return null;
  }
  return res.decided_via;
}

function Card({
  approval,
  tool,
  args,
  shortcutsEnabled,
  workItemTitle,
  highlighted,
  variant,
  botName,
  permissionPolicyLabel,
  queuePosition,
}: {
  approval: InboxItem;
  tool: string;
  args: string;
  shortcutsEnabled: boolean;
  workItemTitle?: string | null;
  highlighted: boolean;
  variant: 'card' | 'docked';
  botName?: string | null;
  permissionPolicyLabel?: string | null;
  queuePosition?: { index: number; total: number } | null;
}) {
  const { locale, t, pick } = useI18n();
  const [open, setOpen] = useState(false);
  const [resolvedElsewhere, setResolvedElsewhere] = useState(false);
  const id = useId();
  const view = actionView(
    approvalToolOf(approval) || tool,
    approvalArgumentsOf(approval) || args,
    locale,
  );
  const status = approvalStatusOf(approval);
  const titleText = headline(view, locale);
  const isPendingCmd =
    status === 'pending' &&
    !resolvedElsewhere &&
    approval.kind !== 'choice' &&
    !isSoulEditInboxItem(approval) &&
    !isMemoryCandidateInboxItem(approval);
  const nowMs = useNow(isPendingCmd, 1000);

  if (isSoulEditInboxItem(approval)) {
    return (
      <SoulEditProposalCard
        proposal={extractSoulEditProposalFromInbox(approval)}
        sessionId={approval.session_id}
      />
    );
  }

  if (isMemoryCandidateInboxItem(approval)) {
    return (
      <MemoryCandidateCard
        candidate={extractMemoryCandidateFromInbox(approval)}
      />
    );
  }

  // 所有决策类（kind === 'choice'，含显式关联与自动建单的工作项）统一渲染方案 A 原位决策卡；
  // 显式绑定 `key={approval.id}` 彻底隔离跨决策项的草稿、错误态与幂等键。
  if (approval.kind === 'choice') {
    return (
      <LiveDecisionCard
        key={approval.id}
        approval={approval}
        fallbackTitle={titleText}
        shortcutsEnabled={shortcutsEnabled}
        workItemTitle={workItemTitle}
        highlighted={highlighted}
      />
    );
  }

  if (status === 'pending' && !resolvedElsewhere) {
    const bashTimeout =
      view.kind === 'bash' ? (view.timeout ?? BASH_DEFAULT_TIMEOUT) : null;
    const pausedElapsed = formatPausedElapsed(approval.created_at, nowMs);
    const cleanBotName = botName?.trim().replace(/^[@＠]+/, '') || null;
    const policyHintParts: string[] = [];
    if (cleanBotName) policyHintParts.push(cleanBotName);
    if (permissionPolicyLabel) policyHintParts.push(permissionPolicyLabel);
    const dockedHint =
      policyHintParts.length > 0 ? policyHintParts.join(' · ') : undefined;
    const isDocked = variant === 'docked';
    const pausedStatusBadge = pausedElapsed
      ? pick({
          zh: `等待你批准命令 · 已挂起 ${pausedElapsed}`,
          en: `Waiting for approval · paused ${pausedElapsed}`,
        })
      : pick({
          zh: '等待你批准命令',
          en: 'Waiting for approval',
        });

    return (
      <section
        aria-label={t('approval.pendingAria', { id: approval.id })}
        data-testid="approval-call-card"
        data-approval-variant={variant}
        data-security-surface="true"
        className={cn(
          'security-surface flex flex-col bg-[var(--sec-surface)] text-[var(--sec-fg)]',
          isDocked
            ? 'gap-2.5 rounded-t-xl border-b border-border px-3.5 py-2.5'
            : 'my-1 gap-3 rounded-lg border border-[var(--sec-border)] px-4 py-3.5 shadow-[var(--sec-shadow)]',
        )}
      >
        <div className="flex flex-wrap items-start justify-between gap-x-2.5 gap-y-1">
          <div className="flex min-w-[min(100%,148px)] flex-1 items-start gap-2">
            <span
              aria-hidden
              title={pick({
                zh: '等待你的确认',
                en: 'Waiting for your confirmation',
              })}
              className="inline-flex h-5 w-3.5 shrink-0 items-center justify-center"
            >
              <span className="size-[7px] rounded-full bg-[var(--sec-dot-amber)]" />
            </span>
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
                <span className="text-sm leading-5 font-semibold tracking-[-0.01em] [overflow-wrap:anywhere] break-words text-[var(--sec-fg)]">
                  {titleText}
                </span>
                <span
                  data-testid="approval-paused-status"
                  className="text-xs font-medium text-warning tabular-nums"
                >
                  {pausedStatusBadge}
                </span>
                {queuePosition && queuePosition.total > 1 ? (
                  <span className="font-mono text-2xs font-normal text-[var(--sec-muted)] tabular-nums">
                    {queuePosition.index} / {queuePosition.total}
                  </span>
                ) : null}
              </div>
              {!isDocked &&
                approval.title &&
                approval.title !== titleText &&
                view.kind !== 'bash' && (
                  <div className="mt-0.5 text-xs leading-5 [overflow-wrap:anywhere] break-words text-[var(--sec-muted)]">
                    {approval.title}
                  </div>
                )}
            </div>
          </div>
          {bashTimeout !== null && (
            <div
              data-testid="approval-timeout-cap"
              className="ml-auto flex shrink-0 items-center gap-1.5 pt-0.5 text-xs text-[var(--sec-muted)] tabular-nums"
            >
              <span>
                {pick({
                  zh: `批准后执行超时上限 ${bashTimeout}s`,
                  en: `Execution timeout cap ${bashTimeout}s after approval`,
                })}
              </span>
            </div>
          )}
        </div>

        <ActionDetail view={view} hideBashTimeout />

        <AnswerButtons
          id={approval.id}
          kind={approval.kind}
          expectedRevision={approval.revision}
          expectedArgsHash={approval.args_hash}
          hint={dockedHint}
          onAlreadyResolved={() => {
            setResolvedElsewhere(true);
          }}
        />
      </section>
    );
  }

  const rawVia = decidedViaLabel(approval);
  const via = rawVia ? channelName(rawVia, locale) : null;
  const resolvedTime = approval.resolved_at
    ? timeOfDay(approval.resolved_at, locale)
    : null;
  const resolvedStatus =
    status === 'pending' && resolvedElsewhere ? 'resolved' : status;
  const commandChip =
    view.kind === 'bash' && view.command ? view.command.split('\n')[0] : null;

  return (
    <section
      aria-label={t('approval.itemAria', { id: approval.id })}
      data-testid="approval-resolved-inline"
      className="ello-enter-morph @container flex flex-col gap-1 py-0.5"
    >
      <button
        type="button"
        aria-expanded={open}
        aria-controls={id}
        onClick={() => {
          setOpen(!open);
        }}
        className="ello-press-subtle flex min-h-7 w-full min-w-0 items-center gap-1.5 rounded-[6px] px-1.5 py-0.5 text-left text-xs text-muted-foreground outline-none hover:bg-foreground/[0.032] focus-visible:outline-2 focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden
          className={cn(
            'size-2.5 shrink-0 text-muted-foreground transition-transform duration-[150ms] ease-[var(--ease-out)]',
            open && 'rotate-90',
          )}
        />
        {resolvedStatus === 'rejected' ? (
          <ShieldX
            aria-hidden
            className="size-3.5 shrink-0 text-[var(--destructive)]"
          />
        ) : resolvedStatus === 'resolved' ? (
          <ShieldCheck
            aria-hidden
            className="size-3.5 shrink-0 text-muted-foreground"
          />
        ) : (
          <ShieldQuestion
            aria-hidden
            className="size-3.5 shrink-0 text-muted-foreground"
          />
        )}
        <span className="min-w-0 shrink truncate font-medium text-foreground">
          {titleText}
        </span>
        {commandChip && (
          <span className="hidden max-w-[200px] truncate rounded-[5px] bg-foreground/[0.04] px-1.5 py-0.5 font-mono text-[11px] text-foreground @[460px]:inline-block">
            {commandChip}
          </span>
        )}
        <span className="ml-auto flex shrink-0 items-center gap-2 font-mono text-[11px] text-muted-foreground tabular-nums">
          {resolvedElsewhere && (
            <span
              data-testid="approval-resolved-elsewhere"
              className="font-sans text-2xs whitespace-nowrap text-muted-foreground"
            >
              {t(ALREADY_ANSWERED_KEY)}
            </span>
          )}
          {via && <span className="hidden @[420px]:inline">{via}</span>}
          {resolvedTime && (
            <span className="whitespace-nowrap">{resolvedTime}</span>
          )}
          <span className="font-sans">
            <StatusBadge status={resolvedStatus} />
          </span>
        </span>
      </button>
      <CollapsibleRegion id={id} open={open} slot="approval-resolved-details">
        <div className="ml-6 flex flex-col gap-2.5 rounded-[7px] bg-foreground/[0.032] px-3 py-2 dark:bg-foreground/[0.04]">
          <ActionDetail view={view} />
          <ResultBlock approval={approval} />
        </div>
      </CollapsibleRegion>
    </section>
  );
}
