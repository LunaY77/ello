import { useParams } from 'react-router';

import { SessionView } from '@/features/session';

export default function SessionRoute() {
  const { sessionId = '' } = useParams();
  // key：切换会话时重建视图（滚动位置、输入框焦点）。
  return <SessionView key={sessionId} sessionId={sessionId} />;
}
