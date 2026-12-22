import { randomBytes } from 'node:crypto';

import type { CdpWsProxy } from './cdp-proxy.js';
import { DESKTOP_IPC_CHANNELS, type DesktopLogLevel } from './desktop-ipc.js';
import {
  executeHostBridgeBrowserAction,
  executeHostBridgeBrowserSnapshot,
} from './host-bridge-browser-exec.js';
import type { WindowManager } from './window-manager.js';

export const JSONRPC_PARSE_ERROR = -32700;
export const JSONRPC_INVALID_REQUEST = -32600;
export const JSONRPC_METHOD_NOT_FOUND = -32601;
export const JSONRPC_INVALID_PARAMS = -32602;
export const JSONRPC_INTERNAL_ERROR = -32603;

/** Host Bridge 支持的能力标识集合（默认通告 `["webview_browser"]`）。 */
export type HostCapability =
  'webview_browser' | 'design_mode' | 'macos_computer_use';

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

export type WebSocketFactory = (url: string) => WebSocketLike;

export interface HostBridgeClientOptions {
  /** Ello 控制面 `WS /v1/hosts/bridge` 完整地址（如 `ws://127.0.0.1:18421/v1/hosts/bridge`）。 */
  bridgeUrl: string;
  /** 可选静态鉴权票据（按 `?ticket=` 附加，不写日志）。 */
  ticket?: string;
  /**
   * 每次建连/重连前按需签发一次性 `host_bridge` 流票据的回调（推荐用于本机/远端自动重连）。
   * 票据永不写入日志；返回 `null` 或抛错时按退避周期重试。
   */
  ticketProvider?: () => Promise<string | null>;
  /** 当服务端下发 `browser.snapshot` / `browser.action` 的标签尚未在本地物化时，按需回查持久化 URL。 */
  lookupTabUrl?: (browserTabId: string) => Promise<string | null>;
  hostId?: string;
  displayName?: string;
  shellVersion?: string;
  capabilities?: readonly HostCapability[];
  heartbeatIntervalMs?: number;
  reconnectBaseDelayMs?: number;
  maxReconnectDelayMs?: number;
  autoReconnect?: boolean;
  windowManager: WindowManager;
  cdpProxy: CdpWsProxy;
  webSocketFactory?: WebSocketFactory;
  onLog?: (
    level: DesktopLogLevel,
    message: string,
    context?: Record<string, string>,
  ) => void;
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

function defaultWebSocketFactory(url: string): WebSocketLike {
  const GlobalWebSocket = globalThis.WebSocket as unknown as
    (new (endpoint: string) => WebSocketLike) | undefined;
  if (!GlobalWebSocket) {
    throw new Error('Global WebSocket implementation is unavailable');
  }
  return new GlobalWebSocket(url);
}

function decodeWsEventText(data: unknown): string {
  if (typeof data === 'string') return data;
  if (data instanceof Buffer) return data.toString('utf8');
  if (data instanceof Uint8Array) return Buffer.from(data).toString('utf8');
  if (data instanceof ArrayBuffer) {
    return Buffer.from(new Uint8Array(data)).toString('utf8');
  }
  return '';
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
 * 连接到 Ello 控制面 `WS /v1/hosts/bridge` 的双向 JSON-RPC 2.0 桌面宿主桥接客户端。
 * 上行通告 `capabilities: ["webview_browser"]` 与周期心跳，下行响应 `browser.*` RPC。
 */
export class HostBridgeClient {
  readonly hostId: string;
  readonly capabilities: readonly HostCapability[];
  private readonly bridgeUrl: string;
  private readonly ticket?: string;
  private readonly ticketProvider?: () => Promise<string | null>;
  private readonly lookupTabUrl?: (
    browserTabId: string,
  ) => Promise<string | null>;
  private readonly displayName?: string;
  private readonly shellVersion: string;
  private readonly heartbeatIntervalMs: number;
  private readonly reconnectBaseDelayMs: number;
  private readonly maxReconnectDelayMs: number;
  private readonly autoReconnect: boolean;
  private readonly windowManager: WindowManager;
  private readonly cdpProxy: CdpWsProxy;
  private readonly wsFactory: WebSocketFactory;
  private readonly onLog?: (
    level: DesktopLogLevel,
    message: string,
    context?: Record<string, string>,
  ) => void;

  private ws: WebSocketLike | null = null;
  private connecting = false;
  private connected = false;
  private disposed = false;
  private leaseEpoch: number | null = null;
  private rpcSeq = 0;
  private reconnectAttempts = 0;
  private heartbeatTimer: ReturnType<typeof setInterval> | null = null;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private readonly pending = new Map<string, PendingRpc>();

  constructor(options: HostBridgeClientOptions) {
    this.bridgeUrl = options.bridgeUrl;
    this.ticket = options.ticket;
    this.ticketProvider = options.ticketProvider;
    this.lookupTabUrl = options.lookupTabUrl;
    this.hostId =
      options.hostId?.trim() || `host_${randomBytes(6).toString('hex')}`;
    this.displayName = options.displayName?.trim() || undefined;
    this.shellVersion = options.shellVersion ?? '0.1.0';
    this.capabilities = options.capabilities ?? ['webview_browser'];
    this.heartbeatIntervalMs = options.heartbeatIntervalMs ?? 15_000;
    this.reconnectBaseDelayMs = options.reconnectBaseDelayMs ?? 1_000;
    this.maxReconnectDelayMs = options.maxReconnectDelayMs ?? 15_000;
    this.autoReconnect = options.autoReconnect ?? true;
    this.windowManager = options.windowManager;
    this.cdpProxy = options.cdpProxy;
    this.wsFactory = options.webSocketFactory ?? defaultWebSocketFactory;
    this.onLog = options.onLog;
  }

  get isConnected(): boolean {
    return this.connected;
  }

  get endpointUrl(): string {
    return this.bridgeUrl;
  }

  /** 建立到 Ello 控制面 `WS /v1/hosts/bridge` 的连接并注册能力集。 */
  connect(): void {
    if (this.disposed) {
      throw new Error('HostBridgeClient has been disposed');
    }
    if (this.ws || this.connecting) {
      return;
    }

    if (this.ticketProvider) {
      this.connecting = true;
      void this.connectWithTicketProvider();
      return;
    }

    this.openSocket(this.ticket);
  }

  private async connectWithTicketProvider(): Promise<void> {
    try {
      const freshTicket = await this.ticketProvider?.();
      if (this.disposed) return;
      if (!freshTicket) {
        this.connecting = false;
        this.scheduleReconnect();
        return;
      }
      this.connecting = false;
      this.openSocket(freshTicket);
    } catch (err) {
      this.connecting = false;
      if (this.disposed) return;
      this.onLog?.('warn', 'Failed to obtain HostBridge stream ticket', {
        error: err instanceof Error ? err.message : String(err),
      });
      this.scheduleReconnect();
    }
  }

  private openSocket(resolvedTicket: string | undefined): void {
    if (this.disposed || this.ws) return;
    const endpoint = this.buildConnectUrl(resolvedTicket);
    let socket: WebSocketLike;
    try {
      socket = this.wsFactory(endpoint);
    } catch (err) {
      this.onLog?.('warn', 'Failed to open HostBridge WebSocket', {
        error: err instanceof Error ? err.message : String(err),
      });
      this.scheduleReconnect();
      return;
    }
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
      const text = decodeWsEventText(event.data);
      if (text) {
        void this.handleIncomingText(text);
      }
    });

    socket.addEventListener('close', () => {
      if (this.ws !== socket) return;
      this.handleDisconnect();
    });

    socket.addEventListener('error', () => {
      // close 事件会紧随其后完成清理与重连。
    });
  }

