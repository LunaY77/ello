import {
  AlertCircle,
  ArrowUpRight,
  Check,
  ChevronRight,
  Columns2,
  Loader2,
} from 'lucide-react';
import { useEffect, useMemo, useRef } from 'react';

import {
  formatDelegationElapsed,
  formatSubWorkerCount,
  normalizeDelegationStatus,
  sortDelegations,
  stripLeadingAtPrefix,
  summarizeDelegations,
} from './live-delegation-helpers';
import type {
  DelegationStatus,
  LiveDelegationItem,
  LiveDelegationPopoverProps,
} from './live-delegation-types';

import { BotAvatar } from '@/components/bot-avatar';
import { useRedesignI18n } from '@/components/layouts/redesign';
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
 * 方案 1 上弹协作者清单面板（`LiveDelegationPopover`）：
 * - 宽度贴合主会话内容列（桌面最大 `600px`，窄屏 `100%` 零横向溢出），使用 `bg-popover` + `shadow-lg`
 *   + 暗色防融边内描边；
 * - 内部列表区锁定 `max-h-[340px] overflow-y-auto overscroll-contain`，超过 5 路委派时平滑内部纵滚；
 * - 每行采用「主点击按钮 + 独立同级操作栏」结构，杜绝 `<button>` 嵌套以 100% 满足 `axe-core` 无障碍标准；
 * - 全部 Bot 名称严格剥离 `@` 前缀，仅使用语义颜色 Token，零硬编码字面量与零大面积琥珀铺底。
 */
