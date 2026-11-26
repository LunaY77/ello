import { useLayoutEffect, useState, type ReactNode } from 'react';

import {
  createNotificationSink,
  IDLE_CREDENTIALS,
  IDLE_SHELL_OPTIONS,
} from './settings-story-data';

import { ConnectionProvider } from '@/features/connection';
import { NotificationSinkContext } from '@/features/notifications';
import type { NotificationPermission } from '@/lib/notify';
import {
  getPrefsState,
  usePrefsStore,
  type NotificationPrefs,
  type SavedConnection,
} from '@/store/prefs';
import { useShellStore, type ShellStore } from '@/store/shell';
import { useUiStore, type Dialog, type SettingsTab } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import { createTestShell } from '@/testing/RenderWithProviders';

interface SettingsStoryProps {
  agents?: ShellStore['agents'];
  models?: ShellStore['models'];
  connection?: ShellStore['connection'];
  dialog?: Dialog;
  settingsTab?: SettingsTab;
  notifications?: NotificationPrefs;
  notificationPermission?: NotificationPermission | 'pending';
  /** 需要 `useConnection().boot.kind === 'ready'` 时传入。 */
  savedConnection?: SavedConnection | null;
  children: ReactNode;
}

/** 为设置模块 Story 注入可控的 Store、连接与通知权限上下文。 */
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
    if (agents) useShellStore.setState({ agents });
    if (models) useShellStore.setState({ models });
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
  }, [agents, models, connection]);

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

  return (
    <ConnectionProvider
      credentials={liveShell ? liveShell.credentials : IDLE_CREDENTIALS}
      shellOptions={liveShell ? liveShell.shellOptions : IDLE_SHELL_OPTIONS}
    >
      <NotificationSinkContext.Provider value={sink}>
        {children}
      </NotificationSinkContext.Provider>
    </ConnectionProvider>
  );
}
