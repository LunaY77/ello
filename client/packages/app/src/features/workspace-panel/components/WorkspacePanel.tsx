import {
  BookOpen,
  Bot,
  Code2,
  FileBox,
  GitCompareArrows,
  GitFork,
  GitPullRequest,
  Globe,
  ListTodo,
  Maximize2,
  Minimize2,
  PanelRightClose,
  Plus,
  Terminal,
  X,
} from 'lucide-react';
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';

import { baseName, tabDomId } from '../model/panel-helpers';

import { BotInfoPanel } from './BotInfoPanel';
import { BrowserTab } from './BrowserTab';
import { ForkThreadTab } from './ForkThreadTab';
import { NewTabLauncher } from './NewTabLauncher';
import { PrTab } from './PrTab';
import { SoulCard } from './SoulCard';
import { TerminalTab } from './TerminalTab';

import { useTopChromeSlots } from '@/components/layouts';
import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  useBootstrap,
  useBootstrapWorktrees,
  useSession,
  useWorktreeGitDiff,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { shortcutText } from '@/lib/keymap';
import { usePrefsStore } from '@/store/prefs';
import { useUiStore, type PanelTab } from '@/store/ui';
import { cn } from '@/utils/cn';

export interface WorkspacePanelProps {
  botId: string | null;
  sessionId: string | null;
  renderCodeTab?: (file: string) => ReactNode;
  renderDiffTab?: () => ReactNode;
}

