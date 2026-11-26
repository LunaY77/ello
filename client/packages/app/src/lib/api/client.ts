import createClient, { type Client } from 'openapi-fetch';

import {
  errorFromResponse,
  isAbort,
  NetworkError,
  RequestTimeoutError,
} from './errors';
import type { paths } from './schema';
import { decodeStreamEvent, SseParser } from './sse';
import type {
  Agent,
  Approval,
  ApprovalDecision,
  ApprovalQuery,
  ChangesResponse,
  DreamRun,
  DreamRunsQuery,
  EventStatus,
  Health,
  InstructionFile,
  InstructionKey,
  Instructions,
  MemoryContent,
  MemoryListing,
  MemoryTopic,
  MessageBody,
  ModelSource,
  NewMessageResult,
  OutboxQuery,
  OutboxRow,
  Page,
  RawPage,
  RawQuery,
  RecordsPage,
  RecordsQuery,
  ResolveAction,
  Run,
  RunQuery,
  SendResult,
  Session,
  SessionQuery,
  StreamEvent,
  Timer,
  TimerQuery,
  TimerStatus,
} from './types';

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

export interface StreamHandlers {
  /** 拿到了 2xx 响应，流开始了。 */
  onOpen?(): void;
  /** 收到了一块数据（包括心跳注释）：连接还活着。 */
  onData?(): void;
  onEvent(event: StreamEvent): void;
}

export const DEFAULT_TIMEOUT_MS = 20_000;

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

/** 本机服务的地址：`http://127.0.0.1`、`http://localhost` 或 `http://[::1]`，端口任意。 */
export function isLoopbackUrl(raw: string): boolean {
  const url = parseHttpUrl(raw.trim());
  if (!url || url.protocol !== 'http:') return false;
  return (
    url.hostname === '127.0.0.1' ||
    url.hostname === 'localhost' ||
    url.hostname === '[::1]' ||
    url.hostname === '::1'
  );
}

/** App 能连的地址：本机的 http 或任意 https（支持 IPv6 与反代子路径）。 */
export function isAllowedBaseUrl(raw: string): boolean {
  const url = parseHttpUrl(raw.trim());
  if (!url) return false;
  return isLoopbackUrl(raw) || url.protocol === 'https:';
}

/**
 * 基于 `openapi-fetch` 的服务 HTTP API 客户端。
 * 统一注入 Bearer token、默认超时、401 全局回调，以及 `signal?.aborted` / `isAbort` 透传。
 */
