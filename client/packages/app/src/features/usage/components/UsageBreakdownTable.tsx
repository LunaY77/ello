import { useMemo } from 'react';

import type {
  UsageBotItem,
  UsageBreakdownTab,
  UsageModelItem,
  UsageSectionDailyPoint,
  UsageTrendMetric,
} from './usage-section-types';
import {
  computeBarWidthPercent,
  computeSafeShare,
  formatShare,
  formatTokenCount,
  formatUsd,
  sanitizeBotDisplayName,
  sanitizeNonNegativeInt,
  sanitizeUsageAvatarRef,
  usageBotRankFill,
  usageHarnessColor,
} from './usage-view-helpers';

import { BotAvatar } from '@/components/bot-avatar';
import { useChromeI18n } from '@/components/layouts/chrome';
import { cn } from '@/utils/cn';

export interface UsageBreakdownTableProps {
  readonly byModel: readonly UsageModelItem[];
  readonly byBot: readonly UsageBotItem[];
  readonly daily: readonly UsageSectionDailyPoint[];
  readonly netSpendUsd: number;
  readonly totalTokens: number;
  readonly metric: UsageTrendMetric;
  readonly breakdownTab: UsageBreakdownTab;
  readonly onBreakdownTabChange: (tab: UsageBreakdownTab) => void;
}

/**
 * 统一明细清单卡（单卡三切换：`按 Bot | 按模型 | 按日`）：
 * - 按 Bot（默认）：展示头像 + 纯名（零 `@` 前缀）+ 运行次数 + 费用 / Tokens 与比例条；
 * - 按模型：展示引擎色点 + 模型名（超长省略）+ 估算费用 / 占比 / Tokens；
 * - 按日：按日期倒序展示每日费用、占比与 Tokens。
 */
