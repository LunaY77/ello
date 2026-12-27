import type { Locale } from '../i18n';

import type {
  BrowserAgentCursorEvent,
  BrowserCaptureFreezeFrameResult,
  BrowserElementCommentDeletedEvent,
  BrowserElementCommentEvent,
  BrowserElementCommentUpdatedEvent,
  BrowserHandoffEvent,
  BrowserInspectLabels,
  BrowserScreenshotRect,
  BrowserScreenshotResult,
  BrowserSyncedCommentPin,
  BrowserTabBounds,
  BrowserTabSnapshot,
  DesktopBrowserDownloadDecision,
  DesktopLocale,
  DesktopLogLevel,
  DesktopQuitHoldPromptEvent,
  DesktopReadLocalTextFileResult,
  DesktopResolveBrowserDownloadResult,
  DesktopThemeSource,
  DesktopThemeState,
  DesktopTitlebarDoubleClickResult,
  DesktopUnreadBadgeRequest,
  DesktopUnreadBadgeResult,
  DesktopUpdateStatus,
  ElloDesktopBridge,
  OpenInOutcome,
  OpenInTarget,
  ProxySseEventPayload,
  ProxyTokenSource,
} from './types';

export interface ProxyFetchOptions {
  source: ProxyTokenSource;
  baseUrl: string;
  profileId?: string;
  ephemeralToken?: string;
  anonymous?: boolean;
  timeoutMs?: number;
}

export const DEFAULT_LOCAL_API_PORT = 18421;
export const DESKTOP_NOT_ELECTRON_CODE = 'DESKTOP_NOT_ELECTRON' as const;

/** 非 Electron 桌面环境的双语错误文案。 */
export function desktopNotElectronMessage(locale: Locale = 'zh-CN'): string {
  return locale === 'en'
    ? 'Not running in the Electron desktop app'
    : '当前不在 Electron 桌面环境中';
}

/** 非 Electron 桌面环境调用桌面专属桥接能力时抛出的结构化错误（可经 `describeError(err, locale)` 映射）。 */
export class DesktopEnvironmentError extends Error {
  readonly code = DESKTOP_NOT_ELECTRON_CODE;

  constructor(locale: Locale = 'zh-CN') {
    super(desktopNotElectronMessage(locale));
    this.name = 'DesktopEnvironmentError';
  }
}

/** 剥离 Electron IPC `Error invoking remote method '...'` 原始前缀，避免向用户暴露内部通道堆栈。 */
export function sanitizeDesktopIpcErrorMessage(raw: string): string {
  let text = raw.trim();
  text = text.replace(
    /^(?:Error:\s*)?Error invoking remote method ['"][^'"]+['"]:\s*/i,
    '',
  );
  text = text.replace(/^Error:\s*/i, '').trim();
  return text || raw.trim();
}

/** 将 IPC 抛出的异常标准化为 `Error`，确保界面拿到可读失败原因。 */
function normalizeBridgeError(error: unknown): Error {
  if (error instanceof DesktopEnvironmentError) {
    return error;
  }
  const raw =
    error instanceof Error
      ? error.message
      : error && typeof error === 'object' && 'message' in error
        ? String(error.message)
        : String(error);
  const cleaned = sanitizeDesktopIpcErrorMessage(raw);
  return new Error(cleaned, { cause: error });
}

/** 读取当前 Electron Preload 注入的桌面桥接对象；纯 Web 环境返回 null。 */
export function getElectronDesktopBridge(): ElloDesktopBridge | null {
  if (typeof window === 'undefined') return null;
  const candidate = window.elloDesktop as
    Partial<ElloDesktopBridge> | undefined;
  if (!candidate || candidate.isElectron !== true) {
    return null;
  }
  return candidate as ElloDesktopBridge;
}

function requireElectronDesktopBridge(
  locale: Locale = 'zh-CN',
): ElloDesktopBridge {
  const bridge = getElectronDesktopBridge();
  if (!bridge) {
    throw new DesktopEnvironmentError(locale);
  }
  return bridge;
}

/** 当前是否运行于 Electron 桌面壳层中。 */
export function isElectronDesktop(): boolean {
  return getElectronDesktopBridge() !== null;
}

/** 从本机 `$ELLO_HOME/run/server.json` 探测活跃服务端口；非桌面环境或未发现时回退 `18421`。 */
export async function getLocalApiPort(): Promise<number> {
  const bridge = getElectronDesktopBridge();
  if (!bridge || typeof bridge.getLocalApiPort !== 'function') {
    return DEFAULT_LOCAL_API_PORT;
  }
  try {
    const port = await bridge.getLocalApiPort();
    if (Number.isInteger(port) && port >= 1 && port <= 65535) {
      return port;
    }
    return DEFAULT_LOCAL_API_PORT;
  } catch {
    return DEFAULT_LOCAL_API_PORT;
  }
}

/** 设置 Electron 桌面渲染进程的真实缩放倍率（限幅 `0.75..1.5`）；非桌面环境返回 null。 */
export function desktopSetZoomFactor(factor: number): number | null {
  const bridge = getElectronDesktopBridge();
  if (!bridge || typeof bridge.setZoomFactor !== 'function') {
    return null;
  }
  return bridge.setZoomFactor(factor);
}

