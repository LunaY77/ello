/** 唯一调用 `@tauri-apps/api` 的模块；Web 构建中不会被执行到。 */
import { invoke } from '@tauri-apps/api/core';
import { listen } from '@tauri-apps/api/event';

import { isDesktop } from './platform';

/** 命令失败时 Tauri 抛出 `{ message }` 这样的普通对象；转成 Error，界面才能显示失败原因。 */
function commandError(error: unknown): Error {
  if (error instanceof Error) return error;
  if (error && typeof error === 'object' && 'message' in error)
    return new Error(String(error.message));
  return new Error(String(error));
}

async function command<T>(name: string, args?: Record<string, unknown>) {
  try {
    return await invoke<T>(name, args);
  } catch (error) {
    throw commandError(error);
  }
}

/** 本机外壳的 token：Tauri 侧读 `$ELLO_HOME/run/api.token`，不接受路径参数。 */
export function readLocalToken(): Promise<string> {
  return command<string>('local_token');
}

/** 远端连接的 token，存在系统钥匙串里；没有保存过时为 null。 */
export function loadRemoteToken(): Promise<string | null> {
  return command<string | null>('remote_token_load');
}

export async function saveRemoteToken(token: string): Promise<void> {
  await command<null>('remote_token_save', { token });
}

export async function clearRemoteToken(): Promise<void> {
  await command<null>('remote_token_clear');
}

export type ProxyTokenSource = 'local' | 'manual';

export interface ProxyFetchOptions {
  source: ProxyTokenSource;
  baseUrl: string;
  ephemeralToken?: string;
  timeoutMs?: number;
}

interface ProxyHttpResponse {
  status: number;
  headers: [string, string][];
  bodyBase64: string;
}

interface ProxySseStartResponse {
  streamId: string;
  status: number;
  headers: [string, string][];
  bodyBase64: string | null;
}

type ProxySseEventPayload =
  | { type: 'data'; chunkBase64: string }
  | { type: 'error'; message: string }
  | { type: 'end' };

/** 检查桌面端是否持有指定来源的主 token（不返回明文给 WebView）。 */
export function hasDesktopToken(source: ProxyTokenSource): Promise<boolean> {
  return command<boolean>('proxy_has_token', { source });
}

function decodeBase64(base64: string): Uint8Array<ArrayBuffer> {
  if (!base64) return new Uint8Array(new ArrayBuffer(0));
  const binary = atob(base64);
  const buffer = new ArrayBuffer(binary.length);
  const bytes = new Uint8Array(buffer);
  for (let i = 0; i < binary.length; i++) {
    bytes[i] = binary.charCodeAt(i);
  }
  return bytes;
}

function createAbortError(reason?: unknown): DOMException {
  if (reason instanceof DOMException && reason.name === 'AbortError')
    return reason;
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
        reject(error instanceof Error ? error : new Error(String(error)));
      },
    );
  });
}

/**
 * 创建受控桌面端 `fetch` 适配器：所有 HTTP 与 SSE 请求经 Rust 代理转发，
 * 主 Bearer Token 始终留在 Rust 侧，不进入 WebView JS。
 */
