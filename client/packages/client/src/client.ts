import {
  PROTOCOL_VERSION,
  validate,
  type ErrorInfo,
  type MethodName,
  type NotificationName,
  type Notifications,
  type Params,
  type Result,
  type SessionEvent,
  type SessionSnapshot,
} from '@ello/protocol';
import { ClientError, ConnectError, RpcError } from './errors.js';
import { applySessionChanged, applySessionPage, initialSessionList } from './state/list.js';
import { initialSessionState, needsResync, reduceSession } from './state/session.js';
import type {
  ClientState,
  ConnectFailure,
  ResyncReason,
  SessionFilter,
  SessionState,
  UserInput,
} from './state/types.js';
import type { ConnectReason, Connector, Transport } from './transport.js';

/** Server 接受的单帧上限（协议的 MAX_INBOUND_FRAME）；超过的请求不发送。 */
export const MAX_INBOUND_FRAME = 32 * 1024 * 1024;
/** Server 发出的单帧上限（协议的 MAX_OUTBOUND_FRAME）；Client 必须接受到这个大小。 */
export const MAX_OUTBOUND_FRAME = 129 * 1024 * 1024;
const PAGE_LIMIT = 1000;
const LIST_LIMIT = 50;
const PROTOCOL_ERROR = 1002;

export interface ClientOptions {
  connector: Connector;
  token?: string;
  reconnect?: boolean;
  connectTimeoutMs?: number;
}

/** 由本包管理状态的方法不经 request。 */
export type PlainMethod = Exclude<
  MethodName,
  'handshake' | 'session.create' | 'session.subscribe' | 'session.unsubscribe' | 'session.input'
>;
export type AnyNotification = { [N in NotificationName]: { method: N; params: Notifications[N] } }[NotificationName];

export interface RequestOptions {
  signal?: AbortSignal;
}
export interface OpenOptions extends RequestOptions {
  history?: number;
}
export interface SubmitOptions extends RequestOptions {
  kind?: 'steer' | 'follow_up';
  inputId?: string;
}
export type OpenTarget = { sessionId: string } | { create: Params<'session.create'> };

interface Pending {
  method: MethodName;
  resolve(result: unknown): void;
  reject(error: unknown): void;
  /** 响应到达时同步调用（resolve 的后续在 microtask 中运行，订阅的事件可能先到）。 */
  onResult?(result: unknown): void;
  /** 断线时保留，重连后以同一参数重发（只有 submit 的 session.input）。 */
  resend?: { params: Params<'session.input'> };
}

interface Opening {
  controller: AbortController;
  history: number;
}

const BACKOFF = (attempt: number) => Math.min(250 * 2 ** (attempt - 1), 10_000);

/** TUI、App 与 `ello -p` 共用的协议 Client：连接与重连、类型化请求、会话状态。 */
export class ElloClient {
  private readonly options: Required<Omit<ClientOptions, 'token'>> & { token?: string };
  private state: ClientState = {
    connection: { status: 'idle' },
    handshake: null,
    server: null,
    sessionList: initialSessionList,
    sessions: {},
  };
  private readonly listeners = new Set<() => void>();
  private readonly notificationListeners = new Set<(n: AnyNotification) => void>();
  private notifyScheduled = false;
  private transport: Transport | null = null;
  private generation = 0;
  private nextId = 1;
  private readonly pending = new Map<number, Pending>();
  private resends: Pending[] = [];
  private everConnected = false;
  private attemptController: AbortController | null = null;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private attempt = 0;
  private closed = false;
  private epochs = 0;
  private readonly buffers = new Map<string, SessionEvent[]>();
  private readonly opening = new Map<string, Opening>();
  private readonly histories = new Map<string, number>();
  private listToken = 0;

  constructor(options: ClientOptions) {
    this.options = {
      connector: options.connector,
      token: options.token,
      reconnect: options.reconnect ?? true,
      connectTimeoutMs: options.connectTimeoutMs ?? 10_000,
    };
  }

  // 连接

  /** 以 "initial" 连接；handshake 与 server.info 都成功后 resolve，否则 reject ConnectError。 */
  async connect(): Promise<void> {
    await this.connectOnce('initial');
  }

  /** 取消退避计时，立即以 "user" 连接。 */
  async retry(): Promise<void> {
    this.clearReconnect();
    await this.connectOnce('user');
  }