  /** 主动断开连接并禁止继续重连，先尝试发送 `host.unregister` 让服务端立即回退无头模式。 */
  dispose(): void {
    if (this.disposed) return;
    if (this.connected && this.ws) {
      this.sendNotification('host.unregister', {
        host_id: this.hostId,
        ...(this.leaseEpoch !== null ? { lease_epoch: this.leaseEpoch } : {}),
        reason: 'desktop_shutdown',
      });
    }
    this.disposed = true;
    this.connecting = false;
    this.stopTimers();
    const socket = this.ws;
    this.ws = null;
    this.connected = false;
    this.leaseEpoch = null;
    this.rejectAllPending(new Error('HostBridgeClient disposed'));
    if (socket) {
      try {
        socket.close(1000, 'Desktop host shutting down');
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

  /** 发送单向 JSON-RPC 2.0 通知帧（如心跳）。 */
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

  private buildConnectUrl(ticket: string | undefined): string {
    const parsed = new URL(this.bridgeUrl);
    if (ticket) {
      parsed.searchParams.set('ticket', ticket);
    }
    return parsed.toString();
  }

  private async registerHost(): Promise<void> {
    try {
      const res = await this.sendRequest('host.register', {
        host_id: this.hostId,
        capabilities: [...this.capabilities],
        platform: process.platform,
        shell_version: this.shellVersion,
        ...(this.displayName ? { display_name: this.displayName } : {}),
        node_kind: 'desktop',
        os: process.platform,
        arch: process.arch,
        transport: 'direct',
      });
      if (
        res &&
        typeof res === 'object' &&
        typeof (res as { lease_epoch?: unknown }).lease_epoch === 'number'
      ) {
        this.leaseEpoch = (res as { lease_epoch: number }).lease_epoch;
      }
      this.onLog?.('info', 'Registered desktop HostBridge session', {
        hostId: this.hostId,
        capabilities: this.capabilities.join(','),
      });
    } catch (err) {
      this.onLog?.('warn', 'HostBridge registration failed', {
        hostId: this.hostId,
        error: err instanceof Error ? err.message : String(err),
      });
      // 注册失败由下一次心跳或重连恢复。
    }
  }

  private startHeartbeat(): void {
    this.stopHeartbeat();
    this.heartbeatTimer = setInterval(() => {
      if (!this.connected || this.disposed) return;
      this.sendNotification('host.heartbeat', {
        host_id: this.hostId,
        ...(this.leaseEpoch !== null ? { lease_epoch: this.leaseEpoch } : {}),
        capabilities: [...this.capabilities],
        active_tab_count: this.windowManager.listTabIds().length,
        at: new Date().toISOString(),
      });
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

  private scheduleReconnect(): void {
    if (this.disposed || !this.autoReconnect || this.reconnectTimer !== null) {
      return;
    }
    const delay = Math.min(
      this.reconnectBaseDelayMs * 2 ** this.reconnectAttempts,
      this.maxReconnectDelayMs,
    );
    this.reconnectAttempts += 1;
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      if (!this.disposed) {
        this.connect();
      }
    }, delay);
  }

  private handleDisconnect(): void {
    this.ws = null;
    this.connected = false;
    this.leaseEpoch = null;
    this.stopHeartbeat();
    this.rejectAllPending(new Error('HostBridge WebSocket disconnected'));
    this.scheduleReconnect();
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
    if (msg.type === 'ping') {
      if (this.ws && this.connected) {
        try {
          this.ws.send(JSON.stringify({ type: 'pong' }));
        } catch {
          // ignore send errors during disconnect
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
      case 'browser.snapshot': {
        const browserTabId = extractRequiredBrowserTabId(params);
        return await executeHostBridgeBrowserSnapshot(
          {
            windowManager: this.windowManager,
            lookupTabUrl: this.lookupTabUrl,
          },
          params,
          browserTabId,
        );
      }

      case 'browser.action': {
        const browserTabId = extractRequiredBrowserTabId(params);
        return await executeHostBridgeBrowserAction(
          {
            windowManager: this.windowManager,
            lookupTabUrl: this.lookupTabUrl,
          },
          params,
          browserTabId,
        );
      }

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
        const readStr = (key: string): string | undefined => {
          const val = params[key];
          return typeof val === 'string' && val.trim() ? val.trim() : undefined;
        };
        const category = readStr('category');
        const reasonLabel = readStr('reason_label');
        const triggerAction = readStr('trigger_action');
        const triggerSelector = readStr('trigger_selector');
        const initiatedByBotId = readStr('initiated_by_bot_id');
        const rawBotName = readStr('initiated_by_bot_name');
        const initiatedByBotName = rawBotName
          ? rawBotName.replace(/^@+/, '')
          : undefined;
        const domain = readStr('domain');
        const filename = readStr('filename');
        const sizeBytes =
          typeof params.size_bytes === 'number' &&
          Number.isFinite(params.size_bytes) &&
          params.size_bytes >= 0
            ? params.size_bytes
            : undefined;
        const payload = {
          browser_tab_id: browserTabId,
          reason,
          origin,
          inbox_item_id:
            typeof params.inbox_item_id === 'string'
              ? params.inbox_item_id
              : null,
          message: typeof params.message === 'string' ? params.message : null,
          ...(category ? { category } : {}),
          ...(reasonLabel ? { reason_label: reasonLabel } : {}),
          ...(triggerAction ? { trigger_action: triggerAction } : {}),
          ...(triggerSelector ? { trigger_selector: triggerSelector } : {}),
          ...(initiatedByBotId
            ? { initiated_by_bot_id: initiatedByBotId }
            : {}),
          ...(initiatedByBotName
            ? { initiated_by_bot_name: initiatedByBotName }
            : {}),
          ...(domain ? { domain } : {}),
          ...(filename ? { filename } : {}),
          ...(sizeBytes !== undefined ? { size_bytes: sizeBytes } : {}),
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
    try {
      socket.send(JSON.stringify({ jsonrpc: '2.0', id, result }));
    } catch {
      // socket may close concurrently while async RPC completes
    }
  }

  private sendErrorResponse(
    id: string | number | null,
    code: number,
    message: string,
  ): void {
    const socket = this.ws;
    if (!socket || !this.connected) return;
    try {
      socket.send(
        JSON.stringify({ jsonrpc: '2.0', id, error: { code, message } }),
      );
    } catch {
      // socket may close concurrently while async RPC rejects
    }
  }
}
