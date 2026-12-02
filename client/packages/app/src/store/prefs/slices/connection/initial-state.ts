export const DEFAULT_BASE_URL = 'http://127.0.0.1:8765';

/**
 * 记住的连接：只有地址和 token 从哪来，token 本身不在这里。
 * - `local`：桌面版“使用这台 Mac 上的 Ello”，每次启动由 Electron 主进程读本机的 `run/api.token`；
 * - `manual`：手工填的地址；token 在桌面版经 Electron `safeStorage` 加密存 0600 文件，Web 版存 sessionStorage。
 */
export interface SavedConnection {
  source: 'local' | 'manual';
  baseUrl: string;
}

export interface PrefsConnectionState {
  /** 还没连接过时为 null，App 显示连接页。 */
  connection: SavedConnection | null;
}

export const initialConnectionState: PrefsConnectionState = {
  connection: null,
};
