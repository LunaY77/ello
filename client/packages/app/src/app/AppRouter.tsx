import { useEffect, useState } from 'react';
import { createHashRouter, Navigate } from 'react-router';
import { RouterProvider } from 'react-router/dom';

import DraftRoute from './routes/Draft';
import IndexRoute from './routes/Index';
import LoginRoute from './routes/Login';
import RootRoute from './routes/Root';
import SessionRoute from './routes/Session';

import { paths } from '@/config/paths';
import { registerNavigator } from '@/lib/navigation';

/** hash 路由：桌面版经 Tauri 的自定义协议加载，Web 版由 Server 同源提供静态文件，都不依赖服务端路由。 */
function createAppRouter() {
  return createHashRouter([
    {
      path: paths.root.path,
      element: <RootRoute />,
      children: [
        { index: true, element: <IndexRoute /> },
        { path: paths.connection.path, element: <DraftRoute /> },
        { path: paths.session.path, element: <SessionRoute /> },
      ],
    },
    { path: paths.login.path, element: <LoginRoute /> },
    { path: '*', element: <Navigate to={paths.root.getHref()} replace /> },
  ]);
}

export function AppRouter() {
  const [router] = useState(createAppRouter);
  // React 之外的代码（命令宿主、快捷键）经 lib/navigation 导航。
  useEffect(
    () => registerNavigator((to, options) => void router.navigate(to, options)),
    [router],
  );
  return <RouterProvider router={router} />;
}
