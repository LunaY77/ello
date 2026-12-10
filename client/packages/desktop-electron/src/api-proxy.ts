import { randomUUID } from 'node:crypto';

import { validateToken, type DesktopTokenStore } from './token-store.js';

export type ProxyTokenSource = 'local' | 'manual';

export interface ProxyHttpRequest {
  source: ProxyTokenSource;
  baseUrl: string;
  method: string;
  path: string;
  headers?: Record<string, string>;
  body?: string;
  timeoutMs?: number;
  ephemeralToken?: string;
}

export interface ProxyHttpResponse {
  status: number;
  headers: [string, string][];
  bodyBase64: string;
}

export interface ProxySseRequest {
  source: ProxyTokenSource;
  baseUrl: string;
  path: string;
  headers?: Record<string, string>;
  ephemeralToken?: string;
}

export interface ProxySseStartResponse {
  streamId: string;
  status: number;
  headers: [string, string][];
  bodyBase64: string | null;
}

export type ProxySseEventPayload =
  | { streamId: string; type: 'data'; chunkBase64: string }
  | { streamId: string; type: 'error'; message: string }
  | { streamId: string; type: 'end' };

const DEFAULT_TIMEOUT_MS = 30_000;
const MAX_TIMEOUT_MS = 120_000;
const MAX_RESPONSE_BYTES = 32 * 1024 * 1024;
const ALLOWED_METHODS = new Set([
  'GET',
  'POST',
  'PUT',
  'PATCH',
  'DELETE',
  'HEAD',
]);
const STRIPPED_HEADERS = new Set([
  'authorization',
  'host',
  'cookie',
  'proxy-authorization',
  'content-length',
]);

function isLoopbackHostname(hostname: string): boolean {
  const lower = hostname.trim().toLowerCase();
  return (
    lower === 'localhost' ||
    lower === '127.0.0.1' ||
    lower === '::1' ||
    lower === '[::1]' ||
    /^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(lower)
  );
}

function hasControlChar(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code <= 0x1f || code === 0x7f) {
      return true;
    }
  }
  return false;
}

/**
 * 校验并拼接受控代理目标 URL（完整保留 `proxy.rs` 安全红线）：
 * - `local` 仅允许回环地址；
 * - `manual` 仅允许 `https:` 或回环 `http:`，拒绝内嵌凭据；
 * - 路径强制限定 `/v1` 前缀且禁止 `..`、`.`、反斜杠、`@` 与控制字符。
 */
export function validateProxyTargetUrl(
  source: ProxyTokenSource,
  baseUrl: string,
  reqPath: string,
): URL {
  const trimmedBase = baseUrl.trim().replace(/\/+$/, '').replace(/\/v1$/, '');
  let parsedBase: URL;
  try {
    parsedBase = new URL(trimmedBase);
  } catch {
    throw new Error(`无效的服务地址: ${baseUrl}`);
  }

  if (parsedBase.username || parsedBase.password) {
    throw new Error('服务地址不允许包含用户名或密码');
  }

  if (source === 'local') {
    if (parsedBase.protocol !== 'http:' && parsedBase.protocol !== 'https:') {
      throw new Error('不支持的协议，仅允许 http/https');
    }
    if (!isLoopbackHostname(parsedBase.hostname)) {
      throw new Error('本机连接只允许访问回环地址');
    }
  } else {
    if (parsedBase.protocol === 'https:') {
      // ok
    } else if (parsedBase.protocol === 'http:') {
      if (!isLoopbackHostname(parsedBase.hostname)) {
        throw new Error('远端连接仅允许 HTTPS 或回环 HTTP 地址');
      }
    } else {
      throw new Error('不支持的协议，仅允许 http/https');
    }
  }

  if (hasControlChar(reqPath)) {
    throw new Error('请求路径包含非法字符');
  }
  const trimmedPath = reqPath.trim();
  if (trimmedPath.includes('\\') || trimmedPath.includes('@')) {
    throw new Error('请求路径包含非法字符');
  }
  if (!(
    trimmedPath === '/v1' ||
    trimmedPath.startsWith('/v1/') ||
    trimmedPath.startsWith('/v1?')
  )) {
    throw new Error('代理仅允许访问 /v1/* 接口');
  }

  const pathWithoutQuery = trimmedPath.split('?')[0] ?? trimmedPath;
  if (
    pathWithoutQuery
      .split('/')
      .some((segment) => segment === '..' || segment === '.') ||
    /%2e|%2f|%5c/i.test(pathWithoutQuery)
  ) {
    throw new Error('请求路径不允许包含相对跳转段');
  }

  let target: URL;
  try {
    target = new URL(`${trimmedBase}${trimmedPath}`);
  } catch {
    throw new Error('拼接目标地址失败');
  }

  if (target.host !== parsedBase.host || target.port !== parsedBase.port) {
    throw new Error('请求路径试图改变目标主机或端口');
  }
  return target;
}

