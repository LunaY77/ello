import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  desktopOpenExternalUrl,
  desktopOpenIn,
  desktopSetKeepAwake,
  desktopSetQuitHold,
  isElectronDesktop,
  subscribeDesktopBrowserEvents,
  syncBrowserTabBounds,
} from './bridge';
import type {
  BrowserAgentCursorEvent,
  BrowserHandoffEvent,
  BrowserTabSnapshot,
  ElloDesktopBridge,
} from './types';

function makeMockBridge(): {
  bridge: ElloDesktopBridge;
  emitCursor: (payload: BrowserAgentCursorEvent) => void;
  emitHandoff: (payload: BrowserHandoffEvent) => void;
} {
  let cursorCb: ((payload: BrowserAgentCursorEvent) => void) | null = null;
  let handoffCb: ((payload: BrowserHandoffEvent) => void) | null = null;

  const sampleSnapshot: BrowserTabSnapshot = {
    browser_tab_id: 'btab_01',
    profile_id: 'default',
    partition_key: 'persist:ello-profile-default',
    url: 'http://localhost:5173',
    title: 'App',
    can_go_back: false,
    can_go_forward: false,
    devtools_open: false,
    visible: true,
    bounds: { x: 0, y: 40, width: 600, height: 700 },
  };

  const bridge: ElloDesktopBridge = {
    isElectron: true,
    platform: 'darwin',
    openIn: vi.fn<ElloDesktopBridge['openIn']>((target, path) =>
      Promise.resolve({ ok: true as const, target, path }),
    ),
    openExternalUrl: vi.fn<ElloDesktopBridge['openExternalUrl']>(() =>
      Promise.resolve({ ok: true as const }),
    ),
    setKeepAwake: vi.fn<ElloDesktopBridge['setKeepAwake']>((enabled) =>
      Promise.resolve({ enabled }),
    ),
    setQuitHold: vi.fn<ElloDesktopBridge['setQuitHold']>((enabled) =>
      Promise.resolve({ enabled }),
    ),
    confirmQuit: vi.fn<ElloDesktopBridge['confirmQuit']>(() =>
      Promise.resolve({ ok: true as const }),
    ),
    getDesktopState: vi.fn<ElloDesktopBridge['getDesktopState']>(() =>
      Promise.resolve({
        platform: 'darwin',
        keepAwake: false,
        quitHold: false,
        tabs: [],
      }),
    ),
    createBrowserTab: vi.fn<ElloDesktopBridge['createBrowserTab']>(() =>
      Promise.resolve(sampleSnapshot),
    ),
    setBrowserTabBounds: vi.fn<ElloDesktopBridge['setBrowserTabBounds']>(() =>
      Promise.resolve(sampleSnapshot),
    ),
    navigateBrowserTab: vi.fn<ElloDesktopBridge['navigateBrowserTab']>(() =>
      Promise.resolve(sampleSnapshot),
    ),
    goBrowserHistory: vi.fn<ElloDesktopBridge['goBrowserHistory']>(() =>
      Promise.resolve(sampleSnapshot),
    ),
    reloadBrowserTab: vi.fn<ElloDesktopBridge['reloadBrowserTab']>(() =>
      Promise.resolve(sampleSnapshot),
    ),
    openDevTools: vi.fn<ElloDesktopBridge['openDevTools']>(() =>
      Promise.resolve({ ...sampleSnapshot, devtools_open: true }),
    ),
    switchProfile: vi.fn<ElloDesktopBridge['switchProfile']>((_id, profileId) =>
      Promise.resolve({
        ...sampleSnapshot,
        profile_id: profileId,
        partition_key: `persist:ello-profile-${profileId}`,
      }),
    ),
    closeBrowserTab: vi.fn<ElloDesktopBridge['closeBrowserTab']>(() =>
      Promise.resolve({ closed: true }),
    ),
    getBrowserCdpEndpoint: vi.fn<ElloDesktopBridge['getBrowserCdpEndpoint']>(
      () =>
        Promise.resolve({
          browser_tab_id: 'btab_01',
          cdp_ws_url: 'ws://127.0.0.1:9222/cdp/btab_01?token=abc',
        }),
    ),
    onAgentCursor: vi.fn<ElloDesktopBridge['onAgentCursor']>((cb) => {
      cursorCb = cb;
      return () => {
        cursorCb = null;
      };
    }),
    onHandoffRequired: vi.fn<ElloDesktopBridge['onHandoffRequired']>((cb) => {
      handoffCb = cb;
      return () => {
        handoffCb = null;
      };
    }),
    onTabUpdated: vi.fn<ElloDesktopBridge['onTabUpdated']>(
      () => () => undefined,
    ),
    onQuitHoldPrompt: vi.fn<ElloDesktopBridge['onQuitHoldPrompt']>(
      () => () => undefined,
    ),
  };

  return {
    bridge,
    emitCursor: (payload) => cursorCb?.(payload),
    emitHandoff: (payload) => handoffCb?.(payload),
  };
}

