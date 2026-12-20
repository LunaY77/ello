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
        let session =
          shell.queryClient.getQueryData<Session>(
            queryKeys.session(sessionId),
          ) ?? null;
        if (!session) {
          try {
            session = await shell.api.getSession(sessionId, shell.signal);
            shell.queryClient.setQueryData(
              queryKeys.session(sessionId),
              session,
            );
          } catch {
            session = null;
          }
        }
        const [bot, recordsPage] = await Promise.all([
          session?.bot_id ? getBot(session.bot_id) : Promise.resolve(null),
          shell.api
            .records(sessionId, { limit: 15 }, shell.signal)
            .catch(() => null),
        ]);
        return {
          session,
          bot,
          records: recordsPage?.records,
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
