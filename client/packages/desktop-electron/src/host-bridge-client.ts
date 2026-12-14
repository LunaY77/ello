import { randomBytes } from 'node:crypto';

import type { CdpWsProxy } from './cdp-proxy.js';
import { DESKTOP_IPC_CHANNELS } from './desktop-ipc.js';
import type { WindowManager } from './window-manager.js';

export const JSONRPC_PARSE_ERROR = -32700;
export const JSONRPC_INVALID_REQUEST = -32600;
export const JSONRPC_METHOD_NOT_FOUND = -32601;
export const JSONRPC_INVALID_PARAMS = -32602;
export const JSONRPC_INTERNAL_ERROR = -32603;

/** 服务端吊销或拒绝设备凭据的规范 WebSocket 关闭码（收到后必须立即停止退避重连）。 */
export const WS_CLOSE_UNAUTHORIZED = 4401;

/** Host Bridge 支持的能力标识集合（与后端 `HostCapability` 严格对齐）。 */
export type HostCapability =
  | 'webview_browser'
  | 'design_mode'
  | 'macos_computer_use'
  | 'linux_shell'
  | 'docker_ops'
  | 'local_git'
  | 'local_fs'
  | 'windows_computer_use';

/** 执行宿主节点类型（Electron 桌面端固定默认上报 `desktop`）。 */
export type HostNodeKind = 'desktop' | 'headless_node';

/** 兼容 Node 24 原生 `WebSocket` 与测试替身的最小传输接口。 */
export interface WebSocketLike {
  readonly readyState: number;
  send(data: string): void;
  close(code?: number, reason?: string): void;
  addEventListener(type: 'open', listener: () => void): void;
  addEventListener(
    type: 'message',
    listener: (event: { data: unknown }) => void,
  ): void;
  addEventListener(
    type: 'close',
    listener: (event: { code?: number; reason?: string }) => void,
  ): void;
  addEventListener(type: 'error', listener: (event: unknown) => void): void;
}

/** 构造 WebSocket 连接时的可选握手初始化参数（用于传递 `Authorization: Bearer <device_token>`）。 */
export interface WebSocketConnectInit {
  headers?: Record<string, string>;
}

export type WebSocketFactory = (
  url: string,
  init?: WebSocketConnectInit,
) => WebSocketLike;

export interface HostBridgeClientOptions {
  /** Python 后端 `WS /v1/hosts/bridge` 完整地址（如 `ws://127.0.0.1:8765/v1/hosts/bridge`）。 */
  bridgeUrl: string;
  /** 可选一次性流短票据（按 `?ticket=` 附加，不写日志）。 */
  ticket?: string;
  /** 可选设备级 Token（`ello_dev_...`，经 `Authorization: Bearer` 请求头传递，绝不拼入 URL 或写日志）。 */
  deviceToken?: string;
  hostId?: string;
  displayName?: string;
  nodeKind?: HostNodeKind;
  os?: string;
  arch?: string;
  shellVersion?: string;
  capabilities?: readonly HostCapability[];
  heartbeatIntervalMs?: number;
  reconnectBaseDelayMs?: number;
  maxReconnectDelayMs?: number;
  autoReconnect?: boolean;
  onRevoked?: (reason?: string) => void;
  windowManager: WindowManager;
  cdpProxy: CdpWsProxy;
  webSocketFactory?: WebSocketFactory;
}

interface PendingRpc {
  resolve: (value: unknown) => void;
  reject: (err: Error) => void;
  timer: ReturnType<typeof setTimeout>;
}

const VALID_HANDOFF_REASONS = new Set([
  'passkey',
  'captcha',
  'login',
  'payment',
  'permission',
  'other',
]);

function defaultWebSocketFactory(
  url: string,
  init?: WebSocketConnectInit,
): WebSocketLike {
  const GlobalWebSocket = globalThis.WebSocket as unknown as
    | (new (endpoint: string, options?: WebSocketConnectInit) => WebSocketLike)
    | undefined;
  if (!GlobalWebSocket) {
    throw new Error('Global WebSocket implementation is unavailable');
  }
  if (init?.headers && Object.keys(init.headers).length > 0) {
    return new GlobalWebSocket(url, { headers: init.headers });
  }
  return new GlobalWebSocket(url);
}

