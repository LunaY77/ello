import { createHash, randomBytes, timingSafeEqual } from 'node:crypto';
import http, { type IncomingMessage, type ServerResponse } from 'node:http';
import type { Duplex } from 'node:stream';

import type { ElectronWebContents } from './electron-types.js';
import {
  isCdpMethodInputSensitive,
  type UserTypingBusyState,
} from './input-focus-guard.js';

const WS_MAGIC_GUID = '258EAFA5-E914-47DA-95CA-C5AB0DC85B11';
const CDP_PROTOCOL_VERSION = '1.3';
const MAX_WS_FRAME_BYTES = 16 * 1024 * 1024;
const TOKEN_BYTE_LENGTH = 32; // 256-bit CSPRNG token
export const CDP_USER_TYPING_BUSY_CODE = -32010;

export type CdpEventListener = (
  method: string,
  params: Record<string, unknown>,
) => void;

/**
 * 引用计数管理的 Electron `webContents.debugger` 租约。
 * 多个消费者（如 `CdpWsProxy` 与内部命令）共享同一附加会话，归零或销毁时自动分离并清理监听。
 */
export class ElectronDebuggerLease {
  private readonly webContents: ElectronWebContents;
  private readonly consumers = new Set<string>();
  private readonly listeners = new Set<CdpEventListener>();
  private attached = false;
  private readonly handleMessage: (
    event: unknown,
    method: string,
    params: Record<string, unknown>,
  ) => void;
  private readonly handleDetach: (event: unknown, reason: string) => void;

  constructor(webContents: ElectronWebContents) {
    this.webContents = webContents;
    this.handleMessage = (_event, method, params) => {
      for (const listener of this.listeners) {
        listener(method, params);
      }
    };
    this.handleDetach = () => {
      this.attached = false;
      this.consumers.clear();
      this.detachListeners();
    };
  }

  /** 当前活跃租约引用计数。 */
  get refCount(): number {
    return this.consumers.size;
  }

  /** 当前是否处于 debugger 已附加态。 */
  get isAttached(): boolean {
    return this.attached && !this.webContents.isDestroyed();
  }

  /** 为指定消费者获取租约；首次获取时附加 `webContents.debugger` 1.3。 */
  acquire(consumerId: string): void {
    if (this.webContents.isDestroyed()) {
      throw new Error('Cannot attach debugger to a destroyed WebContents');
    }
    const id = consumerId.trim();
    if (!id) {
      throw new Error('consumerId must not be empty');
    }
    if (this.consumers.has(id)) {
      return;
    }
    if (!this.attached) {
      if (!this.webContents.debugger.isAttached()) {
        this.webContents.debugger.attach(CDP_PROTOCOL_VERSION);
      }
      this.webContents.debugger.on('message', this.handleMessage);
      this.webContents.debugger.on('detach', this.handleDetach);
      this.attached = true;
    }
    this.consumers.add(id);
  }

  /** 释放指定消费者租约；计数归零时安全分离 debugger。 */
  release(consumerId: string): void {
    if (!this.consumers.delete(consumerId)) {
      return;
    }
    if (this.consumers.size === 0) {
      this.forceDetach();
    }
  }

  /** 订阅 CDP 事件通知，返回幂等取消函数。 */
  onEvent(listener: CdpEventListener): () => void {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  }

  /** 向当前已附加的 `webContents.debugger` 发送一条 CDP 命令。 */
  async sendCommand(
    method: string,
    params?: Record<string, unknown>,
  ): Promise<unknown> {
    if (this.webContents.isDestroyed()) {
      throw new Error('Target WebContents has been destroyed');
    }
    if (!this.attached) {
      throw new Error('Debugger lease is not active');
    }
    return await this.webContents.debugger.sendCommand(method, params);
  }

