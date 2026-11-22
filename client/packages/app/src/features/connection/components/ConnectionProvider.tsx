import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from 'react';

import { ConnectionContext, type Boot } from '../model/context';
import {
  defaultCredentials,
  loadToken,
  type Credentials,
} from '../model/credentials';
import { Shell, type ShellOptions } from '../model/shell';

import { ApiClient } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { getPrefsState, type SavedConnection } from '@/store/prefs';

interface Props {
  children: ReactNode;
  credentials?: Credentials;
  /** 注入 fetch、sleep 等（测试与 Storybook）。 */
  shellOptions?: ShellOptions;
}

/**
 * 持有当前连接：启动时按保存的连接取 token 并启动 `Shell`；连接改变或卸载时停止旧的 `Shell`，
 * 它进行中的请求全部取消。
 */
export function ConnectionProvider({
  children,
  credentials: injected,
  shellOptions,
}: Props) {
  const [credentials] = useState(() => injected ?? defaultCredentials());
  const [target, setTarget] = useState<{
    connection: SavedConnection;
    token: string;
  } | null>(null);
  const [setup, setSetup] = useState<Extract<Boot, { kind: 'setup' }> | null>(
    null,
  );
  const [shell, setShell] = useState<Shell | null>(null);

  // 启动：有保存的连接就取 token。
  useEffect(() => {
    const saved = getPrefsState().connection;
    if (!saved) {
      setSetup({ kind: 'setup', error: null, previous: null });
      return;
    }
    let cancelled = false;
    loadToken(credentials, saved).then(
      (token) => {
        if (cancelled) return;
        if (token) setTarget({ connection: saved, token });
        else setSetup({ kind: 'setup', error: null, previous: saved });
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

  // 每个连接一个 Shell：effect 里创建与停止，StrictMode 的重复挂载也只留下一个在运行。
  useEffect(() => {
    if (!target) return;
    const next = new Shell(
      { baseUrl: target.connection.baseUrl, token: target.token },
      shellOptions,
    );
    next.start();
    setShell(next);
    return () => {
      next.stop();
      setShell((current) => (current === next ? null : current));
    };
  }, [target, shellOptions]);

  const connect = useCallback(
    async (connection: SavedConnection, token: string | null) => {
      // 本机连接的 token 只从本机读，调用方给的 token 不用。
      const given = connection.source === 'local' ? null : token;
      const value = given ?? (await loadToken(credentials, connection));
      if (!value) throw new Error('没有 token');
      if (given !== null) await credentials.save(connection, given);
      getPrefsState().saveConnection(connection);
      setSetup(null);
      setTarget({ connection, token: value });
    },
    [credentials],
  );

  const probe = useCallback(
    async (baseUrl: string, token: string) => {
      await new ApiClient({ baseUrl, token }, shellOptions?.fetch).health();
    },
    [shellOptions],
  );

  const disconnect = useCallback(
    async (forget = false) => {
      const previous = target?.connection ?? getPrefsState().connection;
      if (forget && previous) await credentials.clear(previous);
      setTarget(null);
      setSetup({ kind: 'setup', error: null, previous });
    },
    [credentials, target],
  );

  const boot: Boot = useMemo(() => {
    if (setup) return setup;
    if (target && shell)
      return { kind: 'ready', connection: target.connection, shell };
    return { kind: 'loading' };
  }, [setup, target, shell]);

  const value = useMemo(
    () => ({ boot, credentials, connect, probe, disconnect }),
    [boot, credentials, connect, probe, disconnect],
  );
  return (
    <ConnectionContext.Provider value={value}>
      {children}
    </ConnectionContext.Provider>
  );
}
