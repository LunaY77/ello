import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from 'react';
import { toast } from 'sonner';

import {
  buildLiveProviderQuotaItems,
  normalizeProviderKey,
} from './provider-quota-mappers';
import type { ProviderQuotaItem } from './provider-quota-types';

import { useI18n } from '@/hooks/use-i18n';
import {
  ApiClient,
  isAbort,
  isLoopbackUrl,
  type AgyAuthStatusResponse,
  type AgyQuotaSnapshot,
  type HarnessListResponse,
  type UsageReportWithModels,
} from '@/lib/api';
import { createProxyFetch, isElectronDesktop } from '@/lib/desktop';
import { describeError } from '@/lib/errors';
import { logger } from '@/lib/logger';
import { useConnectionPhase } from '@/store/connection';
import {
  getPrefsState,
  hostProfileToConnection,
  subscribePrefs,
  useActiveHostProfile,
  type SavedConnection,
} from '@/store/prefs';

/**
 * `ProviderQuota` 实时接线所需的最小 Go 控制面接口子集（`ApiClient` 原生结构兼容）。
 * 通过可选 Context 或 prop 注入，严格遵守共享组件层不反向依赖 `features/` 的单向架构边界。
 */
export type ProviderQuotaApiClient = Pick<
  ApiClient,
  | 'listHarnesses'
  | 'getAgyQuota'
  | 'refreshAgyQuota'
  | 'getAgyAuthStatus'
  | 'startAgyAuthLogin'
  | 'getUsage'
>;

/** 与控制面 `ChangeSyncBridge` 完全对齐的 React Query 缓存键，确保全局 SSE 变更自动触发刷新。 */
export const PROVIDER_QUOTA_QUERY_KEYS = {
  harnesses: ['harnesses'] as const,
  agyQuota: ['harnesses', 'agy', 'quota'] as const,
  agyAuth: ['harnesses', 'agy', 'auth'] as const,
  usage24h: ['usage', { window: '24h' }] as const,
} as const;

const SESSION_TOKEN_KEY = 'ello.token';

/** 可选上层注入的 `ApiClient` Context（由外壳或 `ProviderQuotaApiProvider` 提供）。 */
export const ProviderQuotaApiContext = createContext<
  ProviderQuotaApiClient | null | undefined
>(undefined);

function subscribeConnectionPrefs(onStoreChange: () => void): () => void {
  return subscribePrefs((state, prevState) => {
    if (state.connection !== prevState.connection) {
      onStoreChange();
    }
  });
}

function readConnectionPrefsSnapshot(): SavedConnection | null {
  return getPrefsState().connection;
}

function readWebSessionToken(connection: SavedConnection): string | null {
  if (typeof window === 'undefined') return null;
  try {
    const profileKey = connection.profileId
      ? `${SESSION_TOKEN_KEY}.${connection.profileId}`
      : SESSION_TOKEN_KEY;
    return (
      window.sessionStorage.getItem(profileKey) ??
      (connection.profileId
        ? null
        : window.sessionStorage.getItem(SESSION_TOKEN_KEY))
    );
  } catch {
    return null;
  }
}

/**
 * 解析当前可用的控制面 `ProviderQuotaApiClient`：
 * 1. 优先使用显式传入的 `explicitApi`；
 * 2. 其次读取上层 `ProviderQuotaApiContext`；
 * 3. 若均未传入，则响应式订阅 `prefs.connection` 与 `activeProfile` 懒构造回退实例（严格校验本机回环约束）。
 */
