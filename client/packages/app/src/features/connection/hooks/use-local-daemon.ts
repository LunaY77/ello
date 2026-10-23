import type { ConnectionEntry } from '../api/registry';

import { useConnectionView } from '@/store/connections';

/**
 * 连接的是本机 daemon：桌面版的 local 连接，或握手带 ELLO_HOME 的连接（开发时 Web 版经代理连本机）。
 * 本机 daemon 新建会话必须给出执行目录；远端由 Server 使用 workspace。
 */
export function useIsLocalDaemon(entry: ConnectionEntry): boolean {
  const home = useConnectionView(
    entry.id,
    (state) => state?.handshake?.ello_home ?? null,
  );
  return entry.kind === 'local' || home !== null;
}
