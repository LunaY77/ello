import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { useEffect, useState, type ReactNode } from 'react';
import {
  createMemoryRouter,
  UNSAFE_DataRouterContext,
  UNSAFE_DataRouterStateContext,
} from 'react-router';

import { IDLE_CREDENTIALS, IDLE_SHELL_OPTIONS } from './memory-story-data';

import { ConnectionProvider, queryKeys } from '@/features/connection';
import type {
  DreamRun,
  Instructions,
  MemoryProblem,
  MemoryTopic,
  MemoryTopicSummary,
  Timer,
} from '@/lib/api';
import type { ErrorView } from '@/lib/errors';

interface StoryMemoryPatch {
  list?: {
    status: 'loading' | 'ready' | 'error';
    topics: MemoryTopicSummary[];
    problems: MemoryProblem[];
    error: ErrorView | null;
  };
  topics?: Record<
    string,
    {
      status: 'loading' | 'ready' | 'missing' | 'error';
      topic: MemoryTopic | null;
      error: ErrorView | null;
    }
  >;
  instructions?: {
    status: 'loading' | 'ready' | 'error';
    files: Instructions | null;
    error: ErrorView | null;
  };
  dream?: {
    timerId?: number | null;
    status: 'loading' | 'ready' | 'error';
    runs: DreamRun[];
    error: ErrorView | null;
  };
}

type ShellPatch = {
  memory?: StoryMemoryPatch;
  timers?: {
    status: 'loading' | 'ready' | 'error';
    items: Timer[];
    nextCursor?: string | null;
    loadingMore?: boolean;
    error?: ErrorView | null;
  };
};

/** 隔离服务轮询并同步注入 QueryClient 缓存，供记忆相关 Story 使用。 */
export function MemoryStoryBoundary({
  patch,
  children,
}: {
  patch?: ShellPatch;
  children: ReactNode;
}) {
  const [storyClient] = useState(() => {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    if (patch?.memory?.list?.status === 'ready') {
      qc.setQueryData(queryKeys.memoryList(), {
        topics: patch.memory.list.topics,
        problems: patch.memory.list.problems,
      });
    }
    if (patch?.memory?.topics) {
      for (const [name, entry] of Object.entries(patch.memory.topics)) {
        if (entry.status === 'ready' && entry.topic) {
          qc.setQueryData(queryKeys.memoryTopic(name), entry.topic);
        }
      }
    }
    if (patch?.memory?.instructions?.status === 'ready') {
      qc.setQueryData(
        queryKeys.instructions(),
        patch.memory.instructions.files,
      );
    }
    if (patch?.memory?.dream?.status === 'ready') {
      qc.setQueryData(queryKeys.dreamRuns(), {
        items: patch.memory.dream.runs,
        next_cursor: null,
      });
    }
    if (patch?.timers?.status === 'ready') {
      qc.setQueryData(queryKeys.timers({ status: 'active,paused' }), {
        items: patch.timers.items,
        next_cursor: null,
      });
    }
    return qc;
  });

  return (
    <ConnectionProvider
      credentials={IDLE_CREDENTIALS}
      shellOptions={IDLE_SHELL_OPTIONS}
    >
      <QueryClientProvider client={storyClient}>{children}</QueryClientProvider>
    </ConnectionProvider>
  );
}

/** 为使用 `useLeaveGuard`（依赖 `useBlocker`）的组件提供数据路由上下文，避免与全局 MemoryRouter 冲突。 */
export function MemoryDataRouter({ children }: { children: ReactNode }) {
  const [router] = useState(() =>
    createMemoryRouter([{ path: '*', element: null }]),
  );
  const [routerState, setRouterState] = useState(router.state);

  useEffect(() => router.subscribe(setRouterState), [router]);

  return (
    <UNSAFE_DataRouterContext.Provider
      value={{
        router,
        navigator: {
          createHref: (to) =>
            typeof to === 'string' ? to : (to.pathname ?? '/'),
          go: (delta) => {
            void router.navigate(delta);
          },
          push: (to, state) => {
            void router.navigate(to, { state });
          },
          replace: (to, state) => {
            void router.navigate(to, { replace: true, state });
          },
        },
        static: false,
        basename: '/',
      }}
    >
      <UNSAFE_DataRouterStateContext.Provider value={routerState}>
        {children}
      </UNSAFE_DataRouterStateContext.Provider>
    </UNSAFE_DataRouterContext.Provider>
  );
}
