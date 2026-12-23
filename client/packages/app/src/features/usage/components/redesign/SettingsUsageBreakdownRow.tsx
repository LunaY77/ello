import { useMemo } from 'react';

import {
  computeBarWidthPercent,
  computeSafeShare,
  formatShare,
  formatTokenCount,
  formatUsd,
  sanitizeBotDisplayName,
  sanitizeNonNegativeInt,
  settingsUsageBotRankFill,
  settingsUsageHarnessColor,
} from './settings-usage-helpers';
import type {
  SettingsUsageBotItem,
  SettingsUsageBreakdownTab,
  SettingsUsageDailyPoint,
  SettingsUsageModelItem,
  SettingsUsageTrendMetric,
} from './settings-usage-types';

import { BotAvatar } from '@/components/bot-avatar';
import { useRedesignI18n } from '@/components/layouts/redesign';
import { cn } from '@/utils/cn';

export interface SettingsUsageBreakdownRowProps {
  readonly byModel: readonly SettingsUsageModelItem[];
  readonly byBot: readonly SettingsUsageBotItem[];
  readonly daily: readonly SettingsUsageDailyPoint[];
  readonly netSpendUsd: number;
  readonly totalTokens: number;
  readonly metric: SettingsUsageTrendMetric;
  readonly breakdownTab: SettingsUsageBreakdownTab;
  readonly onBreakdownTabChange: (tab: SettingsUsageBreakdownTab) => void;
}

/**
 * 第 3 层双栏分解卡：
 * - 左卡：按模型分解（`by_model`）与按日分解（`daily_series` 倒序）切换；
 *   若旧后端未返回 `by_model` 自动退让展示按日，绝不把 `by_bot` 填进模型列；长模型名优雅截断零溢出。
 * - 右卡：按 Bot 分解（`by_bot`），展示 `18px` 头像 + 纯名（零 `@`）+ 运行次数 + 费用/Tokens 与中性比例条。
 */
