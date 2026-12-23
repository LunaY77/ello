import { useCallback } from 'react';

import { paths } from '@/config/paths';
import { LiveAllBotsCanvas } from '@/features/home';
import { navigateBot, navigateWithViewTransition } from '@/lib/navigation';

/** 首页（`/`）：所有 Bot 总览画布。 */
export default function IndexRoute() {
  const handleOpenBot = useCallback((botId: string) => {
    navigateBot(botId, { viewTransition: true });
  }, []);

  const handleOpenSession = useCallback((sessionId: string) => {
    navigateWithViewTransition(paths.session.getHref(sessionId));
  }, []);

  return (
    <div className="flex h-full min-h-0 flex-1 flex-col overflow-y-auto bg-floor">
      <LiveAllBotsCanvas
        onOpenBot={handleOpenBot}
        onOpenSession={handleOpenSession}
      />
    </div>
  );
}
