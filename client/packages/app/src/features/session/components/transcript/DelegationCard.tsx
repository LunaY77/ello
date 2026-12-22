import {
  Bot,
  Check,
  ChevronRight,
  CircleAlert,
  CircleSlash,
  CornerDownRight,
  Send,
  X,
} from 'lucide-react';
import { memo, useId, useState } from 'react';
import { Link } from 'react-router';

import {
  deniedText,
  heldText,
  localizeDelegationError,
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
import { paths } from '@/config/paths';
import { ApprovalCallCard } from '@/features/approvals';
import { useBots } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  childStatusText,
  taskSummary,
  type ChildStatus,
} from '@/lib/delegation';
import { cn } from '@/utils/cn';
import { formatRowTime } from '@/utils/format';

/** 兼容 DelegationReceipt 复用的精简状态签。 */
export function StatusMark({ status }: { status: ChildStatus }) {
  const { locale, pick } = useI18n();
  switch (status) {
    case 'running':
      return (
        <span
          data-status="running"
          className="inline-flex shrink-0 items-center gap-1.5 text-2xs text-muted-foreground"
        >
          <Breathing />
          {pick({ zh: '运行中', en: 'Running' })}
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
          {pick({ zh: '排队中', en: 'Queued' })}
        </span>
      );
    case 'waiting_for_user':
      return (
        <span
          data-status="waiting_for_user"
          className="inline-flex shrink-0 items-center gap-1.5 text-2xs font-medium text-[var(--warning)]"
        >
          <StatusDot status="needs_you" />
          {pick({ zh: '待你处理', en: 'Needs you' })}
        </span>
      );
    case 'completed':
      return (
        <span
          data-status="completed"
          className="inline-flex shrink-0 items-center gap-1 text-2xs text-muted-foreground"
        >
          <Check aria-hidden className="size-3 text-muted-foreground/70" />
          {pick({ zh: '已完成', en: 'Done' })}
        </span>
      );
    case 'failed':
      return (
        <span
          data-status="failed"
          className="inline-flex shrink-0 items-center gap-1 text-2xs font-medium text-[var(--destructive)]"
        >
          <X aria-hidden className="size-3 text-[var(--destructive)]" />
          {pick({ zh: '失败', en: 'Failed' })}
        </span>
      );
    case 'cancelled':
      return (
        <span
          data-status="cancelled"
          className="inline-flex shrink-0 items-center gap-1 text-2xs text-muted-foreground"
        >
          <CircleSlash aria-hidden className="size-3 text-muted-foreground" />
          {pick({ zh: '已取消', en: 'Cancelled' })}
        </span>
      );
    case 'interrupted':
      return (
        <span
          data-status="interrupted"
          className="inline-flex shrink-0 items-center gap-1 text-2xs text-[var(--warning)]"
        >
          <CircleAlert aria-hidden className="size-3" />
          {childStatusText(status, locale)}
        </span>
      );
    default:
      return (
        <span className="shrink-0 text-2xs text-muted-foreground">
          {childStatusText(status, locale)}
        </span>
      );
  }
}

const CLAMP_CHAR_THRESHOLD = 110;
const CLAMP_LINE_THRESHOLD = 4;

function needsClamp(text: string): boolean {
  return (
    text.length > CLAMP_CHAR_THRESHOLD ||
    text.split('\n').length > CLAMP_LINE_THRESHOLD
  );
}

/**
 * C19 R5.5：极简 Incoming / Outgoing 派发事件行（`DelegationStreamRow`）。
 * - 彻底减法：零 `worktree`、零 `看 Diff`、零 `查看会话 ↗`、零 `去审批 ↗`、零强制 `@` 前缀；
 * - 无障碍兄弟分层：`absolute inset-0` 背景折叠按钮 + 前景 `pointer-events-none` / Bot 名链接 `pointer-events-auto`，
 *   独立点击 Bot 名直跳目标会话/原对话绝不触发折叠，`axe-core` 0 违规；
 * - Incoming：18px 圆形头像 + 发起者纯名 + 单行摘要（展开后隐藏摘要、显示下方 `ml-6 rounded-[10px]` 静默详情卡 + `Show more`）；
 * - Outgoing：小纸飞机图标 + 严格二元动词 `Handed to` / `Asked` + 目标 Bot 纯名 + `· 摘要` + 同款静默详情抽屉。
 */