  /** 结束一切：关闭通道、拒绝在途请求、停止重连；幂等。 */
  async close(): Promise<void> {
    if (this.closed) return;
    this.closed = true;
    this.clearReconnect();
    this.attemptController?.abort(new ClientError('closed'));
    this.dropTransport();
    for (const request of [...this.pending.values(), ...this.resends]) request.reject(new ClientError('closed'));
    this.pending.clear();
    this.resends = [];
    for (const opening of this.opening.values()) opening.controller.abort(new ClientError('closed'));
    this.setState({ connection: { status: 'closed', failure: null } });
  }

  // 状态

  getSnapshot(): ClientState {
    return this.state;
  }

  /** 状态变化后在一个 microtask 内合并通知一次。 */
  subscribe(listener: () => void): () => void {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }

  /** 每条通过校验的通知，按帧到达顺序同步调用。 */
  onNotification(listener: (notification: AnyNotification) => void): () => void {
    this.notificationListeners.add(listener);
    return () => this.notificationListeners.delete(listener);
  }

  // 请求

  request<M extends PlainMethod>(method: M, params: Params<M>, options: RequestOptions = {}): Promise<Result<M>> {
    return this.send(method, params, options) as Promise<Result<M>>;
  }

  // 会话

  createSession(params: Params<'session.create'>, options: OpenOptions = {}): Promise<SessionSnapshot> {
    return this.open({ create: params }, options, null);
  }

  openSession(sessionId: string, options: OpenOptions = {}): Promise<SessionSnapshot> {
    return this.open({ sessionId }, options, null);
  }

  /** 先打开 to，成功后关闭 from；失败时原会话不受影响。 */
  async switchSession(from: string | null, to: OpenTarget, options: OpenOptions = {}): Promise<SessionSnapshot> {
    const snapshot = await this.open(to, options, null);
    if (from !== null && from !== snapshot.session_id) this.closeSession(from);
    return snapshot;
  }

  /** 删除会话状态，之后的事件丢弃；已连接时发送 session.unsubscribe。 */
  closeSession(sessionId: string): void {
    this.opening.get(sessionId)?.controller.abort(new DOMException('session closed', 'AbortError'));
    this.opening.delete(sessionId);
    this.buffers.delete(sessionId);
    this.histories.delete(sessionId);
    if (sessionId in this.state.sessions) {
      const { [sessionId]: _, ...rest } = this.state.sessions;
      this.setState({ sessions: rest });
    }
    if (this.state.connection.status === 'connected') {
      this.send('session.unsubscribe', { session_id: sessionId }, {}).catch(() => undefined);
    }
  }

  /** 向上读一页；history.complete 时什么也不做。 */
  async loadHistory(sessionId: string, options: RequestOptions = {}): Promise<void> {
    const session = this.state.sessions[sessionId];
    if (!session || session.history.complete || session.history.earliestSeq <= 0) return;
    const page = await this.send(
      'session.read',
      { session_id: sessionId, before: session.history.earliestSeq, limit: 200 },
      options,
    );
    const current = this.state.sessions[sessionId];
    if (current && current.epoch === session.epoch) this.putSession(reduceSession(current, { type: 'page', page }));
  }

  /** 提交一条输入；返回即已持久化。在途时断线，重连后以同一 input_id 重发一次。 */
  async submit(sessionId: string, content: UserInput, options: SubmitOptions = {}): Promise<void> {
    const params: Params<'session.input'> = {
      session_id: sessionId,
      input_id: options.inputId ?? crypto.randomUUID(),
      kind: options.kind ?? 'steer',
      content,
    };
    await this.send('session.input', params, options, { resend: { params } });
  }

  // 会话列表

  async loadSessions(filter: SessionFilter, options: RequestOptions = {}): Promise<void> {
    const token = ++this.listToken;
    this.setState({ sessionList: { ...this.state.sessionList, loading: true } });
    await this.fetchSessions(token, filter, null, true, options);
  }

  async loadMoreSessions(options: RequestOptions = {}): Promise<void> {
    const list = this.state.sessionList;
    if (list.filter === null || list.nextCursor === null) return;
    const token = ++this.listToken;
    await this.fetchSessions(token, list.filter, list.nextCursor, false, options);
  }

  // 连接尝试

