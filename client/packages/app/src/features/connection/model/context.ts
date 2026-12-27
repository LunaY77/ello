import { createContext, useContext } from 'react';

import type { ConnectionSession } from './connection-session';
import type { Credentials } from './credentials';

import type { ErrorView } from '@/lib/errors';
import type { SavedConnection, SavedHostProfile } from '@/store/prefs';

export type Boot =
  | { kind: 'loading' }
  | {
      kind: 'setup';
      error: ErrorView | null;
      previous: SavedConnection | null;
      /** 从侧栏/设置「+ 添加主机」进入时为 true，允许顶部返回原激活主机。 */
      canGoBack?: boolean;
      /** 401「重新配对」进入时携带原主机书签 ID，配对成功后原地更新该书签位。 */
      replaceProfileId?: string;
      /** 由 `ello://pair?...` 协议深链透传的完整配对 URI（保留全部查询参数）。 */
      initialPairingUri?: string;
      /** 递增序号，确保重复点击同一条 `ello://pair` 链接时仍重新预填连接页。 */
      pairingUriNonce?: number;
    }
  | { kind: 'ready'; connection: SavedConnection; session: ConnectionSession };

export interface ConnectionContextValue {
  boot: Boot;
  credentials: Credentials;
  connect: (connection: SavedConnection, token: string | null) => Promise<void>;
  /** 秒切至指定已保存主机书签：原子销毁旧 QueryClient、关闭旧 SSE 并切换凭据。 */
  switchProfile?: (profile: SavedHostProfile) => Promise<void>;
  /** 打开添加主机/重新配对视图（保留返回能力、指定替换书签 ID 或透传 `ello://pair` 链接）。 */
  openAddHost?: (options?: {
    replaceProfileId?: string;
    initialPairingUri?: string;
  }) => void;
  /** 从「+ 添加主机」返回原先已激活的主机连接。 */
  cancelAddHost?: () => void;
  /** 尚未连接时暂存的非 `pair` 路由型 `ello://` 深链队列，连接就绪后由 `RootRoute` 消费跳转。 */
  pendingRouteDeepLinks?: readonly string[];
  /** 一次性取出并清空暂存的路由型 `ello://` 深链队列。 */
  consumePendingRouteDeepLinks?: () => string[];
  probe: (
    baseUrl: string,
    token: string,
    signal?: AbortSignal,
  ) => Promise<void>;
  disconnect: (forget?: boolean) => Promise<void>;
}

export const ConnectionContext = createContext<ConnectionContextValue | null>(
  null,
);

export function useConnection(): ConnectionContextValue {
  const value = useContext(ConnectionContext);
  if (!value) {
    throw new Error('useConnection must be used within ConnectionProvider');
  }
  return value;
}

export function useConnectionSession(): ConnectionSession | null {
  const boot = useConnection().boot;
  return boot.kind === 'ready' ? boot.session : null;
}

/** `useConnectionSession` 的简写别名。 */
export function useShell(): ConnectionSession | null {
  return useConnectionSession();
}
