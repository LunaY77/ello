import { readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { describe, expect, it } from 'vitest';

import { DESKTOP_IPC_CHANNELS } from './desktop-ipc.js';
import type { ElectronIpcRenderer } from './electron-types.js';
import { createElloDesktopApp } from './main.js';
import { clampZoomFactor, exposeDesktopBridge } from './preload.js';
import { createMockElectronRuntime } from './test-helpers.js';

describe('preload & main bootstrap', () => {
  it('exposes frozen contextIsolated window.elloDesktop without leaking ipcRenderer', async () => {
    const invoked: { channel: string; args: unknown[] }[] = [];
    const listeners = new Map<
      string,
      Set<(event: unknown, ...args: unknown[]) => void>
    >();

    const ipcRenderer: ElectronIpcRenderer = {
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

    const exposed = new Map<string, unknown>();
    const zoomCalls: number[] = [];
    const api = exposeDesktopBridge(
      {
        exposeInMainWorld: (key, value) => {
          exposed.set(key, value);
        },
      },
      ipcRenderer,
      'darwin',
      {
        setZoomFactor: (factor) => {
          zoomCalls.push(factor);
        },
      },
    );

    expect(exposed.get('elloDesktop')).toBe(api);
    expect(Object.isFrozen(api)).toBe(true);
    expect(api.isElectron).toBe(true);
    expect('ipcRenderer' in api).toBe(false);

    // 缩放倍率安全限幅 0.75..1.5，非有限值回退 1
    expect(clampZoomFactor(Number.NaN)).toBe(1);
    expect(api.setZoomFactor(0.2)).toBe(0.75);
    expect(api.setZoomFactor(18 / 14)).toBeCloseTo(18 / 14, 6);
    expect(api.setZoomFactor(3)).toBe(1.5);
    expect(zoomCalls).toEqual([0.75, 18 / 14, 1.5]);

    await api.getLocalApiPort();
    await api.openIn('vscode', '/Users/alice/repo');
    await api.setKeepAwake(true);
    await api.setQuitHold(true);
    await api.switchProfile('btab_01', 'work');
    await api.openDevTools('btab_01', true);
    await api.stopBrowserTab('btab_01');
    await api.readLocalToken();
    await api.proxyHasToken('local');
    await api.showNotification(1, 'Ello', 'Done');
    await api.desktopLog('info', 'boot');

    expect(invoked.map((entry) => entry.channel)).toEqual([
      DESKTOP_IPC_CHANNELS.localApiPort,
      DESKTOP_IPC_CHANNELS.openIn,
      DESKTOP_IPC_CHANNELS.setKeepAwake,
      DESKTOP_IPC_CHANNELS.setQuitHold,
      DESKTOP_IPC_CHANNELS.browserSwitchProfile,
      DESKTOP_IPC_CHANNELS.browserToggleDevTools,
      DESKTOP_IPC_CHANNELS.browserStop,
      DESKTOP_IPC_CHANNELS.localToken,
      DESKTOP_IPC_CHANNELS.proxyHasToken,
      DESKTOP_IPC_CHANNELS.notificationShow,
      DESKTOP_IPC_CHANNELS.desktopLog,
    ]);

    const handoffs: unknown[] = [];
    const unsub = api.onHandoffRequired((payload) => {
      handoffs.push(payload);
    });
    for (const cb of listeners.get(DESKTOP_IPC_CHANNELS.eventHandoffRequired) ??
      []) {
      cb(
        {},
        {
          browser_tab_id: 'btab_01',
          reason: 'passkey',
          origin: 'https://a.test',
        },
      );
    }
    expect(handoffs).toHaveLength(1);
    unsub();
    expect(
      listeners.get(DESKTOP_IPC_CHANNELS.eventHandoffRequired)?.size ?? 0,
    ).toBe(0);
  });

  it('keeps sandbox preload-entry.ts self-contained with 100% matching IPC channel names', () => {
    const currentDir = path.dirname(fileURLToPath(import.meta.url));
    const source = readFileSync(
      path.join(currentDir, 'preload-entry.ts'),
      'utf8',
    );

    // sandbox: true 下禁止任何非 electron 模块导入
    const imports = [...source.matchAll(/from\s+['"]([^'"]+)['"]/g)].map(
      (match) => match[1],
    );
    expect(imports).toEqual(['electron']);

    for (const channel of Object.values(DESKTOP_IPC_CHANNELS)) {
      expect(source).toContain(`'${channel}'`);
    }
  });

  it('starts and disposes createElloDesktopApp cleanly with single-instance lock, tray, notification, and Quit: Hold', async () => {
    const mock = createMockElectronRuntime();
    const appHandle = createElloDesktopApp({
      appUrl: 'http://127.0.0.1:4198',
      runtime: mock.runtime,
      platform: 'darwin',
    });

    const { cdpPort, acquiredLock } = await appHandle.start();
    expect(acquiredLock).toBe(true);
    expect(cdpPort).toBeGreaterThan(0);
    expect(appHandle.windowManager.getMainWindow()).not.toBeNull();
    expect(mock.trayCreatedCount).toBe(1);

    // 触发系统通知及点击事件
    const notifyHandler = mock.ipcHandlers.get(
      DESKTOP_IPC_CHANNELS.notificationShow,
    );
    notifyHandler?.({}, 42, '测试通知', '正文');
    expect(mock.shownNotifications).toHaveLength(1);
    mock.shownNotifications[0]?.triggerClick();
    expect(
      mock
        .getMainWebContents()
        ?.sentMessages.some(
          (m) => m.channel === DESKTOP_IPC_CHANNELS.eventNotificationClick,
        ),
    ).toBe(true);

    // second-instance / activate 聚焦主窗口
    const beforeFocus = mock.mainWindowFocusCount;
    mock.triggerSecondInstance();
    mock.triggerActivate();
    expect(mock.mainWindowFocusCount).toBeGreaterThan(beforeFocus);

    appHandle.quitHold.setEnabled(true);
    const firstQuit = mock.triggerBeforeQuit();
    expect(firstQuit.prevented).toBe(true);

    await appHandle.dispose();
    expect(appHandle.cdpProxy.port).toBeNull();
    expect(mock.ipcHandlers.size).toBe(0);
    expect(mock.trayDestroyedCount).toBe(1);
  });

  it('exits immediately when single-instance lock is already held', async () => {
    const mock = createMockElectronRuntime();
    mock.setSingleInstanceLockResult(false);
    const appHandle = createElloDesktopApp({
      appUrl: 'http://127.0.0.1:4198',
      runtime: mock.runtime,
    });

    const res = await appHandle.start();
    expect(res).toEqual({ cdpPort: 0, acquiredLock: false });
    expect(mock.quitCalls).toBe(1);
    expect(appHandle.windowManager.getMainWindow()).toBeNull();
  });
});