describe('lib/desktop bridge', () => {
  afterEach(() => {
    delete window.elloDesktop;
    vi.restoreAllMocks();
  });

  it('gracefully falls back to clipboard Copy Path in Web mode for openIn (Decision A9)', async () => {
    expect(isElectronDesktop()).toBe(false);
    const writeText = vi.fn(() => Promise.resolve());
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    });

    const res = await desktopOpenIn('vscode', '/Users/alice/ello');
    expect(res).toEqual({
      ok: true,
      mode: 'clipboard',
      target: 'vscode',
      path: '/Users/alice/ello',
    });
    expect(writeText).toHaveBeenCalledWith('/Users/alice/ello');

    expect(await desktopSetKeepAwake(true)).toBe(false);
    expect(await desktopSetQuitHold(true)).toBe(false);
    expect(
      await syncBrowserTabBounds('btab_01', {
        x: 0,
        y: 0,
        width: 400,
        height: 400,
        visible: true,
      }),
    ).toBeNull();
  });

  it('routes openIn, keepAwake, quitHold, bounds sync, and browser events through Electron preload bridge', async () => {
    const { bridge, emitCursor, emitHandoff } = makeMockBridge();
    window.elloDesktop = bridge;

    expect(isElectronDesktop()).toBe(true);

    const openRes = await desktopOpenIn('finder', '~/ello');
    expect(openRes).toEqual({
      ok: true,
      mode: 'desktop',
      target: 'finder',
      path: '~/ello',
    });
    expect(bridge.openIn).toHaveBeenCalledWith('finder', '~/ello', undefined);

    expect(await desktopSetKeepAwake(true)).toBe(true);
    expect(await desktopSetQuitHold(true)).toBe(true);
    expect(await desktopOpenExternalUrl('https://ello.dev')).toBe('desktop');
    expect(await desktopOpenExternalUrl('javascript:alert(1)')).toBe(
      'rejected',
    );

    const cursors: BrowserAgentCursorEvent[] = [];
    const handoffs: BrowserHandoffEvent[] = [];
    const unsub = subscribeDesktopBrowserEvents({
      onAgentCursor: (ev) => cursors.push(ev),
      onHandoffRequired: (ev) => handoffs.push(ev),
    });

    emitCursor({
      browser_tab_id: 'btab_01',
      x: 120,
      y: 80,
      action: 'click',
      label: 'Submit',
    });
    emitHandoff({
      browser_tab_id: 'btab_01',
      reason: 'passkey',
      origin: 'https://github.com',
    });

    expect(cursors).toHaveLength(1);
    expect(handoffs).toHaveLength(1);
    unsub();
    emitCursor({
      browser_tab_id: 'btab_01',
      x: 10,
      y: 10,
      action: 'move',
    });
    expect(cursors).toHaveLength(1);
  });
});
