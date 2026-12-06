import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { useLayoutEffect, useState, type ReactNode } from 'react';

import {
  createNotificationSink,
  IDLE_CREDENTIALS,
  IDLE_SHELL_OPTIONS,
} from './settings-story-data';

import { ConnectionProvider, queryKeys } from '@/features/connection';
import { NotificationSinkContext } from '@/features/notifications';
import type { Bot, HarnessInfo, Project, Worktree } from '@/lib/api';
import type { NotificationPermission } from '@/lib/notify';
import {
  getPrefsState,
  usePrefsStore,
  type NotificationPrefs,
  type SavedConnection,
  type SendKeyMode,
  type TeamFolder,
  type Theme,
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
  projects?: Project[];
  worktrees?: Worktree[];
  connection?: ConnectionView;
  dialog?: Dialog;
  settingsTab?: SettingsTab;
  sendKeyMode?: SendKeyMode;
  theme?: Theme;
  notifications?: NotificationPrefs;
  teamFolders?: TeamFolder[];
  notificationPermission?: NotificationPermission | 'pending';
  /** 需要 `useConnection().boot.kind === 'ready'` 时传入。 */
  savedConnection?: SavedConnection | null;
  children: ReactNode;
}

/** 为设置模块 Story 注入可控的 Store、QueryClient、连接与通知权限上下文。 */
export function SettingsStoryBoundary({
  agents,
  models,
  projects,
  worktrees,
  connection,
  dialog,
  settingsTab,
  sendKeyMode,
  notifications,
  teamFolders,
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
    } else if (agents?.status === 'error') {
      const err = new Error('Simulated bots load failure');
      for (const key of [
        queryKeys.bots({ include_paused: true }),
        queryKeys.bots({}),
      ]) {
        qc.getQueryCache().build(qc, { queryKey: key }).setState({
          status: 'error',
          error: err,
          errorUpdatedAt: Date.now(),
          fetchStatus: 'idle',
        });
      }
    } else if (agents?.status === 'loading') {
      for (const key of [
        queryKeys.bots({ include_paused: true }),
        queryKeys.bots({}),
      ]) {
        qc.getQueryCache().build(qc, { queryKey: key }).setState({
          status: 'pending',
          fetchStatus: 'fetching',
        });
      }
    }

    if (models?.status === 'ready' && models.source) {
      qc.setQueryData(queryKeys.harnesses(), { items: models.source });
    } else if (models?.status === 'error') {
      qc.getQueryCache()
        .build(qc, { queryKey: queryKeys.harnesses() })
        .setState({
          status: 'error',
          error: new Error('Simulated harnesses load failure'),
          errorUpdatedAt: Date.now(),
          fetchStatus: 'idle',
          ...(models.source
            ? {
                data: { items: models.source },
                dataUpdatedAt: Date.now(),
              }
            : {}),
        });
    } else if (models?.status === 'loading') {
      qc.getQueryCache()
        .build(qc, { queryKey: queryKeys.harnesses() })
        .setState({
          status: 'pending',
          fetchStatus: 'fetching',
        });
    }

    if (projects !== undefined) {
      qc.setQueryData(queryKeys.projects({}), {
        pages: [{ items: projects, has_more: false, next_cursor: null }],
        pageParams: [null],
      });
      for (const project of projects) {
        const items = (worktrees ?? []).filter(
          (wt) => wt.project_id === project.id,
        );
        qc.setQueryData(queryKeys.worktrees(project.id), {
          items,
          has_more: false,
          next_cursor: null,
        });
      }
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
    if (teamFolders !== undefined) {
      usePrefsStore.setState({ teamFolders });
    }
    if (sendKeyMode !== undefined) {
      getPrefsState().setSendKeyMode(sendKeyMode);
    }
    if (savedConnection !== undefined) {
      getPrefsState().saveConnection(savedConnection);
    }
  }, [
    dialog,
    settingsTab,
    notifications,
    teamFolders,
    sendKeyMode,
    savedConnection,
  ]);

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
      {agents || models || projects !== undefined ? (
        <QueryClientProvider client={storyQueryClient}>
          {content}
        </QueryClientProvider>
      ) : (
        content
      )}
    </ConnectionProvider>
  );
}