export class ApiClient {
  readonly baseUrl: string;
  readonly #token: string;
  readonly #fetch: Fetch;
  readonly #client: Client<paths>;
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
    this.#client = createClient<paths>({
      baseUrl: this.baseUrl,
      fetch: (input: Request) => this.#transport(input),
    });
  }

  health(signal?: AbortSignal): Promise<Health> {
    return this.#unwrap(this.#client.GET('/v1/health', { signal }));
  }

  /** 长轮询：`after` 为 0 时只返回当前 seq；`wait` 为 0 到 25 秒。 */
  changes(
    after: number,
    wait: number,
    signal?: AbortSignal,
  ): Promise<ChangesResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/changes', {
        params: { query: { after, wait } },
        // 长轮询由 watchChanges 自己控制超时，避免默认短超时打断 25s 挂起。
        signal: this.#withNoDefaultTimeout(signal),
      }),
    );
  }

  listSessions(
    query: SessionQuery = {},
    signal?: AbortSignal,
  ): Promise<Page<Session>> {
    return this.#unwrap(
      this.#client.GET('/v1/sessions', {
        params: { query },
        signal,
      }),
    ) as Promise<Page<Session>>;
  }

  getSession(id: string, signal?: AbortSignal): Promise<Session> {
    return this.#unwrap(
      this.#client.GET('/v1/sessions/{sid}', {
        params: { path: { sid: id } },
        signal,
      }),
    ) as Promise<Session>;
  }

  renameSession(
    id: string,
    title: string | null,
    signal?: AbortSignal,
  ): Promise<Session> {
    return this.#unwrap(
      this.#client.PATCH('/v1/sessions/{sid}', {
        params: { path: { sid: id } },
        body: { title: title ?? '' },
        signal,
      }),
    ) as Promise<Session>;
  }

  records(
    id: string,
    query: RecordsQuery = {},
    signal?: AbortSignal,
  ): Promise<RecordsPage> {
    return this.#unwrap(
      this.#client.GET('/v1/sessions/{sid}/records', {
        params: { path: { sid: id }, query },
        signal,
      }),
    ) as unknown as Promise<RecordsPage>;
  }

  sendMessage(
    sessionId: string,
    body: MessageBody,
    signal?: AbortSignal,
  ): Promise<SendResult> {
    return this.#unwrap(
      this.#client.POST('/v1/sessions/{sid}/messages', {
        params: { path: { sid: sessionId } },
        body,
        signal,
      }),
    );
  }

  event(id: number, signal?: AbortSignal): Promise<EventStatus> {
    return this.#unwrap(
      this.#client.GET('/v1/events/{eid}', {
        params: { path: { eid: id } },
        signal,
      }),
    ) as Promise<EventStatus>;
  }

  newMessage(
    body: MessageBody,
    signal?: AbortSignal,
  ): Promise<NewMessageResult> {
    return this.#unwrap(
      this.#client.POST('/v1/sessions/new-message', {
        body,
        signal,
      }),
    ) as Promise<NewMessageResult>;
  }

  rawRecords(
    id: string,
    query: RawQuery = {},
    signal?: AbortSignal,
  ): Promise<RawPage> {
    return this.#unwrap(
      this.#client.GET('/v1/sessions/{sid}/raw', {
        params: { path: { sid: id }, query },
        signal,
      }),
    ) as unknown as Promise<RawPage>;
  }

  cancelSession(
    id: string,
    signal?: AbortSignal,
  ): Promise<{ cancelled: boolean }> {
    return this.#unwrap(
      this.#client.POST('/v1/sessions/{sid}/cancel', {
        params: { path: { sid: id } },
        signal,
      }),
    );
  }

  listAgents(signal?: AbortSignal): Promise<{ items: Agent[] }> {
    return this.#unwrap(
      this.#client.GET('/v1/agents', { signal }),
    ) as unknown as Promise<{ items: Agent[] }>;
  }

  getModels(signal?: AbortSignal): Promise<ModelSource> {
    return this.#unwrap(
      this.#client.GET('/v1/models', { signal }),
    ) as unknown as Promise<ModelSource>;
  }

  listRuns(query: RunQuery = {}, signal?: AbortSignal): Promise<Page<Run>> {
    return this.#unwrap(
      this.#client.GET('/v1/runs', {
        params: { query },
        signal,
      }),
    ) as Promise<Page<Run>>;
  }

  cancelRun(id: string, signal?: AbortSignal): Promise<{ cancelled: boolean }> {
    return this.#unwrap(
      this.#client.POST('/v1/runs/{rid}/cancel', {
        params: { path: { rid: id } },
        signal,
      }),
    );
  }

  listApprovals(
    query: ApprovalQuery = {},
    signal?: AbortSignal,
  ): Promise<Page<Approval>> {
    const exclude = query.exclude_status
      ? Array.isArray(query.exclude_status)
        ? query.exclude_status
        : [query.exclude_status]
      : undefined;
    return this.#unwrap(
      this.#client.GET('/v1/approvals', {
        params: {
          query: {
            status: query.status,
            exclude_status: exclude,
            cursor: query.cursor,
            limit: query.limit,
          },
        },
        signal,
      }),
    ) as Promise<Page<Approval>>;
  }

  answerApproval(
    id: number,
    decision: ApprovalDecision,
    signal?: AbortSignal,
  ): Promise<Approval> {
    return this.#unwrap(
      this.#client.POST('/v1/approvals/{aid}', {
        params: { path: { aid: id } },
        body: { decision },
        signal,
      }),
    ) as Promise<Approval>;
  }

  listTimers(
    query: TimerQuery = {},
    signal?: AbortSignal,
  ): Promise<Page<Timer>> {
    const status = query.status
      ? Array.isArray(query.status)
        ? query.status
        : query.status.split(',').filter(Boolean)
      : undefined;
    return this.#unwrap(
      this.#client.GET('/v1/timers', {
        params: {
          query: {
            status,
            kind: query.kind,
            cursor: query.cursor,
            limit: query.limit,
          },
        },
        signal,
      }),
    ) as Promise<Page<Timer>>;
  }

  setTimerStatus(
    id: number,
    status: Extract<TimerStatus, 'active' | 'paused'>,
    signal?: AbortSignal,
  ): Promise<Timer> {
    return this.#unwrap(
      this.#client.PATCH('/v1/timers/{tid}', {
        params: { path: { tid: id } },
        body: { status },
        signal,
      }),
    ) as Promise<Timer>;
  }

  deleteTimer(
    id: number,
    signal?: AbortSignal,
  ): Promise<{ id: number; status: string }> {
    return this.#unwrap(
      this.#client.DELETE('/v1/timers/{tid}', {
        params: { path: { tid: id } },
        signal,
      }),
    );
  }

  listOutbox(
    query: OutboxQuery = {},
    signal?: AbortSignal,
  ): Promise<Page<OutboxRow>> {
    return this.#unwrap(
      this.#client.GET('/v1/outbox', {
        params: { query },
        signal,
      }),
    ) as Promise<Page<OutboxRow>>;
  }

  sessionOutbox(
    sessionId: string,
    signal?: AbortSignal,
  ): Promise<{ items: OutboxRow[] }> {
    return this.#unwrap(
      this.#client.GET('/v1/sessions/{sid}/outbox', {
        params: { path: { sid: sessionId } },
        signal,
      }),
    ) as Promise<{ items: OutboxRow[] }>;
  }

  resolveOutbox(
    id: number,
    action: ResolveAction,
    signal?: AbortSignal,
  ): Promise<OutboxRow> {
    return this.#unwrap(
      this.#client.POST('/v1/outbox/{oid}/resolve', {
        params: { path: { oid: id } },
        body: { action },
        signal,
      }),
    ) as Promise<OutboxRow>;
  }

  memory(signal?: AbortSignal): Promise<MemoryListing> {
    return this.#unwrap(this.#client.GET('/v1/memory', { signal }));
  }

  memoryTopic(name: string, signal?: AbortSignal): Promise<MemoryTopic> {
    return this.#unwrap(
      this.#client.GET('/v1/memory/{name}', {
        params: { path: { name } },
        signal,
      }),
    );
  }

  saveMemory(
    name: string,
    content: MemoryContent,
    expectedRevision: string | null,
    signal?: AbortSignal,
  ): Promise<MemoryTopic> {
    return this.#unwrap(
      this.#client.PUT('/v1/memory/{name}', {
        params: { path: { name } },
        body: { ...content, expected_revision: expectedRevision },
        signal,
      }),
    );
  }

  deleteMemory(
    name: string,
    expectedRevision: string,
    signal?: AbortSignal,
  ): Promise<void> {
    return this.#unwrapVoid(
      this.#client.DELETE('/v1/memory/{name}', {
        params: {
          path: { name },
          query: { expected_revision: expectedRevision },
        },
        signal,
      }),
    );
  }

  instructions(signal?: AbortSignal): Promise<Instructions> {
    return this.#unwrap(
      this.#client.GET('/v1/instructions', { signal }),
    ) as Promise<Instructions>;
  }

  saveInstruction(
    key: InstructionKey,
    text: string,
    expectedRevision: string | null,
    signal?: AbortSignal,
  ): Promise<InstructionFile> {
    return this.#unwrap(
      this.#client.PUT('/v1/instructions/{name}', {
        params: { path: { name: key } },
        body: { text, expected_revision: expectedRevision },
        signal,
      }),
    ) as Promise<InstructionFile>;
  }

  dreamRuns(
    query: DreamRunsQuery = {},
    signal?: AbortSignal,
  ): Promise<Page<DreamRun>> {
    return this.#unwrap(
      this.#client.GET('/v1/dream/runs', {
        params: { query },
        signal,
      }),
    ) as Promise<Page<DreamRun>>;
  }

  async image(
    sessionId: string,
    seq: number,
    index: number,
    signal?: AbortSignal,
  ): Promise<Blob> {
    const request = new Request(
      `${this.baseUrl}/v1/sessions/${encodeURIComponent(sessionId)}/images/${seq}/${index}`,
      { method: 'GET', signal },
    );
    const response = await this.#transport(request);
    if (!response.ok) {
      if (response.status === 401) this.#onUnauthorized?.();
      throw await errorFromResponse(response, signal);
    }
    try {
      return await response.blob();
    } catch (error) {
      if (signal?.aborted || isAbort(error)) throw abortError(error);
      throw new NetworkError(
        error instanceof Error ? error.message : String(error),
        { cause: error },
      );
    }
  }

  /**
   * 读一个会话的流式输出（`GET /v1/sessions/{id}/stream`，SSE）。
   * 服务正常关掉连接时返回；HTTP 错误抛 `ApiError`，读到一半断开抛 `NetworkError`，
   * signal 触发时抛 `AbortError`。
   */
  async stream(
    id: string,
    handlers: StreamHandlers,
    signal: AbortSignal,
  ): Promise<void> {
    const request = new Request(
      `${this.baseUrl}/v1/sessions/${encodeURIComponent(id)}/stream`,
      {
        method: 'GET',
        headers: { Accept: 'text/event-stream' },
        signal: this.#withNoDefaultTimeout(signal),
      },
    );
    const response = await this.#transport(request, true);
    if (!response.ok) {
      if (response.status === 401) this.#onUnauthorized?.();
      throw await errorFromResponse(response, signal);
    }
    if (!response.body) throw new NetworkError('流式输出没有响应体');
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    const parser = new SseParser();
    handlers.onOpen?.();
    try {
      for (;;) {
        let chunk: ReadableStreamReadResult<Uint8Array>;
        try {
          chunk = await reader.read();
        } catch (error) {
          if (isAbort(error) || signal.aborted) throw abortError(error);
          throw new NetworkError(
            error instanceof Error ? error.message : String(error),
            { cause: error },
          );
        }
        if (signal.aborted) throw abortError(signal.reason);
        const text = chunk.done
          ? decoder.decode()
          : decoder.decode(chunk.value, { stream: true });
        if (!chunk.done) handlers.onData?.();
        const isSignalAborted = () => signal.aborted;
        for (const frame of parser.push(text)) {
          const event = decodeStreamEvent(frame);
          if (event) handlers.onEvent(event);
          if (isSignalAborted()) throw abortError(signal.reason);
        }
        if (chunk.done) return;
      }
    } finally {
      reader.cancel().catch(() => undefined);
    }
  }

  #withNoDefaultTimeout(signal?: AbortSignal): AbortSignal | undefined {
    if (!signal) return undefined;
    noTimeoutSignals.add(signal);
    return signal;
  }

  async #unwrap<T>(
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

  async #unwrapVoid(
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

  async #transport(
    request: Request,
    skipDefaultTimeout = false,
  ): Promise<Response> {
    const callerSignal = request.signal;
    const headers = new Headers(request.headers);
    headers.set('Authorization', `Bearer ${this.#token}`);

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
        throw new RequestTimeoutError('请求超时', { cause: error });
      }
      if (callerSignal.aborted || isAbort(error)) {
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

const noTimeoutSignals = new WeakSet<AbortSignal>();

/** 读流或请求被取消：统一成 `AbortError`，调用方用 `isAbort` 判断。 */
function abortError(cause: unknown): DOMException {
  if (cause instanceof DOMException && cause.name === 'AbortError')
    return cause;
  return new DOMException('The operation was aborted.', 'AbortError');
}
