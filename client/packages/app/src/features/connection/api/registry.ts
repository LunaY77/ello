import { ElloClient, websocketConnector, type Connector } from '@ello/client';

import { originUrl } from './web';

import { bindClient } from '@/store/connections';

export type ConnectionKind = 'local' | 'remote' | 'origin';

export interface ConnectionEntry {
  /** "local"、"remote:<name>"、"origin"；出现在路由中。 */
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
  /** 远端的地址：reloadRemotes 据此判断连接是否变化。 */
  url?: string;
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

  /** 稳定顺序：local、远端按配置顺序；Web 版只有 origin。 */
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

  /**
   * 远端配置变更后：关闭被删除或地址、token 变化的远端连接（解绑并删除其投影），建立新的连接；
   * 未变的连接不受影响。顺序为 local 在前、远端按配置顺序。
   */
  reloadRemotes(remotes: readonly ConnectionSpec[]): void {
    const wanted = new Map(remotes.map((spec) => [spec.id, spec]));
    for (const entry of this.list.filter((item) => item.kind === 'remote')) {
      const next = wanted.get(entry.id);
      const current = this.specs.get(entry.id);
      if (!next || next.url !== current?.url || next.token !== current?.token)
        this.remove(entry.id);
    }
    for (const spec of remotes) {
      if (this.get(spec.id)) continue;
      this.add(spec)
        .client.connect()
        .catch(() => undefined);
    }
    const order = ['local', ...remotes.map((spec) => spec.id)];
    this.list = [...this.list].sort(
      (a, b) => order.indexOf(a.id) - order.indexOf(b.id),
    );
    this.emit();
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

/** 桌面版的一个远端：浏览器 WebSocket 直连，token 随握手发送。 */
export function remoteSpec(
  name: string,
  url: string,
  token: string,
): ConnectionSpec {
  return {
    id: `remote:${name}`,
    label: name,
    kind: 'remote',
    connector: websocketConnector(url),
    token,
    url,
  };
}
