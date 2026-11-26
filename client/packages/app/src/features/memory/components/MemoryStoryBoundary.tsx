import { useEffect, useLayoutEffect, useState, type ReactNode } from 'react';
import {
  createMemoryRouter,
  UNSAFE_DataRouterContext,
  UNSAFE_DataRouterStateContext,
} from 'react-router';

import { IDLE_CREDENTIALS, IDLE_SHELL_OPTIONS } from './memory-story-data';

import { ConnectionProvider } from '@/features/connection';
import { useShellStore, type ShellStore } from '@/store/shell';

type ShellPatch = {
  memory?: Partial<ShellStore['memory']>;
  timers?: ShellStore['activity']['timers'];
};

/** 隔离外壳轮询并同步注入 memory / timers 状态，供记忆相关 Story 使用。 */
export function MemoryStoryBoundary({
  patch,
  children,
}: {
  patch?: ShellPatch;
  children: ReactNode;
}) {
  useLayoutEffect(() => {
    if (!patch) return;
    useShellStore.setState((state) => ({
      memory: patch.memory
        ? { ...state.memory, ...patch.memory }
        : state.memory,
      activity: patch.timers
        ? { ...state.activity, timers: patch.timers }
        : state.activity,
    }));
  }, [patch]);

  return (
    <ConnectionProvider
      credentials={IDLE_CREDENTIALS}
      shellOptions={IDLE_SHELL_OPTIONS}
    >
      {children}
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
