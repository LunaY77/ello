import WebSocket from 'ws';
import { MAX_OUTBOUND_FRAME } from '../client.js';
import type { Connector, Transport } from '../transport.js';

/** ws over Unix socket（`ws+unix://<path>:/`）；连接错误保留 Node 的 code（ENOENT、ECONNREFUSED、EACCES）。 */
export function unixConnector(socketPath: string): Connector {
  return (_reason, handlers, signal) =>
    new Promise<Transport>((resolve, reject) => {
      if (signal.aborted) {
        reject(signal.reason);
        return;
      }
      const socket = new WebSocket(`ws+unix://${socketPath}:/`, { maxPayload: MAX_OUTBOUND_FRAME, perMessageDeflate: false });
      let open = false;
      let closed = false;
      const abort = () => {
        socket.terminate();
        reject(signal.reason);
      };
      signal.addEventListener('abort', abort, { once: true });
      socket.on('open', () => {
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
      });
      socket.on('message', (data, isBinary) => {
        if (!closed && !isBinary) handlers.onFrame(data.toString());
      });
      socket.on('error', (error) => {
        if (open) return; // 之后的 close 事件报告结束
        signal.removeEventListener('abort', abort);
        reject(error);
      });
      socket.on('close', (code, reason) => {
        if (!open || closed) return;
        closed = true;
        handlers.onClose(code || null, reason.toString());
      });
    });
}
