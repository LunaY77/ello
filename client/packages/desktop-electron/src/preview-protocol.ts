import { randomBytes } from 'node:crypto';
import { lstatSync, readFileSync, realpathSync } from 'node:fs';
import path from 'node:path';

import type { ElectronRuntime, ElectronWebContents } from './electron-types.js';

/** 自定义隔离预览协议，仅用于右分屏本地 HTML/资源沙箱预览，绝不放宽主浏览器 `file:` 限制。 */
export const ELLO_PREVIEW_SCHEME = 'ello-preview';

/** 内存态独立隔离 Partition（无 `persist:` 前缀，零主浏览器 Cookie、零 Node/IPC 注入）。 */
export const ELLO_PREVIEW_PARTITION = 'ello-doc-preview';

/** `::ello-visual` 沙箱 iframe 的 frame name 前缀，用于主进程拦截一切二次跳转。 */
export const ELLO_VISUAL_FRAME_NAME_PREFIX = 'ello-visual:';

const MAX_PREVIEW_FILE_BYTES = 16 * 1024 * 1024;
const DEFAULT_TOKEN_TTL_MS = 60 * 60 * 1000;
const MAX_ACTIVE_TOKENS = 256;

const PREVIEW_CSP_HEADER = [
  "default-src 'none'",
  "script-src 'unsafe-inline'",
  "style-src 'unsafe-inline'",
  "img-src 'self' data: blob:",
  "font-src 'self' data:",
  "media-src 'self' data: blob:",
  "connect-src 'none'",
  "form-action 'none'",
  "base-uri 'none'",
  "object-src 'none'",
  "frame-src 'none'",
].join('; ');

const MIME_BY_EXT: Record<string, string> = {
  '.html': 'text/html; charset=utf-8',
  '.htm': 'text/html; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.mjs': 'text/javascript; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.jpg': 'image/jpeg',
  '.jpeg': 'image/jpeg',
  '.webp': 'image/webp',
  '.gif': 'image/gif',
  '.txt': 'text/plain; charset=utf-8',
  '.md': 'text/markdown; charset=utf-8',
};

/** 通过桌面 IPC 授权 `ello-preview://` 仅允许的 HTML 扩展名白名单。 */
export const HTML_PREVIEW_EXTENSIONS = ['.html', '.htm'] as const;

export interface PreviewAuthorizationEntry {
  readonly token: string;
  readonly resolvedFilePath: string;
  readonly resolvedRootPath: string;
  readonly allowedExtensions?: readonly string[];
  readonly expiresAt: number;
}

export interface AuthorizePreviewFileInput {
  filePath: string;
  allowedRoot: string;
  ttlMs?: number;
  /** 可选扩展名白名单（如 `['.html', '.htm']`），在 `realpathSync` 之后强制校验，杜绝同名符号链接绕过。 */
  allowedExtensions?: readonly string[];
}

export interface AuthorizedPreviewResult {
  token: string;
  previewUrl: string;
  partition: string;
  expiresAt: number;
}

function isPathInsideRoot(resolvedFile: string, resolvedRoot: string): boolean {
  const rel = path.relative(resolvedRoot, resolvedFile);
  if (!rel) return true;
  return !rel.startsWith('..') && !path.isAbsolute(rel);
}

function inferMimeType(filePath: string): string {
  const ext = path.extname(filePath).toLowerCase();
  return MIME_BY_EXT[ext] ?? 'application/octet-stream';
}

/**
 * 管理已授权的 `ello-preview://` 本地预览文件令牌：
 * - 强制 `realpathSync` 校验路径落于 `allowedRoot` 边界内，防止 `..` 穿越与符号链接逃逸；
 * - 拒绝目录、特殊设备及超大文件（上限 16 MiB）；
 * - 带 TTL 与有界容量（最多 256 条），避免内存泄漏。
 */
export class PreviewAuthorizationRegistry {
  private readonly entries = new Map<string, PreviewAuthorizationEntry>();
  private readonly now: () => number;

  constructor(options?: { now?: () => number }) {
    this.now = options?.now ?? Date.now;
  }

  private pruneExpired(): void {
    const current = this.now();
    for (const [token, entry] of this.entries) {
      if (entry.expiresAt <= current) {
        this.entries.delete(token);
      }
    }
  }

  authorizeFile(input: AuthorizePreviewFileInput): AuthorizedPreviewResult {
    this.pruneExpired();

    const rawFile = input.filePath.trim();
    const rawRoot = input.allowedRoot.trim();
    if (!rawFile || !rawRoot) {
      throw new Error('filePath and allowedRoot are required for preview');
    }

    const resolvedRoot = realpathSync(rawRoot);
    const resolvedFile = realpathSync(rawFile);

    if (!isPathInsideRoot(resolvedFile, resolvedRoot)) {
      throw new Error(
        'Refused to authorize preview file outside allowed workspace root',
      );
    }

    const stat = lstatSync(resolvedFile);
    if (!stat.isFile()) {
      throw new Error('Preview target must be a regular file');
    }
    if (stat.size > MAX_PREVIEW_FILE_BYTES) {
      throw new Error('Preview file exceeds 16 MiB safety limit');
    }
    const normalizedExts = input.allowedExtensions?.map((ext) =>
      ext.toLowerCase(),
    );
    if (
      normalizedExts &&
      normalizedExts.length > 0 &&
      !normalizedExts.includes(path.extname(resolvedFile).toLowerCase())
    ) {
      throw new Error(
        `Refused to authorize unsupported preview file extension: ${path.extname(resolvedFile) || '(none)'}`,
      );
    }

    if (this.entries.size >= MAX_ACTIVE_TOKENS) {
      const oldestKey = this.entries.keys().next().value;
      if (oldestKey) {
        this.entries.delete(oldestKey);
      }
    }

    const token = randomBytes(24).toString('hex');
    const ttl = Math.max(
      1_000,
      Math.min(
        24 * 60 * 60 * 1000,
        Math.floor(input.ttlMs ?? DEFAULT_TOKEN_TTL_MS),
      ),
    );
    const expiresAt = this.now() + ttl;

    this.entries.set(token, {
      token,
      resolvedFilePath: resolvedFile,
      resolvedRootPath: resolvedRoot,
      allowedExtensions: normalizedExts,
      expiresAt,
    });

    const baseName = encodeURIComponent(path.basename(resolvedFile));
    return {
      token,
      previewUrl: `${ELLO_PREVIEW_SCHEME}://local/${token}/${baseName}`,
      partition: ELLO_PREVIEW_PARTITION,
      expiresAt,
    };
  }

