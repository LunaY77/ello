import type { HarnessId, UsageReportWithModels, UsageWindow } from '@/lib/api';

/**
 * 设置页内嵌宽屏「用量」分析分区的视图模型与组件属性类型定义，
 * 完整对齐 `GET /v1/usage` 响应契约。
 *
 * 核心不变量：
 * - 时间窗口严格限定为后端真实 `UsageWindow` 枚举（`'24h' | '7d' | '30d' | '90d'`）；
 * - 全部 KPI、图表、分解表与配额限额均由 `UsageReportResponse` 真实字段无损映射或推导；
 * - Bot 显示名称在进入展示层前统一剥离前导 `@`。
 */

/** 后端支持的时间窗口枚举（复用 `UsageWindow`）。 */
export type UsageSectionWindow = UsageWindow;

/** 每日趋势与引擎/Bot 分解的指标切换维度。 */
export type UsageTrendMetric = 'cost' | 'tokens';

/** 明细清单的切换页签：按 Bot（`by_bot`）、按模型（`by_model`）或按日（`daily_series`）。 */
export type UsageBreakdownTab = 'bot' | 'model' | 'day';

/** 下拉筛选器中的 Bot 选项（纯名零 `@` 前缀）。 */
export interface UsageBotOption {
  readonly id: string;
  readonly name: string;
  readonly avatar?: string | null;
}

/** 按引擎聚合汇总行（对应 `UsageReportResponse.by_harness`）。 */
export interface UsageProviderItem {
  readonly harness: HarnessId;
  readonly sessions: number;
  readonly runs: number;
  readonly costUsd: number;
  readonly costShare: number;
  readonly tokens: number;
  readonly tokenShare: number;
}

