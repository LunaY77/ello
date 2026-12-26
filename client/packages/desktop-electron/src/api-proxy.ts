import { randomUUID } from 'node:crypto';

import type {
  ProxyHttpRequest,
  ProxyHttpResponse,
  ProxySseEventPayload,
  ProxySseRequest,
  ProxySseStartResponse,
  ProxyTokenSource,
} from '@ello/desktop-contract';

import { validateToken, type DesktopTokenStore } from './token-store.js';

export type {
  ProxyHttpRequest,
  ProxyHttpResponse,
  ProxySseEventPayload,
  ProxySseRequest,
  ProxySseStartResponse,
  ProxyTokenSource,
};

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

function parseIpv4Octets(
  hostname: string,
): [number, number, number, number] | null {
  const parts = hostname.split('.');
  if (parts.length !== 4) return null;
  const nums: number[] = [];
  for (const part of parts) {
    if (!/^(?:0|[1-9]\d{0,2})$/.test(part)) return null;
    const value = Number(part);
    if (value < 0 || value > 255) return null;
    nums.push(value);
  }
  const [a, b, c, d] = nums;
  if (
    a === undefined ||
    b === undefined ||
    c === undefined ||
    d === undefined
  ) {
    return null;
  }
  return [a, b, c, d];
}

function isLoopbackHostname(hostname: string): boolean {
  const lower = hostname.trim().toLowerCase();
  if (lower === 'localhost' || lower === '::1' || lower === '[::1]') {
    return true;
  }
  const octets = parseIpv4Octets(lower);
  return octets !== null && octets[0] === 127;
}

/**
 * 判断主机名是否属于受信任的私网 / Tailscale 边界：
 * - 回环：`127.0.0.0/8`、`localhost`、`::1`
 * - Tailscale：`100.64.0.0/10`、`fd7a:115c:a1e0::/48`、`*.ts.net`
 * - RFC1918 私网 / 局域网：`10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16`、`fc00::/7`、`fe80::/10`、`*.local`
 */
