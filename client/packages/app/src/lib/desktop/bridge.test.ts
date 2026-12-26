// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  DEFAULT_LOCAL_API_PORT,
  DESKTOP_NOT_ELECTRON_CODE,
  DesktopEnvironmentError,
  captureBrowserFreezeFrame,
  captureDesktopBrowserScreenshot,
  clearRemoteToken,
  createProxyFetch,
  desktopFocusWindow,
  desktopLog,
  desktopNotify,
  desktopOnNotificationClick,
  desktopOnQuitHoldPrompt,
  desktopOpenExternalUrl,
  desktopOpenIn,
  desktopSetKeepAwake,
  desktopSetLocale,
  desktopSetQuitHold,
  desktopSetThemeSource,
  desktopSetUnreadBadge,
  desktopSetZoomFactor,
  formatUnreadBadgeText,
  formatUnreadWindowTitle,
  getLocalApiPort,
  hasDesktopToken,
  isElectronDesktop,
  sanitizeDesktopIpcErrorMessage,
  saveRemoteToken,
  setDesktopBrowserInspectMode,
  setUnreadBadge,
  subscribeDesktopBrowserEvents,
  syncBrowserTabBounds,
} from './bridge';
import type {
  BrowserAgentCursorEvent,
  BrowserElementCommentEvent,
  BrowserHandoffEvent,
  BrowserTabSnapshot,
  ElloDesktopBridge,
  ProxySseEventPayload,
} from './types';

import { describeError } from '@/lib/errors';

