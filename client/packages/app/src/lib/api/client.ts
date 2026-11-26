import { errorFromResponse, isAbort, NetworkError } from './errors';
import { decodeStreamEvent, SseParser } from './sse';
import type {
  Agent,
  Approval,
  ApprovalDecision,
  ApprovalQuery,
  ChangesResponse,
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
  /** 外壳地址，例如 `http://127.0.0.1:8765`；不带 `/v1`。 */
  baseUrl: string;
  token: string;
}

type Query = Record<string, string | number | null | undefined>;

export interface StreamHandlers {
  /** 拿到了 2xx 响应，流开始了。 */
  onOpen?(): void;
  /** 收到了一块数据（包括心跳注释）：连接还活着。 */
  onData?(): void;
  onEvent(event: StreamEvent): void;
}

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

  /** App 发出的一条消息（`owner.message`）的状态。 */
  event(id: number, signal?: AbortSignal): Promise<EventStatus> {
    return this.#json('GET', `/events/${encodeURIComponent(id)}`, { signal });
  }

  newMessage(
    body: MessageBody,
    signal?: AbortSignal,
  ): Promise<NewMessageResult> {
    return this.#json('POST', '/sessions/new-message', { body, signal });
  }

  /** 外部 Harness 的子会话的原始记录，按 `seq` 往后读。没有原始记录时外壳返回 404 `A0007`。 */
  rawRecords(
    id: string,
    query: RawQuery = {},
    signal?: AbortSignal,
  ): Promise<RawPage> {
    return this.#json('GET', `/sessions/${encodeURIComponent(id)}/raw`, {
      query: { after: query.after, limit: query.limit },
      signal,
    });
  }

  /** 取消一个会话正在进行的运行；没有在运行时返回 `{cancelled: false}`，不是错误。 */
  cancelSession(
    id: string,
    signal?: AbortSignal,
  ): Promise<{ cancelled: boolean }> {
    return this.#json('POST', `/sessions/${encodeURIComponent(id)}/cancel`, {
      signal,
    });
  }

  listAgents(signal?: AbortSignal): Promise<{ items: Agent[] }> {
    return this.#json('GET', '/agents', { signal });
  }

  getModels(signal?: AbortSignal): Promise<ModelSource> {
    return this.#json('GET', '/models', { signal });
  }

  // ---- 运行、定时器与主动消息（§10.5） ----

  listRuns(query: RunQuery = {}, signal?: AbortSignal): Promise<Page<Run>> {
    return this.#json('GET', '/runs', {
      query: {
        status: query.status,
        session: query.session,
        cursor: query.cursor,
        limit: query.limit,
      },
      signal,
    });
  }

  /** 取消一个运行；已经结束时外壳返回 409。 */
  cancelRun(id: string, signal?: AbortSignal): Promise<{ cancelled: boolean }> {
    return this.#json('POST', `/runs/${encodeURIComponent(id)}/cancel`, {
      signal,
    });
  }

  // ---- 审批（§10.8） ----

  listApprovals(
    query: ApprovalQuery = {},
    signal?: AbortSignal,
  ): Promise<Page<Approval>> {
    return this.#json('GET', '/approvals', {
      query: {
        status: query.status,
        cursor: query.cursor,
        limit: query.limit,
      },
      signal,
    });
  }

  /** 回答一张审批单；已经不是 `pending` 时外壳返回 409 `B2013`。 */
  answerApproval(
    id: number,
    decision: ApprovalDecision,
    signal?: AbortSignal,
  ): Promise<Approval> {
    return this.#json('POST', `/approvals/${id}`, {
      body: { decision },
      signal,
    });
  }

  listTimers(
    query: TimerQuery = {},
    signal?: AbortSignal,
  ): Promise<Page<Timer>> {
    return this.#json('GET', '/timers', {
      query: {
        status: query.status,
        kind: query.kind,
        cursor: query.cursor,
        limit: query.limit,
      },
      signal,
    });
  }

  /** 暂停或恢复一个定时器。 */
  setTimerStatus(
    id: number,
    status: Extract<TimerStatus, 'paused' | 'active'>,
    signal?: AbortSignal,
  ): Promise<Timer> {
    return this.#json('PATCH', `/timers/${encodeURIComponent(id)}`, {
      body: { status },
      signal,
    });
  }

  /** 取消一个定时器（行不删除，状态变为 `cancelled`）。 */
  deleteTimer(
    id: number,
    signal?: AbortSignal,
  ): Promise<{ id: number; status: 'cancelled' }> {
    return this.#json('DELETE', `/timers/${encodeURIComponent(id)}`, {
      signal,
    });
  }

  listOutbox(
    query: OutboxQuery = {},
    signal?: AbortSignal,
  ): Promise<Page<OutboxRow>> {
    return this.#json('GET', '/outbox', {
      query: {
        kind: query.kind,
        status: query.status,
        cursor: query.cursor,
        limit: query.limit,
      },
      signal,
    });
  }

  /** 一个会话产生的发件箱行，按 id 升序。 */
  sessionOutbox(
    id: string,
    signal?: AbortSignal,
  ): Promise<{ items: OutboxRow[] }> {
    return this.#json('GET', `/sessions/${encodeURIComponent(id)}/outbox`, {
      signal,
    });
  }

  /** 主人核对过一行 `uncertain` 的投递：已经发出了，或者重新发送。 */
  resolveOutbox(
    id: number,
    action: ResolveAction,
    signal?: AbortSignal,
  ): Promise<OutboxRow> {
    return this.#json('POST', `/outbox/${encodeURIComponent(id)}/resolve`, {
      body: { action },
      signal,
    });
  }

  // ---- 记忆与指令（§10.6） ----

  memory(signal?: AbortSignal): Promise<MemoryListing> {
    return this.#json('GET', '/memory', { signal });
  }

  memoryTopic(name: string, signal?: AbortSignal): Promise<MemoryTopic> {
    return this.#json('GET', `/memory/${encodeURIComponent(name)}`, { signal });
  }

  /** 新建（`expectedRevision` 为 null）或覆盖一条记忆；版本不符时外壳返回 409 `B2302`。 */
  saveMemory(
    name: string,
    content: MemoryContent,
    expectedRevision: string | null,
    signal?: AbortSignal,
  ): Promise<MemoryTopic> {
    return this.#json('PUT', `/memory/${encodeURIComponent(name)}`, {
      body: { ...content, expected_revision: expectedRevision },
      signal,
    });
  }

  /** 删除一条记忆；成功时外壳返回 204，没有响应体。 */
  async deleteMemory(
    name: string,
    expectedRevision: string,
    signal?: AbortSignal,
  ): Promise<void> {
    await this.#send('DELETE', `/memory/${encodeURIComponent(name)}`, {
      query: { expected_revision: expectedRevision },
      signal,
    });
  }

  instructions(signal?: AbortSignal): Promise<Instructions> {
    return this.#json('GET', '/instructions', { signal });
  }

  saveInstruction(
    key: InstructionKey,
    text: string,
    expectedRevision: string | null,
    signal?: AbortSignal,
  ): Promise<InstructionFile> {
    return this.#json('PUT', `/instructions/${encodeURIComponent(key)}`, {
      body: { text, expected_revision: expectedRevision },
      signal,
    });
  }

  /**
   * 读一个会话的逐字流（`GET /v1/sessions/{id}/stream`，SSE）。用 fetch 读，好带 `Authorization` 头。
   * 外壳正常关掉连接时返回；HTTP 错误抛 `ApiError`，读到一半断开抛 `NetworkError`，
   * signal 触发时抛 `AbortError`。不认识的事件跳过。
   */
  async stream(
    id: string,
    handlers: StreamHandlers,
    signal: AbortSignal,
  ): Promise<void> {
    const response = await this.#send(
      'GET',
      `/sessions/${encodeURIComponent(id)}/stream`,
      { signal, accept: 'text/event-stream' },
    );
    if (!response.body) throw new NetworkError('逐字流没有响应体');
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
        for (const frame of parser.push(text)) {
          const event = decodeStreamEvent(frame);
          if (event) handlers.onEvent(event);
          if (signal.aborted as boolean) throw abortError(signal.reason);
        }
        if (chunk.done) return;
      }
    } finally {
      reader.cancel().catch(() => undefined);
    }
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
    options: {
      query?: Query;
      body?: unknown;
      signal?: AbortSignal;
      accept?: string;
    },
  ): Promise<Response> {
    const url = `${this.baseUrl}/v1${path}${queryString(options.query)}`;
    const headers: Record<string, string> = {
      Authorization: `Bearer ${this.#token}`,
    };
    if (options.accept) headers.Accept = options.accept;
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

/** 读流时被取消：统一成 `AbortError`，调用方用 `isAbort` 判断。 */
function abortError(cause: unknown): DOMException {
  if (cause instanceof DOMException && cause.name === 'AbortError')
    return cause;
  return new DOMException('The operation was aborted.', 'AbortError');
}

function queryString(query: Query | undefined): string {
  if (!query) return '';
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(query))
    if (value !== undefined && value !== null) params.set(key, String(value));
  const text = params.toString();
  return text ? `?${text}` : '';
}
