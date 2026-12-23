import type { CSSProperties } from 'react';

import type { RedesignSettingsTabId } from '@/components/layouts/redesign';
import type { HarnessId, UsageReportWithModels, UsageWindow } from '@/lib/api';

/**
 * `11-SettingsUsage` 设置内嵌宽屏用量页类型定义（100% 对齐 `GET /v1/usage` 真值契约）。
 *
 * 严格约束：
 * - 时间窗口严格限定为后端真实 `UsageWindow` 枚举（`'24h' | '7d' | '30d' | '90d'`），绝不虚构 `all` 枚举；
 * - 全部 KPI、图表、分解表与配额限额均由 `UsageReportResponse` 真实字段映射或无损推导；
 * - 具体 Bot 名称在进入展示层前统一经 `sanitizeBotDisplayName` 清洗前导 `@`。
 */

/** 真实后端支持的时间窗口枚举（严格复用 `UsageWindow`）。 */
export type SettingsUsageWindow = UsageWindow;

/** 每日趋势与引擎/Bot 分解的指标切换维度。 */
export type SettingsUsageTrendMetric = 'cost' | 'tokens';

/** 第 3 层左卡明细表的切换页签：按模型（`by_model`）或按日（`daily_series`）。 */
export type SettingsUsageBreakdownTab = 'model' | 'day';

/** 下拉筛选器中的 Bot 选项（纯名零 `@` 前缀）。 */
export interface SettingsUsageBotOption {
  readonly id: string;
  readonly name: string;
  readonly avatar?: string | null;
}

/** 按引擎聚合汇总行（对应 `UsageReportResponse.by_harness`）。 */
export interface SettingsUsageProviderItem {
  readonly harness: HarnessId;
  readonly sessions: number;
  readonly runs: number;
  readonly costUsd: number;
  readonly costShare: number;
  readonly tokens: number;
  readonly tokenShare: number;
}

/** 每日趋势单日点（对应 `UsageReportResponse.daily_series`）。 */
export interface SettingsUsageDailyPoint {
  readonly date: string;
  readonly label: string;
  readonly sessions: number;
  readonly runs: number;
  readonly costUsd: number;
  readonly cacheSavingsUsd: number;
  readonly tokens: number;
  readonly costByHarness: Readonly<Partial<Record<HarnessId, number>>>;
  readonly tokensByHarness: Readonly<Partial<Record<HarnessId, number>>>;
}

/** 按模型分解行（对应 `UsageReportResponse.by_model`）。 */
export interface SettingsUsageModelItem {
  readonly id: string;
  readonly model: string;
  readonly harness: HarnessId;
  readonly sessions: number;
  readonly runs: number;
  readonly costUsd: number;
  readonly cacheSavingsUsd: number;
  readonly unpriced?: boolean;
  readonly inputTokens: number;
  readonly outputTokens: number;
  readonly cacheReadTokens: number;
  readonly cacheWriteTokens: number;
  readonly totalTokens: number;
}

/** 按 Bot 分解行（对应 `UsageReportResponse.by_bot`）。 */
export interface SettingsUsageBotItem {
  readonly botId: string;
  readonly botName: string;
  readonly avatar?: string | null;
  readonly sessions: number;
  readonly runs: number;
  readonly costUsd: number;
  readonly cacheSavingsUsd: number;
  readonly inputTokens: number;
  readonly outputTokens: number;
  readonly cacheReadTokens: number;
  readonly cacheWriteTokens: number;
  readonly totalTokens: number;
}

/** 44 周活跃度热力图单元格（对应 `UsageReportResponse.heatmap_days`）。 */
export interface SettingsUsageHeatmapCell {
  readonly date: string;
  readonly monthIndex: number;
  readonly weekIndex: number;
  readonly dayOfWeek: number;
  readonly level: 0 | 1 | 2 | 3 | 4;
  readonly sessions: number;
  readonly runs: number;
  readonly tokens: number;
  readonly costUsd: number;
}

