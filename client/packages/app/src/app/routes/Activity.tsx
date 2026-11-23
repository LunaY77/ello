import { Navigate, useParams } from 'react-router';

import { isActivityTab, paths } from '@/config/paths';
import { ActivityView } from '@/features/activity';

/** 进行中的事；未知的页回到运行。 */
export default function ActivityRoute() {
  const { tab } = useParams();
  if (!isActivityTab(tab))
    return <Navigate to={paths.activity.getHref()} replace />;
  return <ActivityView tab={tab} />;
}
