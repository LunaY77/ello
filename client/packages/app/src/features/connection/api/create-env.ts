import type { ConnectionEnv } from '../connection-context';

import { ConnectionRegistry, originSpec } from './registry';
import { tauriConnector } from './tauri-transport';
import { clearToken, loadToken, saveToken } from './web';

import { isDesktop } from '@/lib/platform';

/** 本机连接的期限覆盖 `ello daemon start` 最长 30s 的启动等待。 */
const LOCAL_CONNECT_TIMEOUT_MS = 35_000;

/** 按运行形态建立连接：桌面版连接本机 daemon；Web 版连接同源 Server，认证失败时由登录页带 token 重连。 */
export function createConnectionEnv(): ConnectionEnv {
  if (isDesktop()) {
    const registry = new ConnectionRegistry([
      {
        id: 'local',
        label: '本机',
        kind: 'local',
        connector: tauriConnector,
        connectTimeoutMs: LOCAL_CONNECT_TIMEOUT_MS,
      },
    ]);
    registry.connectAll();
    return { registry };
  }
  const registry = new ConnectionRegistry([originSpec(loadToken())]);
  registry.connectAll();
  return {
    registry,
    login: (token, remember) => {
      saveToken(token, remember);
      registry.replace(originSpec(token));
    },
    logout: () => {
      clearToken();
      registry.replace(originSpec(null));
    },
  };
}