export const DelegationStreamRow = memo(function DelegationStreamRow({
  step: recorded,
  defaultExpanded = false,
}: {
  step: DelegationStep;
  defaultExpanded?: boolean;
}) {
  const { locale } = useI18n();
  const waitingIds = recorded.rounds
    .map((r) => (isWaitingApproval(r.approval) ? r.approval?.id : undefined))
    .filter((id): id is string => id !== undefined);
  const approvalById = useApprovalById(waitingIds);
  const step = waitingIds.length
    ? withApprovals(recorded, approvalById, locale)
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

/** 兼容原导入名 `DelegationCard`，内部直接渲染极简流式派发事件行 `DelegationStreamRow`。 */
export const DelegationCard = DelegationStreamRow;

const StreamRowInner = memo(function StreamRowInner({
  step,
  defaultExpanded,
}: {
  step: DelegationStep;
  defaultExpanded: boolean;
}) {
  const { locale, pick } = useI18n();
  const [expanded, setExpanded] = useState(defaultExpanded);
  const [showFullBody, setShowFullBody] = useState(false);
  const drawerId = useId();
  const { bots } = useBots({ include_paused: true });

  const first = step.rounds[0];
  if (!first) return null;

  const isIncoming = step.direction === 'incoming';
  const denied = first.approval?.state === 'denied';
  const refused = Boolean(step.error && first.approval);
  const verb = step.purpose === 'question' ? 'Asked' : 'Handed to';

  // Bot 名称解析：优先按 originBotId 精确命中，纯名称展示，绝不强制拼接 '@' 前缀
  const botKey = (
    isIncoming
      ? step.originBotHandle || step.agent
      : step.assignedBotHandle || step.agent
  ).replace(/^@+/, '');
  const botKeyLower = botKey.toLowerCase();
  const explicitBotId = isIncoming ? (step.originBotId ?? null) : null;
  const bot =
    (explicitBotId
      ? bots.find((item) => item.id === explicitBotId)
      : undefined) ??
    (botKey
      ? bots.find(
          (item) =>
            item.id === botKey || item.name.toLowerCase() === botKeyLower,
        )
      : undefined);
  const botName = (bot?.name || botKey || 'agent').replace(/^@+/, '');
  const resolvedAvatarBotId = bot?.id ?? explicitBotId ?? undefined;

  // 点击路由：Incoming 优先跳转发起方原会话（paths.session.getHref(originSessionId)），仅缺失时回退 Bot Home；
  // Outgoing 优先跳转子会话，缺失时回退目标 Bot Home。
  const originSessionId = step.originSessionId?.trim() || null;
  const childSessionId = step.childSessionId?.trim() || null;
  const botHref = isIncoming
    ? originSessionId
      ? paths.session.getHref(originSessionId)
      : resolvedAvatarBotId
        ? paths.bot.getHref(resolvedAvatarBotId)
        : null
    : childSessionId
      ? paths.session.getHref(childSessionId)
      : bot
        ? paths.bot.getHref(bot.id)
        : null;

  const summaryText = taskSummary(first.task);
  const fullBody = step.detailBody ?? first.task;
  const rawDrawerTitle = isIncoming
    ? step.drawerTitle !== undefined
      ? step.drawerTitle?.trim() || null
      : summaryText
    : `${verb} ${botName}`;
  // 展开态若短标题为空，或与正文相同 / 仅为正文首句截断前缀，则省略粗体标题行避免重复展示两遍
  const normalizedBody = fullBody.trim();
  const normalizedTitle = rawDrawerTitle?.trim() ?? '';
  const showDrawerTitle =
    normalizedTitle.length > 0 &&
    (!isIncoming ||
      (normalizedTitle !== normalizedBody &&
        !normalizedBody.startsWith(normalizedTitle)));
  const clampable = needsClamp(fullBody);
  const isClamped = clampable && !showFullBody;
  const timeLabel = formatRowTime(step.at, locale);
  const subCount = step.subDelegationCount ?? 0;

  const toggleExpanded = () => {
    setExpanded((prev) => !prev);
  };

  const incomingAvatar = (
    <span
      aria-hidden
      data-testid="delegation-sender-avatar"
      className="inline-flex size-[18px] shrink-0 items-center justify-center overflow-hidden rounded-full bg-muted text-muted-foreground ring-1 ring-foreground/[0.08] ring-inset dark:ring-foreground/[0.12]"
    >
      {bot || resolvedAvatarBotId ? (
        <BotAvatar
          botId={resolvedAvatarBotId}
          icon={bot?.icon}
          color={bot?.color}
          avatar={bot?.avatar_ref}
          name={botName}
          size="xs"
          className="rounded-full"
        />
      ) : (
        <Bot className="size-3" />
      )}
    </span>
  );

  const incomingSenderEl = botHref ? (
    <Link
      to={botHref}
      data-testid="delegation-bot-link"
      className="group/sender pointer-events-auto inline-flex shrink-0 cursor-pointer items-center gap-1.5 rounded-[3px] focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
    >
      {incomingAvatar}
      <span className="font-medium text-foreground underline-offset-[3px] group-hover/sender:underline">
        {botName}
      </span>
    </Link>
  ) : (
    <>
      {incomingAvatar}
      <span
        data-testid="delegation-bot-name"
        className="shrink-0 font-medium text-foreground"
      >
        {botName}
      </span>
    </>
  );

  const botNameClass =
    'pointer-events-auto shrink-0 cursor-pointer rounded-[3px] font-medium text-foreground underline-offset-[3px] hover:underline focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring';

  const botNameEl = botHref ? (
    <Link
      to={botHref}
      data-testid="delegation-bot-link"
      className={botNameClass}
    >
      {botName}
    </Link>
  ) : (
    <span
      data-testid="delegation-bot-name"
      className="shrink-0 font-medium text-foreground"
    >
      {botName}
    </span>
  );

  return (
    <div
      data-testid="delegation-stream-row"
      data-direction={isIncoming ? 'incoming' : 'outgoing'}
      className="flex flex-col"
    >
      <div
        className={cn(
          'group/del relative -mx-1.5 flex items-center gap-1.5 rounded-[7px] px-2 text-[13.5px] leading-[1.5] text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.04]',
          isIncoming ? 'min-h-[30px]' : 'min-h-[28px] py-0.5',
        )}
      >
        {/* 无障碍兄弟分层：背景全行折叠触发器（z-[1]），与前景 Bot 名称链接严格分离，零嵌套按钮 */}
        <button
          type="button"
          data-testid="delegation-row-toggle"
          aria-expanded={expanded}
          aria-controls={drawerId}
          aria-label={
            isIncoming
              ? pick({
                  zh: `${expanded ? '收起' : '展开'} ${botName} 的消息`,
                  en: `${expanded ? 'Collapse' : 'Expand'} message from ${botName}`,
                })
              : pick({
                  zh: `${expanded ? '收起' : '展开'} ${verb} ${botName} 的详情`,
                  en: `${expanded ? 'Collapse' : 'Expand'} ${verb} ${botName} details`,
                })
          }
          onClick={toggleExpanded}
          className="absolute inset-0 z-[1] cursor-pointer rounded-[7px] outline-none focus-visible:ring-2 focus-visible:ring-ring"
        />

        {/* 前景内容层（z-[2] pointer-events-none，仅内部 Bot 名/头像链接 pointer-events-auto） */}
        <span className="pointer-events-none relative z-[2] flex min-w-0 flex-1 items-center gap-1.5">
          {isIncoming ? (
            <>
              {incomingSenderEl}
              {expanded ? (
                <ChevronRight
                  aria-hidden
                  className="size-3.5 shrink-0 rotate-90 text-muted-foreground transition-transform duration-[140ms]"
                />
              ) : (
                <span
                  data-testid="delegation-summary"
                  title={first.task}
                  className={cn(
                    'min-w-0 flex-1 truncate',
                    step.error && 'text-[var(--destructive)]',
                  )}
                >
                  {summaryText}
                </span>
              )}
            </>
          ) : (
            <>
              <span
                aria-hidden
                className="inline-flex size-3.5 shrink-0 items-center justify-center text-muted-foreground/75"
              >
                <Send className="size-3" strokeWidth={1.8} />
              </span>
              <span
                data-testid="delegation-verb"
                className="shrink-0 text-muted-foreground"
              >
                {verb}
              </span>
              {botNameEl}
              <span
                data-testid="delegation-summary"
                title={first.task}
                className={cn(
                  'min-w-0 flex-1 truncate',
                  step.error
                    ? 'text-[var(--destructive)]'
                    : 'text-muted-foreground',
                )}
              >
                · {summaryText}
              </span>
            </>
          )}
        </span>

        {/* 右侧尾槽：hover / focus-within / 触屏浮现箭头与时间，常态透明占位防抖动 */}
        <span
          className={cn(
            'pointer-events-none relative z-[2] ml-auto flex shrink-0 items-center gap-1.5 pl-2.5 transition-opacity duration-[120ms]',
            expanded
              ? 'opacity-100'
              : 'opacity-0 group-focus-within/del:opacity-100 group-hover/del:opacity-100 [@media(pointer:coarse)]:opacity-100',
          )}
        >
          {(!isIncoming || !expanded) && (
            <ChevronRight
              aria-hidden
              className={cn(
                'size-3.5 shrink-0 text-muted-foreground transition-transform duration-[140ms]',
                expanded && 'rotate-90',
              )}
            />
          )}
          {timeLabel && (
            <span className="text-[11.5px] whitespace-nowrap text-muted-foreground tabular-nums">
              {timeLabel}
            </span>
          )}
        </span>
      </div>

      {/* 静默无框详情卡（Incoming / Outgoing 共用） */}
      <div
        id={drawerId}
        hidden={!expanded}
        data-testid="delegation-drawer"
        className="mt-1 mb-1.5 ml-6 rounded-[10px] bg-foreground/[0.035] px-3 py-2.5 dark:bg-foreground/[0.045]"
      >
        {expanded && (
          <div className="flex flex-col gap-1.5">
            <div
              data-testid="delegation-drawer-body"
              className={cn(
                'flex flex-col gap-1.5 text-[13px] leading-[1.55]',
                isClamped &&
                  'max-h-[92px] overflow-hidden [mask-image:linear-gradient(to_bottom,#000_calc(100%-38px),transparent)] [-webkit-mask-image:linear-gradient(to_bottom,#000_calc(100%-38px),transparent)]',
              )}
            >
              {showDrawerTitle && (
                <div
                  data-testid="delegation-drawer-title"
                  className="font-medium [overflow-wrap:anywhere] break-words text-foreground"
                >
                  {normalizedTitle}
                </div>
              )}
              {(!isIncoming ||
                !showDrawerTitle ||
                normalizedBody !== normalizedTitle) && (
                <div
                  className={cn(
                    '[overflow-wrap:anywhere] break-words whitespace-pre-wrap',
                    showDrawerTitle
                      ? 'text-muted-foreground'
                      : 'text-foreground/90',
                  )}
                >
                  {fullBody}
                </div>
              )}
            </div>

            {clampable && (
              <button
                type="button"
                data-testid="delegation-show-more"
                onClick={() => {
                  setShowFullBody((prev) => !prev);
                }}
                className="self-start rounded-[4px] text-[12px] font-medium text-foreground underline-offset-[3px] hover:underline focus-visible:outline-2 focus-visible:outline-ring"
              >
                {showFullBody
                  ? pick({ zh: '收起', en: 'Show less' })
                  : pick({ zh: '展开全部', en: 'Show more' })}
              </button>
            )}

            {denied && (
              <p className="text-[12px] text-muted-foreground">
                {deniedText(locale)}
              </p>
            )}

            {step.error && (
              <div
                tabIndex={0}
                data-testid="delegation-drawer-error"
                className="overflow-x-auto rounded-[6px] bg-destructive/[0.06] px-2.5 py-1.5 font-mono text-[11.5px] whitespace-pre text-[var(--destructive)]"
              >
                {refused
                  ? pick({
                      zh: '批准后服务未执行：',
                      en: 'Approved but not executed by server: ',
                    })
                  : pick({ zh: '分派失败：', en: 'Delegation failed: ' })}
                {localizeDelegationError(step.error, locale)}
              </div>
            )}

            {step.rounds.length > 1 && (
              <ol className="flex flex-col gap-1 border-t border-border/70 pt-2 pl-2">
                {step.rounds.slice(1).map((round) => {
                  const rStatus = roundStatus(round);
                  const held = heldText(round, locale);
                  const deniedLabel = deniedText(locale);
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
                        <span className="shrink-0 whitespace-nowrap">
                          {pick({ zh: '追加指令', en: 'Follow-up' })}
                        </span>
                        <span className="min-w-0 flex-1 truncate text-foreground">
                          {taskSummary(round.task)}
                        </span>
                        {held && (
                          <span
                            className={cn(
                              'shrink-0 whitespace-nowrap',
                              held !== deniedLabel && 'text-[var(--warning)]',
                            )}
                          >
                            {held}
                          </span>
                        )}
                        {!held && rStatus && (
                          <span
                            className={cn(
                              'shrink-0 whitespace-nowrap',
                              rStatus === 'failed' &&
                                'text-[var(--destructive)]',
                            )}
                          >
                            {childStatusText(rStatus, locale)}
                          </span>
                        )}
                      </div>
                      {round.error && (
                        <p className="pl-4.5 break-words text-[var(--destructive)]">
                          {round.approval
                            ? pick({
                                zh: '批准后服务未执行：',
                                en: 'Approved but not executed by server: ',
                              })
                            : pick({
                                zh: '分派失败：',
                                en: 'Delegation failed: ',
                              })}
                          {localizeDelegationError(round.error, locale)}
                        </p>
                      )}
                    </li>
                  );
                })}
              </ol>
            )}

            {subCount > 0 && (
              <span
                data-testid="delegation-sub-count"
                className="text-[11.5px] text-muted-foreground"
              >
                {pick({
                  zh: `· 含 ${subCount} 项子执行`,
                  en: subCount === 1 ? '· 1 subtask' : `· ${subCount} subtasks`,
                })}
              </span>
            )}
          </div>
        )}
      </div>
    </div>
  );
});

/**
 * 连续派发流容器（`DelegationStreamGroup`）：
 * 极简无框融流排列，单条或多条均以轻量事件行自然融入对话流。
 */
export const DelegationStreamGroup = memo(function DelegationStreamGroup({
  steps,
  defaultExpandedKeys,
}: {
  steps: readonly DelegationStep[];
  defaultExpandedKeys?: ReadonlySet<string>;
}) {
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

  return (
    <div data-testid="delegation-stream-group" className="flex flex-col gap-1">
      {steps.map((step) => (
        <DelegationStreamRow
          key={step.key}
          step={step}
          defaultExpanded={defaultExpandedKeys?.has(step.key) ?? false}
        />
      ))}
    </div>
  );
});