  private async connectOnce(reason: ConnectReason): Promise<void> {
    if (this.closed) throw new ClientError('closed');
    this.dropTransport();
    this.setState({ connection: { status: 'connecting', reason } });
    const controller = new AbortController();
    this.attemptController = controller;
    const timer = setTimeout(() => controller.abort(TIMEOUT), this.options.connectTimeoutMs);
    const generation = ++this.generation;
    let opened: Transport | null = null;
    try {
      opened = await this.options.connector(
        reason,
        {
          onFrame: (frame) => {
            if (generation === this.generation) this.receive(frame);
          },
          onClose: (code, closeReason) => {
            if (generation === this.generation) this.lost({ kind: 'closed', code, reason: closeReason });
          },
        },
        controller.signal,
      );
      if (controller.signal.aborted) throw controller.signal.reason;
      this.transport = opened;
      const handshake = await this.send(
        'handshake',
        { protocol_version: PROTOCOL_VERSION, ...(this.options.token ? { token: this.options.token } : {}) },
        { signal: controller.signal },
        { connecting: true },
      );
      const server = await this.send('server.info', {}, { signal: controller.signal }, { connecting: true });
      clearTimeout(timer);
      const restarted = this.state.handshake !== null && this.state.handshake.daemon_id !== handshake.daemon_id;
      const reconnected = this.everConnected;
      this.everConnected = true;
      this.attempt = 0;
      this.setState({ handshake, server, connection: { status: 'connected' } });
      if (reconnected) this.afterReconnect(restarted ? 'restarted' : 'reconnected');
    } catch (error) {
      clearTimeout(timer);
      if (generation === this.generation) this.dropTransport();
      const failure = this.classify(error, controller.signal);
      this.attemptFailed(failure);
      throw new ConnectError(failure);
    } finally {
      if (this.attemptController === controller) this.attemptController = null;
    }
  }

  private classify(error: unknown, signal: AbortSignal): ConnectFailure {
    if (signal.reason === TIMEOUT) return { kind: 'timeout' };
    if (error instanceof RpcError) return { kind: 'rejected', error: { code: error.code, message: error.message, data: error.data } };
    if (error instanceof LostDuringConnect) return error.failure;
    if (error instanceof ClientError) return { kind: 'closed', code: null, reason: error.kind };
    const code = typeof (error as { code?: unknown })?.code === 'string' ? (error as { code: string }).code : null;
    return { kind: 'transport', code, message: error instanceof Error ? error.message : String(error) };
  }

  private attemptFailed(failure: ConnectFailure): void {
    if (this.closed) return;
    if (!this.everConnected || failure.kind === 'rejected') {
      this.setState({ connection: { status: 'unavailable', failure } });
      return;
    }
    this.scheduleReconnect(failure);
  }

  private lost(failure: ConnectFailure): void {
    const wasConnected = this.state.connection.status === 'connected';
    this.dropTransport();
    for (const [id, request] of this.pending) {
      this.pending.delete(id);
      if (request.resend) this.resends.push(request);
      else request.reject(wasConnected ? new ClientError('lost') : new LostDuringConnect(failure));
    }
    if (!wasConnected) return; // 连接尝试中的断开由 connectOnce 处理
    const sessions: Record<string, SessionState> = {};
    for (const [id, session] of Object.entries(this.state.sessions)) sessions[id] = { ...session, sync: 'stale' };
    this.setState({ sessions });
    if (!this.options.reconnect) {
      for (const request of this.resends) request.reject(new ClientError('lost'));
      this.resends = [];
      this.setState({ connection: { status: 'closed', failure } });
      return;
    }
    this.scheduleReconnect(failure);
  }