/** 校验并提取统一的 `browser_tab_id`，严禁接受已废弃的 `browser_page_id`（A2 裁决）。 */
export function extractRequiredBrowserTabId(
  params: Record<string, unknown>,
): string {
  if ('browser_page_id' in params) {
    throw new JsonRpcMethodError(
      JSONRPC_INVALID_PARAMS,
      'Use "browser_tab_id" instead of forbidden "browser_page_id" (decision A2)',
    );
  }
  const tabId = params.browser_tab_id;
  if (typeof tabId !== 'string' || !tabId.trim()) {
    throw new JsonRpcMethodError(
      JSONRPC_INVALID_PARAMS,
      'Parameter "browser_tab_id" must be a non-empty string',
    );
  }
  return tabId.trim();
}

/** 结构化 JSON-RPC 2.0 业务错误。 */
export class JsonRpcMethodError extends Error {
  readonly code: number;

  constructor(code: number, message: string) {
    super(message);
    this.code = code;
  }
}

/**
 * 连接到 Python 后端 `WS /v1/hosts/bridge` 的双向 JSON-RPC 2.0 桌面宿主桥接客户端。
 * 支持设备级 `device_token`（`Bearer` 鉴权）、`lease_epoch` 租约追踪、`4401` 吊销立即停连，
 * 上行通告 `node_kind`/`os`/`arch`/能力清单与周期心跳，下行响应 `browser.*` RPC。
 */
export class HostBridgeClient {
  readonly hostId: string;
  readonly capabilities: readonly HostCapability[];
  readonly nodeKind: HostNodeKind;
  readonly os: string;
  readonly arch: string;
  private readonly bridgeUrl: string;
  private readonly ticket?: string;
  private readonly deviceToken?: string;
  private readonly displayName?: string;
  private readonly shellVersion: string;
  private readonly heartbeatIntervalMs: number;
  private readonly reconnectBaseDelayMs: number;
  private readonly maxReconnectDelayMs: number;
  private readonly autoReconnect: boolean;
  private readonly onRevoked?: (reason?: string) => void;
  private readonly windowManager: WindowManager;
  private readonly cdpProxy: CdpWsProxy;
  private readonly wsFactory: WebSocketFactory;

  private ws: WebSocketLike | null = null;
  private connected = false;
  private disposed = false;
  private revoked = false;
  private leaseEpoch: number | null = null;
  private rpcSeq = 0;
  private reconnectAttempts = 0;
  private heartbeatTimer: ReturnType<typeof setInterval> | null = null;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private readonly pending = new Map<string, PendingRpc>();

  constructor(options: HostBridgeClientOptions) {
    this.bridgeUrl = options.bridgeUrl;
    this.ticket = options.ticket?.trim() || undefined;
    this.deviceToken = options.deviceToken?.trim() || undefined;
    this.hostId =
      options.hostId?.trim() || `host_${randomBytes(6).toString('hex')}`;
    this.displayName = options.displayName?.trim() || undefined;
    this.nodeKind = options.nodeKind ?? 'desktop';
    this.os = options.os?.trim() || process.platform;
    this.arch = options.arch?.trim() || process.arch;
    this.shellVersion = options.shellVersion ?? '0.1.0';
    this.capabilities = options.capabilities ?? ['webview_browser'];
    this.heartbeatIntervalMs = options.heartbeatIntervalMs ?? 15_000;
    this.reconnectBaseDelayMs = options.reconnectBaseDelayMs ?? 1_000;
    this.maxReconnectDelayMs = options.maxReconnectDelayMs ?? 15_000;
    this.autoReconnect = options.autoReconnect ?? true;
    this.onRevoked = options.onRevoked;
    this.windowManager = options.windowManager;
    this.cdpProxy = options.cdpProxy;
    this.wsFactory = options.webSocketFactory ?? defaultWebSocketFactory;
  }