export function isPrivateOrTailscaleHostname(hostname: string): boolean {
  const lower = hostname.trim().toLowerCase();
  if (isLoopbackHostname(lower)) return true;
  if (lower.endsWith('.ts.net') || lower.endsWith('.local')) {
    return !lower.startsWith('.') && !lower.includes('..');
  }
  const octets = parseIpv4Octets(lower);
  if (octets) {
    const [a, b] = octets;
    if (a === 10) return true;
    if (a === 172 && b >= 16 && b <= 31) return true;
    if (a === 192 && b === 168) return true;
    if (a === 100 && b >= 64 && b <= 127) return true;
    return false;
  }
  const unbracketed =
    lower.startsWith('[') && lower.endsWith(']') ? lower.slice(1, -1) : lower;
  if (unbracketed.includes(':')) {
    const firstHextet = unbracketed.split(':')[0] ?? '';
    if (/^[0-9a-f]{1,4}$/.test(firstHextet)) {
      const value = Number.parseInt(firstHextet, 16);
      // ULA fc00::/7（含 Tailscale fd7a:115c:a1e0::/48）与链路本地 fe80::/10
      if ((value & 0xfe00) === 0xfc00) return true;
      if ((value & 0xffc0) === 0xfe80) return true;
    }
  }
  return false;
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

interface ValidatedProxyTarget {
  url: URL;
  normalizedBasePath: string;
}

/**
 * 内部校验并解析受控代理目标 URL 与规范化反代子路径：
 * - 严格拒绝 `baseUrl` 中的控制字符、内嵌凭据、查询参数 `?`、片段 `#`、反斜杠、相对路径段与 `/v1/*` 前缀；
 * - `local` 仅允许回环地址且不允许附加子路径；
 * - `manual` / `paired` 仅允许 `https:` 或受信任私网/Tailscale/回环 `http:`；
 * - `reqPath` 严格拒绝控制字符、`#`、反斜杠、`@` 与未规范化前的 `.` / `..` / 编码穿越；
 * - 构造最终规范化 `URL` 后统一基于 `finalUrl.pathname` 校验 `/v1` 边界。
 */
function resolveValidatedProxyTarget(
  source: ProxyTokenSource,
  baseUrl: string,
  reqPath: string,
): ValidatedProxyTarget {
  if (hasControlChar(baseUrl)) {
    throw new Error('服务地址包含非法字符');
  }
  const rawBase = baseUrl.trim();
  if (
    !rawBase ||
    rawBase.includes('?') ||
    rawBase.includes('#') ||
    rawBase.includes('\\')
  ) {
    throw new Error('服务地址不允许包含查询参数、片段标识符或非法字符');
  }

  let parsedBase: URL;
  try {
    parsedBase = new URL(rawBase);
  } catch {
    throw new Error(`无效的服务地址: ${baseUrl}`);
  }

  if (parsedBase.username || parsedBase.password) {
    throw new Error('服务地址不允许包含用户名或密码');
  }
  if (parsedBase.search !== '' || parsedBase.hash !== '') {
    throw new Error('服务地址不允许包含查询参数或片段标识符');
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
      if (!isPrivateOrTailscaleHostname(parsedBase.hostname)) {
        throw new Error('远端连接仅允许 HTTPS 或私网/Tailscale/回环 HTTP 地址');
      }
    } else {
      throw new Error('不支持的协议，仅允许 http/https');
    }
  }

  // 在 WHATWG URL 折叠 `..`/`.` 之前校验原始 baseUrl 路径，阻断相对段与编码穿越
  const rawAfterScheme = rawBase.replace(/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//, '');
  const slashIdx = rawAfterScheme.indexOf('/');
  const rawBasePath = slashIdx >= 0 ? rawAfterScheme.slice(slashIdx) : '';
  if (
    rawBasePath &&
    (rawBasePath
      .split('/')
      .some((segment) => segment === '..' || segment === '.') ||
      /%2e|%2f|%5c/i.test(rawBasePath))
  ) {
    throw new Error('服务地址路径不允许包含相对跳转段');
  }

  const cleanedBasePath = parsedBase.pathname.replace(/\/+$/, '');
  const normalizedBasePath =
    cleanedBasePath === '/v1'
      ? ''
      : cleanedBasePath.endsWith('/v1')
        ? cleanedBasePath.slice(0, -3)
        : cleanedBasePath;

  if (
    normalizedBasePath.includes('//') ||
    normalizedBasePath === '/v1' ||
    normalizedBasePath.startsWith('/v1/') ||
    normalizedBasePath.includes('/v1/')
  ) {
    throw new Error('服务地址路径前缀不合法');
  }
  if (source === 'local' && normalizedBasePath !== '') {
    throw new Error('本机连接不允许附加子路径');
  }

  if (hasControlChar(reqPath)) {
    throw new Error('请求路径包含非法字符');
  }
  const trimmedPath = reqPath.trim();
  if (
    trimmedPath.includes('#') ||
    trimmedPath.includes('\\') ||
    trimmedPath.includes('@')
  ) {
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
    target = new URL(`${parsedBase.origin}${normalizedBasePath}${trimmedPath}`);
  } catch {
    throw new Error('拼接目标地址失败');
  }

  if (
    target.origin !== parsedBase.origin ||
    target.host !== parsedBase.host ||
    target.port !== parsedBase.port
  ) {
    throw new Error('请求路径试图改变目标主机或端口');
  }
  if (target.hash !== '') {
    throw new Error('请求路径包含非法字符');
  }

  // 统一基于规范化后的 finalUrl.pathname 复核 `/v1` 边界，杜绝拼接绕过
  const expectedV1Prefix = `${normalizedBasePath}/v1`;
  if (
    target.pathname !== expectedV1Prefix &&
    !target.pathname.startsWith(`${expectedV1Prefix}/`)
  ) {
    throw new Error('代理仅允许访问 /v1/* 接口');
  }

  return { url: target, normalizedBasePath };
}

/**
 * 校验并拼接受控代理目标 URL：
 * - `local` 仅允许回环地址且禁止附加子路径；
 * - `manual` / `paired` 仅允许 `https:` 或私网/Tailscale/回环 `http:`，拒绝内嵌凭据、`?`、`#` 与路径穿越；
 * - 路径强制限定 `/v1` 前缀且禁止 `#`、`..`、`.`、反斜杠、`@` 与控制字符。
 */
export function validateProxyTargetUrl(
  source: ProxyTokenSource,
  baseUrl: string,
  reqPath: string,
): URL {
  return resolveValidatedProxyTarget(source, baseUrl, reqPath).url;
}

/** 校验 HTTP 方法白名单。 */
export function parseProxyMethod(method: string): string {
  const upper = method.trim().toUpperCase();
  if (!ALLOWED_METHODS.has(upper)) {
    throw new Error(`不支持的 HTTP 方法: ${method}`);
  }
  return upper;
}

/** 剥离 `Authorization`/`Host`/`Cookie`/`Proxy-Authorization` 等敏感头，并在需要鉴权时注入主进程持有的 Bearer Token。 */
export function buildProxyHeaders(
  rawHeaders: Record<string, string> | undefined,
  token: string | null,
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
  if (token !== null) {
    headers.set('authorization', `Bearer ${token}`);
  }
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

  /** 检查主进程是否持有对应来源（及可选多主机 `profileId`）的有效 Token（不返回明文）。 */
  hasToken(source: ProxyTokenSource, profileId?: string): boolean {
    if (source === 'local') {
      try {
        this.tokenStore.readLocalToken();
        return true;
      } catch {
        return false;
      }
    }
    try {
      return this.tokenStore.loadRemoteToken(profileId) !== null;
    } catch {
      return false;
    }
  }

  /** 受控 HTTP 转发：注入 Bearer Token（仅 `POST /v1/pairing/exchange` 允许匿名）并限制最大 32MB 响应体。 */
  async proxyHttp(request: ProxyHttpRequest): Promise<ProxyHttpResponse> {
    const { url, normalizedBasePath } = resolveValidatedProxyTarget(
      request.source,
      request.baseUrl,
      request.path,
    );
    const method = parseProxyMethod(request.method);
    let token: string | null;
    if (request.anonymous) {
      const expectedAnonymousPath = `${normalizedBasePath}/v1/pairing/exchange`;
      if (
        method !== 'POST' ||
        url.pathname !== expectedAnonymousPath ||
        url.search !== '' ||
        url.hash !== '' ||
        request.path.includes('?') ||
        request.path.includes('#')
      ) {
        throw new Error('匿名代理仅允许用于 POST /v1/pairing/exchange');
      }
      token = null;
    } else {
      token = this.resolveToken(
        request.source,
        request.ephemeralToken,
        request.profileId,
      );
    }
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
      const rawBuffer = await response.arrayBuffer();
      if (rawBuffer.byteLength > MAX_RESPONSE_BYTES) {
        throw new Error('响应体超过 32MB 上限');
      }
      return {
        status: response.status,
        headers: respHeaders,
        bodyBytes: new Uint8Array(rawBuffer),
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
    const token = this.resolveToken(
      request.source,
      request.ephemeralToken,
      request.profileId,
    );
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
      const rawBuffer = await response.arrayBuffer();
      if (rawBuffer.byteLength > MAX_RESPONSE_BYTES) {
        throw new Error('响应体超过 32MB 上限');
      }
      return {
        streamId,
        status: response.status,
        headers: respHeaders,
        bodyBytes: new Uint8Array(rawBuffer),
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
              // 统一转为零拷贝纯 Uint8Array 视图，经 Electron IPC Structured Clone 直传渲染器
              const chunkBytes =
                chunk.constructor === Uint8Array
                  ? chunk
                  : new Uint8Array(
                      chunk.buffer,
                      chunk.byteOffset,
                      chunk.byteLength,
                    );
              emit({
                streamId,
                type: 'data',
                chunkBytes,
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
      bodyBytes: null,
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
    profileId?: string,
  ): string {
    if (source === 'local') {
      return this.tokenStore.readLocalToken();
    }
    if (ephemeralToken !== undefined) {
      return validateToken(ephemeralToken);
    }
    const loaded = this.tokenStore.loadRemoteToken(profileId);
    if (!loaded) {
      throw new Error('未找到已保存的远端 token');
    }
    return loaded;
  }
}
