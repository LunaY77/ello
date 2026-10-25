/** 唯一调用 `@tauri-apps/api` 的模块；Web 构建中不会被执行到。 */
import { Channel, invoke } from '@tauri-apps/api/core';

export type BridgeEvent =
  | { type: 'frame'; data: string }
  | { type: 'closed'; code: number | null; reason: string };

export type BridgeError =
  | { kind: 'daemon_not_running' }
  | { kind: 'daemon_unavailable'; message: string }
  | { kind: 'connect_failed'; message: string }
  | { kind: 'not_connected' }
  | { kind: 'config'; message: string }
  | { kind: 'io'; message: string };

export interface LocalInfo {
  ello_home: string;
  socket: string;
}

/** 带字符串 code 的 Error：Client 把它原样保留在 ConnectFailure.transport.code 中。 */
export class BridgeFailure extends Error {
  constructor(
    readonly code: BridgeError['kind'],
    message: string,
  ) {
    super(message);
    this.name = 'BridgeFailure';
  }
}

function failure(error: unknown): BridgeFailure {
  if (error && typeof error === 'object' && 'kind' in error) {
    const bridge = error as BridgeError;
    return new BridgeFailure(
      bridge.kind,
      'message' in bridge ? bridge.message : bridge.kind,
    );
  }
  return new BridgeFailure('connect_failed', String(error));
}

async function call<T>(
  command: string,
  args?: Record<string, unknown>,
): Promise<T> {
  try {
    return await invoke<T>(command, args);
  } catch (error) {
    throw failure(error);
  }
}

export function daemonConnect(
  start: boolean,
  onEvent: (event: BridgeEvent) => void,
): Promise<string> {
  const events = new Channel<BridgeEvent>();
  events.onmessage = onEvent;
  return call<string>('daemon_connect', { start, events });
}

export function daemonSend(connectionId: string, frame: string): Promise<void> {
  return call('daemon_send', { connectionId, frame });
}

export function daemonClose(connectionId: string): Promise<void> {
  return call('daemon_close', { connectionId });
}

export function localInfo(): Promise<LocalInfo> {
  return call('local_info');
}

/** 系统保存对话框；返回写入的路径，用户取消时为 null。 */
export function exportSave(
  name: string,
  content: string,
): Promise<string | null> {
  return call('export_save', { name, content });
}

/** 系统目录选择对话框。 */
export async function pickFolder(): Promise<string | null> {
  const { open } = await import('@tauri-apps/plugin-dialog');
  const selected = await open({ directory: true, multiple: false });
  return typeof selected === 'string' ? selected : null;
}

export async function openExternal(url: string): Promise<void> {
  const { openUrl } = await import('@tauri-apps/plugin-opener');
  await openUrl(url);
}

export async function revealItem(path: string): Promise<void> {
  const { revealItemInDir } = await import('@tauri-apps/plugin-opener');
  await revealItemInDir(path);
}

export interface RemoteSummary {
  name: string;
  url: string;
  has_token: boolean;
}

export interface RemoteInput {
  name: string;
  url: string;
  /** null 表示不修改已保存的 token。 */
  token: string | null;
}

/** 远端连接配置（`<ELLO_HOME>/remotes.toml`）；token 只在 Rust 侧落盘。 */
export function remotesList(): Promise<RemoteSummary[]> {
  return call('remotes_list');
}

export function remoteSave(remote: RemoteInput): Promise<void> {
  return call('remote_save', { remote });
}

export function remoteDelete(name: string): Promise<void> {
  return call('remote_delete', { name });
}

/** 建立该远端连接时取得 token，只保存在连接的内存中。 */
export function remoteToken(name: string): Promise<string> {
  return call('remote_token', { name });
}
