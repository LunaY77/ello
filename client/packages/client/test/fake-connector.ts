import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import type { Connector, TransportHandlers } from '../src/transport.js';

const fixtureDir = fileURLToPath(new URL('../../../../api/fixtures/v1/', import.meta.url));

/** api/fixtures/v1 下的一个 JSON 文件。 */
export function fixture<T = any>(path: string): T {
  return JSON.parse(readFileSync(`${fixtureDir}/${path}`, 'utf8')) as T;
}

/** streams/*.jsonl 的全部帧。 */
export function stream(name: string): any[] {
  return readFileSync(`${fixtureDir}/streams/${name}.jsonl`, 'utf8')
    .trim()
    .split('\n')
    .map((line) => JSON.parse(line));
}

type Reply = { result: unknown } | { error: { code: string; message: string; data?: unknown } } | 'hang' | 'drop';
type Handler = (params: any, request: any) => Reply | Promise<Reply>;

/** 一个脚本化的 Server：按方法应答、记录收到的请求、推送通知、断开连接、让下一次连接失败。 */
export class FakeServer {
  readonly requests: { method: string; params: any }[] = [];
  readonly handlers: Record<string, Handler> = {
    handshake: () => ({ result: fixture('methods/handshake.json').response.result }),
    'server.info': () => ({ result: fixture('methods/server.info.json').response.result }),
  };
  connections = 0;
  private current: TransportHandlers | null = null;
  private failures: Error[] = [];
  readonly closes: { code?: number; reason?: string }[] = [];

  readonly connector: Connector = async (_reason, handlers, signal) => {
    const failure = this.failures.shift();
    if (failure) throw failure;
    if (signal.aborted) throw signal.reason;
    this.connections += 1;
    this.current = handlers;
    const mine = handlers;
    return {
      send: (frame: string) => {
        if (this.current !== mine) return;
        void this.handle(JSON.parse(frame), mine);
      },
      close: (code?: number, reason?: string) => {
        if (this.current === mine) this.current = null;
        this.closes.push({ code, reason });
      },
    };
  };

  on(method: string, handler: Handler): void {
    this.handlers[method] = handler;
  }

  /** 推送一帧（通知或任意文本）。 */
  push(message: unknown): void {
    this.current?.onFrame(typeof message === 'string' ? message : JSON.stringify(message));
  }

  /** Server 关闭连接。 */
  disconnect(code: number | null = 1006): void {
    const handlers = this.current;
    this.current = null;
    handlers?.onClose(code, '');
  }

  failNextConnect(error: Error): void {
    this.failures.push(error);
  }

  get connected(): boolean {
    return this.current !== null;
  }

  sent(method: string): any[] {
    return this.requests.filter((r) => r.method === method).map((r) => r.params);
  }

  private async handle(request: any, handlers: TransportHandlers): Promise<void> {
    this.requests.push({ method: request.method, params: request.params });
    const handler = this.handlers[request.method];
    const reply: Reply = handler ? await handler(request.params, request) : { result: {} };
    if (reply === 'hang' || this.current !== handlers) return;
    if (reply === 'drop') return;
    handlers.onFrame(JSON.stringify({ jsonrpc: '2.0', id: request.id, ...reply }));
  }
}

/** 等到所有排队的 microtask 与 setTimeout(0) 执行完。 */
export async function settle(times = 5): Promise<void> {
  for (let i = 0; i < times; i++) await new Promise((resolve) => setTimeout(resolve, 0));
}
