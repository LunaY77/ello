import { useCallback, useEffect } from 'react';
import { Navigate, useParams, useSearchParams } from 'react-router';

import { paths } from '@/config/paths';
import {
  LiveBotConfigView,
  type BotConfigHeaderTabId,
  type BotProfileTabId,
} from '@/features/bots';
import { navigateWithViewTransition } from '@/lib/navigation';

function resolveRouteProfileTab(
  rawTab: string | null,
  rawSection: string | null,
): BotProfileTabId {
  const tab = (rawTab ?? '').trim().toLowerCase();
  const section = (rawSection ?? '').trim().toLowerCase();
  if (
    tab === 'memory' ||
    tab === 'skills' ||
    section === 'memory' ||
    section === 'soul'
  ) {
    return 'memory';
  }
  if (
    tab === 'permissions' ||
    tab === 'bindings' ||
    tab === 'connectors' ||
    section === 'permissions' ||
    section === 'connectors'
  ) {
    return 'permissions';
  }
  return 'overview';
}

/**
 * 单层「Bot 档案、记忆与技能」专页路由（`/b/:botId`）：
 * - 彻底移除 `/b/:botId?tab=chats` 会话中转厅入口；
 * - 统一以单层三段式导航（`概览与人设 | 记忆与技能 | 权限与绑定`）承载 Bot 全量治理配置。
 */
export default function BotRoute() {
  const { botId = '' } = useParams();
  const [searchParams, setSearchParams] = useSearchParams();
  const rawTab = searchParams.get('tab');
  const rawSection = searchParams.get('section');
  const activeTab = resolveRouteProfileTab(rawTab, rawSection);

  // 规范化查询参数，确保地址栏仅保留单层档案分段标识
  useEffect(() => {
    const normalizedTab = (rawTab ?? '').trim().toLowerCase();
    if (normalizedTab !== 'chats' && normalizedTab !== 'items') return;
    setSearchParams(
      (prev) => {
        const next = new URLSearchParams(prev);
        next.delete('tab');
        return next;
      },
      { replace: true },
    );
  }, [rawTab, setSearchParams]);

  const handleTabChange = useCallback(
    (nextTab: BotConfigHeaderTabId) => {
      const targetTab: BotProfileTabId =
        nextTab === 'memory' || nextTab === 'permissions'
          ? nextTab
          : 'overview';
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          next.delete('section');
          if (targetTab === 'overview') {
            next.delete('tab');
          } else {
            next.set('tab', targetTab);
          }
          return next;
        },
        { replace: true },
      );
    },
    [setSearchParams],
  );

  const handleBotDeleted = useCallback(() => {
    navigateWithViewTransition(paths.root.getHref(), { replace: true });
  }, []);

  if (!botId) {
    return <Navigate to={paths.root.getHref()} replace />;
  }

  const normalizedSection = (rawSection ?? '').trim().toLowerCase();
  const initialMemoryItem =
    normalizedSection === 'soul'
      ? 'soul'
      : activeTab === 'memory'
        ? 'index'
        : undefined;

  return (
    <div
      data-testid="bot-overview-page"
      className="flex h-full min-h-0 flex-1 flex-col overflow-hidden bg-floor"
    >
      <LiveBotConfigView
        key={botId}
        botId={botId}
        activeHeaderTab={activeTab}
        onHeaderTabChange={handleTabChange}
        initialMemoryItem={initialMemoryItem}
        onDeleted={handleBotDeleted}
      />
    </div>
  );
}