  /** 立即分离并清空所有引用与事件监听。 */
  forceDetach(): void {
    this.consumers.clear();
    this.detachListeners();
    if (this.attached) {
      this.attached = false;
      if (
        !this.webContents.isDestroyed() &&
        this.webContents.debugger.isAttached()
      ) {
        this.webContents.debugger.detach();
      }
    }
  }

  private detachListeners(): void {
    this.webContents.debugger.removeListener('message', this.handleMessage);
    this.webContents.debugger.removeListener('detach', this.handleDetach);
  }
}

/** 生成 256-bit CSPRNG 十六进制随机令牌。 */
export function generateCdpToken(): string {
  return randomBytes(TOKEN_BYTE_LENGTH).toString('hex');
}

/** 使用固定长度 SHA-256 摘要 + `crypto.timingSafeEqual` 执行常时令牌校验。 */
export function verifyTokenConstantTime(
  presented: string | null | undefined,
  expected: string,
): boolean {
  if (!presented || !expected) {
    return false;
  }
  const presentedDigest = createHash('sha256').update(presented).digest();
  const expectedDigest = createHash('sha256').update(expected).digest();
  return timingSafeEqual(presentedDigest, expectedDigest);
}

/** 校验回环 Host 头，防御 DNS Rebinding。 */
export function isLoopbackHostHeader(
  hostHeader: string | undefined,
  port: number,
): boolean {
  if (!hostHeader) return false;
  const normalized = hostHeader.trim().toLowerCase();
  return (
    normalized === `127.0.0.1:${port}` ||
    normalized === `localhost:${port}` ||
    normalized === `[::1]:${port}`
  );
}

/** 拒绝来自外部网页 Origin 的跨站 WebSocket 劫持请求。 */
export function isAllowedOriginHeader(
  originHeader: string | undefined,
): boolean {
  if (!originHeader || !originHeader.trim()) {
    return true;
  }
  try {
    const parsed = new URL(originHeader);
    return (
      (parsed.protocol === 'http:' || parsed.protocol === 'https:') &&
      (parsed.hostname === '127.0.0.1' ||
        parsed.hostname === 'localhost' ||
        parsed.hostname === '::1')
    );
  } catch {
    return false;
  }
}

/** 从请求头或查询参数提取 CDP 认证令牌。 */
export function extractPresentedToken(
  req: IncomingMessage,
  parsedUrl: URL,
): string | null {
  const authHeader = req.headers.authorization;
  if (typeof authHeader === 'string') {
    const match = /^Bearer\s+(.+)$/i.exec(authHeader.trim());
    if (match?.[1]) {
      return match[1].trim();
    }
  }
  const queryToken = parsedUrl.searchParams.get('token');
  return queryToken?.trim() || null;
}

interface DecodedWsFrame {
  fin: boolean;
  opcode: number;
  payload: Buffer;
  bytesConsumed: number;
}

/** 编码一条服务端无掩码 RFC 6455 WebSocket 帧。 */
export function encodeServerWsFrame(opcode: number, payload: Buffer): Buffer {
  const len = payload.length;
  let header: Buffer;
  if (len < 126) {
    header = Buffer.alloc(2);
    header[0] = 0x80 | (opcode & 0x0f);
    header[1] = len;
  } else if (len < 65536) {
    header = Buffer.alloc(4);
    header[0] = 0x80 | (opcode & 0x0f);
    header[1] = 126;
    header.writeUInt16BE(len, 2);
  } else {
    header = Buffer.alloc(10);
    header[0] = 0x80 | (opcode & 0x0f);
    header[1] = 127;
    header.writeBigUInt64BE(BigInt(len), 2);
  }
  return Buffer.concat([header, payload]);
}

