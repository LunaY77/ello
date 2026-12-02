import type {
  BrowserDevServer,
  BrowserHandoffReason,
  BrowserProfile,
} from '@/lib/desktop';
import type { MessageKey } from '@/lib/i18n';

export type BrowserRenderMode = 'desktop' | 'headless';

export type UrlTrustKind = 'https' | 'localhost' | 'http' | 'invalid';

export interface HeadlessSnapshotElement {
  ref: string;
  role: string;
  name: string;
  href?: string;
}

export interface HeadlessBrowserSnapshot {
  url: string;
  title: string;
  capturedAt?: string;
  screenshotDataUrl?: string;
  summary?: string;
  elements?: readonly HeadlessSnapshotElement[];
}

export interface BrowserLoadError {
  code: string;
  message?: string;
  url: string;
}

export const DEFAULT_BROWSER_PROFILES: readonly BrowserProfile[] = [
  {
    id: 'default',
    name: 'Default',
    partitionKey: 'persist:ello-profile-default',
    isDefault: true,
  },
  {
    id: 'work',
    name: 'Work',
    partitionKey: 'persist:ello-profile-work',
  },
  {
    id: 'clean',
    name: 'Clean',
    partitionKey: 'persist:ello-profile-clean',
  },
];

/** 校验并规范化浏览器地址栏输入；无效地址返回 null，绝不静默篡改用户错输入。 */
export function parseBrowserAddress(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;
  if (/\s/.test(trimmed)) return null;

  let candidate = trimmed;
  if (/^:\d{2,5}(\/.*)?$/.test(candidate)) {
    candidate = `http://localhost${candidate}`;
  } else if (/^(localhost|127\.0\.0\.1)(:\d+)?(\/|$)/i.test(candidate)) {
    candidate = `http://${candidate}`;
  } else if (!/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(candidate)) {
    if (!candidate.includes('.')) {
      return null;
    }
    candidate = `https://${candidate}`;
  }

  try {
    const parsed = new URL(candidate);
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
      return null;
    }
    if (!parsed.hostname) return null;
    if (parsed.pathname === '/' && !parsed.search && !parsed.hash) {
      return parsed.origin;
    }
    return parsed.toString();
  } catch {
    return null;
  }
}

/** 判定 URL 安全信任级别（HTTPS / 本地开发回环 / 明文 HTTP / 无效）。 */
export function classifyUrlTrust(rawUrl: string): UrlTrustKind {
  if (!rawUrl.trim()) return 'invalid';
  try {
    const parsed = new URL(rawUrl);
    if (
      parsed.hostname === 'localhost' ||
      parsed.hostname === '127.0.0.1' ||
      parsed.hostname === '::1'
    ) {
      return 'localhost';
    }
    if (parsed.protocol === 'https:') return 'https';
    if (parsed.protocol === 'http:') return 'http';
    return 'invalid';
  } catch {
    return 'invalid';
  }
}

/** 提取用于紧凑展示的 Host/Port 摘要。 */
export function formatCompactHost(rawUrl: string): string {
  try {
    const parsed = new URL(rawUrl);
    return parsed.host + (parsed.pathname === '/' ? '' : parsed.pathname);
  } catch {
    return rawUrl;
  }
}

/** 将 `browser.handoff_required` 的原因枚举映射为双语字典键。 */
export function handoffReasonMessageKey(
  reason: BrowserHandoffReason,
): MessageKey {
  switch (reason) {
    case 'passkey':
      return 'browser.handoffReasonPasskey';
    case 'captcha':
      return 'browser.handoffReasonCaptcha';
    case 'login':
      return 'browser.handoffReasonLogin';
    case 'payment':
      return 'browser.handoffReasonPayment';
    case 'permission':
      return 'browser.handoffReasonPermission';
    case 'other':
      return 'browser.handoffReasonOther';
  }
}

/** 为内置 Profile 提供双语展示名称，自定义 Profile 保留原名。 */
export function localizedProfileName(
  profile: BrowserProfile,
  t: (key: MessageKey) => string,
): string {
  switch (profile.id) {
    case 'default':
      return t('browser.profileDefault');
    case 'work':
      return t('browser.profileWork');
    case 'clean':
      return t('browser.profileClean');
    default:
      return profile.name;
  }
}

/** 从当前 localhost URL 派生回退本地服务胶囊（当未显式传入发现端口列表时）。 */
export function deriveLocalDevServers(
  explicitServers: readonly BrowserDevServer[] | undefined,
  currentUrl: string,
): readonly BrowserDevServer[] {
  if (explicitServers !== undefined) {
    return explicitServers;
  }
  try {
    const parsed = new URL(currentUrl);
    if (
      (parsed.hostname === 'localhost' || parsed.hostname === '127.0.0.1') &&
      parsed.port
    ) {
      const port = Number(parsed.port);
      if (Number.isInteger(port) && port > 0) {
        return [
          {
            port,
            host: parsed.hostname,
            url: `${parsed.protocol}//${parsed.host}`,
            processName: port === 5173 ? 'vite' : 'dev',
          },
        ];
      }
    }
  } catch {
    // 忽略无效 URL
  }
  return [];
}
