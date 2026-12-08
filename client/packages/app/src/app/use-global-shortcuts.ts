import { useEffect } from 'react';

import { paths } from '@/config/paths';
import { matches, type ShortcutId } from '@/lib/keymap';
import { navigateTo } from '@/lib/navigation';
import { isDesktop } from '@/lib/platform';
import { FONT_SIZE, getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';

const LANDMARK_ORDER = [
  'app-rail',
  'sidebar',
  'main',
  'right-panel',
  'status-bar',
] as const;

function focusFirstInLandmark(el: HTMLElement): boolean {
  const focusable = el.querySelector<HTMLElement>(
    'button:not([disabled]):not([tabindex="-1"]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
  );
  if (focusable) {
    focusable.focus();
    return true;
  }
  el.setAttribute('tabindex', '-1');
  el.focus();
  return true;
}

function cycleLandmarkFocus(backwards: boolean): void {
  const visibleLandmarks: HTMLElement[] = [];
  for (const name of LANDMARK_ORDER) {
    const candidates = document.querySelectorAll<HTMLElement>(
      `[data-landmark="${name}"]`,
    );
    for (const el of candidates) {
      if (el.closest('[inert]') || el.offsetParent === null) continue;
      visibleLandmarks.push(el);
      break;
    }
  }
  if (visibleLandmarks.length === 0) return;

  const active = document.activeElement as HTMLElement | null;
  const currentIdx = active
    ? visibleLandmarks.findIndex((el) => el.contains(active))
    : -1;
  const step = backwards ? -1 : 1;
  const nextIdx =
    currentIdx < 0
      ? backwards
        ? visibleLandmarks.length - 1
        : 0
      : (currentIdx + step + visibleLandmarks.length) % visibleLandmarks.length;
  const target = visibleLandmarks[nextIdx];
  if (target) focusFirstInLandmark(target);
}

/** 全局快捷键：处理器只调用导航与布局 action，并收敛 F6 / ⇧F6 跨区循环聚焦。 */
export function useGlobalShortcuts(): void {
  useEffect(() => {
    const desktop = isDesktop();
    const newSession = () => {
      navigateTo(paths.newChat.getHref(), false, { explicitNew: true });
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
          const prefs = getPrefsState();
          const ui = getUiState();
          if (!ui.rpMax && !prefs.rightPanel.open) {
            prefs.setRightPanelOpen(true);
          }
          ui.toggleRpMax();
        },
      ],
      [
        'app.terminal',
        () => {
          const prefs = getPrefsState();
          const ui = getUiState();
          const activeTabObj = ui.rpTabs.find((tab) => tab.id === ui.activeTab);
          if (prefs.rightPanel.open && activeTabObj?.kind === 'terminal') {
            prefs.setRightPanelOpen(false);
          } else {
            const existingTerm = ui.rpTabs.find(
              (tab) => tab.kind === 'terminal',
            );
            if (existingTerm) {
              ui.setActiveTab(existingTerm.id);
            } else {
              ui.openNewTerminalTab();
            }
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
        'app.mission-control-urgent',
        () => {
          getUiState().requestMcUrgentJump();
          navigateTo(paths.missionControl.getHref());
        },
      ],
      [
        'app.settings',
        () => {
          getUiState().openSettings();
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
      if (
        event.key === 'F6' &&
        !event.metaKey &&
        !event.ctrlKey &&
        !event.altKey
      ) {
        event.preventDefault();
        cycleLandmarkFocus(event.shiftKey);
        return;
      }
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
