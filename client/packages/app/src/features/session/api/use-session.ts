import { RpcError, type ElloClient, type SessionState } from '@ello/client';
import { useEffect, useState } from 'react';

import { describeError, type ErrorView } from '@/lib/errors';
import { useConnectionView } from '@/store/connections';
import { getPrefsState } from '@/store/prefs';

export type OpenState =
  | { phase: 'opening' }
  | { phase: 'open' }
  | { phase: 'missing' }
  | { phase: 'failed'; error: ErrorView };

/**
 * 订阅路由指向的会话：连接就绪后打开，切走或卸载时退订。快照到达前保持上一次的状态，
 * 由调用方决定何时显示骨架。
 */
export function useOpenSession(
  connectionId: string,
  client: ElloClient | undefined,
  sessionId: string,
): OpenState {
  const connected = useConnectionView(
    connectionId,
    (state) => state?.connection.status === 'connected',
  );
  const [state, setState] = useState<OpenState>({ phase: 'opening' });
  useEffect(() => {
    if (!client || !connected) return;
    const controller = new AbortController();
    setState((previous) =>
      previous.phase === 'open' ? previous : { phase: 'opening' },
    );
    client
      .openSession(sessionId, { signal: controller.signal })
      .then(() => {
        if (controller.signal.aborted) return;
        setState({ phase: 'open' });
        getPrefsState().visit(connectionId, sessionId);
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return;
        if (error instanceof RpcError && error.code === 'B2001') {
          getPrefsState().forget(connectionId, sessionId);
          setState({ phase: 'missing' });
        } else setState({ phase: 'failed', error: describeError(error) });
      });
    return () => {
      controller.abort();
      client.closeSession(sessionId);
    };
  }, [client, connected, connectionId, sessionId]);
  return state;
}

/** 一个已订阅会话的投影；没有订阅时为 undefined。 */
export function useSessionState(
  connectionId: string,
  sessionId: string | null,
): SessionState | undefined {
  return useConnectionView(connectionId, (state) =>
    sessionId ? state?.sessions[sessionId] : undefined,
  );
}
