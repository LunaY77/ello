import { createContext, useContext } from 'react';

import type { Credentials } from './credentials';
import type { Shell } from './shell';

import type { ErrorView } from '@/lib/errors';
import type { SavedConnection } from '@/store/prefs';

/**
 * App 启动到连上外壳之前的阶段：
 * - `loading`：正在取 token；
 * - `setup`：没有可用的连接，显示连接页（`error` 是上一次失败的原因，例如本机 token 读不到）；
 * - `ready`：有地址和 token，`shell` 在运行，之后的连接状态看 `store/shell`。
 */
export type Boot =
  | { kind: 'loading' }
  | { kind: 'setup'; error: ErrorView | null; previous: SavedConnection | null }
  | { kind: 'ready'; connection: SavedConnection; shell: Shell };

export interface ConnectionContextValue {
  boot: Boot;
  credentials: Credentials;
  /** 保存并使用一个连接；token 为 null 时（本机）由 credentials 读取。 */
  connect: (connection: SavedConnection, token: string | null) => Promise<void>;
  /** 用一个地址和 token 试一次 `/v1/health`：失败时抛 ApiError 或 NetworkError。 */
  probe: (baseUrl: string, token: string) => Promise<void>;
  /** 回到连接页；`forget` 为 true 时同时清掉保存的 token。 */
  disconnect: (forget?: boolean) => Promise<void>;
}

export const ConnectionContext = createContext<ConnectionContextValue | null>(
  null,
);

export function useConnection(): ConnectionContextValue {
  const value = useContext(ConnectionContext);
  if (!value) throw new Error('useConnection 必须在 ConnectionProvider 内使用');
  return value;
}

/** 当前的外壳连接；还没连上时为 null。 */
export function useShell(): Shell | null {
  const boot = useConnection().boot;
  return boot.kind === 'ready' ? boot.shell : null;
}