function useResolvedProviderQuotaApi(
  explicitApi?: ProviderQuotaApiClient | null,
): ProviderQuotaApiClient | null {
  const contextApi = useContext(ProviderQuotaApiContext);
  const savedPrefsConnection = useSyncExternalStore(
    subscribeConnectionPrefs,
    readConnectionPrefsSnapshot,
    readConnectionPrefsSnapshot,
  );
  const activeProfile = useActiveHostProfile();

  const shouldBuildFallback =
    explicitApi === undefined && contextApi === undefined;

  const savedConnection: SavedConnection | null = shouldBuildFallback
    ? (savedPrefsConnection ??
      (activeProfile ? hostProfileToConnection(activeProfile) : null))
    : null;
  const fallbackSource = savedConnection?.source ?? null;
  const fallbackBaseUrl = savedConnection?.baseUrl ?? null;
  const fallbackProfileId = savedConnection?.profileId;
  const webToken =
    shouldBuildFallback && savedConnection && !isElectronDesktop()
      ? readWebSessionToken(savedConnection)
      : null;

  const fallbackApi = useMemo<ProviderQuotaApiClient | null>(() => {
    if (!shouldBuildFallback || !fallbackSource || !fallbackBaseUrl) {
      return null;
    }
    if (fallbackSource === 'local' && !isLoopbackUrl(fallbackBaseUrl)) {
      return null;
    }
    if (isElectronDesktop()) {
      return new ApiClient(
        { baseUrl: fallbackBaseUrl, token: '' },
        createProxyFetch({
          source: fallbackSource,
          baseUrl: fallbackBaseUrl,
          profileId: fallbackSource === 'local' ? undefined : fallbackProfileId,
        }),
      );
    }
    if (!webToken) return null;
    return new ApiClient({ baseUrl: fallbackBaseUrl, token: webToken });
  }, [
    fallbackBaseUrl,
    fallbackProfileId,
    fallbackSource,
    shouldBuildFallback,
    webToken,
  ]);

  if (explicitApi !== undefined) return explicitApi;
  if (contextApi !== undefined) return contextApi;
  return fallbackApi;
}

export interface UseLiveProviderQuotaOptions {
  /** 控制面 `ApiClient` 实例（推荐由外层外壳传入 `shell?.api ?? null`；缺省时回退 Context 或本地连接）。 */
  api?: ProviderQuotaApiClient | null;
  /** 当前活跃会话使用的供应商 / Harness ID（健康态默认展示焦点并置顶）。 */
  activeProviderId?: string | null;
  /** 是否启用实时接口拉取（默认 `true`）。 */
  enabled?: boolean;
}

export interface LiveProviderQuotaState {
  /** 适配后的实时多供应商额度列表（AGY 真实池 + 其余已安装引擎真实 24h 计量）。 */
  readonly providers: readonly ProviderQuotaItem[];
  /** 归一化后的活跃供应商 ID（可直接传入 `ProviderQuotaPopover`）。 */
  readonly activeProviderId: string | null;
  /** 首次拉取尚未返回时的加载状态。 */
  readonly loading: boolean;
  /** 正在执行手动刷新或单供应商重试。 */
  readonly refreshing: boolean;
  /** 原始 Antigravity 额度快照（若已拉取）。 */
  readonly agyQuota: AgyQuotaSnapshot | null;
  /** 原始 24h 用量聚合报告（若已拉取）。 */
  readonly usage24h: UsageReportWithModels | null;
  /** 手动刷新全部已安装引擎目录、AGY 额度与 24h 计量。 */
  readonly refreshAll: () => Promise<void>;
  /** 针对指定供应商触发重试（AGY 走 `POST /v1/harnesses/agy/quota/refresh`，其余重拉目录与 24h 用量）。 */
  readonly retryProvider: (providerId: string) => Promise<void>;
  /** 启动指定供应商登录流（AGY 触发 `POST /v1/harnesses/agy/auth/login`）。 */
  readonly signInProvider: (providerId: string) => Promise<void>;
  /** 启动指定供应商切换账号流（AGY 触发 `intent: 'change_account'`）。 */
  readonly switchProviderAccount: (providerId: string) => Promise<void>;
}

/**
 * 实时接线 Go 后端的多供应商额度 Hook：
 * - `GET /v1/harnesses`：动态发现已安装引擎目录与认证方式；
 * - `GET /v1/harnesses/agy/quota` + `GET /v1/harnesses/agy/auth/status`：仅在 AGY 已安装时拉取真实模型池额度与 Google 登录态；
 * - `GET /v1/usage?window=24h`：为 Claude / Codex / OpenCode / Native 等已安装计量引擎聚合真实 24h Token 与费用；
 * - 通过单调 `requestEpochRef`、`AbortController` 与同步并发锁，确保切主机与卸载立即中止在途请求、丢弃陈旧回包、阻断连点重入。
 */
