import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

import type {
  UsageBotOption,
  UsageBreakdownTab,
  UsageSectionReport,
  UsageSectionWindow,
  UsageTrendMetric,
} from '../components/usage-section-types';

import {
  adaptUsageApiReport,
  buildBotAvatarMap,
  buildUsageQueryParams,
  createEmptyUsageSectionReport,
  mergeUsageBotOptions,
} from './usage-mappers';

import { useRedesignI18n } from '@/components/layouts/redesign';
import {
  useBots,
  useConnection,
  useUsage,
  type ConnectionSession,
} from '@/features/connection';
import type { HarnessId, UsageQuery } from '@/lib/api';
import { describeError } from '@/lib/errors';

/** `useLiveUsage` 配置选项。 */
export interface UseLiveUsageOptions {
  /** 初始时间窗口（默认 `'30d'`，严格对齐后端 `24h | 7d | 30d | 90d`）。 */
  readonly defaultWindow?: UsageSectionWindow;
  /** 初始 Bot 筛选 ID（默认 `'all'`）。 */
  readonly defaultBotFilter?: string;
  /** 初始引擎筛选（默认 `'all'`）。 */
  readonly defaultHarnessFilter?: HarnessId | 'all';
  /** 初始趋势指标（默认 `'cost'`）。 */
  readonly defaultTrendMetric?: UsageTrendMetric;
  /** 初始明细分解页签（默认 `'model'`）。 */
  readonly defaultBreakdownTab?: UsageBreakdownTab;
  /** 是否启用远端查询（默认 `true`）。 */
  readonly enabled?: boolean;
}

/** `useLiveUsage` 返回的完整响应式视图状态与交互动作。 */
export interface UseLiveUsageResult {
  readonly window: UsageSectionWindow;
  readonly setWindow: (next: UsageSectionWindow) => void;
  readonly botFilter: string;
  readonly setBotFilter: (next: string) => void;
  readonly harnessFilter: HarnessId | 'all';
  readonly setHarnessFilter: (next: HarnessId | 'all') => void;
  readonly trendMetric: UsageTrendMetric;
  readonly setTrendMetric: (next: UsageTrendMetric) => void;
  readonly breakdownTab: UsageBreakdownTab;
  readonly setBreakdownTab: (next: UsageBreakdownTab) => void;
  readonly queryParams: UsageQuery;
  readonly report: UsageSectionReport;
  readonly bots: readonly UsageBotOption[];
  readonly loading: boolean;
  readonly refreshing: boolean;
  readonly error: string | null;
  readonly refresh: () => void;
  readonly retry: () => void;
  readonly resetFilters: () => void;
}

interface ScopedBotRetention {
  readonly session: ConnectionSession | null;
  readonly items: readonly UsageBotOption[];
}

/**
 * 实时用量数据 Hook：接线真实 Go 控制面 `GET /v1/usage` 与 `GET /v1/bots`。
 *
 * 并发与隔离不变量：
 * 1. TanStack Query 以完整规范化参数 `(window, bot_id, harness)` 作为独立缓存键并透传 `AbortSignal`，
 *    快速切换时间窗口或筛选条件时旧请求被自动取消或隔离在独立键中，严禁陈旧异步回包覆写最新视图；
 * 2. 合并实时 `useBots({ include_paused: true })` 与历史响应中的 `by_bot`，为明细行补全真实头像，
 *    并在同一连接会话内记忆已见历史 Bot 选项；切换主机连接（`session` 引用变更）时立即清零防跨主机泄漏；
 * 3. 错误消息经 `describeError(error, locale)` 双语归一化，区分首次加载骨架态与已有数据刷新旋转态。
 */
