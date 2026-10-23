import { useContext, useSyncExternalStore } from 'react';

import type { ConnectionEntry, ConnectionRegistry } from '../api/registry';
import { ConnectionContext, type ConnectionEnv } from '../connection-context';

export function useConnectionEnv(): ConnectionEnv {
  const env = useContext(ConnectionContext);
  if (!env) throw new Error('ConnectionProvider is missing');
  return env;
}

export function useConnectionRegistry(): ConnectionRegistry {
  return useConnectionEnv().registry;
}

/** 连接条目列表（增删时更新），稳定顺序：local、远端；Web 版只有 origin。 */
export function useConnectionEntries(): readonly ConnectionEntry[] {
  const registry = useConnectionRegistry();
  return useSyncExternalStore(
    (listener) => registry.subscribe(listener),
    () => registry.entries(),
  );
}

export function useConnectionEntry(
  id: string | undefined,
): ConnectionEntry | undefined {
  const entries = useConnectionEntries();
  return id === undefined
    ? undefined
    : entries.find((entry) => entry.id === id);
}