/** 将远端/配对主机 Token 加密保存至桌面安全存储（按 `profileId` 隔离，明文永不回传渲染进程）。 */
export async function saveRemoteToken(
  token: string,
  profileId?: string,
): Promise<void> {
  try {
    const bridge = requireElectronDesktopBridge();
    if (profileId !== undefined) {
      await bridge.saveRemoteToken(token, profileId);
    } else {
      await bridge.saveRemoteToken(token);
    }
  } catch (error) {
    throw normalizeBridgeError(error);
  }
}

/** 清除桌面安全存储中的远端/配对主机 Token（传入 `profileId` 时仅清理目标主机，不影响其他主机）。 */
export async function clearRemoteToken(profileId?: string): Promise<void> {
  try {
    const bridge = requireElectronDesktopBridge();
    if (profileId !== undefined) {
      await bridge.clearRemoteToken(profileId);
    } else {
      await bridge.clearRemoteToken();
    }
  } catch (error) {
    throw normalizeBridgeError(error);
  }
}

/** 检查桌面主进程是否持有指定来源（及可选 `profileId`）的主 Token（不向渲染器暴露明文）。 */
export async function hasDesktopToken(
  source: ProxyTokenSource,
  profileId?: string,
): Promise<boolean> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return false;
  try {
    return profileId !== undefined
      ? await bridge.proxyHasToken(source, profileId)
      : await bridge.proxyHasToken(source);
  } catch (error) {
    throw normalizeBridgeError(error);
  }
}

function decodeBase64(base64: string): Uint8Array<ArrayBuffer> {
  if (!base64) return new Uint8Array(new ArrayBuffer(0));
  const binary = atob(base64);
  const buffer = new ArrayBuffer(binary.length);
  const bytes = new Uint8Array(buffer);
  for (let i = 0; i < binary.length; i += 1) {
    bytes[i] = binary.charCodeAt(i);
  }
  return bytes;
}

/**
 * 优先直接消费 Electron IPC Structured Clone 传入的 `Uint8Array`（零 Base64 编解码），
 * 通过跨 Realm 安全的 `ArrayBuffer.isView` 识别（兼容 `contextIsolation` 与 jsdom），
 * 仅在未提供 `Uint8Array` 时回退解码 Base64。
 */
function resolveProxyBinaryBytes(
  bytes: Uint8Array | null | undefined,
  base64: string | null | undefined,
): Uint8Array<ArrayBuffer> {
  if (bytes !== undefined && bytes !== null && ArrayBuffer.isView(bytes)) {
    if (bytes instanceof Uint8Array && bytes.buffer instanceof ArrayBuffer) {
      return bytes as Uint8Array<ArrayBuffer>;
    }
    const view = new Uint8Array(
      bytes.buffer,
      bytes.byteOffset,
      bytes.byteLength,
    );
    if (view.buffer instanceof ArrayBuffer) {
      return view as Uint8Array<ArrayBuffer>;
    }
    const copy = new Uint8Array(new ArrayBuffer(view.byteLength));
    copy.set(view);
    return copy;
  }
  if (typeof base64 === 'string' && base64.length > 0) {
    return decodeBase64(base64);
  }
  return new Uint8Array(new ArrayBuffer(0));
}

function hasProxyStartErrorBody(started: {
  bodyBytes?: Uint8Array | null;
  bodyBase64?: string | null;
}): boolean {
  return (
    (started.bodyBytes !== undefined && started.bodyBytes !== null) ||
    (started.bodyBase64 !== undefined && started.bodyBase64 !== null)
  );
}

const MAX_EARLY_SSE_EVENTS_PER_STREAM = 256;

interface ProxySseDemuxer {
  beginStart: () => void;
  endStart: () => void;
  attachStream: (
    streamId: string,
    handler: (payload: ProxySseEventPayload) => void,
  ) => void;
  detachStream: (streamId: string) => void;
}

const sseDemuxerByBridge = new WeakMap<ElloDesktopBridge, ProxySseDemuxer>();

/**
 * 为每个桌面桥接实例维护唯一一条 `onProxySseEvent` 订阅并按 `streamId` O(1) 路由分发：
 * - 多条并发 SSE 流共享单个 IPC 监听，避免每个分片唤醒全部流过滤闭包；
 * - 仅在存在在途 `proxySseStart` 握手时按 `streamId` 有界缓存抢跑帧，握手完成后即刻排空清理；
 * - 当最后一条活跃流关闭/取消时自动退订底层 IPC 监听，零监听器泄漏。
 */