export function createProxyFetch(options: ProxyFetchOptions): typeof fetch {
  return async (
    input: RequestInfo | URL,
    init?: RequestInit,
  ): Promise<Response> => {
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
    const path = extractPath(rawUrl, options.baseUrl);
    const headers = extractHeaders(input, init);
    const accept = Object.entries(headers).find(
      ([k]) => k.toLowerCase() === 'accept',
    )?.[1];
    const isSse =
      method === 'GET' &&
      (accept?.includes('text/event-stream') || path.includes('/stream'));

    if (isSse) {
      const started = await raceAbort(
        command<ProxySseStartResponse>('proxy_sse_start', {
          request: {
            source: options.source,
            baseUrl: options.baseUrl,
            path,
            headers,
            ephemeralToken: options.ephemeralToken,
          },
        }),
        signal,
      );

      if (started.bodyBase64 !== null) {
        return buildResponse(
          started.status,
          started.headers,
          decodeBase64(started.bodyBase64),
        );
      }

      const streamId = started.streamId;
      let unlisten: (() => void) | null = null;
      let closed = false;

      const cleanup = () => {
        if (closed) return;
        closed = true;
        unlisten?.();
        unlisten = null;
        void invoke('proxy_sse_stop', { streamId }).catch(() => undefined);
      };

      const stream = new ReadableStream<Uint8Array>({
        async start(controller) {
          const onAbort = () => {
            cleanup();
            try {
              controller.error(createAbortError(signal?.reason));
            } catch {
              // stream 已关闭时忽略。
            }
          };

          if (signal?.aborted) {
            onAbort();
            return;
          }
          signal?.addEventListener('abort', onAbort, { once: true });

          unlisten = await listen<ProxySseEventPayload>(
            `ello://proxy-sse/${streamId}`,
            (event) => {
              if (closed) return;
              const payload = event.payload;
              if (payload.type === 'data') {
                controller.enqueue(decodeBase64(payload.chunkBase64));
              } else if (payload.type === 'end') {
                signal?.removeEventListener('abort', onAbort);
                cleanup();
                controller.close();
              } else {
                signal?.removeEventListener('abort', onAbort);
                cleanup();
                controller.error(new Error(payload.message));
              }
            },
          );
        },
        cancel() {
          cleanup();
        },
      });

      return buildResponse(started.status, started.headers, stream);
    }

    const body = await readBodyText(input, init);
    const response = await raceAbort(
      command<ProxyHttpResponse>('proxy_http', {
        request: {
          source: options.source,
          baseUrl: options.baseUrl,
          method,
          path,
          headers,
          body,
          timeoutMs: options.timeoutMs,
          ephemeralToken: options.ephemeralToken,
        },
      }),
      signal,
    );

    return buildResponse(
      response.status,
      response.headers,
      decodeBase64(response.bodyBase64),
    );
  };
}

export type TauriLogLevel = 'trace' | 'debug' | 'info' | 'warn' | 'error';

const LOG_LEVEL_CODE: Record<TauriLogLevel, number> = {
  trace: 1,
  debug: 2,
  info: 3,
  warn: 4,
  error: 5,
};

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

/**
 * 桥接前端诊断日志到桌面端 `tauri-plugin-log`；Web 模式下安全空操作。
 */
export async function tauriLog(
  level: TauriLogLevel,
  message: string,
  context?: Record<string, unknown>,
): Promise<void> {
  if (!isDesktop()) return;
  try {
    const keyValues =
      context && Object.keys(context).length > 0
        ? serializeLogContext(context)
        : undefined;
    await invoke('plugin:log|log', {
      level: LOG_LEVEL_CODE[level],
      message,
      keyValues,
    });
  } catch {
    // 日志桥接失败不影响主流程。
  }
}

export async function openExternal(url: string): Promise<void> {
  const { openUrl } = await import('@tauri-apps/plugin-opener');
  await openUrl(url);
}

/**
 * 请求通知权限；返回是否允许。桌面版插件恒返回“允许”，不弹窗，也读不到系统里
 * 通知开关的真实状态（见 `lib/notify.ts`），所以这个值不能当作系统的授权状态。
 */
export async function desktopNotificationRequest(): Promise<boolean> {
  const { requestPermission } = await import('@tauri-apps/plugin-notification');
  return (await requestPermission()) === 'granted';
}

/** 主人点了某条通知：回调拿到那条通知发出时给的 id。 */
export async function desktopOnNotificationClick(
  callback: (id: number) => void,
): Promise<void> {
  const { onAction } = await import('@tauri-apps/plugin-notification');
  await onAction((event) => {
    if (event.actionId !== 'tap' || !event.notification) return;
    callback(event.notification.id);
  });
}

/** 发一条带 id 的系统通知；点击时 `desktopOnNotificationClick` 带回这个 id。 */
export async function desktopNotify(
  id: number,
  title: string,
  body: string,
): Promise<void> {
  const { sendNotification } = await import('@tauri-apps/plugin-notification');
  sendNotification({ id, title, body });
}
