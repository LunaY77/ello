import { lazy, Suspense, useEffect, useState } from 'react';
import { createHashRouter, Navigate } from 'react-router';
import { RouterProvider } from 'react-router/dom';

import RootRoute from './routes/Root';

import { paths } from '@/config/paths';
import { followHistoryIndex, installHistoryIndex } from '@/lib/history-index';
import { registerNavigator } from '@/lib/navigation';

const IndexRoute = lazy(() => import('./routes/Index'));
const NewChatRoute = lazy(() => import('./routes/NewChat'));
const SessionRoute = lazy(() => import('./routes/Session'));
const BotRoute = lazy(() => import('./routes/Bot'));
const GroupRoute = lazy(() => import('./routes/Group'));
const MissionControlRoute = lazy(() => import('./routes/MissionControl'));
const WorkflowsRoute = lazy(() => import('./routes/Workflows'));
const ConnectorsRoute = lazy(() => import('./routes/Connectors'));
const SettingsRoute = lazy(() => import('./routes/Settings'));

function withSuspense(element: React.ReactNode) {
  return <Suspense fallback={null}>{element}</Suspense>;
}

/** hash 路由：桌面版（Electron）与 Web 静态部署均不依赖服务端路由。 */
function createAppRouter() {
  installHistoryIndex();
  return createHashRouter([
    {
      path: paths.root.path,
      element: <RootRoute />,
      children: [
        { index: true, element: withSuspense(<IndexRoute />) },
        { path: paths.newChat.path, element: withSuspense(<NewChatRoute />) },
        { path: paths.bot.path, element: withSuspense(<BotRoute />) },
        { path: paths.group.path, element: withSuspense(<GroupRoute />) },
        { path: paths.session.path, element: withSuspense(<SessionRoute />) },
        {
          path: paths.missionControl.path,
          element: withSuspense(<MissionControlRoute />),
        },
        {
          path: paths.workflows.path,
          element: withSuspense(<WorkflowsRoute />),
        },
        {
          path: paths.connectors.path,
          element: withSuspense(<ConnectorsRoute />),
        },
        {
          path: paths.settings.path,
          element: withSuspense(<SettingsRoute />),
        },
      ],
    },
    { path: '*', element: <Navigate to={paths.root.getHref()} replace /> },
  ]);
}

export function AppRouter() {
  const [router] = useState(createAppRouter);
  useEffect(
    () => registerNavigator((to, options) => void router.navigate(to, options)),
    [router],
  );
  useEffect(() => followHistoryIndex(router), [router]);
  return <RouterProvider router={router} useTransitions={false} />;
}