function getProxySseDemuxer(bridge: ElloDesktopBridge): ProxySseDemuxer {
  const existing = sseDemuxerByBridge.get(bridge);
  if (existing) return existing;

  const listeners = new Map<string, (payload: ProxySseEventPayload) => void>();
  const earlyEventsByStreamId = new Map<string, ProxySseEventPayload[]>();
  let pendingStarts = 0;
  let unlisten: (() => void) | null = null;

  const maybeUnsubscribe = () => {
    if (pendingStarts === 0) {
      earlyEventsByStreamId.clear();
    }
    if (pendingStarts === 0 && listeners.size === 0 && unlisten) {
      const stop = unlisten;
      unlisten = null;
      stop();
    }
  };

  const ensureSubscribed = () => {
    if (unlisten !== null) return;
    unlisten = bridge.onProxySseEvent((payload) => {
      const target = listeners.get(payload.streamId);
      if (target) {
        target(payload);
        return;
      }
      if (pendingStarts > 0) {
        const queue = earlyEventsByStreamId.get(payload.streamId);
        if (queue) {
          if (queue.length < MAX_EARLY_SSE_EVENTS_PER_STREAM) {
            queue.push(payload);
          }
        } else {
          earlyEventsByStreamId.set(payload.streamId, [payload]);
        }
      }
    });
  };

  const demuxer: ProxySseDemuxer = {
    beginStart: () => {
      pendingStarts += 1;
      ensureSubscribed();
    },
    endStart: () => {
      pendingStarts = Math.max(0, pendingStarts - 1);
      maybeUnsubscribe();
    },
    attachStream: (streamId, handler) => {
      listeners.set(streamId, handler);
      pendingStarts = Math.max(0, pendingStarts - 1);
      const early = earlyEventsByStreamId.get(streamId);
      if (early) {
        earlyEventsByStreamId.delete(streamId);
        for (const event of early) {
          if (!listeners.has(streamId)) break;
          handler(event);
        }
      }
      maybeUnsubscribe();
    },
    detachStream: (streamId) => {
      listeners.delete(streamId);
      earlyEventsByStreamId.delete(streamId);
      maybeUnsubscribe();
    },
  };

  sseDemuxerByBridge.set(bridge, demuxer);
  return demuxer;
}

function createAbortError(reason?: unknown): DOMException {
  if (reason instanceof DOMException && reason.name === 'AbortError') {
    return reason;
  }
  return new DOMException('The operation was aborted.', 'AbortError');
}

function extractHeaders(
  input: RequestInfo | URL,
  init?: RequestInit,
): Record<string, string> {
  const result: Record<string, string> = {};
  const merged = new Headers(
    input instanceof Request ? input.headers : undefined,
  );
  if (init?.headers) {
    new Headers(init.headers).forEach((value, key) => {
      merged.set(key, value);
    });
  }
  merged.forEach((value, key) => {
    if (key.toLowerCase() === 'authorization') return;
    result[key] = value;
  });
  return result;
}

function extractPath(rawUrl: string, baseUrl: string): string {
  const normalizedBase = baseUrl
    .trim()
    .replace(/\/+$/, '')
    .replace(/\/v1$/, '');
  if (rawUrl.startsWith(normalizedBase)) {
    const rest = rawUrl.slice(normalizedBase.length);
    return rest.startsWith('/') ? rest : `/${rest}`;
  }
  const parsed = new URL(rawUrl);
  return `${parsed.pathname}${parsed.search}`;
}

function buildResponse(
  status: number,
  headers: [string, string][],
  body: BodyInit | null,
): Response {
  const headerObj = new Headers();
  for (const [key, value] of headers) {
    headerObj.append(key, value);
  }
  const nullBodyStatus = status === 204 || status === 205 || status === 304;
  return new Response(nullBodyStatus ? null : body, {
    status,
    headers: headerObj,
  });
}

async function readBodyText(
  input: RequestInfo | URL,
  init?: RequestInit,
): Promise<string | undefined> {
  if (init?.body !== undefined && init.body !== null) {
    if (typeof init.body === 'string') return init.body;
    return await new Response(init.body).text();
  }
  if (input instanceof Request && input.body !== null) {
    return await input.clone().text();
  }
  return undefined;
}

function raceAbort<T>(
  promise: Promise<T>,
  signal?: AbortSignal | null,
): Promise<T> {
  if (!signal) return promise;
  if (signal.aborted) return Promise.reject(createAbortError(signal.reason));
  return new Promise<T>((resolve, reject) => {
    const onAbort = () => {
      reject(createAbortError(signal.reason));
    };
    signal.addEventListener('abort', onAbort, { once: true });
    promise.then(
      (value) => {
        signal.removeEventListener('abort', onAbort);
        resolve(value);
      },
      (error: unknown) => {
        signal.removeEventListener('abort', onAbort);
        reject(normalizeBridgeError(error));
      },
    );
  });
}

/**
 * 创建受控 Electron 主进程 `fetch` 适配器：所有 HTTP 与 SSE 请求经主进程代理转发，
 * 主 Bearer Token 始终留在主进程，不进入渲染器 JS。
 */
