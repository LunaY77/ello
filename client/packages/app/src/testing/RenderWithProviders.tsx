import {
  render,
  type RenderOptions,
  type RenderResult,
} from '@testing-library/react';
import { useState, type ReactElement, type ReactNode } from 'react';
import { createMemoryRouter, RouterProvider } from 'react-router';

import { FakeBackend } from './fake-backend';
import { ManualSleep, ManualVisibility } from './manual-time';

import { TooltipProvider } from '@/components/ui/tooltip';
import {
  ConnectionGate,
  ConnectionProvider,
  type Credentials,
  type ShellOptions,
} from '@/features/connection';
import { getPrefsState, type SavedConnection } from '@/store/prefs';

export const TEST_BASE_URL = 'http://127.0.0.1:8765';

/** 一套测试用的外壳：内存假后端、手动推进的时间与可见性、内存里的 token。 */
export interface TestShell {
  backend: FakeBackend;
  sleep: ManualSleep;
  visibility: ManualVisibility;
  credentials: Credentials & { tokens: Map<string, string> };
  shellOptions: ShellOptions;
}

let uuidCounter = 0;

export function createTestShell(backend = new FakeBackend()): TestShell {
  const sleep = new ManualSleep();
  const visibility = new ManualVisibility();
  const tokens = new Map<string, string>();
  const credentials = {
    tokens,
    localAvailable: true,
    load: (connection: SavedConnection) =>
      Promise.resolve(
        connection.source === 'local'
          ? backend.token
          : (tokens.get(connection.baseUrl) ?? null),
      ),
    save: (connection: SavedConnection, token: string) => {
      tokens.set(connection.baseUrl, token);
      return Promise.resolve();
    },
    clear: (connection: SavedConnection) => {
      tokens.delete(connection.baseUrl);
      return Promise.resolve();
    },
  };
  return {
    backend,
    sleep,
    visibility,
    credentials,
    shellOptions: {
      fetch: backend.fetch,
      sleep: sleep.sleep,
      visibility,
      wait: 25,
      // 缺省不定时重读健康信息：它会多出一个挂着的 sleep；要测的用例自己打开。
      healthRefresh: 0,
      uuid: () =>
        `00000000-0000-4000-8000-${(++uuidCounter).toString(16).padStart(12, '0')}`,
    },
  };
}

type Options = Omit<RenderOptions, 'wrapper'> & {
  route?: string;
  shell?: TestShell;
  /** 启动时已保存的连接；缺省是“这台 Mac 上的 Ello”。null 表示还没连接过。 */
  connection?: SavedConnection | null;
  /** 套上 ConnectionGate：连上之前显示连接页与状态页。 */
  gate?: boolean;
};

/** 测试中的 Provider：内存路由、接假后端的外壳连接与 tooltip。 */
export function renderWithProviders(
  ui: ReactElement,
  options: Options = {},
): RenderResult & { shell: TestShell } {
  const {
    route = '/',
    shell = createTestShell(),
    connection = { source: 'local', baseUrl: TEST_BASE_URL },
    gate = false,
    ...rest
  } = options;
  getPrefsState().saveConnection(connection);
  const Wrapper = ({ children }: { children: ReactNode }) => {
    // 数据路由：`useBlocker`（离开时确认）只在数据路由里可用。
    const [router] = useState(() =>
      createMemoryRouter(
        [
          {
            path: '*',
            element: (
              <TooltipProvider>
                <ConnectionProvider
                  credentials={shell.credentials}
                  shellOptions={shell.shellOptions}
                >
                  {gate ? (
                    <ConnectionGate>{children}</ConnectionGate>
                  ) : (
                    children
                  )}
                </ConnectionProvider>
              </TooltipProvider>
            ),
          },
        ],
        { initialEntries: [route] },
      ),
    );
    return <RouterProvider router={router} />;
  };
  return { ...render(ui, { wrapper: Wrapper, ...rest }), shell };
}
