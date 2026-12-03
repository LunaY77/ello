import { useParams } from 'react-router';

import { Skeleton } from '@/components/ui/skeleton';
import { useBotDetail, useSessions } from '@/features/connection';
import { NewSessionView, SessionView } from '@/features/session';

export default function BotRoute() {
  const { botId = '' } = useParams();
  const botQuery = useBotDetail(botId || null);
  const sessionsQuery = useSessions(
    botId ? { bot_id: botId, session_kind: 'home', limit: 5 } : {},
  );
  const sessionId =
    botQuery.data?.home_session_id ??
    sessionsQuery.sessions.find((s) => s.bot_id === botId)?.id ??
    null;

  if (sessionId) {
    return <SessionView key={sessionId} sessionId={sessionId} />;
  }
  if (botQuery.isPending || sessionsQuery.isPending) {
    return (
      <div className="grid content-start gap-2.5 p-6" aria-busy="true">
        <Skeleton className="h-5 w-44 animate-shimmer bg-muted" />
        <Skeleton className="h-4 w-72 animate-shimmer bg-muted" />
      </div>
    );
  }
  return <NewSessionView />;
}