export function createProxyFetch(options: ProxyFetchOptions): typeof fetch {
  return async (
    input: RequestInfo | URL,
    init?: RequestInit,
  ): Promise<Response> => {
    const bridge = requireElectronDesktopBridge();
    const signal =
      init?.signal ?? (input instanceof Request ? input.signal : undefined);
    if (signal?.aborted) throw createAbortError(signal.reason);

    const rawUrl =
      typeof input === 'string'
        ? input
        : input instanceof URL
          ? input.toString()
          : input.url;
    const method = (
      init?.method ?? (input instanceof Request ? input.method : 'GET')
    ).toUpperCase();
    const reqPath = extractPath(rawUrl, options.baseUrl);
    const headers = extractHeaders(input, init);
    const accept = Object.entries(headers).find(
      ([k]) => k.toLowerCase() === 'accept',
    )?.[1];
    const isSse =
      method === 'GET' &&
      (accept?.includes('text/event-stream') || reqPath.includes('/stream'));

    if (isSse) {
      const demuxer = getProxySseDemuxer(bridge);
      demuxer.beginStart();

      let abortedBeforeStart = false;
      const startPromise = bridge
        .proxySseStart({
          source: options.source,
          baseUrl: options.baseUrl,
          path: reqPath,
          headers,
          ...(options.profileId !== undefined
            ? { profileId: options.profileId }
            : {}),
          ephemeralToken: options.ephemeralToken,
        })
        .then((res) => {
          if (abortedBeforeStart && !hasProxyStartErrorBody(res)) {
            void bridge.proxySseStop(res.streamId).catch(() => undefined);
          }
          return res;
        })
        .catch((error: unknown) => {
          throw normalizeBridgeError(error);
        });

      let started;
      try {
        started = await raceAbort(startPromise, signal);
      } catch (error) {
        abortedBeforeStart = true;
        demuxer.endStart();
        throw error;
      }

      if (hasProxyStartErrorBody(started)) {
        demuxer.endStart();
        return buildResponse(
          started.status,
          started.headers,
          resolveProxyBinaryBytes(started.bodyBytes, started.bodyBase64),
        );
      }

      const streamId = started.streamId;
      let closed = false;

      const cleanup = () => {
        if (closed) return;
        closed = true;
        demuxer.detachStream(streamId);
        void bridge.proxySseStop(streamId).catch(() => undefined);
      };

      const stream = new ReadableStream<Uint8Array>({
        start(controller) {
          const onAbort = () => {
            cleanup();
            try {
              controller.error(createAbortError(signal?.reason));
            } catch {
              // stream 已关闭时忽略。
            }
          };

          if (signal?.aborted) {
            demuxer.endStart();
            onAbort();
            return;
          }
          signal?.addEventListener('abort', onAbort, { once: true });

          const handlePayload = (payload: ProxySseEventPayload) => {
            if (closed || payload.streamId !== streamId) return;
            if (payload.type === 'data') {
              controller.enqueue(
                resolveProxyBinaryBytes(
                  payload.chunkBytes,
                  payload.chunkBase64,
                ),
              );
            } else if (payload.type === 'end') {
              signal?.removeEventListener('abort', onAbort);
              cleanup();
              controller.close();
            } else {
              signal?.removeEventListener('abort', onAbort);
              cleanup();
              controller.error(new Error(payload.message));
            }
          };

          demuxer.attachStream(streamId, handlePayload);
        },
        cancel() {
          cleanup();
        },
      });

      return buildResponse(started.status, started.headers, stream);
    }

    const body = await readBodyText(input, init);
    const response = await raceAbort(
      bridge
        .proxyHttp({
          source: options.source,
          baseUrl: options.baseUrl,
          method,
          path: reqPath,
          headers,
          body,
          timeoutMs: options.timeoutMs,
          ...(options.profileId !== undefined
            ? { profileId: options.profileId }
            : {}),
          ...(options.anonymous ? { anonymous: true } : {}),
          ephemeralToken: options.ephemeralToken,
        })
        .catch((error: unknown) => {
          throw normalizeBridgeError(error);
        }),
      signal,
    );

    return buildResponse(
      response.status,
      response.headers,
      resolveProxyBinaryBytes(response.bodyBytes, response.bodyBase64),
    );
  };
}

function serializeLogContext(
  context: Record<string, unknown>,
): Record<string, string> {
  const result: Record<string, string> = {};
  for (const [key, value] of Object.entries(context)) {
    if (value === undefined) continue;
    result[key] = typeof value === 'string' ? value : JSON.stringify(value);
  }
  return result;
}

/** 桥接前端诊断日志至 Electron 主进程；纯 Web 模式下安全空操作。 */
export async function desktopLog(
  level: DesktopLogLevel,
  message: string,
  context?: Record<string, unknown>,
): Promise<void> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return;
  try {
    const serialized =
      context && Object.keys(context).length > 0
        ? serializeLogContext(context)
        : undefined;
    await bridge.desktopLog(level, message, serialized);
  } catch {
    // 日志桥接失败不影响主流程。
  }
}

/** 桌面端通知授权查询：Electron 无法同步读取系统通知开关真实状态，恒返回 true（由 notify.ts 映射为 unknown）。 */
export function desktopNotificationRequest(): Promise<boolean> {
  return Promise.resolve(isElectronDesktop());
}

/** 订阅 Electron 系统通知点击事件，回调带回发出时分配的 id。 */
export function desktopOnNotificationClick(
  callback: (id: number) => void,
): Promise<() => void> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) {
    return Promise.resolve(() => undefined);
  }
  const unsub = bridge.onNotificationClick((payload) => {
    callback(payload.id);
  });
  return Promise.resolve(unsub);
}

/** 发送一条带 id 的 Electron 系统通知；点击时通过 `desktopOnNotificationClick` 带回该 id。 */
export async function desktopNotify(
  id: number,
  title: string,
  body: string,
): Promise<void> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return;
  await bridge.showNotification(id, title, body);
}

/**
 * 在 Finder / VS Code / Terminal / 自定义应用中打开本地路径（决策 A9）。
 * 纯 Web 模式下优雅降级为复制路径到剪贴板（`Copy Path`），绝不经由 HTTP 暴露远程 RCE。
 */