export function LiveDelegationPopover({
  delegations,
  id,
  activePeekId = null,
  highlightedIndex = -1,
  scrollHighlightSeq = 0,
  onHighlightIndexChange,
  onPeekDelegation,
  onOpenFullSession,
  onReviewDecision,
  className,
}: LiveDelegationPopoverProps) {
  const { pick } = useRedesignI18n();
  const rowRefs = useRef<Map<number, HTMLLIElement>>(new Map());
  const lastScrolledSeqRef = useRef(0);

  const sortedDelegations = useMemo(
    () => sortDelegations(delegations),
    [delegations],
  );
  const counts = useMemo(
    () => summarizeDelegations(sortedDelegations),
    [sortedDelegations],
  );

  // 仅在键盘 ↑/↓ 导航递增 scrollHighlightSeq 时滚动目标行入视口；初始打开与鼠标悬停绝不误触滚动（确保初始 scrollTop = 0）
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
    summarySegments.push(
      pick({
        zh: `${counts.running} 运行中`,
        en: `${counts.running} running`,
      }),
    );
  }
  if (counts.needsYou > 0) {
    summarySegments.push(
      pick({
        zh: `${counts.needsYou} 待确认`,
        en: `${counts.needsYou} needs you`,
      }),
    );
  }
  if (counts.failed > 0) {
    summarySegments.push(
      pick({
        zh: `${counts.failed} 失败`,
        en: `${counts.failed} failed`,
      }),
    );
  }
  if (counts.completed > 0) {
    summarySegments.push(
      pick({
        zh: `${counts.completed} 已完成`,
        en: `${counts.completed} done`,
      }),
    );
  }

  const handleRowPrimaryClick = (item: LiveDelegationItem) => {
    onPeekDelegation?.(item);
  };

  return (
    <div
      id={id}
      role="dialog"
      aria-label={pick({ zh: '本会话委派', en: 'Session delegations' })}
      data-testid="live-delegation-popover"
      data-placement="top"
      className={cn(
        'ello-enter-popover w-full max-w-[600px] overflow-hidden rounded-[var(--radius-paper)] border border-border bg-popover text-popover-foreground shadow-lg dark:ring-1 dark:ring-foreground/[0.08] dark:ring-inset',
        className,
      )}
    >
      {/* 顶栏标题与简洁状态统计 */}
      <div className="flex min-h-9 items-center justify-between gap-3 border-b border-border-subtle px-3.5 py-2">
        <span className="shrink-0 text-xs font-semibold text-foreground">
          {pick({ zh: '本会话委派', en: 'Session delegations' })}
        </span>
        {summarySegments.length > 0 && (
          <span
            data-testid="live-delegation-popover-summary"
            className="min-w-0 truncate text-2xs text-muted-foreground tabular-nums"
          >
            {summarySegments.join(' · ')}
          </span>
        )}
      </div>

      {/* 协作者委派清单（超过 5 路时平滑内部纵滚，绝不撑爆视口） */}
      <ul
        data-testid="live-delegation-list"
        className="max-h-[340px] divide-y divide-border-subtle overflow-y-auto overscroll-contain"
      >
        {sortedDelegations.map((item, index) => {
          const status = normalizeDelegationStatus(item.status);
          const pureName =
            stripLeadingAtPrefix(item.botName) ||
            pick({ zh: '协作者', en: 'Teammate' });
          const elapsedText = formatDelegationElapsed(item.elapsedSeconds);
          const subWorkerText = formatSubWorkerCount(item.subWorkerCount);
          const isHighlighted = index === highlightedIndex;
          const isPeeking = activePeekId === item.id;

          const activityToneClass =
            status === 'running'
              ? 'text-running'
              : status === 'needs_you'
                ? 'font-medium text-warning'
                : status === 'failed'
                  ? 'font-medium text-destructive'
                  : 'text-success';

          const openFullLabel = pick({
            zh: `打开 ${pureName} 完整会话`,
            en: `Open ${pureName} full session`,
          });

          return (
            <li
              key={item.id}
              ref={(node) => {
                if (node) {
                  rowRefs.current.set(index, node);
                } else {
                  rowRefs.current.delete(index);
                }
              }}
              data-testid={`live-delegation-row-${item.id}`}
              data-delegation-status={status}
              data-highlighted={isHighlighted ? 'true' : 'false'}
              data-peeking={isPeeking ? 'true' : 'false'}
              onMouseEnter={() => {
                onHighlightIndexChange?.(index);
              }}
              className={cn(
                'group relative flex min-w-0 items-center gap-2 transition-colors duration-[var(--duration-row)] ease-[var(--ease-row)]',
                isHighlighted || isPeeking
                  ? 'bg-accent/70'
                  : 'pointer-hover:hover:bg-accent/60',
              )}
            >
              {/* 主行点击触发器：点击行体默认打开右侧分屏实时围观 */}
              <button
                type="button"
                data-testid={`live-delegation-row-trigger-${item.id}`}
                onClick={() => {
                  handleRowPrimaryClick(item);
                }}
                onFocus={() => {
                  onHighlightIndexChange?.(index);
                }}
                className="flex min-w-0 flex-1 cursor-pointer items-center gap-2.5 py-2.5 pr-1 pl-3.5 text-left focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring"
              >
                <span className="relative shrink-0">
                  <BotAvatar
                    botId={item.botId}
                    avatar={item.botAvatar}
                    name={pureName}
                    size="sm"
                    className="size-7 rounded-md"
                  />
                  <AvatarCornerDot status={status} />
                </span>

                <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                  {/* 第一行：归属队友纯名 · 委派任务标题 */}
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
                        status === 'completed'
                          ? 'text-muted-foreground'
                          : 'text-foreground',
                      )}
                    >
                      {item.title}
                    </span>
                    {isPeeking && (
                      <span className="shrink-0 rounded-xs bg-paper-inset px-1.5 py-0.5 text-2xs font-medium text-running">
                        {pick({ zh: '围观中', en: 'Peeking' })}
                      </span>
                    )}
                  </span>

                  {/* 第二行：状态指示 + 实时执行动词 + 等宽耗时 + 可选分支 / 子 worker */}
                  <span className="flex min-w-0 items-center gap-1.5 text-2xs text-muted-foreground">
                    <RowStatusIndicator status={status} />
                    <span
                      className={cn(
                        'min-w-0 shrink truncate',
                        activityToneClass,
                      )}
                    >
                      {item.currentActivity}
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

              {/* 同级右侧动作区：待确认行显示「处理 >」，其余行高亮/悬停/聚焦显露「分屏围观」+「↗」 */}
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
                        onPeekDelegation?.(item);
                      }
                    }}
                    className="ello-press inline-flex h-6 cursor-pointer items-center gap-0.5 rounded-sm px-2 text-2xs font-medium whitespace-nowrap text-warning transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <span>{pick({ zh: '处理', en: 'Review' })}</span>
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
                      <button
                        type="button"
                        data-delegation-secondary-action="true"
                        data-testid={`live-delegation-peek-${item.id}`}
                        onClick={() => {
                          onPeekDelegation?.(item);
                        }}
                        className="ello-press inline-flex h-6 cursor-pointer items-center gap-1 rounded-sm border border-border bg-paper px-2 text-2xs font-medium whitespace-nowrap text-foreground shadow-sm transition-colors hover:bg-paper-inset focus-visible:outline-2 focus-visible:outline-ring"
                      >
                        <Columns2 aria-hidden="true" className="size-3" />
                        <span>
                          {pick({ zh: '分屏围观', en: 'Peek split' })}
                        </span>
                      </button>
                      <button
                        type="button"
                        data-delegation-secondary-action="true"
                        data-testid={`live-delegation-jump-${item.id}`}
                        aria-label={openFullLabel}
                        title={openFullLabel}
                        onClick={() => {
                          onOpenFullSession?.(item);
                        }}
                        className="ello-press inline-grid size-6 cursor-pointer place-items-center rounded-sm border border-border bg-paper text-muted-foreground transition-colors hover:bg-paper-inset hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                      >
                        <ArrowUpRight aria-hidden="true" className="size-3" />
                      </button>
                    </div>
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
                  </>
                )}
              </div>
            </li>
          );
        })}
      </ul>
    </div>
  );
}
