import {
  buildImageAttachmentFromDataUrl,
  type BrowserDevServer,
  type BrowserHandoffReason,
} from '@/lib/desktop';
import type { MessageKey } from '@/lib/i18n';
import type { Attachment } from '@/store/composer-drafts';

export type BrowserRenderMode = 'desktop' | 'headless';

export type UrlTrustKind = 'https' | 'localhost' | 'file' | 'http' | 'invalid';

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

export type BrowserLoadErrorKind =
  'port_offline' | 'crashed' | 'timeout' | 'generic';

/** 将浏览器加载错误码归类为可恢复空态类别（本地端口未启动 / 渲染进程崩溃 / 超时 / 通用失败）。 */
export function classifyBrowserLoadError(
  error: BrowserLoadError,
): BrowserLoadErrorKind {
  const normalized = error.code.trim().toUpperCase();
  if (
    normalized.includes('CONNECTION_REFUSED') ||
    normalized.includes('ECONNREFUSED')
  ) {
    return 'port_offline';
  }
  if (
    normalized.includes('CRASH') ||
    normalized.includes('RENDER_PROCESS_GONE') ||
    normalized.includes('KILLED') ||
    normalized.includes('OOM')
  ) {
    return 'crashed';
  }
  if (normalized.includes('TIMED_OUT') || normalized.includes('TIMEOUT')) {
    return 'timeout';
  }
  return 'generic';
}

export interface BrowserSubTabSeed {
  browser_tab_id: string;
  url: string;
  title?: string;
}

let subTabSeq = 0;

/** 生成符合 `btab_` 前缀约定的唯一 `browser_tab_id`（严禁 `browser_page_id`）。 */
export function createBrowserSubTabId(): string {
  subTabSeq += 1;
  const suffix =
    typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function'
      ? crypto.randomUUID().replace(/-/g, '').slice(0, 8)
      : `${Date.now().toString(36)}${subTabSeq.toString(36)}`;
  return `btab_${suffix}`;
}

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
    if (parsed.protocol === 'file:') {
      return parsed.pathname && parsed.pathname !== '/'
        ? parsed.toString()
        : null;
    }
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

/** 判定 URL 安全信任级别（HTTPS / 本地开发回环 / 本地文件 / 明文 HTTP / 无效）。 */
export function classifyUrlTrust(rawUrl: string): UrlTrustKind {
  if (!rawUrl.trim()) return 'invalid';
  try {
    const parsed = new URL(rawUrl);
    if (parsed.protocol === 'file:') return 'file';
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

/** 提取用于紧凑展示的 Host/Port 摘要或本地文件名。 */
export function formatCompactHost(rawUrl: string): string {
  try {
    const parsed = new URL(rawUrl);
    if (parsed.protocol === 'file:') {
      const decoded = decodeURIComponent(parsed.pathname);
      const parts = decoded.split('/').filter(Boolean);
      if (parts.length >= 2) {
        return `${parts[parts.length - 2]}/${parts[parts.length - 1]}`;
      }
      return parts[0] ?? decoded;
    }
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

/** 将网页截屏 data URL 构造为可直接挂载进会话草稿的 PNG 图片附件。 */
export function buildBrowserScreenshotAttachment(
  dataUrl: string,
  pageUrl: string,
  now: Date = new Date(),
): Attachment | null {
  let hostPart = 'page';
  try {
    const parsed = new URL(pageUrl);
    if (parsed.protocol === 'file:') {
      const base = decodeURIComponent(parsed.pathname)
        .split('/')
        .filter(Boolean)
        .at(-1)
        ?.replace(/[^a-zA-Z0-9.-]/g, '');
      if (base) hostPart = base.slice(0, 32);
    } else {
      const host = parsed.hostname.replace(/[^a-zA-Z0-9.-]/g, '');
      if (host) hostPart = host.slice(0, 32);
    }
  } catch {
    // 使用默认前缀
  }
  const pad = (n: number) => String(n).padStart(2, '0');
  const stamp = `${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}`;
  return buildImageAttachmentFromDataUrl(
    dataUrl,
    `screenshot-${hostPart}-${stamp}.png`,
    'bshot',
  );
}

/** 从当前 localhost URL 派生回退本地服务胶囊（仅在空态引导页展示）。 */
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
