import type { ReactNode } from 'react';

import { ConnectionContext, type ConnectionEnv } from '../connection-context';

export function ConnectionProvider({
  env,
  children,
}: {
  env: ConnectionEnv;
  children: ReactNode;
}) {
  return (
    <ConnectionContext.Provider value={env}>
      {children}
    </ConnectionContext.Provider>
  );
}