/** 每日趋势单日点（对应 `UsageReportResponse.daily_series`）。 */
export interface UsageSectionDailyPoint {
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
export interface UsageModelItem {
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
export interface UsageBotItem {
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
export interface UsageHeatmapCell {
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
export interface UsageSectionActivityCalendar {
  readonly weeks: number;
  readonly activeDays: number;
  readonly currentStreak: number;
  readonly cells: readonly UsageHeatmapCell[];
}

/** 并发槽位或外部供应商订阅限额项（对应 `UsageReportResponse.limits`）。 */
export interface UsageLimitItem {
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

/** 宽屏用量单页完整视图模型（无损映射 `GET /v1/usage` 响应载荷）。 */
export interface UsageSectionReport {
  readonly window: UsageSectionWindow;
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
  readonly providers: readonly UsageProviderItem[];
  readonly daily: readonly UsageSectionDailyPoint[];
  readonly byModel: readonly UsageModelItem[];
  readonly byBot: readonly UsageBotItem[];
  readonly activity: UsageSectionActivityCalendar;
  readonly limits: readonly UsageLimitItem[];
}

/** Token 构成 4 段占比条的单项结构。 */
export interface UsageTokenMixSegment {
  readonly id: 'cacheRead' | 'input' | 'output' | 'cacheWrite';
  readonly tokens: number;
  readonly ratio: number;
  readonly widthPercent: number;
  readonly fillCssVar: string;
}

/** 缓存命中率安全计算结果。 */
export interface UsageCacheHitRate {
  /** 合法区间 `[0, 1]`，分母为 `0` 或非有限值时安全归 `0`。 */
  readonly ratio: number;
  /** 百分比数值 `[0, 100]`，分母为 `0` 时安全归 `0`。 */
  readonly percent: number;
  /** 分母（`input + cacheRead + cacheWrite`）是否大于 `0`。 */
  readonly hasDenominator: boolean;
}

/** SVG 折线/面积图单点坐标。 */
export interface UsageChartPoint {
  readonly x: number;
  readonly y: number;
}

/** SVG 折线/面积图单序列几何数据（单引擎或无引擎分桶时的总曲线）。 */
export interface UsageChartSeries {
  readonly id: string;
  readonly harness: HarnessId | null;
  readonly colorCssVar: string;
  readonly points: readonly UsageChartPoint[];
  readonly linePath: string;
  readonly areaPath: string;
}

/** SVG 悬停命中列几何区间（严格钳制于 `[padLeft, width - padRight]` 内）。 */
export interface UsageChartHitZone {
  readonly index: number;
  readonly x: number;
  readonly width: number;
}

/** SVG 折线/面积图完整几何布局输出。 */
export interface UsageChartGeometry {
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
  readonly series: readonly UsageChartSeries[];
  readonly hitZones: readonly UsageChartHitZone[];
  readonly yTicks: readonly { readonly y: number; readonly value: number }[];
  readonly xTickIndices: readonly number[];
}

/** 每日堆叠柱状图的单个引擎柱段。 */
export interface UsageBarSegment {
  readonly id: string;
  readonly harness: HarnessId | null;
  readonly colorCssVar: string;
  readonly value: number;
  readonly y: number;
  readonly height: number;
  readonly isTop: boolean;
}

/** 每日堆叠柱状图的单日柱列几何数据。 */
export interface UsageBarColumn {
  readonly index: number;
  readonly date: string;
  readonly label: string;
  readonly totalValue: number;
  readonly slotX: number;
  readonly slotWidth: number;
  readonly barX: number;
  readonly barWidth: number;
  readonly centerX: number;
  readonly segments: readonly UsageBarSegment[];
}

/** 每日堆叠柱状图完整几何布局输出。 */
export interface UsageBarChartGeometry {
  readonly width: number;
  readonly height: number;
  readonly padLeft: number;
  readonly padRight: number;
  readonly padTop: number;
  readonly padBottom: number;
  readonly usableWidth: number;
  readonly usableHeight: number;
  readonly baseY: number;
  readonly maxVal: number;
  readonly columns: readonly UsageBarColumn[];
  readonly yTicks: readonly { readonly y: number; readonly value: number }[];
  readonly xTickIndices: readonly number[];
}

/** Bot 头像查找表：支持原型安全的 `ReadonlyMap` 与普通只读记录对象。 */
export type UsageBotAvatarLookup =
  | ReadonlyMap<string, string | null | undefined>
  | Readonly<Record<string, string | null | undefined>>;

/** `UsageSection` 主面板 Props。 */
export interface UsageSectionProps {
  /** 已适配的用量报告视图模型（与 `apiReport` 二选一；同时传入时优先消费 `report`）。 */
  readonly report?: UsageSectionReport | null;
  /** 原始后端 `GET /v1/usage` 响应载荷（自动经 `adaptUsageApiReport` 无损转换）。 */
  readonly apiReport?: UsageReportWithModels | null;
  /** 可选 Bot 头像映射表（用于为原始 `apiReport.by_bot` 补全头像）。 */
  readonly botAvatars?: UsageBotAvatarLookup;
  /** 下拉筛选中的可选 Bot 列表（省略时自动从 `report.byBot` 推导）。 */
  readonly bots?: readonly UsageBotOption[];
  /** 受控时间窗口（默认 `'30d'`）。 */
  readonly window?: UsageSectionWindow;
  readonly defaultWindow?: UsageSectionWindow;
  readonly onWindowChange?: (next: UsageSectionWindow) => void;
  /** 受控 Bot 筛选 ID（`'all'` 表示全部 Bot）。 */
  readonly botFilter?: string;
  readonly defaultBotFilter?: string;
  readonly onBotFilterChange?: (botId: string) => void;
  /** 受控引擎筛选（`'all'` 表示全部引擎）。 */
  readonly harnessFilter?: HarnessId | 'all';
  readonly defaultHarnessFilter?: HarnessId | 'all';
  readonly onHarnessFilterChange?: (harness: HarnessId | 'all') => void;
  /** 受控每日趋势指标（`'cost' | 'tokens'`）。 */
  readonly trendMetric?: UsageTrendMetric;
  readonly defaultTrendMetric?: UsageTrendMetric;
  readonly onTrendMetricChange?: (metric: UsageTrendMetric) => void;
  /** 受控明细清单切换模式（`'bot' | 'model' | 'day'`）。 */
  readonly breakdownTab?: UsageBreakdownTab;
  readonly defaultBreakdownTab?: UsageBreakdownTab;
  readonly onBreakdownTabChange?: (tab: UsageBreakdownTab) => void;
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
