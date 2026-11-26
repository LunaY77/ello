import { Navigate, useParams } from 'react-router';

import { isActivityTab, paths } from '@/config/paths';
import { ActivityView } from '@/features/activity';

/** 活动；未知的页回到任务。 */
export default function ActivityRoute() {
  const { tab } = useParams();
  if (!isActivityTab(tab))
    return <Navigate to={paths.activity.getHref()} replace />;
  return <ActivityView tab={tab} />;
}
