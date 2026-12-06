import {
  ArrowUpRight,
  Bot,
  Check,
  CircleAlert,
  CircleSlash,
  CornerDownRight,
  FileDiff,
  GitBranch,
  X,
} from 'lucide-react';
import { memo, type ReactNode } from 'react';
import { Link } from 'react-router';

import {
  cardStatus,
  DENIED_TEXT,
  heldText,
  roundStatus,
  withApprovals,
} from '../../model/delegation';
import type { DelegationStep } from '../../model/steps';
import {
  isWaitingApproval,
  useApprovalById,
} from '../../model/use-approval-by-id';

import { BotAvatar } from '@/components/bot-avatar';
import { Breathing, StatusDot } from '@/components/status';
import { routeHref } from '@/config/paths';
import { ApprovalCallCard } from '@/features/approvals';
import { useBots, useSession } from '@/features/connection';
import {
  CHILD_STATUS_TEXT,
  taskSummary,
  type ChildStatus,
} from '@/lib/delegation';
import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { cn } from '@/utils/cn';

export function StatusMark({ status }: { status: ChildStatus }) {
  switch (status) {
    case 'running':
      return (
        <span
          data-status="running"
          className="inline-flex shrink-0 items-center gap-1.5 text-2xs text-muted-foreground"
        >
          <Breathing />
          运行中
        </span>
      );
    case 'queued':
      return (
        <span
          data-status="queued"
          className="inline-flex shrink-0 items-center gap-1.5 text-2xs text-muted-foreground"
        >
          <span
            aria-hidden
            className="inline-block size-1.5 rounded-full bg-muted-foreground/60"
          />
          排队中
        </span>
      );
    case 'waiting_for_user':
      return (
        <span
          data-status="waiting_for_user"
          className="inline-flex shrink-0 items-center gap-1.5 text-2xs font-medium text-[var(--warning)]"
        >
          <StatusDot status="needs_you" />
          待你处理
        </span>
      );
    case 'completed':
      return (
        <span
          data-status="completed"
          className="inline-flex shrink-0 items-center gap-1 text-2xs text-muted-foreground"
        >
          <Check aria-hidden className="size-3 text-muted-foreground/70" />
          已完成
        </span>
      );
    case 'failed':
      return (
        <span
          data-status="failed"
          className="inline-flex shrink-0 items-center gap-1 text-2xs text-[var(--destructive)]"
        >
          <X aria-hidden className="size-3 text-[var(--destructive)]" />
          失败
        </span>
      );
    case 'cancelled':
      return (
        <span
          data-status="cancelled"
          className="inline-flex shrink-0 items-center gap-1 text-2xs text-muted-foreground"
        >
          <CircleSlash aria-hidden className="size-3 text-muted-foreground" />
          已取消
        </span>
      );
    case 'interrupted':
      return (
        <span
          data-status="interrupted"
          className="inline-flex shrink-0 items-center gap-1 text-2xs text-[var(--warning)]"
        >
          <CircleAlert aria-hidden className="size-3" />
          {CHILD_STATUS_TEXT[status]}
        </span>
      );
    default:
      return (
        <span className="shrink-0 text-2xs text-muted-foreground">
          {CHILD_STATUS_TEXT[status]}
        </span>
      );
  }
}

/**
 * 扁平二层派发卡外框：
 * - 无额外按钮时直接用 `<Link>` 包裹；
 * - 存在并列操作按钮（如「看 Diff」）时采用 `relative` 容器 + 内部 `<Link>` stretched-link（`after:absolute after:inset-0`）+ 兄弟 `<button className="relative z-10">`，
 *   保持第 1 行全宽对齐与零嵌套按钮（保证 axe-core 0 违规）。
 */
function CardShell({
  to,
  label,
  useNaturalLinkName = false,
  hasSiblingAction = false,
  className,
  children,
}: {
  to: string | null;
  label: string;
  useNaturalLinkName?: boolean;
  hasSiblingAction?: boolean;
  className?: string;
  children: ReactNode;
}) {
  const shape = cn(
    'max-w-[min(88%,620px)] rounded-[8px] border border-border bg-card px-3 py-2',
    className,
  );
  const linkAriaLabel = useNaturalLinkName ? undefined : `${label}，打开看过程`;
  if (!to || hasSiblingAction) {
    return (
      <section
        aria-label={label}
        data-testid="delegation-card"
        className={cn(
          'group/card relative block',
          hasSiblingAction &&
            'transition-colors duration-[120ms] hover:border-ring/40 hover:bg-accent/40',
          shape,
        )}
      >
        {children}
      </section>
    );
  }
  return (
    <Link
      to={to}
      aria-label={linkAriaLabel}
      data-testid="delegation-card"
      className={cn(
        'group/card block transition-colors duration-[120ms] outline-none hover:border-ring/40 hover:bg-accent/40 focus-visible:outline-2 focus-visible:outline-ring',
        shape,
      )}
    >
      {children}
    </Link>
  );
}

