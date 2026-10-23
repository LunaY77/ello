import type { Connector, TransportHandlers } from '@ello/client';

import { methodResult } from './fixtures';

type Reply =
  | { result: unknown }
  | { error: { code: string; message: string; data?: unknown } }
  | 'hang';
/* eslint-disable @typescript-eslint/no-explicit-any -- 测试替身按方法名应答任意形状的参数 */
type Handler = (params: any, request: any) => Reply | Promise<Reply>;

/** 脚本化的 Server：按方法应答、记录请求、推送通知；驱动真实的 ElloClient。 */
export class FakeServer {
  readonly requests: { method: string; params: any }[] = [];
  readonly handlers: Record<string, Handler> = {
    handshake: () => ({ result: methodResult('handshake') }),
    'server.info': () => ({ result: methodResult('server.info') }),
    'session.list': () => ({ result: { items: [], next_cursor: null } }),
    'model.list': () => ({ result: methodResult('model.list') }),
  };
  private current: TransportHandlers | null = null;

  readonly connector: Connector = async (_reason, handlers) => {
    this.current = handlers;
    const mine = handlers;
    return {
      send: (frame: string) => {
        if (this.current === mine) void this.handle(JSON.parse(frame), mine);
      },
      close: () => {
        if (this.current === mine) this.current = null;
      },
    };
  };

  on(method: string, handler: Handler): this {
    this.handlers[method] = handler;
    return this;
  }

  push(message: unknown): void {
    this.current?.onFrame(JSON.stringify(message));
  }

  sent(method: string): any[] {
    return this.requests
      .filter((request) => request.method === method)
      .map((request) => request.params);
  }

  private async handle(
    request: { id: number; method: string; params: unknown },
    handlers: TransportHandlers,
  ) {
    this.requests.push({ method: request.method, params: request.params });
    const handler = this.handlers[request.method];
    const reply = handler
      ? await handler(request.params, request)
      : { result: {} };
    if (reply === 'hang' || this.current !== handlers) return;
    handlers.onFrame(
      JSON.stringify({ jsonrpc: '2.0', id: request.id, ...reply }),
    );
  }
}
