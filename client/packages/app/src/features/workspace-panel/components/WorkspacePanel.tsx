import { useEffect, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';

import { BotInfoPanel } from './BotInfoPanel';
import { BrowserTab } from './BrowserTab';
import { ForkThreadTab } from './ForkThreadTab';
import { NewTabLauncher } from './NewTabLauncher';
import { PrTab } from './PrTab';
import { SoulCard } from './SoulCard';
import { TerminalTab } from './TerminalTab';
import { WorkspaceTabBar } from './WorkspaceTabBar';

import { useTopChromeSlots } from '@/components/layouts';
import {
  useBootstrap,
  useSession,
  useWorktreeGitDiff,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { usePrefsStore } from '@/store/prefs';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

export interface WorkspacePanelProps {
  botId: string | null;
  sessionId: string | null;
  renderCodeTab?: (file: string) => ReactNode;
  renderDiffTab?: () => ReactNode;
}

export function WorkspacePanel({
  botId,
  sessionId,
  renderCodeTab,
  renderDiffTab,
}: WorkspacePanelProps) {
  const { t } = useI18n();
  const { data: bootstrap } = useBootstrap();
  const { data: session } = useSession(sessionId);
  const effectiveWorktreeId = session?.worktree_id ?? null;
  const diffQuery = useWorktreeGitDiff(
    effectiveWorktreeId,
    { include_hunks: false },
    Boolean(effectiveWorktreeId),
  );

  const rpTabs = useUiStore((s) => s.rpTabs);
  const activeTab = useUiStore((s) => s.activeTab);
  const setActiveTab = useUiStore((s) => s.setActiveTab);
  const openPanelTab = useUiStore((s) => s.openPanelTab);
  const closePanelTab = useUiStore((s) => s.closePanelTab);
  const reorderRpTabs = useUiStore((s) => s.reorderRpTabs);
  const openLauncher = useUiStore((s) => s.openLauncher);
  const browserNavRequest = useUiStore((s) => s.browserNavRequest);

  const maximized = useUiStore((s) => s.rpMax);
  const toggleRightPanel = usePrefsStore((s) => s.toggleRightPanel);
  const toggleRightPanelMaximized = useUiStore((s) => s.toggleRpMax);
  const { rightHeaderSlot, isBotsRoute, narrow } = useTopChromeSlots();
  const usePortalHeader = Boolean(isBotsRoute && !narrow && rightHeaderSlot);

  const [browserUrl, setBrowserUrl] = useState('http://localhost:5173');

  useEffect(() => {
    if (!browserNavRequest) return;
    setBrowserUrl(browserNavRequest.url);
  }, [browserNavRequest]);

  const hasPinnedInfo = Boolean(botId);
  const isKnownDynamic = rpTabs.some((tab) => tab.id === activeTab);
  const isValidActive =
    activeTab === 'launcher' ||
    (activeTab === 'info' && hasPinnedInfo) ||
    isKnownDynamic;

  const effectiveActiveTab = isValidActive
    ? activeTab
    : hasPinnedInfo
      ? 'info'
      : (rpTabs[0]?.id ?? 'launcher');

  const activeObj = rpTabs.find((tab) => tab.id === effectiveActiveTab) ?? null;
  const diffsCount = diffQuery.data?.total_files ?? 0;

  const handleOpenBrowserUrl = (nextUrl: string) => {
    setBrowserUrl(nextUrl);
    openPanelTab({ id: 'browser', kind: 'browser' });
  };

  const renderBody = (): ReactNode => {
    if (effectiveActiveTab === 'info' && botId) {
      return <BotInfoPanel botId={botId} />;
    }
    if (effectiveActiveTab === 'launcher') {
      return (
        <NewTabLauncher
          botId={botId}
          worktreeId={effectiveWorktreeId}
          browserUrl={browserUrl}
          onOpenBrowserUrl={handleOpenBrowserUrl}
        />
      );
    }
    if (!activeObj) {
      return (
        <NewTabLauncher
          botId={botId}
          worktreeId={effectiveWorktreeId}
          browserUrl={browserUrl}
          onOpenBrowserUrl={handleOpenBrowserUrl}
        />
      );
    }
    switch (activeObj.kind) {
      case 'code': {
        const filePath = activeObj.file ?? 'README.md';
        if (renderCodeTab) return renderCodeTab(filePath);
        return (
          <div className="h-full overflow-auto p-4 font-mono text-xs text-foreground">
            <div className="mb-2 text-muted-foreground">{filePath}</div>
          </div>
        );
      }
      case 'diff': {
        if (renderDiffTab) return renderDiffTab();
        return (
          <div className="grid content-start gap-2 p-4 text-sm text-muted-foreground">
            <div>
              {diffsCount} {t('diff.files')}
            </div>
            {(diffQuery.data?.files ?? []).map((item) => (
              <div
                key={item.path}
                className="flex items-center justify-between rounded-md border border-border bg-card px-3 py-2 font-mono text-xs text-foreground"
              >
                <span className="truncate">{item.path}</span>
                <span className="shrink-0">
                  <span className="text-diff-add-fg">+{item.added}</span>{' '}
                  <span className="text-diff-del-fg">-{item.deleted}</span>
                </span>
              </div>
            ))}
          </div>
        );
      }
      case 'terminal':
        return (
          <TerminalTab
            sessionId={sessionId}
            worktreeId={effectiveWorktreeId}
            onOpenUrl={handleOpenBrowserUrl}
          />
        );
      case 'pr':
        return (
          <PrTab prNumber={activeObj.pr} worktreeId={effectiveWorktreeId} />
        );
      case 'browser':
        return (
          <BrowserTab
            sessionId={sessionId}
            url={browserUrl}
            onUrlChange={setBrowserUrl}
          />
        );
      case 'soul': {
        const targetBotId =
          activeObj.botId ?? botId ?? bootstrap?.bots[0]?.id ?? null;
        if (!targetBotId) {
          return (
            <div className="flex h-full items-center justify-center p-6 text-sm text-muted-foreground">
              {t('panel.noResults')}
            </div>
          );
        }
        return <SoulCard botId={targetBotId} standalone />;
      }
      case 'fork':
        return <ForkThreadTab tab={activeObj} fallbackBotId={botId} />;
      case 'items':
      case 'artifacts':
        return (
          <div className="flex h-full items-center justify-center p-6 text-xs text-muted-foreground">
            {activeObj.title || activeObj.kind}
          </div>
        );
    }
  };

  const tabBarNode = (
    <WorkspaceTabBar
      tabs={rpTabs}
      effectiveActiveTab={effectiveActiveTab}
      hasPinnedInfo={hasPinnedInfo}
      diffsCount={diffsCount}
      maximized={maximized}
      usePortalHeader={usePortalHeader}
      onSelectTab={setActiveTab}
      onCloseTab={(tabId) => {
        closePanelTab(tabId, hasPinnedInfo);
      }}
      onReorderTabs={reorderRpTabs}
      onOpenLauncher={openLauncher}
      onToggleMaximized={toggleRightPanelMaximized}
      onCollapse={toggleRightPanel}
    />
  );

  return (
    <aside
      aria-label={t('panel.open')}
      className={cn(
        'h-full min-h-0 min-w-0 overflow-hidden bg-card',
        usePortalHeader
          ? 'flex flex-col'
          : 'grid grid-rows-[36px_minmax(0,1fr)]',
      )}
    >
      {usePortalHeader && rightHeaderSlot
        ? createPortal(tabBarNode, rightHeaderSlot)
        : tabBarNode}

      {/* Active Tab Body */}
      <div className="min-h-0 flex-1 overflow-hidden">{renderBody()}</div>
    </aside>
  );
}
