import { Settings } from 'lucide-react';
import { useEffect } from 'react';
import { Navigate, Outlet } from 'react-router';

import { useGlobalShortcuts } from '../use-global-shortcuts';

import { AppShell } from '@/components/layouts';
import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { paths } from '@/config/paths';
import {
  ConnectionStatus,
  useConnectionEntries,
  type ConnectionEntry,
} from '@/features/connection';
import { CommandPalette } from '@/features/palette';
import { Sidebar } from '@/features/sessions';
import { SettingsDialog, ShortcutsDialog } from '@/features/settings';
import { isAuthFailure } from '@/lib/errors';
import { shortcutText } from '@/lib/keymap';
import { navigate, useRoute } from '@/lib/navigation';
import { isDesktop } from '@/lib/platform';
import { useConnectionView } from '@/store/connections';
import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';

/** 应用外壳：两栏布局、全局快捷键与浮层；当前连接与会话由子路由决定。 */
export default function RootRoute() {
  const entries = useConnectionEntries();
  const route = useRoute();
  useGlobalShortcuts();
  const entry =
    entries.find((item) => item.id === route?.connectionId) ?? entries[0];
  const connection = useConnectionView(
    entry?.id ?? '',
    (state) => state?.connection,
  );

  // 路由指向不存在的连接（例如远端被删除）：回到第一个连接上次访问的会话或草稿。
  useEffect(() => {
    if (!route || entries.some((item) => item.id === route.connectionId))
      return;
    const first = entries[0];
    if (first)
      navigate(first.id, getPrefsState().lastSession[first.id] ?? null, true);
  }, [route, entries]);

  if (!entry) return null;
  if (
    !isDesktop() &&
    connection?.status === 'unavailable' &&
    isAuthFailure(connection.failure)
  ) {
    return <Navigate to={paths.login.getHref()} replace />;
  }
  return (
    <>
      <AppShell
        sidebar={(props) => (
          <Sidebar
            entry={entry}
            footer={<SidebarFooter entry={entry} />}
            {...props}
          />
        )}
      >
        <Outlet />
      </AppShell>
      <CommandPalette />
      <SettingsDialog />
      <ShortcutsDialog />
    </>
  );
}

function SidebarFooter({ entry }: { entry: ConnectionEntry }) {
  return (
    <>
      <ConnectionStatus entry={entry} />
      <Tooltip>
        <TooltipTrigger asChild>
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label="设置"
            onClick={() => getUiState().openDialog('settings')}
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