function makeMockBridge(): {
  bridge: ElloDesktopBridge;
  emitCursor: (payload: BrowserAgentCursorEvent) => void;
  emitHandoff: (payload: BrowserHandoffEvent) => void;
  emitComment: (payload: BrowserElementCommentEvent) => void;
  emitQuitHoldPrompt: (remainingMs: number) => void;
  emitProxySse: (payload: ProxySseEventPayload) => void;
  emitNotificationClick: (id: number) => void;
} {
  let cursorCb: ((payload: BrowserAgentCursorEvent) => void) | null = null;
  let handoffCb: ((payload: BrowserHandoffEvent) => void) | null = null;
  let commentCb: ((payload: BrowserElementCommentEvent) => void) | null = null;
  let quitHoldPromptCb: ((payload: { remainingMs: number }) => void) | null =
    null;
  let proxySseCb: ((payload: ProxySseEventPayload) => void) | null = null;
  let notificationClickCb: ((payload: { id: number }) => void) | null = null;

  const sampleSnapshot: BrowserTabSnapshot = {
    browser_tab_id: 'btab_01',
    profile_id: 'default',
    partition_key: 'persist:ello-profile-default',
    url: 'http://localhost:5173',
    title: 'App',
    can_go_back: false,
    can_go_forward: false,
    devtools_open: false,
    is_loading: false,
    load_error: null,
    visible: true,
    bounds: { x: 0, y: 40, width: 600, height: 700 },
  };

  const bridge: ElloDesktopBridge = {
    isElectron: true,
    platform: 'darwin',
    setZoomFactor: vi.fn<ElloDesktopBridge['setZoomFactor']>((factor) =>
      Math.min(1.5, Math.max(0.75, factor)),
    ),
    getLocalApiPort: vi.fn<ElloDesktopBridge['getLocalApiPort']>(() =>
      Promise.resolve(18765),
    ),
    openIn: vi.fn<ElloDesktopBridge['openIn']>((target, path) =>
      Promise.resolve({ ok: true as const, target, path }),
    ),
    openExternalUrl: vi.fn<ElloDesktopBridge['openExternalUrl']>(() =>
      Promise.resolve({ ok: true as const }),
    ),
    readLocalTextFile: vi.fn<ElloDesktopBridge['readLocalTextFile']>((req) =>
      Promise.resolve({
        ok: true as const,
        path: req.filePath,
        content: 'hello local',
        sizeBytes: 11,
        language: 'text',
      }),
    ),
    windowTitlebarDoubleClick: vi.fn<
      ElloDesktopBridge['windowTitlebarDoubleClick']
    >(() =>
      Promise.resolve({ ok: true as const, action: 'maximize' as const }),
    ),
    focusWindow: vi.fn<NonNullable<ElloDesktopBridge['focusWindow']>>(() =>
      Promise.resolve({ ok: true as const, focused: true }),
    ),
    setThemeSource: vi.fn<NonNullable<ElloDesktopBridge['setThemeSource']>>(
      (themeSource) =>
        Promise.resolve({
          themeSource,
          shouldUseDarkColors: themeSource !== 'light',
          backgroundColor: themeSource === 'light' ? '#ffffff' : '#0a0a0b',
        }),
    ),
    setLocale: vi.fn<NonNullable<ElloDesktopBridge['setLocale']>>((locale) =>
      Promise.resolve({ locale }),
    ),
    setUnreadBadge: vi.fn<NonNullable<ElloDesktopBridge['setUnreadBadge']>>(
      ({ count, hasNeedsYou = false, title }) =>
        Promise.resolve({
          ok: true as const,
          count,
          hasNeedsYou,
          badgeText: formatUnreadBadgeText(count, hasNeedsYou),
          windowTitle: formatUnreadWindowTitle(count, hasNeedsYou, title),
        }),
    ),
    setKeepAwake: vi.fn<ElloDesktopBridge['setKeepAwake']>((enabled) =>
      Promise.resolve({ enabled }),
    ),
    setQuitHold: vi.fn<ElloDesktopBridge['setQuitHold']>((enabled) =>
      Promise.resolve({ enabled }),
    ),
    saveRemoteToken: vi.fn<ElloDesktopBridge['saveRemoteToken']>(() =>
      Promise.resolve({ ok: true as const }),
    ),
    clearRemoteToken: vi.fn<ElloDesktopBridge['clearRemoteToken']>(() =>
      Promise.resolve({ ok: true as const }),
    ),
    proxyHasToken: vi.fn<ElloDesktopBridge['proxyHasToken']>(() =>
      Promise.resolve(true),
    ),
    proxyHttp: vi.fn<ElloDesktopBridge['proxyHttp']>(() =>
      Promise.resolve({
        status: 200,
        headers: [['content-type', 'application/json']],
        bodyBase64: btoa('{"ok":true}'),
      }),
    ),
    proxySseStart: vi.fn<ElloDesktopBridge['proxySseStart']>(() =>
      Promise.resolve({
        streamId: 'stream-1',
        status: 200,
        headers: [['content-type', 'text/event-stream']],
        bodyBase64: null,
      }),
    ),
    proxySseStop: vi.fn<ElloDesktopBridge['proxySseStop']>(() =>
      Promise.resolve({ ok: true as const }),
    ),
    showNotification: vi.fn<ElloDesktopBridge['showNotification']>(() =>
      Promise.resolve({ ok: true as const }),
    ),
    desktopLog: vi.fn<ElloDesktopBridge['desktopLog']>(() =>
      Promise.resolve({ ok: true as const }),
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
    stopBrowserTab: vi.fn<ElloDesktopBridge['stopBrowserTab']>(() =>
      Promise.resolve(sampleSnapshot),
    ),
    openDevTools: vi.fn<ElloDesktopBridge['openDevTools']>(() =>
      Promise.resolve({ ...sampleSnapshot, devtools_open: true }),
    ),
    closeBrowserTab: vi.fn<ElloDesktopBridge['closeBrowserTab']>(() =>
      Promise.resolve({ closed: true }),
    ),
    captureBrowserScreenshot: vi.fn<
      ElloDesktopBridge['captureBrowserScreenshot']
    >(() =>
      Promise.resolve({
        dataUrl: 'data:image/png;base64,iVBORw0KGgo=',
        width: 800,
        height: 600,
        url: 'http://localhost:5173',
        title: 'App',
      }),
    ),
    captureBrowserFreezeFrame: vi.fn<
      NonNullable<ElloDesktopBridge['captureBrowserFreezeFrame']>
    >(() =>
      Promise.resolve({
        dataUrl: 'data:image/jpeg;base64,/9j/4AAQSkZJRg==',
        width: 800,
        height: 600,
      }),
    ),
    setBrowserInspectMode: vi.fn<ElloDesktopBridge['setBrowserInspectMode']>(
      (_id, enabled) =>
        Promise.resolve({ ...sampleSnapshot, inspect_mode: enabled }),
    ),
    syncBrowserComments: vi.fn<ElloDesktopBridge['syncBrowserComments']>(
      (_id, comments) => Promise.resolve({ syncedCount: comments.length }),
    ),
    focusBrowserComment: vi.fn<ElloDesktopBridge['focusBrowserComment']>(() =>
      Promise.resolve({ focused: true }),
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
    onElementCommentAdded: vi.fn<ElloDesktopBridge['onElementCommentAdded']>(
      (cb) => {
        commentCb = cb;
        return () => {
          commentCb = null;
        };
      },
    ),
    onElementCommentUpdated: vi.fn<
      ElloDesktopBridge['onElementCommentUpdated']
    >(() => () => undefined),
    onElementCommentDeleted: vi.fn<
      ElloDesktopBridge['onElementCommentDeleted']
    >(() => () => undefined),
    onQuitHoldPrompt: vi.fn<ElloDesktopBridge['onQuitHoldPrompt']>((cb) => {
      quitHoldPromptCb = cb;
      return () => {
        quitHoldPromptCb = null;
      };
    }),
    onProxySseEvent: vi.fn<ElloDesktopBridge['onProxySseEvent']>((cb) => {
      proxySseCb = cb;
      return () => {
        proxySseCb = null;
      };
    }),
    onNotificationClick: vi.fn<ElloDesktopBridge['onNotificationClick']>(
      (cb) => {
        notificationClickCb = cb;
        return () => {
          notificationClickCb = null;
        };
      },
    ),
  };

  return {
    bridge,
    emitCursor: (payload) => cursorCb?.(payload),
    emitHandoff: (payload) => handoffCb?.(payload),
    emitComment: (payload) => commentCb?.(payload),
    emitQuitHoldPrompt: (remainingMs) => quitHoldPromptCb?.({ remainingMs }),
    emitProxySse: (payload) => proxySseCb?.(payload),
    emitNotificationClick: (id) => notificationClickCb?.({ id }),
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
    expect(await hasDesktopToken('local')).toBe(false);
    await desktopLog('info', 'web-ignored', { count: 1 });
    expect(
      await syncBrowserTabBounds('btab_01', {
        x: 0,
        y: 0,
        width: 400,
        height: 400,
        visible: true,
      }),
    ).toBeNull();
    expect(await captureBrowserFreezeFrame('btab_01')).toBeNull();
  });

  it('routes openIn, keepAwake, quitHold, tokens, notifications, logs, and browser events through Electron preload bridge', async () => {
    const {
      bridge,
      emitCursor,
      emitHandoff,
      emitComment,
      emitNotificationClick,
    } = makeMockBridge();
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

    expect('readLocalToken' in bridge).toBe(false);
    expect('loadRemoteToken' in bridge).toBe(false);
    await expect(hasDesktopToken('local')).resolves.toBe(true);
    await saveRemoteToken('abc');
    expect(bridge.saveRemoteToken).toHaveBeenCalledWith('abc');
    await clearRemoteToken();
    expect(bridge.clearRemoteToken).toHaveBeenCalled();

    await desktopLog('warn', 'sse decode failed', { line: 42 });
    expect(bridge.desktopLog).toHaveBeenCalledWith(
      'warn',
      'sse decode failed',
      {
        line: '42',
      },
    );

    const clicked: number[] = [];
    const unsubNotify = await desktopOnNotificationClick((id) => {
      clicked.push(id);
    });
    await desktopNotify(7, 'Ello', 'Finished');
    expect(bridge.showNotification).toHaveBeenCalledWith(7, 'Ello', 'Finished');
    emitNotificationClick(7);
    expect(clicked).toEqual([7]);
    unsubNotify();

    // 保留错误对象 message
    vi.mocked(bridge.proxyHasToken).mockRejectedValueOnce({
      message: '读不到 /x/run/api.token',
    });
    const error = await hasDesktopToken('local').catch((e: unknown) => e);
    expect(error).toBeInstanceOf(Error);
    expect(describeError(error).text).toBe('读不到 /x/run/api.token');

    const cursors: BrowserAgentCursorEvent[] = [];
    const handoffs: BrowserHandoffEvent[] = [];
    const comments: BrowserElementCommentEvent[] = [];
    const unsub = subscribeDesktopBrowserEvents({
      onAgentCursor: (ev) => cursors.push(ev),
      onHandoffRequired: (ev) => handoffs.push(ev),
      onElementCommentAdded: (ev) => comments.push(ev),
    });

    const shot = await captureDesktopBrowserScreenshot('btab_01');
    expect(shot?.dataUrl).toMatch(/^data:image\/png;base64,/);

    const freezeFrame = await captureBrowserFreezeFrame('btab_01');
    expect(freezeFrame).toEqual({
      dataUrl: 'data:image/jpeg;base64,/9j/4AAQSkZJRg==',
      width: 800,
      height: 600,
    });
    expect(bridge.captureBrowserFreezeFrame).toHaveBeenCalledWith('btab_01');

    // 空 tabId 不触发 IPC，异常与非法数据 URL 均安全降级返回 null
    expect(await captureBrowserFreezeFrame('   ')).toBeNull();
    const freezeFn = bridge.captureBrowserFreezeFrame;
    expect(freezeFn).toBeDefined();
    if (freezeFn) {
      vi.mocked(freezeFn).mockResolvedValueOnce({
        dataUrl: 'javascript:alert(1)',
        width: 800,
        height: 600,
      });
      expect(await captureBrowserFreezeFrame('btab_01')).toBeNull();
      vi.mocked(freezeFn).mockRejectedValueOnce(new Error('ipc crashed'));
      expect(await captureBrowserFreezeFrame('btab_01')).toBeNull();
    }
    const inspectSnap = await setDesktopBrowserInspectMode('btab_01', true, {
      placeholder: 'Leave a comment',
    });
    expect(inspectSnap?.inspect_mode).toBe(true);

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
    emitComment({
      id: 'bcmt_1',
      browser_tab_id: 'btab_01',
      url: 'http://localhost:5173',
      pageTitle: 'App',
      faviconUrl: 'http://localhost:5173/favicon.ico',
      tagName: 'button',
      idAttr: 'submit',
      className: 'primary',
      cssSelector: 'button#submit',
      textSnippet: 'Submit',
      rect: { x: 10, y: 20, width: 80, height: 32 },
      comment: 'Increase padding',
      screenshotDataUrl: 'data:image/png;base64,iVBORw0KGgo=',
      createdAt: '2026-12-02T00:00:00.000Z',
    });

    expect(cursors).toHaveLength(1);
    expect(handoffs).toHaveLength(1);
    expect(comments).toHaveLength(1);
    unsub();
  });

  it('proxies HTTP and SSE streams via Electron main process while stripping Authorization header', async () => {
    const { bridge, emitProxySse } = makeMockBridge();
    window.elloDesktop = bridge;

    await expect(hasDesktopToken('local')).resolves.toBe(true);
    expect(bridge.proxyHasToken).toHaveBeenCalledWith('local');

    const proxyFetch = createProxyFetch({
      source: 'local',
      baseUrl: 'http://127.0.0.1:8765',
    });
    const httpRes = await proxyFetch('http://127.0.0.1:8765/v1/health', {
      headers: { Authorization: 'Bearer leaked', Accept: 'application/json' },
    });
    expect(httpRes.status).toBe(200);
    await expect(httpRes.json()).resolves.toEqual({ ok: true });
    expect(bridge.proxyHttp).toHaveBeenCalledWith({
      source: 'local',
      baseUrl: 'http://127.0.0.1:8765',
      method: 'GET',
      path: '/v1/health',
      headers: { accept: 'application/json' },
      body: undefined,
      timeoutMs: undefined,
      ephemeralToken: undefined,
    });

    const sseFetch = createProxyFetch({
      source: 'manual',
      baseUrl: 'https://ello.example.com/api',
    });
    const sseRes = await sseFetch(
      'https://ello.example.com/api/v1/sessions/s1/stream',
      { headers: { Accept: 'text/event-stream' } },
    );
    expect(sseRes.status).toBe(200);
    if (!sseRes.body) throw new Error('expected SSE body');
    const reader = sseRes.body.getReader();

    emitProxySse({
      streamId: 'stream-1',
      type: 'data',
      chunkBase64: btoa('event: end\ndata: {}\n\n'),
    });
    emitProxySse({ streamId: 'stream-1', type: 'end' });

    const first = await reader.read();
    expect(new TextDecoder().decode(first.value)).toBe(
      'event: end\ndata: {}\n\n',
    );
    const done = await reader.read();
    expect(done.done).toBe(true);
    expect(bridge.proxySseStop).toHaveBeenCalledWith('stream-1');
  });

  it('sanitizes Electron IPC error prefixes, discovers local API port, and forwards setZoomFactor', async () => {
    expect(
      sanitizeDesktopIpcErrorMessage(
        "Error invoking remote method 'ello:desktop:token:remote-save': Error: 系统安全加密存储不可用",
      ),
    ).toBe('系统安全加密存储不可用');
    expect(
      describeError(
        new Error(
          "Error invoking remote method 'ello:desktop:proxy:http': Error: 无法连接本机",
        ),
      ).text,
    ).toBe('无法连接本机');

    // Pure web fallback
    delete window.elloDesktop;
    expect(DEFAULT_LOCAL_API_PORT).toBe(18421);
    await expect(getLocalApiPort()).resolves.toBe(18421);
    expect(desktopSetZoomFactor(16 / 14)).toBeNull();
    await expect(desktopSetThemeSource('dark')).resolves.toBeNull();
    await expect(desktopSetLocale('en')).resolves.toBeNull();
    const notElectronErr = await saveRemoteToken('secret').catch(
      (e: unknown) => e,
    );
    expect(notElectronErr).toBeInstanceOf(DesktopEnvironmentError);
    expect(describeError(notElectronErr, 'zh-CN')).toEqual({
      text: '当前不在 Electron 桌面环境中',
      code: DESKTOP_NOT_ELECTRON_CODE,
      detail: null,
      origin: 'client',
      retryable: false,
    });
    expect(describeError(notElectronErr, 'en')).toEqual({
      text: 'Not running in the Electron desktop app',
      code: DESKTOP_NOT_ELECTRON_CODE,
      detail: null,
      origin: 'client',
      retryable: false,
    });
    await expect(
      desktopSetUnreadBadge({ count: 4, hasNeedsYou: true }),
    ).resolves.toBeNull();
    expect(document.title).toBe('(4) Ello');
    await expect(desktopFocusWindow()).resolves.toBe(false);

    // Electron bridge path
    const { bridge, emitQuitHoldPrompt } = makeMockBridge();
    window.elloDesktop = bridge;
    await expect(getLocalApiPort()).resolves.toBe(18765);
    expect(desktopSetZoomFactor(16 / 14)).toBeCloseTo(16 / 14, 6);
    expect(bridge.setZoomFactor).toHaveBeenCalledWith(16 / 14);

    await expect(desktopSetThemeSource('light')).resolves.toEqual({
      themeSource: 'light',
      shouldUseDarkColors: false,
      backgroundColor: '#ffffff',
    });
    expect(bridge.setThemeSource).toHaveBeenCalledWith('light');
    await expect(desktopSetLocale('en')).resolves.toEqual({ locale: 'en' });
    expect(bridge.setLocale).toHaveBeenCalledWith('en');

    await expect(
      setUnreadBadge({ count: 120, hasNeedsYou: false }),
    ).resolves.toEqual({
      ok: true,
      count: 120,
      hasNeedsYou: false,
      badgeText: '99+',
      windowTitle: '(99+) Ello',
    });
    expect(document.title).toBe('(99+) Ello');

    await expect(
      desktopSetUnreadBadge({ count: 0, hasNeedsYou: true }),
    ).resolves.toEqual({
      ok: true,
      count: 0,
      hasNeedsYou: true,
      badgeText: '•',
      windowTitle: '(•) Ello',
    });
    await expect(desktopFocusWindow()).resolves.toBe(true);
    expect(bridge.focusWindow).toHaveBeenCalledTimes(1);

    const quitHoldPayloads: number[] = [];
    const unsubQuitHold = desktopOnQuitHoldPrompt((payload) => {
      quitHoldPayloads.push(payload.remainingMs);
    });
    emitQuitHoldPrompt(1200);
    expect(quitHoldPayloads).toEqual([1200]);
    unsubQuitHold();
    emitQuitHoldPrompt(900);
    expect(quitHoldPayloads).toEqual([1200]);
  });

  it('consumes native Uint8Array HTTP/SSE payloads without calling atob and multiplexes concurrent SSE streams over one isolated IPC listener', async () => {
    const { bridge, emitProxySse } = makeMockBridge();
    window.elloDesktop = bridge;

    const encoder = new TextEncoder();
    vi.mocked(bridge.proxyHttp).mockResolvedValueOnce({
      status: 200,
      headers: [['content-type', 'application/json']],
      bodyBytes: encoder.encode('{"binary":true,"text":"中文零拷贝"}'),
    });

    let nextStreamNum = 0;
    vi.mocked(bridge.proxySseStart).mockImplementation(() => {
      nextStreamNum += 1;
      return Promise.resolve({
        streamId: `stream-bin-${nextStreamNum}`,
        status: 200,
        headers: [['content-type', 'text/event-stream']],
        bodyBytes: null,
      });
    });

    const atobSpy = vi.spyOn(globalThis, 'atob');

    const proxyFetch = createProxyFetch({
      source: 'local',
      baseUrl: 'http://127.0.0.1:18421',
    });

    // 1. HTTP 响应直传 Uint8Array，全程 0 次 atob 调用
    const httpRes = await proxyFetch('http://127.0.0.1:18421/v1/health');
    await expect(httpRes.json()).resolves.toEqual({
      binary: true,
      text: '中文零拷贝',
    });
    expect(atobSpy).not.toHaveBeenCalled();

    // 2. 两条并发 SSE 流共用 1 条 IPC 订阅，严格按 streamId 隔离分发与退订
    const sse1 = await proxyFetch('http://127.0.0.1:18421/v1/events/stream', {
      headers: { Accept: 'text/event-stream' },
    });
    const sse2 = await proxyFetch(
      'http://127.0.0.1:18421/v1/sessions/s2/stream',
      { headers: { Accept: 'text/event-stream' } },
    );
    expect(bridge.onProxySseEvent).toHaveBeenCalledTimes(1);

    const reader1 = sse1.body?.getReader();
    const reader2 = sse2.body?.getReader();
    if (!reader1 || !reader2) throw new Error('expected SSE stream readers');

    emitProxySse({
      streamId: 'stream-bin-1',
      type: 'data',
      chunkBytes: encoder.encode('data: from-stream-1\n\n'),
    });
    emitProxySse({
      streamId: 'stream-bin-2',
      type: 'data',
      chunkBytes: encoder.encode('data: from-stream-2\n\n'),
    });

    const chunk1 = await reader1.read();
    const chunk2 = await reader2.read();
    expect(new TextDecoder().decode(chunk1.value)).toBe(
      'data: from-stream-1\n\n',
    );
    expect(new TextDecoder().decode(chunk2.value)).toBe(
      'data: from-stream-2\n\n',
    );
    expect(atobSpy).not.toHaveBeenCalled();

    // 3. 关闭流 1 与取消流 2 均触发精准 proxySseStop，且全部关闭后自动释放 IPC 订阅（新流会重新订阅）
    emitProxySse({ streamId: 'stream-bin-1', type: 'end' });
    expect((await reader1.read()).done).toBe(true);
    expect(bridge.proxySseStop).toHaveBeenCalledWith('stream-bin-1');

    await reader2.cancel();
    expect(bridge.proxySseStop).toHaveBeenCalledWith('stream-bin-2');

    // 重新打开第 3 条流时确认旧订阅已清理并重新建立 1 条新订阅
    const sse3 = await proxyFetch(
      'http://127.0.0.1:18421/v1/sessions/s3/stream',
      { headers: { Accept: 'text/event-stream' } },
    );
    expect(bridge.onProxySseEvent).toHaveBeenCalledTimes(2);
    await sse3.body?.cancel();
  });
});