export function UsageBreakdownTable({
  byModel,
  byBot,
  daily,
  netSpendUsd,
  totalTokens,
  metric,
  breakdownTab,
  onBreakdownTabChange,
}: UsageBreakdownTableProps) {
  const { locale, t, pick } = useChromeI18n();
  const isCost = metric === 'cost';

  const sortedBots = useMemo(
    () =>
      [...byBot].sort((a, b) => {
        if (isCost && b.costUsd !== a.costUsd) {
          return b.costUsd - a.costUsd;
        }
        return b.totalTokens - a.totalTokens;
      }),
    [byBot, isCost],
  );

  const sortedModels = useMemo(
    () =>
      [...byModel].sort((a, b) => {
        if (isCost && b.costUsd !== a.costUsd) {
          return b.costUsd - a.costUsd;
        }
        return b.totalTokens - a.totalTokens;
      }),
    [byModel, isCost],
  );

  const dailyDesc = useMemo(() => [...daily].reverse(), [daily]);

  const hasModelRows = sortedModels.length > 0;
  const activeTab: UsageBreakdownTab =
    breakdownTab === 'model' && !hasModelRows ? 'day' : breakdownTab;

  const cardTitle =
    activeTab === 'bot'
      ? pick({ zh: '按 Bot 明细', en: 'By bot' })
      : activeTab === 'model'
        ? pick({ zh: '按模型明细', en: 'By model' })
        : pick({ zh: '按日明细', en: 'By day' });

  return (
    <section
      aria-label={cardTitle}
      data-testid="usage-breakdown-card"
      className="flex min-w-0 flex-col rounded-[var(--radius-lg)] border border-[var(--usage-inset-border)] bg-paper-inset px-[15px] py-[13px]"
    >
      <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <h2 className="truncate text-sm font-semibold text-foreground">
            {cardTitle}
          </h2>
          {activeTab === 'bot' && sortedBots.length > 0 ? (
            <span
              data-testid="usage-breakdown-bot-count"
              className="inline-flex h-5 shrink-0 items-center rounded-[var(--radius-sm)] border border-[var(--usage-inset-border)] bg-paper px-1.5 font-mono text-2xs text-muted-foreground tabular-nums"
            >
              {pick({
                zh: `${sortedBots.length} 位`,
                en: `${sortedBots.length}`,
              })}
            </span>
          ) : null}
        </div>
        <div
          role="group"
          aria-label={t('usage.breakdown')}
          className="inline-flex h-[23px] shrink-0 items-center rounded-[var(--radius-sm)] border border-[var(--usage-inset-border)] bg-[var(--usage-seg-bg)] p-[2px]"
        >
          <button
            type="button"
            data-testid="usage-breakdown-bot"
            aria-pressed={activeTab === 'bot'}
            onClick={() => {
              onBreakdownTabChange('bot');
            }}
            className={cn(
              'ello-press-subtle inline-flex h-[17px] items-center rounded-[var(--radius-xs)] px-[7px] text-2xs font-medium transition-colors duration-[120ms]',
              activeTab === 'bot'
                ? 'bg-paper text-foreground shadow-sm'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            {pick({ zh: '按 Bot', en: 'By bot' })}
          </button>
          {hasModelRows ? (
            <button
              type="button"
              data-testid="usage-breakdown-model"
              aria-pressed={activeTab === 'model'}
              onClick={() => {
                onBreakdownTabChange('model');
              }}
              className={cn(
                'ello-press-subtle inline-flex h-[17px] items-center rounded-[var(--radius-xs)] px-[7px] text-2xs font-medium transition-colors duration-[120ms]',
                activeTab === 'model'
                  ? 'bg-paper text-foreground shadow-sm'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              {t('usage.breakdownModel')}
            </button>
          ) : null}
          <button
            type="button"
            data-testid="usage-breakdown-day"
            aria-pressed={activeTab === 'day'}
            onClick={() => {
              onBreakdownTabChange('day');
            }}
            className={cn(
              'ello-press-subtle inline-flex h-[17px] items-center rounded-[var(--radius-xs)] px-[7px] text-2xs font-medium transition-colors duration-[120ms]',
              activeTab === 'day'
                ? 'bg-paper text-foreground shadow-sm'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            {t('usage.breakdownDay')}
          </button>
        </div>
      </div>

      {activeTab === 'bot' ? (
        sortedBots.length === 0 ? (
          <p className="py-4 text-xs text-muted-foreground">
            {pick({ zh: '暂无 Bot 归因数据', en: 'No bot attribution data' })}
          </p>
        ) : (
          <div
            data-testid="usage-breakdown-bot-list"
            className="flex min-w-0 flex-col gap-2.5 pb-3"
          >
            {sortedBots.map((bot, idx) => {
              const pureName = sanitizeBotDisplayName(bot.botName, bot.botId);
              const share = isCost
                ? computeSafeShare(bot.costUsd, netSpendUsd)
                : computeSafeShare(bot.totalTokens, totalTokens);
              const widthPct = computeBarWidthPercent(share, 3);
              const safeRuns = sanitizeNonNegativeInt(bot.runs);
              const safeSessions = sanitizeNonNegativeInt(bot.sessions);
              const activityCountLabel =
                safeRuns > 0
                  ? locale === 'en'
                    ? `${safeRuns} runs`
                    : `${safeRuns} 次运行`
                  : locale === 'en'
                    ? `${safeSessions} sess`
                    : `${safeSessions} 次`;

              return (
                <div
                  key={bot.botId}
                  data-testid={`usage-bot-row-${bot.botId}`}
                  className="flex min-w-0 flex-col gap-1"
                >
                  <div className="flex min-w-0 items-center gap-[7px] text-xs">
                    <BotAvatar
                      botId={bot.botId}
                      avatar={sanitizeUsageAvatarRef(bot.avatar)}
                      name={pureName}
                      size="xs"
                    />
                    <span
                      title={pureName}
                      className="min-w-0 truncate font-medium text-foreground"
                    >
                      {pureName}
                    </span>
                    <span className="shrink-0 text-2xs text-muted-foreground tabular-nums">
                      {activityCountLabel}
                    </span>
                    <div className="ml-auto flex shrink-0 items-baseline gap-2 font-mono text-2xs tabular-nums">
                      <span className="font-medium text-foreground">
                        {formatUsd(bot.costUsd)}
                      </span>
                      <span className="text-muted-foreground">
                        {formatTokenCount(bot.totalTokens)}
                      </span>
                    </div>
                  </div>
                  <div className="h-[3.5px] w-full overflow-hidden rounded-full bg-[var(--usage-track-bg)]">
                    <div
                      style={{
                        transform: `scaleX(${(widthPct / 100).toFixed(4)})`,
                        backgroundColor: usageBotRankFill(idx),
                      }}
                      className="h-full w-full origin-left rounded-full transition-transform duration-[220ms] ease-[var(--ease-out)] motion-reduce:transition-none"
                    />
                  </div>
                </div>
              );
            })}
          </div>
        )
      ) : activeTab === 'model' && sortedModels.length === 0 ? (
        <p className="py-4 text-xs text-muted-foreground">
          {pick({ zh: '暂无模型分解数据', en: 'No model breakdown data' })}
        </p>
      ) : activeTab === 'day' && dailyDesc.length === 0 ? (
        <p className="py-4 text-xs text-muted-foreground">
          {pick({ zh: '暂无按日明细数据', en: 'No daily breakdown data' })}
        </p>
      ) : (
        <div
          tabIndex={0}
          data-testid="usage-breakdown-table-scroll"
          className="max-h-[420px] min-w-0 overflow-x-auto overflow-y-auto overscroll-contain pb-3 focus-visible:rounded-[var(--radius-sm)] focus-visible:outline-2 focus-visible:outline-ring"
        >
          <table className="w-full table-fixed border-collapse text-left text-xs">
            <thead className="sticky top-0 z-10 bg-paper-inset">
              <tr className="text-2xs text-muted-foreground">
                <th className="w-[24px] bg-paper-inset pr-1.5 pb-[7px] font-medium shadow-[inset_0_-1px_0_var(--usage-inset-border)]">
                  #
                </th>
                <th className="bg-paper-inset pr-2 pb-[7px] font-medium shadow-[inset_0_-1px_0_var(--usage-inset-border)]">
                  {activeTab === 'model'
                    ? t('usage.colModel')
                    : t('usage.colDay')}
                </th>
                <th className="w-[74px] bg-paper-inset pb-[7px] pl-2 text-right font-medium shadow-[inset_0_-1px_0_var(--usage-inset-border)]">
                  {pick({ zh: '参考费用', en: 'Est. cost' })}
                </th>
                <th className="w-[54px] bg-paper-inset pb-[7px] pl-2 text-right font-medium shadow-[inset_0_-1px_0_var(--usage-inset-border)]">
                  {t('usage.colShare')}
                </th>
                <th className="w-[62px] bg-paper-inset pb-[7px] pl-2 text-right font-medium shadow-[inset_0_-1px_0_var(--usage-inset-border)]">
                  {t('usage.colTokens')}
                </th>
              </tr>
            </thead>
            <tbody>
              {activeTab === 'model'
                ? sortedModels.map((row, idx) => {
                    const share = isCost
                      ? computeSafeShare(row.costUsd, netSpendUsd)
                      : computeSafeShare(row.totalTokens, totalTokens);
                    const widthPct = computeBarWidthPercent(share, 3);
                    const accent = usageHarnessColor(row.harness);

                    return (
                      <tr
                        key={row.id}
                        className="border-b border-[var(--usage-inset-border)]/65 last:border-b-0"
                      >
                        <td className="py-[7px] pr-1.5 align-top font-mono text-2xs text-muted-foreground tabular-nums">
                          {idx + 1}
                        </td>
                        <td className="min-w-0 py-[7px] pr-2 align-top">
                          <div className="flex min-w-0 items-center gap-1.5">
                            <span
                              aria-hidden="true"
                              style={{ backgroundColor: accent }}
                              className="size-[6px] shrink-0 rounded-full"
                            />
                            <span
                              title={row.model}
                              className="min-w-0 truncate font-mono text-2xs text-foreground"
                            >
                              {row.model}
                            </span>
                          </div>
                          <div className="mt-1 h-[2.5px] w-full max-w-[180px] overflow-hidden rounded-full bg-[var(--usage-track-bg)]">
                            <div
                              style={{
                                transform: `scaleX(${(widthPct / 100).toFixed(4)})`,
                                backgroundColor: accent,
                              }}
                              className="h-full w-full origin-left rounded-full transition-transform duration-[220ms] ease-[var(--ease-out)] motion-reduce:transition-none"
                            />
                          </div>
                        </td>
                        <td className="py-[7px] pl-2 text-right align-top font-mono text-2xs tabular-nums">
                          {row.unpriced ? (
                            <span className="text-muted-foreground">
                              {t('usage.unpriced')}
                            </span>
                          ) : (
                            <span className="font-medium text-foreground">
                              {formatUsd(row.costUsd)}
                            </span>
                          )}
                        </td>
                        <td className="py-[7px] pl-2 text-right align-top font-mono text-2xs text-muted-foreground tabular-nums">
                          {row.unpriced && isCost ? '—' : formatShare(share)}
                        </td>
                        <td className="py-[7px] pl-2 text-right align-top font-mono text-2xs text-muted-foreground tabular-nums">
                          {formatTokenCount(row.totalTokens)}
                        </td>
                      </tr>
                    );
                  })
                : dailyDesc.map((day, idx) => {
                    const share = isCost
                      ? computeSafeShare(day.costUsd, netSpendUsd)
                      : computeSafeShare(day.tokens, totalTokens);
                    const widthPct = computeBarWidthPercent(share, 3);

                    return (
                      <tr
                        key={day.date}
                        className="border-b border-[var(--usage-inset-border)]/65 last:border-b-0"
                      >
                        <td className="py-[7px] pr-1.5 align-top font-mono text-2xs text-muted-foreground tabular-nums">
                          {idx + 1}
                        </td>
                        <td className="min-w-0 py-[7px] pr-2 align-top">
                          <div className="truncate font-mono text-2xs text-foreground">
                            {day.date}
                          </div>
                          <div className="mt-1 h-[2.5px] w-full max-w-[180px] overflow-hidden rounded-full bg-[var(--usage-track-bg)]">
                            <div
                              style={{
                                transform: `scaleX(${(widthPct / 100).toFixed(4)})`,
                                backgroundColor: 'var(--primary)',
                              }}
                              className="h-full w-full origin-left rounded-full transition-transform duration-[220ms] ease-[var(--ease-out)] motion-reduce:transition-none"
                            />
                          </div>
                        </td>
                        <td className="py-[7px] pl-2 text-right align-top font-mono text-2xs font-medium text-foreground tabular-nums">
                          {formatUsd(day.costUsd)}
                        </td>
                        <td className="py-[7px] pl-2 text-right align-top font-mono text-2xs text-muted-foreground tabular-nums">
                          {formatShare(share)}
                        </td>
                        <td className="py-[7px] pl-2 text-right align-top font-mono text-2xs text-muted-foreground tabular-nums">
                          {formatTokenCount(day.tokens)}
                        </td>
                      </tr>
                    );
                  })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
