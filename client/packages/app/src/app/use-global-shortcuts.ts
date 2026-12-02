import { useEffect } from 'react';

import { matches, type ShortcutId } from '@/lib/keymap';
import { navigate } from '@/lib/navigation';
import { isDesktop } from '@/lib/platform';
import { FONT_SIZE, getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';

/** 全局快捷键：处理器只调用导航与布局 action。 */
export function useGlobalShortcuts(): void {
  useEffect(() => {
    const desktop = isDesktop();
    const newSession = () => {
      navigate(null);
    };
    const handlers: [ShortcutId, () => void][] = [
      ['app.new-session', newSession],
      ['app.new-session-desktop', newSession],
      [
        'app.sidebar',
        () => {
          getPrefsState().toggleSidebar();
        },
      ],
      [
        'app.palette',
        () => {
          const ui = getUiState();
          ui.openDialog(ui.dialog === 'palette' ? null : 'palette');
        },
      ],
      [
        'app.right-panel',
        () => {
          getPrefsState().toggleRightPanel();
        },
      ],
      [
        'app.right-panel-max',
        () => {
          getPrefsState().toggleRightPanelMaximized();
        },
      ],
      [
        'app.terminal',
        () => {
          const prefs = getPrefsState();
          const ui = getUiState();
          if (prefs.rightPanel.open && ui.activeTab === 'terminal') {
            prefs.setRightPanelOpen(false);
          } else {
            ui.openPanelTab({ id: 'terminal', kind: 'terminal' });
            prefs.setRightPanelOpen(true);
          }
        },
      ],
      [
        'app.usage',
        () => {
          const ui = getUiState();
          ui.openDialog(ui.dialog === 'usage' ? null : 'usage');
        },
      ],
      [
        'app.settings',
        () => {
          getUiState().openDialog('settings');
        },
      ],
      [
        'app.shortcuts',
        () => {
          getUiState().openDialog('shortcuts');
        },
      ],
      [
        'app.zoom-in',
        () => {
          getPrefsState().setFontSize(getPrefsState().fontSize + 1);
        },
      ],
      [
        'app.zoom-out',
        () => {
          getPrefsState().setFontSize(getPrefsState().fontSize - 1);
        },
      ],
      [
        'app.zoom-reset',
        () => {
          getPrefsState().setFontSize(FONT_SIZE.default);
        },
      ],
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
    return () => {
      window.removeEventListener('keydown', onKey);
    };
  }, []);
}