  private scheduleReconnect(failure: ConnectFailure): void {
    this.attempt += 1;
    const delay = BACKOFF(this.attempt);
    this.setState({ connection: { status: 'reconnecting', attempt: this.attempt, retryAt: Date.now() + delay, failure } });
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      this.connectOnce('auto').catch(() => undefined);
    }, delay);
  }

  private afterReconnect(reason: ResyncReason): void {
    const resends = this.resends;
    this.resends = [];
    for (const request of resends) {
      this.send('session.input', request.resend!.params, {}, { resend: request.resend }).then(request.resolve, request.reject);
    }
    for (const sessionId of Object.keys(this.state.sessions)) this.resubscribe(sessionId, reason);
    const filter = this.state.sessionList.filter;
    if (filter !== null) this.loadSessions(filter).catch(() => undefined);
  }

  private clearReconnect(): void {
    if (this.reconnectTimer !== null) clearTimeout(this.reconnectTimer);
    this.reconnectTimer = null;
  }

  private dropTransport(): void {
    this.generation += this.transport ? 1 : 0;
    this.transport?.close();
    this.transport = null;
  }

  // 帧

  private send<M extends MethodName>(
    method: M,
    params: Params<M>,
    options: RequestOptions,
    extra: { connecting?: boolean; resend?: Pending['resend']; onResult?: (result: Result<M>) => void } = {},
  ): Promise<Result<M>> {
    if (this.closed) return Promise.reject(new ClientError('closed'));
    if (!this.transport || (!extra.connecting && this.state.connection.status !== 'connected')) {
      return Promise.reject(new ClientError('not_connected'));
    }
    if (options.signal?.aborted) return Promise.reject(options.signal.reason);
    const id = this.nextId++;
    const frame = JSON.stringify({ jsonrpc: '2.0', id, method, params });
    if (new TextEncoder().encode(frame).byteLength > MAX_INBOUND_FRAME) {
      return Promise.reject(new ClientError('frame_too_large'));
    }
    const transport = this.transport;
    return new Promise<Result<M>>((resolve, reject) => {
      const abort = () => {
        this.pending.delete(id);
        reject(options.signal!.reason);
      };
      options.signal?.addEventListener('abort', abort, { once: true });
      const cleanup = () => options.signal?.removeEventListener('abort', abort);
      this.pending.set(id, {
        method,
        resolve: (result) => {
          cleanup();
          resolve(result as Result<M>);
        },
        reject: (error) => {
          cleanup();
          reject(error);
        },
        onResult: extra.onResult as Pending['onResult'],
        resend: extra.resend,
      });
      transport.send(frame);
    });
  }

  private receive(frame: string): void {
    let message: Record<string, unknown>;
    try {
      message = JSON.parse(frame) as Record<string, unknown>;
    } catch {
      this.protocolError('frame is not JSON');
      return;
    }
    if (typeof message !== 'object' || message === null || Array.isArray(message)) {
      this.protocolError('frame is not a JSON-RPC object');
      return;
    }
    if ('method' in message) {
      if (!validate.notification(message)) {
        this.protocolError(`invalid notification ${String(message.method)}`);
        return;
      }
      this.dispatch(message as unknown as AnyNotification);
      return;
    }
    const request = this.pending.get(message.id as number);
    if (!request) return; // 已中止或旧连接的迟到响应
    this.pending.delete(message.id as number);
    if ('error' in message) {
      request.reject(new RpcError(request.method, message.error as ErrorInfo));
      return;
    }
    if (!validate.result(request.method, message.result)) {
      this.pending.set(message.id as number, request); // 随断线一起收口为 lost
      this.protocolError(`invalid result for ${request.method}`);
      return;
    }
    request.onResult?.(message.result);
    request.resolve(message.result);
  }

  private protocolError(message: string): void {
    const transport = this.transport;
    this.lost({ kind: 'protocol', message });
    transport?.close(PROTOCOL_ERROR, message);
  }

  private dispatch(notification: AnyNotification): void {
    switch (notification.method) {
      case 'session.event':
        this.onEvent(notification.params);
        break;
      case 'session.unsubscribed':
        if (notification.params.session_id in this.state.sessions) {
          this.resubscribe(notification.params.session_id, notification.params.reason === 'overflow' ? 'overflow' : 'reopened');
        }
        break;
      case 'session.changed':
        this.setState({ sessionList: applySessionChanged(this.state.sessionList, notification.params) });
        break;
    }
    for (const listener of this.notificationListeners) listener(notification);
  }

  private onEvent(event: SessionEvent): void {
    const buffer = this.buffers.get(event.session_id);
    if (buffer) {
      buffer.push(event);
      return;
    }
    const session = this.state.sessions[event.session_id];
    if (!session || session.sync !== 'live') return;
    if (needsResync(session, event)) {
      this.resubscribe(event.session_id, 'gap');
      return;
    }
    const next = reduceSession(session, { type: 'event', event, at: Date.now() });
    if (next !== session) this.putSession(next);
  }

  // 打开与重新订阅

  private async open(target: OpenTarget, options: OpenOptions, resync: ResyncReason | null): Promise<SessionSnapshot> {
    const history = options.history ?? 200;
    const controller = new AbortController();
    const signal = options.signal ? AbortSignal.any([options.signal, controller.signal]) : controller.signal;
    let sessionId = 'sessionId' in target ? target.sessionId : null;
    if (sessionId !== null) this.replaceOpening(sessionId, { controller, history });
    const onResult = (snapshot: SessionSnapshot) => {
      sessionId = snapshot.session_id;
      this.replaceOpening(sessionId, { controller, history });
      this.buffers.set(sessionId, []);
    };
    try {
      const snapshot =
        'create' in target
          ? await this.send('session.create', target.create, { signal }, { onResult })
          : await this.send('session.subscribe', { session_id: target.sessionId }, { signal }, { onResult });
      const pages = await this.readPages(snapshot, history, signal);
      if (signal.aborted) throw signal.reason;
      let state = initialSessionState(snapshot, { epoch: ++this.epochs, resync, at: Date.now() });
      for (const page of pages) state = reduceSession(state, { type: 'page', page });
      for (const event of this.buffers.get(snapshot.session_id) ?? []) {
        state = reduceSession(state, { type: 'event', event, at: Date.now() });
      }
      this.buffers.delete(snapshot.session_id);
      this.opening.delete(snapshot.session_id);
      this.histories.set(snapshot.session_id, history);
      this.putSession(state);
      return snapshot;
    } catch (error) {
      if (sessionId !== null && this.opening.get(sessionId)?.controller === controller) {
        this.opening.delete(sessionId);
        this.buffers.delete(sessionId);
        if (this.state.connection.status === 'connected' && !(error instanceof RpcError)) {
          this.send('session.unsubscribe', { session_id: sessionId }, {}).catch(() => undefined);
        }
      }
      throw error;
    }
  }

  private async readPages(snapshot: SessionSnapshot, history: number, signal: AbortSignal) {
    const pages: Result<'session.read'>[] = [];
    if (history === 0 || snapshot.seq === 0) return pages;
    let before = snapshot.seq + 1;
    let read = 0;
    while (read < history) {
      const page = await this.send(
        'session.read',
        { session_id: snapshot.session_id, before, limit: Math.min(history - read, PAGE_LIMIT) },
        { signal },
      );
      pages.push(page);
      read += page.records.length;
      if (!page.has_more || page.records.length === 0) break;
      before = page.records[0]!.seq;
    }
    return pages;
  }

  private replaceOpening(sessionId: string, opening: Opening): void {
    const previous = this.opening.get(sessionId);
    if (previous && previous.controller !== opening.controller) {
      previous.controller.abort(new DOMException('superseded', 'AbortError'));
    }
    this.opening.set(sessionId, opening);
  }

  private resubscribe(sessionId: string, reason: ResyncReason): void {
    const session = this.state.sessions[sessionId];
    if (!session) return;
    this.putSession({ ...session, sync: 'stale' });
    const history = this.histories.get(sessionId) ?? 200;
    this.open({ sessionId }, { history }, reason).catch((error: unknown) => {
      const current = this.state.sessions[sessionId];
      if (!current) return;
      if (error instanceof RpcError && error.code !== 'B2011') {
        this.putSession({ ...current, sync: 'gone', error: { code: error.code, message: error.message, data: error.data } });
      }
    });
  }

  // 会话列表

  private async fetchSessions(
    token: number,
    filter: SessionFilter,
    cursor: string | null,
    first: boolean,
    options: RequestOptions,
  ): Promise<void> {
    try {
      const page = await this.send('session.list', { ...filter, cursor, limit: LIST_LIMIT }, options);
      if (token !== this.listToken) return;
      this.setState({ sessionList: applySessionPage(this.state.sessionList, filter, page, first) });
    } catch (error) {
      if (token !== this.listToken) return;
      const info = error instanceof RpcError ? { code: error.code, message: error.message, data: error.data } : null;
      this.setState({ sessionList: { ...this.state.sessionList, loading: false, error: info } });
      throw error;
    }
  }

  // 状态写入与通知

  private putSession(session: SessionState): void {
    this.setState({ sessions: { ...this.state.sessions, [session.sessionId]: session } });
  }

  private setState(patch: Partial<ClientState>): void {
    this.state = { ...this.state, ...patch };
    if (this.notifyScheduled) return;
    this.notifyScheduled = true;
    queueMicrotask(() => {
      this.notifyScheduled = false;
      for (const listener of this.listeners) listener();
    });
  }
}

const TIMEOUT = Symbol('connect timeout');

class LostDuringConnect extends Error {
  constructor(readonly failure: ConnectFailure) {
    super('connection lost during connect');
  }
}
