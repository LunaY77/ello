import type { ElloClient, SessionState } from '@ello/client';

import { FakeServer } from './fake-server';
import { snapshot } from './session-builder';

export const SESSION_ID = 'a'.repeat(32);

/** 让 FakeServer 应答订阅：给出一个会话快照（缺省空闲）。 */
export function serveSession(
  server: FakeServer,
  overrides: Parameters<typeof snapshot>[0] = {},
): FakeServer {
  return server
    .on('session.subscribe', () => ({
      result: snapshot({ session_id: SESSION_ID, ...overrides }),
    }))
    .on('session.read', () => ({
      result: { records: [], has_more: false, displays: {}, summaries: {} },
    }))
    .on('session.input', () => ({ result: {} }));
}

/** 已连接时直接订阅（注册表创建的 client 由 connectAll 连接），否则先连接；返回 client 中的会话状态。 */
export async function openLiveSession(
  client: ElloClient,
): Promise<SessionState> {
  if (client.getSnapshot().connection.status === 'idle') await client.connect();
  else
    await new Promise<void>((resolve) => {
      const check = () =>
        client.getSnapshot().connection.status === 'connected' &&
        (stop(), resolve());
      const stop = client.subscribe(check);
      check();
    });
  await client.openSession(SESSION_ID);
  return client.getSnapshot().sessions[SESSION_ID]!;
}
