import { describe, expect, it } from 'vitest';

import { DESKTOP_IPC_CHANNELS } from './desktop-ipc.js';
import { createMockElectronRuntime } from './test-helpers.js';
import {
  WindowManager,
  buildProfilePartitionKey,
  isErrAborted,
  sanitizeBounds,
  sanitizeBrowserUserAgent,
  validateBrowserNavigationUrl,
} from './window-manager.js';

describe('WindowManager', () => {
  it('validates isolated profile partitions, http(s) URLs, UA sanitization, and ERR_ABORTED detection', () => {
    expect(buildProfilePartitionKey('work-1')).toEqual({
      profileId: 'work-1',
      partitionKey: 'persist:ello-profile-work-1',
    });
    expect(() => buildProfilePartitionKey('../escape')).toThrow(
      /Invalid browser profile id/,
    );
    expect(validateBrowserNavigationUrl('http://localhost:5173')).toBe(
      'http://localhost:5173/',
    );
    expect(() => validateBrowserNavigationUrl('javascript:alert(1)')).toThrow(
      /Unsupported URL scheme/,
    );
    expect(() => validateBrowserNavigationUrl('file:///etc/passwd')).toThrow(
      /Unsupported URL scheme/,
    );
    expect(
      sanitizeBounds({ x: -10.4, y: 42.6, width: 640.2, height: Number.NaN }),
    ).toEqual({ x: 0, y: 43, width: 640, height: 0 });

    expect(
      sanitizeBrowserUserAgent(
        'Mozilla/5.0 Chrome/136.0.0.0 Electron/40.10.6 Safari/537.36',
      ),
    ).toBe('Mozilla/5.0 Chrome/136.0.0.0 Safari/537.36');

    expect(isErrAborted({ code: 'ERR_ABORTED', errno: -3 })).toBe(true);
    expect(isErrAborted(new Error('ERR_ABORTED (-3) loading'))).toBe(true);
    expect(isErrAborted(new Error('ERR_NAME_NOT_RESOLVED (-105)'))).toBe(false);
  });

  it('manages WebContentsView tabs, bounds sync, DevTools, profile switch, and clean disposal', async () => {
    const mock = createMockElectronRuntime();
    const manager = new WindowManager(mock.runtime);
    await manager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });

    const tab = await manager.createTab({
      browserTabId: 'btab_main01',
      profileId: 'default',
      url: 'http://localhost:5173',
      bounds: { x: 800, y: 84, width: 620, height: 780, visible: true },
    });
    expect(tab.browser_tab_id).toBe('btab_main01');
    expect(tab.partition_key).toBe('persist:ello-profile-default');
    expect(tab.visible).toBe(true);
    expect(tab.bounds).toEqual({ x: 800, y: 84, width: 620, height: 780 });
    expect(mock.childViews.size).toBe(1);

    // 验证 Electron/ 标识已从 User-Agent 移除
    const firstWc = mock.createdViews[0]?.webContents;
    expect(firstWc?.userAgent).not.toContain('Electron/');

    // Toggle DevTools
    const withDevTools = manager.toggleDevTools('btab_main01');
    expect(withDevTools.devtools_open).toBe(true);
    const withoutDevTools = manager.toggleDevTools('btab_main01', false);
    expect(withoutDevTools.devtools_open).toBe(false);

    // Navigate and test Back/Forward history
    await manager.navigate('btab_main01', 'https://example.com/docs');
    const afterBack = manager.navigateHistory('btab_main01', 'back');
    expect(afterBack.url).toBe('http://localhost:5173/');
    expect(afterBack.can_go_forward).toBe(true);

    // Hide view when bounds become invisible
    const hidden = manager.setTabBounds('btab_main01', {
      x: 800,
      y: 84,
      width: 620,
      height: 780,
      visible: false,
    });
    expect(hidden.visible).toBe(false);
    expect(mock.childViews.size).toBe(0);

    // Switch isolated profile recreates WebContentsView under new partition and preserves URL
    const firstLease = manager.getLease('btab_main01');
    firstLease?.acquire('cdp-test');
    const switched = await manager.switchProfile('btab_main01', 'staging');
    expect(switched.profile_id).toBe('staging');
    expect(switched.partition_key).toBe('persist:ello-profile-staging');
    expect(switched.url).toBe('http://localhost:5173/');
    expect(firstLease?.isAttached).toBe(false);
    expect(mock.createdPartitions).toEqual([
      'persist:ello-profile-default',
      'persist:ello-profile-staging',
    ]);

    // Dispose cleans up all views
    const closedTabs: string[] = [];
    manager.onTabClosed((id) => closedTabs.push(id));
    manager.disposeAllTabs();
    expect(closedTabs).toEqual(['btab_main01']);
    expect(manager.listTabs()).toHaveLength(0);
  });

  it('forwards webContents lifecycle events, ignores non-main-frame and ERR_ABORTED (-3), and handles _blank in-tab', async () => {
    const mock = createMockElectronRuntime();
    const manager = new WindowManager(mock.runtime);
    await manager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });

    await manager.createTab({
      browserTabId: 'btab_events',
      url: 'https://www.baidu.com',
      bounds: { x: 400, y: 80, width: 600, height: 600, visible: true },
    });

    const tabWc = mock.createdViews[0]?.webContents;
    const mainWc = mock.getMainWebContents();
    expect(tabWc).toBeDefined();
    expect(mainWc).toBeDefined();
    if (!tabWc || !mainWc) return;

    // 模拟重定向 ERR_ABORTED 不应抛错
    tabWc.setLoadUrlHandler(() => {
      const err = new Error('ERR_ABORTED (-3) loading') as Error & {
        code?: string;
        errno?: number;
      };
      err.code = 'ERR_ABORTED';
      err.errno = -3;
      return Promise.reject(err);
    });
    const abortedResult = await manager.navigate(
      'btab_events',
      'http://baidu.com',
    );
    expect(abortedResult.load_error).toBeNull();
    tabWc.setLoadUrlHandler(null);

    // 生命周期事件同步至渲染器
    tabWc.emit('did-start-loading');
    tabWc.pushHistoryUrl('https://www.baidu.com/');
    tabWc.emit('did-navigate', {}, 'https://www.baidu.com/');
    tabWc.setTitle('百度一下，你就知道');
    tabWc.emit('page-title-updated', {}, '百度一下，你就知道');
    tabWc.emit('did-stop-loading');

    const latestEvents = mainWc.sentMessages.filter(
      (msg) => msg.channel === DESKTOP_IPC_CHANNELS.eventTabUpdated,
    );
    const lastSnapshot = latestEvents.at(-1)?.args[0] as {
      title: string;
      url: string;
      is_loading: boolean;
      load_error: unknown;
    };
    expect(lastSnapshot.url).toBe('https://www.baidu.com/');
    expect(lastSnapshot.title).toBe('百度一下，你就知道');
    expect(lastSnapshot.is_loading).toBe(false);
    expect(lastSnapshot.load_error).toBeNull();

    // 非主框架失败与 -3 ERR_ABORTED 被忽略
    tabWc.emit(
      'did-fail-load',
      {},
      -105,
      'ERR_NAME_NOT_RESOLVED',
      'https://sub.test',
      false,
    );
    tabWc.emit(
      'did-fail-load',
      {},
      -3,
      'ERR_ABORTED',
      'https://www.baidu.com/',
      true,
    );
    expect(manager.listTabs()[0]?.load_error).toBeNull();

    // 主框架真实失败应写入 load_error
    tabWc.emit(
      'did-fail-load',
      {},
      -105,
      'ERR_NAME_NOT_RESOLVED',
      'https://bad.invalid/',
      true,
    );
    expect(manager.listTabs()[0]?.load_error).toEqual({
      code: 'ERR_NAME_NOT_RESOLVED',
      message: 'ERR_NAME_NOT_RESOLVED',
      url: 'https://bad.invalid/',
    });

    // stopLoading 停止加载并清除 loading 态
    tabWc.emit('did-start-loading');
    const stopped = manager.stopLoading('btab_events');
    expect(stopped.is_loading).toBe(false);
    expect(tabWc.stopCount).toBe(1);

    // _blank 链接在当前 WebContentsView 打开并阻止弹出新窗口
    const decision = tabWc.triggerWindowOpen('https://news.baidu.com/');
    expect(decision).toEqual({ action: 'deny' });
    await Promise.resolve();
    expect(tabWc.getURL()).toBe('https://news.baidu.com/');
  });

  it('hides main window instead of closing on macOS until quitting', async () => {
    const mock = createMockElectronRuntime();
    const manager = new WindowManager(mock.runtime, { platform: 'darwin' });
    await manager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });

    const firstClose = mock.triggerMainWindowClose();
    expect(firstClose.prevented).toBe(true);
    expect(mock.mainWindowVisible).toBe(false);

    manager.showAndFocusMainWindow();
    expect(mock.mainWindowVisible).toBe(true);

    manager.setQuitting(true);
    const quitClose = mock.triggerMainWindowClose();
    expect(quitClose.prevented).toBe(false);
  });
});