/** 校验 HTTP 方法白名单。 */
export function parseProxyMethod(method: string): string {
  const upper = method.trim().toUpperCase();
  if (!ALLOWED_METHODS.has(upper)) {
    throw new Error(`不支持的 HTTP 方法: ${method}`);
  }
  return upper;
}

/** 剥离 `Authorization`/`Host`/`Cookie`/`Proxy-Authorization` 等敏感头并注入主进程持有的 Bearer Token。 */
export function buildProxyHeaders(
  rawHeaders: Record<string, string> | undefined,
  token: string,
): Headers {
  const headers = new Headers();
  if (rawHeaders) {
    for (const [key, value] of Object.entries(rawHeaders)) {
      const lower = key.trim().toLowerCase();
      if (!lower || STRIPPED_HEADERS.has(lower)) {
        continue;
      }
      if (hasControlChar(key) || hasControlChar(value)) {
        throw new Error(`非法请求头 ${key}`);
      }
      headers.set(lower, value);
    }
  }
  headers.set('authorization', `Bearer ${token}`);
  return headers;
}

function collectResponseHeaders(headers: Headers): [string, string][] {
  const pairs: [string, string][] = [];
  headers.forEach((value, key) => {
    pairs.push([key, value]);
  });
  return pairs;
}

export interface DesktopApiProxyOptions {
  tokenStore: DesktopTokenStore;
  fetchImpl?: typeof fetch;
}

/**
 * Electron 主进程受控 HTTP/SSE 代理：主 Bearer Token 始终留在主进程，绝不泄漏到渲染器 JS。
 */
export class DesktopApiProxy {
  private readonly tokenStore: DesktopTokenStore;
  private readonly fetchImpl: typeof fetch;
  private readonly activeStreams = new Map<string, AbortController>();

  constructor(options: DesktopApiProxyOptions) {
    this.tokenStore = options.tokenStore;
    this.fetchImpl = options.fetchImpl ?? globalThis.fetch;
  }

  /** 检查主进程是否持有对应来源的有效 Token（不返回明文）。 */
  hasToken(source: ProxyTokenSource): boolean {
    if (source === 'local') {
      try {
        this.tokenStore.readLocalToken();
        return true;
      } catch {
        return false;
      }
    }
    try {
      return this.tokenStore.loadRemoteToken() !== null;
    } catch {
      return false;
    }
  }

  /** 受控 HTTP 转发：注入 Bearer Token 并限制最大 32MB 响应体。 */
  async proxyHttp(request: ProxyHttpRequest): Promise<ProxyHttpResponse> {
    const url = validateProxyTargetUrl(
      request.source,
      request.baseUrl,
      request.path,
    );
    const method = parseProxyMethod(request.method);
    const token = this.resolveToken(request.source, request.ephemeralToken);
    const headers = buildProxyHeaders(request.headers, token);
    const timeoutMs = Math.min(
      MAX_TIMEOUT_MS,
      Math.max(100, request.timeoutMs ?? DEFAULT_TIMEOUT_MS),
    );

    const controller = new AbortController();
    const timer = setTimeout(() => {
      controller.abort();
    }, timeoutMs);

    try {
      const response = await this.fetchImpl(url.toString(), {
        method,
        headers,
        body: request.body,
        signal: controller.signal,
      });
      const respHeaders = collectResponseHeaders(response.headers);
      const buf = Buffer.from(await response.arrayBuffer());
      if (buf.byteLength > MAX_RESPONSE_BYTES) {
        throw new Error('响应体超过 32MB 上限');
      }
      return {
        status: response.status,
        headers: respHeaders,
        bodyBase64: buf.toString('base64'),
      };
    } catch (err) {
      if (err instanceof Error && err.message === '响应体超过 32MB 上限') {
        throw err;
      }
      throw new Error(
        `代理请求失败: ${err instanceof Error ? err.message : String(err)}`,
        { cause: err },
      );
    } finally {
      clearTimeout(timer);
    }
  }

