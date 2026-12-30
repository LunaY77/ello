import {
  AlertCircle,
  ArrowUpRight,
  Check,
  ChevronRight,
  Loader2,
  X,
} from 'lucide-react';
import { useEffect, useMemo, useRef } from 'react';

import {
  MAX_VISIBLE_COMPLETED_DEFAULT,
  formatDelegationElapsed,
  formatSubWorkerCount,
  isAllDelegationsCompleted,
  localizeDelegationActivity,
  normalizeDelegationStatus,
  partitionDelegations,
  stripLeadingAtPrefix,
  summarizeDelegations,
} from './live-delegation-helpers';
import type {
  DelegationStatus,
  LiveDelegationItem,
  LiveDelegationPopoverProps,
} from './live-delegation-types';

import { BotAvatar } from '@/components/bot-avatar';
import { useChromeI18n } from '@/components/layouts/chrome';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { cn } from '@/utils/cn';

function RowStatusIndicator({ status }: { status: DelegationStatus }) {
  switch (status) {
    case 'running':
      return (
        <Loader2
          aria-hidden="true"
          className="size-3 shrink-0 animate-progress-spin text-running"
        />
      );
    case 'needs_you':
      return (
        <span
          aria-hidden="true"
          className="size-1.5 shrink-0 rounded-full bg-warning-dot"
        />
      );
    case 'failed':
      return (
        <AlertCircle
          aria-hidden="true"
          className="size-3 shrink-0 text-destructive"
        />
      );
    case 'completed':
      return (
        <Check
          aria-hidden="true"
          className="size-3 shrink-0 text-success"
          strokeWidth={2.4}
        />
      );
  }
}

function AvatarCornerDot({ status }: { status: DelegationStatus }) {
  const colorClass =
    status === 'running'
      ? 'bg-running'
      : status === 'needs_you'
        ? 'bg-warning-dot'
        : status === 'failed'
          ? 'bg-destructive'
          : 'bg-success';

  return (
    <span
      aria-hidden="true"
      className={cn(
        'pointer-events-none absolute -right-0.5 -bottom-0.5 size-2 rounded-full ring-2 ring-popover',
        colorClass,
      )}
    />
  );
}

/**
 * 向上展开纵向委派清单面板（`LiveDelegationPopover`）：
 * - 锚定于触发胶囊上方 `8px`，宽度贴合主会话阅读列（`max-w-[600px]`），滚动体上限 `max-h-[360px]`；
 * - 活跃/异常区置顶（`needs_you > running > failed`），`needs_you` / `running` 严禁出现 `×`；
 *   `failed` 置顶常驻，悬停/聚焦显露 `↗` 与极轻 `×`（不受「清除已完成」误清）；
 * - 经轻量分隔头展示 `已完成 · N` 与「清除已完成」（仅剩已完成时省略二级分隔头，将「清除已完成」置顶栏右侧去重）；
 * - 已完成区按完结时间倒序展示最近 5 条，超过 5 条底部提供「显示更早的 N 项已完成」展开行；
 * - 每行采用「主 `<button>` + 右侧同级辅助动作 `<div>`」结构，零嵌套按钮，`axe-core` 零违规。
 */
