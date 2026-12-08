import {
  ArrowUpRight,
  Bot,
  Check,
  ChevronRight,
  CircleAlert,
  CircleSlash,
  Copy,
  CornerDownRight,
  FileDiff,
  GitBranch,
  X,
} from 'lucide-react';
import { memo, useId, useState } from 'react';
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

/** 兼容 DelegationReceipt 复用的精简状态签。 */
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
            className="inline-block size-[7px] rounded-full border-[1.5px] border-muted-foreground/75"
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
          className="inline-flex shrink-0 items-center gap-1 text-2xs font-medium text-[var(--destructive)]"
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

/** 12×12px 五态符号槽（遵守 C03 xs 禁叠加规则，零橙底/零粉红底）。 */
function StatusGlyph({ status }: { status: ChildStatus | null }) {
  switch (status) {
    case 'running':
      return (
        <span
          aria-hidden
          title="运行中"
          className="inline-flex size-3 shrink-0 items-center justify-center"
        >
          <Breathing />
        </span>
      );
    case 'queued':
      return (
        <span
          aria-hidden
          title="排队中"
          className="inline-flex size-3 shrink-0 items-center justify-center"
        >
          <span className="size-[7px] rounded-full border-[1.5px] border-muted-foreground/75" />
        </span>
      );
    case 'waiting_for_user':
      return (
        <span
          aria-hidden
          title="待你处理"
          className="inline-flex size-3 shrink-0 items-center justify-center"
        >
          <span className="size-1.5 rounded-full bg-[var(--warning-dot)]" />
        </span>
      );
    case 'completed':
      return (
        <span
          aria-hidden
          title="已完成"
          className="inline-flex size-3 shrink-0 items-center justify-center text-muted-foreground/75"
        >
          <Check className="size-3" strokeWidth={2.4} />
        </span>
      );
    case 'failed':
      return (
        <span
          aria-hidden
          title="失败"
          className="inline-flex size-3 shrink-0 items-center justify-center text-[var(--destructive)]"
        >
          <X className="size-3" strokeWidth={2.4} />
        </span>
      );
    case 'cancelled':
      return (
        <span
          aria-hidden
          title="已取消"
          className="inline-flex size-3 shrink-0 items-center justify-center text-muted-foreground"
        >
          <CircleSlash className="size-3" />
        </span>
      );
    case 'interrupted':
      return (
        <span
          aria-hidden
          title="已中断"
          className="inline-flex size-3 shrink-0 items-center justify-center text-[var(--warning)]"
        >
          <CircleAlert className="size-3" />
        </span>
      );
    default:
      return (
        <span
          aria-hidden
          className="inline-flex size-3 shrink-0 items-center justify-center"
        >
          <span className="size-1.5 rounded-full bg-muted-foreground/50" />
        </span>
      );
  }
}

function stateLabelOf(status: ChildStatus | null): string {
  switch (status) {
    case 'running':
      return '运行中';
    case 'queued':
      return '排队中';
    case 'waiting_for_user':
      return '待你处理';
    case 'completed':
      return '已完成';
    case 'failed':
      return '失败';
    case 'cancelled':
      return '已取消';
    default:
      return status ? CHILD_STATUS_TEXT[status] : '';
  }
}

/**
 * C19 方案 A：无框流式派发事件行（`DelegationStreamRow`）。
 * - 零外框、零橙黄/粉红铺底、静息低噪、点击渐进披露静默抽屉；
 * - 兄弟动作钮与整行折叠触发器严格分离，杜绝 `<Link>` 嵌套 `<button>`（`axe-core` 0 违规）。
 */
