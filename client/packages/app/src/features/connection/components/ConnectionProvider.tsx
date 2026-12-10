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

import { ApiClient } from '@/lib/api';
import { createProxyFetch, isElectronDesktop } from '@/lib/desktop';
import { describeError } from '@/lib/errors';
import { logger } from '@/lib/logger';
import {
  getPrefsActions,
  getPrefsState,
  type SavedConnection,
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

/**
 * 持有当前连接与每连接独立的 `QueryClient`：连接改变或卸载时销毁旧的 `ConnectionSession` 与缓存。
 */
export function ConnectionProvider({
  children,
  credentials: injected,
  shellOptions,
}: Props) {
  const [credentials] = useState(() => injected ?? defaultCredentials());
  const [queryState, setQueryState] = useState(() => ({
    epoch: 0,
    client: createConnectionQueryClient(),
  }));
  const queryClientRef = useRef(queryState.client);
  queryClientRef.current = queryState.client;

  const [target, setTarget] = useState<{
    connection: SavedConnection;
    token: string;
  } | null>(null);
  const [setup, setSetup] = useState<Extract<Boot, { kind: 'setup' }> | null>(
    null,
  );
  const [session, setSession] = useState<ConnectionSession | null>(null);

  useEffect(() => {
    const saved = getPrefsState().connection;
    if (!saved) {
      setSetup({ kind: 'setup', error: null, previous: null });
      return;
    }
    let cancelled = false;
    resolveCredential(credentials, saved).then(
      (resolved) => {
        if (cancelled) return;
        if (resolved.kind === 'proxy') {
          // Electron 主进程代理独占凭据：渲染进程内存零明文 Token
          setTarget({ connection: saved, token: '' });
        } else if (resolved.kind === 'token') {
          setTarget({ connection: saved, token: resolved.token });
        } else {
          setSetup({ kind: 'setup', error: null, previous: saved });
        }
      },
      (error: unknown) => {
        if (cancelled) return;
        setSetup({
          kind: 'setup',
          error: describeError(error),
          previous: saved,
        });
      },
    );
    return () => {
      cancelled = true;
    };
  }, [credentials]);

  useEffect(() => {
    if (!target) return;
    const resolvedFetch =
      shellOptions?.fetch ??
      (isElectronDesktop()
        ? createProxyFetch({
            source: target.connection.source,
            baseUrl: target.connection.baseUrl,
          })
        : undefined);
    const next = new ConnectionSession(
      { baseUrl: target.connection.baseUrl, token: target.token },
      {
        ...shellOptions,
        fetch: resolvedFetch,
        queryClient: queryClientRef.current,
      },
    );
    next.start();
    setSession(next);
    return () => {
      next.stop();
      setSession((current) => (current === next ? null : current));
    };
  }, [target, shellOptions]);

  const connect = useCallback(
    async (connection: SavedConnection, token: string | null) => {
      const given = connection.source === 'local' ? null : token;
      let rendererToken = '';

      if (credentials.managedByHostProxy) {
        if (given !== null) {
          // 远端 Token 直接落盘到主进程 safeStorage，随后立刻丢弃渲染层明文引用
          await credentials.save(connection, given);
        } else {
          const resolved = await resolveCredential(credentials, connection);
          if (resolved.kind === 'missing') {
            throw new Error(
              '未找到本机服务凭据，请确认 ello serve 已启动或手动填写 Token',
            );
          }
        }
      } else {
        let value = given;
        if (value === null) {
          const resolved = await resolveCredential(credentials, connection);
          value = resolved.kind === 'token' ? resolved.token : null;
        }
        if (!value) throw new Error('没有 token');
        if (given !== null) await credentials.save(connection, given);
        rendererToken = value;
      }

      getPrefsActions().saveConnection(connection);
      queryClientRef.current.clear();
      setQueryState((prev) => ({
        epoch: prev.epoch + 1,
        client: createConnectionQueryClient(),
      }));
      setSetup(null);
      setTarget({ connection, token: rendererToken });
    },
    [credentials],
  );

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
      try {
        if (forget && previous) await credentials.clear(previous);
      } catch (error) {
        logger.warn('清理保存的凭据失败，仍切换到未连接状态', {
          error: error instanceof Error ? error.message : String(error),
        });
      } finally {
        queryClientRef.current.clear();
        setQueryState((prev) => ({
          epoch: prev.epoch + 1,
          client: createConnectionQueryClient(),
        }));
        setTarget(null);
        setSetup({ kind: 'setup', error: null, previous });
      }
    },
    [credentials, target],
  );

  const boot: Boot = useMemo(() => {
    if (setup) return setup;
    if (target && session)
      return { kind: 'ready', connection: target.connection, session };
    return { kind: 'loading' };
  }, [setup, target, session]);

  const value = useMemo(
    () => ({ boot, credentials, connect, probe, disconnect }),
    [boot, credentials, connect, probe, disconnect],
  );

  return (
    <QueryClientProvider key={queryState.epoch} client={queryState.client}>
      <ConnectionContext.Provider value={value}>
        {children}
      </ConnectionContext.Provider>
    </QueryClientProvider>
  );
}