export function LiveDelegationPopover({
  delegations,
  id,
  openSessionIds,
  highlightedIndex = -1,
  scrollHighlightSeq = 0,
  showEarlierCompleted = false,
  onToggleShowEarlierCompleted,
  onHighlightIndexChange,
  onSelectDelegation,
  onOpenFullSession,
  onReviewDecision,
  onDismissDelegation,
  onClearCompleted,
  className,
}: LiveDelegationPopoverProps) {
  const { t, locale } = useChromeI18n();
  const rowRefs = useRef<Map<number, HTMLLIElement>>(new Map());
  const lastScrolledSeqRef = useRef(0);

  const { activeItems, completedItems } = useMemo(
    () => partitionDelegations(delegations),
    [delegations],
  );
  const counts = useMemo(
    () => summarizeDelegations(delegations),
    [delegations],
  );
  const allCompleted = isAllDelegationsCompleted(counts);

  const visibleCompletedItems = useMemo(
    () =>
      showEarlierCompleted
        ? completedItems
        : completedItems.slice(0, MAX_VISIBLE_COMPLETED_DEFAULT),
    [completedItems, showEarlierCompleted],
  );
  const hiddenCompletedCount =
    completedItems.length - visibleCompletedItems.length;

  // 仅在键盘 ↑/↓ 导航递增 scrollHighlightSeq 时滚动目标行入视口；初始打开与鼠标悬停绝不误触滚动
  useEffect(() => {
    if (
      scrollHighlightSeq <= 0 ||
      scrollHighlightSeq === lastScrolledSeqRef.current
    ) {
      return;
    }
    lastScrolledSeqRef.current = scrollHighlightSeq;
    if (highlightedIndex < 0) return;
    const rowEl = rowRefs.current.get(highlightedIndex);
    if (rowEl && typeof rowEl.scrollIntoView === 'function') {
      rowEl.scrollIntoView({ block: 'nearest' });
    }
  }, [highlightedIndex, scrollHighlightSeq]);

  const summarySegments: string[] = [];
  if (counts.running > 0) {
    summarySegments.push(`${counts.running} ${t('delegation.running')}`);
  }
  if (counts.needsYou > 0) {
    summarySegments.push(`${counts.needsYou} ${t('delegation.needsYou')}`);
  }
  if (counts.failed > 0) {
    summarySegments.push(`${counts.failed} ${t('delegation.failed')}`);
  }
  if (counts.completed > 0) {
    summarySegments.push(`${counts.completed} ${t('delegation.doneShort')}`);
  }

  const renderDelegationRow = (item: LiveDelegationItem, flatIndex: number) => {
    const status = normalizeDelegationStatus(item.status);
    const pureName =
      stripLeadingAtPrefix(item.botName) || t('delegation.teammateFallback');
    const elapsedText = formatDelegationElapsed(item.elapsedSeconds);
    const subWorkerText = formatSubWorkerCount(item.subWorkerCount, locale);
    const activityText = localizeDelegationActivity(
      item.currentActivity,
      locale,
    );
    const isHighlighted = flatIndex === highlightedIndex;
    const isOpenInWorkbench = Boolean(openSessionIds?.has(item.sessionId));
    const isCompleted = status === 'completed';
    const isFailed = status === 'failed';
    const canDismiss =
      (isCompleted || isFailed) && Boolean(onDismissDelegation);

    const activityToneClass =
      status === 'running'
        ? 'text-running'
        : status === 'needs_you'
          ? 'font-medium text-warning'
          : status === 'failed'
            ? 'font-medium text-destructive'
            : 'text-success';

    const openFullAria = t('delegation.openFullSessionAria', {
      name: pureName,
    });
    const openFullTooltip = t('delegation.openFullSession');
    const dismissTooltip = isFailed
      ? t('delegation.dismissFailedTooltip')
      : t('delegation.dismissCompletedTooltip');

    return (
      <li
        key={item.id}
        ref={(node) => {
          if (node) {
            rowRefs.current.set(flatIndex, node);
          } else {
            rowRefs.current.delete(flatIndex);
          }
        }}
        data-testid={`live-delegation-row-${item.id}`}
        data-delegation-status={status}
        data-highlighted={isHighlighted ? 'true' : 'false'}
        data-open-in-workbench={isOpenInWorkbench ? 'true' : 'false'}
        onMouseEnter={() => {
          onHighlightIndexChange?.(flatIndex);
        }}
        className={cn(
          'group relative flex min-w-0 items-center gap-2 transition-colors duration-[var(--duration-row)] ease-[var(--ease-row)]',
          isHighlighted ? 'bg-accent/70' : 'pointer-hover:hover:bg-accent/60',
        )}
      >
        {/* 主点击触发器：直开或聚焦当前工作台的一级会话标签页 */}
        <button
          type="button"
          data-testid={`live-delegation-row-trigger-${item.id}`}
          onClick={() => {
            onSelectDelegation?.(item);
          }}
          onFocus={() => {
            onHighlightIndexChange?.(flatIndex);
          }}
          className="flex min-w-0 flex-1 cursor-pointer items-center gap-2.5 py-2.5 pr-1 pl-3.5 text-left focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring"
        >
          <span className="relative shrink-0">
            <BotAvatar
              botId={item.botId}
              avatar={item.botAvatar}
              name={pureName}
              size="sm"
              className={cn('size-7 rounded-md', isCompleted && 'opacity-85')}
            />
            <AvatarCornerDot status={status} />
          </span>

          <span className="flex min-w-0 flex-1 flex-col gap-0.5">
            {/* 第一行：归属队友纯名 · 委派任务标题 + 可选静默「已打开」标 */}
            <span className="flex min-w-0 items-center gap-1.5">
              <span className="shrink-0 text-xs font-semibold text-foreground">
                {pureName}
              </span>
              <span
                aria-hidden="true"
                className="shrink-0 text-2xs text-muted-foreground"
              >
                ·
              </span>
              <span
                className={cn(
                  'min-w-0 truncate text-xs',
                  isCompleted ? 'text-muted-foreground' : 'text-foreground',
                )}
              >
                {item.title}
              </span>
              {isOpenInWorkbench && (
                <span
                  data-testid={`live-delegation-open-badge-${item.id}`}
                  className="shrink-0 rounded-xs bg-paper-inset px-1.5 py-0.5 text-2xs text-muted-foreground"
                >
                  {t('delegation.openBadge')}
                </span>
              )}
            </span>

            {/* 第二行：状态指示 + 实时动词/结果短语 + 等宽耗时 + 可选分支 / 子 worker */}
            <span className="flex min-w-0 items-center gap-1.5 text-2xs text-muted-foreground">
              <RowStatusIndicator status={status} />
              <span
                className={cn('min-w-0 shrink truncate', activityToneClass)}
              >
                {activityText}
              </span>
              <span aria-hidden="true" className="shrink-0">
                ·
              </span>
              <span className="shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
                {elapsedText}
              </span>
              {item.branch && (
                <>
                  <span aria-hidden="true" className="shrink-0">
                    ·
                  </span>
                  <span className="max-w-[140px] min-w-0 shrink truncate font-mono text-2xs text-muted-foreground">
                    {item.branch}
                  </span>
                </>
              )}
              {subWorkerText && (
                <>
                  <span aria-hidden="true" className="shrink-0">
                    ·
                  </span>
                  <span className="shrink-0 font-mono text-2xs text-muted-foreground">
                    {subWorkerText}
                  </span>
                </>
              )}
            </span>
          </span>
        </button>

        {/* 同级右侧辅助动作栏：零嵌套按钮 */}
        <div className="flex shrink-0 items-center gap-1 pr-3.5">
          {status === 'needs_you' ? (
            <button
              type="button"
              data-delegation-secondary-action="true"
              data-testid={`live-delegation-review-${item.id}`}
              onClick={() => {
                if (onReviewDecision) {
                  onReviewDecision(item);
                } else {
                  onSelectDelegation?.(item);
                }
              }}
              className="ello-press inline-flex h-6 cursor-pointer items-center gap-0.5 rounded-sm px-2 text-2xs font-medium whitespace-nowrap text-warning transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
            >
              <span>{t('delegation.reviewAction')}</span>
              <ChevronRight aria-hidden="true" className="size-3" />
            </button>
          ) : (
            <>
              <div
                className={cn(
                  'items-center gap-1',
                  isHighlighted
                    ? 'inline-flex'
                    : 'hidden group-focus-within:inline-flex pointer-hover:group-hover:inline-flex',
                )}
              >
                {onOpenFullSession && (
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <button
                        type="button"
                        data-delegation-secondary-action="true"
                        data-testid={`live-delegation-jump-${item.id}`}
                        aria-label={openFullAria}
                        onClick={() => {
                          onOpenFullSession(item);
                        }}
                        className="ello-press inline-grid size-6 cursor-pointer place-items-center rounded-sm text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                      >
                        <ArrowUpRight aria-hidden="true" className="size-3.5" />
                      </button>
                    </TooltipTrigger>
                    <TooltipContent side="top">
                      {openFullTooltip}
                    </TooltipContent>
                  </Tooltip>
                )}

                {canDismiss && (
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <button
                        type="button"
                        data-delegation-secondary-action="true"
                        data-testid={`live-delegation-dismiss-${item.id}`}
                        aria-label={dismissTooltip}
                        onClick={() => {
                          onDismissDelegation?.(item);
                        }}
                        className="ello-press inline-grid size-6 cursor-pointer place-items-center rounded-sm text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                      >
                        <X aria-hidden="true" className="size-3.5" />
                      </button>
                    </TooltipTrigger>
                    <TooltipContent side="top">{dismissTooltip}</TooltipContent>
                  </Tooltip>
                )}
              </div>

              {/* 活跃/失败行默认静默 ›；已完成行默认保持安静无图标 */}
              {!isCompleted && (
                <span
                  aria-hidden="true"
                  className={cn(
                    'size-6 place-items-center text-muted-foreground',
                    isHighlighted
                      ? 'hidden'
                      : 'inline-grid group-focus-within:hidden pointer-hover:group-hover:hidden',
                  )}
                >
                  <ChevronRight className="size-3.5" />
                </span>
              )}
            </>
          )}
        </div>
      </li>
    );
  };

  return (
    <div
      id={id}
      role="dialog"
      aria-label={t('delegation.popoverTitle')}
      data-testid="live-delegation-popover"
      data-placement="top"
      className={cn(
        'ello-enter-popover w-full max-w-[600px] origin-bottom overflow-hidden rounded-[var(--radius-paper)] border border-border bg-popover text-popover-foreground shadow-lg dark:ring-1 dark:ring-foreground/[0.08] dark:ring-inset',
        className,
      )}
    >
      {/* 弹窗顶栏：全完成态直接右侧放「清除已完成」去重；混合态右侧展示紧凑等宽汇总 */}
      <div className="flex min-h-9 items-center justify-between gap-3 border-b border-border-subtle px-3.5 py-2">
        <span className="flex min-w-0 items-center gap-1.5 text-xs font-semibold text-foreground">
          <span className="shrink-0">{t('delegation.popoverTitle')}</span>
          {allCompleted && (
            <span
              data-testid="live-delegation-popover-summary"
              className="truncate font-normal text-muted-foreground tabular-nums"
            >
              · {counts.completed} {t('delegation.doneShort')}
            </span>
          )}
        </span>

        {allCompleted
          ? onClearCompleted && (
              <button
                type="button"
                data-delegation-secondary-action="true"
                data-testid="live-delegation-clear-completed"
                onClick={onClearCompleted}
                className="ello-press -mr-1.5 inline-flex h-5.5 shrink-0 cursor-pointer items-center rounded-xs px-1.5 text-2xs font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                {t('delegation.clearCompleted')}
              </button>
            )
          : summarySegments.length > 0 && (
              <span
                data-testid="live-delegation-popover-summary"
                className="min-w-0 truncate text-2xs text-muted-foreground tabular-nums"
              >
                {summarySegments.join(' · ')}
              </span>
            )}
      </div>

      {/* 纵向滚动主体（max-h-[360px]，双区分层，绝不推挤下方 Composer） */}
      <div
        data-testid="live-delegation-scroll"
        className="max-h-[360px] overflow-y-auto overscroll-contain"
      >
        {activeItems.length > 0 && (
          <ul
            data-testid="live-delegation-active-list"
            className="divide-y divide-border-subtle"
          >
            {activeItems.map((item, idx) => renderDelegationRow(item, idx))}
          </ul>
        )}

        {/* 轻量已完成分隔头：仅在活跃/异常项与已完成项并存时显示 */}
        {activeItems.length > 0 && completedItems.length > 0 && (
          <div
            data-testid="live-delegation-completed-divider"
            className="flex h-7 items-center justify-between border-t border-b border-border-subtle bg-muted/35 px-3.5"
          >
            <span className="text-2xs font-medium text-muted-foreground tabular-nums">
              {t('delegation.completedSection')} · {completedItems.length}
            </span>
            {onClearCompleted && (
              <button
                type="button"
                data-delegation-secondary-action="true"
                data-testid="live-delegation-clear-completed"
                onClick={onClearCompleted}
                className="ello-press -mr-1.5 inline-flex h-5.5 shrink-0 cursor-pointer items-center rounded-xs px-1.5 text-2xs font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                {t('delegation.clearCompleted')}
              </button>
            )}
          </div>
        )}

        {visibleCompletedItems.length > 0 && (
          <ul
            data-testid="live-delegation-completed-list"
            className="divide-y divide-border-subtle"
          >
            {visibleCompletedItems.map((item, idx) =>
              renderDelegationRow(item, activeItems.length + idx),
            )}
          </ul>
        )}

        {hiddenCompletedCount > 0 && onToggleShowEarlierCompleted && (
          <button
            type="button"
            data-delegation-secondary-action="true"
            data-testid="live-delegation-show-earlier"
            onClick={onToggleShowEarlierCompleted}
            className="flex h-8 w-full cursor-pointer items-center justify-center border-t border-border-subtle px-3.5 text-2xs font-medium text-muted-foreground tabular-nums transition-colors hover:bg-accent/60 hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring"
          >
            {t('delegation.showEarlierCompleted', {
              count: hiddenCompletedCount,
            })}
          </button>
        )}
      </div>
    </div>
  );
}