export function SettingsUsageBreakdownRow({
  byModel,
  byBot,
  daily,
  netSpendUsd,
  totalTokens,
  metric,
  breakdownTab,
  onBreakdownTabChange,
}: SettingsUsageBreakdownRowProps) {
  const { locale, t, pick } = useRedesignI18n();
  const isCost = metric === 'cost';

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

  const dailyDesc = useMemo(() => [...daily].reverse(), [daily]);

  const hasModelRows = sortedModels.length > 0;
  const activeTab: SettingsUsageBreakdownTab =
    breakdownTab === 'model' && !hasModelRows ? 'day' : breakdownTab;

  const modelCardTitle =
    activeTab === 'model'
      ? pick({ zh: '按模型分解', en: 'By model' })
      : pick({ zh: '按日分解', en: 'By day' });
  const botCardTitle = pick({ zh: '按 Bot 分解', en: 'By bot' });
  const activeBotCountLabel =
    locale === 'en'
      ? `${sortedBots.length} active ${sortedBots.length === 1 ? 'bot' : 'bots'}`
      : `${sortedBots.length} 个活跃 Bot`;

  return (
    <div className="grid grid-cols-1 gap-2.5 @[780px]/usage-page:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
      {/* 左卡：按模型 / 按日分解 */}
      <section
        aria-label={modelCardTitle}
        data-testid="settings-usage-model-card"
        className="flex min-w-0 flex-col rounded-[11px] border border-[var(--usage-inset-border)] bg-paper-inset px-[15px] py-[13px]"
      >
        <div className="mb-2.5 flex items-center justify-between gap-2">
          <h2 className="truncate text-[12.5px] font-semibold text-foreground">
            {modelCardTitle}
          </h2>
          {hasModelRows ? (
            <div
              role="group"
              aria-label={t('usage.breakdown')}
              className="inline-flex h-[23px] shrink-0 items-center rounded-[6px] border border-[var(--usage-inset-border)] bg-[var(--usage-seg-bg)] p-[2px]"
            >
              <button
                type="button"
                data-testid="settings-usage-breakdown-model"
                aria-pressed={activeTab === 'model'}
                onClick={() => {
                  onBreakdownTabChange('model');
                }}
                className={cn(
                  'ello-press-subtle inline-flex h-[17px] items-center rounded-[4px] px-[7px] text-[11px] font-medium transition-colors duration-[120ms]',
                  activeTab === 'model'
                    ? 'bg-paper text-foreground shadow-sm'
                    : 'text-muted-foreground hover:text-foreground',
                )}
              >
                {t('usage.breakdownModel')}
              </button>
              <button
                type="button"
                data-testid="settings-usage-breakdown-day"
                aria-pressed={activeTab === 'day'}
                onClick={() => {
                  onBreakdownTabChange('day');
                }}
                className={cn(
                  'ello-press-subtle inline-flex h-[17px] items-center rounded-[4px] px-[7px] text-[11px] font-medium transition-colors duration-[120ms]',
                  activeTab === 'day'
                    ? 'bg-paper text-foreground shadow-sm'
                    : 'text-muted-foreground hover:text-foreground',
                )}
              >
                {t('usage.breakdownDay')}
              </button>
            </div>
          ) : null}
        </div>

        {activeTab === 'model' && sortedModels.length === 0 ? (
          <p className="py-4 text-[12px] text-muted-foreground">
            {pick({ zh: '暂无模型分解数据', en: 'No model breakdown data' })}
          </p>
        ) : activeTab === 'day' && dailyDesc.length === 0 ? (
          <p className="py-4 text-[12px] text-muted-foreground">
            {pick({ zh: '暂无按日明细数据', en: 'No daily breakdown data' })}
          </p>
        ) : (
          <div
            tabIndex={0}
            data-testid="settings-usage-breakdown-table-scroll"
            className="max-h-[280px] min-w-0 overflow-x-auto overflow-y-auto overscroll-contain focus-visible:rounded-[6px] focus-visible:outline-2 focus-visible:outline-ring"
          >
            <table className="w-full table-fixed border-collapse text-left text-[12px]">
              <thead className="sticky top-0 z-10 bg-paper-inset">
                <tr className="text-[11px] text-muted-foreground">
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
                      const accent = settingsUsageHarnessColor(row.harness);

                      return (
                        <tr
                          key={row.id}
                          className="border-b border-[var(--usage-inset-border)]/65 last:border-b-0"
                        >
                          <td className="py-[7px] pr-1.5 align-top font-mono text-[11.5px] text-muted-foreground tabular-nums">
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
                                className="min-w-0 truncate font-mono text-[11.5px] text-foreground"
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
                          <td className="py-[7px] pl-2 text-right align-top font-mono text-[11.5px] tabular-nums">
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
                          <td className="py-[7px] pl-2 text-right align-top font-mono text-[11.5px] text-muted-foreground tabular-nums">
                            {row.unpriced && isCost ? '—' : formatShare(share)}
                          </td>
                          <td className="py-[7px] pl-2 text-right align-top font-mono text-[11.5px] text-muted-foreground tabular-nums">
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
                          <td className="py-[7px] pr-1.5 align-top font-mono text-[11.5px] text-muted-foreground tabular-nums">
                            {idx + 1}
                          </td>
                          <td className="min-w-0 py-[7px] pr-2 align-top">
                            <div className="truncate font-mono text-[11.5px] text-foreground">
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
                          <td className="py-[7px] pl-2 text-right align-top font-mono text-[11.5px] font-medium text-foreground tabular-nums">
                            {formatUsd(day.costUsd)}
                          </td>
                          <td className="py-[7px] pl-2 text-right align-top font-mono text-[11.5px] text-muted-foreground tabular-nums">
                            {formatShare(share)}
                          </td>
                          <td className="py-[7px] pl-2 text-right align-top font-mono text-[11.5px] text-muted-foreground tabular-nums">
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

      {/* 右卡：按 Bot 分解 */}
      <section
        aria-label={botCardTitle}
        data-testid="settings-usage-bot-card"
        className="flex min-w-0 flex-col rounded-[11px] border border-[var(--usage-inset-border)] bg-paper-inset px-[15px] py-[13px]"
      >
        <div className="mb-2.5 flex items-baseline justify-between gap-2">
          <h2 className="truncate text-[12.5px] font-semibold text-foreground">
            {botCardTitle}
          </h2>
          <span className="shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums">
            {activeBotCountLabel}
          </span>
        </div>

        {sortedBots.length === 0 ? (
          <p className="py-4 text-[12px] text-muted-foreground">
            {pick({ zh: '暂无 Bot 归因数据', en: 'No bot attribution data' })}
          </p>
        ) : (
          <div className="flex flex-col gap-[9px]">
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
                  data-testid={`settings-usage-bot-row-${bot.botId}`}
                  className="flex min-w-0 flex-col gap-1"
                >
                  <div className="flex min-w-0 items-center gap-[7px] text-[12px]">
                    <BotAvatar
                      botId={bot.botId}
                      avatar={bot.avatar}
                      name={pureName}
                      size="xs"
                    />
                    <span
                      title={pureName}
                      className="min-w-0 truncate font-medium text-foreground"
                    >
                      {pureName}
                    </span>
                    <span className="shrink-0 text-[11px] text-muted-foreground tabular-nums">
                      {activityCountLabel}
                    </span>
                    <div className="ml-auto flex shrink-0 items-baseline gap-2 font-mono text-[11.5px] tabular-nums">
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
                        backgroundColor: settingsUsageBotRankFill(idx),
                      }}
                      className="h-full w-full origin-left rounded-full transition-transform duration-[220ms] ease-[var(--ease-out)] motion-reduce:transition-none"
                    />
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>
    </div>
  );
}
