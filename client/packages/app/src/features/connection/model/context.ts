import { createContext, useContext } from 'react';

import type { ConnectionSession } from './connection-session';
import type { Credentials } from './credentials';

import type { ErrorView } from '@/lib/errors';
import type { SavedConnection } from '@/store/prefs';

export type Boot =
  | { kind: 'loading' }
  | { kind: 'setup'; error: ErrorView | null; previous: SavedConnection | null }
  | { kind: 'ready'; connection: SavedConnection; session: ConnectionSession };

export interface ConnectionContextValue {
  boot: Boot;
  credentials: Credentials;
  connect: (connection: SavedConnection, token: string | null) => Promise<void>;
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
  if (!value) throw new Error('useConnection 必须在 ConnectionProvider 内使用');
  return value;
}

export function useConnectionSession(): ConnectionSession | null {
  const boot = useConnection().boot;
  return boot.kind === 'ready' ? boot.session : null;
}

/** `useConnectionSession` 的别名，便于渐进迁移。 */
export function useShell(): ConnectionSession | null {
  return useConnectionSession();
}
