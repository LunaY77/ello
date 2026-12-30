import { ListChecks } from 'lucide-react';
import { useMemo, useState } from 'react';

import {
  groupWorkItemsByStatus,
  TASK_STATUS_ORDER,
} from './bot-overview-helpers';
import type {
  BotOverviewItemStatusFilter,
  BotOverviewTaskStatus,
  BotOverviewWorkItem,
} from './bot-overview-types';

import { BotItemStatusIcon } from '@/components/status';
import { RelativeTime } from '@/components/time';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface BotOverviewItemsTabProps {
  readonly items: readonly BotOverviewWorkItem[];
  /** 确定性基准时间（Storybook 与单测传入）。 */
  readonly now?: number;
  /** 是否显示状态筛选条（实时容器页开启，静态演示页默认关闭）。 */
  readonly showStatusFilter?: boolean;
  /** 受控状态筛选值；未传时由组件内部管理，默认 `'all'`。 */
  readonly statusFilter?: BotOverviewItemStatusFilter;
  readonly onStatusFilterChange?: (next: BotOverviewItemStatusFilter) => void;
  /** 点击任意任务行仅打开对应「一叠」详情，绝不直接变更任务状态。 */
  readonly onOpenItem?: (itemId: string) => void;
}

const FILTER_OPTIONS: readonly BotOverviewItemStatusFilter[] = [
  'all',
  ...TASK_STATUS_ORDER,
];

/**
 * Bot 概览页「任务」切页：
 * - 按 `等你处理 / 进行中 / 等待中 / 已完成` 四组固定顺序分区展示；
 * - 可选提供按状态筛选条；
 * - 点击任意行仅触发 `onOpenItem(itemId)` 打开全局唯一一叠，不直接修改任务状态、不暴露内部编号。
 */
