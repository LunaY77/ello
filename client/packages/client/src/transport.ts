/** 本次连接的原因：首次连接、断线后的自动重连、用户点击重试。Connector 据此决定是否启动本机 daemon。 */
export type ConnectReason = 'initial' | 'auto' | 'user';

/** 一条已建立的双向文本帧通道；一帧是一条完整的 JSON-RPC 消息。 */
export interface Transport {
  /** 按调用顺序写出一帧；通道已关闭时静默丢弃（关闭由 onClose 报告）。 */
  send(frame: string): void;
  /** 关闭通道；幂等。调用后不再回调 handlers。 */
  close(code?: number, reason?: string): void;
}

export interface TransportHandlers {
  onFrame(frame: string): void;
  /** 通道结束，只调用一次；code 是 WebSocket 关闭码（没有时为 null）。 */
  onClose(code: number | null, reason: string): void;
}

/** 建立一条新通道。失败时 reject 一个 Error；它有字符串 `code` 时 Client 原样保留。 */
export type Connector = (reason: ConnectReason, handlers: TransportHandlers, signal: AbortSignal) => Promise<Transport>;

/** 浏览器 / Tauri webview / Node 22+ 的全局 WebSocket；url 为 ws:// 或 wss://。 */
export function websocketConnector(url: string): Connector {
  return (_reason, handlers, signal) =>
    new Promise<Transport>((resolve, reject) => {
      const socket = new WebSocket(url);
      let open = false;
      let closed = false;
      const abort = () => {
        socket.close();
        reject(signal.reason);
      };
      signal.addEventListener('abort', abort, { once: true });
      socket.onopen = () => {
        open = true;
        signal.removeEventListener('abort', abort);
        resolve({
          send: (frame) => {
            if (!closed && socket.readyState === WebSocket.OPEN) socket.send(frame);
          },
          close: (code, reason) => {
            if (closed) return;
            closed = true;
            socket.close(code, reason);
          },
        });
      };
      socket.onmessage = (event) => {
        if (!closed && typeof event.data === 'string') handlers.onFrame(event.data);
      };
      socket.onerror = () => {
        if (!open) reject(new Error(`cannot connect to ${url}`));
      };
      socket.onclose = (event) => {
        if (!open) return;
        if (closed) return;
        closed = true;
        handlers.onClose(event.code || null, event.reason);
      };
    });
}
