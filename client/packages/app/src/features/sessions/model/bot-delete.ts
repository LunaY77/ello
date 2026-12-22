import {
  destroyPtyEntriesByPrefix,
  usePtyStore,
} from '@/features/workspace-panel';
import type { ApiClient, DeleteBotResult, Session } from '@/lib/api';
import { closeDesktopBrowserTab, isElectronDesktop } from '@/lib/desktop';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
} from '@/store/workbench';

/**
 * 统一执行 Bot 硬删除请求：
 * - 指定 `reassignToBotId` 时走 `mode=hard&reassign_to_bot_id=...`；
 * - 未指定（唯一 Bot 或选择不移交）时通过 `requestJson` 发送后端契约要求的 `mode=hard&allow_orphan_archive=true`，
 *   规避历史 SDK 参数名漂移导致的 `422` 未知查询参数错误。
 */
export async function deleteBotWithPolicy(
  api: Pick<ApiClient, 'deleteBot'> & Partial<Pick<ApiClient, 'requestJson'>>,
  botId: string,
  reassignToBotId: string,
): Promise<DeleteBotResult> {
  const targetId = reassignToBotId.trim();
  if (targetId) {
    return api.deleteBot(botId, {
      mode: 'hard',
      reassign_to_bot_id: targetId,
    });
  }
  if (typeof api.requestJson === 'function') {
    return api.requestJson<DeleteBotResult>(
      'DELETE',
      `/v1/bots/${encodeURIComponent(botId)}?mode=hard&allow_orphan_archive=true`,
    );
  }
  return api.deleteBot(botId, {
    mode: 'hard',
    force_orphan_sessions: true,
  });
}

/**
 * 统一销毁被删 Bot 工作区内的全部终端 PTY 进程与桌面内嵌浏览器标签页，并移除该 BotSpace。
 */
export function teardownBotSpaceResources(
  botId: string,
  api?: Pick<ApiClient, 'deleteTerminal'> | null,
): void {
  const space = getWorkbenchState().spacesByKey[botSpaceKey(botId)];
  if (space) {
    const allTabs = [...space.primary.tabs, ...(space.secondary?.tabs ?? [])];
    for (const tab of allTabs) {
      if (tab.kind === 'terminal') {
        const tid = tab.terminalId ?? tab.id;
        destroyPtyEntriesByPrefix(tid, (backendId) => {
          if (!api) return;
          void api.deleteTerminal(backendId).catch(() => undefined);
        });
        usePtyStore.getState().closeSession(tid);
      } else if (tab.kind === 'browser' && isElectronDesktop()) {
        const btabId = tab.browserTabId ?? tab.id;
        void closeDesktopBrowserTab(btabId).catch(() => undefined);
      }
    }
  }
  getWorkbenchActions().removeBotSpace(botId);
}

/**
 * 将指定 Bot 名下所有未归档、未静音的未读会话逐一标为已读（供单 Bot「标为已读」与含置顶成员的文件夹「全部标为已读」复用）。
 */
export async function markBotUnreadSessionsRead(
  api: Pick<ApiClient, 'listSessions' | 'patchSession'>,
  botId: string,
  cachedSessions: readonly Session[],
): Promise<number> {
  const byId = new Map<string, Session>();
  for (const s of cachedSessions) {
    if (
      s.bot_id === botId &&
      !s.archived_at &&
      !s.ephemeral &&
      !s.muted &&
      s.unread_count > 0
    ) {
      byId.set(s.id, s);
    }
  }
  try {
    const page = await api.listSessions({
      bot_id: botId,
      include_home: true,
      unread_only: true,
      limit: 200,
    });
    for (const s of page.items) {
      if (!s.archived_at && !s.ephemeral && !s.muted && s.unread_count > 0) {
        byId.set(s.id, s);
      }
    }
  } catch {
    // 离线或单测桩未实现分页查询时安全退化为缓存内未读会话集合
  }

  const targets = Array.from(byId.values());
  if (targets.length === 0) return 0;

  await Promise.all(
    targets.map((session) =>
      api.patchSession(session.id, {
        mark_read_seq: session.latest_seq,
        expected_revision: session.revision,
      }),
    ),
  );
  return targets.length;
}
