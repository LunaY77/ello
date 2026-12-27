import { existsSync } from 'node:fs';
import path from 'node:path';

export const DEFAULT_DEV_APP_URL = 'http://127.0.0.1:5173';
const MAX_ELLO_PROTOCOL_URL_LENGTH = 2048;

function containsAsciiControlOrWhitespace(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code <= 0x20 || code === 0x7f) {
      return true;
    }
  }
  return false;
}

/**
 * 严格校验并规范化外部传入的 `ello://` 自定义协议 URL（防命令注入与异构协议走私）：
 * - 必须为 `ello://<target>` 且总长 `<= 2048`；
 * - 拒绝任何 ASCII 控制字符、空白符或反斜杠；
 * - 拒绝嵌入 userinfo（`ello://user:pass@...`）或空目标（`ello://`）。
 */
export function sanitizeElloProtocolUrl(raw: unknown): string | null {
  if (typeof raw !== 'string') {
    return null;
  }
  const trimmed = raw.trim();
  if (
    trimmed.length === 0 ||
    trimmed.length > MAX_ELLO_PROTOCOL_URL_LENGTH ||
    containsAsciiControlOrWhitespace(trimmed) ||
    trimmed.includes('\\')
  ) {
    return null;
  }
  if (!/^ello:\/\//i.test(trimmed)) {
    return null;
  }
  const normalizedScheme = `ello://${trimmed.slice('ello://'.length)}`;
  let parsed: URL;
  try {
    parsed = new URL(normalizedScheme);
  } catch {
    return null;
  }
  if (parsed.protocol !== 'ello:') {
    return null;
  }
  if (parsed.username || parsed.password) {
    return null;
  }
  const bodyAfterScheme = normalizedScheme.slice('ello://'.length);
  const firstTargetPart = bodyAfterScheme.split(/[/?#]/, 1)[0] ?? '';
  if (!firstTargetPart || firstTargetPart.includes('@')) {
    return null;
  }
  return normalizedScheme;
}

/** 从进程启动参数或 Windows/Linux `second-instance` 参数数组中提取全部合法 `ello://` 深链。 */
export function extractElloProtocolUrlsFromArgv(
  argv: readonly unknown[] | undefined,
): string[] {
  if (!Array.isArray(argv) || argv.length === 0) {
    return [];
  }
  const out: string[] = [];
  for (const arg of argv) {
    if (typeof arg !== 'string') continue;
    // Windows Shell 可能将带引号的参数传入，剥离首尾对称双引号后再走严格协议校验。
    const unquoted =
      arg.length >= 2 && arg.startsWith('"') && arg.endsWith('"')
        ? arg.slice(1, -1)
        : arg;
    const clean = sanitizeElloProtocolUrl(unquoted);
    if (clean && !out.includes(clean)) {
      out.push(clean);
    }
  }
  return out;
}

export interface ResolveDesktopEntryTargetOptions {
  currentDir: string;
  packageRoot: string;
  resourcesPath?: string;
  isPackaged?: boolean;
  env?: NodeJS.ProcessEnv;
  fileExists?: (candidatePath: string) => boolean;
}

export interface DesktopEntryTarget {
  appUrl?: string;
  distHtmlPath?: string;
}

/**
 * 解析桌面主窗口加载目标（兼顾 `app.isPackaged` 正式包、`run-electron-smoke.sh` 静态构建与 `desktop:dev` 开发态）：
 * 1. `ELLO_DESKTOP_APP_URL` 显式覆盖；
 * 2. `ELLO_DESKTOP_DIST_HTML` 显式覆盖；
 * 3. 打包内置渲染层候选：
 *    - `<packageRoot>/renderer/index.html`（`app.asar/renderer/index.html`）
 *    - `<resourcesPath>/renderer/index.html`
 *    - `<currentDir>/../../app/dist/index.html`（Monorepo workspace 构建产物）
 * 4. 若 `isPackaged === true` 且所有静态 HTML 均缺失，直接抛出明确启动错误，绝不在正式包中静默回退 `127.0.0.1:5173` 白屏；
 * 5. 未打包且无静态构建产物时回退至 `http://127.0.0.1:5173`。
 */
export function resolveDesktopEntryTarget(
  options: ResolveDesktopEntryTargetOptions,
): DesktopEntryTarget {
  const env = options.env ?? process.env;
  const fileExists = options.fileExists ?? existsSync;

  const envAppUrl = env.ELLO_DESKTOP_APP_URL?.trim();
  if (envAppUrl) {
    return { appUrl: envAppUrl };
  }

  const envDistHtml = env.ELLO_DESKTOP_DIST_HTML?.trim();
  if (envDistHtml) {
    return { distHtmlPath: envDistHtml };
  }

  const htmlCandidates = [
    path.join(options.packageRoot, 'renderer', 'index.html'),
    ...(options.resourcesPath
      ? [path.join(options.resourcesPath, 'renderer', 'index.html')]
      : []),
    path.resolve(options.currentDir, '../../app/dist/index.html'),
  ];

  for (const candidate of htmlCandidates) {
    if (fileExists(candidate)) {
      return { distHtmlPath: candidate };
    }
  }

  if (options.isPackaged) {
    throw new Error(
      `Bundled renderer index.html not found in packaged Ello app (checked: ${htmlCandidates.join(', ')})`,
    );
  }

  return { appUrl: DEFAULT_DEV_APP_URL };
}
