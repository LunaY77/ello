import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

import { afterEach, describe, expect, it, vi } from 'vitest';

import { CdpWsProxy } from './cdp-proxy.js';
import { DESKTOP_IPC_CHANNELS } from './desktop-ipc.js';
import {
  HostBridgeClient,
  JSONRPC_INVALID_PARAMS,
  JSONRPC_METHOD_NOT_FOUND,
} from './host-bridge-client.js';
import { buildLocalHostBridgeUrl, createElloDesktopApp } from './main.js';
import { FakeWebSocket, createMockElectronRuntime } from './test-helpers.js';
import { WindowManager } from './window-manager.js';

describe('HostBridgeClient', () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it('advertises webview_browser capability, sends heartbeats, and handles browser.* RPC using browser_tab_id', async () => {
    vi.useFakeTimers();
    const mock = createMockElectronRuntime();
    const windowManager = new WindowManager(mock.runtime);
    await windowManager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });
    const cdpProxy = new CdpWsProxy(windowManager);
    await cdpProxy.start();

    const sockets: FakeWebSocket[] = [];
    const client = new HostBridgeClient({
      bridgeUrl: 'ws://127.0.0.1:8765/v1/hosts/bridge',
      ticket: 'short-ticket-123',
      hostId: 'host_mac01',
      heartbeatIntervalMs: 5_000,
      autoReconnect: false,
      windowManager,
      cdpProxy,
      webSocketFactory: (url) => {
        const ws = new FakeWebSocket(url);
        sockets.push(ws);
        return ws;
      },
    });

    client.connect();
    const ws = sockets[0];
    expect(ws).toBeDefined();
    expect(ws?.url).toBe(
      'ws://127.0.0.1:8765/v1/hosts/bridge?ticket=short-ticket-123',
    );

    ws?.simulateOpen();
    expect(client.isConnected).toBe(true);

    // First message is host.register advertising capabilities: ["webview_browser"]
    const registerFrame = JSON.parse(ws?.sent[0] ?? '{}') as {
      id: string;
      method: string;
      params: { host_id: string; capabilities: string[] };
    };
    expect(registerFrame.method).toBe('host.register');
    expect(registerFrame.params.host_id).toBe('host_mac01');
    expect(registerFrame.params.capabilities).toEqual(['webview_browser']);

    // Acknowledge registration
    ws?.simulateMessage({
      jsonrpc: '2.0',
      id: registerFrame.id,
      result: { registered: true },
    });

    // Advance timer -> heartbeat notification emitted
    vi.advanceTimersByTime(5_000);
    const heartbeatFrame = JSON.parse(ws?.sent[1] ?? '{}') as {
      method: string;
      params: { host_id: string; capabilities: string[] };
    };
    expect(heartbeatFrame.method).toBe('host.heartbeat');
    expect(heartbeatFrame.params.capabilities).toEqual(['webview_browser']);

    // Inbound browser.tabs.create
    ws?.simulateMessage({
      jsonrpc: '2.0',
      id: 'srv-1',
      method: 'browser.tabs.create',
      params: {
        browser_tab_id: 'btab_rpc01',
        profile_id: 'qa',
        url: 'http://localhost:5173',
      },
    });
    await vi.advanceTimersByTimeAsync(0);
    const createResp = JSON.parse(ws?.sent.at(-1) ?? '{}') as {
      id: string;
      result: { browser_tab_id: string; partition_key: string };
    };
    expect(createResp.id).toBe('srv-1');
    expect(createResp.result.browser_tab_id).toBe('btab_rpc01');
    expect(createResp.result.partition_key).toBe('persist:ello-profile-qa');

    // Inbound browser.tabs.cdp_endpoint returns authenticated 127.0.0.1 URL
    ws?.simulateMessage({
      jsonrpc: '2.0',
      id: 'srv-2',
      method: 'browser.tabs.cdp_endpoint',
      params: { browser_tab_id: 'btab_rpc01' },
    });
    await vi.advanceTimersByTimeAsync(0);
    const cdpResp = JSON.parse(ws?.sent.at(-1) ?? '{}') as {
      id: string;
      result: { browser_tab_id: string; cdp_ws_url: string };
    };
    expect(cdpResp.result.browser_tab_id).toBe('btab_rpc01');
    expect(cdpResp.result.cdp_ws_url).toMatch(
      /^ws:\/\/127\.0\.0\.1:\d+\/cdp\/btab_rpc01\?token=[0-9a-f]{64}$/,
    );

    // Inbound browser.handoff_required & browser.agent_cursor forward to renderer
    ws?.simulateMessage({
      jsonrpc: '2.0',
      id: 'srv-3',
      method: 'browser.handoff_required',
      params: {
        browser_tab_id: 'btab_rpc01',
        reason: 'passkey',
        origin: 'https://github.com',
        message: 'Complete Touch ID verification',
      },
    });
    ws?.simulateMessage({
      jsonrpc: '2.0',
      id: 'srv-4',
      method: 'browser.agent_cursor',
      params: {
        browser_tab_id: 'btab_rpc01',
        x: 240,
        y: 120,
        action: 'click',
        label: 'Sign in',
      },
    });
    await vi.advanceTimersByTimeAsync(0);

    const mainWc = mock.getMainWebContents();
    expect(
      mainWc?.sentMessages.some(
        (m) =>
          m.channel === DESKTOP_IPC_CHANNELS.eventHandoffRequired &&
          (m.args[0] as { browser_tab_id: string }).browser_tab_id ===
            'btab_rpc01',
      ),
    ).toBe(true);
    expect(
      mainWc?.sentMessages.some(
        (m) =>
          m.channel === DESKTOP_IPC_CHANNELS.eventAgentCursor &&
          (m.args[0] as { action: string }).action === 'click',
      ),
    ).toBe(true);

    // Decision A2: forbidden browser_page_id is strictly rejected with -32602
    ws?.simulateMessage({
      jsonrpc: '2.0',
      id: 'srv-bad-a2',
      method: 'browser.tabs.navigate',
      params: { browser_page_id: 'btab_rpc01', url: 'https://example.com' },
    });
    await vi.advanceTimersByTimeAsync(0);
    const badA2Resp = JSON.parse(ws?.sent.at(-1) ?? '{}') as {
      id: string;
      error: { code: number; message: string };
    };
    expect(badA2Resp.id).toBe('srv-bad-a2');
    expect(badA2Resp.error.code).toBe(JSONRPC_INVALID_PARAMS);
    expect(badA2Resp.error.message).toContain('browser_tab_id');

    // Unknown method -> -32601
    ws?.simulateMessage({
      jsonrpc: '2.0',
      id: 'srv-unknown',
      method: 'browser.nonexistent',
      params: {},
    });
    await vi.advanceTimersByTimeAsync(0);
    const unknownResp = JSON.parse(ws?.sent.at(-1) ?? '{}') as {
      error: { code: number };
    };
    expect(unknownResp.error.code).toBe(JSONRPC_METHOD_NOT_FOUND);

    client.dispose();
    expect(client.isConnected).toBe(false);
    await cdpProxy.close();
  });

  it('executes server browser.action and browser.snapshot RPCs on WebContentsView, tracks lease_epoch, and sends host.unregister on dispose', async () => {
    vi.useFakeTimers();
    const mock = createMockElectronRuntime();
    const windowManager = new WindowManager(mock.runtime);
    await windowManager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });
    const cdpProxy = new CdpWsProxy(windowManager);
    await cdpProxy.start();

    const sockets: FakeWebSocket[] = [];
    const lookupTabUrl = vi.fn((tabId: string) =>
      Promise.resolve(
        tabId === 'btab_auto01' ? 'https://example.com/app' : null,
      ),
    );

    const client = new HostBridgeClient({
      bridgeUrl: 'ws://127.0.0.1:18421/v1/hosts/bridge',
      ticket: 'one-time-ticket',
      hostId: 'desktop_darwin',
      displayName: 'Ello Desktop',
      heartbeatIntervalMs: 5_000,
      autoReconnect: false,
      windowManager,
      cdpProxy,
      lookupTabUrl,
      webSocketFactory: (url) => {
        const ws = new FakeWebSocket(url);
        sockets.push(ws);
        return ws;
      },
    });

    client.connect();
    const ws = sockets[0];
    expect(ws).toBeDefined();
    ws?.simulateOpen();

    // Verify strict Go protocol.RegisterParams shape
    const regFrame = JSON.parse(ws?.sent[0] ?? '{}') as {
      id: string;
      method: string;
      params: Record<string, unknown>;
    };
    expect(regFrame.method).toBe('host.register');
    expect(regFrame.params.node_kind).toBe('desktop');
    expect(regFrame.params.transport).toBe('direct');
    expect(regFrame.params.cdp_ws_url).toBeUndefined();

    // Acknowledge register with lease_epoch = 7
    ws?.simulateMessage({
      jsonrpc: '2.0',
      id: regFrame.id,
      result: {
        host_id: 'desktop_darwin',
        connection_id: 'hbws_1',
        capabilities: ['webview_browser'],
        status: 'registered',
        lease_epoch: 7,
      },
    });
    await vi.advanceTimersByTimeAsync(0);

    // Server ping -> pong
    ws?.simulateMessage({ type: 'ping' });
    await vi.advanceTimersByTimeAsync(0);
    expect(JSON.parse(ws?.sent.at(-1) ?? '{}')).toEqual({ type: 'pong' });

    // Heartbeat carries lease_epoch = 7
    vi.advanceTimersByTime(5_000);
    const hbFrame = JSON.parse(ws?.sent.at(-1) ?? '{}') as {
      method: string;
      params: { lease_epoch?: number };
    };
    expect(hbFrame.method).toBe('host.heartbeat');
    expect(hbFrame.params.lease_epoch).toBe(7);

    // browser.snapshot auto-materializes tab using lookupTabUrl and returns fail-closed ok=true payload
    ws?.simulateMessage({
      jsonrpc: '2.0',
      id: 'srv-snap-1',
      method: 'browser.snapshot',
      params: {
        browser_tab_id: 'btab_auto01',
        profile_id: 'default',
        delta: false,
        interactive_only: true,
        compact: true,
      },
    });
    await vi.advanceTimersByTimeAsync(0);
    expect(lookupTabUrl).toHaveBeenCalledWith('btab_auto01');
    const snapResp = JSON.parse(ws?.sent.at(-1) ?? '{}') as {
      id: string;
      result: { ok: boolean; url: string; snapshot: string };
    };
    expect(snapResp.id).toBe('srv-snap-1');
    expect(snapResp.result.ok).toBe(true);
    expect(snapResp.result.url).toBe('https://example.com/app');
    expect(typeof snapResp.result.snapshot).toBe('string');

    // browser.action goto navigates the existing same-screen WebContentsView
    ws?.simulateMessage({
      jsonrpc: '2.0',
      id: 'srv-act-goto',
      method: 'browser.action',
      params: {
        browser_tab_id: 'btab_auto01',
        profile_id: 'default',
        action: 'goto',
        url: 'https://example.com/next',
      },
    });
    await vi.advanceTimersByTimeAsync(0);
    const gotoResp = JSON.parse(ws?.sent.at(-1) ?? '{}') as {
      id: string;
      result: { ok: boolean; navigated: boolean; url: string };
    };
    expect(gotoResp.id).toBe('srv-act-goto');
    expect(gotoResp.result.ok).toBe(true);
    expect(gotoResp.result.navigated).toBe(true);
    expect(gotoResp.result.url).toBe('https://example.com/next');

    // Configure CDP debugger responder for click on the real WebContents instance
    const tabWc = mock.createdViews[0]?.webContents;
    expect(tabWc).toBeDefined();
    tabWc?.mockDebugger.setCommandResponder((method, params) => {
      if (method === 'Runtime.evaluate') {
        const expr =
          typeof params?.expression === 'string' ? params.expression : '';
        if (expr.includes('printCountBefore')) {
          return {
            result: {
              value: {
                ok: true,
                x: 100,
                y: 60,
                label: '@e1',
                printCountBefore: 0,
              },
            },
          };
        }
        return {
          result: {
            value: {
              url: 'https://example.com/next',
              title: '',
              printCount: 0,
            },
          },
        };
      }
      return {};
    });

    ws?.simulateMessage({
      jsonrpc: '2.0',
      id: 'srv-act-click',
      method: 'browser.action',
      params: {
        browser_tab_id: 'btab_auto01',
        profile_id: 'default',
        action: 'click',
        ref: '@e1',
      },
    });
    await vi.advanceTimersByTimeAsync(0);
    const clickResp = JSON.parse(ws?.sent.at(-1) ?? '{}') as {
      id: string;
      result: { ok: boolean; output: string };
    };
    expect(clickResp.id).toBe('srv-act-click');
    expect(clickResp.result.ok).toBe(true);
    expect(clickResp.result.output).toBe('Clicked @e1');
    expect(
      tabWc?.mockDebugger.commands.some(
        (c) =>
          c.method === 'Input.dispatchMouseEvent' &&
          c.params?.type === 'mousePressed' &&
          c.params.x === 100 &&
          c.params.y === 60,
      ),
    ).toBe(true);

    // browser.action screenshot captures PNG dataUrl
    ws?.simulateMessage({
      jsonrpc: '2.0',
      id: 'srv-act-shot',
      method: 'browser.action',
      params: {
        browser_tab_id: 'btab_auto01',
        profile_id: 'default',
        action: 'screenshot',
      },
    });
    await vi.advanceTimersByTimeAsync(0);
    const shotResp = JSON.parse(ws?.sent.at(-1) ?? '{}') as {
      id: string;
      result: { ok: boolean; output: string };
    };
    expect(shotResp.id).toBe('srv-act-shot');
    expect(shotResp.result.ok).toBe(true);
    expect(shotResp.result.output).toMatch(/^data:image\/png;base64,/);

    // dispose() sends host.unregister notification with lease_epoch = 7
    client.dispose();
    const unregFrame = JSON.parse(ws?.sent.at(-1) ?? '{}') as {
      method: string;
      params: { host_id: string; lease_epoch?: number; reason: string };
    };
    expect(unregFrame.method).toBe('host.unregister');
    expect(unregFrame.params.host_id).toBe('desktop_darwin');
    expect(unregFrame.params.lease_epoch).toBe(7);
    expect(unregFrame.params.reason).toBe('desktop_shutdown');

    await cdpProxy.close();
  });

  it('auto-connects local HostBridgeClient with fresh stream ticket when local ello-server is discovered', async () => {
    expect(buildLocalHostBridgeUrl('http://127.0.0.1:18421')).toBe(
      'ws://127.0.0.1:18421/v1/hosts/bridge',
    );
    expect(buildLocalHostBridgeUrl('https://evil.example.com:8443')).toBeNull();

    const tempHome = mkdtempSync(path.join(tmpdir(), 'ello-hb-auto-'));
    try {
      const runDir = path.join(tempHome, 'run');
      mkdirSync(runDir, { recursive: true });
      writeFileSync(path.join(runDir, 'api.token'), 'local-secret-tok', 'utf8');
      writeFileSync(
        path.join(runDir, 'server.json'),
        JSON.stringify({
          url: 'http://127.0.0.1:19421',
          pid: process.pid,
          started_at: new Date().toISOString(),
        }),
        'utf8',
      );

      const mock = createMockElectronRuntime();
      const sockets: FakeWebSocket[] = [];
      const fetchMock = vi.fn((input: string | URL | Request) => {
        const url =
          typeof input === 'string'
            ? input
            : input instanceof URL
              ? input.toString()
              : input.url;
        if (url.includes('/v1/auth/stream-ticket?channel=host_bridge')) {
          return Promise.resolve(
            new Response(JSON.stringify({ ticket: 'fresh-hb-ticket' }), {
              status: 200,
              headers: { 'Content-Type': 'application/json' },
            }),
          );
        }
        return Promise.resolve(new Response('{}', { status: 404 }));
      }) as unknown as typeof fetch;

      const appHandle = createElloDesktopApp({
        appUrl: 'http://127.0.0.1:4198',
        elloHome: tempHome,
        autoConnectLocalHostBridge: true,
        hostBridgeFetchImpl: fetchMock,
        runtime: mock.runtime,
        webSocketFactory: (url) => {
          const ws = new FakeWebSocket(url);
          sockets.push(ws);
          return ws;
        },
      });

      await appHandle.start();
      await vi.waitFor(() => {
        expect(appHandle.hostBridge).not.toBeNull();
        expect(sockets).toHaveLength(1);
        expect(sockets[0]?.url).toBe(
          'ws://127.0.0.1:19421/v1/hosts/bridge?ticket=fresh-hb-ticket',
        );
      });
      await appHandle.dispose();
    } finally {
      rmSync(tempHome, { recursive: true, force: true });
    }
  });

  it('fails closed with SCREENSHOT_TOO_LARGE when screenshot remains above the 2 MiB WS frame budget', async () => {
    const mock = createMockElectronRuntime();
    const windowManager = new WindowManager(mock.runtime);
    await windowManager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });
    await windowManager.createTab({
      browserTabId: 'btab_huge_shot',
      profileId: 'default',
      url: 'https://example.com/huge',
    });

    const hugeDataUrl = `data:image/png;base64,${'A'.repeat(1_600_000)}`;
    vi.spyOn(windowManager, 'captureTabScreenshotResult').mockResolvedValue({
      url: 'https://example.com/huge',
      title: 'Huge Page',
      dataUrl: hugeDataUrl,
      width: 3840,
      height: 2160,
    });
    vi.spyOn(windowManager, 'getLease').mockReturnValue(null);

    const cdpProxy = new CdpWsProxy(windowManager);
    await cdpProxy.start();
    const sockets: FakeWebSocket[] = [];
    const client = new HostBridgeClient({
      bridgeUrl: 'ws://127.0.0.1:18421/v1/hosts/bridge',
      ticket: 't',
      hostId: 'desktop_darwin',
      autoReconnect: false,
      windowManager,
      cdpProxy,
      webSocketFactory: (url) => {
        const ws = new FakeWebSocket(url);
        sockets.push(ws);
        return ws;
      },
    });
    client.connect();
    const ws = sockets[0];
    ws?.simulateOpen();
    ws?.simulateMessage({
      jsonrpc: '2.0',
      id: 'srv-huge-shot',
      method: 'browser.action',
      params: {
        browser_tab_id: 'btab_huge_shot',
        action: 'screenshot',
      },
    });
    await vi.waitFor(() => {
      const resp = ws?.sent
        .map((raw) => JSON.parse(raw) as { id?: string; result?: unknown })
        .find((frame) => frame.id === 'srv-huge-shot');
      expect(resp?.result).toMatchObject({
        ok: false,
        error_code: 'SCREENSHOT_TOO_LARGE',
      });
    });

    client.dispose();
    await cdpProxy.close();
  });

  it('awaits initial navigation and offscreen CDP metrics before immediate browser.action screenshot after open', async () => {
    vi.useFakeTimers();
    const mock = createMockElectronRuntime();
    const origCreateView = mock.runtime.createWebContentsView.bind(
      mock.runtime,
    );
    const loadGate: { finish: (() => void) | null } = { finish: null };
    mock.runtime.createWebContentsView = (opts) => {
      const view = origCreateView(opts);
      const created = mock.createdViews.at(-1)?.webContents;
      if (created) {
        created.setLoadUrlHandler((url) => {
          created.pushHistoryUrl(url);
          created.setTitle('Canvas Fixture');
          // Simulate Electron 40 resolving loadURL while main frame is still loading
          created.setLoadingState({ loading: true, mainFrame: true });
          loadGate.finish = () => {
            created.emit('did-finish-load');
            created.emit('did-stop-loading');
          };
          return Promise.resolve();
        });
        created.capturePage = () =>
          Promise.resolve({
            toPNG: () => Buffer.alloc(0),
            getSize: () => ({ width: 0, height: 0 }),
          });
        created.mockDebugger.setCommandResponder((method) => {
          if (method === 'Page.captureScreenshot') {
            return {
              data: Buffer.from('rendered-canvas-png').toString('base64'),
            };
          }
          return {};
        });
      }
      return view;
    };

    const windowManager = new WindowManager(mock.runtime);
    await windowManager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });
    const cdpProxy = new CdpWsProxy(windowManager);
    await cdpProxy.start();

    const sockets: FakeWebSocket[] = [];
    const client = new HostBridgeClient({
      bridgeUrl: 'ws://127.0.0.1:18421/v1/hosts/bridge',
      ticket: 't',
      hostId: 'desktop_darwin',
      autoReconnect: false,
      windowManager,
      cdpProxy,
      lookupTabUrl: (tabId) =>
        Promise.resolve(
          tabId === 'btab_open_shot'
            ? 'http://127.0.0.1:9999/canvas.html'
            : null,
        ),
      webSocketFactory: (url) => {
        const ws = new FakeWebSocket(url);
        sockets.push(ws);
        return ws;
      },
    });
    client.connect();
    const ws = sockets[0];
    ws?.simulateOpen();

    ws?.simulateMessage({
      jsonrpc: '2.0',
      id: 'srv-open-immediate-shot',
      method: 'browser.action',
      params: {
        browser_tab_id: 'btab_open_shot',
        profile_id: 'default',
        action: 'screenshot',
      },
    });
    await vi.advanceTimersByTimeAsync(0);

    // Screenshot MUST NOT complete until main-frame loading finishes
    const beforeLoadResp = ws?.sent
      .map((raw) => JSON.parse(raw) as { id?: string })
      .find((frame) => frame.id === 'srv-open-immediate-shot');
    expect(beforeLoadResp).toBeUndefined();

    loadGate.finish?.();
    await vi.advanceTimersByTimeAsync(0);

    const shotResp = ws?.sent
      .map(
        (raw) =>
          JSON.parse(raw) as {
            id?: string;
            result?: {
              ok: boolean;
              output: string;
              url: string;
              title: string;
            };
          },
      )
      .find((frame) => frame.id === 'srv-open-immediate-shot');
    expect(shotResp?.result).toMatchObject({
      ok: true,
      url: 'http://127.0.0.1:9999/canvas.html',
      title: 'Canvas Fixture',
      output: `data:image/png;base64,${Buffer.from('rendered-canvas-png').toString('base64')}`,
    });

    const tabWc = mock.createdViews[0]?.webContents;
    expect(tabWc?.mockDebugger.commands.map((c) => c.method)).toEqual([
      'Emulation.setDeviceMetricsOverride',
      'Page.captureScreenshot',
      'Emulation.clearDeviceMetricsOverride',
    ]);

    client.dispose();
    await cdpProxy.close();
  });
});
