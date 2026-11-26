import { lazy, Suspense, useEffect, useState } from 'react';
import { createHashRouter, Navigate } from 'react-router';
import { RouterProvider } from 'react-router/dom';

import RootRoute from './routes/Root';

import { paths } from '@/config/paths';
import { followHistoryIndex, installHistoryIndex } from '@/lib/history-index';
import { registerNavigator } from '@/lib/navigation';

const ActivityRoute = lazy(() => import('./routes/Activity'));
const ApprovalsRoute = lazy(() => import('./routes/Approvals'));
const IndexRoute = lazy(() => import('./routes/Index'));
const MemoryRoute = lazy(() => import('./routes/Memory'));
const MemoryNewRoute = lazy(() => import('./routes/MemoryNew'));
const MemoryTopicRoute = lazy(() => import('./routes/MemoryTopic'));
const SessionRoute = lazy(() => import('./routes/Session'));

function withSuspense(element: React.ReactNode) {
  return <Suspense fallback={null}>{element}</Suspense>;
}

/** hash 路由：桌面版经 Tauri 的自定义协议加载，Web 版是静态文件，都不依赖服务端路由。 */
function createAppRouter() {
  // 要先于路由器登记自己的 popstate 监听。
  installHistoryIndex();
  return createHashRouter([
    {
      path: paths.root.path,
      element: <RootRoute />,
      children: [
        { index: true, element: withSuspense(<IndexRoute />) },
        { path: paths.session.path, element: withSuspense(<SessionRoute />) },
        {
          path: paths.activity.path,
          element: <Navigate to={paths.activity.getHref()} replace />,
        },
        {
          path: paths.activity.tabPath,
          element: withSuspense(<ActivityRoute />),
        },
        {
          path: paths.memory.path,
          element: <Navigate to={paths.memory.getHref()} replace />,
        },
        {
          path: paths.memory.newPath,
          element: withSuspense(<MemoryNewRoute />),
        },
        {
          path: paths.memory.topicPath,
          element: withSuspense(<MemoryTopicRoute />),
        },
        { path: paths.memory.tabPath, element: withSuspense(<MemoryRoute />) },
        {
          path: paths.approvals.path,
          element: withSuspense(<ApprovalsRoute />),
        },
      ],
    },
    { path: '*', element: <Navigate to={paths.root.getHref()} replace /> },
  ]);
}

export function AppRouter() {
  const [router] = useState(createAppRouter);
  // React 之外的代码（快捷键）经 lib/navigation 导航。
  useEffect(
    () => registerNavigator((to, options) => void router.navigate(to, options)),
    [router],
  );
  // 地址栏里改哈希的条目补上序号，才能像侧栏跳转一样被拦下确认。
  useEffect(() => followHistoryIndex(router), [router]);
  // 不用 transition 包导航：否则切换会话的渲染可能被推迟，旧会话的视图（和它的输入框）
  // 还挂着，这时的输入会写进旧会话的草稿。
  return <RouterProvider router={router} useTransitions={false} />;
}
