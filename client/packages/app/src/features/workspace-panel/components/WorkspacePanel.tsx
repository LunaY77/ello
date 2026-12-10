import { AlertTriangle } from 'lucide-react';
import {
  useEffect,
  useRef,
  useState,
  useCallback,
  type ReactNode,
} from 'react';
import { createPortal } from 'react-dom';

import { usePtyStore } from '../model/pty-store';

import { ArtifactsPanel } from './ArtifactsPanel';
import { BotInfoPanel } from './BotInfoPanel';
import { BrowserTab } from './BrowserTab';
import { ForkThreadTab } from './ForkThreadTab';
import { NewTabLauncher } from './NewTabLauncher';
import { PrTab } from './PrTab';
import { SoulCard } from './SoulCard';
import { TerminalTab } from './TerminalTab';
import { WorkspaceTabBar } from './WorkspaceTabBar';

import { useTopChromeSlots } from '@/components/layouts';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { useBootstrap, useSession } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { useBrowserNavRequest } from '@/store/overlays';
import { usePrefsActions } from '@/store/prefs';
import {
  useActiveTab,
  useRpMax,
  useRpTabs,
  useWorkbenchActions,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

/** 跨路由切换保留用户主动打开的浏览器地址；初始为空，绝不默认强连 localhost:5173。 */
let lastBrowserUrl = '';

export interface WorkspacePanelProps {
  botId: string | null;
  sessionId: string | null;
  renderCodeTab?: (file: string) => ReactNode;
}

export function WorkspacePanel({
  botId,
  sessionId,
  renderCodeTab,
}: WorkspacePanelProps) {
  const { t } = useI18n();
  const { data: bootstrap } = useBootstrap();
  const { data: session } = useSession(sessionId);
  const effectiveWorktreeId = session?.worktree_id ?? null;

  const rpTabs = useRpTabs();
  const activeTab = useActiveTab();
  const setActiveTab = useWorkbenchActions().setActiveTab;
  const openPanelTab = useWorkbenchActions().openPanelTab;
  const closePanelTab = useWorkbenchActions().closePanelTab;
  const reorderRpTabs = useWorkbenchActions().reorderRpTabs;
  const openLauncher = useWorkbenchActions().openLauncher;
  const browserNavRequest = useBrowserNavRequest();

  const maximized = useRpMax();
  const toggleRightPanel = usePrefsActions().toggleRightPanel;
  const toggleRightPanelMaximized = useWorkbenchActions().toggleRpMax;
  const { rightHeaderSlot, isBotsRoute, narrow } = useTopChromeSlots();
  const usePortalHeader = Boolean(isBotsRoute && !narrow && rightHeaderSlot);

  const [browserUrl, setBrowserUrlState] = useState(lastBrowserUrl);
  const setBrowserUrl = useCallback((nextUrl: string) => {
    lastBrowserUrl = nextUrl;
    setBrowserUrlState(nextUrl);
  }, []);
  const [homeNeedsCount, setHomeNeedsCount] = useState(0);
  const [pendingCloseTerminal, setPendingCloseTerminal] = useState<{
    tabId: string;
    label: string;
  } | null>(null);
  const cancelCloseTermBtnRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    if (pendingCloseTerminal) {
      requestAnimationFrame(() => {
        cancelCloseTermBtnRef.current?.focus();
      });
    }
  }, [pendingCloseTerminal]);

  useEffect(() => {
    if (!browserNavRequest) return;
    setBrowserUrl(browserNavRequest.url);
  }, [browserNavRequest, setBrowserUrl]);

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

  const handleOpenBrowserUrl = (nextUrl: string) => {
    setBrowserUrl(nextUrl);
    openPanelTab({ id: 'browser', kind: 'browser' });
  };

  const renderBody = (): ReactNode => {
    if (effectiveActiveTab === 'info' && botId) {
      return (
        <BotInfoPanel botId={botId} onNeedsCountChange={setHomeNeedsCount} />
      );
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
      case 'terminal':
        return (
          <TerminalTab
            key={activeObj.id}
            tabId={activeObj.id}
            tabTitle={activeObj.title}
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
      case 'artifacts':
        return (
          <ArtifactsPanel
            title={activeObj.title}
            filePath={activeObj.file ?? null}
            worktreeId={effectiveWorktreeId}
          />
        );
    }
  };

  const tabBarNode = (
    <WorkspaceTabBar
      tabs={rpTabs}
      effectiveActiveTab={effectiveActiveTab}
      hasPinnedInfo={hasPinnedInfo}
      homeNeedsCount={homeNeedsCount}
      maximized={maximized}
      usePortalHeader={usePortalHeader}
      onSelectTab={setActiveTab}
      onCloseTab={(tabId) => {
        const target = rpTabs.find((tab) => tab.id === tabId);
        if (target?.kind === 'terminal') {
          const ptyState = usePtyStore.getState();
          const ptySession = ptyState.sessions.find((s) => s.id === tabId);
          const runningPane = ptySession?.panes.find((p) => p.hasActiveProcess);
          if (runningPane) {
            const baseLabel = target.title || t('panel.tabTerminal');
            setPendingCloseTerminal({
              tabId,
              label: runningPane.processLabel
                ? `${baseLabel} (${runningPane.processLabel})`
                : baseLabel,
            });
            return;
          }
          ptyState.closeSession(tabId);
        }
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

      {/* Active-process close confirmation guard for outer Terminal tabs (Cancel focused by default) */}
      <Dialog
        open={pendingCloseTerminal !== null}
        onOpenChange={(open) => {
          if (!open) setPendingCloseTerminal(null);
        }}
      >
        <DialogContent
          showCloseButton={false}
          className="grid-cols-[minmax(0,1fr)] overflow-hidden sm:max-w-[420px]"
        >
          <DialogHeader className="min-w-0">
            <DialogTitle className="flex min-w-0 items-center gap-2 text-base">
              <AlertTriangle
                aria-hidden
                className="size-4 shrink-0 text-destructive"
              />
              <span className="min-w-0 flex-1 truncate">
                {t('term.closeActiveTitle')}
              </span>
            </DialogTitle>
            <DialogDescription className="min-w-0 break-words">
              {t('term.closeActiveDesc', {
                name: pendingCloseTerminal?.label ?? '',
              })}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter className="min-w-0">
            <Button
              ref={cancelCloseTermBtnRef}
              type="button"
              variant="outline"
              onClick={() => {
                setPendingCloseTerminal(null);
              }}
            >
              {t('common.cancel')}
            </Button>
            <Button
              type="button"
              variant="destructive"
              onClick={() => {
                if (!pendingCloseTerminal) return;
                usePtyStore.getState().closeSession(pendingCloseTerminal.tabId);
                closePanelTab(pendingCloseTerminal.tabId, hasPinnedInfo);
                setPendingCloseTerminal(null);
              }}
            >
              {t('term.closeActiveConfirm')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </aside>
  );
}
