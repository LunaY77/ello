import { Settings } from 'lucide-react';
import { Outlet } from 'react-router';

import { useGlobalShortcuts } from '../use-global-shortcuts';

import { AppShell } from '@/components/layouts';
import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { ActivityNavEntry } from '@/features/activity';
import { ApprovalNavEntry } from '@/features/approvals';
import { ShellStatus } from '@/features/connection';
import { MemoryNavEntry } from '@/features/memory';
import { NotificationHost } from '@/features/notifications';
import { Sidebar } from '@/features/sessions';
import { SettingsDialog, ShortcutsDialog } from '@/features/settings';
import { shortcutText } from '@/lib/keymap';
import { isDesktop } from '@/lib/platform';
import { getUiState } from '@/store/ui';

/** 主界面：两栏布局、全局快捷键与浮层；右侧是新会话或一个会话，由子路由决定。 */
export default function RootRoute() {
  useGlobalShortcuts();
  return (
    <>
      <AppShell
        sidebar={(props) => (
          <Sidebar
            footer={<SidebarFooter />}
            nav={
              <>
                <ActivityNavEntry onNavigate={props.onNavigate} />
                <MemoryNavEntry onNavigate={props.onNavigate} />
                <ApprovalNavEntry onNavigate={props.onNavigate} />
              </>
            }
            {...props}
          />
        )}
      >
        <Outlet />
      </AppShell>
      <SettingsDialog />
      <NotificationHost />
      <ShortcutsDialog />
    </>
  );
}

function SidebarFooter() {
  return (
    <>
      <ShellStatus />
      <Tooltip>
        <TooltipTrigger asChild>
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label="设置"
            onClick={() => {
              getUiState().openDialog('settings');
            }}
          >
            <Settings />
          </Button>
        </TooltipTrigger>
        <TooltipContent>
          设置{isDesktop() ? ` ${shortcutText('app.settings')}` : ''}
        </TooltipContent>
      </Tooltip>
    </>
  );
}