/** 44 周活跃度热力图日历汇总。 */
export interface SettingsUsageActivityCalendar {
  readonly weeks: number;
  readonly activeDays: number;
  readonly currentStreak: number;
  readonly cells: readonly SettingsUsageHeatmapCell[];
}

/** 并发槽位或外部供应商订阅限额项（对应 `UsageReportResponse.limits`）。 */
export interface SettingsUsageLimitItem {
  readonly id: string;
  readonly harness: HarnessId | null;
  readonly windowLabel: string;
  readonly used: number;
  readonly limit: number;
  readonly unit: string;
  readonly usedPercent: number;
  readonly resetsIn: string;
  readonly resetsAt?: string | null;
}

/** `11-SettingsUsage` 宽屏单页完整视图模型（100% 映射 `GET /v1/usage` 真值）。 */
export interface SettingsUsageReport {
  readonly window: SettingsUsageWindow;
  readonly totalSessions: number;
  readonly totalRuns: number;
  readonly netSpendUsd: number;
  readonly cacheSavingsUsd: number;
  readonly tokens: {
    readonly input: number;
    readonly output: number;
    readonly cacheRead: number;
    readonly cacheWrite: number;
    readonly total: number;
  };
  readonly providers: readonly SettingsUsageProviderItem[];
  readonly daily: readonly SettingsUsageDailyPoint[];
  readonly byModel: readonly SettingsUsageModelItem[];
  readonly byBot: readonly SettingsUsageBotItem[];
  readonly activity: SettingsUsageActivityCalendar;
  readonly limits: readonly SettingsUsageLimitItem[];
}

/** Token 构成 4 段占比条的单项结构。 */
export interface SettingsUsageTokenMixSegment {
  readonly id: 'cacheRead' | 'input' | 'output' | 'cacheWrite';
  readonly tokens: number;
  readonly ratio: number;
  readonly widthPercent: number;
  readonly fillCssVar: string;
}

/** 缓存命中率安全计算结果。 */
export interface SettingsUsageCacheHitRate {
  /** 合法区间 `[0, 1]`，分母为 `0` 或非有限值时安全归 `0`。 */
  readonly ratio: number;
  /** 百分比数值 `[0, 100]`，分母为 `0` 时安全归 `0`。 */
  readonly percent: number;
  /** 分母（`input + cacheRead + cacheWrite`）是否大于 `0`。 */
  readonly hasDenominator: boolean;
}

/** SVG 折线/面积图单点坐标。 */
export interface SettingsUsageChartPoint {
  readonly x: number;
  readonly y: number;
}

/** SVG 折线/面积图单序列几何数据（单引擎或无引擎分桶时的总曲线）。 */
export interface SettingsUsageChartSeries {
  readonly id: string;
  readonly harness: HarnessId | null;
  readonly colorCssVar: string;
  readonly points: readonly SettingsUsageChartPoint[];
  readonly linePath: string;
  readonly areaPath: string;
}

/** SVG 悬停命中列几何区间（严格钳制于 `[padLeft, width - padRight]` 内）。 */
export interface SettingsUsageChartHitZone {
  readonly index: number;
  readonly x: number;
  readonly width: number;
}

/** SVG 折线/面积图完整几何布局输出。 */
export interface SettingsUsageChartGeometry {
  readonly width: number;
  readonly height: number;
  readonly padLeft: number;
  readonly padRight: number;
  readonly padTop: number;
  readonly padBottom: number;
  readonly usableWidth: number;
  readonly usableHeight: number;
  readonly maxVal: number;
  readonly stepX: number;
  readonly series: readonly SettingsUsageChartSeries[];
  readonly hitZones: readonly SettingsUsageChartHitZone[];
  readonly yTicks: readonly { readonly y: number; readonly value: number }[];
  readonly xTickIndices: readonly number[];
}