export function BotOverviewItemsTab({
  items,
  now,
  showStatusFilter = false,
  statusFilter: controlledFilter,
  onStatusFilterChange,
  onOpenItem,
}: BotOverviewItemsTabProps) {
  const { pick } = useI18n();
  const [uncontrolledFilter, setUncontrolledFilter] =
    useState<BotOverviewItemStatusFilter>('all');

  const activeFilter = controlledFilter ?? uncontrolledFilter;

  const setFilter = (next: BotOverviewItemStatusFilter) => {
    if (controlledFilter === undefined) {
      setUncontrolledFilter(next);
    }
    onStatusFilterChange?.(next);
  };

  const countsByStatus = useMemo(() => {
    const counts: Record<BotOverviewTaskStatus, number> = {
      needs_you: 0,
      in_progress: 0,
      waiting: 0,
      done: 0,
      cancelled: 0,
    };
    for (const item of items) {
      counts[item.status] += 1;
    }
    return counts;
  }, [items]);

  const filteredItems = useMemo(
    () =>
      activeFilter === 'all'
        ? items
        : items.filter((item) => item.status === activeFilter),
    [activeFilter, items],
  );

  const grouped = useMemo(
    () => groupWorkItemsByStatus(filteredItems),
    [filteredItems],
  );

  const statusHeading = (status: BotOverviewTaskStatus): string => {
    switch (status) {
      case 'needs_you':
        return pick({ zh: '等你处理', en: 'Needs you' });
      case 'in_progress':
        return pick({ zh: '进行中', en: 'In progress' });
      case 'waiting':
        return pick({ zh: '等待中', en: 'Waiting' });
      case 'done':
        return pick({ zh: '已完成', en: 'Done' });
      case 'cancelled':
        return pick({ zh: '已取消', en: 'Cancelled' });
    }
  };

  const filterLabel = (filter: BotOverviewItemStatusFilter): string =>
    filter === 'all' ? pick({ zh: '全部', en: 'All' }) : statusHeading(filter);

  if (items.length === 0) {
    return (
      <div
        data-testid="bot-overview-items-empty"
        className="flex flex-col items-center justify-center rounded-[var(--radius-paper)] bg-paper px-6 py-12 text-center shadow-[var(--paper-lift)]"
      >
        <ListChecks
          aria-hidden="true"
          className="mb-2.5 size-6 text-muted-foreground"
        />
        <p className="text-sm font-medium text-foreground">
          {pick({ zh: '暂无任务', en: 'No items yet' })}
        </p>
      </div>
    );
  }

  return (
    <div data-testid="bot-overview-items-list" className="flex flex-col gap-5">
      {showStatusFilter ? (
        <div
          role="group"
          aria-label={pick({
            zh: '按状态筛选任务',
            en: 'Filter items by status',
          })}
          data-testid="bot-overview-items-filter-bar"
          className="flex flex-wrap items-center gap-1.5"
        >
          {FILTER_OPTIONS.map((option) => {
            const count =
              option === 'all' ? items.length : countsByStatus[option];
            const selected = activeFilter === option;
            return (
              <button
                key={option}
                type="button"
                data-testid={`bot-overview-items-filter-${option}`}
                aria-pressed={selected}
                onClick={() => {
                  setFilter(option);
                }}
                className={cn(
                  'ello-press inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-[var(--radius-lg)] px-2.5 text-xs font-medium transition-[background-color,color,box-shadow] duration-[120ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                  selected
                    ? 'bg-foreground/[0.09] text-foreground dark:bg-foreground/[0.12]'
                    : 'bg-paper text-muted-foreground shadow-[var(--paper-lift)] hover:text-foreground',
                )}
              >
                <span>{filterLabel(option)}</span>
                <span className="text-2xs text-muted-foreground tabular-nums">
                  {count}
                </span>
              </button>
            );
          })}
        </div>
      ) : null}

      {grouped.length === 0 ? (
        <div
          data-testid="bot-overview-items-filter-empty"
          className="flex flex-col items-center justify-center gap-2 rounded-[var(--radius-paper)] bg-paper px-6 py-10 text-center shadow-[var(--paper-lift)]"
        >
          <p className="text-sm text-muted-foreground">
            {pick({ zh: '当前状态下没有任务', en: 'No items in this status' })}
          </p>
          <button
            type="button"
            onClick={() => {
              setFilter('all');
            }}
            className="ello-press cursor-pointer rounded-[var(--radius-md)] bg-secondary px-3 py-1.5 text-xs font-medium text-secondary-foreground hover:bg-accent"
          >
            {pick({ zh: '显示全部', en: 'Show all' })}
          </button>
        </div>
      ) : (
        grouped.map(({ status, items: groupItems }) => {
          const isNeedsYou = status === 'needs_you';
          const isDone = status === 'done';

          return (
            <section
              key={status}
              data-status-group={status}
              className="flex flex-col gap-0.5"
            >
              <h2
                className={cn(
                  'flex items-center gap-1.5 px-2.5 pb-1 text-xs',
                  isNeedsYou
                    ? 'font-semibold text-warning'
                    : 'font-medium text-muted-foreground',
                )}
              >
                <span>{statusHeading(status)}</span>
                <span className="tabular-nums">{groupItems.length}</span>
              </h2>

              {groupItems.map((item) => {
                const trimmedTitle = item.title.trim();
                const sessionLabel = item.sessionTitle?.trim() || null;
                const questionLabel =
                  isNeedsYou &&
                  item.pendingQuestionTitle?.trim() &&
                  item.pendingQuestionTitle.trim() !== trimmedTitle
                    ? item.pendingQuestionTitle.trim()
                    : null;
                const showSessionLabel =
                  Boolean(sessionLabel) &&
                  !(questionLabel && sessionLabel === trimmedTitle);
                const hasSubtitle = showSessionLabel || Boolean(questionLabel);

                return (
                  <button
                    key={item.id}
                    type="button"
                    data-testid={`bot-overview-item-row-${item.id}`}
                    onClick={() => {
                      onOpenItem?.(item.id);
                    }}
                    className="flex w-full cursor-pointer items-center gap-3 rounded-[var(--radius-lg)] px-2.5 py-2 text-left transition-[background-color] duration-[var(--duration-row)] ease-[var(--ease-row)] outline-none hover:bg-foreground/[0.05] focus-visible:ring-2 focus-visible:ring-ring"
                  >
                    <span
                      aria-hidden="true"
                      className="grid size-6 shrink-0 place-items-center rounded-[var(--radius-sm)] bg-foreground/[0.06]"
                    >
                      <BotItemStatusIcon
                        status={
                          item.status === 'cancelled' ? 'canceled' : item.status
                        }
                      />
                    </span>

                    <span className="min-w-0 flex-1">
                      <span
                        className={cn(
                          'block truncate text-sm',
                          item.status === 'cancelled'
                            ? 'font-normal text-muted-foreground'
                            : isDone
                              ? 'font-normal text-foreground'
                              : 'font-[550] text-foreground',
                        )}
                      >
                        {item.title}
                      </span>
                      {hasSubtitle ? (
                        <span className="block truncate text-xs text-muted-foreground">
                          {showSessionLabel ? (
                            <span>{sessionLabel}</span>
                          ) : null}
                          {showSessionLabel && questionLabel ? (
                            <span aria-hidden="true"> · </span>
                          ) : null}
                          {questionLabel ? (
                            <span className="text-warning">
                              {questionLabel}
                            </span>
                          ) : null}
                        </span>
                      ) : null}
                    </span>

                    <RelativeTime
                      value={item.updatedAt}
                      mode="ago"
                      now={now}
                      className="shrink-0 text-xs text-muted-foreground tabular-nums"
                    />
                  </button>
                );
              })}
            </section>
          );
        })
      )}
    </div>
  );
}
