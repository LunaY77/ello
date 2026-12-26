// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { useGlobalShortcuts } from './use-global-shortcuts';

import { registerNavigator, runWithViewTransition } from '@/lib/navigation';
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
  resetWorkbenchState,
  selectFocusedGroupAndTab,
  selectSpaceTabsByKind,
} from '@/store/workbench';

describe('useGlobalShortcuts (Orca alignment, collapsed sidebar inert, and ⌘J returnTabId)', () => {
  beforeEach(() => {
    location.hash = '#/b/bot_alpha';
    resetOverlaysState();
    resetWorkbenchState();
    getOverlaysActions().openDialog(null);
    getPrefsActions().setSidebarCollapsed(false);
    document.body.innerHTML = '';
  });

  afterEach(() => {
    document.body.innerHTML = '';
    location.hash = '';
    vi.restoreAllMocks();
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

  it('opens split terminal on first ⌘J, returns focus to session on second ⌘J, opens /new on ⌘T, and syncs URL on tab digit shortcut', () => {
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
      // 1. First ⌘J opens terminal in current session's right split pane without displacing the session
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

      const afterOpen = getWorkbenchState();
      const termTab = selectSpaceTabsByKind(
        afterOpen.spacesByKey[spaceKey],
        'terminal',
      )[0];
      expect(termTab?.kind).toBe('terminal');
      const spaceAfterOpen = afterOpen.spacesByKey[spaceKey];
      const focusedAfterOpen =
        spaceAfterOpen?.focusedGroupIdBySessionId.sess_child_1;
      expect(focusedAfterOpen).toBe('g-2');

      // 2. Second ⌘J returns focus symmetrically to the session group ('g-1')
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

      const spaceAfterReturn = getWorkbenchState().spacesByKey[spaceKey];
      expect(spaceAfterReturn?.focusedGroupIdBySessionId.sess_child_1).toBe(
        'g-1',
      );

      // 3. Ctrl+1 / Ctrl+2 (macOS) / Alt+1 / Alt+2 (non-macOS) switches tabs inside the focused split pane
      act(() => {
        wb.openSessionLauncherTab('bot_alpha', 'sess_child_1', {
          groupId: 'g-1',
        });
      });
      expect(
        selectFocusedGroupAndTab(getWorkbenchState().spacesByKey[spaceKey])?.tab
          ?.kind,
      ).toBe('launcher');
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

      const afterTabSwitch = selectFocusedGroupAndTab(
        getWorkbenchState().spacesByKey[spaceKey],
      );
      expect(afterTabSwitch?.tab?.id).toBe('session:sess_child_1');
      expect(location.hash).toBe('#/s/sess_child_1');

      // 4. ⌘T on /b/:botId navigates directly to /new?botId=<currentBot> (never an unowned blank session)
      location.hash = '#/b/bot_alpha';
      act(() => {
        window.dispatchEvent(
          new KeyboardEvent('keydown', {
            key: 't',
            code: 'KeyT',
            metaKey: mac,
            ctrlKey: !mac,
            bubbles: true,
            cancelable: true,
          }),
        );
      });
      expect(location.hash).toBe('#/new?botId=bot_alpha');
    } finally {
      unmount();
    }
  });

  it('opens idempotent NewTabLauncher in the focused split group on ⌘T when on /s/:sessionId', () => {
    const mac = isMac();
    const wb = getWorkbenchActions();
    const spaceKey = botSpaceKey('bot_alpha');
    wb.openHomeTab('bot_alpha');
    wb.openSessionTab({
      botId: 'bot_alpha',
      sessionId: 'sess_launcher_shortcut',
      title: 'Launcher Target',
      isHome: false,
    });
    location.hash = '#/s/sess_launcher_shortcut';

    const { unmount } = renderHook(() => {
      useGlobalShortcuts();
    });

    try {
      const dispatchCmdT = () => {
        act(() => {
          window.dispatchEvent(
            new KeyboardEvent('keydown', {
              key: 't',
              code: 'KeyT',
              metaKey: mac,
              ctrlKey: !mac,
              bubbles: true,
              cancelable: true,
            }),
          );
        });
      };

      // 1. Single-pane session: ⌘T opens a transient launcher tab without navigating away
      const seq0 = getWorkbenchState().launcherFocusSeq;
      dispatchCmdT();
      expect(location.hash).toBe('#/s/sess_launcher_shortcut');
      expect(getWorkbenchState().launcherFocusSeq).toBe(seq0 + 1);
      const layout1 =
        getWorkbenchState().spacesByKey[spaceKey]?.layoutsBySessionId
          .sess_launcher_shortcut;
      expect(layout1?.type === 'group' ? layout1.tabs : []).toHaveLength(2);

      // 2. Pressing ⌘T again is idempotent: increments focus pulse and never stacks duplicate launcher tabs
      dispatchCmdT();
      expect(getWorkbenchState().launcherFocusSeq).toBe(seq0 + 2);
      const layout2 =
        getWorkbenchState().spacesByKey[spaceKey]?.layoutsBySessionId
          .sess_launcher_shortcut;
      expect(layout2?.type === 'group' ? layout2.tabs : []).toHaveLength(2);

      // 3. In split mode with right pane focused, ⌘T opens launcher inside that focused right pane
      wb.openToolTab(
        'bot_alpha',
        {
          kind: 'terminal',
          title: 'Terminal',
          sessionId: 'sess_launcher_shortcut',
        },
        'secondary',
      );
      const focusedGroup =
        getWorkbenchState().spacesByKey[spaceKey]?.focusedGroupIdBySessionId
          .sess_launcher_shortcut;
      expect(focusedGroup).toBe('g-2');

      dispatchCmdT();
      const splitLayout =
        getWorkbenchState().spacesByKey[spaceKey]?.layoutsBySessionId
          .sess_launcher_shortcut;
      expect(splitLayout?.type).toBe('split');
      if (splitLayout?.type === 'split' && splitLayout.b.type === 'group') {
        const rightTabs = splitLayout.b.tabs;
        const activeRightId = splitLayout.b.active;
        const activeRightTab =
          getWorkbenchState().spacesByKey[spaceKey]?.tabsById[activeRightId];
        expect(activeRightTab?.kind).toBe('launcher');
        expect(rightTabs).toContain(activeRightId);
      }
    } finally {
      unmount();
    }
  });

  it('yields non-macOS Ctrl+T inside .xterm terminals, supports event.code KeyT, and prioritizes current route sessionId over stale activeSpaceKey', () => {
    const originalDesktop = window.elloDesktop;
    const wb = getWorkbenchActions();
    wb.openSessionTab({
      botId: 'bot_alpha',
      sessionId: 'sess_alpha_old',
      title: 'Alpha Old',
      isHome: false,
    });
    wb.openSessionTab({
      botId: 'bot_beta',
      sessionId: 'sess_beta_route',
      title: 'Beta Target',
      isHome: false,
    });
    // Force stale activeSpaceKey back to bot_alpha while URL already points to /s/sess_beta_route
    wb.openSessionTab({
      botId: 'bot_alpha',
      sessionId: 'sess_alpha_old',
      title: 'Alpha Old',
      isHome: false,
    });
    location.hash = '#/s/sess_beta_route';

    // Simulate non-macOS (Windows/Linux) platform
    window.elloDesktop = {
      isElectron: true,
      platform: 'win32',
    } as typeof window.elloDesktop;

    const xterm = document.createElement('div');
    xterm.className = 'xterm';
    const xtermInput = document.createElement('textarea');
    xtermInput.className = 'xterm-helper-textarea';
    xterm.appendChild(xtermInput);
    document.body.appendChild(xterm);

    const { unmount } = renderHook(() => {
      useGlobalShortcuts();
    });

    try {
      // 1. Focus inside .xterm on non-macOS: Ctrl+T must yield to terminal (^T) and NOT open launcher
      xtermInput.focus();
      const termCtrlT = new KeyboardEvent('keydown', {
        key: 't',
        code: 'KeyT',
        ctrlKey: true,
        bubbles: true,
        cancelable: true,
      });
      act(() => {
        xtermInput.dispatchEvent(termCtrlT);
      });
      expect(termCtrlT.defaultPrevented).toBe(false);
      expect(
        getWorkbenchState().spacesByKey[botSpaceKey('bot_beta')]
          ?.layoutsBySessionId.sess_beta_route,
      ).toEqual({
        type: 'group',
        id: 'g-1',
        tabs: ['session:sess_beta_route'],
        active: 'session:sess_beta_route',
      });

      // 2. Outside terminal with non-Latin event.key + code KeyT: opens launcher in route owner bot_beta / sess_beta_route (NOT stale bot_alpha)
      xtermInput.blur();
      const nonLatinCtrlT = new KeyboardEvent('keydown', {
        key: 'е',
        code: 'KeyT',
        ctrlKey: true,
        bubbles: true,
        cancelable: true,
      });
      act(() => {
        window.dispatchEvent(nonLatinCtrlT);
      });
      expect(nonLatinCtrlT.defaultPrevented).toBe(true);

      const betaLayout =
        getWorkbenchState().spacesByKey[botSpaceKey('bot_beta')]
          ?.layoutsBySessionId.sess_beta_route;
      expect(betaLayout?.type === 'group' ? betaLayout.tabs : []).toEqual([
        'session:sess_beta_route',
        'launcher:g-1',
      ]);
      // Stale bot_alpha session stays completely untouched
      const alphaLayout =
        getWorkbenchState().spacesByKey[botSpaceKey('bot_alpha')]
          ?.layoutsBySessionId.sess_alpha_old;
      expect(alphaLayout?.type === 'group' ? alphaLayout.tabs : []).toEqual([
        'session:sess_alpha_old',
      ]);
    } finally {
      xterm.remove();
      if (originalDesktop === undefined) {
        delete (window as { elloDesktop?: typeof window.elloDesktop })
          .elloDesktop;
      } else {
        window.elloDesktop = originalDesktop;
      }
      unmount();
    }
  });

  it('protects the focused main session on Cmd/Ctrl+W and closes only the focused side split tab', () => {
    const mac = isMac();
    const wb = getWorkbenchActions();
    const spaceKey = botSpaceKey('bot_alpha');
    wb.openHomeTab('bot_alpha');
    wb.openSessionTab({
      botId: 'bot_alpha',
      sessionId: 'sess_closeable',
      title: 'Main session',
      isHome: false,
    });
    location.hash = '#/s/sess_closeable';

    const { unmount } = renderHook(() => {
      useGlobalShortcuts();
    });

    try {
      // 1. Focused on the protected main session: Cmd/Ctrl+W must NOT close main session or call requestCloseActiveTab
      expect(getOverlaysState().closeActiveTabRequestSeq).toBe(0);
      expect(getWorkbenchState().closeSplitTabRequest).toBeNull();
      const closeMainEvent = new KeyboardEvent('keydown', {
        key: 'w',
        code: 'KeyW',
        metaKey: mac,
        ctrlKey: !mac,
        bubbles: true,
        cancelable: true,
      });
      act(() => {
        window.dispatchEvent(closeMainEvent);
      });

      expect(closeMainEvent.defaultPrevented).toBe(false);
      expect(getOverlaysState().closeActiveTabRequestSeq).toBe(0);
      expect(getWorkbenchState().closeSplitTabRequest).toBeNull();

      // 2. Open a side compare session split (focuses g-2): Cmd/Ctrl+W closes only that side split tab
      wb.openSessionCompareTab(
        'bot_alpha',
        'sess_closeable',
        'sess_child_1',
        'Inspect API',
        {
          botId: 'bot_worker',
          botName: 'Worker',
        },
      );

      const closeSideEvent = new KeyboardEvent('keydown', {
        key: 'w',
        code: 'KeyW',
        metaKey: mac,
        ctrlKey: !mac,
        bubbles: true,
        cancelable: true,
      });
      act(() => {
        window.dispatchEvent(closeSideEvent);
      });

      expect(closeSideEvent.defaultPrevented).toBe(true);
      expect(getOverlaysState().closeActiveTabRequestSeq).toBe(0);
      expect(getWorkbenchState().closeSplitTabRequest).toMatchObject({
        spaceKey,
        sessionKey: 'sess_closeable',
        tabId: 'session:sess_child_1',
      });
    } finally {
      unmount();
    }
  });

  it('zooms across /s/:sessionId <-> /b/:botId <-> / on Cmd/Alt+ArrowUp/ArrowDown and respects input, overlay, IME, and repeat guards', () => {
    const mac = isMac();
    const wb = getWorkbenchActions();
    wb.bindBotHomeSession('bot_alpha', 'sess_home_alpha');
    wb.openSessionTab({
      botId: 'bot_alpha',
      sessionId: 'sess_active_1',
      title: 'Feature work',
      isHome: false,
    });

    const navCalls: string[] = [];
    const unregister = registerNavigator((to) => {
      navCalls.push(to);
      location.hash = `#${to}`;
    });

    const dispatchZoom = (
      key: 'ArrowUp' | 'ArrowDown',
      extra: Partial<KeyboardEventInit> = {},
      target: EventTarget = window,
    ) => {
      const ev = new KeyboardEvent('keydown', {
        key,
        code: key,
        metaKey: mac,
        altKey: !mac,
        bubbles: true,
        cancelable: true,
        ...extra,
      });
      act(() => {
        target.dispatchEvent(ev);
      });
      return ev;
    };

    const { unmount } = renderHook(() => {
      useGlobalShortcuts();
    });

    try {
      // 1. /s/sess_active_1 -> Cmd/Alt+ArrowUp -> /b/bot_alpha
      location.hash = '#/s/sess_active_1';
      const up1 = dispatchZoom('ArrowUp');
      expect(up1.defaultPrevented).toBe(true);
      expect(navCalls.at(-1)).toBe('/b/bot_alpha');

      // 2. /b/bot_alpha -> Cmd/Alt+ArrowUp -> /
      const up2 = dispatchZoom('ArrowUp');
      expect(up2.defaultPrevented).toBe(true);
      expect(navCalls.at(-1)).toBe('/');

      // 3. / -> Cmd/Alt+ArrowDown -> /b/bot_alpha -> /s/sess_active_1
      const down1 = dispatchZoom('ArrowDown');
      expect(down1.defaultPrevented).toBe(true);
      expect(navCalls.at(-1)).toBe('/b/bot_alpha');

      const down2 = dispatchZoom('ArrowDown');
      expect(down2.defaultPrevented).toBe(true);
      expect(navCalls.at(-1)).toBe('/s/sess_active_1');

      // 4. Guards: repeat, IME composing, editable input, terminal .xterm, open deck, open DOM menu/dialog
      const prevLen = navCalls.length;
      expect(dispatchZoom('ArrowUp', { repeat: true }).defaultPrevented).toBe(
        false,
      );
      expect(
        dispatchZoom('ArrowUp', { isComposing: true }).defaultPrevented,
      ).toBe(false);

      const input = document.createElement('input');
      document.body.appendChild(input);
      input.focus();
      expect(dispatchZoom('ArrowUp', {}, input).defaultPrevented).toBe(false);
      input.blur();
      input.remove();

      const xterm = document.createElement('div');
      xterm.className = 'xterm';
      const xtermInner = document.createElement('textarea');
      xtermInner.className = 'xterm-helper-textarea';
      xterm.appendChild(xtermInner);
      document.body.appendChild(xterm);
      xtermInner.focus();
      expect(dispatchZoom('ArrowUp', {}, xtermInner).defaultPrevented).toBe(
        false,
      );
      xterm.remove();

      const menu = document.createElement('div');
      menu.setAttribute('role', 'menu');
      document.body.appendChild(menu);
      expect(dispatchZoom('ArrowUp').defaultPrevented).toBe(false);
      menu.remove();

      act(() => {
        getOverlaysActions().openDeckItem('item_blocking_zoom');
      });
      expect(dispatchZoom('ArrowUp').defaultPrevented).toBe(false);
      act(() => {
        getOverlaysActions().closeDeck();
      });

      expect(navCalls).toHaveLength(prevLen);

      // 5. IME keyCode === 229 blocks both zoom arrows and global Cmd/Ctrl+Shift+H/L
      const imeArrowEv = dispatchZoom('ArrowUp', { keyCode: 229 });
      expect(imeArrowEv.defaultPrevented).toBe(false);
      const imeGlobalEv = new KeyboardEvent('keydown', {
        key: 'H',
        code: 'KeyH',
        metaKey: mac,
        ctrlKey: !mac,
        shiftKey: true,
        keyCode: 229,
        bubbles: true,
        cancelable: true,
      });
      act(() => {
        window.dispatchEvent(imeGlobalEv);
      });
      expect(imeGlobalEv.defaultPrevented).toBe(false);
      expect(navCalls).toHaveLength(prevLen);

      // 6. Top-level boundary: at /, Cmd/Alt+ArrowUp consumes event without navigating
      location.hash = '#/';
      const topBoundaryEv = dispatchZoom('ArrowUp');
      expect(topBoundaryEv.defaultPrevented).toBe(true);
      expect(navCalls).toHaveLength(prevLen);
    } finally {
      unregister();
      unmount();
    }
  });

  it('gracefully no-ops Cmd/Ctrl+Shift+L when no active, cached, canvas, or sidebar Bot exists', () => {
    const mac = isMac();
    location.hash = '#/';
    const navCalls: string[] = [];
    const unregister = registerNavigator((to) => {
      navCalls.push(to);
    });
    const { unmount } = renderHook(() => {
      useGlobalShortcuts();
    });

    try {
      const ev = new KeyboardEvent('keydown', {
        key: 'L',
        code: 'KeyL',
        metaKey: mac,
        ctrlKey: !mac,
        shiftKey: true,
        bubbles: true,
        cancelable: true,
      });
      act(() => {
        window.dispatchEvent(ev);
      });
      expect(ev.defaultPrevented).toBe(false);
      expect(navCalls).toEqual([]);
    } finally {
      unregister();
      unmount();
    }
  });

  it('swallows ViewTransition ready/finished/updateCallbackDone rejections without unhandledrejection and never double-invokes update on synchronous throw', async () => {
    const rejections: unknown[] = [];
    const onUnhandled = (reason: unknown) => {
      rejections.push(reason);
    };
    process.on('unhandledRejection', onUnhandled);

    const docWithVt = document as Document & {
      startViewTransition?: (cb: () => void) => ViewTransition;
    };
    const origVt = docWithVt.startViewTransition;
    const origMatchMedia = window.matchMedia;
    window.matchMedia = vi.fn().mockImplementation((query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(() => false),
    }));

    try {
      // 1. All 3 transition Promises reject with AbortError (e.g., rapid consecutive zooms) -> zero unhandledRejection
      const updateOk = vi.fn();
      docWithVt.startViewTransition = vi.fn(
        (cb: () => void): ViewTransition => {
          cb();
          return {
            ready: Promise.reject(new DOMException('Aborted', 'AbortError')),
            finished: Promise.reject(new DOMException('Aborted', 'AbortError')),
            updateCallbackDone: Promise.reject(
              new DOMException('Aborted', 'AbortError'),
            ),
            skipTransition: vi.fn(),
            types: new Set<string>(),
          };
        },
      );
      runWithViewTransition(updateOk);
      await new Promise((resolve) => setTimeout(resolve, 0));
      expect(updateOk).toHaveBeenCalledTimes(1);
      expect(rejections).toEqual([]);

      // 2. Synchronous throw AFTER update() already executed -> must NOT invoke update() a second time
      const updateAfterThrow = vi.fn();
      docWithVt.startViewTransition = vi.fn(
        (cb: () => void): ViewTransition => {
          cb();
          throw new Error('post-callback transition error');
        },
      );
      runWithViewTransition(updateAfterThrow);
      expect(updateAfterThrow).toHaveBeenCalledTimes(1);

      // 3. Synchronous throw BEFORE update() executes -> safely falls back and executes update() once
      const updateBeforeThrow = vi.fn();
      docWithVt.startViewTransition = vi.fn((): ViewTransition => {
        throw new Error('pre-callback transition error');
      });
      runWithViewTransition(updateBeforeThrow);
      expect(updateBeforeThrow).toHaveBeenCalledTimes(1);
    } finally {
      process.off('unhandledRejection', onUnhandled);
      docWithVt.startViewTransition = origVt;
      window.matchMedia = origMatchMedia;
    }
  });

  it('supports global Cmd/Ctrl+Shift+H (/) and Cmd/Ctrl+Shift+L (/b/:botId) even from inputs and uses progressive startViewTransition', () => {
    const mac = isMac();
    const wb = getWorkbenchActions();
    wb.openSessionTab({
      botId: 'bot_alpha',
      sessionId: 'sess_zoom_direct',
      title: 'Direct jump',
      isHome: false,
    });
    location.hash = '#/s/sess_zoom_direct';

    const navCalls: string[] = [];
    const unregister = registerNavigator((to) => {
      navCalls.push(to);
      location.hash = `#${to}`;
    });

    const startViewTransitionSpy = vi.fn((cb: () => void): ViewTransition => {
      cb();
      return {
        finished: Promise.resolve(),
        ready: Promise.resolve(),
        updateCallbackDone: Promise.resolve(),
        skipTransition: vi.fn(),
        types: new Set<string>(),
      };
    });
    const docWithVt = document as Document & {
      startViewTransition?: (cb: () => void) => ViewTransition;
    };
    const origVt = docWithVt.startViewTransition;
    docWithVt.startViewTransition = startViewTransitionSpy;

    const origMatchMedia = window.matchMedia;
    let reducedMotion = false;
    window.matchMedia = vi.fn().mockImplementation((query: string) => ({
      matches:
        query === '(prefers-reduced-motion: reduce)' ? reducedMotion : false,
      media: query,
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(() => false),
    }));

    const input = document.createElement('input');
    document.body.appendChild(input);
    input.focus();

    const { unmount } = renderHook(() => {
      useGlobalShortcuts();
    });

    try {
      // Open deck should close cleanly when jumping with Cmd/Ctrl+Shift+L
      act(() => {
        getOverlaysActions().openDeckItem('item_1');
      });

      const toBotEv = new KeyboardEvent('keydown', {
        key: 'L',
        code: 'KeyL',
        metaKey: mac,
        ctrlKey: !mac,
        shiftKey: true,
        bubbles: true,
        cancelable: true,
      });
      act(() => {
        input.dispatchEvent(toBotEv);
      });
      expect(toBotEv.defaultPrevented).toBe(true);
      expect(navCalls.at(-1)).toBe('/b/bot_alpha');
      expect(getOverlaysState().deck).toBeNull();
      expect(startViewTransitionSpy).toHaveBeenCalledTimes(1);

      // Under prefers-reduced-motion: reduce, startViewTransition is skipped while navigation still succeeds
      reducedMotion = true;
      const toAllBotsEv = new KeyboardEvent('keydown', {
        key: 'H',
        code: 'KeyH',
        metaKey: mac,
        ctrlKey: !mac,
        shiftKey: true,
        bubbles: true,
        cancelable: true,
      });
      act(() => {
        input.dispatchEvent(toAllBotsEv);
      });
      expect(toAllBotsEv.defaultPrevented).toBe(true);
      expect(navCalls.at(-1)).toBe('/');
      expect(startViewTransitionSpy).toHaveBeenCalledTimes(1);
    } finally {
      docWithVt.startViewTransition = origVt;
      window.matchMedia = origMatchMedia;
      input.remove();
      unregister();
      unmount();
    }
  });

  it('navigates directly to /settings/usage on Cmd/Ctrl+U without opening a modal dialog', () => {
    const mac = isMac();
    const navCalls: string[] = [];
    const unregister = registerNavigator((to) => {
      navCalls.push(to);
    });
    const { unmount } = renderHook(() => {
      useGlobalShortcuts();
    });

    try {
      const ev = new KeyboardEvent('keydown', {
        key: 'u',
        code: 'KeyU',
        metaKey: mac,
        ctrlKey: !mac,
        bubbles: true,
        cancelable: true,
      });
      act(() => {
        window.dispatchEvent(ev);
      });
      expect(ev.defaultPrevented).toBe(true);
      expect(getOverlaysState().dialog).toBeNull();
      expect(getOverlaysState().settingsTab).toBe('usage');
      expect(navCalls.at(-1)).toBe('/settings/usage');
    } finally {
      unregister();
      unmount();
    }
  });

  it('zooms into bot-overview-home-card data-session-id first on Cmd/Alt+ArrowDown before falling back to bot-overview-session-row-* when cache is cold', () => {
    const mac = isMac();
    location.hash = '#/b/bot_alpha';

    const overview = document.createElement('div');
    overview.setAttribute('data-testid', 'bot-overview-page');
    overview.innerHTML = `
      <div data-testid="bot-overview-session-row-sess_secondary" data-session-id="sess_secondary">Secondary</div>
      <div data-testid="bot-overview-home-card" data-session-id="sess_home_primary">Home</div>
    `;
    document.body.appendChild(overview);

    const navCalls: string[] = [];
    const unregister = registerNavigator((to) => {
      navCalls.push(to);
      location.hash = `#${to}`;
    });
    const { unmount } = renderHook(() => {
      useGlobalShortcuts();
    });

    try {
      const evHome = new KeyboardEvent('keydown', {
        key: 'ArrowDown',
        code: 'ArrowDown',
        metaKey: mac,
        altKey: !mac,
        bubbles: true,
        cancelable: true,
      });
      act(() => {
        window.dispatchEvent(evHome);
      });
      expect(evHome.defaultPrevented).toBe(true);
      expect(navCalls.at(-1)).toBe('/s/sess_home_primary');

      // Remove pinned home card -> falls back to bot-overview-session-row-*
      location.hash = '#/b/bot_alpha';
      overview
        .querySelector('[data-testid="bot-overview-home-card"]')
        ?.remove();
      const evFallback = new KeyboardEvent('keydown', {
        key: 'ArrowDown',
        code: 'ArrowDown',
        metaKey: mac,
        altKey: !mac,
        bubbles: true,
        cancelable: true,
      });
      act(() => {
        window.dispatchEvent(evFallback);
      });
      expect(evFallback.defaultPrevented).toBe(true);
      expect(navCalls.at(-1)).toBe('/s/sess_secondary');
    } finally {
      unregister();
      unmount();
    }
  });
});