/** 解析一条客户端 RFC 6455 WebSocket 帧；数据不足时返回 null。 */
export function decodeClientWsFrame(buffer: Buffer): DecodedWsFrame | null {
  if (buffer.length < 2) return null;
  const firstByte = buffer[0] ?? 0;
  const secondByte = buffer[1] ?? 0;
  const fin = (firstByte & 0x80) !== 0;
  const opcode = firstByte & 0x0f;
  const masked = (secondByte & 0x80) !== 0;
  let payloadLen = secondByte & 0x7f;
  let offset = 2;

  if (payloadLen === 126) {
    if (buffer.length < offset + 2) return null;
    payloadLen = buffer.readUInt16BE(offset);
    offset += 2;
  } else if (payloadLen === 127) {
    if (buffer.length < offset + 8) return null;
    const bigLen = buffer.readBigUInt64BE(offset);
    if (bigLen > BigInt(MAX_WS_FRAME_BYTES)) {
      throw new Error('WebSocket frame exceeds maximum allowed size');
    }
    payloadLen = Number(bigLen);
    offset += 8;
  }

  if (payloadLen > MAX_WS_FRAME_BYTES) {
    throw new Error('WebSocket frame exceeds maximum allowed size');
  }

  const maskLen = masked ? 4 : 0;
  const totalLen = offset + maskLen + payloadLen;
  if (buffer.length < totalLen) return null;

  const payload = Buffer.alloc(payloadLen);
  if (masked) {
    const maskKey = buffer.subarray(offset, offset + 4);
    const dataStart = offset + 4;
    for (let i = 0; i < payloadLen; i += 1) {
      payload[i] = (buffer[dataStart + i] ?? 0) ^ (maskKey[i % 4] ?? 0);
    }
  } else {
    buffer.copy(payload, 0, offset, offset + payloadLen);
  }

  return { fin, opcode, payload, bytesConsumed: totalLen };
}

export interface CdpTargetResolver {
  getLease(browserTabId: string): ElectronDebuggerLease | null;
  listTabIds(): string[];
  getUserTypingBusyState?(browserTabId: string): UserTypingBusyState;
}

interface ActiveWsClient {
  id: string;
  browserTabId: string;
  socket: Duplex;
  lease: ElectronDebuggerLease;
  unsubscribe: () => void;
}

export type CdpAuthScope =
  { kind: 'master' } | { kind: 'tab'; browserTabId: string };

/**
 * 仅监听 `127.0.0.1` 随机端口的 256-bit 令牌认证 CDP WebSocket 代理。
 * 支持宿主级令牌与按 `browser_tab_id` 严格隔离的单标签作用域令牌，
 * 持单标签令牌仅能连接指定标签页，且 `/json/list` 仅返回该授权标签页（绝不泄露其他会话标签）。
 */
export class CdpWsProxy {
  private readonly token: string;
  private readonly tabTokens = new Map<string, string>();
  private readonly resolver: CdpTargetResolver;
  private server: http.Server | null = null;
  private boundPort: number | null = null;
  private clientSeq = 0;
  private readonly activeClients = new Map<string, ActiveWsClient>();

  constructor(resolver: CdpTargetResolver, options?: { token?: string }) {
    this.resolver = resolver;
    const provided = options?.token;
    if (provided !== undefined && provided.length < 32) {
      throw new Error('CDP proxy token must be at least 32 characters');
    }
    this.token = provided ?? generateCdpToken();
  }

  /** 当前绑定的本地回环端口号（未启动时为 null）。 */
  get port(): number | null {
    return this.boundPort;
  }

  /** 启动本地 `127.0.0.1:0` CDP 代理服务。 */
  async start(): Promise<{ host: '127.0.0.1'; port: number }> {
    if (this.server && this.boundPort !== null) {
      return { host: '127.0.0.1', port: this.boundPort };
    }

    const server = http.createServer((req, res) => {
      this.handleHttpRequest(req, res);
    });
    server.on('upgrade', (req, socket, head) => {
      this.handleUpgrade(req, socket, head);
    });

    await new Promise<void>((resolve, reject) => {
      server.once('error', reject);
      server.listen(0, '127.0.0.1', () => {
        server.off('error', reject);
        resolve();
      });
    });

    const address = server.address();
    if (!address || typeof address === 'string') {
      server.close();
      throw new Error('Failed to bind CdpWsProxy on 127.0.0.1 ephemeral port');
    }

    this.server = server;
    this.boundPort = address.port;
    return { host: '127.0.0.1', port: address.port };
  }