export async function desktopOpenIn(
  target: OpenInTarget,
  targetPath: string,
  customApp?: string,
): Promise<OpenInOutcome> {
  const trimmed = targetPath.trim();
  if (!trimmed) {
    return { ok: false, error: 'Path must not be empty' };
  }

  const bridge = getElectronDesktopBridge();
  if (bridge) {
    try {
      const result = await bridge.openIn(target, trimmed, customApp);
      return {
        ok: true,
        mode: 'desktop',
        target: result.target,
        path: result.path,
      };
    } catch (err) {
      return {
        ok: false,
        error: err instanceof Error ? err.message : String(err),
      };
    }
  }

  // 纯 Web 降级：复制路径到剪贴板
  try {
    if (
      typeof navigator !== 'undefined' &&
      typeof navigator.clipboard.writeText === 'function'
    ) {
      await navigator.clipboard.writeText(trimmed);
      return { ok: true, mode: 'clipboard', target, path: trimmed };
    }
    return { ok: false, error: 'Clipboard unavailable' };
  } catch (err) {
    return {
      ok: false,
      error: err instanceof Error ? err.message : String(err),
    };
  }
}

/** 仅允许打开 `http:` 与 `https:` 外部链接；桌面端走 Electron shell，Web 端走新标签页。 */
export async function desktopOpenExternalUrl(
  rawUrl: string,
): Promise<'desktop' | 'window' | 'rejected'> {
  const trimmed = rawUrl.trim();
  if (!/^https?:\/\//i.test(trimmed)) {
    return 'rejected';
  }
  const bridge = getElectronDesktopBridge();
  if (bridge) {
    try {
      await bridge.openExternalUrl(trimmed);
      return 'desktop';
    } catch {
      return 'rejected';
    }
  }
  if (typeof window !== 'undefined') {
    window.open(trimmed, '_blank', 'noopener,noreferrer');
    return 'window';
  }
  return 'rejected';
}

/** 设置桌面防休眠开关（Web 模式下返回 false）。 */
export async function desktopSetKeepAwake(enabled: boolean): Promise<boolean> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return false;
  const res = await bridge.setKeepAwake(enabled);
  return res.enabled;
}

/** 设置桌面长按退出守卫开关（Web 模式下返回 false）。 */
export async function desktopSetQuitHold(enabled: boolean): Promise<boolean> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return false;
  const res = await bridge.setQuitHold(enabled);
  return res.enabled;
}

/** 订阅桌面端 `Quit: Hold` 退出拦截提示事件；纯 Web 环境返回空清理函数。 */
export function desktopOnQuitHoldPrompt(
  callback: (payload: DesktopQuitHoldPromptEvent) => void,
): () => void {
  const bridge = getElectronDesktopBridge();
  if (!bridge || typeof bridge.onQuitHoldPrompt !== 'function') {
    return () => undefined;
  }
  return bridge.onQuitHoldPrompt(callback);
}

/** 计算未读数字与 P0 `Needs you` 对应的角标文本。 */
export function formatUnreadBadgeText(
  count: number,
  hasNeedsYou = false,
): string {
  const safeCount =
    typeof count === 'number' && Number.isFinite(count)
      ? Math.max(0, Math.floor(count))
      : 0;
  if (safeCount > 99) return '99+';
  if (safeCount > 0) return String(safeCount);
  return hasNeedsYou ? '•' : '';
}

/** 计算带未读数或 P0 `Needs you` 提示的窗口标题文本。 */
export function formatUnreadWindowTitle(
  count: number,
  hasNeedsYou = false,
  baseTitle = 'Ello',
): string {
  const cleanBase = baseTitle.trim() || 'Ello';
  const safeCount =
    typeof count === 'number' && Number.isFinite(count)
      ? Math.max(0, Math.floor(count))
      : 0;
  if (safeCount > 99) return `(99+) ${cleanBase}`;
  if (safeCount > 0) return `(${String(safeCount)}) ${cleanBase}`;
  if (hasNeedsYou) return `(•) ${cleanBase}`;
  return cleanBase;
}

/** 同步桌面端 `nativeTheme.themeSource` 与原生窗口背景色（防白屏闪烁）；纯 Web 环境返回 null。 */
export async function desktopSetThemeSource(
  themeSource: DesktopThemeSource,
): Promise<DesktopThemeState | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge || typeof bridge.setThemeSource !== 'function') {
    return null;
  }
  try {
    return await bridge.setThemeSource(themeSource);
  } catch {
    return null;
  }
}

/** 同步桌面主进程界面语言（驱动托盘菜单与下载拦截文案双语切换）；纯 Web 环境返回 null。 */
export async function desktopSetLocale(
  locale: DesktopLocale,
): Promise<{ locale: DesktopLocale } | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge || typeof bridge.setLocale !== 'function') {
    return null;
  }
  try {
    return await bridge.setLocale(locale);
  } catch {
    return null;
  }
}

/**
 * 同步桌面端未读会话数与 P0 `Needs you` 角标（macOS `app.dock.setBadge`、跨平台 `app.setBadgeCount` 与窗口标题）；
 * 纯 Web 环境下同步更新 `document.title` 并返回 null。
 */
