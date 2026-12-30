import { Navigate } from 'react-router';

import { paths } from '@/config/paths';

/** `/mission-control` 兼容路由：统一重定向至唯一全局指挥舞台 `/`。 */
export default function MissionControlRoute() {
  return <Navigate to={paths.root.getHref()} replace />;
}
