import { Navigate } from 'react-router';

import { routeHref } from '@/config/paths';
import { useConnectionEntries } from '@/features/connection';
import { getPrefsState } from '@/store/prefs';

/** 空路由：打开第一个连接上次访问的会话，没有就进入它的草稿。 */
export default function IndexRoute() {
  const first = useConnectionEntries()[0];
  if (!first) return null;
  return (
    <Navigate
      to={routeHref(first.id, getPrefsState().lastSession[first.id] ?? null)}
      replace
    />
  );
}
