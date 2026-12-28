import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';

import {
  ConnectionSession,
  type ConnectionSessionOptions,
} from '../model/connection-session';
import { ConnectionContext, type Boot } from '../model/context';
import {
  defaultCredentials,
  resolveCredential,
  type Credentials,
} from '../model/credentials';

import { ApiClient, normalizeBaseUrl } from '@/lib/api';
import {
  createProxyFetch,
  isElectronDesktop,
  subscribeDesktopDeepLinks,
} from '@/lib/desktop';
import { describeError } from '@/lib/errors';
import { pickText } from '@/lib/i18n';
import { logger } from '@/lib/logger';
import {
  generateHostProfileId,
  getPrefsActions,
  getPrefsState,
  HOST_PROFILE_ID_LEGACY_REMOTE,
  HOST_PROFILE_ID_LOCAL,
  hostProfileToConnection,
  type SavedConnection,
  type SavedHostProfile,
} from '@/store/prefs';

interface Props {
  children: ReactNode;
  credentials?: Credentials;
  /** 注入 fetch、sleep 等（测试与 Storybook）。 */
  shellOptions?: ConnectionSessionOptions;
}

const PROBE_TIMEOUT_MS = 5000;

function createConnectionQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        retry: false,
        staleTime: Infinity,
        gcTime: 5 * 60_000,
        refetchOnWindowFocus: false,
      },
    },
  });
}

function resolveProfileIdForConnection(
  connection: SavedConnection,
): string | undefined {
  if (connection.profileId) return connection.profileId;
  const state = getPrefsState();
  const active = state.activeHostProfileId
    ? state.hostProfiles.find((p) => p.id === state.activeHostProfileId)
    : undefined;
  if (
    active &&
    active.source === connection.source &&
    active.baseUrl === connection.baseUrl
  ) {
    return active.id;
  }
  const matched = state.hostProfiles.find(
    (p) => p.source === connection.source && p.baseUrl === connection.baseUrl,
  );
  return matched?.id;
}

/**
 * 持有当前连接与每连接独立的 `QueryClient`：连接改变或切换主机时递增 `epoch`，
 * 销毁旧 `ConnectionSession`、关闭旧 SSE 与清空缓存，杜绝跨主机缓存串台。
 */