  get isConnected(): boolean {
    return this.connected;
  }

  /** 是否已因服务端 `4401` 吊销而永久停止重连。 */
  get isRevoked(): boolean {
    return this.revoked;
  }

  /** 最近一次 `host.register` 由主脑签发的单调递增租约代际（断开后重置为 null）。 */
  get currentLeaseEpoch(): number | null {
    return this.leaseEpoch;
  }

  /** 建立到 Python `WS /v1/hosts/bridge` 的连接并注册能力集与多节点元数据。 */
  connect(): void {
    if (this.disposed) {
      throw new Error('HostBridgeClient has been disposed');
    }
    if (this.revoked) {
      return;
    }
    if (this.ws) {
      return;
    }

    const endpoint = this.buildConnectUrl();
    const init = this.buildConnectInit();
    const socket = init
      ? this.wsFactory(endpoint, init)
      : this.wsFactory(endpoint);
    this.ws = socket;

    socket.addEventListener('open', () => {
      if (this.ws !== socket || this.disposed) return;
      this.connected = true;
      this.reconnectAttempts = 0;
      void this.registerHost();
      this.startHeartbeat();
    });

    socket.addEventListener('message', (event) => {
      if (this.ws !== socket || this.disposed) return;
      const text =
        typeof event.data === 'string'
          ? event.data
          : event.data instanceof Buffer
            ? event.data.toString('utf8')
            : '';
      if (text) {
        void this.handleIncomingText(text);
      }
    });

    socket.addEventListener('close', (event) => {
      if (this.ws !== socket) return;
      this.handleDisconnect(event.code, event.reason);
    });

    socket.addEventListener('error', () => {
      // close 事件会紧随其后完成清理与重连。
    });
  }

  /** 主动断开连接并禁止继续重连，先尽力发送带 `lease_epoch` 的 `host.unregister`，再清理全部定时器与挂起 RPC。 */
  dispose(): void {
    const wasConnected = this.connected;
    const activeSocket = this.ws;
    const activeEpoch = this.leaseEpoch;

    if (wasConnected && activeSocket) {
      const unregisterParams: Record<string, unknown> = {
        host_id: this.hostId,
        reason: 'Desktop host shutting down',
      };
      if (activeEpoch !== null) {
        unregisterParams.lease_epoch = activeEpoch;
      }
      this.sendNotification('host.unregister', unregisterParams);
    }

    this.disposed = true;
    this.stopTimers();
    this.ws = null;
    this.connected = false;
    this.leaseEpoch = null;
    this.rejectAllPending(new Error('HostBridgeClient disposed'));
    if (activeSocket) {
      try {
        activeSocket.close(1000, 'Desktop host shutting down');
      } catch {
        // ignore close errors on already-closed socket
      }
    }
  }

