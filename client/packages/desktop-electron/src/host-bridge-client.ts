import { randomBytes } from 'node:crypto';

import type { CdpWsProxy } from './cdp-proxy.js';
import {
  ComputerSafetyError,
  type ComputerDriverAdapter,
} from './computer-driver.js';
import { DESKTOP_IPC_CHANNELS } from './desktop-ipc.js';
import type { WindowManager } from './window-manager.js';

export const JSONRPC_PARSE_ERROR = -32700;
export const JSONRPC_INVALID_REQUEST = -32600;
export const JSONRPC_METHOD_NOT_FOUND = -32601;
export const JSONRPC_INVALID_PARAMS = -32602;
export const JSONRPC_INTERNAL_ERROR = -32603;
export const JSONRPC_SAFETY_BLOCKED = -32030;

/** Host Bridge 支持的能力标识集合（M1 默认通告 `["webview_browser"]`）。 */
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
  /** Python 后端 `WS /v1/hosts/bridge` 完整地址（如 `ws://127.0.0.1:8765/v1/hosts/bridge`）。 */
  bridgeUrl: string;
  /** 可选鉴权票据（按 `?ticket=` 附加，不写日志）。 */
  ticket?: string;
  hostId?: string;
  shellVersion?: string;
  capabilities?: readonly HostCapability[];
  heartbeatIntervalMs?: number;
  reconnectBaseDelayMs?: number;
  maxReconnectDelayMs?: number;
  autoReconnect?: boolean;
  windowManager: WindowManager;
  cdpProxy: CdpWsProxy;
  computerDriver?: ComputerDriverAdapter;
  webSocketFactory?: WebSocketFactory;
}

interface PendingRpc {
  resolve: (value: unknown) => void;
  reject: (err: Error) => void;
  timer: ReturnType<typeof setTimeout>;
}

const DESKTOP_INPUT_SENSITIVE_ACTIONS = new Set([
  'click',
  'fill',
  'type',
  'select',
  'press',
]);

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
 * 上行通告 `capabilities: ["webview_browser"]` 与周期心跳，下行响应 `browser.*` RPC。
 */
export class HostBridgeClient {
  readonly hostId: string;
  readonly capabilities: readonly HostCapability[];
  private readonly bridgeUrl: string;
  private readonly ticket?: string;
  private readonly shellVersion: string;
  private readonly heartbeatIntervalMs: number;
  private readonly reconnectBaseDelayMs: number;
  private readonly maxReconnectDelayMs: number;
  private readonly autoReconnect: boolean;
  private readonly windowManager: WindowManager;
  private readonly cdpProxy: CdpWsProxy;
  private readonly computerDriver?: ComputerDriverAdapter;
  private readonly wsFactory: WebSocketFactory;

  private ws: WebSocketLike | null = null;
  private connected = false;
  private disposed = false;
  private rpcSeq = 0;
  private reconnectAttempts = 0;
  private heartbeatTimer: ReturnType<typeof setInterval> | null = null;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private readonly pending = new Map<string, PendingRpc>();

  constructor(options: HostBridgeClientOptions) {
    this.bridgeUrl = options.bridgeUrl;
    this.ticket = options.ticket;
    this.hostId =
      options.hostId?.trim() || `host_${randomBytes(6).toString('hex')}`;
    this.shellVersion = options.shellVersion ?? '0.1.0';
    this.computerDriver = options.computerDriver;
    this.capabilities =
      options.capabilities ??
      (options.computerDriver
        ? ['webview_browser', 'macos_computer_use']
        : ['webview_browser']);
    this.heartbeatIntervalMs = options.heartbeatIntervalMs ?? 15_000;
    this.reconnectBaseDelayMs = options.reconnectBaseDelayMs ?? 1_000;
    this.maxReconnectDelayMs = options.maxReconnectDelayMs ?? 15_000;
    this.autoReconnect = options.autoReconnect ?? true;
    this.windowManager = options.windowManager;
    this.cdpProxy = options.cdpProxy;
    this.wsFactory = options.webSocketFactory ?? defaultWebSocketFactory;
  }

  get isConnected(): boolean {
    return this.connected;
  }

