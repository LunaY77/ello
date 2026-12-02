import {
  BarChart3,
  Moon,
  Plug,
  Settings,
  Sun,
  Terminal,
  Workflow,
} from 'lucide-react';
import type { ReactNode } from 'react';

import { useResolvedTheme } from '@/components/theme';
import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { paths, type Route } from '@/config/paths';
import { useI18n } from '@/hooks/use-i18n';
import { ariaShortcut, shortcutText } from '@/lib/keymap';
import { navigateTo } from '@/lib/navigation';
import { isDesktop } from '@/lib/platform';
import { getPrefsState, usePrefsStore } from '@/store/prefs';
import { getUiState, useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

interface SidebarDockProps {
  route: Route | null;
  footer?: ReactNode;
  onNavigate?: () => void;
}

/** 左侧栏底部 Dock：工作流、连接器、用量看板（⌘U）、右侧终端（⌘J）、设置、语言切换与亮暗主题切换。 */
export function SidebarDock({ route, footer, onNavigate }: SidebarDockProps) {
  const { locale, setLocale, t } = useI18n();
  const resolvedTheme = useResolvedTheme();
  const setTheme = usePrefsStore((state) => state.setTheme);
  const rightPanelOpen = usePrefsStore((state) => state.rightPanel.open);
  const activeTab = useUiStore((state) => state.activeTab);
  const terminalOpen = rightPanelOpen && activeTab === 'terminal';
  const usageOpen = useUiStore((state) => state.dialog === 'usage');

  const onWorkflows = route?.kind === 'workflows';
  const onConnectors = route?.kind === 'connectors';

  return (
    <div className="@container flex shrink-0 flex-col border-t border-sidebar-border">
      {footer && (
        <div className="flex items-center gap-1 border-b border-sidebar-border/60 px-2.5 py-1.5">
          {footer}
        </div>
      )}
      <div className="flex flex-wrap items-center justify-between gap-x-0.5 gap-y-1 px-1.5 py-1.5 @[236px]:gap-x-1 @[236px]:px-2 @[236px]:py-2">
        <div className="flex items-center gap-0 @[236px]:gap-0.5">
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                variant="ghost"
                size="icon-xs"
                aria-label={t('nav.workflows')}
                aria-current={onWorkflows ? 'page' : undefined}
                className={cn(
                  'w-[22px] @[220px]:w-6',
                  onWorkflows &&
                    'bg-sidebar-accent text-sidebar-accent-foreground',
                )}
                onClick={() => {
                  navigateTo(paths.workflows.getHref());
                  onNavigate?.();
                }}
              >
                <Workflow />
              </Button>
            </TooltipTrigger>
            <TooltipContent>{t('nav.workflows')}</TooltipContent>
          </Tooltip>

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                variant="ghost"
                size="icon-xs"
                aria-label={t('nav.connectors')}
                aria-current={onConnectors ? 'page' : undefined}
                className={cn(
                  'w-[22px] @[220px]:w-6',
                  onConnectors &&
                    'bg-sidebar-accent text-sidebar-accent-foreground',
                )}
                onClick={() => {
                  navigateTo(paths.connectors.getHref());
                  onNavigate?.();
                }}
              >
                <Plug />
              </Button>
            </TooltipTrigger>
            <TooltipContent>{t('nav.connectors')}</TooltipContent>
          </Tooltip>

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                variant="ghost"
                size="icon-xs"
                aria-label={t('nav.usage')}
                aria-pressed={usageOpen}
                aria-keyshortcuts={ariaShortcut('app.usage')}
                className={cn(
                  'w-[22px] @[220px]:w-6',
                  usageOpen &&
                    'bg-sidebar-accent text-sidebar-accent-foreground',
                )}
                onClick={() => {
                  const ui = getUiState();
                  ui.openDialog(ui.dialog === 'usage' ? null : 'usage');
                }}
              >
                <BarChart3 />
              </Button>
            </TooltipTrigger>
            <TooltipContent>
              {t('nav.usage')} {shortcutText('app.usage')}
            </TooltipContent>
          </Tooltip>

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                variant="ghost"
                size="icon-xs"
                aria-label={t('nav.terminal')}
                aria-pressed={terminalOpen}
                aria-keyshortcuts={ariaShortcut('app.terminal')}
                className={cn(
                  'w-[22px] @[220px]:w-6',
                  terminalOpen &&
                    'bg-sidebar-accent text-sidebar-accent-foreground',
                )}
                onClick={() => {
                  const prefs = getPrefsState();
                  const ui = getUiState();
                  if (prefs.rightPanel.open && ui.activeTab === 'terminal') {
                    prefs.setRightPanelOpen(false);
                  } else {
                    ui.openPanelTab({ id: 'terminal', kind: 'terminal' });
                    prefs.setRightPanelOpen(true);
                  }
                }}
              >
                <Terminal />
              </Button>
            </TooltipTrigger>
            <TooltipContent>
              {t('nav.terminal')} {shortcutText('app.terminal')}
            </TooltipContent>
          </Tooltip>

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                variant="ghost"
                size="icon-xs"
                aria-label={t('nav.settings')}
                className="w-[22px] @[220px]:w-6"
                onClick={() => {
                  getUiState().openDialog('settings');
                }}
              >
                <Settings />
              </Button>
            </TooltipTrigger>
            <TooltipContent>
              {t('nav.settings')}
              {isDesktop() ? ` ${shortcutText('app.settings')}` : ''}
            </TooltipContent>
          </Tooltip>
        </div>

        <div className="flex shrink-0 items-center gap-0.5 @[236px]:gap-1">
          <div
            role="group"
            aria-label={t('settings.language')}
            className="inline-flex h-6 items-center rounded-md border border-sidebar-border bg-background/70 p-0.5 text-2xs"
          >
            <button
              type="button"
              aria-pressed={locale === 'zh-CN'}
              onClick={() => {
                setLocale('zh-CN');
              }}
              className={cn(
                'rounded-sm px-1 py-0.5 font-medium transition-colors @[236px]:px-1.5',
                locale === 'zh-CN'
                  ? 'bg-sidebar-accent text-foreground'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              中
            </button>
            <button
              type="button"
              aria-pressed={locale === 'en'}
              onClick={() => {
                setLocale('en');
              }}
              className={cn(
                'rounded-sm px-1 py-0.5 font-medium transition-colors @[236px]:px-1.5',
                locale === 'en'
                  ? 'bg-sidebar-accent text-foreground'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              EN
            </button>
          </div>

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                variant="ghost"
                size="icon-xs"
                className="w-[22px] @[220px]:w-6"
                aria-label={t(
                  resolvedTheme === 'dark'
                    ? 'palette.toLight'
                    : 'palette.toDark',
                )}
                onClick={() => {
                  setTheme(resolvedTheme === 'dark' ? 'light' : 'dark');
                }}
              >
                {resolvedTheme === 'dark' ? <Sun /> : <Moon />}
              </Button>
            </TooltipTrigger>
            <TooltipContent>
              {t(
                resolvedTheme === 'dark' ? 'palette.toLight' : 'palette.toDark',
              )}
            </TooltipContent>
          </Tooltip>
        </div>
      </div>
    </div>
  );
}
