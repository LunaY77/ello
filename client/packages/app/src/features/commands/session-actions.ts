import {
  exportFileName,
  RpcError,
  type ElloClient,
  type ExportFormat,
  type SessionState,
} from '@ello/client';
import { toast } from 'sonner';

import type { AppCommandHost } from './command-host';
import { messageText } from './labels';

import { confirm } from '@/components/confirm';
import { describeError } from '@/lib/errors';
import { currentRoute, navigate } from '@/lib/navigation';
import { getPrefsState } from '@/store/prefs';

const INTERRUPT_WAIT_MS = 10_000;

/** 重新读取会话列表的第一页（协议没有“列表已变化”通知）。 */
export function refreshSessions(client: ElloClient): void {
  if (client.getSnapshot().connection.status !== 'connected') return;
  client.loadSessions({}).catch(() => undefined);
}

export async function renameSession(
  client: ElloClient,
  sessionId: string,
  title: string,
): Promise<void> {
  const trimmed = title.trim();
  if (!trimmed) return;
  await client.request('session.update', {
    session_id: sessionId,
    title: Array.from(trimmed).slice(0, 80).join(''),
  });
  refreshSessions(client);
}

/** 导出任意一个会话（会话行菜单）；当前会话经 `/export` 走共享命令。 */
export async function exportSession(
  host: AppCommandHost,
  sessionId: string,
  title: string | null,
  format: ExportFormat,
): Promise<void> {
  try {
    const { content } = await host.client.request('session.export', {
      session_id: sessionId,
      format,
    });
    const name = exportFileName(
      { sessionId, params: { title } } as SessionState,
      format,
    );
    const location = await host.saveExport({ name, content, format });
    if (location !== null) {
      host.notify({
        key: 'export.done',
        params: { location, bytes: new TextEncoder().encode(content).length },
      });
    }
  } catch (error) {
    toast.error(`导出失败：${describeError(error).text}`, { duration: 6000 });
  }
}

/**
 * 删除任意一个会话：确认后删除；会话在运行时先中断，等运行结束（最长 10s）再删除。
 * 删除的是当前会话时进入同一执行目录的草稿。
 */
export async function deleteSession(
  host: AppCommandHost,
  sessionId: string,
  title: string,
  cwd: string,
): Promise<boolean> {
  const client = host.client;
  const ok = await confirm({
    title: messageText({ key: 'delete.confirm.title', params: { title } }),
    body: messageText({ key: 'delete.confirm.body' }),
    confirmLabel: messageText({ key: 'delete.confirm.action' }),
    destructive: true,
  });
  if (!ok) return false;
  try {
    await deleteWhenStopped(client, sessionId);
  } catch (error) {
    toast.error(`删除失败：${describeError(error).text}`, { duration: 6000 });
    return false;
  }
  getPrefsState().forget(host.connectionId, sessionId);
  const route = currentRoute();
  if (
    route?.connectionId === host.connectionId &&
    route.sessionId === sessionId
  ) {
    getPrefsState().rememberCwd(cwd);
    navigate(host.connectionId, null, true);
  }
  refreshSessions(client);
  return true;
}

async function deleteWhenStopped(
  client: ElloClient,
  sessionId: string,
): Promise<void> {
  try {
    await client.request('session.delete', { session_id: sessionId });
    return;
  } catch (error) {
    if (!(error instanceof RpcError) || error.code !== 'B2002') throw error;
  }
  const live = client.getSnapshot().sessions[sessionId];
  const runId = live?.status.run_id;
  await client.request('session.interrupt', {
    session_id: sessionId,
    ...(runId ? { run_id: runId } : {}),
  });
  const deadline = Date.now() + INTERRUPT_WAIT_MS;
  for (;;) {
    await new Promise((resolve) => setTimeout(resolve, 300));
    try {
      await client.request('session.delete', { session_id: sessionId });
      return;
    } catch (error) {
      if (!(error instanceof RpcError) || error.code !== 'B2002') throw error;
      if (Date.now() > deadline)
        throw new Error('会话未能停止，请稍后重试', { cause: error });
    }
  }
}
