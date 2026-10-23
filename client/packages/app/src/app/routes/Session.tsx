import { useParams } from 'react-router';

import { ConnectionBanner, useConnectionEntry } from '@/features/connection';
import { SessionView } from '@/features/session';

export default function SessionRoute() {
  const { connectionId, sessionId } = useParams();
  const entry = useConnectionEntry(connectionId);
  if (!entry || !sessionId) return null;
  // key：切换会话时重建视图（退订旧会话、订阅新会话）。
  return (
    <SessionView
      key={`${entry.id}/${sessionId}`}
      entry={entry}
      sessionId={sessionId}
      banner={<ConnectionBanner entry={entry} />}
    />
  );
}