export const DelegationStreamRow = memo(function DelegationStreamRow({
  step: recorded,
  defaultExpanded = false,
}: {
  step: DelegationStep;
  defaultExpanded?: boolean;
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
  return <StreamRowInner step={step} defaultExpanded={defaultExpanded} />;
});

/** 兼容原导入名 `DelegationCard`，内部直接渲染无框流式事件行 `DelegationStreamRow`。 */
export const DelegationCard = DelegationStreamRow;

const StreamRowInner = memo(function StreamRowInner({
  step,
  defaultExpanded,
}: {
  step: DelegationStep;
  defaultExpanded: boolean;
}) {
  const [expanded, setExpanded] = useState(defaultExpanded);
  const [copiedBranch, setCopiedBranch] = useState(false);
  const drawerId = useId();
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
    step.statusOverride ?? (step.error ? 'failed' : cardStatus(step, session));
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
  const last = step.rounds.filter((round) => !round.error).at(-1) ?? first;
  const isWaitingUser = status === 'waiting_for_user';
  const isFailed = status === 'failed';
  const isCancelled = status === 'cancelled';
  const showDiffAction =
    status === 'completed' &&
    Boolean(step.hasDiffChanges) &&
    Boolean(step.childSessionId);
  const subCount = step.subDelegationCount ?? 0;
  const childHref = step.childSessionId ? routeHref(step.childSessionId) : null;
  const stateLabel = stateLabelOf(status);

  const openDiffPanel = () => {
    getPrefsState().setRightPanelOpen(true);
    getUiState().openPanelTab({ id: 'diff', kind: 'diff' });
  };

  const handleCopyBranch = () => {
    if (!worktreeBranch) return;
    void navigator.clipboard.writeText(worktreeBranch).catch(() => undefined);
    setCopiedBranch(true);
    window.setTimeout(() => {
      setCopiedBranch(false);
    }, 1500);
  };

  const toggleExpanded = () => {
    setExpanded((prev) => !prev);
  };

  return (
    <div
      data-testid="delegation-stream-row"
      className="@container flex flex-col"
    >
      <div
        className={cn(
          'group/del flex min-h-[30px] items-center gap-2 rounded-[7px] px-2 py-1 transition-colors duration-[120ms] hover:bg-foreground/[0.032]',
          expanded && 'bg-foreground/[0.032]',
          isCancelled && 'opacity-72',
        )}
      >
        {/* 主点击区：头像 + 五态符号槽 + @executor + 单行摘要 + 无框分支文本 */}
        <button
          type="button"
          data-testid="delegation-row-toggle"
          aria-expanded={expanded}
          aria-controls={drawerId}
          onClick={toggleExpanded}
          className="flex min-w-0 flex-1 items-center gap-2 rounded-[5px] text-left outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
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
              className="inline-flex size-[18px] shrink-0 items-center justify-center rounded-[5px] bg-muted text-muted-foreground ring-1 ring-foreground/[0.08] ring-inset dark:ring-foreground/[0.12]"
            >
              <Bot className="size-3" />
            </span>
          )}

          <StatusGlyph status={status} />

          <span className="flex min-w-0 flex-1 items-baseline gap-1.5 overflow-hidden whitespace-nowrap">
            <span className="shrink-0 font-mono text-[12px] font-medium text-foreground">
              {executorDisplay}
            </span>
            <span
              title={first.task}
              className={cn(
                'min-w-0 flex-1 truncate text-[12.5px]',
                isFailed
                  ? 'text-[var(--destructive)]'
                  : isCancelled
                    ? 'text-foreground'
                    : 'text-muted-foreground',
              )}
            >
              {summaryText}
            </span>
            {worktreeBranch && (
              <span
                data-testid="delegation-branch-inline"
                title={worktreeBranch}
                className="hidden max-w-[155px] shrink-0 items-center gap-1 font-mono text-[11px] text-muted-foreground @[500px]:inline-flex"
              >
                <GitBranch aria-hidden className="size-2.5 shrink-0" />
                <span className="truncate">{worktreeBranch}</span>
              </span>
            )}
          </span>
        </button>

        {/* 右侧态文案 + 兄弟直达动作 + 折叠箭头（零嵌套按钮/链接） */}
        <div className="flex shrink-0 items-center gap-1.5">
          {stateLabel && (
            <span
              data-status={status ?? undefined}
              className={cn(
                'text-[11.5px] whitespace-nowrap',
                isWaitingUser
                  ? 'font-medium text-[var(--warning)]'
                  : isFailed
                    ? 'font-medium text-[var(--destructive)]'
                    : isCancelled
                      ? 'text-foreground'
                      : 'text-muted-foreground',
              )}
            >
              {stateLabel}
            </span>
          )}

          {isWaitingUser && childHref && (
            <Link
              to={childHref}
              data-testid="delegation-approve-link"
              className="inline-flex h-[22px] items-center gap-1 rounded-[5px] border border-border bg-background px-2 text-[11px] font-medium whitespace-nowrap text-foreground transition-colors duration-[120ms] hover:bg-secondary focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.97]"
            >
              <span>去审批</span>
              <ArrowUpRight aria-hidden className="size-3 shrink-0" />
            </Link>
          )}

          {showDiffAction && (
            <button
              type="button"
              data-testid="delegation-view-diff-btn"
              onClick={openDiffPanel}
              className="inline-flex h-[22px] items-center gap-1 rounded-[5px] border border-border bg-background px-2 text-[11px] font-medium whitespace-nowrap text-foreground transition-colors duration-[120ms] hover:bg-secondary focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.97]"
            >
              <FileDiff aria-hidden className="size-3 shrink-0" />
              <span>看 Diff</span>
            </button>
          )}

          {!isWaitingUser && !showDiffAction && childHref && (
            <Link
              to={childHref}
              data-testid="delegation-session-link"
              className={cn(
                'h-[22px] items-center gap-0.5 rounded-[5px] px-1.5 text-[11px] font-medium whitespace-nowrap text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:inline-flex focus-visible:outline-2 focus-visible:outline-ring',
                expanded
                  ? 'inline-flex'
                  : 'hidden group-focus-within/del:inline-flex group-hover/del:inline-flex [@media(pointer:coarse)]:inline-flex',
              )}
            >
              <span>查看会话</span>
              <ArrowUpRight aria-hidden className="size-3 shrink-0" />
            </Link>
          )}

          <button
            type="button"
            aria-label={expanded ? '收起派发详情' : '展开派发详情'}
            aria-expanded={expanded}
            aria-controls={drawerId}
            onClick={toggleExpanded}
            className="inline-flex size-5 shrink-0 items-center justify-center rounded-[4px] text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <ChevronRight
              aria-hidden
              className={cn(
                'size-3 transition-transform duration-[140ms]',
                expanded && 'rotate-90',
              )}
            />
          </button>
        </div>
      </div>

      {/* 无框静默详情抽屉（渐进披露） */}
      <div
        id={drawerId}
        hidden={!expanded}
        data-testid="delegation-drawer"
        className="mt-0.5 mb-1.5 ml-8 flex flex-col gap-2 rounded-[8px] bg-foreground/[0.032] px-3 py-2.5 text-[12px] text-muted-foreground dark:bg-foreground/[0.04]"
      >
        {expanded && (
          <>
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-[11.5px]">
              <span>
                来源{' '}
                <strong className="font-mono font-medium text-foreground">
                  {originHandle
                    ? `${originHandle} → ${executorDisplay}`
                    : executorDisplay}
                </strong>
              </span>
              {worktreeBranch && (
                <button
                  type="button"
                  data-testid="delegation-branch-copy"
                  onClick={handleCopyBranch}
                  className="inline-flex max-w-full items-center gap-1 rounded-[5px] border border-border bg-background px-1.5 py-0.5 font-mono text-[11px] text-foreground transition-colors duration-[120ms] hover:border-input focus-visible:outline-2 focus-visible:outline-ring"
                  title={`复制分支名 ${worktreeBranch}`}
                >
                  <GitBranch aria-hidden className="size-3 shrink-0" />
                  <span className="truncate">{worktreeBranch}</span>
                  {copiedBranch ? (
                    <Check aria-hidden className="size-3 shrink-0" />
                  ) : (
                    <Copy
                      aria-hidden
                      className="size-2.5 shrink-0 text-muted-foreground"
                    />
                  )}
                </button>
              )}
            </div>

            <p className="leading-[1.55] [overflow-wrap:anywhere] break-words text-foreground">
              {first.task}
            </p>

            {status === 'queued' && last.queuedBehind !== null && (
              <p className="text-[11.5px] text-muted-foreground">
                同时能做的任务数满了，提交时前面有 {last.queuedBehind} 个任务
              </p>
            )}

            {denied && (
              <p className="text-[11.5px] text-muted-foreground">
                {DENIED_TEXT}
              </p>
            )}

            {step.error && (
              <div
                tabIndex={0}
                data-testid="delegation-drawer-error"
                className="overflow-x-auto rounded-[6px] bg-destructive/[0.06] px-2.5 py-1.5 font-mono text-[11.5px] whitespace-pre text-[var(--destructive)]"
              >
                {refused ? '批准后服务未执行' : '分派失败'}：{step.error}
              </div>
            )}

            {step.rounds.length > 1 && (
              <ol className="flex flex-col gap-1 border-t border-border/70 pt-2 pl-2">
                {step.rounds.slice(1).map((round) => {
                  const rStatus = roundStatus(round);
                  const held = heldText(round);
                  return (
                    <li
                      key={round.callId}
                      className="text-[11.5px] text-muted-foreground"
                    >
                      <div className="flex min-w-0 items-center gap-1.5">
                        <CornerDownRight
                          aria-hidden
                          className="size-3 shrink-0"
                        />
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
                              rStatus === 'failed' &&
                                'text-[var(--destructive)]',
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

            {(subCount > 0 || childHref || showDiffAction) && (
              <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5">
                {subCount > 0 ? (
                  <span
                    data-testid="delegation-sub-count"
                    className="text-[11px] text-muted-foreground"
                  >
                    · 含 {subCount} 项子执行
                  </span>
                ) : (
                  <span />
                )}
                <div className="flex items-center gap-1.5">
                  {childHref && (
                    <Link
                      to={childHref}
                      className="inline-flex h-[22px] items-center gap-1 rounded-[5px] border border-border bg-background px-2 text-[11px] font-medium text-foreground transition-colors duration-[120ms] hover:bg-secondary focus-visible:outline-2 focus-visible:outline-ring"
                    >
                      <span>{isWaitingUser ? '去审批' : '查看会话'}</span>
                      <ArrowUpRight aria-hidden className="size-3 shrink-0" />
                    </Link>
                  )}
                  {showDiffAction && (
                    <button
                      type="button"
                      onClick={openDiffPanel}
                      className="inline-flex h-[22px] items-center gap-1 rounded-[5px] border border-border bg-background px-2 text-[11px] font-medium text-foreground transition-colors duration-[120ms] hover:bg-secondary focus-visible:outline-2 focus-visible:outline-ring"
                    >
                      <FileDiff aria-hidden className="size-3 shrink-0" />
                      <span>看 Diff</span>
                    </button>
                  )}
                </div>
              </div>
            )}
          </>
        )}
      </div>
    </div>
  );
});

/**
 * 并行派发自适应分组容器（`DelegationStreamGroup`）：
 * - 单条（`steps.length === 1`）：零组头、零竖线，直接渲染单条无框 `DelegationStreamRow`；
 * - 多条（`steps.length >= 2`）：极轻可折叠汇总头 + 态统计 + 左侧 `ml-3 pl-3 border-l border-border` 1px 竖线轨。
 */
export const DelegationStreamGroup = memo(function DelegationStreamGroup({
  steps,
  defaultExpandedKeys,
}: {
  steps: readonly DelegationStep[];
  defaultExpandedKeys?: ReadonlySet<string>;
}) {
  const [groupOpen, setGroupOpen] = useState(true);
  const railId = useId();

  if (steps.length === 0) return null;
  if (steps.length === 1) {
    const [single] = steps;
    if (!single) return null;
    return (
      <DelegationStreamRow
        step={single}
        defaultExpanded={defaultExpandedKeys?.has(single.key) ?? false}
      />
    );
  }

  let waitingCount = 0;
  let runningCount = 0;
  let failedCount = 0;
  let completedCount = 0;

  for (const step of steps) {
    const status =
      step.statusOverride ??
      (step.error ? 'failed' : cardStatus(step, undefined));
    if (status === 'waiting_for_user') waitingCount += 1;
    else if (status === 'running') runningCount += 1;
    else if (status === 'failed') failedCount += 1;
    else if (status === 'completed') completedCount += 1;
  }

  return (
    <div
      data-testid="delegation-stream-group"
      className="flex flex-col gap-0.5"
    >
      <button
        type="button"
        data-testid="delegation-group-header"
        aria-expanded={groupOpen}
        aria-controls={railId}
        onClick={() => {
          setGroupOpen((prev) => !prev);
        }}
        className="flex h-[26px] w-full items-center gap-1.5 rounded-[6px] px-1.5 text-left text-[12px] text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.032] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden
          className={cn(
            'size-3 shrink-0 transition-transform duration-[150ms]',
            groupOpen && 'rotate-90',
          )}
        />
        <span className="shrink-0 font-medium text-foreground">
          并行分派 {steps.length} 项协作
        </span>
        <span className="block min-w-0 flex-1 truncate text-[11.5px] text-muted-foreground tabular-nums">
          {waitingCount > 0 && (
            <span className="font-medium text-[var(--warning)]">
              · {waitingCount} 项待你处理{' '}
            </span>
          )}
          {runningCount > 0 && <span>· {runningCount} 项运行中 </span>}
          {failedCount > 0 && (
            <span className="font-medium text-[var(--destructive)]">
              · {failedCount} 项失败{' '}
            </span>
          )}
          {completedCount > 0 && <span>· {completedCount} 项已完成</span>}
        </span>
      </button>

      <div
        id={railId}
        hidden={!groupOpen}
        data-testid="delegation-stream-rail"
        className="ml-3 flex flex-col gap-0.5 border-l border-border pl-3"
      >
        {groupOpen &&
          steps.map((step) => (
            <DelegationStreamRow
              key={step.key}
              step={step}
              defaultExpanded={defaultExpandedKeys?.has(step.key) ?? false}
            />
          ))}
      </div>
    </div>
  );
});
