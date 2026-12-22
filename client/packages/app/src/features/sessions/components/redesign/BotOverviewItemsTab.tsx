import { ListChecks } from 'lucide-react';
import { useMemo } from 'react';

import { groupWorkItemsByStatus } from './bot-overview-helpers';
import type {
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
  /** 点击任意任务行仅打开对应「一叠」详情，绝不直接变更任务状态。 */
  readonly onOpenItem?: (itemId: string) => void;
}

/**
 * Bot 概览页「任务」切页：
 * - 按 `等你处理 / 进行中 / 等待中 / 已完成` 四组固定顺序分区展示；
 * - 严格遵守 DESIGN.md 红线：点击任意行仅触发 `onOpenItem(itemId)`，不直接修改任务状态、不暴露任务编号。
 */
export function BotOverviewItemsTab({
  items,
  now,
  onOpenItem,
}: BotOverviewItemsTabProps) {
  const { pick } = useI18n();

  const grouped = useMemo(() => groupWorkItemsByStatus(items), [items]);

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
    }
  };

  if (grouped.length === 0) {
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
      {grouped.map(({ status, items: groupItems }) => {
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
                    <BotItemStatusIcon status={item.status} />
                  </span>

                  <span className="min-w-0 flex-1">
                    <span
                      className={cn(
                        'block truncate text-sm text-foreground',
                        isDone ? 'font-normal' : 'font-[550]',
                      )}
                    >
                      {item.title}
                    </span>
                    {hasSubtitle ? (
                      <span className="block truncate text-xs text-muted-foreground">
                        {showSessionLabel ? <span>{sessionLabel}</span> : null}
                        {showSessionLabel && questionLabel ? (
                          <span aria-hidden="true"> · </span>
                        ) : null}
                        {questionLabel ? (
                          <span className="text-warning">{questionLabel}</span>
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
      })}
    </div>
  );
}