  /** 为指定 `browser_tab_id` 签发或复用按标签页严格隔离的 256-bit 作用域令牌。 */
  getOrCreateScopedToken(browserTabId: string): string {
    const id = browserTabId.trim();
    if (!id) {
      throw new Error('browser_tab_id must not be empty');
    }
    const existing = this.tabTokens.get(id);
    if (existing) {
      return existing;
    }
    const issued = generateCdpToken();
    this.tabTokens.set(id, issued);
    return issued;
  }

  /** 返回供 `chrome-devtools-mcp` / 单会话调试使用的单标签作用域 WebSocket URL（跨标签自动 403 拦截）。 */
  getScopedCdpUrl(browserTabId: string): string {
    if (this.boundPort === null) {
      throw new Error('CdpWsProxy has not been started');
    }
    const id = browserTabId.trim();
    if (!id) {
      throw new Error('browser_tab_id must not be empty');
    }
    const scopedToken = this.getOrCreateScopedToken(id);
    return `ws://127.0.0.1:${this.boundPort}/cdp/${encodeURIComponent(id)}?token=${scopedToken}`;
  }

  /** 返回供 `agent-browser --cdp` 使用的完整带令牌 WebSocket URL（统一使用 `browser_tab_id`）。 */
  getCdpUrl(browserTabId: string): string {
    if (this.boundPort === null) {
      throw new Error('CdpWsProxy has not been started');
    }
    if (!browserTabId.trim()) {
      throw new Error('browser_tab_id must not be empty');
    }
    return `ws://127.0.0.1:${this.boundPort}/cdp/${encodeURIComponent(browserTabId)}?token=${this.token}`;
  }

  /** 返回已脱敏的日志安全 URL（不暴露 256-bit 令牌）。 */
  getRedactedCdpUrl(browserTabId: string): string {
    if (this.boundPort === null) {
      throw new Error('CdpWsProxy has not been started');
    }
    return `ws://127.0.0.1:${this.boundPort}/cdp/${encodeURIComponent(browserTabId)}?token=<redacted>`;
  }

  /** 校验外部提供的令牌（常时比较）；若传入 `browserTabId` 则同时接受该标签页的单标签作用域令牌。 */
  verifyToken(
    presented: string | null | undefined,
    browserTabId?: string,
  ): boolean {
    if (verifyTokenConstantTime(presented, this.token)) {
      return true;
    }
    if (browserTabId) {
      const scoped = this.tabTokens.get(browserTabId.trim());
      if (scoped && verifyTokenConstantTime(presented, scoped)) {
        return true;
      }
    }
    return false;
  }

  /** 解析外部令牌归属的作用域（常时比较遍历全部有效单标签令牌，防止时序侧信道）。 */
  private resolveAuthScope(
    presented: string | null | undefined,
  ): CdpAuthScope | null {
    if (!presented) return null;
    if (verifyTokenConstantTime(presented, this.token)) {
      return { kind: 'master' };
    }
    let matchedTabId: string | null = null;
    for (const [tabId, scopedToken] of this.tabTokens.entries()) {
      if (verifyTokenConstantTime(presented, scopedToken)) {
        matchedTabId = tabId;
      }
    }
    if (matchedTabId !== null) {
      return { kind: 'tab', browserTabId: matchedTabId };
    }
    return null;
  }

  /** 断开指定标签页的所有活跃 CDP 客户端并吊销其单标签作用域令牌。 */
  disconnectTab(browserTabId: string): void {
    this.tabTokens.delete(browserTabId.trim());
    for (const client of this.activeClients.values()) {
      if (client.browserTabId === browserTabId) {
        this.teardownClient(client.id, 1001, 'Tab closed');
      }
    }
  }