function TabIcon({ kind }: { kind: PanelTab['kind'] }) {
  switch (kind) {
    case 'code':
      return <Code2 aria-hidden className="size-3.5 shrink-0" />;
    case 'diff':
      return <GitCompareArrows aria-hidden className="size-3.5 shrink-0" />;
    case 'browser':
      return <Globe aria-hidden className="size-3.5 shrink-0" />;
    case 'terminal':
      return <Terminal aria-hidden className="size-3.5 shrink-0" />;
    case 'pr':
      return <GitPullRequest aria-hidden className="size-3.5 shrink-0" />;
    case 'soul':
      return <BookOpen aria-hidden className="size-3.5 shrink-0" />;
    case 'fork':
      return <GitFork aria-hidden className="size-3.5 shrink-0" />;
    case 'items':
      return <ListTodo aria-hidden className="size-3.5 shrink-0" />;
    case 'artifacts':
      return <FileBox aria-hidden className="size-3.5 shrink-0" />;
  }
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
  const bootstrapWorktrees = useBootstrapWorktrees();
  const effectiveWorktreeId =
    session?.worktree_id ?? bootstrapWorktrees[0]?.id ?? null;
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
  const openLauncher = useUiStore((s) => s.openLauncher);
  const browserNavRequest = useUiStore((s) => s.browserNavRequest);

  const maximized = useUiStore((s) => s.rpMax);
  const toggleRightPanel = usePrefsStore((s) => s.toggleRightPanel);
  const toggleRightPanelMaximized = useUiStore((s) => s.toggleRpMax);
  const { rightHeaderSlot, isBotsRoute, narrow } = useTopChromeSlots();
  const usePortalHeader = Boolean(isBotsRoute && !narrow && rightHeaderSlot);

  const [browserUrl, setBrowserUrl] = useState('http://localhost:5173');
  const scrollRef = useRef<HTMLDivElement>(null);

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

  useEffect(() => {
    const container = scrollRef.current;
    if (!container) return;
    const wraps = container.querySelectorAll<HTMLElement>('.tab-wrap');
    for (const wrap of wraps) {
      if (wrap.dataset.tabId === effectiveActiveTab) {
        if (typeof wrap.scrollIntoView === 'function') {
          wrap.scrollIntoView({ inline: 'nearest', block: 'nearest' });
        }
        break;
      }
    }
  }, [effectiveActiveTab, rpTabs.length]);

  const diffsCount = diffQuery.data?.total_files ?? 0;

  const getTabLabel = (tab: PanelTab): { label: string; mono: boolean } => {
    switch (tab.kind) {
      case 'code':
        return { label: baseName(tab.file ?? tab.id), mono: true };
      case 'diff':
        return { label: t('panel.tabDiff'), mono: false };
      case 'browser':
        return { label: t('panel.tabBrowser'), mono: false };
      case 'terminal':
        return { label: t('panel.tabTerminal'), mono: false };
      case 'pr':
        return { label: `PR #${tab.pr ?? ''}`, mono: true };
      case 'soul':
        return { label: 'SOUL.md', mono: true };
      case 'fork':
        return { label: tab.title || t('panel.tabFork'), mono: false };
      case 'items':
        return { label: tab.title || 'Items', mono: false };
      case 'artifacts':
        return { label: tab.title || 'Artifacts', mono: false };
    }
  };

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
          <TerminalTab sessionId={sessionId} worktreeId={effectiveWorktreeId} />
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
    <div
      role="toolbar"
      aria-label={t('panel.open')}
      className={cn(
        'flex h-full min-w-0 flex-1 items-center gap-1 pr-1.5 pl-2',
        !usePortalHeader && 'border-b border-border',
      )}
    >
      {/* Left: Pinned Bot Info Tab (never closable) */}
      {hasPinnedInfo ? (
        <>
          <div
            data-tab-id="info"
            data-selected={effectiveActiveTab === 'info'}
            className={cn(
              'tab-wrap inline-flex h-7 shrink-0 items-center rounded-sm transition-colors',
              effectiveActiveTab === 'info'
                ? 'bg-accent text-foreground'
                : 'text-muted-foreground hover:bg-accent/60 hover:text-foreground',
            )}
          >
            <button
              type="button"
              id={tabDomId('info')}
              aria-current={effectiveActiveTab === 'info' ? 'page' : undefined}
              onClick={() => {
                setActiveTab('info');
              }}
              className="inline-flex h-7 max-w-[148px] shrink-0 items-center gap-1.5 rounded-sm px-2 text-xs font-medium whitespace-nowrap text-inherit"
            >
              <Bot aria-hidden className="size-3.5 shrink-0" />
              <span className="min-w-0 truncate">{t('panel.tabInfo')}</span>
            </button>
          </div>
          <span aria-hidden className="mx-0.5 h-4 w-px shrink-0 bg-border" />
        </>
      ) : null}

      {/* Middle: Horizontally scrollable dynamic closable tabs */}
      <div
        ref={scrollRef}
        className="flex min-w-0 flex-initial [scrollbar-width:none] items-center gap-0.5 overflow-x-auto overflow-y-hidden [&::-webkit-scrollbar]:hidden"
      >
        {rpTabs.map((tab) => {
          const { label, mono } = getTabLabel(tab);
          const isSelected = effectiveActiveTab === tab.id;
          const showCount = tab.kind === 'diff' && diffsCount > 0;
          return (
            <div
              key={tab.id}
              data-tab-id={tab.id}
              data-selected={isSelected}
              className={cn(
                'tab-wrap group inline-flex h-7 shrink-0 items-center rounded-sm transition-colors',
                isSelected
                  ? 'bg-accent text-foreground'
                  : 'text-muted-foreground hover:bg-accent/60 hover:text-foreground',
              )}
            >
              <button
                type="button"
                id={tabDomId(tab.id)}
                aria-current={isSelected ? 'page' : undefined}
                onClick={() => {
                  setActiveTab(tab.id);
                }}
                className="inline-flex h-7 max-w-[148px] shrink-0 items-center gap-1.5 rounded-sm pr-1 pl-2 text-xs font-medium whitespace-nowrap text-inherit"
              >
                <TabIcon kind={tab.kind} />
                <span
                  className={cn(
                    'min-w-0 truncate',
                    mono && 'font-mono text-2xs',
                  )}
                >
                  {label}
                </span>
                {showCount ? (
                  <span className="shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
                    {diffsCount}
                  </span>
                ) : null}
              </button>
              <button
                type="button"
                aria-label={`${t('panel.closeTab')} ${label}`}
                onClick={() => {
                  closePanelTab(tab.id, hasPinnedInfo);
                }}
                className={cn(
                  'mr-1 inline-grid size-5 shrink-0 place-items-center rounded-[5px] text-muted-foreground transition-opacity hover:bg-background/70 hover:text-foreground',
                  isSelected
                    ? 'opacity-100'
                    : 'opacity-0 group-focus-within:opacity-100 group-hover:opacity-100',
                )}
              >
                <X aria-hidden className="size-3" />
              </button>
            </div>
          );
        })}
      </div>

      {/* Immediately right of tabs: + New Tab Launcher button */}
      <Tooltip>
        <TooltipTrigger asChild>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t('panel.newTab')}
            aria-pressed={effectiveActiveTab === 'launcher'}
            onClick={openLauncher}
            className={cn(
              'ml-0.5 shrink-0',
              effectiveActiveTab === 'launcher' && 'bg-accent text-foreground',
            )}
          >
            <Plus aria-hidden className="size-3.5" />
          </Button>
        </TooltipTrigger>
        <TooltipContent side="bottom">{t('panel.newTab')}</TooltipContent>
      </Tooltip>

      {/* Far top-right: Maximize/Restore + Collapse panel */}
      <div className="ml-auto flex shrink-0 items-center gap-0.5 border-l border-border pl-1.5">
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              aria-label={maximized ? t('panel.restore') : t('panel.maximize')}
              aria-pressed={maximized}
              onClick={toggleRightPanelMaximized}
              className={cn(maximized && 'bg-accent text-foreground')}
            >
              {maximized ? (
                <Minimize2 aria-hidden className="size-3.5" />
              ) : (
                <Maximize2 aria-hidden className="size-3.5" />
              )}
            </Button>
          </TooltipTrigger>
          <TooltipContent side="bottom" align="end">
            {maximized ? t('panel.restore') : t('panel.maximize')}{' '}
            {shortcutText('app.right-panel-max')}
          </TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              aria-label={t('panel.collapse')}
              onClick={toggleRightPanel}
            >
              <PanelRightClose aria-hidden className="size-3.5" />
            </Button>
          </TooltipTrigger>
          <TooltipContent side="bottom" align="end">
            {t('panel.collapse')} {shortcutText('app.right-panel')}
          </TooltipContent>
        </Tooltip>
      </div>
    </div>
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