  /** 向后端发送 JSON-RPC 2.0 请求并等待回执。 */
  sendRequest(
    method: string,
    params?: Record<string, unknown>,
    timeoutMs = 10_000,
  ): Promise<unknown> {
    const socket = this.ws;
    if (!socket || !this.connected) {
      return Promise.reject(new Error('HostBridgeClient is not connected'));
    }
    this.rpcSeq += 1;
    const id = `${this.hostId}:${this.rpcSeq}`;
    const payload: Record<string, unknown> = {
      jsonrpc: '2.0',
      id,
      method,
    };
    if (params !== undefined) {
      payload.params = params;
    }

    return new Promise<unknown>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new Error(`JSON-RPC request "${method}" timed out`));
      }, timeoutMs);

      this.pending.set(id, { resolve, reject, timer });
      try {
        socket.send(JSON.stringify(payload));
      } catch (err) {
        clearTimeout(timer);
        this.pending.delete(id);
        reject(err instanceof Error ? err : new Error(String(err)));
      }
    });
  }

  /** 发送单向 JSON-RPC 2.0 通知帧（如心跳与注销）。 */
  sendNotification(method: string, params?: Record<string, unknown>): void {
    const socket = this.ws;
    if (!socket || !this.connected) return;
    const payload: Record<string, unknown> = {
      jsonrpc: '2.0',
      method,
    };
    if (params !== undefined) {
      payload.params = params;
    }
    try {
      socket.send(JSON.stringify(payload));
    } catch {
      // 写失败将由 close 事件处理重连。
    }
  }

  private buildConnectUrl(): string {
    const parsed = new URL(this.bridgeUrl);
    if (this.ticket) {
      parsed.searchParams.set('ticket', this.ticket);
    }
    return parsed.toString();
  }

  private buildConnectInit(): WebSocketConnectInit | undefined {
    if (!this.deviceToken) {
      return undefined;
    }
    return {
      headers: {
        Authorization: `Bearer ${this.deviceToken}`,
      },
    };
  }

  private async registerHost(): Promise<void> {
    const params: Record<string, unknown> = {
      host_id: this.hostId,
      capabilities: [...this.capabilities],
      node_kind: this.nodeKind,
      os: this.os,
      arch: this.arch,
      platform: this.os,
      shell_version: this.shellVersion,
      transport: 'direct',
    };
    if (this.displayName) {
      params.display_name = this.displayName;
    }
    try {
      const result = await this.sendRequest('host.register', params);
      if (result && typeof result === 'object' && !Array.isArray(result)) {
        const epoch = (result as Record<string, unknown>).lease_epoch;
        if (
          typeof epoch === 'number' &&
          Number.isInteger(epoch) &&
          epoch >= 1
        ) {
          this.leaseEpoch = epoch;
        }
      }
    } catch {
      // 注册失败由下一次心跳或重连恢复。
    }
  }

  private startHeartbeat(): void {
    this.stopHeartbeat();
    this.heartbeatTimer = setInterval(() => {
      if (!this.connected || this.disposed) return;
      const params: Record<string, unknown> = {
        host_id: this.hostId,
        capabilities: [...this.capabilities],
        active_tab_count: this.windowManager.listTabIds().length,
        at: new Date().toISOString(),
      };
      if (this.leaseEpoch !== null) {
        params.lease_epoch = this.leaseEpoch;
      }
      this.sendNotification('host.heartbeat', params);
    }, this.heartbeatIntervalMs);
  }

  private stopHeartbeat(): void {
    if (this.heartbeatTimer !== null) {
      clearInterval(this.heartbeatTimer);
      this.heartbeatTimer = null;
    }
  }

  private stopTimers(): void {
    this.stopHeartbeat();
    if (this.reconnectTimer !== null) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
  }

  private handleDisconnect(code?: number, reason?: string): void {
    this.ws = null;
    this.connected = false;
    this.leaseEpoch = null;
    this.stopHeartbeat();
    this.rejectAllPending(new Error('HostBridge WebSocket disconnected'));

    // 收到 4401（设备被吊销或凭据失效）：立即停止退避重连，防止死循环重试
    if (code === WS_CLOSE_UNAUTHORIZED) {
      this.revoked = true;
      this.stopTimers();
      this.onRevoked?.(reason);
      return;
    }

    if (!this.disposed && this.autoReconnect) {
      const delay = Math.min(
        this.reconnectBaseDelayMs * 2 ** this.reconnectAttempts,
        this.maxReconnectDelayMs,
      );
      this.reconnectAttempts += 1;
      this.reconnectTimer = setTimeout(() => {
        this.reconnectTimer = null;
        if (!this.disposed && !this.revoked) {
          this.connect();
        }
      }, delay);
    }
  }

  private rejectAllPending(err: Error): void {
    for (const [id, entry] of this.pending.entries()) {
      clearTimeout(entry.timer);
      entry.reject(err);
      this.pending.delete(id);
    }
  }

  private async handleIncomingText(rawText: string): Promise<void> {
    let parsed: unknown;
    try {
      parsed = JSON.parse(rawText);
    } catch {
      this.sendErrorResponse(null, JSONRPC_PARSE_ERROR, 'Parse error');
      return;
    }

    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      this.sendErrorResponse(null, JSONRPC_INVALID_REQUEST, 'Invalid request');
      return;
    }

    const msg = parsed as Record<string, unknown>;

    // 响应服务端应用层 ping/pong 心跳帧
    if (msg.type === 'ping') {
      const socket = this.ws;
      if (socket && this.connected) {
        try {
          socket.send(JSON.stringify({ type: 'pong' }));
        } catch {
          // 写失败将由 close 事件处理。
        }
      }
      return;
    }
    if (msg.type === 'pong') {
      return;
    }

    const hasMethod = typeof msg.method === 'string';
    const hasId = typeof msg.id === 'string' || typeof msg.id === 'number';

    // 回执帧：匹配本端发起的 RPC。
    if (!hasMethod && hasId) {
      const key = String(msg.id);
      const pending = this.pending.get(key);
      if (!pending) return;
      clearTimeout(pending.timer);
      this.pending.delete(key);
      if (msg.error && typeof msg.error === 'object') {
        const errObj = msg.error as Record<string, unknown>;
        const code =
          typeof errObj.code === 'number'
            ? errObj.code
            : JSONRPC_INTERNAL_ERROR;
        const message =
          typeof errObj.message === 'string'
            ? errObj.message
            : 'Remote JSON-RPC error';
        pending.reject(new JsonRpcMethodError(code, message));
      } else {
        pending.resolve(msg.result);
      }
      return;
    }

    if (!hasMethod) {
      this.sendErrorResponse(
        hasId ? (msg.id as string | number) : null,
        JSONRPC_INVALID_REQUEST,
        'Missing method',
      );
      return;
    }

    const method = msg.method as string;
    const rawParams = msg.params;
    const params: Record<string, unknown> =
      rawParams && typeof rawParams === 'object' && !Array.isArray(rawParams)
        ? (rawParams as Record<string, unknown>)
        : {};

    try {
      const result = await this.dispatchMethod(method, params);
      if (hasId) {
        this.sendSuccessResponse(msg.id as string | number, result);
      }
    } catch (err) {
      if (hasId) {
        if (err instanceof JsonRpcMethodError) {
          this.sendErrorResponse(
            msg.id as string | number,
            err.code,
            err.message,
          );
        } else {
          this.sendErrorResponse(
            msg.id as string | number,
            JSONRPC_INTERNAL_ERROR,
            err instanceof Error ? err.message : String(err),
          );
        }
      }
    }
  }

  private async dispatchMethod(
    method: string,
    params: Record<string, unknown>,
  ): Promise<unknown> {
    if ('browser_page_id' in params) {
      throw new JsonRpcMethodError(
        JSONRPC_INVALID_PARAMS,
        'Use "browser_tab_id" instead of forbidden "browser_page_id" (decision A2)',
      );
    }

    switch (method) {
      case 'browser.tabs.list':
        return { tabs: this.windowManager.listTabs() };

      case 'browser.tabs.create': {
        const browserTabId =
          typeof params.browser_tab_id === 'string'
            ? params.browser_tab_id
            : undefined;
        const profileId =
          typeof params.profile_id === 'string' ? params.profile_id : undefined;
        const url = typeof params.url === 'string' ? params.url : undefined;
        const tab = await this.windowManager.createTab({
          browserTabId,
          profileId,
          url,
        });
        this.windowManager.sendToRenderer(
          DESKTOP_IPC_CHANNELS.eventTabUpdated,
          tab,
        );
        return tab;
      }

      case 'browser.tabs.navigate': {
        const browserTabId = extractRequiredBrowserTabId(params);
        if (typeof params.url !== 'string' || !params.url.trim()) {
          throw new JsonRpcMethodError(
            JSONRPC_INVALID_PARAMS,
            'Parameter "url" must be a non-empty string',
          );
        }
        const tab = await this.windowManager.navigate(browserTabId, params.url);
        this.windowManager.sendToRenderer(
          DESKTOP_IPC_CHANNELS.eventTabUpdated,
          tab,
        );
        return tab;
      }

      case 'browser.tabs.close': {
        const browserTabId = extractRequiredBrowserTabId(params);
        this.cdpProxy.disconnectTab(browserTabId);
        const closed = this.windowManager.destroyTab(browserTabId);
        return { browser_tab_id: browserTabId, closed };
      }

      case 'browser.tabs.cdp_endpoint': {
        const browserTabId = extractRequiredBrowserTabId(params);
        if (!this.windowManager.getLease(browserTabId)) {
          throw new JsonRpcMethodError(
            JSONRPC_INVALID_PARAMS,
            `Unknown browser_tab_id: "${browserTabId}"`,
          );
        }
        return {
          browser_tab_id: browserTabId,
          cdp_ws_url: this.cdpProxy.getCdpUrl(browserTabId),
        };
      }

      case 'browser.tabs.set_profile': {
        const browserTabId = extractRequiredBrowserTabId(params);
        if (
          typeof params.profile_id !== 'string' ||
          !params.profile_id.trim()
        ) {
          throw new JsonRpcMethodError(
            JSONRPC_INVALID_PARAMS,
            'Parameter "profile_id" must be a non-empty string',
          );
        }
        const tab = await this.windowManager.switchProfile(
          browserTabId,
          params.profile_id,
        );
        this.windowManager.sendToRenderer(
          DESKTOP_IPC_CHANNELS.eventTabUpdated,
          tab,
        );
        return tab;
      }

      case 'browser.tabs.toggle_devtools': {
        const browserTabId = extractRequiredBrowserTabId(params);
        const open = typeof params.open === 'boolean' ? params.open : undefined;
        const tab = this.windowManager.toggleDevTools(browserTabId, open);
        this.windowManager.sendToRenderer(
          DESKTOP_IPC_CHANNELS.eventTabUpdated,
          tab,
        );
        return tab;
      }

      case 'browser.agent_cursor': {
        const browserTabId = extractRequiredBrowserTabId(params);
        const x = typeof params.x === 'number' ? params.x : 0;
        const y = typeof params.y === 'number' ? params.y : 0;
        const action =
          typeof params.action === 'string' && params.action.trim()
            ? params.action.trim()
            : 'move';
        const label = typeof params.label === 'string' ? params.label : null;
        const payload = {
          browser_tab_id: browserTabId,
          x,
          y,
          action,
          label,
        };
        this.windowManager.sendToRenderer(
          DESKTOP_IPC_CHANNELS.eventAgentCursor,
          payload,
        );
        return { ok: true, browser_tab_id: browserTabId };
      }

      case 'browser.handoff_required': {
        const browserTabId = extractRequiredBrowserTabId(params);
        const reason =
          typeof params.reason === 'string' &&
          VALID_HANDOFF_REASONS.has(params.reason)
            ? params.reason
            : 'other';
        const origin =
          typeof params.origin === 'string' && params.origin.trim()
            ? params.origin.trim()
            : 'unknown';
        const payload = {
          browser_tab_id: browserTabId,
          reason,
          origin,
          inbox_item_id:
            typeof params.inbox_item_id === 'string'
              ? params.inbox_item_id
              : null,
          message: typeof params.message === 'string' ? params.message : null,
        };
        this.windowManager.sendToRenderer(
          DESKTOP_IPC_CHANNELS.eventHandoffRequired,
          payload,
        );
        return { ok: true, browser_tab_id: browserTabId };
      }

      default:
        throw new JsonRpcMethodError(
          JSONRPC_METHOD_NOT_FOUND,
          `Unknown RPC method: "${method}"`,
        );
    }
  }

  private sendSuccessResponse(id: string | number, result: unknown): void {
    const socket = this.ws;
    if (!socket || !this.connected) return;
    socket.send(JSON.stringify({ jsonrpc: '2.0', id, result }));
  }

  private sendErrorResponse(
    id: string | number | null,
    code: number,
    message: string,
  ): void {
    const socket = this.ws;
    if (!socket || !this.connected) return;
    socket.send(
      JSON.stringify({ jsonrpc: '2.0', id, error: { code, message } }),
    );
  }
}