  /** 启动受控可中止 SSE 流，并通过 `emit` 将分片实时推送至渲染器。 */
  async proxySseStart(
    request: ProxySseRequest,
    emit: (payload: ProxySseEventPayload) => void,
  ): Promise<ProxySseStartResponse> {
    const url = validateProxyTargetUrl(
      request.source,
      request.baseUrl,
      request.path,
    );
    const token = this.resolveToken(request.source, request.ephemeralToken);
    const headers = buildProxyHeaders(request.headers, token);
    headers.set('accept', 'text/event-stream');

    const controller = new AbortController();
    let response: Response;
    try {
      response = await this.fetchImpl(url.toString(), {
        method: 'GET',
        headers,
        signal: controller.signal,
      });
    } catch (err) {
      throw new Error(
        `SSE 代理连接失败: ${err instanceof Error ? err.message : String(err)}`,
        { cause: err },
      );
    }

    const streamId = randomUUID();
    const respHeaders = collectResponseHeaders(response.headers);
    if (!response.ok || !response.body) {
      const buf = Buffer.from(await response.arrayBuffer());
      return {
        streamId,
        status: response.status,
        headers: respHeaders,
        bodyBase64: buf.toString('base64'),
      };
    }

    this.activeStreams.set(streamId, controller);
    const reader = response.body.getReader();

    // 延后到当前 tick 之后开始推流，确保 IPC invoke 响应先抵达渲染器并完成事件订阅，避免丢失首帧。
    setImmediate(() => {
      if (controller.signal.aborted) {
        this.activeStreams.delete(streamId);
        void reader.cancel().catch(() => undefined);
        return;
      }
      void (async () => {
        try {
          while (!controller.signal.aborted) {
            const readResult = (await reader.read()) as {
              done: boolean;
              value?: Uint8Array;
            };
            const isAborted = () => controller.signal.aborted;
            if (readResult.done) {
              if (!isAborted()) {
                emit({ streamId, type: 'end' });
              }
              break;
            }
            const chunk = readResult.value;
            if (chunk && chunk.byteLength > 0 && !isAborted()) {
              emit({
                streamId,
                type: 'data',
                chunkBase64: Buffer.from(chunk).toString('base64'),
              });
            }
          }
        } catch (err) {
          if (!controller.signal.aborted) {
            emit({
              streamId,
              type: 'error',
              message: `读取 SSE 流失败: ${err instanceof Error ? err.message : String(err)}`,
            });
          }
        } finally {
          this.activeStreams.delete(streamId);
          try {
            await reader.cancel();
          } catch {
            // ignore
          }
        }
      })();
    });

    return {
      streamId,
      status: response.status,
      headers: respHeaders,
      bodyBase64: null,
    };
  }

  /** 停止指定活跃 SSE 代理流。 */
  proxySseStop(streamId: string): void {
    const controller = this.activeStreams.get(streamId);
    if (controller) {
      this.activeStreams.delete(streamId);
      controller.abort();
    }
  }

  /** 关闭所有活跃 SSE 代理流。 */
  dispose(): void {
    for (const [id, controller] of this.activeStreams.entries()) {
      this.activeStreams.delete(id);
      controller.abort();
    }
  }

  private resolveToken(
    source: ProxyTokenSource,
    ephemeralToken?: string,
  ): string {
    if (source === 'local') {
      return this.tokenStore.readLocalToken();
    }
    if (ephemeralToken !== undefined) {
      return validateToken(ephemeralToken);
    }
    const loaded = this.tokenStore.loadRemoteToken();
    if (!loaded) {
      throw new Error('未找到已保存的远端 token');
    }
    return loaded;
  }
}
