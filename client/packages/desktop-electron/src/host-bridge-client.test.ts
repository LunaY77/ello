import { afterEach, describe, expect, it, vi } from 'vitest';

import { CdpWsProxy } from './cdp-proxy.js';
import { DESKTOP_IPC_CHANNELS } from './desktop-ipc.js';
import {
  HostBridgeClient,
  JSONRPC_INVALID_PARAMS,
  JSONRPC_METHOD_NOT_FOUND,
} from './host-bridge-client.js';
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

    // Server application-level ping -> immediate pong reply (prevents 30s ws_pong_timeout)
    ws?.simulateMessage({ type: 'ping', ts: 12345.6 });
    await vi.advanceTimersByTimeAsync(0);
    const pongResp = JSON.parse(ws?.sent.at(-1) ?? '{}') as {
      type: string;
      ts: number;
    };
    expect(pongResp).toEqual({ type: 'pong', ts: 12345.6 });

    client.dispose();
    expect(client.isConnected).toBe(false);
    await cdpProxy.close();
  });
});
