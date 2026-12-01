import { useParams } from 'react-router';

import { SessionView } from '@/features/session';

export default function BotRoute() {
  const { botId = '' } = useParams();
  const sessionId = `home-${botId}`;
  return <SessionView key={sessionId} sessionId={sessionId} />;
}
