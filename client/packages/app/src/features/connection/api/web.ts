/** Web 版：同源 WebSocket 地址与 token 的存取。token 不进入偏好 store。 */

import { env } from '@/config/env';

const TOKEN_KEY = 'ello.token';

export function originUrl(loc: Location = location): string {
  const scheme = loc.protocol === 'https:' ? 'wss:' : 'ws:';
  return `${scheme}//${loc.host}${env.wsPath}`;
}

/** 勾选“记住”时在 localStorage，否则在 sessionStorage（刷新可恢复、关闭标签页失效）。 */
export function loadToken(): string | null {
  return localStorage.getItem(TOKEN_KEY) ?? sessionStorage.getItem(TOKEN_KEY);
}

export function saveToken(token: string, remember: boolean): void {
  clearToken();
  (remember ? localStorage : sessionStorage).setItem(TOKEN_KEY, token);
}

export function clearToken(): void {
  localStorage.removeItem(TOKEN_KEY);
  sessionStorage.removeItem(TOKEN_KEY);
}