export async function desktopSetUnreadBadge(
  request: DesktopUnreadBadgeRequest,
): Promise<DesktopUnreadBadgeResult | null> {
  const safeCount =
    typeof request.count === 'number' && Number.isFinite(request.count)
      ? Math.max(0, Math.floor(request.count))
      : 0;
  const safeNeedsYou = Boolean(request.hasNeedsYou);
  const windowTitle = formatUnreadWindowTitle(
    safeCount,
    safeNeedsYou,
    request.title,
  );
  if (typeof document !== 'undefined') {
    document.title = windowTitle;
  }
  const bridge = getElectronDesktopBridge();
  if (!bridge || typeof bridge.setUnreadBadge !== 'function') {
    return null;
  }
  try {
    return await bridge.setUnreadBadge({
      count: safeCount,
      hasNeedsYou: safeNeedsYou,
      ...(request.title !== undefined ? { title: request.title } : {}),
    });
  } catch {
    return null;
  }
}

export const setUnreadBadge = desktopSetUnreadBadge;

/** 唤起、取消最小化并置顶聚焦桌面主窗口；纯 Web 环境返回 false。 */
export async function desktopFocusWindow(): Promise<boolean> {
  const bridge = getElectronDesktopBridge();
  if (!bridge || typeof bridge.focusWindow !== 'function') {
    return false;
  }
  try {
    const res = await bridge.focusWindow();
    return res.focused;
  } catch {
    return false;
  }
}

/** 创建或同步桌面原生 `WebContentsView` 标签页；纯 Web 环境返回 null。 */
export async function createDesktopBrowserTab(options: {
  browserTabId: string;
  profileId: string;
  url: string;
  bounds?: BrowserTabBounds;
  allowedLocalRoot?: string;
}): Promise<BrowserTabSnapshot | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return null;
  return await bridge.createBrowserTab(options);
}

/** 同步 `ResizeObserver` 测得的 `WebContentsView` 像素边界；纯 Web 环境静默跳过。 */
export async function syncBrowserTabBounds(
  browserTabId: string,
  bounds: BrowserTabBounds,
): Promise<BrowserTabSnapshot | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return null;
  return await bridge.setBrowserTabBounds(browserTabId, bounds);
}

/** 导航原生 `WebContentsView` 标签页（打开本地 `file://` 页面时须附带工作区 `allowedLocalRoot`）。 */
export async function navigateDesktopBrowserTab(
  browserTabId: string,
  url: string,
  allowedLocalRoot?: string,
): Promise<BrowserTabSnapshot | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return null;
  return allowedLocalRoot
    ? await bridge.navigateBrowserTab(browserTabId, url, allowedLocalRoot)
    : await bridge.navigateBrowserTab(browserTabId, url);
}

/** 控制原生 `WebContentsView` 历史前进或后退。 */
export async function goDesktopBrowserHistory(
  browserTabId: string,
  direction: 'back' | 'forward',
): Promise<BrowserTabSnapshot | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return null;
  return await bridge.goBrowserHistory(browserTabId, direction);
}

/** 刷新原生 `WebContentsView` 标签页。 */
export async function reloadDesktopBrowserTab(
  browserTabId: string,
): Promise<BrowserTabSnapshot | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return null;
  return await bridge.reloadBrowserTab(browserTabId);
}

/** 停止原生 `WebContentsView` 当前页面加载。 */
export async function stopDesktopBrowserTab(
  browserTabId: string,
): Promise<BrowserTabSnapshot | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return null;
  return await bridge.stopBrowserTab(browserTabId);
}

/** 切换原生 `WebContentsView` Chrome DevTools。 */
export async function toggleDesktopBrowserDevTools(
  browserTabId: string,
  forceOpen?: boolean,
): Promise<BrowserTabSnapshot | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return null;
  return await bridge.openDevTools(browserTabId, forceOpen);
}

/** 关闭原生 `WebContentsView` 标签页。 */
export async function closeDesktopBrowserTab(
  browserTabId: string,
): Promise<boolean> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return false;
  const res = await bridge.closeBrowserTab(browserTabId);
  return res.closed;
}

/** 抓取原生 `WebContentsView` 当前页面或局部区域 PNG 截图；纯 Web 环境返回 null。 */
export async function captureDesktopBrowserScreenshot(
  browserTabId: string,
  rect?: BrowserScreenshotRect,
): Promise<BrowserScreenshotResult | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return null;
  return await bridge.captureBrowserScreenshot(browserTabId, rect);
}

/**
 * 轻量瞬时捕获原生 `WebContentsView` 当前已合成帧作为静态冻结帧（零 load-wait，用于侧栏推开动画期间遮蔽原生视图）；
 * 纯 Web 模式、旧版 Preload、缺失 tabId 或主进程异常/超时时安全降级返回 `null`。
 */
export async function captureBrowserFreezeFrame(
  browserTabId: string,
): Promise<BrowserCaptureFreezeFrameResult | null> {
  const cleanTabId = browserTabId.trim();
  if (!cleanTabId) return null;
  const bridge = getElectronDesktopBridge();
  if (!bridge || typeof bridge.captureBrowserFreezeFrame !== 'function') {
    return null;
  }
  try {
    const result = await bridge.captureBrowserFreezeFrame(cleanTabId);
    if (
      !result ||
      typeof result.dataUrl !== 'string' ||
      !/^data:image\//i.test(result.dataUrl) ||
      typeof result.width !== 'number' ||
      !Number.isFinite(result.width) ||
      result.width <= 0 ||
      typeof result.height !== 'number' ||
      !Number.isFinite(result.height) ||
      result.height <= 0
    ) {
      return null;
    }
    return result;
  } catch {
    return null;
  }
}

