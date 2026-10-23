import { createContext } from 'react';

import type { ConnectionRegistry } from './api/registry';

/** 连接注册表与 Web 版登录；由 ConnectionProvider 提供。 */
export interface ConnectionEnv {
  registry: ConnectionRegistry;
  /** Web 版：带 token 重建同源连接。桌面版没有。 */
  login?(token: string, remember: boolean): void;
  logout?(): void;
}

export const ConnectionContext = createContext<ConnectionEnv | null>(null);
