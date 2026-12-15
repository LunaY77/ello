import { describe, expect, it } from 'vitest';

import { createElloDesktopApp } from './main.js';
import { createMockElectronRuntime, FakeWebSocket } from './test-helpers.js';
import {
  BLANK_POOL_URL,
  DEFAULT_WARM_PARTITION_KEY,
  WebContentsViewPool,
} from './webcontents-pool.js';
import { WindowManager } from './window-manager.js';

describe('WebContentsViewPool', () => {
  it('prewarms, reuses within the same partition, and isolates different partitions', async () => {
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
    expect(mock.createdViews[0]?.webContents.loadUrlCalls).toEqual([
      BLANK_POOL_URL,
    ]);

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

  it('sanitizes released views before recycling (about:blank, debugger detach, DevTools close, listener & history clear)', async () => {
    const mock = createMockElectronRuntime();
    const pool = new WebContentsViewPool(mock.runtime, { maxIdle: 2 });
    const session = mock.runtime.session.fromPartition(
      DEFAULT_WARM_PARTITION_KEY,
    );

    const { view } = await pool.acquire(DEFAULT_WARM_PARTITION_KEY, session);
    const mockWc = mock.createdViews[0]?.webContents;
    expect(mockWc).toBeDefined();
    if (!mockWc) return;

    // 模拟脏页面状态：已加载站点、挂载动态监听、附加 debugger、开启 DevTools 与弹窗 handler
    await mockWc.loadURL('https://sensitive.example.com/dashboard');
    mockWc.on('did-navigate', () => undefined);
    mockWc.on('console-message', () => undefined);
    mockWc.debugger.attach('1.3');
    mockWc.openDevTools({ mode: 'detach' });
    mockWc.setWindowOpenHandler?.(() => ({ action: 'allow' }));
    view.setBounds({ x: 10, y: 20, width: 800, height: 600 });
    view.setVisible?.(true);

    let externalDetachCalled = 0;
    const recycled = await pool.release(DEFAULT_WARM_PARTITION_KEY, view, {
      detachListeners: () => {
        externalDetachCalled += 1;
      },
    });

    expect(recycled).toBe(true);
    expect(externalDetachCalled).toBe(1);
    expect(mockWc.isDestroyed()).toBe(false);
    expect(mockWc.mockDebugger.isAttached()).toBe(false);
    expect(mockWc.mockDebugger.detachCalls).toBe(1);
    expect(mockWc.isDevToolsOpened()).toBe(false);
    expect(mockWc.listenerCount()).toBe(0);
    expect(mockWc.stopCount).toBeGreaterThanOrEqual(1);
    expect(mockWc.historyClearCount).toBeGreaterThanOrEqual(2);
    expect(mockWc.loadUrlCalls.at(-1)).toBe(BLANK_POOL_URL);
    expect(mockWc.getURL()).toBe('');
    expect(mockWc.triggerWindowOpen('https://evil.example')).toEqual({
      action: 'deny',
    });
    expect(view.getBounds()).toEqual({ x: 0, y: 0, width: 0, height: 0 });
    expect(mock.createdViews[0]?.isVisible()).toBe(false);

    pool.dispose();
    expect(mockWc.closeCount).toBe(1);
    expect(mockWc.destroyCount).toBe(1);
    expect(mockWc.isDestroyed()).toBe(true);
  });

  it('destroys dirty views when about:blank reset fails and enforces maxIdle eviction cap', async () => {
    const mock = createMockElectronRuntime();
    const pool = new WebContentsViewPool(mock.runtime, { maxIdle: 2 });
    const session = mock.runtime.session.fromPartition(
      DEFAULT_WARM_PARTITION_KEY,
    );

    // Case 1: about:blank 卸载失败时绝不复用，立即彻底销毁
    const dirty = await pool.acquire(DEFAULT_WARM_PARTITION_KEY, session);
    const dirtyWc = mock.createdViews[0]?.webContents;
    dirtyWc?.setLoadUrlHandler(() =>
      Promise.reject(new Error('Renderer crashed during unload')),
    );
    const recycledDirty = await pool.release(
      DEFAULT_WARM_PARTITION_KEY,
      dirty.view,
    );
    expect(recycledDirty).toBe(false);
    expect(dirtyWc?.isDestroyed()).toBe(true);
    expect(pool.idleCount).toBe(0);
    expect(pool.getStats().sanitizeFailures).toBe(1);

    // Case 2: 超过 maxIdle=2 上限时淘汰最早归还的空闲视图并调用 close()/destroy()
    const v1 = await pool.acquire(DEFAULT_WARM_PARTITION_KEY, session);
    const v2 = await pool.acquire(DEFAULT_WARM_PARTITION_KEY, session);
    const v3 = await pool.acquire(DEFAULT_WARM_PARTITION_KEY, session);

    await pool.release(DEFAULT_WARM_PARTITION_KEY, v1.view);
    await pool.release(DEFAULT_WARM_PARTITION_KEY, v2.view);
    expect(pool.idleCount).toBe(2);

    await pool.release(DEFAULT_WARM_PARTITION_KEY, v3.view);
    expect(pool.idleCount).toBe(2);

    const wc1 = mock.createdViews[1]?.webContents;
    const wc2 = mock.createdViews[2]?.webContents;
    const wc3 = mock.createdViews[3]?.webContents;
    expect(wc1?.isDestroyed()).toBe(true);
    expect(wc1?.closeCount).toBe(1);
    expect(wc2?.isDestroyed()).toBe(false);
    expect(wc3?.isDestroyed()).toBe(false);

    // dispose 彻底销毁剩余空闲视图
    pool.dispose();
    expect(pool.idleCount).toBe(0);
    expect(wc2?.isDestroyed()).toBe(true);
    expect(wc3?.isDestroyed()).toBe(true);
  });

  it('integrates with WindowManager & createElloDesktopApp for prewarm reuse, lazy hostBridge, and zero-leak shutdown', async () => {
    const mock = createMockElectronRuntime();
    const sockets: FakeWebSocket[] = [];
    const appHandle = createElloDesktopApp({
      appUrl: 'http://127.0.0.1:4198',
      runtime: mock.runtime,
      maxIdlePooledViews: 2,
      prewarmBrowserPool: true,
    });

    await appHandle.start();
    // 未配置 hostBridgeUrl 时零加载、保持 null
    expect(appHandle.hostBridge).toBeNull();

    // 等待异步预热完成，首个标签页直接命中预热视图
    await appHandle.windowManager.prewarmPool();
    const tab1 = await appHandle.windowManager.createTab({
      browserTabId: 'btab_warm_1',
      url: 'https://example.com/a',
      bounds: { x: 0, y: 0, width: 640, height: 480, visible: true },
    });
    expect(tab1.url).toBe('https://example.com/a');
    expect(appHandle.windowManager.getWebContentsPoolStats().hits).toBe(1);

    // 关闭标签页后视图回到池中并卸载到 about:blank，下一标签页直接复用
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
    expect(appHandle.windowManager.getWebContentsPoolStats().hits).toBe(2);
    expect(mock.createdViews).toHaveLength(1);
    expect(firstWc?.loadUrlCalls).toContain(BLANK_POOL_URL);

    // 退出应用时彻底销毁全部活跃与池中视图
    await appHandle.dispose();
    expect(appHandle.windowManager.getWebContentsPoolStats().idleCount).toBe(0);
    expect(firstWc?.isDestroyed()).toBe(true);

    // 配置 hostBridgeUrl 时按需懒加载并连接 HostBridgeClient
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