/** 开关原生 `WebContentsView` 的网页元素拾取模式（Closed Shadow DOM 隔离注入与原地批注浮窗）。 */
export async function setDesktopBrowserInspectMode(
  browserTabId: string,
  enabled: boolean,
  labels?: BrowserInspectLabels,
): Promise<BrowserTabSnapshot | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge) return null;
  return await bridge.setBrowserInspectMode(browserTabId, enabled, labels);
}

/** 同步当前会话的全部网页批注到原生 `WebContentsView` 右侧边缘 Pin 浮层。 */
export async function syncDesktopBrowserComments(
  browserTabId: string,
  comments: readonly BrowserSyncedCommentPin[],
  labels?: BrowserInspectLabels,
): Promise<{ syncedCount: number } | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge || typeof bridge.syncBrowserComments !== 'function') return null;
  return await bridge.syncBrowserComments(browserTabId, comments, labels);
}

/** 聚焦并展开指定批注在网页右侧边缘的蓝色发光 Pin 与编辑浮窗。 */
export async function focusDesktopBrowserComment(
  browserTabId: string,
  commentId: string,
  labels?: BrowserInspectLabels,
): Promise<{ focused: boolean } | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge || typeof bridge.focusBrowserComment !== 'function') return null;
  return await bridge.focusBrowserComment(browserTabId, commentId, labels);
}

const HOST_ABS_PREFIX_RE =
  /^\/(?:Users|home|tmp|var|private|opt|Volumes|mnt|srv|root|Applications)\//;

/**
 * 将工作区根路径与相对/绝对文件路径安全拼接为规范的 `file://` URL（编码空格与非 ASCII 字符）。
 * 当路径以 `/` 开头但并非宿主机绝对路径前缀时（如 `/index.html`），按工作区相对路径还原。
 */
export function buildLocalFileUrl(
  worktreePath: string | null | undefined,
  filePath: string,
): string | null {
  const trimmedFile = filePath.trim();
  if (!trimmedFile) return null;
  if (trimmedFile.startsWith('file://')) {
    return trimmedFile;
  }

  const normalizedFile = trimmedFile.replaceAll('\\', '/');
  const normalizedRoot = (worktreePath ?? '')
    .trim()
    .replaceAll('\\', '/')
    .replace(/\/+$/, '');

  let fullPath: string;
  if (
    (normalizedRoot && normalizedFile.startsWith(`${normalizedRoot}/`)) ||
    HOST_ABS_PREFIX_RE.test(normalizedFile) ||
    /^[a-zA-Z]:\//.test(normalizedFile)
  ) {
    fullPath = normalizedFile;
  } else if (normalizedRoot) {
    const cleanRel = normalizedFile.replace(/^\.\//, '').replace(/^\/+/, '');
    fullPath = `${normalizedRoot}/${cleanRel}`;
  } else {
    return null;
  }

  const isWinAbs = /^[a-zA-Z]:\//.test(fullPath);
  const parts = fullPath.split('/');
  const encoded = parts
    .map((segment, index) => {
      if (index === 0 && isWinAbs) return segment;
      if (!segment) return '';
      return encodeURIComponent(segment);
    })
    .join('/');

  return isWinAbs ? `file:///${encoded}` : `file://${encoded}`;
}

/** 从 `file://` URL 还原解码后的本地文件系统路径；非 `file://` 返回 null。 */
export function localPathFromFileUrl(rawUrl: string): string | null {
  try {
    const parsed = new URL(rawUrl.trim());
    if (parsed.protocol !== 'file:') return null;
    const decoded = decodeURIComponent(parsed.pathname);
    if (/^\/[a-zA-Z]:\//.test(decoded)) {
      return decoded.slice(1);
    }
    return decoded || null;
  } catch {
    return null;
  }
}

/** 受控只读读取本机绝对路径文本文件（如内置 SKILL.md 或跨仓源码）；纯 Web 环境返回 null。 */
export async function readDesktopLocalTextFile(
  filePath: string,
): Promise<DesktopReadLocalTextFileResult | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge || typeof bridge.readLocalTextFile !== 'function') {
    return null;
  }
  try {
    return await bridge.readLocalTextFile({ filePath });
  } catch (error) {
    throw normalizeBridgeError(error);
  }
}

/**
 * 决策由 Electron `will-download` 挂起的 Agent 触发文件下载（允许续传或取消拦截）；
 * 纯 Web 环境或旧版桥接不支持时返回 `null`。
 */
export async function resolveDesktopBrowserDownload(
  browserTabId: string,
  downloadId: string,
  decision: DesktopBrowserDownloadDecision,
): Promise<DesktopResolveBrowserDownloadResult | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge || typeof bridge.resolveBrowserDownload !== 'function') {
    return null;
  }
  try {
    return await bridge.resolveBrowserDownload(
      browserTabId,
      downloadId,
      decision,
    );
  } catch (error) {
    throw normalizeBridgeError(error);
  }
}

/** 触发 Electron 窗口标题栏空白区双击缩放/最小化（遵循 macOS 系统偏好）；纯 Web 环境静默返回 null。 */
export async function desktopTitlebarDoubleClick(): Promise<DesktopTitlebarDoubleClickResult | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge || typeof bridge.windowTitlebarDoubleClick !== 'function') {
    return null;
  }
  try {
    return await bridge.windowTitlebarDoubleClick();
  } catch {
    return null;
  }
}

