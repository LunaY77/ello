import {
  useLiveUsage,
  type UseLiveUsageOptions,
} from '../model/use-live-usage';

import { UsageSection } from './UsageSection';

/** `LiveUsageSection` 组件属性。 */
export interface LiveUsageSectionProps extends UseLiveUsageOptions {
  /** 是否嵌入在设置纸面外壳中（`true` 时直接铺满外层 `--paper` 纸面）。 */
  readonly embeddedInShell?: boolean;
  readonly className?: string;
}

/**
 * 接线真实 Go 控制面 `GET /v1/usage` 的宽屏用量分析分区。
 *
 * 自动消费 `useLiveUsage` 提供的多维筛选查询、Bot 头像聚合、加载骨架、空态与错误重试状态，
 * 可直接嵌入设置页纸面或独立挂载使用。
 */
export function LiveUsageSection({
  defaultWindow,
  defaultBotFilter,
  defaultHarnessFilter,
  defaultTrendMetric,
  defaultBreakdownTab,
  enabled,
  embeddedInShell = false,
  className,
}: LiveUsageSectionProps) {
  const live = useLiveUsage({
    defaultWindow,
    defaultBotFilter,
    defaultHarnessFilter,
    defaultTrendMetric,
    defaultBreakdownTab,
    enabled,
  });

  return (
    <UsageSection
      report={live.report}
      bots={live.bots}
      window={live.window}
      onWindowChange={live.setWindow}
      botFilter={live.botFilter}
      onBotFilterChange={live.setBotFilter}
      harnessFilter={live.harnessFilter}
      onHarnessFilterChange={live.setHarnessFilter}
      trendMetric={live.trendMetric}
      onTrendMetricChange={live.setTrendMetric}
      breakdownTab={live.breakdownTab}
      onBreakdownTabChange={live.setBreakdownTab}
      loading={live.loading}
      refreshing={live.refreshing}
      error={live.error}
      onRefresh={live.refresh}
      onRetry={live.retry}
      onResetFilters={live.resetFilters}
      embeddedInShell={embeddedInShell}
      className={className}
    />
  );
}