/**
 * Coordinator vs Executor 扁平二层派发卡（C19）：
 * - 严格扁平二层零套娃（子派发仅在末尾以低对比纯文本 `· 含 N 项子执行` 轻示）；
 * - 第 1 行：`xs (18px)` 执行器头像 + `@executor` + `· from @coordinator` + 精确五态签；
 * - 第 2 行：单行任务摘要 + `worktree_branch` 胶囊 + 直达动作（`查看会话 ↗` / `去审批 ↗` / 并列「看 Diff」）。
 */
export const DelegationCard = memo(function DelegationCard({
  step: recorded,
}: {
  step: DelegationStep;
}) {
  const waitingIds = recorded.rounds
    .map((r) => (isWaitingApproval(r.approval) ? r.approval?.id : undefined))
    .filter((id): id is string => id !== undefined);
  const approvalById = useApprovalById(waitingIds);
  const step = waitingIds.length
    ? withApprovals(recorded, approvalById)
    : recorded;
  const firstRound = step.rounds[0];
  if (!firstRound) return null;
  const held = firstRound.approval;
  if (held && (held.state === 'waiting' || held.state === 'uncertain'))
    return (
      <ApprovalCallCard
        approvalId={held.id}
        tool="delegate"
        args={firstRound.args}
      />
    );
  return <Card step={step} />;
});