export function ConnectionProvider({
  children,
  credentials: injected,
  shellOptions,
}: Props) {
  const [credentials] = useState(() => injected ?? defaultCredentials());
  const epochRef = useRef(0);
  const [queryState, setQueryState] = useState(() => ({
    epoch: 0,
    client: createConnectionQueryClient(),
  }));
  const queryClientRef = useRef(queryState.client);
  queryClientRef.current = queryState.client;

  const [target, setTarget] = useState<{
    connection: SavedConnection;
    token: string;
    epoch: number;
  } | null>(null);
  const targetRef = useRef(target);
  targetRef.current = target;
  const [setup, setSetup] = useState<Extract<Boot, { kind: 'setup' }> | null>(
    null,
  );
  const [session, setSession] = useState<ConnectionSession | null>(null);
  const pairingUriNonceRef = useRef(0);
  const [pendingRouteDeepLinks, setPendingRouteDeepLinks] = useState<string[]>(
    [],
  );
  const pendingRouteDeepLinksRef = useRef<string[]>([]);
  pendingRouteDeepLinksRef.current = pendingRouteDeepLinks;

  useEffect(() => {
    const prefs = getPrefsState();
    const activeProfile = prefs.activeHostProfileId
      ? prefs.hostProfiles.find((p) => p.id === prefs.activeHostProfileId)
      : undefined;
    const saved =
      prefs.connection ??
      (activeProfile ? hostProfileToConnection(activeProfile) : null);
    if (!saved) {
      setSetup((prev) =>
        prev?.initialPairingUri
          ? { ...prev, previous: null }
          : { kind: 'setup', error: null, previous: null },
      );
      return;
    }
    const resolvedProfileId = resolveProfileIdForConnection(saved);
    const credentialLookup: SavedConnection =
      resolvedProfileId && !saved.profileId
        ? { ...saved, profileId: resolvedProfileId }
        : saved;

    let cancelled = false;
    resolveCredential(credentials, credentialLookup).then(
      (resolved) => {
        if (cancelled) return;
        if (resolved.kind === 'proxy') {
          // Electron 主进程代理独占凭据：渲染进程内存零明文 Token
          setTarget({ connection: saved, token: '', epoch: 0 });
        } else if (resolved.kind === 'token') {
          setTarget({ connection: saved, token: resolved.token, epoch: 0 });
        } else {
          setSetup((prev) =>
            prev?.initialPairingUri
              ? { ...prev, previous: saved }
              : { kind: 'setup', error: null, previous: saved },
          );
        }
      },
      (error: unknown) => {
        if (cancelled) return;
        const described = describeError(error, getPrefsState().locale);
        setSetup((prev) =>
          prev?.initialPairingUri
            ? { ...prev, previous: saved }
            : {
                kind: 'setup',
                error: described,
                previous: saved,
              },
        );
      },
    );
    return () => {
      cancelled = true;
    };
  }, [credentials]);

  useEffect(() => {
    if (!target) return;
    const profileId = resolveProfileIdForConnection(target.connection);
    const resolvedFetch =
      shellOptions?.fetch ??
      (isElectronDesktop()
        ? createProxyFetch({
            source: target.connection.source,
            baseUrl: target.connection.baseUrl,
            profileId:
              target.connection.source === 'local' ? undefined : profileId,
          })
        : undefined);
    const credentialTarget: SavedConnection =
      profileId && !target.connection.profileId
        ? { ...target.connection, profileId }
        : target.connection;

    const next = new ConnectionSession(
      { baseUrl: target.connection.baseUrl, token: target.token },
      {
        ...shellOptions,
        fetch: resolvedFetch,
        queryClient: queryClientRef.current,
        onUnauthorized: () => {
          shellOptions?.onUnauthorized?.();
          // 收到 401 / WS 4401 立即清除当前失效主机 Token，绝不影响其他已保存主机
          if (credentialTarget.source !== 'local') {
            void credentials.clear(credentialTarget).catch((error: unknown) => {
              logger.warn('Failed to clear expired 401 host credentials', {
                error: error instanceof Error ? error.message : String(error),
              });
            });
          }
        },
      },
    );
    next.start();
    setSession(next);
    return () => {
      next.stop();
      setSession((current) => (current === next ? null : current));
    };
  }, [target, shellOptions, credentials]);

  const rotateSessionEpoch = useCallback((): {
    epoch: number;
    client: QueryClient;
  } => {
    queryClientRef.current.clear();
    const nextClient = createConnectionQueryClient();
    const nextEpoch = epochRef.current + 1;
    epochRef.current = nextEpoch;
    queryClientRef.current = nextClient;
    setQueryState({ epoch: nextEpoch, client: nextClient });
    return { epoch: nextEpoch, client: nextClient };
  }, []);

  const connect = useCallback(
    async (connection: SavedConnection, token: string | null) => {
      const given = connection.source === 'local' ? null : token;
      let rendererToken = '';

      // 先纯计算目标书签 ID，待 safeStorage / 凭据校验成功后再落盘 prefs，避免失败时污染偏好状态
      const normalizedUrl = normalizeBaseUrl(connection.baseUrl);
      const existingProfiles = getPrefsState().hostProfiles;
      const matchedProfile =
        (connection.profileId
          ? existingProfiles.find((p) => p.id === connection.profileId)
          : undefined) ??
        existingProfiles.find(
          (p) => p.source === connection.source && p.baseUrl === normalizedUrl,
        );
      const effectiveProfileId =
        connection.profileId ??
        matchedProfile?.id ??
        (connection.source === 'local'
          ? HOST_PROFILE_ID_LOCAL
          : existingProfiles.length === 0 && connection.source === 'manual'
            ? HOST_PROFILE_ID_LEGACY_REMOTE
            : generateHostProfileId());
      const credentialTarget: SavedConnection = !connection.profileId
        ? { ...connection, profileId: effectiveProfileId }
        : connection;

      if (credentials.managedByHostProxy) {
        if (given !== null) {
          // 远端/配对 Token 直接落盘到主进程 safeStorage，随后立刻丢弃渲染层明文引用
          await credentials.save(credentialTarget, given);
        } else {
          const resolved = await resolveCredential(
            credentials,
            credentialTarget,
          );
          if (resolved.kind === 'missing') {
            throw new Error(
              pickText(getPrefsState().locale, {
                zh: '未找到本机服务凭据，请确认 ello serve 已启动或手动填写 Token',
                en: 'Local service credentials not found. Make sure ello-server is running or enter a token manually.',
              }),
            );
          }
        }
      } else {
        let value = given;
        if (value === null) {
          const resolved = await resolveCredential(
            credentials,
            credentialTarget,
          );
          value = resolved.kind === 'token' ? resolved.token : null;
        }
        if (!value) {
          throw new Error(
            pickText(getPrefsState().locale, {
              zh: '没有 token',
              en: 'Missing authentication token',
            }),
          );
        }
        if (given !== null) await credentials.save(credentialTarget, given);
        rendererToken = value;
      }

      // 若本次新生成了多主机 profileId，同步写入 hostProfiles 确保 token 存储键与书签 ID 严格一致
      const connectionToPersist: SavedConnection =
        !connection.profileId &&
        effectiveProfileId !== HOST_PROFILE_ID_LOCAL &&
        effectiveProfileId !== HOST_PROFILE_ID_LEGACY_REMOTE
          ? { ...connection, profileId: effectiveProfileId }
          : connection;
      getPrefsActions().saveConnection(connectionToPersist);
      const { epoch } = rotateSessionEpoch();
      setSetup(null);
      setTarget({
        connection: connectionToPersist,
        token: rendererToken,
        epoch,
      });
    },
    [credentials, rotateSessionEpoch],
  );

  const switchProfile = useCallback(
    async (profile: SavedHostProfile) => {
      const conn = hostProfileToConnection(profile);
      let resolved;
      try {
        resolved = await resolveCredential(credentials, conn);
      } catch (error) {
        rotateSessionEpoch();
        setTarget(null);
        setSetup({
          kind: 'setup',
          error: describeError(error, getPrefsState().locale),
          previous: conn,
          replaceProfileId: profile.id,
        });
        return;
      }

      if (resolved.kind === 'missing') {
        rotateSessionEpoch();
        setTarget(null);
        setSetup({
          kind: 'setup',
          error: null,
          previous: conn,
          replaceProfileId: profile.id,
        });
        return;
      }

      getPrefsActions().setActiveHostProfile(profile.id);
      const rendererToken = resolved.kind === 'token' ? resolved.token : '';
      const { epoch } = rotateSessionEpoch();
      setSetup(null);
      setTarget({ connection: conn, token: rendererToken, epoch });
    },
    [credentials, rotateSessionEpoch],
  );

  const openAddHost = useCallback(
    (options?: { replaceProfileId?: string; initialPairingUri?: string }) => {
      const currentTarget = targetRef.current;
      const currentConn =
        currentTarget?.connection ?? getPrefsState().connection;
      const trimmedPairingUri = options?.initialPairingUri?.trim();
      const nextNonce = trimmedPairingUri
        ? (pairingUriNonceRef.current += 1)
        : undefined;
      setSetup((prev) => ({
        kind: 'setup',
        error: null,
        previous: currentConn ?? prev?.previous ?? null,
        canGoBack: Boolean(currentTarget && !options?.replaceProfileId),
        ...(options?.replaceProfileId
          ? { replaceProfileId: options.replaceProfileId }
          : {}),
        ...(trimmedPairingUri
          ? {
              initialPairingUri: trimmedPairingUri,
              pairingUriNonce: nextNonce,
            }
          : {}),
      }));
    },
    [],
  );

  const consumePendingRouteDeepLinks = useCallback((): string[] => {
    const queued = pendingRouteDeepLinksRef.current;
    if (queued.length === 0) {
      return [];
    }
    pendingRouteDeepLinksRef.current = [];
    setPendingRouteDeepLinks([]);
    return [...queued];
  }, []);

  // 全生命周期监听桌面主进程转发的 `ello://` 协议深链：
  // - `ello://pair?...` 在未连接、离线重试、401 吊销与已连接态下均立即打开配对页并完整透传参数；
  // - 其余路由型深链暂存至有界队列，待连接就绪 `RootRoute` 挂载后统一消费跳转。
  useEffect(() => {
    if (!isElectronDesktop()) return undefined;
    return subscribeDesktopDeepLinks((rawUrl) => {
      const trimmed = rawUrl.trim();
      let parsed: URL;
      try {
        parsed = new URL(trimmed);
      } catch {
        return;
      }
      if (parsed.protocol !== 'ello:') return;
      if (parsed.hostname.toLowerCase() === 'pair') {
        openAddHost({ initialPairingUri: trimmed });
        return;
      }
      setPendingRouteDeepLinks((prev) => {
        const next =
          prev.length >= 16 ? [...prev.slice(1), trimmed] : [...prev, trimmed];
        pendingRouteDeepLinksRef.current = next;
        return next;
      });
    });
  }, [openAddHost]);

  const cancelAddHost = useCallback(() => {
    if (target) {
      setSetup(null);
    }
  }, [target]);

  const probe = useCallback(
    async (baseUrl: string, token: string, signal?: AbortSignal) => {
      const timeout = new AbortController();
      const timer = setTimeout(() => {
        timeout.abort();
      }, PROBE_TIMEOUT_MS);
      const combined = signal
        ? AbortSignal.any([signal, timeout.signal])
        : timeout.signal;
      try {
        const useDesktopProxy = !shellOptions?.fetch && isElectronDesktop();
        const probeFetch =
          shellOptions?.fetch ??
          (useDesktopProxy
            ? createProxyFetch({
                source: 'manual',
                baseUrl,
                ephemeralToken: token,
                timeoutMs: PROBE_TIMEOUT_MS,
              })
            : undefined);
        await new ApiClient(
          {
            baseUrl,
            token: useDesktopProxy ? '' : token,
            timeoutMs: PROBE_TIMEOUT_MS,
          },
          probeFetch,
        ).health(combined);
      } finally {
        clearTimeout(timer);
      }
    },
    [shellOptions],
  );

  const disconnect = useCallback(
    async (forget = false) => {
      const previous = target?.connection ?? getPrefsState().connection;
      const profileId = previous
        ? resolveProfileIdForConnection(previous)
        : undefined;
      const credentialTarget: SavedConnection | null =
        previous && profileId && !previous.profileId
          ? { ...previous, profileId }
          : previous;
      try {
        if (forget && credentialTarget)
          await credentials.clear(credentialTarget);
      } catch (error) {
        logger.warn(
          'Failed to clear saved credentials; switching to disconnected state anyway',
          {
            error: error instanceof Error ? error.message : String(error),
          },
        );
      } finally {
        rotateSessionEpoch();
        setTarget(null);
        setSetup({
          kind: 'setup',
          error: null,
          previous,
          ...(profileId ? { replaceProfileId: profileId } : {}),
        });
      }
    },
    [credentials, rotateSessionEpoch, target],
  );

  const boot: Boot = useMemo(() => {
    if (setup) return setup;
    if (target && session)
      return { kind: 'ready', connection: target.connection, session };
    return { kind: 'loading' };
  }, [setup, target, session]);

  const value = useMemo(
    () => ({
      boot,
      credentials,
      connect,
      switchProfile,
      openAddHost,
      cancelAddHost,
      pendingRouteDeepLinks,
      consumePendingRouteDeepLinks,
      probe,
      disconnect,
    }),
    [
      boot,
      credentials,
      connect,
      switchProfile,
      openAddHost,
      cancelAddHost,
      pendingRouteDeepLinks,
      consumePendingRouteDeepLinks,
      probe,
      disconnect,
    ],
  );

  return (
    <QueryClientProvider key={queryState.epoch} client={queryState.client}>
      <ConnectionContext.Provider value={value}>
        {children}
      </ConnectionContext.Provider>
    </QueryClientProvider>
  );
}
