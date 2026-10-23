import {
  render,
  type RenderOptions,
  type RenderResult,
} from '@testing-library/react';
import type { ReactElement, ReactNode } from 'react';
import { MemoryRouter } from 'react-router';

import { FakeServer } from './fake-server';

import { TooltipProvider } from '@/components/ui/tooltip';
import {
  ConnectionProvider,
  ConnectionRegistry,
  type ConnectionEnv,
} from '@/features/connection';

type Options = Omit<RenderOptions, 'wrapper'> & {
  route?: string;
  env?: ConnectionEnv;
};

/** 测试中的 Provider：内存路由、连接注册表（缺省为一个接 FakeServer 的 local 连接）与 tooltip。 */
export function renderWithProviders(
  ui: ReactElement,
  options: Options = {},
): RenderResult & { env: ConnectionEnv } {
  const { route = '/', env = createTestEnv().env, ...rest } = options;
  const Wrapper = ({ children }: { children: ReactNode }) => (
    <MemoryRouter initialEntries={[route]}>
      <ConnectionProvider env={env}>
        <TooltipProvider>{children}</TooltipProvider>
      </ConnectionProvider>
    </MemoryRouter>
  );
  return { ...render(ui, { wrapper: Wrapper, ...rest }), env };
}

/** 一个 local 连接，传输为 FakeServer；尚未连接（openLiveSession 或 connectAll 建立连接）。 */
export function createTestEnv(server = new FakeServer()): {
  env: ConnectionEnv;
  server: FakeServer;
} {
  const registry = new ConnectionRegistry([
    { id: 'local', label: '本机', kind: 'local', connector: server.connector },
  ]);
  return { env: { registry }, server };
}