  /** 彻底关闭所有连接、吊销所有作用域令牌、释放所有 debugger 租约并停止 HTTP 服务。 */
  async close(): Promise<void> {
    this.tabTokens.clear();
    for (const id of [...this.activeClients.keys()]) {
      this.teardownClient(id, 1001, 'Proxy shutting down');
    }
    const server = this.server;
    this.server = null;
    this.boundPort = null;
    if (!server) return;
    await new Promise<void>((resolve) => {
      server.close(() => {
        resolve();
      });
    });
  }

  private validateGuard(
    req: IncomingMessage,
  ):
    | { ok: true; url: URL; authScope: CdpAuthScope }
    | { ok: false; statusCode: number; message: string } {
    if (this.boundPort === null) {
      return { ok: false, statusCode: 503, message: 'Proxy not ready' };
    }
    if (!isLoopbackHostHeader(req.headers.host, this.boundPort)) {
      return { ok: false, statusCode: 403, message: 'Forbidden Host header' };
    }
    if (!isAllowedOriginHeader(req.headers.origin)) {
      return { ok: false, statusCode: 403, message: 'Forbidden Origin header' };
    }
    const parsedUrl = new URL(
      req.url ?? '/',
      `http://127.0.0.1:${this.boundPort}`,
    );
    if (parsedUrl.searchParams.has('browser_page_id')) {
      return {
        ok: false,
        statusCode: 400,
        message: 'Use browser_tab_id instead of forbidden browser_page_id',
      };
    }
    const presented = extractPresentedToken(req, parsedUrl);
    const authScope = this.resolveAuthScope(presented);
    if (!authScope) {
      return { ok: false, statusCode: 401, message: 'Unauthorized CDP token' };
    }
    return { ok: true, url: parsedUrl, authScope };
  }

  private handleHttpRequest(req: IncomingMessage, res: ServerResponse): void {
    const guard = this.validateGuard(req);
    if (!guard.ok) {
      res
        .writeHead(guard.statusCode, { 'Content-Type': 'application/json' })
        .end(JSON.stringify({ error: guard.message }));
      return;
    }

    if (guard.url.pathname === '/json/version') {
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(
        JSON.stringify({
          Browser: 'Ello-Electron-WebContentsView',
          'Protocol-Version': CDP_PROTOCOL_VERSION,
        }),
      );
      return;
    }

    if (guard.url.pathname === '/json/list') {
      const authScope = guard.authScope;
      const allTabIds = this.resolver.listTabIds();
      const visibleTabIds =
        authScope.kind === 'tab'
          ? allTabIds.filter((id) => id === authScope.browserTabId)
          : allTabIds;
      const targets = visibleTabIds.map((browserTabId) => ({
        id: browserTabId,
        browser_tab_id: browserTabId,
        type: 'page',
        webSocketDebuggerUrl:
          authScope.kind === 'tab'
            ? this.getScopedCdpUrl(browserTabId)
            : this.getCdpUrl(browserTabId),
      }));
      res
        .writeHead(200, { 'Content-Type': 'application/json' })
        .end(JSON.stringify(targets));
      return;
    }

    res
      .writeHead(404, { 'Content-Type': 'application/json' })
      .end(JSON.stringify({ error: 'Not found' }));
  }

