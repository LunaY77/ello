import { useCallback } from 'react';
import { Navigate, useParams, useSearchParams } from 'react-router';

import { paths } from '@/config/paths';
import {
  LiveBotOverviewPage,
  parseBotOverviewTab,
  type BotOverviewTab,
} from '@/features/sessions';
import { navigateWithViewTransition } from '@/lib/navigation';

/** 单 Bot 概览页（`/b/:botId`，支持 `?tab=chats|items|about` 双向查询参数同步）。 */
export default function BotRoute() {
  const { botId = '' } = useParams();
  const [searchParams, setSearchParams] = useSearchParams();
  const activeTab = parseBotOverviewTab(searchParams.get('tab'));

  const handleTabChange = useCallback(
    (nextTab: BotOverviewTab) => {
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          if (nextTab === 'chats') {
            next.delete('tab');
          } else {
            next.set('tab', nextTab);
          }
          return next;
        },
        { replace: true },
      );
    },
    [setSearchParams],
  );

  const handleOpenSession = useCallback((sessionId: string) => {
    navigateWithViewTransition(paths.session.getHref(sessionId));
  }, []);

  const handleBotDeleted = useCallback(() => {
    navigateWithViewTransition(paths.root.getHref(), { replace: true });
  }, []);

  if (!botId) {
    return <Navigate to={paths.root.getHref()} replace />;
  }

  return (
    <div className="flex h-full min-h-0 flex-1 flex-col overflow-y-auto bg-floor">
      <LiveBotOverviewPage
        botId={botId}
        activeTab={activeTab}
        onTabChange={handleTabChange}
        onOpenSession={handleOpenSession}
        onBotDeleted={handleBotDeleted}
      />
    </div>
  );
}