export function useLiveUsage(
  options: UseLiveUsageOptions = {},
): UseLiveUsageResult {
  const {
    defaultWindow = '30d',
    defaultBotFilter = 'all',
    defaultHarnessFilter = 'all',
    defaultTrendMetric = 'cost',
    defaultBreakdownTab = 'model',
    enabled = true,
  } = options;

  const { locale, pick } = useRedesignI18n();
  const { boot } = useConnection();
  const session = boot.kind === 'ready' ? boot.session : null;

  const [window, setWindow] = useState<UsageSectionWindow>(defaultWindow);
  const [botFilter, setBotFilter] = useState<string>(defaultBotFilter);
  const [harnessFilter, setHarnessFilter] = useState<HarnessId | 'all'>(
    defaultHarnessFilter,
  );
  const [trendMetric, setTrendMetric] =
    useState<UsageTrendMetric>(defaultTrendMetric);
  const [breakdownTab, setBreakdownTab] =
    useState<UsageBreakdownTab>(defaultBreakdownTab);
  const [retainedBots, setRetainedBots] = useState<ScopedBotRetention>({
    session,
    items: [],
  });
  const refreshInFlightRef = useRef(false);
  const refreshEpochRef = useRef(0);
  const prevReadySessionRef = useRef<ConnectionSession | null>(session);

  // 切换到另一台有效主机连接时，复位前主机选中的 botFilter，避免首帧带着前主机 bot_id 落入空态
  useEffect(() => {
    const prev = prevReadySessionRef.current;
    if (session !== null && prev !== null && prev !== session) {
      setBotFilter('all');
    }
    if (session !== null) {
      prevReadySessionRef.current = session;
    }
  }, [session]);

  const queryParams = useMemo<UsageQuery>(
    () => buildUsageQueryParams({ window, botFilter, harnessFilter }),
    [window, botFilter, harnessFilter],
  );

  // 筛选条件或主机连接变更时递进刷新代次并释放防重入锁，避免旧键刷新阻塞新筛选视图的手动刷新
  useEffect(() => {
    refreshEpochRef.current += 1;
    refreshInFlightRef.current = false;
  }, [queryParams, session]);

  const usageQuery = useUsage(queryParams, enabled);
  const botsQuery = useBots({ include_paused: true });
  const isUsageFetchingRef = useRef(false);
  isUsageFetchingRef.current = usageQuery.isFetching;

  const botAvatars = useMemo(
    () => buildBotAvatarMap(botsQuery.bots),
    [botsQuery.bots],
  );

  const report = useMemo<UsageSectionReport>(() => {
    if (usageQuery.data) {
      return adaptUsageApiReport(usageQuery.data, { botAvatars });
    }
    return createEmptyUsageSectionReport(window);
  }, [botAvatars, usageQuery.data, window]);

  // 同一主机连接内增量记忆响应中出现过的历史 Bot（如已归档/删除 Bot），切换连接时自动清空
  useEffect(() => {
    setRetainedBots((prev) => {
      const baseItems = prev.session === session ? prev.items : [];
      if (report.byBot.length === 0) {
        return prev.session === session ? prev : { session, items: [] };
      }
      const nextItems = mergeUsageBotOptions([], report.byBot, baseItems);
      if (
        prev.session === session &&
        nextItems.length === baseItems.length &&
        nextItems.every((item, idx) => {
          const prevItem = baseItems[idx];
          return (
            prevItem !== undefined &&
            prevItem.id === item.id &&
            prevItem.name === item.name &&
            prevItem.avatar === item.avatar
          );
        })
      ) {
        return prev;
      }
      return { session, items: nextItems };
    });
  }, [report.byBot, session]);

  const bots = useMemo<UsageBotOption[]>(() => {
    const activeRetainedBots =
      retainedBots.session === session ? retainedBots.items : [];
    return mergeUsageBotOptions(
      botsQuery.bots,
      report.byBot,
      activeRetainedBots,
    );
  }, [botsQuery.bots, report.byBot, retainedBots, session]);

  const isInitialLoading =
    boot.kind === 'loading' ||
    (boot.kind === 'ready' &&
      enabled &&
      (usageQuery.isPending ||
        (usageQuery.isFetching && usageQuery.data === undefined)));

  const refreshing =
    boot.kind === 'ready' &&
    enabled &&
    usageQuery.isFetching &&
    !isInitialLoading;

  const disconnectedError = pick({
    zh: '尚未连接到 Ello 服务',
    en: 'Not connected to Ello server',
  });

  const error = useMemo<string | null>(() => {
    if (boot.kind === 'setup') {
      return boot.error?.text || disconnectedError;
    }
    if (isInitialLoading || usageQuery.isFetching) {
      return null;
    }
    if (usageQuery.isError) {
      return describeError(usageQuery.error, locale).text;
    }
    return null;
  }, [
    boot,
    disconnectedError,
    isInitialLoading,
    locale,
    usageQuery.error,
    usageQuery.isError,
    usageQuery.isFetching,
  ]);

  const { refetch: refetchUsage } = usageQuery;
  const { isError: isBotsError, refetch: refetchBots } = botsQuery;

  const refresh = useCallback(() => {
    if (
      boot.kind !== 'ready' ||
      !enabled ||
      refreshInFlightRef.current ||
      isUsageFetchingRef.current
    ) {
      return;
    }
    refreshInFlightRef.current = true;
    const epoch = refreshEpochRef.current;
    const tasks: Promise<unknown>[] = [refetchUsage({ cancelRefetch: false })];
    if (isBotsError) {
      tasks.push(refetchBots({ cancelRefetch: false }));
    }
    void Promise.allSettled(tasks).finally(() => {
      if (refreshEpochRef.current === epoch) {
        refreshInFlightRef.current = false;
      }
    });
  }, [boot.kind, enabled, isBotsError, refetchBots, refetchUsage]);

  const resetFilters = useCallback(() => {
    setWindow('30d');
    setBotFilter('all');
    setHarnessFilter('all');
  }, []);

  return {
    window,
    setWindow,
    botFilter,
    setBotFilter,
    harnessFilter,
    setHarnessFilter,
    trendMetric,
    setTrendMetric,
    breakdownTab,
    setBreakdownTab,
    queryParams,
    report,
    bots,
    loading: isInitialLoading,
    refreshing,
    error,
    refresh,
    retry: refresh,
    resetFilters,
  };
}
