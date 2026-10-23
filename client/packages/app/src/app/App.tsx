import { AppProvider } from './AppProvider';
import { AppRouter } from './AppRouter';

import type { ConnectionEnv } from '@/features/connection';

/** env 在 React 之外创建一次（StrictMode 会重复调用 state 初始化函数，连接不能建两次）。 */
export function App({ env }: { env: ConnectionEnv }) {
  return (
    <AppProvider env={env}>
      <AppRouter />
    </AppProvider>
  );
}
