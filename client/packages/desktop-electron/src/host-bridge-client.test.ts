import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  HostBridgeClient,
  JSONRPC_METHOD_NOT_FOUND,
} from './host-bridge-client.js';
import { buildLocalHostBridgeUrl, createElloDesktopApp } from './main.js';
import { FakeWebSocket, createMockElectronRuntime } from './test-helpers.js';

const SERVER_REGISTER_PARAMS_KEYS = new Set([
  'host_id',
  'capabilities',
  'lease',
  'platform',
  'shell_version',
  'display_name',
  'node_kind',
  'os',
  'arch',
  'transport',
]);

const SERVER_HEARTBEAT_PARAMS_KEYS = new Set([
  'host_id',
  'lease_epoch',
  'capabilities',
  'lease',
  'active_jobs',
  'at',
]);

const SERVER_UNREGISTER_PARAMS_KEYS = new Set([
  'host_id',
  'lease_epoch',
  'reason',
]);

describe('HostBridgeClient', () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it('advertises design_mode capability, tracks lease_epoch across strict heartbeats, handles ping/pong, rejects unknown RPC methods, and unregisters on dispose', async () => {
    vi.useFakeTimers();

    const sockets: FakeWebSocket[] = [];
    const client = new HostBridgeClient({
      bridgeUrl: 'ws://127.0.0.1:8765/v1/hosts/bridge',
      ticket: 'short-ticket-123',
      hostId: 'host_mac01',
      displayName: 'Ello Desktop',
      heartbeatIntervalMs: 5_000,
      autoReconnect: false,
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

    const registerFrame = JSON.parse(ws?.sent[0] ?? '{}') as {
      id: string;
      method: string;
      params: Record<string, unknown>;
    };
    expect(registerFrame.method).toBe('host.register');
    expect(registerFrame.params.host_id).toBe('host_mac01');
    expect(registerFrame.params.capabilities).toEqual(['design_mode']);
    expect(registerFrame.params.node_kind).toBe('desktop');
    expect(registerFrame.params.transport).toBe('direct');
    expect(registerFrame.params.cdp_ws_url).toBeUndefined();
    for (const key of Object.keys(registerFrame.params)) {
      expect(SERVER_REGISTER_PARAMS_KEYS.has(key)).toBe(true);
    }

    ws?.simulateMessage({
      jsonrpc: '2.0',
      id: registerFrame.id,
      result: {
        host_id: 'host_mac01',
        connection_id: 'hbws_1',
        capabilities: ['design_mode'],
        status: 'registered',
        lease_epoch: 7,
      },
    });
    await vi.advanceTimersByTimeAsync(0);

    ws?.simulateMessage({ type: 'ping' });
    await vi.advanceTimersByTimeAsync(0);
    expect(JSON.parse(ws?.sent.at(-1) ?? '{}')).toEqual({ type: 'pong' });

    vi.advanceTimersByTime(5_000);
    const heartbeatFrame = JSON.parse(ws?.sent.at(-1) ?? '{}') as {
      method: string;
      params: Record<string, unknown>;
    };
    expect(heartbeatFrame.method).toBe('host.heartbeat');
    expect(heartbeatFrame.params.host_id).toBe('host_mac01');
    expect(heartbeatFrame.params.lease_epoch).toBe(7);
    expect(heartbeatFrame.params.capabilities).toEqual(['design_mode']);
    expect(typeof heartbeatFrame.params.at).toBe('string');
    expect('active_tab_count' in heartbeatFrame.params).toBe(false);
    expect('cdp_ws_url' in heartbeatFrame.params).toBe(false);
    for (const key of Object.keys(heartbeatFrame.params)) {
      expect(SERVER_HEARTBEAT_PARAMS_KEYS.has(key)).toBe(true);
    }

    ws?.simulateMessage({
      jsonrpc: '2.0',
      id: 'srv-unknown',
      method: 'host.unknown_rpc',
      params: {},
    });
    await vi.advanceTimersByTimeAsync(0);
    const unknownResp = JSON.parse(ws?.sent.at(-1) ?? '{}') as {
      id: string;
      error: { code: number };
    };
    expect(unknownResp.id).toBe('srv-unknown');
    expect(unknownResp.error.code).toBe(JSONRPC_METHOD_NOT_FOUND);

    client.dispose();
    expect(client.isConnected).toBe(false);
    const unregFrame = JSON.parse(ws?.sent.at(-1) ?? '{}') as {
      method: string;
      params: Record<string, unknown>;
    };
    expect(unregFrame.method).toBe('host.unregister');
    expect(unregFrame.params.host_id).toBe('host_mac01');
    expect(unregFrame.params.lease_epoch).toBe(7);
    expect(unregFrame.params.reason).toBe('desktop_shutdown');
    for (const key of Object.keys(unregFrame.params)) {
      expect(SERVER_UNREGISTER_PARAMS_KEYS.has(key)).toBe(true);
    }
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
});