const TITLEBAR_INTERACTIVE_SELECTOR =
  'button, a, input, select, textarea, [role="button"], [role="tab"], [role="combobox"], .app-no-drag';

/** 统一的顶栏空白区双击处理：自动忽略内部交互控件点击，仅在空白拖拽区触发系统双击缩放。 */
export function handleTitlebarDoubleClick(event: {
  target: EventTarget | null;
}): void {
  if (
    event.target instanceof Element &&
    event.target.closest(TITLEBAR_INTERACTIVE_SELECTOR)
  ) {
    return;
  }
  void desktopTitlebarDoubleClick();
}

/** 订阅来自桌面主进程的浏览器实时事件（虚拟光标 / 人工接力 / 标签更新 / 元素批注增删改），返回统一清理函数。 */
export function subscribeDesktopBrowserEvents(handlers: {
  onAgentCursor?: (payload: BrowserAgentCursorEvent) => void;
  onHandoffRequired?: (payload: BrowserHandoffEvent) => void;
  onTabUpdated?: (payload: BrowserTabSnapshot) => void;
  onElementCommentAdded?: (payload: BrowserElementCommentEvent) => void;
  onElementCommentUpdated?: (
    payload: BrowserElementCommentUpdatedEvent,
  ) => void;
  onElementCommentDeleted?: (
    payload: BrowserElementCommentDeletedEvent,
  ) => void;
}): () => void {
  const bridge = getElectronDesktopBridge();
  if (!bridge) {
    return () => undefined;
  }
  const unsubs: (() => void)[] = [];
  if (handlers.onAgentCursor) {
    unsubs.push(bridge.onAgentCursor(handlers.onAgentCursor));
  }
  if (handlers.onHandoffRequired) {
    unsubs.push(bridge.onHandoffRequired(handlers.onHandoffRequired));
  }
  if (handlers.onTabUpdated) {
    unsubs.push(bridge.onTabUpdated(handlers.onTabUpdated));
  }
  if (handlers.onElementCommentAdded) {
    unsubs.push(bridge.onElementCommentAdded(handlers.onElementCommentAdded));
  }
  if (
    handlers.onElementCommentUpdated &&
    typeof bridge.onElementCommentUpdated === 'function'
  ) {
    unsubs.push(
      bridge.onElementCommentUpdated(handlers.onElementCommentUpdated),
    );
  }
  if (
    handlers.onElementCommentDeleted &&
    typeof bridge.onElementCommentDeleted === 'function'
  ) {
    unsubs.push(
      bridge.onElementCommentDeleted(handlers.onElementCommentDeleted),
    );
  }
  return () => {
    for (const unsub of unsubs) {
      unsub();
    }
  };
}

/**
 * 读取桌面主进程缓存的轻量 GitHub Release 更新检测状态；
 * 纯 Web 环境、桥接未暴露或异常时安全返回 `null`。
 */
export async function desktopGetUpdateStatus(): Promise<DesktopUpdateStatus | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge || typeof bridge.getUpdateStatus !== 'function') {
    return null;
  }
  try {
    return await bridge.getUpdateStatus();
  } catch {
    return null;
  }
}

/**
 * 显式触发一次桌面端 GitHub Release 更新检测（主进程自带并发防重入折叠）；
 * 纯 Web 环境、桥接未暴露或异常时安全返回 `null`。
 */
export async function desktopCheckForUpdates(): Promise<DesktopUpdateStatus | null> {
  const bridge = getElectronDesktopBridge();
  if (!bridge || typeof bridge.checkForUpdates !== 'function') {
    return null;
  }
  try {
    return await bridge.checkForUpdates();
  } catch {
    return null;
  }
}

/**
 * 订阅桌面主进程推送的更新状态变更事件（启动延迟检查完成或手动触发完成后即时同步至设置页）；
 * 纯 Web 环境或桥接未暴露时返回空清理函数。
 */
export function subscribeDesktopUpdateStatus(
  listener: (status: DesktopUpdateStatus) => void,
): () => void {
  const bridge = getElectronDesktopBridge();
  if (!bridge || typeof bridge.onUpdateStatus !== 'function') {
    return () => undefined;
  }
  return bridge.onUpdateStatus(listener);
}

/**
 * 订阅桌面主进程转发的 `ello://` 自定义协议深链（含冷启动排队深链一次性消费与运行期实时监听）；
 * 纯 Web 环境返回空清理函数。
 */
export function subscribeDesktopDeepLinks(
  onUrl: (url: string) => void,
): () => void {
  const bridge = getElectronDesktopBridge();
  if (!bridge) {
    return () => undefined;
  }
  let cancelled = false;
  const unsub =
    typeof bridge.onDeepLink === 'function'
      ? bridge.onDeepLink((payload) => {
          if (!cancelled && payload.url.trim()) {
            onUrl(payload.url);
          }
        })
      : undefined;

  if (typeof bridge.consumePendingDeepLinks === 'function') {
    void bridge
      .consumePendingDeepLinks()
      .then((pending) => {
        if (cancelled) return;
        for (const url of pending) {
          if (url.trim()) {
            onUrl(url);
          }
        }
      })
      .catch(() => undefined);
  }

  return () => {
    cancelled = true;
    unsub?.();
  };
}
