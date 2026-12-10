import { Navigate, useParams } from 'react-router';

import { paths } from '@/config/paths';
import { BotGroupRoomView } from '@/features/sessions';

export default function GroupRoute() {
  const { groupId } = useParams<{ groupId: string }>();
  if (!groupId) {
    return <Navigate to={paths.root.getHref()} replace />;
  }
  return <BotGroupRoomView groupId={groupId} />;
}