  /** 建立到 Python `WS /v1/hosts/bridge` 的连接并注册能力集。 */
  connect(): void {
    if (this.disposed) {
      throw new Error('HostBridgeClient has been disposed');
    }
    if (this.ws) {
      return;
    }

    const endpoint = this.buildConnectUrl();
    const socket = this.wsFactory(endpoint);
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

    socket.addEventListener('close', () => {
      if (this.ws !== socket) return;
      this.handleDisconnect();
    });

    socket.addEventListener('error', () => {
      // close 事件会紧随其后完成清理与重连。
    });
  }

  /** 主动断开连接并禁止继续重连，清理全部定时器与挂起 RPC。 */
  dispose(): void {
    this.disposed = true;
    this.stopTimers();
    const socket = this.ws;
    this.ws = null;
    this.connected = false;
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

  private buildConnectUrl(): string {
    const parsed = new URL(this.bridgeUrl);
    if (this.ticket) {
      parsed.searchParams.set('ticket', this.ticket);
    }
    return parsed.toString();
  }

  private async registerHost(): Promise<void> {
    try {
      await this.sendRequest('host.register', {
        host_id: this.hostId,
        capabilities: [...this.capabilities],
        platform: process.platform,
        lease: { platform: process.platform },
        shell_version: this.shellVersion,
      });
    } catch {
      // 注册失败由下一次心跳或重连恢复。
    }
  }

  private startHeartbeat(): void {
    this.stopHeartbeat();
    this.heartbeatTimer = setInterval(() => {
      if (!this.connected || this.disposed) return;
      this.sendNotification('host.heartbeat', {
        host_id: this.hostId,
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

  private handleDisconnect(): void {
    this.ws = null;
    this.connected = false;
    this.stopHeartbeat();
    this.rejectAllPending(new Error('HostBridge WebSocket disconnected'));
    if (!this.disposed && this.autoReconnect) {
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

    // 响应后端 WebSocketManager 应用层心跳帧（{"type":"ping"} -> {"type":"pong"}），防止 30s pong 超时断连。
    if (msg.type === 'ping') {
      if (this.ws && this.connected) {
        try {
          this.ws.send(
            JSON.stringify(
              msg.ts !== undefined
                ? { type: 'pong', ts: msg.ts }
                : { type: 'pong' },
            ),
          );
        } catch {
          // ignore send errors on closing socket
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
        } else if (err instanceof ComputerSafetyError) {
          this.sendErrorResponse(
            msg.id as string | number,
            JSONRPC_SAFETY_BLOCKED,
            `${err.code}: ${err.message}`,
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
        // 签发按 browser_tab_id 严格隔离的单标签作用域令牌，杜绝跨会话越权
        return {
          browser_tab_id: browserTabId,
          cdp_ws_url: this.cdpProxy.getScopedCdpUrl(browserTabId),
          token_scope: 'single_tab',
        };
      }

      case 'browser.action': {
        const browserTabId = extractRequiredBrowserTabId(params);
        return this.executeBrowserAction(browserTabId, params);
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

      case 'browser.tabs.input_state': {
        const browserTabId = extractRequiredBrowserTabId(params);
        const busyState =
          this.windowManager.getUserTypingBusyState(browserTabId);
        return {
          browser_tab_id: browserTabId,
          busy: busyState.busy,
          reason: busyState.reason,
          composing: busyState.composing,
          retry_after_ms: busyState.retryAfterMs,
        };
      }

      case 'computer.status': {
        if (!this.computerDriver) {
          throw new JsonRpcMethodError(
            JSONRPC_METHOD_NOT_FOUND,
            'Computer Use driver is not enabled on this desktop host',
          );
        }
        return await this.computerDriver.getStatus();
      }

      case 'computer.apps': {
        if (!this.computerDriver) {
          throw new JsonRpcMethodError(
            JSONRPC_METHOD_NOT_FOUND,
            'Computer Use driver is not enabled on this desktop host',
          );
        }
        return await this.computerDriver.listApps(params);
      }

      case 'computer.snapshot': {
        if (!this.computerDriver) {
          throw new JsonRpcMethodError(
            JSONRPC_METHOD_NOT_FOUND,
            'Computer Use driver is not enabled on this desktop host',
          );
        }
        return await this.computerDriver.captureSnapshot(params);
      }

      case 'computer.screenshot': {
        if (!this.computerDriver) {
          throw new JsonRpcMethodError(
            JSONRPC_METHOD_NOT_FOUND,
            'Computer Use driver is not enabled on this desktop host',
          );
        }
        return await this.computerDriver.captureScreenshot(params);
      }

      case 'computer.action': {
        if (!this.computerDriver) {
          throw new JsonRpcMethodError(
            JSONRPC_METHOD_NOT_FOUND,
            'Computer Use driver is not enabled on this desktop host',
          );
        }
        return await this.computerDriver.executeAction(params);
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

  /**
   * 在桌面宿主 `WebContentsView` 上执行后端 `BrowserActionExecutor` 下发的 `browser.action` RPC。
   * 写动作前执行 Electron 侧 `AgentInputFocusGuard` 纵深校验，避免打断用户输入与中文 IME 组词。
   */
  private async executeBrowserAction(
    browserTabId: string,
    params: Record<string, unknown>,
  ): Promise<Record<string, unknown>> {
    const action =
      typeof params.action === 'string'
        ? params.action.trim().toLowerCase()
        : '';
    if (!action) {
      throw new JsonRpcMethodError(
        JSONRPC_INVALID_PARAMS,
        'Parameter "action" must be a non-empty string',
      );
    }

    if (DESKTOP_INPUT_SENSITIVE_ACTIONS.has(action)) {
      const busy = this.windowManager.getUserTypingBusyState(browserTabId);
      if (busy.busy) {
        return {
          ok: false,
          error_code: 'USER_TYPING_BUSY',
          error_message: `USER_TYPING_BUSY: User is currently typing or composing IME input (${busy.reason ?? 'user_typing'}).`,
          signals: {
            user_typing_busy: true,
            reason: busy.reason ?? 'user_typing',
            retry_after_ms: busy.retryAfterMs,
          },
        };
      }
    }

    if (action === 'goto') {
      if (typeof params.url !== 'string' || !params.url.trim()) {
        throw new JsonRpcMethodError(
          JSONRPC_INVALID_PARAMS,
          'Parameter "url" is required for goto action',
        );
      }
      const tab = await this.windowManager.navigate(browserTabId, params.url);
      this.windowManager.sendToRenderer(
        DESKTOP_IPC_CHANNELS.eventTabUpdated,
        tab,
      );
      let pageText = '';
      try {
        const raw = await this.windowManager.executeTabJavaScript(
          browserTabId,
          'String((document.body && document.body.innerText) || "").slice(0, 2000)',
        );
        if (typeof raw === 'string') {
          pageText = raw;
        }
      } catch {
        // page text read is best-effort
      }
      return {
        ok: true,
        url: tab.url,
        title: tab.title,
        navigated: true,
        output: pageText || tab.title || tab.url,
      };
    }

    const meta = this.windowManager.getTabMetadata(browserTabId);
    if (!meta) {
      throw new JsonRpcMethodError(
        JSONRPC_INVALID_PARAMS,
        `Unknown browser_tab_id: "${browserTabId}"`,
      );
    }

    if (action === 'screenshot') {
      const shot =
        await this.windowManager.captureTabScreenshotResult(browserTabId);
      return {
        ok: true,
        url: shot.url || meta.url,
        title: shot.title || meta.title,
        navigated: false,
        output: shot.dataUrl,
      };
    }

    if (action === 'read' || action === 'snapshot') {
      const selector =
        typeof params.selector === 'string' ? params.selector.trim() : '';
      let summary = '';
      try {
        const snapshotScript = `(() => {
          const rootSel = ${JSON.stringify(selector)};
          const root = rootSel ? document.querySelector(rootSel) : document.body;
          const title = document.title || '';
          const url = location.href || '';
          if (!root) {
            return (title ? title + '\\n' : '') + 'URL: ' + url + '\\n(selector not found: ' + rootSel + ')';
          }
          const lines = [];
          if (title) lines.push('Title: ' + title);
          if (url) lines.push('URL: ' + url);
          const interactive = root.querySelectorAll('a,button,input,textarea,select,[role="button"],[role="link"],[role="textbox"]');
          let idx = 0;
          for (const el of interactive) {
            if (idx >= 40) break;
            const tag = (el.tagName || '').toLowerCase();
            const type = (el.getAttribute && el.getAttribute('type') || '').toLowerCase();
            const isPwd = tag === 'input' && type === 'password';
            const label = (
              (el.getAttribute && (el.getAttribute('aria-label') || el.getAttribute('placeholder') || el.getAttribute('name'))) ||
              (el.textContent || '')
            ).replace(/\\s+/g, ' ').trim().slice(0, 80);
            const rawVal = 'value' in el && typeof el.value === 'string' ? el.value : '';
            const valPart = isPwd ? (rawVal ? ' value="••••••••"' : ' (password)') : (rawVal ? ' value=' + JSON.stringify(rawVal.slice(0, 80)) : '');
            const idPart = el.id ? '#' + el.id : '';
            lines.push('[@e' + (++idx) + '] ' + tag + idPart + (label ? ' "' + label + '"' : '') + valPart);
          }
          const bodyText = String(root.innerText || '').trim().slice(0, 3000);
          if (bodyText) {
            lines.push('---');
            lines.push(bodyText);
          }
          return lines.join('\\n');
        })()`;
        const raw = await this.windowManager.executeTabJavaScript(
          browserTabId,
          snapshotScript,
        );
        if (typeof raw === 'string') summary = raw;
      } catch {
        // best-effort DOM read
      }
      const updated = this.windowManager.getTabMetadata(browserTabId) ?? meta;
      return {
        ok: true,
        url: updated.url,
        title: updated.title,
        navigated: false,
        output: summary,
        snapshot: summary,
      };
    }

    if (action === 'eval') {
      const expr = typeof params.value === 'string' ? params.value : '';
      const raw = await this.windowManager.executeTabJavaScript(
        browserTabId,
        expr || 'undefined',
      );
      const updated = this.windowManager.getTabMetadata(browserTabId) ?? meta;
      return {
        ok: true,
        url: updated.url,
        title: updated.title,
        navigated: false,
        output: typeof raw === 'string' ? raw : JSON.stringify(raw ?? null),
      };
    }

    if (action === 'click' || action === 'fill' || action === 'type') {
      const selector =
        typeof params.selector === 'string' ? params.selector : '';
      const value = typeof params.value === 'string' ? params.value : '';
      const script = `(() => {
        const sel = ${JSON.stringify(selector)};
        const el = sel ? document.querySelector(sel) : document.activeElement;
        if (!el) return { ok: false, error: 'Element not found' };
        if (${JSON.stringify(action)} === 'click') {
          if (typeof el.click === 'function') el.click();
          return { ok: true, output: 'clicked' };
        }
        if ('focus' in el && typeof el.focus === 'function') el.focus();
        if ('value' in el) {
          el.value = ${JSON.stringify(action)} === 'fill' ? ${JSON.stringify(value)} : String(el.value || '') + ${JSON.stringify(value)};
          el.dispatchEvent(new Event('input', { bubbles: true }));
          el.dispatchEvent(new Event('change', { bubbles: true }));
        }
        return { ok: true, output: 'typed' };
      })()`;
      const raw = await this.windowManager.executeTabJavaScript(
        browserTabId,
        script,
      );
      const resObj =
        raw && typeof raw === 'object' ? (raw as Record<string, unknown>) : {};
      const updated = this.windowManager.getTabMetadata(browserTabId) ?? meta;
      return {
        ok: resObj.ok !== false,
        url: updated.url,
        title: updated.title,
        navigated: false,
        output: typeof resObj.output === 'string' ? resObj.output : '',
        ...(typeof resObj.error === 'string'
          ? { error_message: resObj.error }
          : {}),
      };
    }

    const updated = this.windowManager.getTabMetadata(browserTabId) ?? meta;
    return {
      ok: true,
      url: updated.url,
      title: updated.title,
      navigated: false,
      output: `${action} completed`,
    };
  }
}
