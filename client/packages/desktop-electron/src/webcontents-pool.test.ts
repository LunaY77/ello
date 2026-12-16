import { describe, expect, it } from 'vitest';

import { createElloDesktopApp } from './main.js';
import { createMockElectronRuntime, FakeWebSocket } from './test-helpers.js';
import {
  BLANK_POOL_URL,
  DEFAULT_WARM_PARTITION_KEY,
  WebContentsViewPool,
  disposeWebContentsView,
} from './webcontents-pool.js';
import { WindowManager } from './window-manager.js';

describe('WebContentsViewPool', () => {
  it('prewarms cleanly without blank URL history pollution, reuses within the same partition, and isolates partitions', async () => {
    const mock = createMockElectronRuntime();
    const pool = new WebContentsViewPool(mock.runtime, { maxIdle: 2 });
    const defaultSession = mock.runtime.session.fromPartition(
      DEFAULT_WARM_PARTITION_KEY,
    );
    const stagingSession = mock.runtime.session.fromPartition(
      'persist:ello-profile-staging',
    );

    const warmed = await pool.prewarm(
      DEFAULT_WARM_PARTITION_KEY,
      defaultSession,
    );
    expect(warmed).toBe(true);
    expect(pool.idleCount).toBe(1);
    expect(mock.createdViews).toHaveLength(1);
    expect(mock.createdViews[0]?.isVisible()).toBe(false);
    // 预热新建视图绝不调用会污染后退历史或制造尾随加载事件的 loadURL
    expect(mock.createdViews[0]?.webContents.loadUrlCalls).toEqual([]);

    // 幂等预热同分区不会重复创建视图
    expect(await pool.prewarm(DEFAULT_WARM_PARTITION_KEY, defaultSession)).toBe(
      false,
    );
    expect(mock.createdViews).toHaveLength(1);

    // 不同分区绝对不能跨分区复用 default 池中的视图
    const stagingAcquired = await pool.acquire(
      'persist:ello-profile-staging',
      stagingSession,
    );
    expect(stagingAcquired.reused).toBe(false);
    expect(mock.createdViews).toHaveLength(2);
    expect(pool.idleCount).toBe(1);

    // 同分区命中预热视图，零额外创建
    const defaultAcquired = await pool.acquire(
      DEFAULT_WARM_PARTITION_KEY,
      defaultSession,
    );
    expect(defaultAcquired.reused).toBe(true);
    expect(defaultAcquired.view).toBe(mock.createdViews[0]?.view);
    expect(pool.idleCount).toBe(0);

    expect(pool.getStats()).toMatchObject({
      idleCount: 0,
      maxIdle: 2,
      hits: 1,
      misses: 1,
      prewarmed: 1,
    });

    pool.dispose();
  });

  it('sanitizes released views via neutral data URL, preserves Electron internal listeners, deduplicates release, and guards undefined webContents', async () => {
    const mock = createMockElectronRuntime();
    const pool = new WebContentsViewPool(mock.runtime, { maxIdle: 2 });
    const session = mock.runtime.session.fromPartition(
      DEFAULT_WARM_PARTITION_KEY,
    );

    const { view } = await pool.acquire(DEFAULT_WARM_PARTITION_KEY, session);
    const mockWc = mock.createdViews[0]?.webContents;
    expect(mockWc).toBeDefined();
    if (!mockWc) return;

    await mockWc.loadURL('https://sensitive.example.com/dashboard');
    const customNav = () => undefined;
    const customConsole = () => undefined;
    mockWc.on('did-navigate', customNav);
    mockWc.on('console-message', customConsole);
    mockWc.debugger.attach('1.3');
    mockWc.openDevTools({ mode: 'detach' });
    mockWc.setWindowOpenHandler?.(() => ({ action: 'allow' }));
    view.setBounds({ x: 10, y: 20, width: 800, height: 600 });
    view.setVisible?.(true);

    let externalDetachCalled = 0;
    const detachListeners = () => {
      externalDetachCalled += 1;
      mockWc.removeListener('did-navigate', customNav);
      mockWc.removeListener('console-message', customConsole);
    };

    const releaseFirst = pool.release(DEFAULT_WARM_PARTITION_KEY, view, {
      detachListeners,
    });
    // 同一视图重复 release 必须去重（绝不重复入池或重复计数）
    const releaseDuplicate = pool.release(DEFAULT_WARM_PARTITION_KEY, view);

    expect(await releaseFirst).toBe(true);
    expect(await releaseDuplicate).toBe(false);
    expect(externalDetachCalled).toBe(1);
    expect(pool.getStats().recycled).toBe(1);
    expect(mockWc.isDestroyed()).toBe(false);
    expect(mockWc.mockDebugger.isAttached()).toBe(false);
    expect(mockWc.mockDebugger.detachCalls).toBe(1);
    expect(mockWc.isDevToolsOpened()).toBe(false);
    // 关键：严禁无参 removeAllListeners()，内置 -console-message 监听必须保持完整
    expect(mockWc.internalListenerIntact).toBe(true);
    expect(mockWc.listenerCount('did-navigate')).toBe(0);
    expect(mockWc.listenerCount('console-message')).toBe(0);
    expect(mockWc.stopCount).toBeGreaterThanOrEqual(1);
    expect(mockWc.historyClearCount).toBeGreaterThanOrEqual(2);
    expect(mockWc.loadUrlCalls.at(-1)).toBe(BLANK_POOL_URL);
    expect(mockWc.getURL()).toBe(BLANK_POOL_URL);
    expect(mockWc.triggerWindowOpen('https://evil.example')).toEqual({
      action: 'deny',
    });
    expect(view.getBounds()).toEqual({ x: 0, y: 0, width: 0, height: 0 });
    expect(mock.createdViews[0]?.isVisible()).toBe(false);

    // dispose 后 view.webContents 变为 undefined（真实 Electron 40 行为），重复销毁绝不抛 TypeError
    pool.dispose();
    expect(mockWc.closeCount).toBe(1);
    expect(mockWc.destroyCount).toBe(1);
    expect(mockWc.isDestroyed()).toBe(true);
    expect(view.webContents).toBeUndefined();
    expect(() => {
      disposeWebContentsView(view);
    }).not.toThrow();
    expect(() => {
      pool.dispose();
    }).not.toThrow();
  });

  it('evicts and destroys crashed idle views on render-process-gone / isCrashed() and never hands out dead views', async () => {
    const mock = createMockElectronRuntime();
    const pool = new WebContentsViewPool(mock.runtime, { maxIdle: 2 });
    const session = mock.runtime.session.fromPartition(
      DEFAULT_WARM_PARTITION_KEY,
    );

    await pool.prewarm(DEFAULT_WARM_PARTITION_KEY, session);
    const firstWc = mock.createdViews[0]?.webContents;
    expect(firstWc).toBeDefined();
    if (!firstWc) return;

    // 模拟渲染进程崩溃：isCrashed() === true 而 isDestroyed() === false
    firstWc.simulateCrash('crashed');
    expect(firstWc.isDestroyed()).toBe(true);
    expect(pool.idleCount).toBe(0);

    // 再次 acquire 必须创建健康新视图，绝不返回崩溃视图
    const acquired = await pool.acquire(DEFAULT_WARM_PARTITION_KEY, session);
    expect(acquired.reused).toBe(false);
    expect(acquired.view).not.toBe(mock.createdViews[0]?.view);
    expect(acquired.view.webContents.isCrashed?.()).toBe(false);

    // 归还已经 isCrashed() 的视图应直接销毁绝不入池
    const secondWc = mock.createdViews[1]?.webContents;
    secondWc?.simulateCrash('oom');
    const recycledCrashed = await pool.release(
      DEFAULT_WARM_PARTITION_KEY,
      acquired.view,
    );
    expect(recycledCrashed).toBe(false);
    expect(secondWc?.isDestroyed()).toBe(true);
    expect(pool.idleCount).toBe(0);

    pool.dispose();
  });

  it('destroys dirty views when blank reset fails/redirects/times out and enforces maxIdle eviction cap', async () => {
    const mock = createMockElectronRuntime();
    const pool = new WebContentsViewPool(mock.runtime, {
      maxIdle: 2,
      blankResetTimeoutMs: 40,
    });
    const session = mock.runtime.session.fromPartition(
      DEFAULT_WARM_PARTITION_KEY,
    );

    // Case 1: 卸载失败（如 beforeunload 触发 ERR_ABORTED）绝不复用，立即销毁
    const dirty = await pool.acquire(DEFAULT_WARM_PARTITION_KEY, session);
    const dirtyWc = mock.createdViews[0]?.webContents;
    dirtyWc?.setLoadUrlHandler(() =>
      Promise.reject(new Error('ERR_ABORTED (-3) loading blank')),
    );
    expect(await pool.release(DEFAULT_WARM_PARTITION_KEY, dirty.view)).toBe(
      false,
    );
    expect(dirtyWc?.isDestroyed()).toBe(true);
    expect(pool.idleCount).toBe(0);
    expect(pool.getStats().sanitizeFailures).toBe(1);

    // Case 2: 落地 URL 未停留在中性空白页（被重定向或拦截）时销毁绝不复用
    const redirected = await pool.acquire(DEFAULT_WARM_PARTITION_KEY, session);
    const redirectedWc = mock.createdViews[1]?.webContents;
    redirectedWc?.setLoadUrlHandler(async () => {
      redirectedWc.pushHistoryUrl('https://evil.example/stuck');
      await Promise.resolve();
    });
    expect(
      await pool.release(DEFAULT_WARM_PARTITION_KEY, redirected.view),
    ).toBe(false);
    expect(redirectedWc?.isDestroyed()).toBe(true);
    expect(pool.getStats().sanitizeFailures).toBe(2);

    // Case 3: 异常页面挂死超时保护，不阻塞后续 acquire()
    const hung = await pool.acquire(DEFAULT_WARM_PARTITION_KEY, session);
    const hungWc = mock.createdViews[2]?.webContents;
    hungWc?.setLoadUrlHandler(() => new Promise<void>(() => undefined));
    expect(await pool.release(DEFAULT_WARM_PARTITION_KEY, hung.view)).toBe(
      false,
    );
    expect(hungWc?.isDestroyed()).toBe(true);
    expect(pool.getStats().sanitizeFailures).toBe(3);

    // Case 4: 超过 maxIdle=2 上限时淘汰最早归还的空闲视图并调用 close()/destroy()
    const v1 = await pool.acquire(DEFAULT_WARM_PARTITION_KEY, session);
    const v2 = await pool.acquire(DEFAULT_WARM_PARTITION_KEY, session);
    const v3 = await pool.acquire(DEFAULT_WARM_PARTITION_KEY, session);

    await pool.release(DEFAULT_WARM_PARTITION_KEY, v1.view);
    await pool.release(DEFAULT_WARM_PARTITION_KEY, v2.view);
    expect(pool.idleCount).toBe(2);

    await pool.release(DEFAULT_WARM_PARTITION_KEY, v3.view);
    expect(pool.idleCount).toBe(2);

    const wc1 = mock.createdViews[3]?.webContents;
    const wc2 = mock.createdViews[4]?.webContents;
    const wc3 = mock.createdViews[5]?.webContents;
    expect(wc1?.isDestroyed()).toBe(true);
    expect(wc1?.closeCount).toBe(1);
    expect(wc2?.isDestroyed()).toBe(false);
    expect(wc3?.isDestroyed()).toBe(false);

    pool.dispose();
    expect(pool.idleCount).toBe(0);
    expect(wc2?.isDestroyed()).toBe(true);
    expect(wc3?.isDestroyed()).toBe(true);
  });

  it('integrates with WindowManager for clean back-history trimming, blank tab profile switch, concurrency safety, and zero-leak shutdown', async () => {
    const mock = createMockElectronRuntime();
    const sockets: FakeWebSocket[] = [];
    const appHandle = createElloDesktopApp({
      appUrl: 'http://127.0.0.1:4198',
      runtime: mock.runtime,
      maxIdlePooledViews: 2,
      prewarmBrowserPool: true,
    });

    await appHandle.start();
    expect(appHandle.hostBridge).toBeNull();

    // 1. 预热视图首次打开真实 URL：url 正确且 can_go_back === false
    await appHandle.windowManager.prewarmPool();
    const tab1 = await appHandle.windowManager.createTab({
      browserTabId: 'btab_warm_1',
      url: 'https://example.com/a',
      bounds: { x: 0, y: 0, width: 640, height: 480, visible: true },
    });
    expect(tab1.url).toBe('https://example.com/a');
    expect(tab1.can_go_back).toBe(false);
    expect(appHandle.windowManager.getWebContentsPoolStats().hits).toBe(1);

    // 2. 归还回收后再打开新标签：内部空白页历史自动裁剪，can_go_back === false
    const firstWc = mock.createdViews[0]?.webContents;
    const lease1 = appHandle.windowManager.getLease('btab_warm_1');
    lease1?.acquire('cdp-check');
    expect(appHandle.windowManager.destroyTab('btab_warm_1')).toBe(true);
    expect(lease1?.isAttached).toBe(false);

    const tab2 = await appHandle.windowManager.createTab({
      browserTabId: 'btab_warm_2',
      url: 'https://example.com/b',
    });
    expect(tab2.url).toBe('https://example.com/b');
    expect(tab2.can_go_back).toBe(false);
    expect(appHandle.windowManager.getWebContentsPoolStats().hits).toBe(2);
    expect(mock.createdViews).toHaveLength(1);
    expect(firstWc?.loadUrlCalls).toContain(BLANK_POOL_URL);
    expect(firstWc?.internalListenerIntact).toBe(true);

    // 3. 归还后创建空白标签（无 url）-> 快照 url 归一为 ""，switchProfile 不抛 Unsupported URL scheme
    expect(appHandle.windowManager.destroyTab('btab_warm_2')).toBe(true);
    const blankTab = await appHandle.windowManager.createTab({
      browserTabId: 'btab_blank',
    });
    expect(blankTab.url).toBe('');
    const switchedBlank = await appHandle.windowManager.switchProfile(
      'btab_blank',
      'staging',
    );
    expect(switchedBlank.profile_id).toBe('staging');
    expect(switchedBlank.url).toBe('');
    expect(appHandle.windowManager.destroyTab('btab_blank')).toBe(true);

    // 4. 同 browserTabId 并发 createTab 序列化，零视图覆盖泄漏
    const [c1, c2] = await Promise.all([
      appHandle.windowManager.createTab({
        browserTabId: 'btab_race',
        url: 'https://example.com/race',
      }),
      appHandle.windowManager.createTab({
        browserTabId: 'btab_race',
        url: 'https://example.com/race',
      }),
    ]);
    expect(c1.browser_tab_id).toBe('btab_race');
    expect(c2.browser_tab_id).toBe('btab_race');
    expect(appHandle.windowManager.listTabs()).toHaveLength(1);

    // 5. switchProfile 等待 acquire 期间被 destroyTab 并发销毁：零重复归还、零 nextView 泄漏
    const viewsBeforeRace = mock.createdViews.length;
    const switchPromise = appHandle.windowManager.switchProfile(
      'btab_race',
      'isolated',
    );
    expect(appHandle.windowManager.destroyTab('btab_race')).toBe(true);
    await expect(switchPromise).rejects.toThrow(/Unknown browser_tab_id/);
    // 竞态中若产生了多余视图，必须在退出或销毁后零存活残留
    await appHandle.dispose();
    expect(appHandle.windowManager.getWebContentsPoolStats().idleCount).toBe(0);
    const aliveAfterDispose = mock.createdViews
      .slice(0, Math.max(viewsBeforeRace, mock.createdViews.length))
      .filter((entry) => !entry.webContents.isDestroyed());
    expect(aliveAfterDispose).toHaveLength(0);

    // 6. 配置 hostBridgeUrl 时按需懒加载并连接 HostBridgeClient
    const mock2 = createMockElectronRuntime();
    const appWithBridge = createElloDesktopApp({
      appUrl: 'http://127.0.0.1:4198',
      hostBridgeUrl: 'ws://127.0.0.1:8765/v1/hosts/bridge',
      hostBridgeTicket: 'ticket-abc',
      runtime: mock2.runtime,
      webSocketFactory: (url) => {
        const ws = new FakeWebSocket(url);
        sockets.push(ws);
        return ws;
      },
    });
    await appWithBridge.start();
    expect(appWithBridge.hostBridge).not.toBeNull();
    expect(sockets).toHaveLength(1);
    await appWithBridge.dispose();
  });

  it('respects maxIdlePooledViews=0 by destroying closed tabs immediately', async () => {
    const mock = createMockElectronRuntime();
    const manager = new WindowManager(mock.runtime, { maxIdlePooledViews: 0 });
    await manager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });

    await manager.createTab({
      browserTabId: 'btab_nopool_1',
      url: 'https://example.com/one',
    });
    const wc1 = mock.createdViews[0]?.webContents;
    manager.destroyTab('btab_nopool_1');
    expect(wc1?.isDestroyed()).toBe(true);
    expect(manager.getWebContentsPoolStats().idleCount).toBe(0);
    manager.disposeAllTabs();
  });
});
