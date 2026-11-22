import type { ConnectionEnv } from '../connection-context';

import { ConnectionRegistry, originSpec } from './registry';
import { clearToken, loadToken, saveToken } from './web';

import { isDesktop } from '@/lib/platform';

/** 按运行形态建立连接：Web 版连接同源 Server，认证失败时由登录页带 token 重连；桌面版暂无连接。 */
export function createConnectionEnv(): ConnectionEnv {
  if (isDesktop()) return { registry: new ConnectionRegistry([]) };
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
