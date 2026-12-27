import {
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import vm from 'node:vm';

import { describe, expect, it } from 'vitest';

import { buildSelfContainedPreloadBundle } from '../scripts/finalize-preload.mjs';

import { DESKTOP_IPC_CHANNELS } from './desktop-ipc.js';
import {
  buildElloApplicationMenuTemplate,
  buildTrayMenuTemplate,
  resolveDesktopLocale,
  trayMenuLabels,
  type ElectronIpcRenderer,
} from './electron-types.js';
import { createElloDesktopApp, persistLocale } from './main.js';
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
    expect('readLocalToken' in api).toBe(false);
    expect('loadRemoteToken' in api).toBe(false);
    expect('confirmQuit' in api).toBe(false);
    expect('getDesktopState' in api).toBe(false);
    expect('switchProfile' in api).toBe(false);
    expect('getBrowserCdpEndpoint' in api).toBe(false);

    // 缩放倍率安全限幅 0.75..1.5，非有限值或非正数回退 1，并同步向主进程发送 setZoomFactor IPC
    expect(clampZoomFactor(Number.NaN)).toBe(1);
    expect(clampZoomFactor(0)).toBe(1);
    expect(clampZoomFactor(-1)).toBe(1);
    expect(api.setZoomFactor(0.2)).toBe(0.75);
    expect(api.setZoomFactor(18 / 14)).toBeCloseTo(18 / 14, 6);
    expect(api.setZoomFactor(3)).toBe(1.5);
    expect(zoomCalls).toEqual([0.75, 18 / 14, 1.5]);

    await api.getLocalApiPort();
    await api.openIn('vscode', '/Users/alice/repo');
    await api.setKeepAwake(true);
    await api.setQuitHold(true);
    await api.openDevTools('btab_01', true);
    await api.stopBrowserTab('btab_01');
    await api.proxyHasToken('local');
    await api.saveRemoteToken('remote-secret');
    await api.showNotification(1, 'Ello', 'Done');
    await api.desktopLog('info', 'boot');
    await api.setThemeSource('dark');
    await api.setLocale('en');
    await api.setUnreadBadge({ count: 2, hasNeedsYou: true });
    await api.focusWindow();
    await api.resolveBrowserDownload('btab_01', 'dl_1', 'allow');
    await api.captureBrowserFreezeFrame('btab_01');
    await api.getUpdateStatus();
    await api.checkForUpdates();
    await api.consumePendingDeepLinks();

    expect(invoked.map((entry) => entry.channel)).toEqual([
      DESKTOP_IPC_CHANNELS.setZoomFactor,
      DESKTOP_IPC_CHANNELS.setZoomFactor,
      DESKTOP_IPC_CHANNELS.setZoomFactor,
      DESKTOP_IPC_CHANNELS.localApiPort,
      DESKTOP_IPC_CHANNELS.openIn,
      DESKTOP_IPC_CHANNELS.setKeepAwake,
      DESKTOP_IPC_CHANNELS.setQuitHold,
      DESKTOP_IPC_CHANNELS.browserToggleDevTools,
      DESKTOP_IPC_CHANNELS.browserStop,
      DESKTOP_IPC_CHANNELS.proxyHasToken,
      DESKTOP_IPC_CHANNELS.remoteTokenSave,
      DESKTOP_IPC_CHANNELS.notificationShow,
      DESKTOP_IPC_CHANNELS.desktopLog,
      DESKTOP_IPC_CHANNELS.setThemeSource,
      DESKTOP_IPC_CHANNELS.setLocale,
      DESKTOP_IPC_CHANNELS.setUnreadBadge,
      DESKTOP_IPC_CHANNELS.windowFocus,
      DESKTOP_IPC_CHANNELS.browserResolveDownload,
      DESKTOP_IPC_CHANNELS.browserCaptureFreezeFrame,
      DESKTOP_IPC_CHANNELS.getUpdateStatus,
      DESKTOP_IPC_CHANNELS.checkForUpdates,
      DESKTOP_IPC_CHANNELS.consumePendingDeepLinks,
    ]);
    expect(invoked.slice(0, 3)).toEqual([
      { channel: DESKTOP_IPC_CHANNELS.setZoomFactor, args: [0.75] },
      { channel: DESKTOP_IPC_CHANNELS.setZoomFactor, args: [18 / 14] },
      { channel: DESKTOP_IPC_CHANNELS.setZoomFactor, args: [1.5] },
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

  it('keeps sandbox preload-entry.ts consuming @ello/desktop-contract and bundles into a zero-external-require CJS file', async () => {
    const currentDir = path.dirname(fileURLToPath(import.meta.url));
    const source = readFileSync(
      path.join(currentDir, 'preload-entry.ts'),
      'utf8',
    );

    // 源码仅依赖 electron 与共享契约包，不再手抄 40 个通道字符串
    const imports = [...source.matchAll(/from\s+['"]([^'"]+)['"]/g)]
      .map((match) => match[1])
      .sort();
    expect(imports).toEqual(['@ello/desktop-contract', 'electron']);
    expect(source).not.toContain('ello:desktop:');

    // 使用 @ello/desktop-contract 编译产物在严格 sandbox: true 模拟环境中执行单文件 CJS 产物
    const contractCjsPath = path.resolve(
      currentDir,
      '../../desktop-contract/dist/cjs/runtime.js',
    );
    const contractCjs = readFileSync(contractCjsPath, 'utf8');
    const simulatedPreloadJs = `
      "use strict";
      Object.defineProperty(exports, "__esModule", { value: true });
      const desktop_contract_1 = require("@ello/desktop-contract");
      const electron_1 = require("electron");
      const api = (0, desktop_contract_1.createElloDesktopBridge)({
        ipcRenderer: electron_1.ipcRenderer,
        platform: process.platform,
        webFrame: electron_1.webFrame,
      });
      electron_1.contextBridge.exposeInMainWorld("elloDesktop", api);
    `;

    const bundle = buildSelfContainedPreloadBundle(
      simulatedPreloadJs,
      contractCjs,
    );

    // 校验最终单文件产物除唯一 require("electron") 外没有任何其他 require，且无已下线死 IPC 残留
    const bundleRequires = [
      ...bundle.matchAll(/\brequire\(\s*(['"])([^'"]+)\1\s*\)/g),
    ].map((match) => match[2]);
    expect(bundleRequires).toEqual(['electron']);
    expect(bundle).not.toContain('ello:desktop:confirm-quit');
    expect(bundle).not.toContain('ello:desktop:get-state');
    expect(bundle).not.toContain('ello:desktop:browser:get-cdp-endpoint');
    expect(bundle).not.toContain('ello:desktop:browser:switch-profile');

    const exposed = new Map<string, Record<string, unknown>>();
    const invoked: { channel: string; args: unknown[] }[] = [];
    const zoomCalls: number[] = [];

    const sandboxRequire = (id: string) => {
      if (id !== 'electron') {
        throw new Error(`sandbox: true blocked require(${id})`);
      }
      return {
        contextBridge: {
          exposeInMainWorld: (key: string, value: Record<string, unknown>) => {
            exposed.set(key, value);
          },
        },
        ipcRenderer: {
          invoke: (channel: string, ...args: unknown[]) => {
            invoked.push({ channel, args });
            return Promise.resolve(true);
          },
          on: () => undefined,
          removeListener: () => undefined,
        },
        webFrame: {
          setZoomFactor: (factor: number) => {
            zoomCalls.push(factor);
          },
        },
      };
    };

    const moduleObj = { exports: {} };
    vm.runInNewContext(bundle, {
      require: sandboxRequire,
      module: moduleObj,
      exports: moduleObj.exports,
      process: { platform: 'darwin' },
    });

    const bridge = exposed.get('elloDesktop');
    expect(bridge).toBeDefined();
    expect(Object.isFrozen(bridge)).toBe(true);
    expect(bridge && 'readLocalToken' in bridge).toBe(false);
    expect(bridge && 'loadRemoteToken' in bridge).toBe(false);

    const setZoom = bridge?.setZoomFactor as (factor: number) => number;
    for (const fontSize of [12, 13, 14, 15, 18]) {
      const expected = fontSize / 14;
      expect(setZoom(expected)).toBeCloseTo(expected, 6);
    }
    expect(zoomCalls).toEqual([12 / 14, 13 / 14, 1, 15 / 14, 18 / 14]);

    const proxyHasToken = bridge?.proxyHasToken as (
      src: string,
    ) => Promise<boolean>;
    await proxyHasToken('local');
    const captureFreezeFrame = bridge?.captureBrowserFreezeFrame as (
      tabId: string,
    ) => Promise<unknown>;
    await captureFreezeFrame('btab_01');
    expect(invoked).toEqual([
      { channel: DESKTOP_IPC_CHANNELS.setZoomFactor, args: [12 / 14] },
      { channel: DESKTOP_IPC_CHANNELS.setZoomFactor, args: [13 / 14] },
      { channel: DESKTOP_IPC_CHANNELS.setZoomFactor, args: [1] },
      { channel: DESKTOP_IPC_CHANNELS.setZoomFactor, args: [15 / 14] },
      { channel: DESKTOP_IPC_CHANNELS.setZoomFactor, args: [18 / 14] },
      { channel: DESKTOP_IPC_CHANNELS.proxyHasToken, args: ['local'] },
      {
        channel: DESKTOP_IPC_CHANNELS.browserCaptureFreezeFrame,
        args: ['btab_01'],
      },
    ]);
  });

  it('builds application menu without default zoomIn/zoomOut/resetZoom roles and wires History Back/Forward across platforms', () => {
    for (const targetPlatform of ['darwin', 'win32', 'linux'] as const) {
      const triggered: string[] = [];
      const template = buildElloApplicationMenuTemplate(targetPlatform, {
        onNavHistory: (direction) => {
          triggered.push(direction);
        },
      });
      const allRoles = new Set<string>();
      for (const item of template) {
        if (typeof item.role === 'string') {
          allRoles.add(item.role.toLowerCase());
        }
        if (Array.isArray(item.submenu)) {
          for (const sub of item.submenu as Record<string, unknown>[]) {
            if (typeof sub.role === 'string') {
              allRoles.add(sub.role.toLowerCase());
            }
          }
        }
      }
      expect(allRoles.has('editmenu')).toBe(true);
      expect(allRoles.has('filemenu')).toBe(true);
      expect(allRoles.has('windowmenu')).toBe(true);
      expect(allRoles.has('appmenu')).toBe(targetPlatform === 'darwin');
      expect(allRoles.has('zoomin')).toBe(false);
      expect(allRoles.has('zoomout')).toBe(false);
      expect(allRoles.has('resetzoom')).toBe(false);

      const historyMenu = template.find((item) => item.label === 'History');
      expect(historyMenu).toBeDefined();
      const historyItems = (historyMenu?.submenu ?? []) as Array<
        Record<string, unknown>
      >;
      const backItem = historyItems.find((item) => item.label === 'Back');
      const forwardItem = historyItems.find((item) => item.label === 'Forward');
      expect(backItem?.accelerator).toBe(
        targetPlatform === 'darwin' ? 'Command+[' : 'Alt+Left',
      );
      expect(forwardItem?.accelerator).toBe(
        targetPlatform === 'darwin' ? 'Command+]' : 'Alt+Right',
      );
      if (targetPlatform === 'darwin') {
        expect(backItem?.registerAccelerator).toBeUndefined();
        expect(forwardItem?.registerAccelerator).toBeUndefined();
      } else {
        expect(backItem?.registerAccelerator).toBe(false);
        expect(forwardItem?.registerAccelerator).toBe(false);
      }

      (backItem?.click as (() => void) | undefined)?.();
      (forwardItem?.click as (() => void) | undefined)?.();
      expect(triggered).toEqual(['back', 'forward']);
    }
  });

  it('starts and disposes createElloDesktopApp cleanly with single-instance lock, tray, notification, and Quit: Hold', async () => {
    const userDataDir = mkdtempSync(path.join(tmpdir(), 'ello-preload-test-'));
    try {
      const mock = createMockElectronRuntime({ userDataDir });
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
      expect(mock.trayLocale).toBe('zh-CN');
      expect(mock.applicationMenuConfiguredCount).toBe(1);

      const mainWc = mock.getMainWebContents() as unknown as {
        mainFrame?: { frameId: number };
      } | null;
      const mainFrame = { frameId: 1 };
      if (mainWc) {
        mainWc.mainFrame = mainFrame;
      }
      const mainEvent = { sender: mainWc, senderFrame: mainFrame };

      // 切换语言 IPC 同步更新 WindowManager 与托盘菜单语言
      const setLocaleHandler = mock.ipcHandlers.get(
        DESKTOP_IPC_CHANNELS.setLocale,
      );
      expect(setLocaleHandler?.(mainEvent, 'en')).toEqual({ locale: 'en' });
      expect(appHandle.windowManager.getLocale()).toBe('en');
      expect(mock.trayLocale).toBe('en');

      // 触发系统通知及点击事件
      const notifyHandler = mock.ipcHandlers.get(
        DESKTOP_IPC_CHANNELS.notificationShow,
      );
      notifyHandler?.(mainEvent, 42, '测试通知', '正文');
      expect(mock.shownNotifications).toHaveLength(1);
      mock.shownNotifications[0]?.triggerClick();
      expect(
        mock
          .getMainWebContents()
          ?.sentMessages.some(
            (m) => m.channel === DESKTOP_IPC_CHANNELS.eventNotificationClick,
          ),
      ).toBe(true);

      // 触发原生 History 菜单前进/后退并通过 IPC 转发至主渲染进程（含嵌套浏览器聚焦标记）
      mock.triggerNavHistoryMenu('back');
      expect(
        mock
          .getMainWebContents()
          ?.sentMessages.filter(
            (m) => m.channel === DESKTOP_IPC_CHANNELS.eventNavHistory,
          ),
      ).toEqual([
        {
          channel: DESKTOP_IPC_CHANNELS.eventNavHistory,
          args: [{ direction: 'back' }],
        },
      ]);

      await appHandle.windowManager.createTab({
        browserTabId: 'btab_nav_focus',
        url: 'http://localhost:5173',
        bounds: { x: 0, y: 0, width: 640, height: 480, visible: true },
      });
      mock.createdViews[0]?.webContents.setFocused(true);
      mock.triggerNavHistoryMenu('forward');
      expect(
        mock
          .getMainWebContents()
          ?.sentMessages.filter(
            (m) => m.channel === DESKTOP_IPC_CHANNELS.eventNavHistory,
          )
          .at(-1),
      ).toEqual({
        channel: DESKTOP_IPC_CHANNELS.eventNavHistory,
        args: [{ direction: 'forward', fromBrowserView: true }],
      });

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
    } finally {
      rmSync(userDataDir, { recursive: true, force: true });
    }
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

  it('builds bilingual tray menu templates and normalizes OS locale strings', () => {
    expect(resolveDesktopLocale('en-US')).toBe('en');
    expect(resolveDesktopLocale('en')).toBe('en');
    expect(resolveDesktopLocale('zh-CN')).toBe('zh-CN');
    expect(resolveDesktopLocale(undefined)).toBe('zh-CN');

    expect(trayMenuLabels('zh-CN')).toEqual({
      show: '显示 Ello',
      quit: '退出 Ello',
    });
    expect(trayMenuLabels('en')).toEqual({
      show: 'Show Ello',
      quit: 'Quit Ello',
    });

    const zhTemplate = buildTrayMenuTemplate({
      locale: 'zh-CN',
      onShow: () => undefined,
      onQuit: () => undefined,
    });
    expect(zhTemplate.map((item) => item.label)).toEqual([
      '显示 Ello',
      undefined,
      '退出 Ello',
    ]);

    const enTemplate = buildTrayMenuTemplate({
      locale: 'en',
      onShow: () => undefined,
      onQuit: () => undefined,
    });
    expect(enTemplate.map((item) => item.label)).toEqual([
      'Show Ello',
      undefined,
      'Quit Ello',
    ]);
  });

  it('cleans up temporary .tmp files if persistLocale fails during atomic rename', () => {
    const userDataDir = mkdtempSync(
      path.join(tmpdir(), 'ello-persist-locale-'),
    );
    try {
      // 将目标缓存文件名占为目录，确保 renameSync 必然抛出 EISDIR/EPERM，验证 catch 路径彻底清理 .tmp 残留
      mkdirSync(path.join(userDataDir, 'window-locale.json'));
      persistLocale(userDataDir, 'en');
      const entries = readdirSync(userDataDir);
      expect(entries.filter((name) => name.includes('.tmp-'))).toEqual([]);
      expect(entries).toEqual(['window-locale.json']);
    } finally {
      rmSync(userDataDir, { recursive: true, force: true });
    }
  });
});
