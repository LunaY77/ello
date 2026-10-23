import { Navigate } from 'react-router';

import { paths } from '@/config/paths';
import { LoginForm, useConnectionEntries } from '@/features/connection';
import { useConnectionView } from '@/store/connections';

/** Web 版登录页：连接成功后回到上次的会话或草稿。 */
export default function LoginRoute() {
  const entry = useConnectionEntries()[0];
  const connected = useConnectionView(
    entry?.id ?? '',
    (state) => state?.connection.status === 'connected',
  );
  if (connected) return <Navigate to={paths.root.getHref()} replace />;
  return <LoginForm />;
}
