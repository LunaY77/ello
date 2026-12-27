import { describe, expect, it } from 'vitest';

import {
  DESKTOP_EVENT_ROUTES,
  DESKTOP_INVOKE_ROUTES,
  DESKTOP_IPC_CHANNELS,
  MAX_ZOOM_FACTOR,
  MIN_ZOOM_FACTOR,
  clampZoomFactor,
  createElloDesktopBridge,
  type DesktopIpcRendererLike,
} from './index.js';

describe('@ello/desktop-contract', () => {
  it('defines unique ello:desktop:* channels and permanently retires plaintext token read channels', () => {
    const channelValues: string[] = Object.values(DESKTOP_IPC_CHANNELS);
    const uniqueValues = new Set<string>(channelValues);

    expect(channelValues.length).toBe(
      Object.keys(DESKTOP_INVOKE_ROUTES).length +
        Object.keys(DESKTOP_EVENT_ROUTES).length,
    );
    expect(uniqueValues.size).toBe(channelValues.length);
    for (const channel of channelValues) {
      expect(channel.startsWith('ello:desktop:')).toBe(true);
    }

    // 安全红线与死 IPC 清理：明文 Token、已下线 ello-preview:// 及 4 个零调用死 IPC 均不得重现
    const keys = new Set(Object.keys(DESKTOP_IPC_CHANNELS));
    expect(keys.has('localToken')).toBe(false);
    expect(keys.has('remoteTokenLoad')).toBe(false);
    expect(keys.has('previewAuthorizeHtml')).toBe(false);
    expect(keys.has('previewRevoke')).toBe(false);
    expect(keys.has('confirmQuit')).toBe(false);
    expect(keys.has('getState')).toBe(false);
    expect(keys.has('browserGetCdpEndpoint')).toBe(false);
    expect(keys.has('browserSwitchProfile')).toBe(false);
    expect(uniqueValues.has('ello:desktop:token:local')).toBe(false);
    expect(uniqueValues.has('ello:desktop:token:remote-load')).toBe(false);
    expect(uniqueValues.has('ello:desktop:preview:authorize-html')).toBe(false);
    expect(uniqueValues.has('ello:desktop:preview:revoke')).toBe(false);
    expect(uniqueValues.has('ello:desktop:confirm-quit')).toBe(false);
    expect(uniqueValues.has('ello:desktop:get-state')).toBe(false);
    expect(uniqueValues.has('ello:desktop:browser:get-cdp-endpoint')).toBe(
      false,
    );
    expect(uniqueValues.has('ello:desktop:browser:switch-profile')).toBe(false);
  });

  it('clamps zoom factor safely to [0.75, 1.5]', () => {
    expect(clampZoomFactor(Number.NaN)).toBe(1);
    expect(clampZoomFactor(Number.POSITIVE_INFINITY)).toBe(1);
    expect(clampZoomFactor(0)).toBe(1);
    expect(clampZoomFactor(-1.2)).toBe(1);
    expect(clampZoomFactor(0.1)).toBe(MIN_ZOOM_FACTOR);
    expect(clampZoomFactor(1.25)).toBe(1.25);
    expect(clampZoomFactor(4)).toBe(MAX_ZOOM_FACTOR);
  });

  it('builds a frozen bridge that routes invokes/events via contract channels without exposing plaintext token methods', async () => {
    const invoked: { channel: string; args: unknown[] }[] = [];
    const listeners = new Map<
      string,
      Set<(event: unknown, ...args: unknown[]) => void>
    >();

    const ipcRenderer: DesktopIpcRendererLike = {
      invoke: (channel, ...args) => {
        invoked.push({ channel, args });
        return Promise.resolve({ ok: true });
      },
      on: (channel, listener) => {
        const set = listeners.get(channel) ?? new Set();
        set.add(listener);
        listeners.set(channel, set);
      },
      removeListener: (channel, listener) => {
        listeners.get(channel)?.delete(listener);
      },
    };

    const zoomHistory: number[] = [];
    const bridge = createElloDesktopBridge({
      ipcRenderer,
      platform: 'darwin',
      webFrame: {
        setZoomFactor: (factor) => {
          zoomHistory.push(factor);
        },
      },
    });

    expect(Object.isFrozen(bridge)).toBe(true);
    expect('readLocalToken' in bridge).toBe(false);
    expect('loadRemoteToken' in bridge).toBe(false);
    expect('ipcRenderer' in bridge).toBe(false);
    expect('confirmQuit' in bridge).toBe(false);
    expect('getDesktopState' in bridge).toBe(false);
    expect('switchProfile' in bridge).toBe(false);
    expect('getBrowserCdpEndpoint' in bridge).toBe(false);

    expect(bridge.setZoomFactor(16 / 14)).toBeCloseTo(16 / 14, 6);
    expect(zoomHistory).toEqual([16 / 14]);

    await bridge.getLocalApiPort();
    await bridge.proxyHasToken('local');
    await bridge.saveRemoteToken('secret');
    await bridge.clearRemoteToken();
    await bridge.navigateBrowserTab(
      'btab_1',
      'file:///tmp/wt/index.html',
      '/tmp/wt',
    );
    await bridge.readLocalTextFile({ filePath: '/tmp/SKILL.md' });
    await bridge.windowTitlebarDoubleClick();
    await bridge.focusWindow();
    await bridge.setThemeSource('dark');
    await bridge.setUnreadBadge({ count: 3, hasNeedsYou: true });
    await bridge.resolveBrowserDownload('btab_1', 'dl_abc123', 'allow');
    await bridge.captureBrowserFreezeFrame('btab_1');
    await bridge.getUpdateStatus();
    await bridge.checkForUpdates();
    await bridge.consumePendingDeepLinks();

    expect(invoked).toEqual([
      { channel: DESKTOP_IPC_CHANNELS.setZoomFactor, args: [16 / 14] },
      { channel: DESKTOP_IPC_CHANNELS.localApiPort, args: [] },
      { channel: DESKTOP_IPC_CHANNELS.proxyHasToken, args: ['local'] },
      { channel: DESKTOP_IPC_CHANNELS.remoteTokenSave, args: ['secret'] },
      { channel: DESKTOP_IPC_CHANNELS.remoteTokenClear, args: [] },
      {
        channel: DESKTOP_IPC_CHANNELS.browserNavigate,
        args: ['btab_1', 'file:///tmp/wt/index.html', '/tmp/wt'],
      },
      {
        channel: DESKTOP_IPC_CHANNELS.readLocalTextFile,
        args: [{ filePath: '/tmp/SKILL.md' }],
      },
      {
        channel: DESKTOP_IPC_CHANNELS.windowTitlebarDoubleClick,
        args: [],
      },
      {
        channel: DESKTOP_IPC_CHANNELS.windowFocus,
        args: [],
      },
      {
        channel: DESKTOP_IPC_CHANNELS.setThemeSource,
        args: ['dark'],
      },
      {
        channel: DESKTOP_IPC_CHANNELS.setUnreadBadge,
        args: [{ count: 3, hasNeedsYou: true }],
      },
      {
        channel: DESKTOP_IPC_CHANNELS.browserResolveDownload,
        args: ['btab_1', 'dl_abc123', 'allow'],
      },
      {
        channel: DESKTOP_IPC_CHANNELS.browserCaptureFreezeFrame,
        args: ['btab_1'],
      },
      {
        channel: DESKTOP_IPC_CHANNELS.getUpdateStatus,
        args: [],
      },
      {
        channel: DESKTOP_IPC_CHANNELS.checkForUpdates,
        args: [],
      },
      {
        channel: DESKTOP_IPC_CHANNELS.consumePendingDeepLinks,
        args: [],
      },
    ]);

    const received: number[] = [];
    const unsub = bridge.onNotificationClick((payload) => {
      received.push(payload.id);
    });
    for (const cb of listeners.get(
      DESKTOP_IPC_CHANNELS.eventNotificationClick,
    ) ?? []) {
      cb({}, { id: 9 });
    }
    expect(received).toEqual([9]);
    unsub();
    expect(
      listeners.get(DESKTOP_IPC_CHANNELS.eventNotificationClick)?.size ?? 0,
    ).toBe(0);

    const navEvents: Array<{ direction: string; fromBrowserView?: boolean }> =
      [];
    const unsubNav = bridge.onNavHistory((payload) => {
      navEvents.push(payload);
    });
    for (const cb of listeners.get(DESKTOP_IPC_CHANNELS.eventNavHistory) ??
      []) {
      cb({}, { direction: 'back', fromBrowserView: true });
      cb({}, { direction: 'forward' });
    }
    expect(navEvents).toEqual([
      { direction: 'back', fromBrowserView: true },
      { direction: 'forward' },
    ]);
    unsubNav();
    expect(listeners.get(DESKTOP_IPC_CHANNELS.eventNavHistory)?.size ?? 0).toBe(
      0,
    );

    const deepLinks: string[] = [];
    const unsubDeepLink = bridge.onDeepLink((payload) => {
      deepLinks.push(payload.url);
    });
    for (const cb of listeners.get(DESKTOP_IPC_CHANNELS.eventDeepLink) ?? []) {
      cb({}, { url: 'ello://pair?v=1&c=abc' });
    }
    expect(deepLinks).toEqual(['ello://pair?v=1&c=abc']);
    unsubDeepLink();
    expect(listeners.get(DESKTOP_IPC_CHANNELS.eventDeepLink)?.size ?? 0).toBe(
      0,
    );

    const updateStatuses: Array<{ latestVersion: string | null }> = [];
    const unsubUpdateStatus = bridge.onUpdateStatus((payload) => {
      updateStatuses.push({ latestVersion: payload.latestVersion });
    });
    for (const cb of listeners.get(DESKTOP_IPC_CHANNELS.eventUpdateStatus) ??
      []) {
      cb(
        {},
        {
          currentVersion: '0.1.0',
          latestVersion: '0.2.0',
          updateAvailable: true,
          releaseUrl: 'https://github.com/LunaY77/ello/releases/tag/v0.2.0',
          checkedAt: '2026-12-27T01:00:00.000Z',
        },
      );
    }
    expect(updateStatuses).toEqual([{ latestVersion: '0.2.0' }]);
    unsubUpdateStatus();
    expect(
      listeners.get(DESKTOP_IPC_CHANNELS.eventUpdateStatus)?.size ?? 0,
    ).toBe(0);
  });
});
