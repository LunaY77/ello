import createClient, { type Client } from 'openapi-fetch';

import {
  errorFromResponse,
  isAbort,
  NetworkError,
  RequestTimeoutError,
} from './errors';
import type { paths } from './schema';

export type Fetch = typeof fetch;

export interface ApiTarget {
  /** 服务地址，例如 `http://127.0.0.1:8765`；不带 `/v1`。 */
  baseUrl: string;
  token: string;
  /** 全局 401 回调。 */
  onUnauthorized?: () => void;
  /** 默认请求超时（毫秒）；传 0 关闭默认超时。 */
  timeoutMs?: number;
}

export const DEFAULT_TIMEOUT_MS = 20_000;

/** 标记跳过默认超时（例如长连接 SSE）的信号集合；WeakSet 自动随信号回收，零泄漏。 */
const noTimeoutSignals = new WeakSet<AbortSignal>();

/** 生成唯一幂等键（用于 `Idempotency-Key` Header）。 */
export function createIdempotencyKey(): string {
  if (
    typeof crypto !== 'undefined' &&
    typeof crypto.randomUUID === 'function'
  ) {
    return crypto.randomUUID();
  }
  return `idem_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 10)}`;
}

/** 规范化用户填的地址：去掉末尾的 `/` 和误填的 `/v1`（保留反代子路径）。 */
export function normalizeBaseUrl(raw: string): string {
  const trimmed = raw.trim().replace(/\/+$/, '');
  if (!trimmed) return '';
  try {
    const url = new URL(trimmed);
    const pathname = url.pathname.replace(/\/+$/, '').replace(/\/v1$/, '');
    return `${url.origin}${pathname}`;
  } catch {
    return trimmed.replace(/\/v1$/, '');
  }
}

function parseHttpUrl(raw: string): URL | null {
  try {
    const url = new URL(raw);
    if (url.username || url.password || url.search || url.hash) return null;
    return url;
  } catch {
    return null;
  }
}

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

/** 本机服务的地址：`http://127.0.0.1`、`http://localhost` 或 `http://[::1]`，端口任意。 */
export function isLoopbackUrl(raw: string): boolean {
  const url = parseHttpUrl(raw.trim());
  if (!url || url.protocol !== 'http:') return false;
  const host = url.hostname.toLowerCase();
  if (
    host === '127.0.0.1' ||
    host === 'localhost' ||
    host === '[::1]' ||
    host === '::1'
  ) {
    return true;
  }
  const octets = parseIpv4Octets(host);
  return octets !== null && octets[0] === 127;
}

/** 是否属于受信任的 Tailscale（100.64.0.0/10、fd7a::、*.ts.net）或局域网 RFC1918 私网 HTTP 端点。 */
export function isPrivateOrTailscaleUrl(raw: string): boolean {
  const url = parseHttpUrl(raw.trim());
  if (!url || url.protocol !== 'http:') return false;
  if (isLoopbackUrl(raw)) return true;
  const host = url.hostname.toLowerCase();
  if (host.endsWith('.ts.net') || host.endsWith('.local')) {
    return !host.startsWith('.') && !host.includes('..');
  }
  const octets = parseIpv4Octets(host);
  if (octets) {
    const [a, b] = octets;
    if (a === 10) return true;
    if (a === 172 && b >= 16 && b <= 31) return true;
    if (a === 192 && b === 168) return true;
    if (a === 100 && b >= 64 && b <= 127) return true;
    return false;
  }
  const unbracketed =
    host.startsWith('[') && host.endsWith(']') ? host.slice(1, -1) : host;
  if (unbracketed.includes(':')) {
    const firstHextet = unbracketed.split(':')[0] ?? '';
    if (/^[0-9a-f]{1,4}$/.test(firstHextet)) {
      const value = Number.parseInt(firstHextet, 16);
      if ((value & 0xfe00) === 0xfc00) return true;
      if ((value & 0xffc0) === 0xfe80) return true;
    }
  }
  return false;
}

/** App 能连的地址：任意 `https:`，或本机回环 / Tailscale / RFC1918 私网 `http:`（支持 IPv6 与反代子路径）。 */
export function isAllowedBaseUrl(raw: string): boolean {
  const url = parseHttpUrl(raw.trim());
  if (!url) return false;
  return url.protocol === 'https:' || isPrivateOrTailscaleUrl(raw);
}

/** 读流或请求被取消：统一成 `AbortError`，调用方用 `isAbort` 判断。 */
export function abortError(cause: unknown): DOMException {
  if (cause instanceof DOMException && cause.name === 'AbortError')
    return cause;
  return new DOMException('The operation was aborted.', 'AbortError');
}

/**
 * 控制面底层 HTTP 传输层：
 * - 统一注入 `Authorization: Bearer` 鉴权头、默认请求超时与调用方 `AbortSignal` 组合；
 * - 统一把 401 路由到 `onUnauthorized`，把超时/取消/断网映射为明确错误类型；
 * - 对上层各资源域暴露 `openapi-fetch` 强类型客户端与裸 JSON/Request 通道。
 */
