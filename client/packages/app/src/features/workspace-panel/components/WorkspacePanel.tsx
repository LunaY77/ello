import {
  BookOpen,
  Home,
  MessagesSquare,
  PanelRightClose,
  Settings,
} from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';

import { BotInfoPanel } from './BotInfoPanel';
import { InboxDecisionDetail } from './InboxDecisionDetail';

import { useTopChromeSlots } from '@/components/layouts';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import { handleTitlebarDoubleClick } from '@/lib/desktop';
import { shortcutText } from '@/lib/keymap';
import { usePrefsActions } from '@/store/prefs';
import {
  useInspectorTab,
  useSelectedInboxId,
  useWorkbenchActions,
  type InspectorTab,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

export interface WorkspacePanelProps {
  botId: string | null;
  /** 保留兼容签名（Bot Spaces v2 后工具标签全部归入主区顶栏）。 */
  sessionId?: string | null;
  renderCodeTab?: (file: string) => ReactNode;
}

/**
 * Bot Spaces v2 右侧 Bot 侧边栏（对齐 Orca 固定四切页）：
 * - 固定展示 `主页 (Home)`、`会话 (Chats)`、`记忆 (Memory)` 与 `设置 (Settings)`；
 * - 顶栏与 `AppShell` `#right-header-slot` 0.0px 对齐，切换 0ms 瞬切，支持随时一键收起。
 */
export function WorkspacePanel({ botId }: WorkspacePanelProps) {
  const { t, pick } = useI18n();
  const inspectorTab = useInspectorTab();
  const selectedInboxId = useSelectedInboxId();
  const { setInspectorTab, selectInbox } = useWorkbenchActions();
  const toggleRightPanel = usePrefsActions().toggleRightPanel;
  const { rightHeaderSlot, isBotsRoute, narrow } = useTopChromeSlots();
  const usePortalHeader = Boolean(isBotsRoute && !narrow && rightHeaderSlot);

  const [homeNeedsCount, setHomeNeedsCount] = useState(0);

  const tabs: {
    id: InspectorTab;
    label: string;
    icon: ReactNode;
    badge?: number;
  }[] = [
    {
      id: 'home',
      label: pick({ zh: '主页', en: 'Home' }),
      icon: <Home aria-hidden className="size-3.5 shrink-0" />,
      badge: homeNeedsCount > 0 ? homeNeedsCount : undefined,
    },
    {
      id: 'chats',
      label: pick({ zh: '会话', en: 'Chats' }),
      icon: <MessagesSquare aria-hidden className="size-3.5 shrink-0" />,
    },
    {
      id: 'memory',
      label: pick({ zh: '记忆', en: 'Memory' }),
      icon: <BookOpen aria-hidden className="size-3.5 shrink-0" />,
    },
    {
      id: 'settings',
      label: pick({ zh: '设置', en: 'Settings' }),
      icon: <Settings aria-hidden className="size-3.5 shrink-0" />,
    },
  ];

  const headerBar = (
    <div
      data-testid="inspector-tab-bar"
      onDoubleClick={handleTitlebarDoubleClick}
      className={cn(
        'app-drag-region flex h-9 w-full min-w-0 items-center justify-between gap-1 bg-card px-1.5 select-none',
        !usePortalHeader && 'border-b border-border',
      )}
    >
      <div
        role="tablist"
        aria-label={pick({ zh: 'Bot 侧栏视图', en: 'Bot inspector views' })}
        className="flex min-w-0 flex-1 items-center gap-0.5"
      >
        {tabs.map((tab) => {
          const active = inspectorTab === tab.id;
          return (
            <button
              key={tab.id}
              type="button"
              role="tab"
              aria-selected={active}
              data-testid={`inspector-tab-${tab.id}`}
              onClick={() => {
                setInspectorTab(tab.id);
              }}
              className={cn(
                'app-no-drag inline-flex h-7 min-w-0 items-center gap-1 rounded-[6px] px-2 text-xs font-medium transition-none select-none focus-visible:outline-2 focus-visible:outline-ring',
                active
                  ? 'shrink-0 bg-accent text-foreground'
                  : 'shrink text-muted-foreground hover:bg-accent/55 hover:text-foreground',
              )}
            >
              {tab.icon}
              <span className="truncate">{tab.label}</span>
              {tab.badge !== undefined ? (
                <span
                  data-testid="inspector-home-needs-badge"
                  className="inline-flex h-4 min-w-4 items-center justify-center rounded-full bg-foreground px-1 font-mono text-2xs leading-none font-semibold text-background tabular-nums"
                >
                  {tab.badge}
                </span>
              ) : null}
            </button>
          );
        })}
      </div>

      <Tooltip>
        <TooltipTrigger asChild>
          <button
            type="button"
            data-testid="inspector-collapse-button"
            aria-label={pick({ zh: '收起右侧栏', en: 'Hide right panel' })}
            onClick={toggleRightPanel}
            className="app-no-drag inline-flex size-7 shrink-0 items-center justify-center rounded-[6px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <PanelRightClose aria-hidden className="size-3.5" />
          </button>
        </TooltipTrigger>
        <TooltipContent side="bottom" align="end">
          {pick({ zh: '收起右侧栏', en: 'Hide right panel' })}{' '}
          {shortcutText('app.right-panel')}
        </TooltipContent>
      </Tooltip>
    </div>
  );

  return (
    <aside
      aria-label={t('panel.open')}
      data-testid="workspace-inspector-panel"
      className={cn(
        'h-full min-h-0 min-w-0 overflow-hidden bg-card',
        usePortalHeader
          ? 'flex flex-col'
          : 'grid grid-rows-[36px_minmax(0,1fr)]',
      )}
    >
      {usePortalHeader && rightHeaderSlot
        ? createPortal(headerBar, rightHeaderSlot)
        : headerBar}

      <div className="min-h-0 flex-1 overflow-hidden">
        {botId ? (
          <BotInfoPanel
            botId={botId}
            mode={inspectorTab}
            onRequestModeChange={setInspectorTab}
            onNeedsCountChange={setHomeNeedsCount}
          />
        ) : selectedInboxId ? (
          <InboxDecisionDetail
            inboxId={selectedInboxId}
            onBack={() => {
              selectInbox(null);
            }}
          />
        ) : (
          <div className="flex h-full items-center justify-center p-6 text-xs text-muted-foreground">
            {pick({
              zh: '选择一个 Bot 以查看主页与记忆',
              en: 'Select a bot to inspect profile & memory',
            })}
          </div>
        )}
      </div>
    </aside>
  );
}
