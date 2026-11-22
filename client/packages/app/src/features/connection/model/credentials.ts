import { isDesktop } from '@/lib/platform';
import {
  clearRemoteToken,
  loadRemoteToken,
  readLocalToken,
  saveRemoteToken,
} from '@/lib/tauri';
import type { SavedConnection } from '@/store/prefs';

/**
 * token 从哪来、存在哪。地址存在偏好（localStorage）里，token 从不进 localStorage：
 * - 桌面版“这台 Mac 上的 Ello”：每次启动由 Tauri 命令读 `$ELLO_HOME/run/api.token`，不保存；
 * - 桌面版手工填写：Tauri 命令写进 App 数据目录的 `remote-token`（0600）；
 * - Web 版：sessionStorage，关掉标签页就没了。
 */
export interface Credentials {
  /** 能否读本机外壳的 token（只有桌面版能）。 */
  readonly localAvailable: boolean;
  /** 取 token；没有保存过时为 null。本机 token 读不到时抛错，带着原因。 */
  load(connection: SavedConnection): Promise<string | null>;
  save(connection: SavedConnection, token: string): Promise<void>;
  clear(connection: SavedConnection): Promise<void>;
}

export const SESSION_TOKEN_KEY = 'ello.token';

export const desktopCredentials: Credentials = {
  localAvailable: true,
  load: (connection) =>
    connection.source === 'local' ? readLocalToken() : loadRemoteToken(),
  save: async (connection, token) => {
    if (connection.source === 'manual') await saveRemoteToken(token);
  },
  clear: async (connection) => {
    if (connection.source === 'manual') await clearRemoteToken();
  },
};

export const webCredentials: Credentials = {
  localAvailable: false,
  load: async () => sessionStorage.getItem(SESSION_TOKEN_KEY),
  save: async (_connection, token) =>
    sessionStorage.setItem(SESSION_TOKEN_KEY, token),
  clear: async () => sessionStorage.removeItem(SESSION_TOKEN_KEY),
};

export function defaultCredentials(): Credentials {
  return isDesktop() ? desktopCredentials : webCredentials;
}
