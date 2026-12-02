import { isLoopbackUrl } from '@/lib/api';
import {
  clearRemoteToken,
  loadRemoteToken,
  readLocalToken,
  saveRemoteToken,
} from '@/lib/desktop';
import { isDesktop } from '@/lib/platform';
import type { SavedConnection } from '@/store/prefs';

/**
 * token 从哪来、存在哪。地址存在偏好（localStorage）里，token 从不进 localStorage：
 * - 桌面版“这台 Mac 上的 Ello”：每次启动由 Electron 主进程读 `$ELLO_HOME/run/api.token`，不保存；
 * - 桌面版手工填写：Electron `safeStorage` 加密写进 App 数据目录的 `remote-token.enc`（0600）；
 * - Web 版：sessionStorage，关掉标签页就没了。
 */
export interface Credentials {
  /** 能否读本机服务的 Token（只有桌面版能）。 */
  readonly localAvailable: boolean;
  /** 取 token；没有保存过时为 null。本机 token 读不到时抛错，带着原因。 */
  load(connection: SavedConnection): Promise<string | null>;
  save(connection: SavedConnection, token: string): Promise<void>;
  clear(connection: SavedConnection): Promise<void>;
}

export const SESSION_TOKEN_KEY = 'ello.token';

/** 本机的 Token 只能发往本机服务：“本机”连接的地址不是回环地址时拒绝取 Token。 */
export class LocalAddressError extends Error {
  constructor(baseUrl: string) {
    super(`本机连接的地址必须是 127.0.0.1 或 localhost，不能是 ${baseUrl}`);
    this.name = 'LocalAddressError';
  }
}

/**
 * 取一个连接的 token。所有读 token 的路径都经过这里：本机 token 只给回环地址，
 * 偏好被改成“本机 + 远端地址”时也不会把它发出去。
 */
export async function loadToken(
  credentials: Credentials,
  connection: SavedConnection,
): Promise<string | null> {
  if (connection.source === 'local' && !isLoopbackUrl(connection.baseUrl))
    throw new LocalAddressError(connection.baseUrl);
  return credentials.load(connection);
}

export const desktopCredentials: Credentials = {
  localAvailable: true,
  load: async (connection) => {
    if (connection.source === 'manual') return loadRemoteToken();
    if (!isLoopbackUrl(connection.baseUrl))
      throw new LocalAddressError(connection.baseUrl);
    return readLocalToken();
  },
  save: async (connection, token) => {
    if (connection.source === 'manual') await saveRemoteToken(token);
  },
  clear: async (connection) => {
    if (connection.source === 'manual') await clearRemoteToken();
  },
};

export const webCredentials: Credentials = {
  localAvailable: false,
  load: () => Promise.resolve(sessionStorage.getItem(SESSION_TOKEN_KEY)),
  save: (_connection, token) => {
    sessionStorage.setItem(SESSION_TOKEN_KEY, token);
    return Promise.resolve();
  },
  clear: () => {
    sessionStorage.removeItem(SESSION_TOKEN_KEY);
    return Promise.resolve();
  },
};

export function defaultCredentials(): Credentials {
  return isDesktop() ? desktopCredentials : webCredentials;
}