  revoke(token: string): boolean {
    return this.entries.delete(token);
  }

  clear(): void {
    this.entries.clear();
  }

  size(): number {
    this.pruneExpired();
    return this.entries.size;
  }

  /** 解析并响应 `ello-preview://local/<token>/<filename>` 请求（Fail-Closed）。 */
  handleRequest(requestUrl: string): Response {
    this.pruneExpired();

    let parsed: URL;
    try {
      parsed = new URL(requestUrl);
    } catch {
      return new Response('Invalid preview URL', { status: 400 });
    }

    if (
      parsed.protocol !== `${ELLO_PREVIEW_SCHEME}:` ||
      parsed.hostname !== 'local'
    ) {
      return new Response('Forbidden preview origin', { status: 403 });
    }

    const segments = parsed.pathname.split('/').filter(Boolean);
    const token = segments[0];
    if (!token) {
      return new Response('Missing preview token', { status: 403 });
    }

    const entry = this.entries.get(token);
    if (!entry || entry.expiresAt <= this.now()) {
      this.entries.delete(token);
      return new Response('Preview token expired or unauthorized', {
        status: 403,
      });
    }

    try {
      const liveResolved = realpathSync(entry.resolvedFilePath);
      if (!isPathInsideRoot(liveResolved, entry.resolvedRootPath)) {
        return new Response('Preview path escaped allowed root', {
          status: 403,
        });
      }
      if (
        entry.allowedExtensions &&
        entry.allowedExtensions.length > 0 &&
        !entry.allowedExtensions.includes(
          path.extname(liveResolved).toLowerCase(),
        )
      ) {
        return new Response('Preview file extension is not permitted', {
          status: 403,
        });
      }
      const stat = lstatSync(liveResolved);
      if (!stat.isFile() || stat.size > MAX_PREVIEW_FILE_BYTES) {
        return new Response('Preview target invalid or too large', {
          status: 403,
        });
      }
      const content = readFileSync(liveResolved);
      const mimeType = inferMimeType(liveResolved);
      return new Response(new Uint8Array(content), {
        status: 200,
        headers: {
          'Content-Type': mimeType,
          'Content-Security-Policy': PREVIEW_CSP_HEADER,
          'X-Content-Type-Options': 'nosniff',
          'Cache-Control': 'no-store',
          'Referrer-Policy': 'no-referrer',
        },
      });
    } catch {
      return new Response('Preview file not found', { status: 404 });
    }
  }
}

/**
 * 在隔离分区 `ello-doc-preview` 注册 `ello-preview://` 自定义协议处理器。
 * 不污染主浏览器会话，不授予 Node/IPC 访问权限。
 */
export function registerElloPreviewProtocol(
  runtime: Pick<ElectronRuntime, 'session' | 'protocol'>,
  registry: PreviewAuthorizationRegistry,
): () => void {
  const handler = (request: Request): Response =>
    registry.handleRequest(request.url);

  const previewSession = runtime.session.fromPartition(ELLO_PREVIEW_PARTITION);
  let registeredOnSession = false;
  let registeredGlobal = false;

  if (previewSession.protocol?.handle) {
    previewSession.protocol.handle(ELLO_PREVIEW_SCHEME, handler);
    registeredOnSession = true;
  }

  if (runtime.protocol?.handle) {
    runtime.protocol.handle(ELLO_PREVIEW_SCHEME, handler);
    registeredGlobal = true;
  }

  return () => {
    if (registeredOnSession) {
      previewSession.protocol?.unhandle?.(ELLO_PREVIEW_SCHEME);
    }
    if (registeredGlobal) {
      runtime.protocol?.unhandle?.(ELLO_PREVIEW_SCHEME);
    }
  };
}

interface ElectronFrameNavigateDetails {
  preventDefault?: () => void;
  url?: string;
  frame?: { name?: string } | null;
}

/**
 * 在 Electron 主进程监听 `will-frame-navigate`，拦截 `ello-visual:*` 沙箱 iframe 的一切二次跳转。
 * 兼容 Electron 40 事件对象签名 `(details)` 及旧式 `(event, url, ...)` 签名。
 */
export function attachElloVisualFrameGuard(
  webContents: Pick<ElectronWebContents, 'on' | 'removeListener'>,
): () => void {
  const handleWillFrameNavigate = (rawDetails: unknown) => {
    if (!rawDetails || typeof rawDetails !== 'object') return;
    const details = rawDetails as ElectronFrameNavigateDetails;
    const frameName =
      typeof details.frame?.name === 'string' ? details.frame.name : '';
    if (frameName.startsWith(ELLO_VISUAL_FRAME_NAME_PREFIX)) {
      details.preventDefault?.();
    }
  };

  webContents.on('will-frame-navigate', handleWillFrameNavigate);

  return () => {
    webContents.removeListener('will-frame-navigate', handleWillFrameNavigate);
  };
}
