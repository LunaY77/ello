import type { InfiniteData } from '@tanstack/react-query';
import { useEffect } from 'react';

import { useNotificationSink } from '../model/context';
import { Notifier, type NotifierShell } from '../model/notifier';
import { openNotifyTarget } from '../model/open-target';

import { queryKeys, useShell } from '@/features/connection';
import type {
  AppSettings,
  Bootstrap,
  Bot,
  BotPage,
  InboxItem,
  RecordLine,
  Session,
} from '@/lib/api';
import { windowInForeground } from '@/lib/notify';
import { getConnectionState, subscribeConnection } from '@/store/connection';
import { getPrefsState } from '@/store/prefs';

/** 不画任何东西：连上服务后启动 Notifier，在窗口不在前台时发系统通知。 */
export function NotificationHost({
  isForeground = windowInForeground,
}: {
  /** 测试里换掉“窗口在不在前台”的判断。 */
  isForeground?: () => boolean;
}) {
  const shell = useShell();
  const sink = useNotificationSink();
  useEffect(() => {
    if (!shell) return;

    const findCachedBot = (botId: string): Bot | null => {
      const detail = shell.queryClient.getQueryData<Bot>(
        queryKeys.botDetail(botId),
      );
      if (detail) return detail;
      const pagesList = shell.queryClient.getQueriesData<InfiniteData<BotPage>>(
        {
          queryKey: ['bots'],
        },
      );
      for (const [, data] of pagesList) {
        if (!data) continue;
        for (const page of data.pages) {
          const hit = page.items.find((b) => b.id === botId);
          if (hit) return hit;
        }
      }
      return null;
    };

    const getBot = async (botId: string): Promise<Bot | null> => {
      const cached = findCachedBot(botId);
      if (cached) return cached;
      try {
        const fetched = await shell.api.getBot(botId, shell.signal);
        shell.queryClient.setQueryData(queryKeys.botDetail(botId), fetched);
        return fetched;
      } catch {
        return null;
      }
    };

    const notifierShell: NotifierShell = {
      onChanges: (listener) => shell.onChanges(listener),
      titleOf: (id) => shell.titleOf(id),
      getBot,
      inspectSession: async (sessionId) => {
        let session: Session | null = null;
        try {
          // 始终先向控制面拉取最新 Session，确保 latest_seq 与实时 muted 状态不滞后于刚结束的 Run
          session = await shell.api.getSession(sessionId, shell.signal);
          shell.queryClient.setQueryData(queryKeys.session(sessionId), session);
        } catch {
          session =
            shell.queryClient.getQueryData<Session>(
              queryKeys.session(sessionId),
            ) ?? null;
        }

        if (session?.muted) {
          return {
            session,
            bot: null,
            records: [],
          };
        }

        // 真实 Go ello-server 的 ReadNodesPage 按 seq ASC 升序分页；
        // 必须基于 latest_seq 计算 after_seq 并沿 has_more_after 追至最新尾部，避免长会话永久只读第 1 轮旧记录。
        const fetchLatestTailRecords = async (): Promise<RecordLine[]> => {
          const latestSeq = session?.latest_seq ?? 0;
          let cursor = latestSeq > 20 ? Math.max(0, latestSeq - 30) : 0;
          const tail: RecordLine[] = [];
          const MAX_TAIL_PAGES = 6;
          for (let pageIdx = 0; pageIdx < MAX_TAIL_PAGES; pageIdx += 1) {
            const page = await shell.api
              .records(
                sessionId,
                { after_seq: cursor, limit: 50 },
                shell.signal,
              )
              .catch(() => null);
            if (!page) break;
            if (page.records.length > 0) {
              tail.push(...page.records);
              if (tail.length > 50) {
                tail.splice(0, tail.length - 50);
              }
            }
            if (
              !page.has_more_after ||
              page.last_seq === null ||
              page.last_seq <= cursor
            ) {
              break;
            }
            cursor = page.last_seq;
          }
          return tail;
        };

        const [bot, records] = await Promise.all([
          session?.bot_id ? getBot(session.bot_id) : Promise.resolve(null),
          fetchLatestTailRecords(),
        ]);
        return {
          session,
          bot,
          records,
        };
      },
      getInboxItem: async (inboxId) => {
        const cached = shell.queryClient.getQueryData<InboxItem>(
          queryKeys.inboxItem(inboxId),
        );
        if (cached) return cached;
        try {
          const item = await shell.api.getInboxItem(inboxId, shell.signal);
          shell.queryClient.setQueryData(queryKeys.inboxItem(inboxId), item);
          return item;
        } catch {
          return null;
        }
      },
      getWorkItem: async (itemId) => {
        try {
          return await shell.api.getWorkItem(itemId, shell.signal);
        } catch {
          return null;
        }
      },
      getSwarmMessage: async (swarmId, messageId) => {
        try {
          const res = await shell.api.listSwarmMessages(swarmId, shell.signal);
          return res.items.find((m) => m.id === messageId) ?? null;
        } catch {
          return null;
        }
      },
    };

    const readSuppressWhenFocused = (): boolean => {
      const settings = shell.queryClient.getQueryData<AppSettings>(
        queryKeys.settings(),
      );
      if (settings) return settings.suppress_notifications_while_focused;
      const bootstrap = shell.queryClient.getQueryData<Bootstrap>(
        queryKeys.bootstrap(),
      );
      return bootstrap?.settings.suppress_notifications_while_focused ?? true;
    };

    const notifier = new Notifier({
      shell: notifierShell,
      sink,
      isForeground,
      suppressWhenFocused: readSuppressWhenFocused,
      prefs: () => getPrefsState().notifications,
      health: {
        current: () => getConnectionState().connection.health,
        subscribe: (listener) =>
          subscribeConnection((state, previous) => {
            if (state.connection.health !== previous.connection.health)
              listener(state.connection.health);
          }),
      },
      open: (target) => {
        openNotifyTarget(target);
      },
    });
    notifier.start();
    return () => {
      notifier.stop();
    };
  }, [shell, sink, isForeground]);
  return null;
}
