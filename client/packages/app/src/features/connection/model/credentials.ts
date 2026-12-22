import { isLoopbackUrl } from '@/lib/api';
import {
  clearRemoteToken,
  hasDesktopToken,
  saveRemoteToken,
} from '@/lib/desktop';
import { pickText, type Locale } from '@/lib/i18n';
import { isDesktop } from '@/lib/platform';
import { getPrefsState, type SavedConnection } from '@/store/prefs';

/**
 * 凭据从哪来、存在哪。地址存在偏好（localStorage）里，Token 绝不进 localStorage：
 * - Electron 桌面版（`managedByHostProxy: true`）：主进程持有本机 `api.token` 与 `safeStorage` 加密的
 *   `remote-token.enc`，渲染进程仅通过 `proxyHasToken` 感知布尔状态，明文 Token 永不离开主进程；
 * - 纯浏览器 Web 版：存放在 `sessionStorage`，关闭标签页即销毁。
 */
export interface Credentials {
  /** 能否连接本机服务（只有桌面版支持）。 */
  readonly localAvailable: boolean;
  /** 是否由 Electron 主进程代理层独占持有并注入 Token（为 true 时渲染进程零明文 Token）。 */
  readonly managedByHostProxy?: boolean;
  /** 仅查询是否持有可用凭据（不返回明文）。 */
  has?(connection: SavedConnection): Promise<boolean>;
  /** Web / 测试模式下读取明文 Token；桌面代理模式下恒返回 null。 */
  load(connection: SavedConnection): Promise<string | null>;
  save(connection: SavedConnection, token: string): Promise<void>;
  clear(connection: SavedConnection): Promise<void>;
}

/** 凭据解析结果：桌面代理态仅标记可用性，不向渲染层传递任何明文 Token。 */
export type ResolvedCredential =
  { kind: 'proxy' } | { kind: 'token'; token: string } | { kind: 'missing' };

export const SESSION_TOKEN_KEY = 'ello.token';

/** 本机凭据只能用于回环地址：偏好被篡改为“本机 + 远端地址”时立即拒绝。 */
export class LocalAddressError extends Error {
  constructor(baseUrl: string, locale: Locale = getPrefsState().locale) {
    super(
      pickText(locale, {
        zh: `本机连接的地址必须是 127.0.0.1 或 localhost，不能是 ${baseUrl}`,
        en: `Local connection address must be 127.0.0.1 or localhost, not ${baseUrl}`,
      }),
    );
    this.name = 'LocalAddressError';
  }
}

/**
 * 统一解析连接凭据（所有启动与连接路径都经由这里校验本机回环约束）：
 * - Electron 桌面代理模式下仅返回 `{ kind: 'proxy' } | { kind: 'missing' }`，绝不拉取明文 Token；
 * - Web / 单测模式下返回 `{ kind: 'token', token } | { kind: 'missing' }`。
 */
export async function resolveCredential(
  credentials: Credentials,
  connection: SavedConnection,
): Promise<ResolvedCredential> {
  if (connection.source === 'local' && !isLoopbackUrl(connection.baseUrl)) {
    throw new LocalAddressError(connection.baseUrl);
  }
  if (credentials.managedByHostProxy) {
    const present = credentials.has ? await credentials.has(connection) : false;
    return present ? { kind: 'proxy' } : { kind: 'missing' };
  }
  const token = await credentials.load(connection);
  return token ? { kind: 'token', token } : { kind: 'missing' };
}

/**
 * 取一个连接的明文 token（仅 Web / 单测模式有效；Electron 桌面代理模式下返回 null）。
 * 同样强制校验本机回环地址约束。
 */
export async function loadToken(
  credentials: Credentials,
  connection: SavedConnection,
): Promise<string | null> {
  if (connection.source === 'local' && !isLoopbackUrl(connection.baseUrl)) {
    throw new LocalAddressError(connection.baseUrl);
  }
  return credentials.load(connection);
}

export const desktopCredentials: Credentials = {
  localAvailable: true,
  managedByHostProxy: true,
  has: async (connection) => {
    if (connection.source === 'local' && !isLoopbackUrl(connection.baseUrl)) {
      throw new LocalAddressError(connection.baseUrl);
    }
    return hasDesktopToken(
      connection.source,
      connection.source === 'local' ? undefined : connection.profileId,
    );
  },
  load: (connection) => {
    if (connection.source === 'local' && !isLoopbackUrl(connection.baseUrl)) {
      return Promise.reject(new LocalAddressError(connection.baseUrl));
    }
    // Electron 模式下明文 Token 永不出主进程
    return Promise.resolve(null);
  },
  save: async (connection, token) => {
    if (connection.source !== 'local') {
      await saveRemoteToken(token, connection.profileId);
    }
  },
  clear: async (connection) => {
    if (connection.source !== 'local') {
      await clearRemoteToken(connection.profileId);
    }
  },
};

function webTokenKey(connection: SavedConnection): string {
  return connection.profileId
    ? `${SESSION_TOKEN_KEY}.${connection.profileId}`
    : SESSION_TOKEN_KEY;
}

export const webCredentials: Credentials = {
  localAvailable: false,
  has: (connection) =>
    Promise.resolve(
      Boolean(
        sessionStorage.getItem(webTokenKey(connection)) ??
        (connection.profileId
          ? null
          : sessionStorage.getItem(SESSION_TOKEN_KEY)),
      ),
    ),
  load: (connection) =>
    Promise.resolve(
      sessionStorage.getItem(webTokenKey(connection)) ??
        (connection.profileId
          ? null
          : sessionStorage.getItem(SESSION_TOKEN_KEY)),
    ),
  save: (connection, token) => {
    sessionStorage.setItem(webTokenKey(connection), token);
    if (!connection.profileId) {
      sessionStorage.setItem(SESSION_TOKEN_KEY, token);
    }
    return Promise.resolve();
  },
  clear: (connection) => {
    sessionStorage.removeItem(webTokenKey(connection));
    if (!connection.profileId) {
      sessionStorage.removeItem(SESSION_TOKEN_KEY);
    }
    return Promise.resolve();
  },
};

export function defaultCredentials(): Credentials {
  return isDesktop() ? desktopCredentials : webCredentials;
}