const Card = memo(function Card({ step }: { step: DelegationStep }) {
  const { data: session } = useSession(step.childSessionId);
  const { bots } = useBots({ include_paused: true });
  const executorKey = step.assignedBotHandle || step.agent;
  const bot = executorKey
    ? bots.find(
        (item) => item.id === executorKey || item.handle === executorKey,
      )
    : undefined;
  const first = step.rounds[0];
  if (!first) return null;
  const denied = first.approval?.state === 'denied';
  const refused = Boolean(step.error && first.approval);
  const status =
    step.statusOverride ?? (refused ? 'failed' : cardStatus(step, session));
  const rawExecutorHandle =
    step.assignedBotHandle || bot?.handle || step.agent || 'agent';
  const executorDisplay = rawExecutorHandle.startsWith('@')
    ? rawExecutorHandle
    : `@${rawExecutorHandle}`;
  const originHandle = step.originBotHandle
    ? step.originBotHandle.startsWith('@')
      ? step.originBotHandle
      : `@${step.originBotHandle}`
    : null;
  const worktreeBranch = step.worktreeBranch || session?.branch || null;
  const summaryText = taskSummary(first.task);
  const label = `分派给 ${bot ? `@${bot.handle}` : step.agent || 'Agent'}：${summaryText}`;
  const last = step.rounds.filter((round) => !round.error).at(-1) ?? first;
  const isWaitingUser = status === 'waiting_for_user';
  const showDiffAction =
    status === 'completed' &&
    Boolean(step.hasDiffChanges) &&
    Boolean(step.childSessionId);
  const subCount = step.subDelegationCount ?? 0;

  const openDiffPanel = () => {
    getPrefsState().setRightPanelOpen(true);
    getUiState().openPanelTab({ id: 'diff', kind: 'diff' });
  };

  const childHref = step.childSessionId ? routeHref(step.childSessionId) : null;
  const useNaturalLinkName = Boolean(
    step.assignedBotHandle || step.originBotHandle,
  );

  return (
    <CardShell
      to={childHref}
      label={label}
      useNaturalLinkName={useNaturalLinkName}
      hasSiblingAction={showDiffAction}
      className={cn(
        isWaitingUser &&
          'border-[var(--warning-dot)]/45 bg-[var(--warning-surface)]',
        step.error && 'border-destructive/40',
      )}
    >
      {/* 第 1 行：全宽显式归属 + 右缘对齐五态进度 */}
      <div className="flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-1.5">
          {bot ? (
            <BotAvatar
              icon={bot.icon}
              color={bot.color}
              avatar={bot.avatar_ref}
              size="xs"
            />
          ) : (
            <span
              aria-hidden
              className="inline-flex size-[18px] shrink-0 items-center justify-center rounded-full border border-border bg-muted text-muted-foreground"
            >
              <Bot className="size-3" />
            </span>
          )}
          {showDiffAction && childHref ? (
            <Link
              to={childHref}
              aria-label={
                useNaturalLinkName ? undefined : `${label}，打开看过程`
              }
              className="truncate font-mono text-[12px] font-medium text-foreground outline-none after:absolute after:inset-0 after:rounded-[8px] focus-visible:after:ring-2 focus-visible:after:ring-ring"
            >
              {executorDisplay}
            </Link>
          ) : (
            <span className="truncate font-mono text-[12px] font-medium text-foreground">
              {executorDisplay}
            </span>
          )}
          {originHandle && (
            <span className="shrink-0 text-[11px] text-muted-foreground">
              · from {originHandle}
            </span>
          )}
        </div>
        {status && <StatusMark status={status} />}
      </div>

      {/* 第 2 行：单行任务摘要 + 隔离分支胶囊 + 直达动作（窄宽优雅换行零碰撞） */}
      <div className="mt-1.5 flex flex-wrap items-center justify-between gap-x-2 gap-y-1">
        <div className="flex min-w-[min(100%,180px)] flex-1 items-center gap-1.5 overflow-hidden">
          <span
            title={first.task}
            className="min-w-[72px] flex-1 truncate text-[12px] text-muted-foreground"
          >
            {summaryText}
          </span>
          {worktreeBranch && (
            <span
              data-testid="delegation-branch-pill"
              className="inline-flex h-[18px] max-w-[160px] min-w-0 shrink items-center gap-1 rounded-[4px] border border-border/80 bg-muted/60 px-1.5 font-mono text-[11px] text-muted-foreground"
            >
              <GitBranch aria-hidden className="size-3 shrink-0" />
              <span className="truncate">{worktreeBranch}</span>
            </span>
          )}
          {subCount > 0 && (
            <span
              data-testid="delegation-sub-count"
              className="shrink-0 text-[11px] text-muted-foreground"
            >
              · 含 {subCount} 项子执行
            </span>
          )}
        </div>

        {(step.childSessionId || showDiffAction) && (
          <div className="ml-auto flex shrink-0 items-center gap-2">
            {step.childSessionId && (
              <span
                className={cn(
                  'inline-flex shrink-0 items-center gap-0.5 text-[11px] font-medium',
                  isWaitingUser
                    ? 'text-[var(--warning)]'
                    : 'text-muted-foreground group-hover/card:text-foreground',
                )}
              >
                <span>{isWaitingUser ? '去审批' : '查看会话'}</span>
                <ArrowUpRight aria-hidden className="size-3 shrink-0" />
              </span>
            )}
            {showDiffAction && (
              <button
                type="button"
                data-testid="delegation-view-diff-btn"
                onClick={openDiffPanel}
                className="relative z-10 inline-flex h-6 items-center gap-1 rounded-[5px] border border-border bg-secondary px-2 text-[11px] font-medium text-secondary-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
              >
                <FileDiff aria-hidden className="size-3" />
                <span>看 Diff</span>
              </button>
            )}
          </div>
        )}
      </div>

      {status === 'queued' && last.queuedBehind !== null && (
        <p className="mt-1 text-2xs text-muted-foreground">
          同时能做的任务数满了，提交时前面有 {last.queuedBehind} 个任务
        </p>
      )}
      {step.rounds.length > 1 && (
        <ol className="mt-1.5 flex flex-col gap-0.5 border-t border-border pt-1.5 pl-4">
          {step.rounds.slice(1).map((round) => {
            const rStatus = roundStatus(round);
            const held = heldText(round);
            return (
              <li key={round.callId} className="text-2xs text-muted-foreground">
                <div className="flex min-w-0 items-center gap-1.5">
                  <CornerDownRight aria-hidden className="size-3 shrink-0" />
                  <span className="shrink-0">追加指令</span>
                  <span className="min-w-0 flex-1 truncate text-foreground">
                    {taskSummary(round.task)}
                  </span>
                  {held && (
                    <span
                      className={cn(
                        'shrink-0',
                        held !== DENIED_TEXT && 'text-[var(--warning)]',
                      )}
                    >
                      {held}
                    </span>
                  )}
                  {!held && rStatus && (
                    <span
                      className={cn(
                        'shrink-0',
                        rStatus === 'failed' && 'text-[var(--destructive)]',
                      )}
                    >
                      {CHILD_STATUS_TEXT[rStatus]}
                    </span>
                  )}
                </div>
                {round.error && (
                  <p className="pl-4.5 break-words text-[var(--destructive)]">
                    {round.approval ? '批准后服务未执行' : '分派失败'}：
                    {round.error}
                  </p>
                )}
              </li>
            );
          })}
        </ol>
      )}
      {denied && (
        <p className="mt-1 text-xs text-muted-foreground">{DENIED_TEXT}</p>
      )}
      {step.error && (
        <p className="mt-1 text-xs break-words text-[var(--destructive)]">
          {refused ? '批准后服务未执行' : '分派失败'}：{step.error}
        </p>
      )}
    </CardShell>
  );
});
