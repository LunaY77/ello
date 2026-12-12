import { BookOpen, Home, PanelRightClose, Settings } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';

import { BotInfoPanel } from './BotInfoPanel';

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
 * Bot Spaces v2 瘦身版右侧边栏（对齐 Orca 固定三切页）：
 * - 仅固定展示 `Home`（Bot 档案 + 工作项列表/原地详情 + 真实自动化）、`Memory`（`SOUL.md` / `MEMORY.md`）与 `Settings`（Bot 配置）；
 * - 彻底移除动态工具标签栏、Browser / Terminal / File 与 NewTabLauncher，聚焦 Bot 档案与治理；
 * - 顶栏与 `AppShell` `#right-header-slot` 0.0px 对齐，支持随时一键收起。
 */
export function WorkspacePanel({ botId }: WorkspacePanelProps) {
  const { t, pick } = useI18n();
  const inspectorTab = useInspectorTab();
  const setInspectorTab = useWorkbenchActions().setInspectorTab;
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
        className="flex min-w-0 items-center gap-0.5"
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
                'app-no-drag inline-flex h-7 items-center gap-1.5 rounded-[6px] px-2 text-[12px] transition-colors focus-visible:outline-2 focus-visible:outline-ring',
                active
                  ? 'bg-accent font-medium text-foreground'
                  : 'text-muted-foreground hover:bg-accent/60 hover:text-foreground',
              )}
            >
              {tab.icon}
              <span className="truncate">{tab.label}</span>
              {tab.badge !== undefined ? (
                <span
                  data-testid="inspector-home-needs-badge"
                  className="inline-flex h-4 min-w-4 items-center justify-center rounded-full bg-warning-dot/20 px-1 text-[10px] font-semibold text-warning-dot tabular-nums"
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
