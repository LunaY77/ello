// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { useGlobalShortcuts } from './use-global-shortcuts';

import { isMac } from '@/lib/platform';
import {
  getOverlaysActions,
  getOverlaysState,
  resetOverlaysState,
} from '@/store/overlays';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
} from '@/store/workbench';

describe('useGlobalShortcuts (Orca alignment, collapsed sidebar inert, and ⌘J returnTabId)', () => {
  beforeEach(() => {
    location.hash = '#/b/bot_alpha';
    resetOverlaysState();
    getOverlaysActions().openDialog(null);
    getPrefsActions().setSidebarCollapsed(false);
    getPrefsActions().setRightPanelOpen(false);
    document.body.innerHTML = '';
  });

  afterEach(() => {
    document.body.innerHTML = '';
    location.hash = '';
  });

  it('switches Bot workspace on Cmd/Ctrl+1-9 even when sidebar itself is collapsed with inert, and auto-expands sidebar', () => {
    const mac = isMac();
    const aside = document.createElement('aside');
    aside.setAttribute('data-landmark', 'sidebar');
    aside.setAttribute('inert', '');
    aside.innerHTML = `
      <div data-bot-id="bot_alpha">Alpha</div>
      <div data-bot-id="bot_beta">Beta</div>
    `;
    document.body.appendChild(aside);

    getPrefsActions().setSidebarCollapsed(true);
    const { unmount } = renderHook(() => {
      useGlobalShortcuts();
    });

    try {
      const event = new KeyboardEvent('keydown', {
        key: '2',
        code: 'Digit2',
        metaKey: mac,
        ctrlKey: !mac,
        bubbles: true,
        cancelable: true,
      });
      act(() => {
        window.dispatchEvent(event);
      });

      expect(event.defaultPrevented).toBe(true);
      expect(getPrefsState().sidebar.collapsed).toBe(false);
      expect(location.hash).toBe('#/b/bot_beta');
    } finally {
      unmount();
    }
  });

  it('blocks workspace shortcuts when an outer keep-alive ancestor is inert on non-Bots routes and does not swallow Cmd+W', () => {
    const mac = isMac();
    location.hash = '#/mission-control';

    const outerKeepAlive = document.createElement('div');
    outerKeepAlive.setAttribute('data-testid', 'bots-workspace-pane');
    outerKeepAlive.setAttribute('inert', '');
    const aside = document.createElement('aside');
    aside.setAttribute('data-landmark', 'sidebar');
    aside.innerHTML = `
      <div data-bot-id="bot_alpha">Alpha</div>
      <div data-bot-id="bot_beta">Beta</div>
    `;
    outerKeepAlive.appendChild(aside);
    document.body.appendChild(outerKeepAlive);

    const { unmount } = renderHook(() => {
      useGlobalShortcuts();
    });

    try {
      const digitEvent = new KeyboardEvent('keydown', {
        key: '2',
        code: 'Digit2',
        metaKey: mac,
        ctrlKey: !mac,
        bubbles: true,
        cancelable: true,
      });
      const closeEvent = new KeyboardEvent('keydown', {
        key: 'w',
        code: 'KeyW',
        metaKey: mac,
        ctrlKey: !mac,
        bubbles: true,
        cancelable: true,
      });
      act(() => {
        window.dispatchEvent(digitEvent);
        window.dispatchEvent(closeEvent);
      });

      expect(digitEvent.defaultPrevented).toBe(false);
      expect(closeEvent.defaultPrevented).toBe(false);
      expect(location.hash).toBe('#/mission-control');
    } finally {
      unmount();
    }
  });

  it('records returnTabId on first ⌘J terminal open for exact symmetric return and syncs URL on tab digit shortcut', () => {
    const mac = isMac();
    const wb = getWorkbenchActions();
    const spaceKey = botSpaceKey('bot_alpha');
    wb.openHomeTab('bot_alpha');
    wb.openSessionTab({
      botId: 'bot_alpha',
      sessionId: 'sess_child_1',
      title: 'Child session',
      isHome: false,
    });
    location.hash = '#/s/sess_child_1';

    const { unmount } = renderHook(() => {
      useGlobalShortcuts();
    });

    try {
      // 1. First ⌘J creates terminal tab and records returnTabId = 'session:sess_child_1'
      act(() => {
        window.dispatchEvent(
          new KeyboardEvent('keydown', {
            key: 'j',
            code: 'KeyJ',
            metaKey: mac,
            ctrlKey: !mac,
            bubbles: true,
            cancelable: true,
          }),
        );
      });

      const afterOpen = getWorkbenchState().spacesByKey[spaceKey];
      const termTab = afterOpen?.primary.tabs.find(
        (t) => t.id === afterOpen.primary.activeTabId,
      );
      expect(termTab?.kind).toBe('terminal');
      expect(termTab?.returnTabId).toBe('session:sess_child_1');

      // 2. Second ⌘J returns symmetrically to 'session:sess_child_1' and syncs URL
      location.hash = '#/b/bot_alpha';
      act(() => {
        window.dispatchEvent(
          new KeyboardEvent('keydown', {
            key: 'j',
            code: 'KeyJ',
            metaKey: mac,
            ctrlKey: !mac,
            bubbles: true,
            cancelable: true,
          }),
        );
      });

      const afterClose = getWorkbenchState().spacesByKey[spaceKey];
      expect(afterClose?.primary.activeTabId).toBe('session:sess_child_1');
      expect(location.hash).toBe('#/s/sess_child_1');

      // 3. Ctrl+1 (macOS) / Alt+1 (non-macOS) switches to tab 0 (Home) and syncs URL via syncRouteToTab
      act(() => {
        window.dispatchEvent(
          new KeyboardEvent('keydown', {
            key: '1',
            code: 'Digit1',
            ctrlKey: mac,
            altKey: !mac,
            bubbles: true,
            cancelable: true,
          }),
        );
      });

      const afterTabSwitch = getWorkbenchState().spacesByKey[spaceKey];
      expect(afterTabSwitch?.primary.activeTabId).toBe('home:bot_alpha');
      expect(location.hash).toBe('#/b/bot_alpha');
    } finally {
      unmount();
    }
  });

  it('requests active non-pinned tab close via overlays.requestCloseActiveTab on Cmd/Ctrl+W without dispatching ello:* DOM events', () => {
    const mac = isMac();
    const wb = getWorkbenchActions();
    wb.openHomeTab('bot_alpha');
    wb.openSessionTab({
      botId: 'bot_alpha',
      sessionId: 'sess_closeable',
      title: 'Closeable tab',
      isHome: false,
    });
    location.hash = '#/s/sess_closeable';

    const { unmount } = renderHook(() => {
      useGlobalShortcuts();
    });

    try {
      expect(getOverlaysState().closeActiveTabRequestSeq).toBe(0);
      const closeEvent = new KeyboardEvent('keydown', {
        key: 'w',
        code: 'KeyW',
        metaKey: mac,
        ctrlKey: !mac,
        bubbles: true,
        cancelable: true,
      });
      act(() => {
        window.dispatchEvent(closeEvent);
      });

      expect(closeEvent.defaultPrevented).toBe(true);
      expect(getOverlaysState().closeActiveTabRequestSeq).toBe(1);
    } finally {
      unmount();
    }
  });
});
