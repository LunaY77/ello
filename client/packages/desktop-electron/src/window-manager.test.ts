import {
  mkdirSync,
  mkdtempSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { deflateSync } from 'node:zlib';

import { afterEach, describe, expect, it, vi } from 'vitest';

import { DESKTOP_IPC_CHANNELS } from './desktop-ipc.js';
import {
  MAC_COLLAPSED_SIDEBAR_WIDTH_PX,
  MAC_TOPBAR_HEIGHT_PX,
  MAC_TRAFFIC_LIGHT_BUTTON_FRAME_HEIGHT_PX,
  MAC_TRAFFIC_LIGHT_CLUSTER_WIDTH_PX,
  MAC_TRAFFIC_LIGHT_POSITION,
  buildMainBrowserWindowOptions,
} from './electron-types.js';
import {
  clampCaptureRect,
  parseInspectConsoleMessage,
  type BrowserElementCommentPayload,
} from './inspect-script.js';
import { createElloDesktopApp } from './main.js';
import {
  DOUBLE_RAF_READY_SCRIPT,
  UNPAINTED_FRAME_RETRY_DELAY_MS,
} from './screenshot-readiness.js';
import { createMockElectronRuntime } from './test-helpers.js';
import {
  WindowManager,
  WINDOW_STATE_CACHE_FILENAME,
  buildProfilePartitionKey,
  computeDefaultWindowBounds,
  isErrAborted,
  isForbiddenLocalRoot,
  isLocalFileUrlAllowed,
  isWindowBoundsVisibleOnDisplays,
  normalizeAllowedLocalRoot,
  persistWindowState,
  readPersistedWindowState,
  resolveInitialMainWindowState,
  sanitizeBounds,
  sanitizeBrowserUserAgent,
  scaleCssBoundsToDip,
  validateBrowserNavigationUrl,
} from './window-manager.js';

describe('WindowManager', () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  function makeTestPng(
    width: number,
    height: number,
    pixelAt: (x: number, y: number) => [number, number, number],
  ): Buffer {
    const stride = width * 3 + 1;
    const raw = Buffer.alloc(stride * height);
    for (let y = 0; y < height; y += 1) {
      const rowStart = y * stride;
      raw[rowStart] = 0;
      for (let x = 0; x < width; x += 1) {
        const [r, g, b] = pixelAt(x, y);
        const px = rowStart + 1 + x * 3;
        raw[px] = r;
        raw[px + 1] = g;
        raw[px + 2] = b;
      }
    }
    const crc32 = (buf: Buffer): number => {
      let crc = 0xffffffff;
      for (const byte of buf) {
        crc ^= byte;
        for (let bit = 0; bit < 8; bit += 1) {
          crc = (crc & 1) !== 0 ? (crc >>> 1) ^ 0xedb88320 : crc >>> 1;
        }
      }
      return (crc ^ 0xffffffff) >>> 0;
    };
    const chunk = (type: string, data: Buffer): Buffer => {
      const t = Buffer.from(type, 'ascii');
      const len = Buffer.alloc(4);
      len.writeUInt32BE(data.length, 0);
      const c = Buffer.alloc(4);
      c.writeUInt32BE(crc32(Buffer.concat([t, data])), 0);
      return Buffer.concat([len, t, data, c]);
    };
    const ihdr = Buffer.alloc(13);
    ihdr.writeUInt32BE(width, 0);
    ihdr.writeUInt32BE(height, 4);
    ihdr[8] = 8;
    ihdr[9] = 2;
    return Buffer.concat([
      Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
      chunk('IHDR', ihdr),
      chunk('IDAT', deflateSync(raw)),
      chunk('IEND', Buffer.alloc(0)),
    ]);
  }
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
    const switched = await manager.switchProfile('btab_main01', 'staging');
    expect(switched.profile_id).toBe('staging');
    expect(switched.partition_key).toBe('persist:ello-profile-staging');
    expect(switched.url).toBe('http://localhost:5173/');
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

    // 模拟网络拒绝 ERR_CONNECTION_REFUSED：转为结构化 load_error 返回，杜绝主进程未捕获异常
    tabWc.setLoadUrlHandler(() => {
      const err = new Error(
        "ERR_CONNECTION_REFUSED (-102) loading 'http://localhost:5173/'",
      ) as Error & { code?: string; errno?: number };
      err.code = 'ERR_CONNECTION_REFUSED';
      err.errno = -102;
      return Promise.reject(err);
    });
    const refusedResult = await manager.navigate(
      'btab_events',
      'http://localhost:5173',
    );
    expect(refusedResult.load_error).toEqual({
      code: 'ERR_CONNECTION_REFUSED',
      message: "ERR_CONNECTION_REFUSED (-102) loading 'http://localhost:5173/'",
      url: 'http://localhost:5173/',
    });
    tabWc.setLoadUrlHandler(null);

    // 省略 url 创建空白标签页时不应强连 localhost:5173
    const emptyTab = await manager.createTab({
      browserTabId: 'btab_empty',
    });
    expect(emptyTab.url).toBe('');
    expect(emptyTab.load_error).toBeNull();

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

  it('captures clamped tab screenshots and handles nonce-authenticated element inspect mode', async () => {
    const mock = createMockElectronRuntime();
    const manager = new WindowManager(mock.runtime);
    await manager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });

    await manager.createTab({
      browserTabId: 'btab_inspect01',
      url: 'https://www.baidu.com',
      bounds: { x: 200, y: 80, width: 800, height: 600, visible: true },
    });

    const tabWc = mock.createdViews[0]?.webContents;
    const mainWc = mock.getMainWebContents();
    expect(tabWc).toBeDefined();
    expect(mainWc).toBeDefined();
    if (!tabWc || !mainWc) return;
    tabWc.setTitle('百度一下，你就知道');

    // 1. 全视口截图 + 安全矩形裁剪截图
    const fullShot = await manager.captureTabScreenshotResult('btab_inspect01');
    expect(fullShot.dataUrl).toMatch(/^data:image\/png;base64,/);
    expect(fullShot.url).toBe('https://www.baidu.com/');
    expect(fullShot.title).toBe('百度一下，你就知道');

    const clamped = clampCaptureRect(
      { x: -10, y: 10, width: 2000, height: 900 },
      { width: 800, height: 600 },
      12,
    );
    expect(clamped).toEqual({ x: 0, y: 0, width: 800, height: 600 });

    // 2. 开启元素拾取模式并校验 nonce 注入（零 window.elloDesktop 暴露，支持双语文案）
    const enabledSnap = await manager.setInspectMode('btab_inspect01', true, {
      placeholder: '添加批注…',
      cancelLabel: '取消',
      submitLabel: '添加批注',
    });
    expect(enabledSnap.inspect_mode).toBe(true);
    const enableScript = tabWc.executedScripts.at(-1) ?? '';
    expect(enableScript).toContain("attachShadow({ mode: 'closed' })");
    expect(enableScript).toContain('添加批注…');
    expect(enableScript).not.toContain('elloDesktop');

    const nonceMatch = enableScript.match(/\)\("([0-9a-f]{32})",\s*\{/);
    const nonce = nonceMatch?.[1] ?? null;
    expect(nonce).not.toBeNull();
    if (!nonce) return;

    // 3. 伪造/错误 nonce 消息必须被静默拒绝
    expect(
      parseInspectConsoleMessage(
        '__ELLO_INSPECT_deadbeef__:{"kind":"cancelled"}',
        nonce,
      ),
    ).toBeNull();
    tabWc.emit('console-message', {
      message: '__ELLO_INSPECT_wrongnonce__:{"kind":"cancelled"}',
    });
    expect(manager.listTabs()[0]?.inspect_mode).toBe(true);

    // 4. 点击网页元素触发 picked -> 顶栏 inspect_mode 立刻恢复 false，但保留 nonce 等待浮窗提交
    tabWc.emit('console-message', {
      message: `__ELLO_INSPECT_${nonce}__:${JSON.stringify({ kind: 'picked' })}`,
    });
    expect(manager.listTabs()[0]?.inspect_mode).toBe(false);

    // 5. 合法 nonce 的 comment 提交触发局部裁剪截图（含 12px 边距）与 eventElementCommentAdded 推送
    tabWc.emit('console-message', {
      message: `__ELLO_INSPECT_${nonce}__:${JSON.stringify({
        kind: 'comment',
        url: 'https://www.baidu.com/',
        pageTitle: '百度一下，你就知道',
        tagName: 'input',
        idAttr: 'su',
        className: 'bg s_btn',
        cssSelector: 'input#su',
        textSnippet: '百度一下',
        rect: { x: 100, y: 200, width: 108, height: 44 },
        comment: '把按钮圆角调大一点',
      })}`,
    });

    await new Promise((resolve) => setTimeout(resolve, 20));
    const commentEvent = mainWc.sentMessages.find(
      (msg) => msg.channel === DESKTOP_IPC_CHANNELS.eventElementCommentAdded,
    );
    expect(commentEvent).toBeDefined();
    const payload = commentEvent?.args[0] as BrowserElementCommentPayload;
    expect(payload.id).toMatch(/^bcmt_/);
    expect(payload.browser_tab_id).toBe('btab_inspect01');
    expect(payload.cssSelector).toBe('input#su');
    expect(payload.textSnippet).toBe('百度一下');
    expect(payload.comment).toBe('把按钮圆角调大一点');
    expect(payload.screenshotDataUrl).toMatch(/^data:image\/png;base64,/);
    expect(payload.createdAt).toBeTruthy();
    expect(tabWc.captureCalls.at(-1)).toEqual({
      x: 88,
      y: 188,
      width: 132,
      height: 68,
    });

    // 6. 再次开启后 Escape 取消拾取 -> 同步退出 inspect_mode
    const reEnabled = await manager.setInspectMode('btab_inspect01', true);
    expect(reEnabled.inspect_mode).toBe(true);
    const reScript = tabWc.executedScripts.at(-1) ?? '';
    const reNonce = reScript.match(/\)\("([0-9a-f]{32})",\s*\{/)?.[1] ?? '';
    tabWc.emit('console-message', {
      message: `__ELLO_INSPECT_${reNonce}__:${JSON.stringify({ kind: 'cancelled' })}`,
    });
    expect(manager.listTabs()[0]?.inspect_mode).toBe(false);

    // 7. 显式关闭拾取模式执行清理脚本
    const disabledSnap = await manager.setInspectMode('btab_inspect01', false);
    expect(disabledSnap.inspect_mode).toBe(false);
    expect(tabWc.executedScripts.at(-1)).toContain('data-ello-inspect-host');
  });

  it('captures page favicon and syncs/focuses/updates/deletes URL-scoped comment pins securely', async () => {
    const mock = createMockElectronRuntime();
    const manager = new WindowManager(mock.runtime);
    await manager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });

    await manager.createTab({
      browserTabId: 'btab_pins01',
      url: 'https://www.google.com/',
      bounds: { x: 200, y: 80, width: 800, height: 600, visible: true },
    });

    const tabWc = mock.createdViews[0]?.webContents;
    const mainWc = mock.getMainWebContents();
    expect(tabWc).toBeDefined();
    expect(mainWc).toBeDefined();
    if (!tabWc || !mainWc) return;

    // 1. 捕获 page-favicon-updated 并在后续新增批注时随事件回传
    tabWc.emit('page-favicon-updated', {}, [
      'https://www.google.com/favicon.ico',
    ]);
    await manager.setInspectMode('btab_pins01', true);
    const inspectScript = tabWc.executedScripts.at(-1) ?? '';
    const inspectNonce =
      inspectScript.match(/\)\("([0-9a-f]{32})",\s*\{/)?.[1] ?? '';
    tabWc.emit('console-message', {
      message: `__ELLO_INSPECT_${inspectNonce}__:${JSON.stringify({
        kind: 'comment',
        url: 'https://www.google.com/',
        pageTitle: 'Google',
        tagName: 'img',
        cssSelector: 'img.logo',
        textSnippet: '2026 Holiday',
        rect: { x: 100, y: 120, width: 200, height: 80 },
        comment: 'test comment',
      })}`,
    });
    await new Promise((resolve) => setTimeout(resolve, 20));
    const addedMsg = mainWc.sentMessages.find(
      (msg) => msg.channel === DESKTOP_IPC_CHANNELS.eventElementCommentAdded,
    );
    expect(
      (addedMsg?.args[0] as BrowserElementCommentPayload | undefined)
        ?.faviconUrl,
    ).toBe('https://www.google.com/favicon.ico');

    // 2. syncCommentPins 仅向当前 URL 注入匹配的 Pin（过滤其他站点的批注）
    const syncRes = await manager.syncCommentPins(
      'btab_pins01',
      [
        {
          id: 'bcmt_g1',
          url: 'https://www.google.com',
          cssSelector: 'img.logo',
          comment: 'test comment',
          rect: { x: 100, y: 120, width: 200, height: 80 },
        },
        {
          id: 'bcmt_b1',
          url: 'https://www.baidu.com/',
          cssSelector: '#su',
          comment: 'baidu note',
          rect: { x: 50, y: 60, width: 100, height: 40 },
        },
      ],
      {
        deleteLabel: '删除',
        cancelLabel: '取消',
        saveLabel: '保存批注',
      },
    );
    expect(syncRes.syncedCount).toBe(1);
    const pinScript = tabWc.executedScripts.at(-1) ?? '';
    expect(pinScript).toContain('data-ello-pins-host');
    expect(pinScript).toContain('bcmt_g1');
    expect(pinScript).not.toContain('bcmt_b1');

    // 3. focusCommentPin 展开对应编辑浮窗并获取 pinNonce
    const focusRes = await manager.focusCommentPin('btab_pins01', 'bcmt_g1');
    expect(focusRes.focused).toBe(true);
    const focusScript = tabWc.executedScripts.at(-1) ?? '';
    expect(focusScript).toContain('"bcmt_g1"');
    const pinNonce = focusScript.match(/\)\("([0-9a-f]{32})",\s*\[/)?.[1] ?? '';
    expect(pinNonce).toHaveLength(32);

    // 4. 伪造 pinNonce 必须被拒绝；合法 update / delete 回传至渲染器
    tabWc.emit('console-message', {
      message: `__ELLO_PIN_badnonce__:${JSON.stringify({
        kind: 'delete',
        id: 'bcmt_g1',
      })}`,
    });
    expect(
      mainWc.sentMessages.some(
        (m) => m.channel === DESKTOP_IPC_CHANNELS.eventElementCommentDeleted,
      ),
    ).toBe(false);

    tabWc.emit('console-message', {
      message: `__ELLO_PIN_${pinNonce}__:${JSON.stringify({
        kind: 'update',
        id: 'bcmt_g1',
        comment: 'updated comment',
      })}`,
    });
    const updatedMsg = mainWc.sentMessages.find(
      (m) => m.channel === DESKTOP_IPC_CHANNELS.eventElementCommentUpdated,
    );
    expect(updatedMsg?.args[0]).toEqual({
      browser_tab_id: 'btab_pins01',
      id: 'bcmt_g1',
      comment: 'updated comment',
    });

    tabWc.emit('console-message', {
      message: `__ELLO_PIN_${pinNonce}__:${JSON.stringify({
        kind: 'delete',
        id: 'bcmt_g1',
      })}`,
    });
    const deletedMsg = mainWc.sentMessages.find(
      (m) => m.channel === DESKTOP_IPC_CHANNELS.eventElementCommentDeleted,
    );
    expect(deletedMsg?.args[0]).toEqual({
      browser_tab_id: 'btab_pins01',
      id: 'bcmt_g1',
    });

    // 5. 清空批注或导航离开后清理 Pin 浮层，杜绝幽灵图标
    const clearRes = await manager.syncCommentPins('btab_pins01', []);
    expect(clearRes.syncedCount).toBe(0);
    expect(tabWc.executedScripts.at(-1)).toContain('data-ello-pins-host');
  });

  it('enforces 6-LRU eviction on hidden keep-alive WebContentsViews without evicting visible tabs', async () => {
    const mock = createMockElectronRuntime();
    const manager = new WindowManager(mock.runtime);
    await manager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });

    // Create 1 visible tab that must NEVER be evicted
    await manager.createTab({
      browserTabId: 'btab_visible',
      url: 'https://example.com/visible',
      bounds: { x: 0, y: 0, width: 600, height: 400, visible: true },
    });

    // Create 6 hidden keep-alive tabs (at exact cap)
    for (let i = 1; i <= 6; i += 1) {
      await manager.createTab({
        browserTabId: `btab_h${String(i)}`,
        url: `https://example.com/h${String(i)}`,
        bounds: { x: 0, y: 0, width: 0, height: 0, visible: false },
      });
    }
    expect(manager.listTabs().map((t) => t.browser_tab_id)).toHaveLength(7);

    // Touch btab_h1 by showing then hiding it so btab_h2 becomes the LRU victim
    manager.setTabBounds('btab_h1', {
      x: 0,
      y: 0,
      width: 600,
      height: 400,
      visible: true,
    });
    manager.setTabBounds('btab_h1', {
      x: 0,
      y: 0,
      width: 0,
      height: 0,
      visible: false,
    });

    // Adding a 7th hidden tab evicts btab_h2 (oldest untouched hidden tab) while keeping btab_visible & btab_h1
    await manager.createTab({
      browserTabId: 'btab_h7',
      url: 'https://example.com/h7',
      bounds: { x: 0, y: 0, width: 0, height: 0, visible: false },
    });

    const remainingIds = manager.listTabs().map((t) => t.browser_tab_id);
    expect(remainingIds).toContain('btab_visible');
    expect(remainingIds).toContain('btab_h1');
    expect(remainingIds).toContain('btab_h7');
    expect(remainingIds).not.toContain('btab_h2');
    expect(remainingIds).toHaveLength(7);
  });

  it('blocks Windows system roots and matches Windows home directory case-insensitively', () => {
    const winHome = 'C:\\Users\\Alice';

    // Windows 盘符根与大小写不敏感的用户主目录根均应拦截
    expect(isForbiddenLocalRoot('C:\\', winHome)).toBe(true);
    expect(isForbiddenLocalRoot('D:/', winHome)).toBe(true);
    expect(isForbiddenLocalRoot('c:\\users\\alice', winHome)).toBe(true);
    expect(isForbiddenLocalRoot('C:/USERS/ALICE/', winHome)).toBe(true);

    // Windows 系统根目录（不区分盘符与大小写）应拦截
    expect(isForbiddenLocalRoot('C:\\Windows', winHome)).toBe(true);
    expect(isForbiddenLocalRoot('c:/windows/system32/drivers', winHome)).toBe(
      true,
    );
    expect(isForbiddenLocalRoot('D:\\Windows\\Temp', winHome)).toBe(true);
    expect(isForbiddenLocalRoot('C:\\Program Files', winHome)).toBe(true);
    expect(isForbiddenLocalRoot('c:/program files/Git', winHome)).toBe(true);
    expect(
      isForbiddenLocalRoot('C:\\Program Files (x86)\\Common', winHome),
    ).toBe(true);
    expect(isForbiddenLocalRoot('C:\\ProgramData\\Microsoft', winHome)).toBe(
      true,
    );

    // Windows 路径下的敏感凭据目录与 .ello 控制面应拦截，受管工作树 .ello/worktrees/<proj>/<wt> 应精准放行
    expect(isForbiddenLocalRoot('C:\\Users\\Alice\\.ssh', winHome)).toBe(true);
    expect(isForbiddenLocalRoot('C:\\Users\\Alice\\.ello', winHome)).toBe(true);
    expect(
      isForbiddenLocalRoot('C:\\Users\\Alice\\.ello\\api.token', winHome),
    ).toBe(true);
    expect(
      isForbiddenLocalRoot('C:\\Users\\Alice\\.ello\\ello.db', winHome),
    ).toBe(true);
    expect(
      isForbiddenLocalRoot('C:\\Users\\Alice\\.ello\\worktrees', winHome),
    ).toBe(true);
    expect(
      isForbiddenLocalRoot(
        'C:\\Users\\Alice\\.ello\\worktrees\\proj_1',
        winHome,
      ),
    ).toBe(true);
    expect(
      isForbiddenLocalRoot(
        'C:\\Users\\Alice\\.ello\\worktrees\\proj_1\\wt_1',
        winHome,
      ),
    ).toBe(false);
    expect(
      isForbiddenLocalRoot(
        'C:\\Users\\Alice\\.ello\\worktrees\\proj_1\\wt_1\\index.html',
        winHome,
      ),
    ).toBe(false);
    expect(
      isForbiddenLocalRoot('C:\\Users\\Alice\\projects\\ello', winHome),
    ).toBe(false);
    expect(isForbiddenLocalRoot('C:\\WindowsBackup\\demo', winHome)).toBe(
      false,
    );

    // Windows 扩展长度/设备前缀（\\?\、\\.\、\\?\UNC\）与未规范化穿越/重复斜杠路径全部拦截
    expect(isForbiddenLocalRoot('\\\\?\\C:\\Windows', winHome)).toBe(true);
    expect(isForbiddenLocalRoot('\\\\.\\C:\\Windows', winHome)).toBe(true);
    expect(isForbiddenLocalRoot('\\\\?\\C:\\Program Files', winHome)).toBe(
      true,
    );
    expect(isForbiddenLocalRoot('\\\\?\\C:\\Users\\Alice', winHome)).toBe(true);
    expect(
      isForbiddenLocalRoot('\\\\?\\UNC\\server\\share\\.ssh', winHome),
    ).toBe(true);
    expect(
      isForbiddenLocalRoot('C:\\Users\\Alice\\..\\..\\Windows', winHome),
    ).toBe(true);
    expect(isForbiddenLocalRoot('C://Windows', winHome)).toBe(true);
    expect(isForbiddenLocalRoot('/tmp/../etc/passwd', '/Users/alice')).toBe(
      true,
    );

    // `\\?\` 形态的 $ELLO_HOME 控制面子目录应被拦截，仅 worktrees/<proj>/<wt> 子树放行
    const prevElloHome = process.env.ELLO_HOME;
    try {
      process.env.ELLO_HOME = '\\\\?\\C:\\custom\\ello-state';
      expect(isForbiddenLocalRoot('C:\\custom\\ello-state', winHome)).toBe(
        true,
      );
      expect(
        isForbiddenLocalRoot('\\\\?\\c:\\custom\\ello-state\\run', winHome),
      ).toBe(true);
      expect(
        isForbiddenLocalRoot(
          '\\\\?\\c:\\custom\\ello-state\\worktrees\\proj_1\\wt_1',
          winHome,
        ),
      ).toBe(false);
      expect(
        isForbiddenLocalRoot('C:\\custom\\ello-state-other\\repo', winHome),
      ).toBe(false);
    } finally {
      if (prevElloHome === undefined) {
        delete process.env.ELLO_HOME;
      } else {
        process.env.ELLO_HOME = prevElloHome;
      }
    }
  });

  it('allows realpath-verified $ELLO_HOME/worktrees/<proj>/<wt>/ local HTML preview while strictly blocking $ELLO_HOME control-plane files and symlink/junction escapes', async () => {
    const fakeUserHome = mkdtempSync(path.join(tmpdir(), 'ello-wt-home-'));
    const customElloHome = path.join(fakeUserHome, '.ello');
    const prevElloHome = process.env.ELLO_HOME;
    process.env.ELLO_HOME = customElloHome;

    try {
      // 构造完整的 $ELLO_HOME 控制面敏感文件与受管工作树 / Bot 工作区 / WorkItem 产物目录
      const managedWt = path.join(
        customElloHome,
        'worktrees',
        'proj_demo',
        'wt_preview',
      );
      const managedBotWs = path.join(
        customElloHome,
        'bots',
        'bot_1',
        'workspace',
      );
      const managedItemArtifacts = path.join(
        customElloHome,
        'items',
        'wi_demo',
        'artifacts',
      );
      mkdirSync(path.join(managedWt, 'assets'), { recursive: true });
      mkdirSync(managedBotWs, { recursive: true });
      mkdirSync(managedItemArtifacts, { recursive: true });
      mkdirSync(path.join(customElloHome, 'attachments', 'wi_demo'), {
        recursive: true,
      });
      mkdirSync(path.join(customElloHome, 'chat-scratch', 'hash01'), {
        recursive: true,
      });
      mkdirSync(path.join(customElloHome, 'run'), { recursive: true });
      mkdirSync(path.join(customElloHome, 'sessions', 'sess_1'), {
        recursive: true,
      });
      mkdirSync(path.join(customElloHome, 'traces'), { recursive: true });

      const indexHtml = path.join(managedWt, 'index.html');
      const styleCss = path.join(managedWt, 'assets', 'style.css');
      const botWsHtml = path.join(managedBotWs, 'preview.html');
      const botWsEnv = path.join(managedBotWs, '.env.local');
      const botWsPem = path.join(managedBotWs, 'tls.pem');
      const itemArtHtml = path.join(managedItemArtifacts, 'report.html');
      const apiToken = path.join(customElloHome, 'api.token');
      const connectorKey = path.join(customElloHome, 'connector.key');
      const elloDb = path.join(customElloHome, 'ello.db');
      const elloDbWal = path.join(customElloHome, 'ello.db-wal');
      const serverIdentity = path.join(customElloHome, 'server_identity.json');
      const runServerJson = path.join(customElloHome, 'run', 'server.json');
      const botSoul = path.join(customElloHome, 'bots', 'bot_1', 'SOUL.md');
      const sessionLog = path.join(
        customElloHome,
        'sessions',
        'sess_1',
        'events.jsonl',
      );
      const traceFile = path.join(customElloHome, 'traces', 'span.json');

      writeFileSync(indexHtml, '<!doctype html><h1>Managed Worktree</h1>');
      writeFileSync(styleCss, 'body { color: #111; }');
      writeFileSync(botWsHtml, '<!doctype html><h1>Bot Workspace</h1>');
      writeFileSync(botWsEnv, 'SECRET=1');
      writeFileSync(botWsPem, '-----BEGIN KEY-----');
      writeFileSync(itemArtHtml, '<!doctype html><h1>Item Artifact</h1>');
      writeFileSync(apiToken, 'super-secret-admin-token\n');
      writeFileSync(connectorKey, 'connector-secret-key\n');
      writeFileSync(elloDb, 'sqlite-bytes');
      writeFileSync(elloDbWal, 'sqlite-wal-bytes');
      writeFileSync(serverIdentity, '{"private_key":"secret"}');
      writeFileSync(runServerJson, '{"url":"http://127.0.0.1:18421","pid":1}');
      writeFileSync(botSoul, '# Secret Bot Soul');
      writeFileSync(sessionLog, '{"secret":"transcript"}');
      writeFileSync(traceFile, '{"trace":"span"}');

      // 构造指向 $ELLO_HOME/bots 的重解析点/目录符号链接逃逸，以及指向 api.token 的文件符号链接逃逸
      const junctionToBots = path.join(managedWt, 'linked-bots');
      symlinkSync(
        path.join(customElloHome, 'bots'),
        junctionToBots,
        process.platform === 'win32' ? 'junction' : undefined,
      );
      const symlinkToToken = path.join(managedWt, 'stolen-token.html');
      const symlinkFromBotWsToDb = path.join(managedBotWs, 'stolen-db.html');
      let hasTokenSymlink = false;
      try {
        symlinkSync(apiToken, symlinkToToken);
        symlinkSync(elloDb, symlinkFromBotWsToDb);
        hasTokenSymlink = true;
      } catch {
        hasTokenSymlink = false;
      }

      // 1. 正向验证：受管工作树、bots/<id>/workspace 与 items/<id>/artifacts 均被精准放行
      const authorizedRoot = normalizeAllowedLocalRoot(managedWt, fakeUserHome);
      const indexUrl = pathToFileURL(indexHtml).toString();
      const cssUrl = pathToFileURL(styleCss).toString();
      expect(
        validateBrowserNavigationUrl(indexUrl, {
          allowedLocalRoot: authorizedRoot,
          homeDirectory: fakeUserHome,
        }),
      ).toBe(indexUrl);
      expect(isLocalFileUrlAllowed(cssUrl, authorizedRoot, fakeUserHome)).toBe(
        true,
      );

      const authorizedBotWsRoot = normalizeAllowedLocalRoot(
        managedBotWs,
        fakeUserHome,
      );
      const botWsHtmlUrl = pathToFileURL(botWsHtml).toString();
      expect(
        validateBrowserNavigationUrl(botWsHtmlUrl, {
          allowedLocalRoot: authorizedBotWsRoot,
          homeDirectory: fakeUserHome,
        }),
      ).toBe(botWsHtmlUrl);
      expect(
        isLocalFileUrlAllowed(
          pathToFileURL(botWsEnv).toString(),
          authorizedBotWsRoot,
          fakeUserHome,
        ),
      ).toBe(false);
      expect(
        isLocalFileUrlAllowed(
          pathToFileURL(botWsPem).toString(),
          authorizedBotWsRoot,
          fakeUserHome,
        ),
      ).toBe(false);
      if (hasTokenSymlink) {
        expect(
          isLocalFileUrlAllowed(
            pathToFileURL(symlinkFromBotWsToDb).toString(),
            authorizedBotWsRoot,
            fakeUserHome,
          ),
        ).toBe(false);
      }

      const authorizedItemRoot = normalizeAllowedLocalRoot(
        managedItemArtifacts,
        fakeUserHome,
      );
      const itemArtHtmlUrl = pathToFileURL(itemArtHtml).toString();
      expect(
        validateBrowserNavigationUrl(itemArtHtmlUrl, {
          allowedLocalRoot: authorizedItemRoot,
          homeDirectory: fakeUserHome,
        }),
      ).toBe(itemArtHtmlUrl);

      // 真实通过 WindowManager.createTab + session.webRequest.onBeforeRequest 验证放行与拦截
      const mock = createMockElectronRuntime();
      const manager = new WindowManager(mock.runtime, {
        homeDirectory: fakeUserHome,
      });
      await manager.createMainWindow({ appUrl: 'http://127.0.0.1:5173' });
      const snap = await manager.createTab({
        browserTabId: 'btab_managed_wt',
        url: indexUrl,
        allowedLocalRoot: managedWt,
      });
      expect(snap.url).toBe(indexUrl);

      const botWsSnap = await manager.createTab({
        browserTabId: 'btab_managed_botws',
        url: botWsHtmlUrl,
        allowedLocalRoot: managedBotWs,
      });
      expect(botWsSnap.url).toBe(botWsHtmlUrl);

      // 2. 反向验证：$ELLO_HOME 根、父目录、chat-scratch、attachments 与控制面目录均不可授权为 allowedLocalRoot
      for (const forbiddenDir of [
        fakeUserHome,
        customElloHome,
        path.join(customElloHome, 'worktrees'),
        path.join(customElloHome, 'worktrees', 'proj_demo'),
        path.join(customElloHome, 'run'),
        path.join(customElloHome, 'bots'),
        path.join(customElloHome, 'bots', 'bot_1'),
        path.join(customElloHome, 'items'),
        path.join(customElloHome, 'items', 'wi_demo'),
        path.join(customElloHome, 'attachments', 'wi_demo'),
        path.join(customElloHome, 'chat-scratch', 'hash01'),
        path.join(customElloHome, 'sessions'),
        path.join(customElloHome, 'traces'),
        junctionToBots,
      ]) {
        expect(() =>
          normalizeAllowedLocalRoot(forbiddenDir, fakeUserHome),
        ).toThrow(/Refused to authorize sensitive local directory/);
      }

      // 3. 反向验证：从已授权的受管工作树导航或子资源加载任何控制面敏感文件 / 符号链接逃逸均被严拦
      const forbiddenFiles = [
        apiToken,
        connectorKey,
        elloDb,
        elloDbWal,
        serverIdentity,
        runServerJson,
        botSoul,
        sessionLog,
        traceFile,
        path.join(junctionToBots, 'bot_1', 'SOUL.md'),
        ...(hasTokenSymlink ? [symlinkToToken] : []),
      ];
      const guard = mock.beforeRequestListeners.get(
        'persist:ello-profile-default',
      );
      const tabWcId = mock.createdViews[0]?.webContents.id;
      expect(guard).toBeDefined();
      expect(tabWcId).toBeDefined();

      for (const badFile of forbiddenFiles) {
        const badUrl = pathToFileURL(badFile).toString();
        expect(
          isLocalFileUrlAllowed(badUrl, authorizedRoot, fakeUserHome),
        ).toBe(false);
        await expect(
          manager.navigate('btab_managed_wt', badUrl, managedWt),
        ).rejects.toThrow(/outside authorized workspace root/);

        let guardDecision: { cancel?: boolean } = {};
        guard?.(
          { url: badUrl, resourceType: 'subFrame', webContentsId: tabWcId },
          (decision) => {
            guardDecision = decision;
          },
        );
        expect(guardDecision.cancel).toBe(true);
      }

      manager.disposeAllTabs();
    } finally {
      if (prevElloHome === undefined) {
        delete process.env.ELLO_HOME;
      } else {
        process.env.ELLO_HOME = prevElloHome;
      }
      rmSync(fakeUserHome, { recursive: true, force: true });
    }
  });

  it('rejects createTab and switchProfile without leaking views when disposeAllTabs runs synchronously before serializeTabOp microtask', async () => {
    // 1. createTab + 同步 disposeAllTabs：微任务启动前 epoch 已推进，绝不调用 acquire 或残留僵尸 tab
    const createMock = createMockElectronRuntime();
    const createManager = new WindowManager(createMock.runtime);
    await createManager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });

    const createPromise = createManager.createTab({
      browserTabId: 'btab_zomb',
    });
    createManager.disposeAllTabs();

    await expect(createPromise).rejects.toThrow(
      /WindowManager was disposed while creating tab/,
    );
    expect(createManager.listTabs()).toHaveLength(0);
    expect(createMock.createdViews).toHaveLength(0);
    expect(createManager.getWebContentsPoolStats().idleCount).toBe(0);

    // 2. switchProfile + 同步 disposeAllTabs：清场后绝不创建新视图且已存在视图全部彻底销毁
    const switchMock = createMockElectronRuntime();
    const switchManager = new WindowManager(switchMock.runtime);
    await switchManager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });

    await switchManager.createTab({
      browserTabId: 'btab_sw_zomb',
      profileId: 'default',
    });
    expect(switchMock.createdViews).toHaveLength(1);

    const switchPromise = switchManager.switchProfile(
      'btab_sw_zomb',
      'staging',
    );
    switchManager.disposeAllTabs();

    await expect(switchPromise).rejects.toThrow(
      /WindowManager was disposed while switching profile/,
    );
    expect(switchManager.listTabs()).toHaveLength(0);
    expect(switchMock.createdViews).toHaveLength(1);
    expect(
      switchMock.createdViews.filter((view) => !view.webContents.isDestroyed()),
    ).toHaveLength(0);
    expect(switchManager.getWebContentsPoolStats().idleCount).toBe(0);

    // 3. quitting 态同步调用 createTab / switchProfile 立即拒绝且不创建任何视图
    const quitMock = createMockElectronRuntime();
    const quitManager = new WindowManager(quitMock.runtime);
    await quitManager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });
    quitManager.setQuitting(true);

    await expect(
      quitManager.createTab({ browserTabId: 'btab_quit' }),
    ).rejects.toThrow(/WindowManager is quitting/);
    await expect(
      quitManager.switchProfile('btab_quit', 'staging'),
    ).rejects.toThrow(/WindowManager is quitting/);
    expect(quitManager.listTabs()).toHaveLength(0);
    expect(quitMock.createdViews).toHaveLength(0);
  });

  it('zeroes cached and native bounds immediately when hidden or zero-sized, and tracks horizontal x shifts without stale coordinates', async () => {
    const mock = createMockElectronRuntime();
    const manager = new WindowManager(mock.runtime);
    await manager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });

    await manager.createTab({
      browserTabId: 'btab_bounds01',
      url: 'https://example.com',
      bounds: { x: 320, y: 84, width: 640, height: 720, visible: true },
    });

    const view = mock.createdViews[0]?.view;
    expect(view?.getBounds()).toEqual({
      x: 320,
      y: 84,
      width: 640,
      height: 720,
    });

    // 仅 x 平移（侧栏收起导致左移），宽高不变时立即更新原生视图坐标
    const shifted = manager.setTabBounds('btab_bounds01', {
      x: 68,
      y: 84,
      width: 640,
      height: 720,
      visible: true,
    });
    expect(shifted.visible).toBe(true);
    expect(shifted.bounds).toEqual({ x: 68, y: 84, width: 640, height: 720 });
    expect(view?.getBounds()).toEqual({
      x: 68,
      y: 84,
      width: 640,
      height: 720,
    });

    // 不可见时必须同步归零缓存与原生视图 bounds，避免滞留旧坐标
    const hidden = manager.setTabBounds('btab_bounds01', {
      x: 68,
      y: 84,
      width: 640,
      height: 720,
      visible: false,
    });
    expect(hidden.visible).toBe(false);
    expect(hidden.bounds).toEqual({ x: 0, y: 0, width: 0, height: 0 });
    expect(view?.getBounds()).toEqual({ x: 0, y: 0, width: 0, height: 0 });
    expect(mock.childViews.size).toBe(0);

    // 重新显示后按新坐标重新挂载，且宽/高 <= 0 时同样立即归零摘除
    const shown = manager.setTabBounds('btab_bounds01', {
      x: 420,
      y: 84,
      width: 540,
      height: 720,
      visible: true,
    });
    expect(shown.visible).toBe(true);
    expect(shown.bounds).toEqual({ x: 420, y: 84, width: 540, height: 720 });
    expect(mock.childViews.size).toBe(1);

    const zeroWidth = manager.setTabBounds('btab_bounds01', {
      x: 420,
      y: 84,
      width: 0,
      height: 720,
      visible: true,
    });
    expect(zeroWidth.visible).toBe(false);
    expect(zeroWidth.bounds).toEqual({ x: 0, y: 0, width: 0, height: 0 });
    expect(view?.getBounds()).toEqual({ x: 0, y: 0, width: 0, height: 0 });
    expect(mock.childViews.size).toBe(0);
  });

  it('blocks macOS APFS and Windows uppercase path bypasses and propagates explicit elloHome option without env reliance', async () => {
    const sandboxDir = mkdtempSync(path.join(tmpdir(), 'ello-apfs-case-'));
    const fakeUserHome = path.join(sandboxDir, 'UserHome');
    const customElloHome = path.join(sandboxDir, 'CustomElloState');
    mkdirSync(fakeUserHome, { recursive: true });

    const prevElloHome = process.env.ELLO_HOME;
    const prevElloDataDir = process.env.ELLO_DATA_DIR;
    delete process.env.ELLO_HOME;
    delete process.env.ELLO_DATA_DIR;

    try {
      const botDir = path.join(customElloHome, 'bots', 'bot_rev');
      const runDir = path.join(customElloHome, 'run');
      const wtDir = path.join(
        customElloHome,
        'worktrees',
        'proj_rev',
        'wt_rev',
      );
      mkdirSync(botDir, { recursive: true });
      mkdirSync(runDir, { recursive: true });
      mkdirSync(wtDir, { recursive: true });

      const botSoul = path.join(botDir, 'SOUL.md');
      const apiToken = path.join(customElloHome, 'api.token');
      const indexHtml = path.join(wtDir, 'index.html');
      writeFileSync(botSoul, 'TOP_SECRET_BOT_SOUL');
      writeFileSync(apiToken, 'secret-token');
      writeFileSync(indexHtml, '<!doctype html><h1>Case Safe</h1>');

      // 1. 系统敏感根目录与用户主目录大写变体在 darwin / win32 语义下一律严拦
      for (const upperSysPath of [
        '/SYSTEM',
        '/SYSTEM/LIBRARY',
        '/PRIVATE/ETC',
        '/PRIVATE/ETC/passwd',
        '/ETC/hosts',
        '/VAR/DB',
        '/PRIVATE/VAR/DB',
        '/VAR/root',
        '/PRIVATE/VAR/ROOT',
        fakeUserHome.toUpperCase(),
      ]) {
        expect(
          isForbiddenLocalRoot(upperSysPath, fakeUserHome, {
            elloHome: customElloHome,
            platform: 'darwin',
          }),
        ).toBe(true);
      }

      // 2. 脱离环境变量仅靠 options.elloHome 注入时，大写 <UPPER($ELLO_HOME)>/BOTS/... 等控制面路径一律严拦
      const upperElloHome = customElloHome.toUpperCase();
      const upperBotDir = path.join(upperElloHome, 'BOTS', 'bot_rev');
      const upperRunDir = path.join(upperElloHome, 'RUN');
      const upperWtParent = path.join(upperElloHome, 'WORKTREES', 'proj_rev');
      const upperManagedWt = path.join(
        upperElloHome,
        'WORKTREES',
        'PROJ_REV',
        'WT_REV',
      );

      for (const blockedCandidate of [
        customElloHome,
        upperElloHome,
        botDir,
        upperBotDir,
        upperRunDir,
        upperWtParent,
      ]) {
        expect(
          isForbiddenLocalRoot(blockedCandidate, fakeUserHome, {
            elloHome: customElloHome,
            platform: 'darwin',
          }),
        ).toBe(true);
      }
      expect(
        isForbiddenLocalRoot(upperManagedWt, fakeUserHome, {
          elloHome: customElloHome,
          platform: 'darwin',
        }),
      ).toBe(false);

      // 3. 在真实大小写不敏感文件系统（macOS APFS / Windows NTFS）上验证 realpathSync.native 规范化后拦截
      if (process.platform === 'darwin' || process.platform === 'win32') {
        expect(() =>
          normalizeAllowedLocalRoot(upperBotDir, fakeUserHome, {
            elloHome: customElloHome,
            platform: process.platform,
          }),
        ).toThrow(/Refused to authorize sensitive local directory/);
        expect(
          isLocalFileUrlAllowed(
            pathToFileURL(path.join(upperBotDir, 'SOUL.md')).toString(),
            wtDir,
            fakeUserHome,
            { elloHome: customElloHome, platform: process.platform },
          ),
        ).toBe(false);
      }

      // 4. 验证 createElloDesktopApp 将 options.elloHome 透传至 WindowManager（无 process.env.ELLO_HOME）
      const mock = createMockElectronRuntime();
      const appHandle = createElloDesktopApp({
        runtime: mock.runtime,
        platform: 'darwin',
        elloHome: customElloHome,
        appUrl: 'http://127.0.0.1:4198',
        enableSingleInstanceLock: false,
        enableTray: false,
      });
      await appHandle.start();

      await expect(
        appHandle.windowManager.createTab({
          browserTabId: 'btab_ello_opt_block',
          url: pathToFileURL(botSoul).toString(),
          allowedLocalRoot: botDir,
        }),
      ).rejects.toThrow(/Refused to authorize sensitive local directory/);

      if (process.platform === 'darwin' || process.platform === 'win32') {
        await expect(
          appHandle.windowManager.createTab({
            browserTabId: 'btab_apfs_upper_block',
            url: pathToFileURL(path.join(upperBotDir, 'SOUL.md')).toString(),
            allowedLocalRoot: upperBotDir,
          }),
        ).rejects.toThrow(/Refused to authorize sensitive local directory/);
      }

      const okSnap = await appHandle.windowManager.createTab({
        browserTabId: 'btab_ello_opt_allow',
        url: pathToFileURL(indexHtml).toString(),
        allowedLocalRoot: wtDir,
      });
      expect(okSnap.url).toBe(pathToFileURL(indexHtml).toString());

      await appHandle.dispose();
    } finally {
      if (prevElloHome === undefined) {
        delete process.env.ELLO_HOME;
      } else {
        process.env.ELLO_HOME = prevElloHome;
      }
      if (prevElloDataDir === undefined) {
        delete process.env.ELLO_DATA_DIR;
      } else {
        process.env.ELLO_DATA_DIR = prevElloDataDir;
      }
      rmSync(sandboxDir, { recursive: true, force: true });
    }
  });

  it('awaits in-flight initial load and double requestAnimationFrame before capturePage, and retries once on an unpainted solid dark frame', async () => {
    vi.useFakeTimers();
    const mock = createMockElectronRuntime();
    const manager = new WindowManager(mock.runtime);
    await manager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });

    const solidDarkPng = makeTestPng(256, 160, () => [10, 10, 11]);
    const paintedCanvasPng = makeTestPng(256, 160, (x, y) => [
      (x * 3) & 0xff,
      (y * 5) & 0xff,
      ((x + y) * 2) & 0xff,
    ]);

    // 1. Deferred initial loadURL: concurrent captureTabScreenshotResult must wait for initial load + double rAF
    const loadGate: { release: (() => void) | null } = { release: null };
    const origCreateView = mock.runtime.createWebContentsView.bind(
      mock.runtime,
    );
    mock.runtime.createWebContentsView = (opts) => {
      const view = origCreateView(opts);
      const created = mock.createdViews.at(-1)?.webContents;
      if (created) {
        created.setLoadUrlHandler(
          (url) =>
            new Promise<void>((resolve) => {
              created.emit('did-start-loading');
              loadGate.release = () => {
                created.pushHistoryUrl(url);
                created.setTitle('Canvas Ready');
                created.emit('did-finish-load');
                created.emit('did-stop-loading');
                resolve();
              };
            }),
        );
      }
      return view;
    };

    const createPromise = manager.createTab({
      browserTabId: 'btab_paint_race',
      url: 'http://127.0.0.1:8899/canvas.html',
      bounds: { x: 200, y: 80, width: 800, height: 600, visible: true },
    });
    await vi.advanceTimersByTimeAsync(0);

    const tabWc = mock.createdViews[0]?.webContents;
    expect(tabWc).toBeDefined();
    if (!tabWc) return;

    const eventsOrder: string[] = [];
    let captureAttempt = 0;
    tabWc.executeJavaScript = (code) => {
      if (code === DOUBLE_RAF_READY_SCRIPT) {
        eventsOrder.push('double-raf');
      }
      return Promise.resolve(true);
    };
    tabWc.capturePage = () => {
      captureAttempt += 1;
      eventsOrder.push(`capture-${String(captureAttempt)}`);
      const bytes = captureAttempt === 1 ? solidDarkPng : paintedCanvasPng;
      return Promise.resolve({
        toPNG: () => bytes,
        getSize: () => ({ width: 256, height: 160 }),
      });
    };

    const shotPromise = manager.captureTabScreenshotResult('btab_paint_race');
    await vi.advanceTimersByTimeAsync(0);
    // Still blocked waiting for initial loadURL -> capturePage MUST NOT have been called yet
    expect(captureAttempt).toBe(0);
    expect(eventsOrder).toEqual([]);

    // Complete initial load -> triggers double-rAF -> first capture returns solid dark PNG -> triggers short retry
    loadGate.release?.();
    await createPromise;
    await vi.advanceTimersByTimeAsync(0);
    expect(eventsOrder).toEqual(['double-raf', 'capture-1']);

    await vi.advanceTimersByTimeAsync(UNPAINTED_FRAME_RETRY_DELAY_MS);
    const result = await shotPromise;
    expect(eventsOrder).toEqual([
      'double-raf',
      'capture-1',
      'double-raf',
      'capture-2',
    ]);
    expect(result.url).toBe('http://127.0.0.1:8899/canvas.html');
    expect(result.title).toBe('Canvas Ready');
    expect(result.dataUrl).toBe(
      `data:image/png;base64,${paintedCanvasPng.toString('base64')}`,
    );
  });

  it('cleans up pending load listeners when a tab is destroyed during screenshot wait', async () => {
    vi.useFakeTimers();
    const mock = createMockElectronRuntime();
    const manager = new WindowManager(mock.runtime);
    await manager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });

    await manager.createTab({
      browserTabId: 'btab_destroy_while_loading',
      url: 'http://127.0.0.1:8899/slow.html',
      bounds: { x: 0, y: 0, width: 640, height: 480, visible: true },
    });
    const slowWc = mock.createdViews[0]?.webContents;
    expect(slowWc).toBeDefined();
    if (!slowWc) return;

    slowWc.setLoadingState({ loading: true, mainFrame: true });
    const pendingShot = manager.captureTabScreenshotResult(
      'btab_destroy_while_loading',
    );
    await vi.advanceTimersByTimeAsync(0);
    expect(slowWc.listenerCount('did-finish-load')).toBe(1);

    manager.destroyTab('btab_destroy_while_loading');
    await expect(pendingShot).rejects.toThrow();
    expect(slowWc.listenerCount('did-finish-load')).toBe(0);
    expect(slowWc.listenerCount('did-stop-loading')).toBe(0);
    expect(slowWc.listenerCount('did-fail-load')).toBe(0);
  });

  it('scales CSS bounds to edge-aligned DIP across fontSize 12/13/14/15/18 and rejects invalid zoom factors', () => {
    // 复现 MacBook Pro fontSize=15 (zoom=15/14) 实测坐标：右边界对齐取整消除 1px 缝隙
    expect(
      scaleCssBoundsToDip({ x: 817, y: 71, width: 524, height: 1073 }, 15 / 14),
    ).toEqual({ x: 875, y: 76, width: 562, height: 1150 });

    const cases: {
      fontSize: number;
      expected: { x: number; y: number; width: number; height: number };
    }[] = [
      { fontSize: 12, expected: { x: 700, y: 61, width: 449, height: 920 } },
      { fontSize: 13, expected: { x: 759, y: 66, width: 486, height: 996 } },
      { fontSize: 14, expected: { x: 817, y: 71, width: 524, height: 1073 } },
      { fontSize: 15, expected: { x: 875, y: 76, width: 562, height: 1150 } },
      { fontSize: 18, expected: { x: 1050, y: 91, width: 674, height: 1380 } },
    ];
    for (const { fontSize, expected } of cases) {
      expect(
        scaleCssBoundsToDip(
          { x: 817, y: 71, width: 524, height: 1073 },
          fontSize / 14,
        ),
      ).toEqual(expected);
    }

    // 异常倍率回退 1，越界正数钳制在 [0.75, 1.5]，零宽高归零
    expect(
      scaleCssBoundsToDip(
        { x: 100, y: 50, width: 400, height: 300 },
        Number.NaN,
      ),
    ).toEqual({ x: 100, y: 50, width: 400, height: 300 });
    expect(
      scaleCssBoundsToDip({ x: 100, y: 50, width: 400, height: 300 }, 0),
    ).toEqual({ x: 100, y: 50, width: 400, height: 300 });
    expect(
      scaleCssBoundsToDip({ x: 100, y: 50, width: 400, height: 300 }, -2),
    ).toEqual({ x: 100, y: 50, width: 400, height: 300 });
    expect(
      scaleCssBoundsToDip({ x: 100, y: 40, width: 400, height: 200 }, 0.2),
    ).toEqual({ x: 75, y: 30, width: 300, height: 150 });
    expect(
      scaleCssBoundsToDip({ x: 100, y: 40, width: 400, height: 200 }, 4),
    ).toEqual({ x: 150, y: 60, width: 600, height: 300 });
    expect(
      scaleCssBoundsToDip({ x: 100, y: 40, width: 0, height: 200 }, 15 / 14),
    ).toEqual({ x: 0, y: 0, width: 0, height: 0 });
    // 极端超大浮点乘 zoom 上溢为 Infinity 或取整后宽高塌缩为 0 时统一安全归零
    expect(
      scaleCssBoundsToDip(
        { x: Number.MAX_VALUE, y: 40, width: 500, height: 200 },
        1.5,
      ),
    ).toEqual({ x: 0, y: 0, width: 0, height: 0 });
    expect(
      scaleCssBoundsToDip({ x: 100, y: 40, width: 0.1, height: 200 }, 1),
    ).toEqual({ x: 0, y: 0, width: 0, height: 0 });
  });

  it('live-resyncs visible WebContentsView bounds on setRendererZoomFactor, prevents double-scaling on switchProfile, and guards mainWindow zoom drift', async () => {
    const mock = createMockElectronRuntime();
    const manager = new WindowManager(mock.runtime, { platform: 'darwin' });
    await manager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });
    const mainWc = mock.getMainWebContents();
    expect(mainWc).not.toBeNull();
    if (!mainWc) return;

    // 禁用主窗口触控板捏合缩放，挂载缩放一致性监听
    expect(mainWc.visualZoomLimits).toEqual({ min: 1, max: 1 });
    expect(mainWc.listenerCount('zoom-changed')).toBe(1);
    expect(mainWc.listenerCount('before-input-event')).toBe(1);

    // 尚未显式调用 setRendererZoomFactor 前，优先跟随主窗口 getZoomFactor()
    mainWc.setZoomFactor?.(13 / 14);
    expect(manager.resolveRendererZoomFactor()).toBeCloseTo(13 / 14, 6);

    const visibleTab = await manager.createTab({
      browserTabId: 'btab_zoom_vis',
      url: 'http://localhost:5173',
      bounds: { x: 817, y: 71, width: 524, height: 1073, visible: true },
    });
    await manager.createTab({
      browserTabId: 'btab_zoom_hid',
      url: 'http://localhost:5173/hidden',
      bounds: { x: 817, y: 71, width: 524, height: 1073, visible: false },
    });

    expect(visibleTab.bounds).toEqual({
      x: 759,
      y: 66,
      width: 486,
      height: 996,
    });
    const visibleView = mock.createdViews[0]?.view;
    const hiddenView = mock.createdViews[1]?.view;
    expect(visibleView?.getBounds()).toEqual({
      x: 759,
      y: 66,
      width: 486,
      height: 996,
    });
    expect(hiddenView?.getBounds()).toEqual({
      x: 0,
      y: 0,
      width: 0,
      height: 0,
    });

    // 运行期动态切换至 fontSize=15 / 18 / 12 / 14：无需重建视图即刻更新可见 tab DIP 边界，隐藏 tab 保持归零
    const createdCountBefore = mock.createdViews.length;
    manager.setRendererZoomFactor(15 / 14);
    expect(mock.createdViews.length).toBe(createdCountBefore);
    expect(mainWc.getZoomFactor?.()).toBeCloseTo(15 / 14, 6);
    expect(visibleView?.getBounds()).toEqual({
      x: 875,
      y: 76,
      width: 562,
      height: 1150,
    });
    expect(manager.getTabSnapshot('btab_zoom_vis')?.bounds).toEqual({
      x: 875,
      y: 76,
      width: 562,
      height: 1150,
    });
    expect(hiddenView?.getBounds()).toEqual({
      x: 0,
      y: 0,
      width: 0,
      height: 0,
    });

    // 模拟 Chromium Mojo 滞后：即便主进程 getZoomFactor() 仍返回旧值 1，显式缓存的 15/14 仍优先避免瞬时竞态
    mainWc.getZoomFactor = () => 1;
    expect(manager.resolveRendererZoomFactor()).toBeCloseTo(15 / 14, 6);

    // 切换 Profile 时复用原始 cssBounds 而非已换算的 DIP bounds，杜绝二次叠乘缩放
    const switched = await manager.switchProfile('btab_zoom_vis', 'work');
    expect(switched.bounds).toEqual({
      x: 875,
      y: 76,
      width: 562,
      height: 1150,
    });

    // 恢复正常 getZoomFactor 追踪：模拟外部原生滚轮/菜单试图把主窗口改漂为 1.25 -> zoom-changed / before-input-event 自动拉回 15/14，且不阻断渲染器快捷键
    let simulatedLiveZoom = 15 / 14;
    mainWc.getZoomFactor = () => simulatedLiveZoom;
    mainWc.setZoomFactor = (next: number) => {
      simulatedLiveZoom = next;
    };
    simulatedLiveZoom = 1.25;
    mainWc.emit('zoom-changed', {}, 'in');
    expect(simulatedLiveZoom).toBeCloseTo(15 / 14, 6);

    let inputPrevented = false;
    simulatedLiveZoom = 1.3;
    mainWc.emit(
      'before-input-event',
      {
        preventDefault: () => {
          inputPrevented = true;
        },
      },
      { type: 'keyDown', key: '=', code: 'Equal', meta: true, alt: false },
    );
    expect(inputPrevented).toBe(false);
    expect(simulatedLiveZoom).toBeCloseTo(15 / 14, 6);

    // 切到 fontSize=18 和 fontSize=12
    manager.setRendererZoomFactor(18 / 14);
    expect(manager.getTabSnapshot('btab_zoom_vis')?.bounds).toEqual({
      x: 1050,
      y: 91,
      width: 674,
      height: 1380,
    });
    manager.setRendererZoomFactor(12 / 14);
    expect(manager.getTabSnapshot('btab_zoom_vis')?.bounds).toEqual({
      x: 700,
      y: 61,
      width: 449,
      height: 920,
    });

    // 关窗清理所有主窗口缩放监听器、销毁全部标签页且置空 mainWindow，即使已销毁窗口访问 win.webContents 抛 TypeError 也不中断
    const closedTabs: string[] = [];
    manager.onTabClosed((tabId) => closedTabs.push(tabId));
    const mainWin = manager.getMainWindow();
    expect(mainWin).not.toBeNull();
    manager.setQuitting(true);
    expect(() => {
      mainWin?.close();
    }).not.toThrow();
    expect(() => mainWin?.webContents).toThrow(/Object has been destroyed/);
    expect(mainWc.listenerCount('zoom-changed')).toBe(0);
    expect(mainWc.listenerCount('before-input-event')).toBe(0);
    expect(manager.listTabs()).toHaveLength(0);
    expect(manager.getMainWindow()).toBeNull();
    expect(closedTabs).toEqual(['btab_zoom_vis', 'btab_zoom_hid']);
  });

  it('preserves explicit rendererZoomFactor set before createMainWindow and across close/reopen, even when webContents throws during teardown', async () => {
    const mock = createMockElectronRuntime();
    const manager = new WindowManager(mock.runtime, { platform: 'win32' });

    // 1. 主窗口创建前先设置显式缩放倍率 -> 首开主窗口自动应用
    expect(manager.setRendererZoomFactor(15 / 14)).toBeCloseTo(15 / 14, 6);
    const firstWin = await manager.createMainWindow({
      appUrl: 'http://127.0.0.1:4198',
    });
    const firstWc = mock.getMainWebContents();
    expect(firstWc?.getZoomFactor?.()).toBeCloseTo(15 / 14, 6);

    await manager.createTab({
      browserTabId: 'btab_reopen',
      url: 'http://localhost:5173',
      bounds: { x: 817, y: 71, width: 524, height: 1073, visible: true },
    });
    expect(manager.getTabSnapshot('btab_reopen')?.bounds).toEqual({
      x: 875,
      y: 76,
      width: 562,
      height: 1150,
    });

    // 2. 模拟关窗瞬间底层 webContents.removeListener 也抛错 -> 仍安全执行 disposeAllTabs 与 mainWindow 置空
    if (firstWc) {
      firstWc.removeListener = () => {
        throw new TypeError('Object has been destroyed');
      };
    }
    expect(() => {
      firstWin.close();
    }).not.toThrow();
    expect(manager.listTabs()).toHaveLength(0);
    expect(manager.getMainWindow()).toBeNull();

    // 3. 重新打开主窗口后仍保持之前显式设置的 15/14 缩放倍率
    await manager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });
    const reopenedWc = mock.getMainWebContents();
    expect(reopenedWc).not.toBe(firstWc);
    expect(reopenedWc?.getZoomFactor?.()).toBeCloseTo(15 / 14, 6);
    expect(manager.resolveRendererZoomFactor()).toBeCloseTo(15 / 14, 6);

    const reopenedTab = await manager.createTab({
      browserTabId: 'btab_reopen_2',
      url: 'http://localhost:5173',
      bounds: { x: 817, y: 71, width: 524, height: 1073, visible: true },
    });
    expect(reopenedTab.bounds).toEqual({
      x: 875,
      y: 76,
      width: 562,
      height: 1150,
    });
  });

  it('calibrates macOS trafficLightPosition to vertically center in the 44px TopBar without colliding with the 72px collapsed sidebar', () => {
    const darwinOpts = buildMainBrowserWindowOptions({
      width: 1200,
      height: 800,
      platform: 'darwin',
    });
    expect(darwinOpts.titleBarStyle).toBe('hiddenInset');
    expect(darwinOpts.trafficLightPosition).toEqual({ x: 12, y: 14 });
    expect(darwinOpts.trafficLightPosition).toEqual(MAC_TRAFFIC_LIGHT_POSITION);

    // 垂直居中不变量：AppKit 16px 按钮帧（内含 12px 视觉圆点）在 44px 顶栏内居中，
    // Electron titleBarContainer 高度 = 16 + 2 * y === 44，圆点落位于 y: 16..28px，中轴精准对齐 22px
    const { x, y } = MAC_TRAFFIC_LIGHT_POSITION;
    expect(MAC_TOPBAR_HEIGHT_PX).toBe(44);
    expect(MAC_TRAFFIC_LIGHT_BUTTON_FRAME_HEIGHT_PX + 2 * y).toBe(
      MAC_TOPBAR_HEIGHT_PX,
    );
    expect(y + MAC_TRAFFIC_LIGHT_BUTTON_FRAME_HEIGHT_PX / 2).toBe(
      MAC_TOPBAR_HEIGHT_PX / 2,
    );
    const visualDotDiameter = 12;
    const visualDotTop =
      y + (MAC_TRAFFIC_LIGHT_BUTTON_FRAME_HEIGHT_PX - visualDotDiameter) / 2;
    const visualDotBottom = visualDotTop + visualDotDiameter;
    expect(visualDotTop).toBe(16);
    expect(visualDotBottom).toBe(28);
    expect((visualDotTop + visualDotBottom) / 2).toBe(MAC_TOPBAR_HEIGHT_PX / 2);

    // 水平零碰撞不变量：3 颗按钮帧（54px）严格落在 72px 收起态侧栏内，与 x=76px 起的 ToggleSidebarButton 零重叠
    expect(x).toBe(12);
    expect(x + MAC_TRAFFIC_LIGHT_CLUSTER_WIDTH_PX).toBeLessThan(
      MAC_COLLAPSED_SIDEBAR_WIDTH_PX,
    );
    expect(MAC_COLLAPSED_SIDEBAR_WIDTH_PX).toBe(72);

    // 非 macOS 平台不设置 hiddenInset / trafficLightPosition
    for (const nonMac of ['win32', 'linux'] as const) {
      const opts = buildMainBrowserWindowOptions({
        width: 1200,
        height: 800,
        platform: nonMac,
      });
      expect('titleBarStyle' in opts).toBe(false);
      expect('trafficLightPosition' in opts).toBe(false);
    }
  });

  it('captures lightweight freeze frames immediately without waiting for did-finish-load and degrades safely to null on errors/destroyed/timeout', async () => {
    const mock = createMockElectronRuntime();
    const manager = new WindowManager(mock.runtime);
    await manager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });

    // 1. 缺失或未知 tabId 安全返回 null
    await expect(manager.captureTabFreezeFrame('')).resolves.toBeNull();
    await expect(manager.captureTabFreezeFrame('   ')).resolves.toBeNull();
    await expect(
      manager.captureTabFreezeFrame('btab_missing'),
    ).resolves.toBeNull();

    // 2. 正常 PNG 捕获（无 toJPEG 能力时回退 PNG）
    await manager.createTab({
      browserTabId: 'btab_freeze_png',
      url: 'http://localhost:5173',
      bounds: { x: 300, y: 80, width: 640, height: 480, visible: true },
    });
    const pngFrame = await manager.captureTabFreezeFrame('btab_freeze_png');
    expect(pngFrame).toEqual({
      dataUrl: `data:image/png;base64,${Buffer.from('mock-png-bytes').toString('base64')}`,
      width: 640,
      height: 480,
    });

    // 3. 优先 JPEG 编码并在页面仍在加载中时零 load-wait 立即返回（绝不等待 did-finish-load 或 rAF）
    const tabWc = mock.createdViews[0]?.webContents;
    expect(tabWc).toBeDefined();
    if (!tabWc) return;

    let jpegQualityUsed = 0;
    tabWc.capturePage = () =>
      Promise.resolve({
        toPNG: () => Buffer.from('fallback-png'),
        toJPEG: (quality: number) => {
          jpegQualityUsed = quality;
          return Buffer.from('mock-jpeg-bytes');
        },
        getSize: () => ({ width: 800, height: 600 }),
        isEmpty: () => false,
      });

    // 模拟页面处于加载态且存在未完成的 loadURL，验证 captureTabFreezeFrame 立即完成且零 executeJavaScript 调度
    tabWc.setLoadingState({ loading: true, mainFrame: true });
    const scriptsBefore = tabWc.executedScripts.length;
    const jpegFrame = await manager.captureTabFreezeFrame('btab_freeze_png');
    expect(jpegQualityUsed).toBe(85);
    expect(jpegFrame).toEqual({
      dataUrl: `data:image/jpeg;base64,${Buffer.from('mock-jpeg-bytes').toString('base64')}`,
      width: 800,
      height: 600,
    });
    expect(tabWc.executedScripts.length).toBe(scriptsBefore);

    // 4. 空图像 / 0x0 尺寸 / capturePage 异常均安全降级返回 null
    tabWc.capturePage = () =>
      Promise.resolve({
        toPNG: () => Buffer.alloc(0),
        getSize: () => ({ width: 0, height: 0 }),
        isEmpty: () => true,
      });
    await expect(
      manager.captureTabFreezeFrame('btab_freeze_png'),
    ).resolves.toBeNull();

    tabWc.capturePage = () => Promise.reject(new Error('GPU surface lost'));
    await expect(
      manager.captureTabFreezeFrame('btab_freeze_png'),
    ).resolves.toBeNull();

    // 5. capturePage 挂起时短超时兜底生效（使用假时钟零真实 sleep）
    vi.useFakeTimers();
    tabWc.capturePage = () => new Promise(() => undefined);
    const timedOutPromise = manager.captureTabFreezeFrame('btab_freeze_png', {
      timeoutMs: 120,
    });
    await vi.advanceTimersByTimeAsync(120);
    await expect(timedOutPromise).resolves.toBeNull();

    // 6. 捕获挂起期间标签被销毁 -> 立即解除挂起并返回 null（零泄漏）
    const closingPromise = manager.captureTabFreezeFrame('btab_freeze_png', {
      timeoutMs: 500,
    });
    manager.destroyTab('btab_freeze_png');
    await expect(closingPromise).resolves.toBeNull();
    vi.useRealTimers();

    // 7. 已销毁 WebContents 守卫安全返回 null
    await manager.createTab({
      browserTabId: 'btab_freeze_dead',
      url: 'http://localhost:5173',
      bounds: { x: 0, y: 0, width: 640, height: 480, visible: true },
    });
    const deadWc = mock.createdViews.at(-1)?.webContents;
    deadWc?.destroy?.();
    await expect(
      manager.captureTabFreezeFrame('btab_freeze_dead'),
    ).resolves.toBeNull();
  });

  it('forwards nav-history shortcuts from focused WebContentsView on non-macOS without double-forwarding on macOS', async () => {
    // 1. Windows/Linux：嵌套 WebContentsView 收到 Alt+ArrowLeft/Right 或 Ctrl+[/] 时拦截并转发主渲染进程
    const winMock = createMockElectronRuntime();
    const winManager = new WindowManager(winMock.runtime, {
      platform: 'win32',
    });
    await winManager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });
    await winManager.createTab({
      browserTabId: 'btab_win_nav',
      url: 'http://localhost:5173',
      bounds: { x: 0, y: 0, width: 800, height: 600, visible: true },
    });

    const winTabWc = winMock.createdViews[0]?.webContents;
    expect(winTabWc).toBeDefined();
    winTabWc?.setFocused(true);
    expect(winManager.hasFocusedBrowserTab()).toBe(true);

    let prevented = false;
    winTabWc?.emit(
      'before-input-event',
      {
        preventDefault: () => {
          prevented = true;
        },
      },
      { type: 'keyDown', key: 'ArrowLeft', alt: true },
    );
    expect(prevented).toBe(true);

    winTabWc?.emit(
      'before-input-event',
      { preventDefault: () => undefined },
      { type: 'keyDown', key: ']', code: 'BracketRight', control: true },
    );
    // 自动重复按键与 IME 组字态按键均忽略
    winTabWc?.emit(
      'before-input-event',
      { preventDefault: () => undefined },
      {
        type: 'keyDown',
        key: 'ArrowLeft',
        alt: true,
        isAutoRepeat: true,
      },
    );
    let composingPrevented = false;
    winTabWc?.emit(
      'before-input-event',
      {
        preventDefault: () => {
          composingPrevented = true;
        },
      },
      {
        type: 'keyDown',
        key: '[',
        code: 'BracketLeft',
        control: true,
        isComposing: true,
      },
    );
    expect(composingPrevented).toBe(false);

    const winSent =
      winMock
        .getMainWebContents()
        ?.sentMessages.filter(
          (m) => m.channel === DESKTOP_IPC_CHANNELS.eventNavHistory,
        ) ?? [];
    expect(winSent).toEqual([
      {
        channel: DESKTOP_IPC_CHANNELS.eventNavHistory,
        args: [{ direction: 'back', fromBrowserView: true }],
      },
      {
        channel: DESKTOP_IPC_CHANNELS.eventNavHistory,
        args: [{ direction: 'forward', fromBrowserView: true }],
      },
    ]);

    // 2. macOS：由原生 History 菜单统一拦截 Command+[/]，before-input-event 不重复转发
    const macMock = createMockElectronRuntime();
    const macManager = new WindowManager(macMock.runtime, {
      platform: 'darwin',
    });
    await macManager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });
    await macManager.createTab({
      browserTabId: 'btab_mac_nav',
      url: 'http://localhost:5173',
      bounds: { x: 0, y: 0, width: 800, height: 600, visible: true },
    });
    const macTabWc = macMock.createdViews[0]?.webContents;
    macTabWc?.emit(
      'before-input-event',
      { preventDefault: () => undefined },
      { type: 'keyDown', key: '[', code: 'BracketLeft', meta: true },
    );
    const macSent =
      macMock
        .getMainWebContents()
        ?.sentMessages.filter(
          (m) => m.channel === DESKTOP_IPC_CHANNELS.eventNavHistory,
        ) ?? [];
    expect(macSent).toEqual([]);

    winManager.disposeAllTabs();
    macManager.disposeAllTabs();
  });

  it('computes 88% workArea capped at 1600x1000 centered on first launch and enforces 720x480 minimums', async () => {
    // 大屏（2560x1400）：上限钳位 1600x1000 并居中
    const large = computeDefaultWindowBounds({
      x: 0,
      y: 25,
      width: 2560,
      height: 1400,
    });
    expect(large).toEqual({
      bounds: { x: 480, y: 225, width: 1600, height: 1000 },
      centeredOnWorkArea: true,
    });

    // 1440x900 笔记本屏：按 88% 取整（1267x792）并居中
    const laptop = computeDefaultWindowBounds({
      x: 0,
      y: 25,
      width: 1440,
      height: 900,
    });
    expect(laptop).toEqual({
      bounds: { x: 87, y: 79, width: 1267, height: 792 },
      centeredOnWorkArea: true,
    });

    // 小屏（800x520）：不低于 minWidth=720 / minHeight=480（800*0.88=704 -> 720, 520*0.88=458 -> 480）
    const small = computeDefaultWindowBounds({
      x: 0,
      y: 0,
      width: 800,
      height: 520,
    });
    expect(small.bounds).toEqual({ x: 40, y: 20, width: 720, height: 480 });

    // WindowManager 首次启动无持久化文件时自动应用 88% 上限 1600x1000 与 minWidth=720, minHeight=480
    const userDataDir = mkdtempSync(path.join(tmpdir(), 'ello-winstate-init-'));
    try {
      const mock = createMockElectronRuntime({
        userDataDir,
        displays: [{ workArea: { x: 0, y: 25, width: 2056, height: 1304 } }],
      });
      const manager = new WindowManager(mock.runtime, {
        platform: 'darwin',
        userDataDir,
      });
      await manager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });
      expect(mock.lastCreatedWindowOptions).toMatchObject({
        width: 1600,
        height: 1000,
        x: 228,
        y: 177,
        minWidth: 720,
        minHeight: 480,
      });
      manager.disposeAllTabs();
    } finally {
      rmSync(userDataDir, { recursive: true, force: true });
    }
  });

  it('persists normal bounds, isMaximized, and macOS isFullScreen to window-state.json and falls back centered when display is disconnected', async () => {
    vi.useFakeTimers();
    const userDataDir = mkdtempSync(path.join(tmpdir(), 'ello-winstate-io-'));
    try {
      const primaryDisplay = {
        workArea: { x: 0, y: 25, width: 1920, height: 1055 },
      };
      const externalDisplay = {
        workArea: { x: 1920, y: 0, width: 2560, height: 1440 },
      };

      // 1. 首次启动 -> 拖到外接屏、调整尺寸、进入全屏 -> 防抖落盘并退出前同步保存
      const mock1 = createMockElectronRuntime({
        userDataDir,
        displays: [primaryDisplay, externalDisplay],
      });
      const manager1 = new WindowManager(mock1.runtime, {
        platform: 'darwin',
        userDataDir,
        windowStateDebounceMs: 250,
      });
      await manager1.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });

      mock1.setMainWindowBounds({ x: 2100, y: 120, width: 1400, height: 900 });
      mock1.emitMainWindowEvent('move');
      mock1.emitMainWindowEvent('resize');
      // 未满防抖时间尚不写盘
      expect(readPersistedWindowState(userDataDir)).toBeNull();

      await vi.advanceTimersByTimeAsync(250);
      expect(readPersistedWindowState(userDataDir)).toEqual({
        bounds: { x: 2100, y: 120, width: 1400, height: 900 },
        isMaximized: false,
        isFullScreen: false,
      });

      // 进入 macOS 全屏后 normalBounds 保持 1400x900，退出前同步落盘 isFullScreen=true
      mock1.emitMainWindowEvent('enter-full-screen');
      manager1.setQuitting(true);
      expect(readPersistedWindowState(userDataDir)).toEqual({
        bounds: { x: 2100, y: 120, width: 1400, height: 900 },
        isMaximized: false,
        isFullScreen: true,
      });

      // 2. 外接屏仍连接时重启：精确恢复外接屏坐标与 macOS 全屏态
      const mock2 = createMockElectronRuntime({
        userDataDir,
        displays: [primaryDisplay, externalDisplay],
      });
      const manager2 = new WindowManager(mock2.runtime, {
        platform: 'darwin',
        userDataDir,
      });
      await manager2.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });
      expect(mock2.lastCreatedWindowOptions).toMatchObject({
        x: 2100,
        y: 120,
        width: 1400,
        height: 900,
      });
      expect(mock2.mainWindowFullScreen).toBe(true);
      expect(mock2.mainWindowMaximized).toBe(false);

      // 3. 拔掉外接屏后重启（bounds x=2100 越界）：安全回退至主屏居中，并保留合法尺寸与最大化态
      persistWindowState(userDataDir, {
        bounds: { x: 2400, y: 200, width: 1360, height: 860 },
        isMaximized: true,
        isFullScreen: false,
      });
      expect(
        isWindowBoundsVisibleOnDisplays(
          { x: 2400, y: 200, width: 1360, height: 860 },
          [primaryDisplay],
        ),
      ).toBe(false);

      const mock3 = createMockElectronRuntime({
        userDataDir,
        displays: [primaryDisplay],
      });
      const manager3 = new WindowManager(mock3.runtime, {
        platform: 'win32',
        userDataDir,
      });
      await manager3.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });
      expect(mock3.lastCreatedWindowOptions).toMatchObject({
        x: 280,
        y: 123,
        width: 1360,
        height: 860,
      });
      expect(mock3.mainWindowMaximized).toBe(true);
      expect(mock3.mainWindowFullScreen).toBe(false);

      // 4. 外接 4K 大屏拔除后在笔记本单屏重启（bounds 2400x1500 命中主屏但超出 workArea）：钳位宽高并确保左上角在 workArea 内
      const laptopDisplay = {
        workArea: { x: 0, y: 25, width: 1440, height: 875 },
      };
      const clampedFrom4k = resolveInitialMainWindowState({
        persisted: {
          bounds: { x: 120, y: 40, width: 2400, height: 1500 },
          isMaximized: false,
          isFullScreen: false,
        },
        primaryWorkArea: laptopDisplay.workArea,
        displays: [laptopDisplay],
      });
      expect(clampedFrom4k).toEqual({
        bounds: { x: 0, y: 25, width: 1440, height: 875 },
        hasExplicitPosition: true,
        isMaximized: false,
        isFullScreen: false,
      });

      const clampedNegOrigin = resolveInitialMainWindowState({
        persisted: {
          bounds: { x: -40, y: 10, width: 1200, height: 800 },
          isMaximized: false,
          isFullScreen: false,
        },
        primaryWorkArea: laptopDisplay.workArea,
        displays: [laptopDisplay],
      });
      expect(clampedNegOrigin).toEqual({
        bounds: { x: 0, y: 25, width: 1200, height: 800 },
        hasExplicitPosition: true,
        isMaximized: false,
        isFullScreen: false,
      });

      // 5. 损坏 JSON 或符号链接安全回退首次默认几何
      writeFileSync(
        path.join(userDataDir, WINDOW_STATE_CACHE_FILENAME),
        '{bad-json',
        'utf8',
      );
      expect(readPersistedWindowState(userDataDir)).toBeNull();
      const fallbackResolved = resolveInitialMainWindowState({
        persisted: readPersistedWindowState(userDataDir),
        primaryWorkArea: primaryDisplay.workArea,
        displays: [primaryDisplay],
      });
      expect(fallbackResolved).toEqual({
        bounds: { x: 160, y: 89, width: 1600, height: 928 },
        hasExplicitPosition: true,
        isMaximized: false,
        isFullScreen: false,
      });

      manager1.disposeAllTabs();
      manager2.disposeAllTabs();
      manager3.disposeAllTabs();
    } finally {
      vi.useRealTimers();
      rmSync(userDataDir, { recursive: true, force: true });
    }
  });
});
