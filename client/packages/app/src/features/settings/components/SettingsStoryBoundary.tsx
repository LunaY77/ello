import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { useLayoutEffect, useState, type ReactNode } from 'react';

import {
  createNotificationSink,
  IDLE_CREDENTIALS,
  IDLE_SHELL_OPTIONS,
} from './settings-story-data';

import { ConnectionProvider, queryKeys } from '@/features/connection';
import { NotificationSinkContext } from '@/features/notifications';
import type { Bot, HarnessInfo } from '@/lib/api';
import type { NotificationPermission } from '@/lib/notify';
import {
  getPrefsState,
  usePrefsStore,
  type NotificationPrefs,
  type SavedConnection,
} from '@/store/prefs';
import { useShellStore, type ConnectionView } from '@/store/shell';
import { useUiStore, type Dialog, type SettingsTab } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import { createTestShell } from '@/testing/RenderWithProviders';

interface StoryAgents {
  status: 'loading' | 'ready' | 'error';
  byName: Record<string, Bot>;
}

interface StoryModels {
  status: 'loading' | 'ready' | 'error';
  source: HarnessInfo[] | null;
}

interface SettingsStoryProps {
  agents?: StoryAgents;
  models?: StoryModels;
  connection?: ConnectionView;
  dialog?: Dialog;
  settingsTab?: SettingsTab;
  notifications?: NotificationPrefs;
  notificationPermission?: NotificationPermission | 'pending';
  /** 需要 `useConnection().boot.kind === 'ready'` 时传入。 */
  savedConnection?: SavedConnection | null;
  children: ReactNode;
}

/** 为设置模块 Story 注入可控的 Store、QueryClient、连接与通知权限上下文（纯 v2 契约）。 */
export function SettingsStoryBoundary({
  agents,
  models,
  connection,
  dialog,
  settingsTab,
  notifications,
  notificationPermission = 'granted',
  savedConnection,
  children,
}: SettingsStoryProps) {
  const [liveShell] = useState(() => {
    if (savedConnection === undefined) return null;
    const shell = createTestShell(new FakeBackend());
    if (savedConnection?.source === 'manual') {
      shell.credentials.tokens.set(
        savedConnection.baseUrl,
        shell.backend.token,
      );
    }
    return shell;
  });

  const [storyQueryClient] = useState(() => {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    if (agents?.status === 'ready') {
      const items = Object.values(agents.byName);
      qc.setQueryData(queryKeys.bots({ include_paused: true }), {
        pages: [{ items, has_more: false, next_cursor: null }],
        pageParams: [null],
      });
      qc.setQueryData(queryKeys.bots({}), {
        pages: [{ items, has_more: false, next_cursor: null }],
        pageParams: [null],
      });
    }
    if (models?.status === 'ready' && models.source) {
      qc.setQueryData(queryKeys.harnesses(), { items: models.source });
    }
    return qc;
  });

  const [sink] = useState(() =>
    notificationPermission === 'pending'
      ? {
          permission: () =>
            new Promise<NotificationPermission>(() => undefined),
          request: () => new Promise<NotificationPermission>(() => undefined),
          show: () => Promise.resolve(),
        }
      : createNotificationSink(notificationPermission),
  );

  useLayoutEffect(() => {
    if (connection) {
      useShellStore.setState({ connection });
      const unsubscribe = useShellStore.subscribe((state) => {
        if (state.connection !== connection) {
          useShellStore.setState({ connection });
        }
      });
      return unsubscribe;
    }
    return undefined;
  }, [connection]);

  useLayoutEffect(() => {
    if (dialog !== undefined) {
      useUiStore.setState({ dialog });
    }
    if (settingsTab !== undefined) {
      useUiStore.setState({ settingsTab });
    }
    if (notifications !== undefined) {
      usePrefsStore.setState({ notifications });
    }
    if (savedConnection !== undefined) {
      getPrefsState().saveConnection(savedConnection);
    }
  }, [dialog, settingsTab, notifications, savedConnection]);

  const content = (
    <NotificationSinkContext.Provider value={sink}>
      {children}
    </NotificationSinkContext.Provider>
  );

  return (
    <ConnectionProvider
      credentials={liveShell ? liveShell.credentials : IDLE_CREDENTIALS}
      shellOptions={liveShell ? liveShell.shellOptions : IDLE_SHELL_OPTIONS}
    >
      {agents || models ? (
        <QueryClientProvider client={storyQueryClient}>
          {content}
        </QueryClientProvider>
      ) : (
        content
      )}
    </ConnectionProvider>
  );
}
