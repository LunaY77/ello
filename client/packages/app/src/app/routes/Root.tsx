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
import { ShellStatus } from '@/features/connection';
import { NotificationHost } from '@/features/notifications';
import { Sidebar } from '@/features/sessions';
import { SettingsDialog, ShortcutsDialog } from '@/features/settings';
import { shortcutText } from '@/lib/keymap';
import { isDesktop } from '@/lib/platform';
import { getUiState } from '@/store/ui';

/** 主界面：三栏工作台壳、全局快捷键与浮层。 */
export default function RootRoute() {
  useGlobalShortcuts();
  return (
    <>
      <AppShell
        sidebar={(props) => <Sidebar footer={<SidebarFooter />} {...props} />}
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