/** `SettingsUsageRedesign` 主面板 Props。 */
export interface SettingsUsageRedesignProps {
  /** 已适配的用量报告视图模型（与 `apiReport` 二选一；同时传入时优先消费 `report`）。 */
  readonly report?: SettingsUsageReport | null;
  /** 原始后端 `GET /v1/usage` 响应载荷（自动经 `adaptSettingsUsageApiReport` 无损转换）。 */
  readonly apiReport?: UsageReportWithModels | null;
  /** 可选 Bot 头像映射表（用于为原始 `apiReport.by_bot` 补全 C04 头像）。 */
  readonly botAvatars?: Readonly<Record<string, string | null | undefined>>;
  /** 下拉筛选中的可选 Bot 列表（省略时自动从 `report.byBot` 推导）。 */
  readonly bots?: readonly SettingsUsageBotOption[];
  /** 受控时间窗口（默认 `'30d'`）。 */
  readonly window?: SettingsUsageWindow;
  readonly defaultWindow?: SettingsUsageWindow;
  readonly onWindowChange?: (next: SettingsUsageWindow) => void;
  /** 受控 Bot 筛选 ID（`'all'` 表示全部 Bot）。 */
  readonly botFilter?: string;
  readonly defaultBotFilter?: string;
  readonly onBotFilterChange?: (botId: string) => void;
  /** 受控引擎筛选（`'all'` 表示全部引擎）。 */
  readonly harnessFilter?: HarnessId | 'all';
  readonly defaultHarnessFilter?: HarnessId | 'all';
  readonly onHarnessFilterChange?: (harness: HarnessId | 'all') => void;
  /** 受控每日趋势指标（`'cost' | 'tokens'`）。 */
  readonly trendMetric?: SettingsUsageTrendMetric;
  readonly defaultTrendMetric?: SettingsUsageTrendMetric;
  readonly onTrendMetricChange?: (metric: SettingsUsageTrendMetric) => void;
  /** 受控第 3 层左卡分解模式（`'model' | 'day'`）。 */
  readonly breakdownTab?: SettingsUsageBreakdownTab;
  readonly defaultBreakdownTab?: SettingsUsageBreakdownTab;
  readonly onBreakdownTabChange?: (tab: SettingsUsageBreakdownTab) => void;
  /** 加载骨架态。 */
  readonly loading?: boolean;
  /** 手动刷新中的旋转态。 */
  readonly refreshing?: boolean;
  /** 接口加载错误信息；非空时展示居中错误恢复卡。 */
  readonly error?: string | null;
  /** 点击刷新按钮回调。 */
  readonly onRefresh?: () => void;
  /** 点击错误卡重试按钮回调（未传时回退调用 `onRefresh`）。 */
  readonly onRetry?: () => void;
  /** 点击空态「重置筛选」回调（未传时内部重置非受控筛选态并通知外部回调）。 */
  readonly onResetFilters?: () => void;
  /** 是否嵌入在设置纸面外壳中（`true` 时直接铺满外层 `--paper` 纸面，不再重复套圆角纸面）。 */
  readonly embeddedInShell?: boolean;
  readonly className?: string;
}

/** 组合外壳 `SettingsUsageShell` Props（左侧 `RedesignSettingsNav` + 右侧 `--paper` 宽屏用量页）。 */
export interface SettingsUsageShellProps {
  /** 当前激活的设置分区（默认 `'usage'`）。 */
  readonly activeTab?: RedesignSettingsTabId;
  readonly defaultActiveTab?: RedesignSettingsTabId;
  readonly onSelectTab?: (tab: RedesignSettingsTabId) => void;
  /** 点击 `← 设置` 返回主工作台回调。 */
  readonly onBack?: () => void;
  /** 覆盖 macOS 红绿灯安全区高度（Storybook / 测试用）。 */
  readonly simulateMacTrafficLights?: boolean;
  /** 透传给右侧 `SettingsUsageRedesign` 的全部属性。 */
  readonly usageProps: SettingsUsageRedesignProps;
  readonly className?: string;
  readonly style?: CSSProperties;
}