export function useLiveProviderQuota(
  options: UseLiveProviderQuotaOptions = {},
): LiveProviderQuotaState {
  const { api: explicitApi, activeProviderId = null, enabled = true } = options;
  const { locale } = useI18n();
  const queryClient = useQueryClient();
  const api = useResolvedProviderQuotaApi(explicitApi);
  const connectionPhase = useConnectionPhase();

  const mountedRef = useRef(true);
  const requestEpochRef = useRef(0);
  const prevApiRef = useRef<ProviderQuotaApiClient | null>(api);
  const refreshAbortRef = useRef<AbortController | null>(null);
  const loginAbortRef = useRef<AbortController | null>(null);
  const refreshingRef = useRef(false);
  const loginInFlightRef = useRef(false);
  const prevAgyAuthenticatedRef = useRef<boolean | null | undefined>(undefined);

  const [refreshing, setRefreshing] = useState(false);
  const [agyRefreshError, setAgyRefreshError] = useState<string | null>(null);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      requestEpochRef.current += 1;
      refreshAbortRef.current?.abort();
      refreshAbortRef.current = null;
      loginAbortRef.current?.abort();
      loginAbortRef.current = null;
      refreshingRef.current = false;
      loginInFlightRef.current = false;
    };
  }, []);

  // 切换主机 / ApiClient 时原子递增 epoch、中止旧主机在途请求并复位并发锁与认证跳变追踪，彻底防止跨主机串台。
  useEffect(() => {
    if (prevApiRef.current === api) return;
    prevApiRef.current = api;
    requestEpochRef.current += 1;
    refreshAbortRef.current?.abort();
    refreshAbortRef.current = null;
    loginAbortRef.current?.abort();
    loginAbortRef.current = null;
    refreshingRef.current = false;
    loginInFlightRef.current = false;
    prevAgyAuthenticatedRef.current = undefined;
    setRefreshing(false);
    setAgyRefreshError(null);
  }, [api]);

  const queriesEnabled = enabled && api !== null;

  const harnessesQuery = useQuery<HarnessListResponse>({
    queryKey: PROVIDER_QUOTA_QUERY_KEYS.harnesses,
    queryFn: ({ signal }) => {
      if (!api) throw new Error('API client unavailable');
      return api.listHarnesses({}, signal);
    },
    enabled: queriesEnabled,
    staleTime: 60_000,
  });

  const harnesses = useMemo(
    () => harnessesQuery.data?.items ?? [],
    [harnessesQuery.data],
  );
  const agyInstalled = useMemo(
    () => harnesses.some((h) => h.harness_id === 'agy' && h.installed),
    [harnesses],
  );

  const agyQueriesEnabled = queriesEnabled && agyInstalled;

  const agyQuotaQuery = useQuery<AgyQuotaSnapshot>({
    queryKey: PROVIDER_QUOTA_QUERY_KEYS.agyQuota,
    queryFn: ({ signal }) => {
      if (!api) throw new Error('API client unavailable');
      return api.getAgyQuota(signal);
    },
    enabled: agyQueriesEnabled,
    staleTime: 60_000,
  });

  const agyAuthQuery = useQuery<AgyAuthStatusResponse>({
    queryKey: PROVIDER_QUOTA_QUERY_KEYS.agyAuth,
    queryFn: ({ signal }) => {
      if (!api) throw new Error('API client unavailable');
      return api.getAgyAuthStatus(signal);
    },
    enabled: agyQueriesEnabled,
    staleTime: 60_000,
    refetchInterval: (query) => {
      const phase = query.state.data?.flow?.phase;
      if (
        phase === 'starting' ||
        phase === 'waiting' ||
        phase === 'verifying'
      ) {
        return 2_000;
      }
      return false;
    },
  });

  // 兼容 Go 后端真实未登录初始态（`authenticated: null` 或 `false`）跃迁至 `true` 时自动失效额度缓存。
  const agyAuthData = agyAuthQuery.data;
  useEffect(() => {
    if (agyAuthData === undefined) return;
    const currentAuth = agyAuthData.authenticated ?? null;
    const prevAuth = prevAgyAuthenticatedRef.current;
    if (prevAuth !== undefined && prevAuth !== true && currentAuth === true) {
      void queryClient.invalidateQueries({
        queryKey: PROVIDER_QUOTA_QUERY_KEYS.agyQuota,
      });
    }
    prevAgyAuthenticatedRef.current = currentAuth;
  }, [agyAuthData, queryClient]);

  const usage24hQuery = useQuery<UsageReportWithModels>({
    queryKey: PROVIDER_QUOTA_QUERY_KEYS.usage24h,
    queryFn: ({ signal }) => {
      if (!api) throw new Error('API client unavailable');
      return api.getUsage({ window: '24h' }, signal);
    },
    enabled: queriesEnabled,
    staleTime: 15_000,
  });

  // 监听同一 QueryClient 内的 Run 结束 / 会话刷新 / 引擎变更事件，防抖即时刷新近 24h 费用（无需切会话）。
  useEffect(() => {
    if (!queriesEnabled) return;
    let debounceTimer: ReturnType<typeof setTimeout> | null = null;
    const scheduleUsageRefresh = () => {
      if (debounceTimer !== null) {
        clearTimeout(debounceTimer);
      }
      debounceTimer = setTimeout(() => {
        debounceTimer = null;
        if (!mountedRef.current) return;
        void queryClient.invalidateQueries({
          queryKey: PROVIDER_QUOTA_QUERY_KEYS.usage24h,
        });
      }, 120);
    };

    const unsubscribe = queryClient.getQueryCache().subscribe((event) => {
      if (event.type !== 'updated') return;
      const queryKey: readonly unknown[] = Array.isArray(event.query.queryKey)
        ? event.query.queryKey
        : [];
      const rootKey = queryKey[0];
      if (event.action.type === 'invalidate') {
        if (
          rootKey === 'session' ||
          rootKey === 'sessions' ||
          rootKey === 'transcript' ||
          rootKey === 'harnesses'
        ) {
          scheduleUsageRefresh();
        }
        return;
      }
      // Run 终态由 ChangeSyncBridge 原地 setQueryData `['session', sid]` 清除 active_run 时同步刷新 24h 费用
      if (
        event.action.type === 'success' &&
        event.action.manual === true &&
        rootKey === 'session' &&
        event.query.state.data &&
        typeof event.query.state.data === 'object' &&
        'active_run' in event.query.state.data &&
        (event.query.state.data as { active_run?: unknown }).active_run === null
      ) {
        scheduleUsageRefresh();
      }
    });

    return () => {
      unsubscribe();
      if (debounceTimer !== null) {
        clearTimeout(debounceTimer);
        debounceTimer = null;
      }
    };
  }, [queriesEnabled, queryClient]);

  const agyQueryErrorText = useMemo(() => {
    if (agyRefreshError) return agyRefreshError;
    if (agyQuotaQuery.isError) {
      return describeError(agyQuotaQuery.error, locale).text;
    }
    return null;
  }, [agyQuotaQuery.error, agyQuotaQuery.isError, agyRefreshError, locale]);

  const agyLoading =
    agyQueriesEnabled && agyQuotaQuery.isLoading && !agyQuotaQuery.data;

  // 离线、禁用（`enabled={false}`）或尚未触发首次抓取时（`isPending && !isFetching`），
  // 绝不把无缓存的 AGY 误判为「读取失败」。
  const agyPending =
    agyInstalled &&
    !agyQuotaQuery.data &&
    !agyQueryErrorText &&
    (!agyQueriesEnabled ||
      (agyQuotaQuery.isPending && !agyQuotaQuery.isFetching));

  const initialProbing =
    enabled &&
    ((api === null && connectionPhase === 'connecting') ||
      (queriesEnabled && harnessesQuery.isPending));

  const loading = initialProbing || agyLoading;

  const normalizedActiveId = useMemo(
    () => normalizeProviderKey(activeProviderId),
    [activeProviderId],
  );

  const providers = useMemo(
    () =>
      buildLiveProviderQuotaItems({
        harnesses,
        agyQuota: agyQuotaQuery.data ?? null,
        agyAuth: agyAuthQuery.data ?? null,
        usage24h: usage24hQuery.data ?? null,
        activeProviderId: normalizedActiveId,
        agyLoading,
        agyPending,
        agyErrorMessage: agyQueryErrorText,
      }),
    [
      agyAuthQuery.data,
      agyLoading,
      agyPending,
      agyQueryErrorText,
      agyQuotaQuery.data,
      harnesses,
      normalizedActiveId,
      usage24hQuery.data,
    ],
  );

  const runAgyQuotaRefresh = useCallback(
    async (epoch: number, signal: AbortSignal) => {
      if (!api) return;
      try {
        const fresh = await api.refreshAgyQuota(signal);
        if (!mountedRef.current || requestEpochRef.current !== epoch) return;
        queryClient.setQueryData(PROVIDER_QUOTA_QUERY_KEYS.agyQuota, fresh);
        setAgyRefreshError(null);
        void queryClient.invalidateQueries({ queryKey: ['usage'] });
      } catch (error) {
        if (
          !mountedRef.current ||
          requestEpochRef.current !== epoch ||
          signal.aborted ||
          isAbort(error)
        ) {
          return;
        }
        const msg = describeError(error, locale).text;
        logger.warn('Failed to refresh Antigravity quota', { error: msg });
        setAgyRefreshError(msg);
      }
    },
    [api, locale, queryClient],
  );

  const refreshAll = useCallback(async () => {
    if (!api || refreshingRef.current || loading) return;
    const epoch = requestEpochRef.current;
    const controller = new AbortController();
    refreshAbortRef.current = controller;
    refreshingRef.current = true;
    setRefreshing(true);
    try {
      const tasks: Promise<unknown>[] = [
        harnessesQuery.refetch({ cancelRefetch: false }),
        usage24hQuery.refetch({ cancelRefetch: false }),
      ];
      if (agyInstalled) {
        tasks.push(
          runAgyQuotaRefresh(epoch, controller.signal),
          agyAuthQuery.refetch({ cancelRefetch: false }),
        );
      }
      await Promise.allSettled(tasks);
    } finally {
      if (refreshAbortRef.current === controller) {
        refreshAbortRef.current = null;
      }
      if (requestEpochRef.current === epoch) {
        refreshingRef.current = false;
        if (mountedRef.current) {
          setRefreshing(false);
        }
      }
    }
  }, [
    agyAuthQuery,
    agyInstalled,
    api,
    harnessesQuery,
    loading,
    runAgyQuotaRefresh,
    usage24hQuery,
  ]);

  const retryProvider = useCallback(
    async (providerId: string) => {
      if (!api || refreshingRef.current || loading) return;
      const epoch = requestEpochRef.current;
      const controller = new AbortController();
      refreshAbortRef.current = controller;
      refreshingRef.current = true;
      setRefreshing(true);
      try {
        if (normalizeProviderKey(providerId) === 'agy') {
          await Promise.allSettled([
            runAgyQuotaRefresh(epoch, controller.signal),
            agyAuthQuery.refetch({ cancelRefetch: false }),
          ]);
        } else {
          await Promise.allSettled([
            harnessesQuery.refetch({ cancelRefetch: false }),
            usage24hQuery.refetch({ cancelRefetch: false }),
          ]);
        }
      } finally {
        if (refreshAbortRef.current === controller) {
          refreshAbortRef.current = null;
        }
        if (requestEpochRef.current === epoch) {
          refreshingRef.current = false;
          if (mountedRef.current) {
            setRefreshing(false);
          }
        }
      }
    },
    [
      agyAuthQuery,
      api,
      harnessesQuery,
      loading,
      runAgyQuotaRefresh,
      usage24hQuery,
    ],
  );

  const startAgyLogin = useCallback(
    async (intent: 'sign_in' | 'change_account') => {
      if (!api || loginInFlightRef.current) return;
      const epoch = requestEpochRef.current;
      const controller = new AbortController();
      loginAbortRef.current = controller;
      loginInFlightRef.current = true;
      try {
        const flow = await api.startAgyAuthLogin({ intent }, controller.signal);
        if (!mountedRef.current || requestEpochRef.current !== epoch) return;
        void queryClient.invalidateQueries({
          queryKey: PROVIDER_QUOTA_QUERY_KEYS.agyAuth,
        });
        void queryClient.invalidateQueries({
          queryKey: PROVIDER_QUOTA_QUERY_KEYS.agyQuota,
        });
        if (flow.phase === 'failed' && flow.error) {
          toast.error(flow.error);
        }
      } catch (error) {
        if (
          !mountedRef.current ||
          requestEpochRef.current !== epoch ||
          controller.signal.aborted ||
          isAbort(error)
        ) {
          return;
        }
        const msg = describeError(error, locale).text;
        logger.warn('Failed to start Antigravity Google login flow', {
          intent,
          error: msg,
        });
        toast.error(msg);
      } finally {
        if (loginAbortRef.current === controller) {
          loginAbortRef.current = null;
        }
        if (requestEpochRef.current === epoch) {
          loginInFlightRef.current = false;
        }
      }
    },
    [api, locale, queryClient],
  );

  const signInProvider = useCallback(
    async (providerId: string) => {
      if (normalizeProviderKey(providerId) === 'agy') {
        await startAgyLogin('sign_in');
      }
    },
    [startAgyLogin],
  );

  const switchProviderAccount = useCallback(
    async (providerId: string) => {
      if (normalizeProviderKey(providerId) === 'agy') {
        await startAgyLogin('change_account');
      }
    },
    [startAgyLogin],
  );

  return {
    providers,
    activeProviderId: normalizedActiveId,
    loading,
    refreshing,
    agyQuota: agyQuotaQuery.data ?? null,
    usage24h: usage24hQuery.data ?? null,
    refreshAll,
    retryProvider,
    signInProvider,
    switchProviderAccount,
  };
}
