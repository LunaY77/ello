import { useEffect } from 'react';

import { hostFor } from '@/features/commands';
import { useConnectionRegistry } from '@/features/connection';
import { matches, type ShortcutId } from '@/lib/keymap';
import { currentRoute } from '@/lib/navigation';
import { isDesktop } from '@/lib/platform';
import { connectionView } from '@/store/connections';
import { FONT_SIZE, getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';

/** 全局快捷键：处理器只调用导航与布局 action，不改动会话。 */
export function useGlobalShortcuts(): void {
  const registry = useConnectionRegistry();
  useEffect(() => {
    const desktop = isDesktop();
    const newSession = () => {
      const route = currentRoute();
      const entry = route
        ? registry.get(route.connectionId)
        : registry.entries()[0];
      if (!entry || connectionView(entry.id)?.connection.status !== 'connected')
        return;
      void hostFor(entry).newSession();
    };
    const handlers: [ShortcutId, () => void][] = [
      [
        'app.palette',
        () => {
          const ui = getUiState();
          if (ui.palette.open) ui.closePalette();
          else if (
            !ui.dialog &&
            !document.querySelector('[role="alertdialog"]')
          )
            ui.openPalette();
        },
      ],
      ['app.new-session', newSession],
      ['app.new-session-desktop', newSession],
      ['app.sidebar', () => getPrefsState().toggleSidebar()],
      ['app.settings', () => getUiState().openDialog('settings')],
      ['app.shortcuts', () => getUiState().openDialog('shortcuts')],
      [
        'app.zoom-in',
        () => getPrefsState().setFontSize(getPrefsState().fontSize + 1),
      ],
      [
        'app.zoom-out',
        () => getPrefsState().setFontSize(getPrefsState().fontSize - 1),
      ],
      ['app.zoom-reset', () => getPrefsState().setFontSize(FONT_SIZE.default)],
    ];
    const onKey = (event: KeyboardEvent) => {
      for (const [id, run] of handlers) {
        if (matches(event, id, { desktop })) {
          event.preventDefault();
          run();
          return;
        }
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [registry]);
}
