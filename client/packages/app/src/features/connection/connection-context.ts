import { createContext } from 'react';

import type { ConnectionRegistry } from './api/registry';

/** 连接注册表与 Web 版登录；由 ConnectionProvider 提供。 */
export interface ConnectionEnv {
  registry: ConnectionRegistry;
  /** Web 版：带 token 重建同源连接。桌面版没有。 */
  login?(token: string, remember: boolean): void;
  logout?(): void;
  /** 桌面版：按 remotes.toml 重建远端连接（设置页保存或删除远端之后调用）。 */
  reloadRemotes?(): Promise<void>;
}

export const ConnectionContext = createContext<ConnectionEnv | null>(null);
