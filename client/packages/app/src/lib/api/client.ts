import { errorFromResponse, isAbort, NetworkError } from './errors';
import type {
  ChangesResponse,
  Health,
  MessageBody,
  NewMessageResult,
  Page,
  RecordsPage,
  RecordsQuery,
  SendResult,
  Session,
  SessionQuery,
} from './types';

export type Fetch = typeof fetch;

export interface ApiTarget {
  /** 外壳地址，例如 `http://127.0.0.1:8765`；不带 `/v1`。 */
  baseUrl: string;
  token: string;
}

type Query = Record<string, string | number | null | undefined>;

/** 规范化用户填的地址：去掉末尾的 `/` 和误填的 `/v1`。 */
export function normalizeBaseUrl(url: string): string {
  return url.trim().replace(/\/+$/, '').replace(/\/v1$/, '');
}

const LOOPBACK_URL = /^http:\/\/(127\.0\.0\.1|localhost)(:\d{1,5})?$/;
const HTTPS_URL = /^https:\/\/[^\s/?#@]+$/;

/** 本机外壳的地址：`http://127.0.0.1` 或 `http://localhost`，端口任意。 */
export function isLoopbackUrl(url: string): boolean {
  return LOOPBACK_URL.test(normalizeBaseUrl(url));
}

/** App 能连的地址：本机的 http 或任意 https；其余的会被 CSP 拦下，看起来却像“连不上”。 */
export function isAllowedBaseUrl(url: string): boolean {
  const address = normalizeBaseUrl(url);
  return LOOPBACK_URL.test(address) || HTTPS_URL.test(address);
}

/**
 * 外壳 HTTP API 的客户端。每个请求都带 `Authorization: Bearer <token>`；非 2xx 响应抛 `ApiError`，
 * 拿不到响应抛 `NetworkError`，被取消时抛原样的 `AbortError`。
 */
export class ApiClient {
  readonly baseUrl: string;
  readonly #token: string;
  readonly #fetch: Fetch;

  constructor(target: ApiTarget, fetchImpl: Fetch = fetch) {
    this.baseUrl = normalizeBaseUrl(target.baseUrl);
    this.#token = target.token;
    // 浏览器的 fetch 必须以 window 为 this 调用。
    this.#fetch = fetchImpl === fetch ? fetch.bind(globalThis) : fetchImpl;
  }

  health(signal?: AbortSignal): Promise<Health> {
    return this.#json('GET', '/health', { signal });
  }

  /** 长轮询：`after` 为 0 时只返回当前 seq；`wait` 为 0 到 25 秒。 */
  changes(
    after: number,
    wait: number,
    signal?: AbortSignal,
  ): Promise<ChangesResponse> {
    return this.#json('GET', '/changes', { query: { after, wait }, signal });
  }

  listSessions(
    query: SessionQuery = {},
    signal?: AbortSignal,
  ): Promise<Page<Session>> {
    return this.#json('GET', '/sessions', {
      query: {
        parent: query.parent,
        timer: query.timer,
        agent: query.agent,
        cursor: query.cursor,
        limit: query.limit,
      },
      signal,
    });
  }

  getSession(id: string, signal?: AbortSignal): Promise<Session> {
    return this.#json('GET', `/sessions/${encodeURIComponent(id)}`, {
      signal,
    });
  }

  renameSession(
    id: string,
    title: string,
    signal?: AbortSignal,
  ): Promise<Session> {
    return this.#json('PATCH', `/sessions/${encodeURIComponent(id)}`, {
      body: { title },
      signal,
    });
  }

  records(
    id: string,
    query: RecordsQuery = {},
    signal?: AbortSignal,
  ): Promise<RecordsPage> {
    return this.#json('GET', `/sessions/${encodeURIComponent(id)}/records`, {
      query: { after: query.after, before: query.before, limit: query.limit },
      signal,
    });
  }

  /** 记录里 `image_ref`（`<seq>:<下标>`）指向的图片。 */
  async image(id: string, ref: string, signal?: AbortSignal): Promise<Blob> {
    const [seq, index] = ref.split(':');
    const response = await this.#send(
      'GET',
      `/sessions/${encodeURIComponent(id)}/images/${encodeURIComponent(seq ?? '')}/${encodeURIComponent(index ?? '')}`,
      { signal },
    );
    return response.blob();
  }

  sendMessage(
    id: string,
    body: MessageBody,
    signal?: AbortSignal,
  ): Promise<SendResult> {
    return this.#json('POST', `/sessions/${encodeURIComponent(id)}/messages`, {
      body,
      signal,
    });
  }

  newMessage(
    body: MessageBody,
    signal?: AbortSignal,
  ): Promise<NewMessageResult> {
    return this.#json('POST', '/sessions/new-message', { body, signal });
  }

  async #json<T>(
    method: string,
    path: string,
    options: { query?: Query; body?: unknown; signal?: AbortSignal },
  ): Promise<T> {
    const response = await this.#send(method, path, options);
    return (await response.json()) as T;
  }

  async #send(
    method: string,
    path: string,
    options: { query?: Query; body?: unknown; signal?: AbortSignal },
  ): Promise<Response> {
    const url = `${this.baseUrl}/v1${path}${queryString(options.query)}`;
    const headers: Record<string, string> = {
      Authorization: `Bearer ${this.#token}`,
    };
    if (options.body !== undefined)
      headers['Content-Type'] = 'application/json; charset=utf-8';
    let response: Response;
    try {
      response = await this.#fetch(url, {
        method,
        headers,
        body:
          options.body === undefined ? undefined : JSON.stringify(options.body),
        signal: options.signal,
      });
    } catch (error) {
      if (isAbort(error)) throw error;
      throw new NetworkError(
        error instanceof Error ? error.message : String(error),
        { cause: error },
      );
    }
    if (!response.ok) throw await errorFromResponse(response);
    return response;
  }
}

function queryString(query: Query | undefined): string {
  if (!query) return '';
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(query))
    if (value !== undefined && value !== null) params.set(key, String(value));
  const text = params.toString();
  return text ? `?${text}` : '';
}
