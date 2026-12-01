import { Moon, Plug, Settings, Sun, Workflow } from 'lucide-react';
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
import { shortcutText } from '@/lib/keymap';
import { navigateTo } from '@/lib/navigation';
import { isDesktop } from '@/lib/platform';
import { usePrefsStore } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { cn } from '@/utils/cn';

interface SidebarDockProps {
  route: Route | null;
  footer?: ReactNode;
  onNavigate?: () => void;
}

/** 左侧栏底部 Dock：工作流、连接器、设置、语言切换（中 | EN）、亮暗主题切换及可选状态槽。 */
export function SidebarDock({ route, footer, onNavigate }: SidebarDockProps) {
  const { locale, setLocale, t } = useI18n();
  const resolvedTheme = useResolvedTheme();
  const setTheme = usePrefsStore((state) => state.setTheme);

  const onWorkflows = route?.kind === 'workflows';
  const onConnectors = route?.kind === 'connectors';

  return (
    <div className="flex shrink-0 flex-col border-t border-sidebar-border">
      {footer && (
        <div className="flex items-center gap-1 border-b border-sidebar-border/60 px-2.5 py-1.5">
          {footer}
        </div>
      )}
      <div className="flex items-center justify-between gap-1 px-2 py-2">
        <div className="flex items-center gap-0.5">
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label={t('nav.workflows')}
                aria-current={onWorkflows ? 'page' : undefined}
                className={cn(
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
                size="icon-sm"
                aria-label={t('nav.connectors')}
                aria-current={onConnectors ? 'page' : undefined}
                className={cn(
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
                size="icon-sm"
                aria-label={t('nav.settings')}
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

        <div className="flex items-center gap-1.5">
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
                'rounded-sm px-1.5 py-0.5 font-medium transition-colors',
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
                'rounded-sm px-1.5 py-0.5 font-medium transition-colors',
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
                size="icon-sm"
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