  private handleUpgrade(
    req: IncomingMessage,
    socket: Duplex,
    head: Buffer,
  ): void {
    const guard = this.validateGuard(req);
    if (!guard.ok) {
      this.rejectUpgrade(socket, guard.statusCode, guard.message);
      return;
    }

    const match = /^\/cdp\/([^/]+)$/.exec(guard.url.pathname);
    if (!match?.[1]) {
      this.rejectUpgrade(socket, 404, 'Missing browser_tab_id');
      return;
    }

    let browserTabId: string;
    try {
      browserTabId = decodeURIComponent(match[1]);
    } catch {
      this.rejectUpgrade(socket, 400, 'Invalid browser_tab_id encoding');
      return;
    }

    // 单标签作用域令牌严禁跨标签访问其他会话的 WebContentsView
    if (
      guard.authScope.kind === 'tab' &&
      guard.authScope.browserTabId !== browserTabId
    ) {
      this.rejectUpgrade(
        socket,
        403,
        'Forbidden: CDP token is scoped to another browser_tab_id',
      );
      return;
    }

    const lease = this.resolver.getLease(browserTabId);
    if (!lease) {
      this.rejectUpgrade(socket, 404, 'Unknown browser_tab_id');
      return;
    }

    const wsKey = req.headers['sec-websocket-key'];
    const upgradeHeader = req.headers.upgrade;
    if (
      typeof wsKey !== 'string' ||
      !wsKey.trim() ||
      upgradeHeader?.toLowerCase() !== 'websocket'
    ) {
      this.rejectUpgrade(socket, 400, 'Invalid WebSocket upgrade headers');
      return;
    }

    this.clientSeq += 1;
    const clientId = `cdp-ws-${this.clientSeq}`;

    try {
      lease.acquire(clientId);
    } catch (err) {
      this.rejectUpgrade(
        socket,
        500,
        err instanceof Error ? err.message : 'Failed to attach debugger',
      );
      return;
    }

    const acceptKey = createHash('sha1')
      .update(`${wsKey.trim()}${WS_MAGIC_GUID}`)
      .digest('base64');

    socket.write(
      [
        'HTTP/1.1 101 Switching Protocols',
        'Upgrade: websocket',
        'Connection: Upgrade',
        `Sec-WebSocket-Accept: ${acceptKey}`,
        '',
        '',
      ].join('\r\n'),
    );

    const unsubscribe = lease.onEvent((method, params) => {
      this.sendJson(socket, { method, params });
    });

    const client: ActiveWsClient = {
      id: clientId,
      browserTabId,
      socket,
      lease,
      unsubscribe,
    };
    this.activeClients.set(clientId, client);

    let pendingBuffer = head.length > 0 ? Buffer.from(head) : Buffer.alloc(0);
    let fragmentedChunks: Buffer[] = [];
    let fragmentedOpcode: number | null = null;

    const processBuffer = () => {
      while (pendingBuffer.length > 0) {
        let frame: DecodedWsFrame | null;
        try {
          frame = decodeClientWsFrame(pendingBuffer);
        } catch {
          this.teardownClient(clientId, 1009, 'Frame too large');
          return;
        }
        if (!frame) break;
        pendingBuffer = pendingBuffer.subarray(frame.bytesConsumed);

        if (frame.opcode === 0x8) {
          this.teardownClient(clientId, 1000, 'Client closed');
          return;
        }
        if (frame.opcode === 0x9) {
          if (!socket.destroyed) {
            socket.write(encodeServerWsFrame(0x0a, frame.payload));
          }
          continue;
        }
        if (frame.opcode === 0x0a) {
          continue;
        }

        if (frame.opcode === 0x1 || frame.opcode === 0x2) {
          if (frame.fin) {
            void this.handleClientMessage(
              client,
              frame.payload.toString('utf8'),
            );
          } else {
            fragmentedOpcode = frame.opcode;
            fragmentedChunks = [frame.payload];
          }
        } else if (frame.opcode === 0x0 && fragmentedOpcode !== null) {
          fragmentedChunks.push(frame.payload);
          if (frame.fin) {
            const full = Buffer.concat(fragmentedChunks).toString('utf8');
            fragmentedChunks = [];
            fragmentedOpcode = null;
            void this.handleClientMessage(client, full);
          }
        }
      }
    };

    socket.on('data', (chunk: Buffer) => {
      pendingBuffer = Buffer.concat([pendingBuffer, chunk]);
      processBuffer();
    });
    socket.on('close', () => {
      this.teardownClient(clientId);
    });
    socket.on('error', () => {
      this.teardownClient(clientId);
    });

    if (pendingBuffer.length > 0) {
      processBuffer();
    }
  }

