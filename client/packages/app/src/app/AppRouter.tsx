import { useEffect, useState } from 'react';
import { createHashRouter, Navigate } from 'react-router';
import { RouterProvider } from 'react-router/dom';

import IndexRoute from './routes/Index';
import RootRoute from './routes/Root';
import SessionRoute from './routes/Session';

import { paths } from '@/config/paths';
import { registerNavigator } from '@/lib/navigation';

/** hash 路由：桌面版经 Tauri 的自定义协议加载，Web 版是静态文件，都不依赖服务端路由。 */
function createAppRouter() {
  return createHashRouter([
    {
      path: paths.root.path,
      element: <RootRoute />,
      children: [
        { index: true, element: <IndexRoute /> },
        { path: paths.session.path, element: <SessionRoute /> },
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
  return <RouterProvider router={router} />;
}
