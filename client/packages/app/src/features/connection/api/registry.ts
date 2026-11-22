import { ElloClient, websocketConnector, type Connector } from '@ello/client';

import { originUrl } from './web';

import { bindClient } from '@/store/connections';

export type ConnectionKind = 'local' | 'origin';

export interface ConnectionEntry {
  /** "local"、"origin"；出现在路由中。 */
  id: string;
  /** 连接行显示：“本机”、远端名称、Web 版为页面 host。 */
  label: string;
  kind: ConnectionKind;
  client: ElloClient;
}

export interface ConnectionSpec {
  id: string;
  label: string;
  kind: ConnectionKind;
  connector: Connector;
  token?: string;
  connectTimeoutMs?: number;
}

/** 持有全部连接：创建、替换与关闭，并对每个连接调用 bindClient。 */
export class ConnectionRegistry {
  private list: ConnectionEntry[] = [];
  private readonly specs = new Map<string, ConnectionSpec>();
  private readonly unbind = new Map<string, () => void>();
  private readonly listeners = new Set<() => void>();

  constructor(specs: readonly ConnectionSpec[]) {
    for (const spec of specs) this.add(spec);
  }

  /** 按创建顺序；Web 版只有 origin。 */
  entries(): readonly ConnectionEntry[] {
    return this.list;
  }

  get(id: string): ConnectionEntry | undefined {
    return this.list.find((entry) => entry.id === id);
  }

  subscribe(listener: () => void): () => void {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }

  /** 全部连接并行建立；一个连接失败不影响其他连接（失败反映在连接状态中）。 */
  connectAll(): void {
    for (const entry of this.list)
      entry.client.connect().catch(() => undefined);
  }

  /** 替换一个连接（例如 Web 版登录后带上 token）：关闭旧 client、解绑其投影。 */
  replace(spec: ConnectionSpec): ConnectionEntry {
    this.remove(spec.id);
    const entry = this.add(spec);
    entry.client.connect().catch(() => undefined);
    this.emit();
    return entry;
  }

  async closeAll(): Promise<void> {
    await Promise.all(this.list.map((entry) => entry.client.close()));
    for (const unbind of this.unbind.values()) unbind();
    this.unbind.clear();
  }

  private add(spec: ConnectionSpec): ConnectionEntry {
    const client = new ElloClient({
      connector: spec.connector,
      ...(spec.token ? { token: spec.token } : {}),
      ...(spec.connectTimeoutMs
        ? { connectTimeoutMs: spec.connectTimeoutMs }
        : {}),
    });
    const entry: ConnectionEntry = {
      id: spec.id,
      label: spec.label,
      kind: spec.kind,
      client,
    };
    this.list = [...this.list, entry];
    this.specs.set(spec.id, spec);
    this.unbind.set(spec.id, bindClient(spec.id, client));
    return entry;
  }

  private remove(id: string): void {
    const entry = this.get(id);
    if (!entry) return;
    void entry.client.close();
    this.unbind.get(id)?.();
    this.unbind.delete(id);
    this.specs.delete(id);
    this.list = this.list.filter((item) => item.id !== id);
  }

  private emit(): void {
    for (const listener of this.listeners) listener();
  }
}

/** Web 版：只有同源 Server 一个连接。 */
export function originSpec(token: string | null): ConnectionSpec {
  return {
    id: 'origin',
    label: location.host,
    kind: 'origin',
    connector: websocketConnector(originUrl()),
    ...(token ? { token } : {}),
  };
}
