import { describe, expect, it } from 'vitest';

import { DESKTOP_IPC_CHANNELS } from './desktop-ipc.js';
import type { ElectronIpcRenderer } from './electron-types.js';
import { createElloDesktopApp } from './main.js';
import { exposeDesktopBridge } from './preload.js';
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
    const api = exposeDesktopBridge(
      {
        exposeInMainWorld: (key, value) => {
          exposed.set(key, value);
        },
      },
      ipcRenderer,
      'darwin',
    );

    expect(exposed.get('elloDesktop')).toBe(api);
    expect(Object.isFrozen(api)).toBe(true);
    expect(api.isElectron).toBe(true);
    expect('ipcRenderer' in api).toBe(false);

    await api.openIn('vscode', '/Users/alice/repo');
    await api.setKeepAwake(true);
    await api.setQuitHold(true);
    await api.switchProfile('btab_01', 'work');
    await api.openDevTools('btab_01', true);

    expect(invoked.map((entry) => entry.channel)).toEqual([
      DESKTOP_IPC_CHANNELS.openIn,
      DESKTOP_IPC_CHANNELS.setKeepAwake,
      DESKTOP_IPC_CHANNELS.setQuitHold,
      DESKTOP_IPC_CHANNELS.browserSwitchProfile,
      DESKTOP_IPC_CHANNELS.browserToggleDevTools,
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

  it('starts and disposes createElloDesktopApp cleanly with Quit: Hold wired', async () => {
    const mock = createMockElectronRuntime();
    const appHandle = createElloDesktopApp({
      appUrl: 'http://127.0.0.1:4198',
      runtime: mock.runtime,
    });

    const { cdpPort } = await appHandle.start();
    expect(cdpPort).toBeGreaterThan(0);
    expect(appHandle.windowManager.getMainWindow()).not.toBeNull();

    appHandle.quitHold.setEnabled(true);
    const firstQuit = mock.triggerBeforeQuit();
    expect(firstQuit.prevented).toBe(true);

    await appHandle.dispose();
    expect(appHandle.cdpProxy.port).toBeNull();
    expect(mock.ipcHandlers.size).toBe(0);
  });
});