  private async handleClientMessage(
    client: ActiveWsClient,
    rawText: string,
  ): Promise<void> {
    let parsed: unknown;
    try {
      parsed = JSON.parse(rawText);
    } catch {
      this.sendJson(client.socket, {
        error: { code: -32700, message: 'Parse error' },
      });
      return;
    }

    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      this.sendJson(client.socket, {
        error: { code: -32600, message: 'Invalid CDP request' },
      });
      return;
    }

    const record = parsed as Record<string, unknown>;
    const id = record.id;
    const method = record.method;
    const params =
      record.params &&
      typeof record.params === 'object' &&
      !Array.isArray(record.params)
        ? (record.params as Record<string, unknown>)
        : undefined;

    if (typeof method !== 'string' || !method.trim()) {
      this.sendJson(client.socket, {
        id,
        error: { code: -32600, message: 'CDP request requires method' },
      });
      return;
    }

    if (
      isCdpMethodInputSensitive(method, params) &&
      this.resolver.getUserTypingBusyState
    ) {
      const busyState = this.resolver.getUserTypingBusyState(
        client.browserTabId,
      );
      if (busyState.busy) {
        this.sendJson(client.socket, {
          id,
          error: {
            code: CDP_USER_TYPING_BUSY_CODE,
            message:
              'USER_TYPING_BUSY: User is actively typing or composing IME input. Back off without stealing focus.',
            data: {
              error_code: 'USER_TYPING_BUSY',
              reason: busyState.reason,
              composing: busyState.composing,
              retry_after_ms: busyState.retryAfterMs,
            },
          },
        });
        return;
      }
    }

    try {
      const result = await client.lease.sendCommand(method, params);
      this.sendJson(client.socket, {
        id,
        result: result ?? {},
      });
    } catch (err) {
      this.sendJson(client.socket, {
        id,
        error: {
          code: -32000,
          message: err instanceof Error ? err.message : String(err),
        },
      });
    }
  }

  private sendJson(socket: Duplex, payload: Record<string, unknown>): void {
    if (socket.destroyed) return;
    const data = Buffer.from(JSON.stringify(payload), 'utf8');
    socket.write(encodeServerWsFrame(0x1, data));
  }

  private rejectUpgrade(
    socket: Duplex,
    statusCode: number,
    message: string,
  ): void {
    if (socket.destroyed) return;
    const statusText =
      statusCode === 401
        ? 'Unauthorized'
        : statusCode === 403
          ? 'Forbidden'
          : statusCode === 404
            ? 'Not Found'
            : statusCode === 400
              ? 'Bad Request'
              : 'Internal Server Error';
    const body = JSON.stringify({ error: message });
    socket.write(
      [
        `HTTP/1.1 ${statusCode} ${statusText}`,
        'Content-Type: application/json',
        `Content-Length: ${Buffer.byteLength(body)}`,
        'Connection: close',
        '',
        body,
      ].join('\r\n'),
    );
    socket.destroy();
  }

  private teardownClient(
    clientId: string,
    closeCode?: number,
    reason?: string,
  ): void {
    const client = this.activeClients.get(clientId);
    if (!client) return;
    this.activeClients.delete(clientId);
    client.unsubscribe();
    client.lease.release(client.id);
    if (!client.socket.destroyed) {
      if (closeCode !== undefined) {
        const reasonBytes = Buffer.from(reason ?? '', 'utf8');
        const payload = Buffer.alloc(2 + reasonBytes.length);
        payload.writeUInt16BE(closeCode, 0);
        reasonBytes.copy(payload, 2);
        try {
          client.socket.write(encodeServerWsFrame(0x8, payload));
        } catch {
          // Socket already closing.
        }
      }
      client.socket.destroy();
    }
  }
}