export class ApiTransport {
  readonly baseUrl: string;
  readonly client: Client<paths>;
  readonly #token: string;
  readonly #fetch: Fetch;
  readonly #onUnauthorized?: () => void;
  readonly #defaultTimeoutMs: number;

  constructor(target: ApiTarget, fetchImpl: Fetch = fetch) {
    this.baseUrl = normalizeBaseUrl(target.baseUrl);
    this.#token = target.token;
    this.#onUnauthorized = target.onUnauthorized;
    this.#defaultTimeoutMs = target.timeoutMs ?? DEFAULT_TIMEOUT_MS;
    const baseFetch: Fetch =
      fetchImpl === fetch ? fetch.bind(globalThis) : fetchImpl;
    this.#fetch = baseFetch;
    this.client = createClient<paths>({
      baseUrl: this.baseUrl,
      fetch: (input: Request) => this.send(input),
    });
  }

  notifyUnauthorized(): void {
    this.#onUnauthorized?.();
  }

  /** 将长连接信号登记为跳过默认超时，避免 SSE 被 20s 默认超时掐断。 */
  withNoDefaultTimeout(signal?: AbortSignal): AbortSignal | undefined {
    if (!signal) return undefined;
    noTimeoutSignals.add(signal);
    return signal;
  }

  /** 拆包 `openapi-fetch` 响应，非 2xx 时触发 401 钩子并抛出结构化 `ApiError`。 */
  async unwrap<T>(
    promise: Promise<{
      data?: T;
      error?: unknown;
      response: Response;
    }>,
  ): Promise<T> {
    const result = await promise;
    if (!result.response.ok) {
      if (result.response.status === 401) this.#onUnauthorized?.();
      throw await errorFromResponse(result.response, undefined, result.error);
    }
    return result.data as T;
  }

  /** 拆包无响应体（204 等）请求。 */
  async unwrapVoid(
    promise: Promise<{
      error?: unknown;
      response: Response;
    }>,
  ): Promise<void> {
    const result = await promise;
    if (!result.response.ok) {
      if (result.response.status === 401) this.#onUnauthorized?.();
      throw await errorFromResponse(result.response, undefined, result.error);
    }
  }

  /** 发起未在 OpenAPI 生成或需自定义查询/头部的 JSON 请求。 */
  async requestJson<T>(
    method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE',
    path: string,
    options: {
      body?: unknown;
      headers?: Record<string, string>;
      signal?: AbortSignal;
      notifyUnauthorized?: boolean;
    } = {},
  ): Promise<T> {
    const headers = new Headers(options.headers);
    if (options.body !== undefined) {
      headers.set('Content-Type', 'application/json');
    }
    const request = new Request(`${this.baseUrl}${path}`, {
      method,
      headers,
      body:
        options.body !== undefined ? JSON.stringify(options.body) : undefined,
      signal: options.signal,
    });
    const response = await this.send(request);
    if (!response.ok) {
      if (response.status === 401 && options.notifyUnauthorized !== false) {
        this.#onUnauthorized?.();
      }
      throw await errorFromResponse(response, options.signal);
    }
    return (await response.json()) as T;
  }

  /** 底层传输入口：负责 Bearer 注入、超时定时器清理与错误归一化。 */
  async send(request: Request, skipDefaultTimeout = false): Promise<Response> {
    const callerSignal = request.signal;
    if (callerSignal.aborted) {
      throw abortError(callerSignal.reason);
    }
    const headers = new Headers(request.headers);
    if (this.#token) {
      headers.set('Authorization', `Bearer ${this.#token}`);
    }

    const useTimeout =
      !skipDefaultTimeout &&
      this.#defaultTimeoutMs > 0 &&
      !noTimeoutSignals.has(callerSignal);

    const timeoutController = useTimeout ? new AbortController() : null;
    const timeoutState = { timedOut: false };
    const timer = timeoutController
      ? setTimeout(() => {
          timeoutState.timedOut = true;
          timeoutController.abort();
        }, this.#defaultTimeoutMs)
      : null;

    const combinedSignal = timeoutController
      ? AbortSignal.any([callerSignal, timeoutController.signal])
      : callerSignal;

    const isCallerAborted = () => callerSignal.aborted;
    try {
      const hasBody =
        request.method !== 'GET' &&
        request.method !== 'HEAD' &&
        request.body !== null;
      const body = hasBody ? await request.text() : undefined;
      return await this.#fetch(request.url, {
        method: request.method,
        headers,
        body,
        signal: combinedSignal,
      });
    } catch (error) {
      if (timeoutState.timedOut) {
        throw new RequestTimeoutError(undefined, { cause: error });
      }
      if (isCallerAborted() || isAbort(error)) {
        throw abortError(error);
      }
      throw new NetworkError(
        error instanceof Error ? error.message : String(error),
        { cause: error },
      );
    } finally {
      if (timer !== null) clearTimeout(timer);
    }
  }
}
