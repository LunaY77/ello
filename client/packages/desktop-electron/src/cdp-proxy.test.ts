import http from 'node:http';
import { afterEach, describe, expect, it } from 'vitest';

import {
  CdpWsProxy,
  ElectronDebuggerLease,
  generateCdpToken,
  isAllowedOriginHeader,
  isLoopbackHostHeader,
  verifyTokenConstantTime,
} from './cdp-proxy.js';
import { createMockWebContents } from './test-helpers.js';

function httpRequest(options: {
  port: number;
  path: string;
  headers?: Record<string, string>;
}): Promise<{ statusCode: number; body: string }> {
  return new Promise((resolve, reject) => {
    const req = http.request(
      {
        host: '127.0.0.1',
        port: options.port,
        path: options.path,
        method: 'GET',
        headers: options.headers,
      },
      (res) => {
        const chunks: Buffer[] = [];
        res.on('data', (chunk: Buffer) => chunks.push(chunk));
        res.on('end', () => {
          resolve({
            statusCode: res.statusCode ?? 0,
            body: Buffer.concat(chunks).toString('utf8'),
          });
        });
      },
    );
    req.on('error', reject);
    req.end();
  });
}

describe('ElectronDebuggerLease', () => {
  it('ref-counts attach/detach across multiple consumers and forwards CDP events', async () => {
    const wc = createMockWebContents();
    const lease = new ElectronDebuggerLease(wc);

    lease.acquire('proxy-1');
    lease.acquire('proxy-2');
    expect(lease.refCount).toBe(2);
    expect(lease.isAttached).toBe(true);
    expect(wc.mockDebugger.attachCalls).toEqual(['1.3']);

    const received: { method: string; params: Record<string, unknown> }[] = [];
    const unsub = lease.onEvent((method, params) => {
      received.push({ method, params });
    });

    wc.mockDebugger.emitEvent('Page.loadEventFired', { timestamp: 42 });
    expect(received).toEqual([
      { method: 'Page.loadEventFired', params: { timestamp: 42 } },
    ]);

    const res = await lease.sendCommand('Page.navigate', {
      url: 'http://localhost:5173',
    });
    expect(res).toEqual({
      echoedMethod: 'Page.navigate',
      echoedParams: { url: 'http://localhost:5173' },
    });

    lease.release('proxy-1');
    expect(lease.refCount).toBe(1);
    expect(lease.isAttached).toBe(true);
    expect(wc.mockDebugger.detachCalls).toBe(0);

    unsub();
    lease.release('proxy-2');
    expect(lease.refCount).toBe(0);
    expect(lease.isAttached).toBe(false);
    expect(wc.mockDebugger.detachCalls).toBe(1);
  });

  it('clears consumers when debugger detaches externally', () => {
    const wc = createMockWebContents();
    const lease = new ElectronDebuggerLease(wc);
    lease.acquire('proxy-1');
    wc.mockDebugger.emitDetach('target closed');
    expect(lease.isAttached).toBe(false);
    expect(lease.refCount).toBe(0);
  });
});

describe('CdpWsProxy', () => {
  const proxies: CdpWsProxy[] = [];

  afterEach(async () => {
    while (proxies.length > 0) {
      const proxy = proxies.pop();
      if (proxy) {
        await proxy.close();
      }
    }
  });

  it('generates 256-bit CSPRNG tokens and validates in constant time', () => {
    const tokenA = generateCdpToken();
    const tokenB = generateCdpToken();
    expect(tokenA).toMatch(/^[0-9a-f]{64}$/);
    expect(tokenB).toMatch(/^[0-9a-f]{64}$/);
    expect(tokenA).not.toBe(tokenB);
    expect(verifyTokenConstantTime(tokenA, tokenA)).toBe(true);
    expect(verifyTokenConstantTime(tokenB, tokenA)).toBe(false);
    expect(verifyTokenConstantTime('short', tokenA)).toBe(false);
    expect(verifyTokenConstantTime(null, tokenA)).toBe(false);
    expect(isLoopbackHostHeader('127.0.0.1:9222', 9222)).toBe(true);
    expect(isLoopbackHostHeader('evil.example:9222', 9222)).toBe(false);
    expect(isAllowedOriginHeader(undefined)).toBe(true);
    expect(isAllowedOriginHeader('http://localhost:5173')).toBe(true);
    expect(isAllowedOriginHeader('https://attacker.example')).toBe(false);
  });

  it('binds strictly to 127.0.0.1 ephemeral port and rejects unauthenticated or invalid requests', async () => {
    const wc = createMockWebContents();
    const lease = new ElectronDebuggerLease(wc);
    const leases = new Map([['btab_demo01', lease]]);
    const proxy = new CdpWsProxy({
      getLease: (tabId) => leases.get(tabId) ?? null,
      listTabIds: () => [...leases.keys()],
    });
    proxies.push(proxy);

    const bound = await proxy.start();
    expect(bound.host).toBe('127.0.0.1');
    expect(bound.port).toBeGreaterThan(0);

    // Unauthenticated request -> 401
    const noToken = await httpRequest({
      port: bound.port,
      path: '/json/version',
    });
    expect(noToken.statusCode).toBe(401);

    // Wrong token -> 401
    const badToken = await httpRequest({
      port: bound.port,
      path: '/json/version?token=deadbeef',
    });
    expect(badToken.statusCode).toBe(401);

    // Untrusted Origin -> 403
    const cdpUrl = new URL(proxy.getCdpUrl('btab_demo01'));
    const validToken = cdpUrl.searchParams.get('token') ?? '';
    const badOrigin = await httpRequest({
      port: bound.port,
      path: `/json/version?token=${validToken}`,
      headers: { Origin: 'https://evil.example' },
    });
    expect(badOrigin.statusCode).toBe(403);

    // Forbidden browser_page_id query param -> 400 (Decision A2)
    const legacyParam = await httpRequest({
      port: bound.port,
      path: `/json/list?token=${validToken}&browser_page_id=legacy`,
    });
    expect(legacyParam.statusCode).toBe(400);

    // Authenticated via Authorization: Bearer -> 200
    const authed = await httpRequest({
      port: bound.port,
      path: '/json/list',
      headers: { Authorization: `Bearer ${validToken}` },
    });
    expect(authed.statusCode).toBe(200);
    const list = JSON.parse(authed.body) as {
      browser_tab_id: string;
      webSocketDebuggerUrl: string;
    }[];
    expect(list).toHaveLength(1);
    expect(list[0]?.browser_tab_id).toBe('btab_demo01');
    expect(proxy.getRedactedCdpUrl('btab_demo01')).toContain(
      'token=<redacted>',
    );
    expect(proxy.getRedactedCdpUrl('btab_demo01')).not.toContain(validToken);
  });

  it('bridges real WebSocket CDP commands and events over 127.0.0.1 and releases lease on close', async () => {
    const wc = createMockWebContents();
    const lease = new ElectronDebuggerLease(wc);
    const leases = new Map([['btab_live01', lease]]);
    const proxy = new CdpWsProxy({
      getLease: (tabId) => leases.get(tabId) ?? null,
      listTabIds: () => [...leases.keys()],
    });
    proxies.push(proxy);
    await proxy.start();

    const wsUrl = proxy.getCdpUrl('btab_live01');
    const ws = new WebSocket(wsUrl);

    await new Promise<void>((resolve, reject) => {
      ws.addEventListener(
        'open',
        () => {
          resolve();
        },
        { once: true },
      );
      ws.addEventListener(
        'error',
        () => {
          reject(new Error('WebSocket connection failed'));
        },
        { once: true },
      );
    });

    expect(lease.isAttached).toBe(true);
    expect(lease.refCount).toBe(1);

    const responsePromise = new Promise<Record<string, unknown>>((resolve) => {
      ws.addEventListener(
        'message',
        (event) => {
          resolve(JSON.parse(String(event.data)) as Record<string, unknown>);
        },
        { once: true },
      );
    });

    ws.send(
      JSON.stringify({
        id: 7,
        method: 'Runtime.evaluate',
        params: { expression: '1 + 1' },
      }),
    );

    const response = await responsePromise;
    expect(response).toEqual({
      id: 7,
      result: {
        echoedMethod: 'Runtime.evaluate',
        echoedParams: { expression: '1 + 1' },
      },
    });

    const eventPromise = new Promise<Record<string, unknown>>((resolve) => {
      ws.addEventListener(
        'message',
        (event) => {
          resolve(JSON.parse(String(event.data)) as Record<string, unknown>);
        },
        { once: true },
      );
    });
    wc.mockDebugger.emitEvent('Network.requestWillBeSent', { requestId: 'r1' });
    expect(await eventPromise).toEqual({
      method: 'Network.requestWillBeSent',
      params: { requestId: 'r1' },
    });

    const closedPromise = new Promise<void>((resolve) => {
      ws.addEventListener(
        'close',
        () => {
          resolve();
        },
        { once: true },
      );
    });
    ws.close(1000, 'done');
    await closedPromise;

    // Wait one tick for server socket teardown
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(lease.refCount).toBe(0);
    expect(lease.isAttached).toBe(false);
  });

  it('isolates per-tab scoped tokens across WebSocket upgrades, /json/list, and disconnect revocation', async () => {
    const wcA = createMockWebContents();
    const wcB = createMockWebContents();
    const leaseA = new ElectronDebuggerLease(wcA);
    const leaseB = new ElectronDebuggerLease(wcB);
    const leases = new Map([
      ['btab_scope_a', leaseA],
      ['btab_scope_b', leaseB],
    ]);
    const proxy = new CdpWsProxy({
      getLease: (tabId) => leases.get(tabId) ?? null,
      listTabIds: () => [...leases.keys()],
    });
    proxies.push(proxy);
    const bound = await proxy.start();

    const scopedUrlA = proxy.getScopedCdpUrl('btab_scope_a');
    const parsedA = new URL(scopedUrlA);
    const scopedTokenA = parsedA.searchParams.get('token') ?? '';
    expect(scopedTokenA).toMatch(/^[0-9a-f]{64}$/);
    const masterToken =
      new URL(proxy.getCdpUrl('btab_scope_a')).searchParams.get('token') ?? '';
    expect(scopedTokenA).not.toBe(masterToken);

    // /json/list with scopedTokenA returns ONLY btab_scope_a (never leaks btab_scope_b or masterToken)
    const listResp = await httpRequest({
      port: bound.port,
      path: `/json/list?token=${scopedTokenA}`,
    });
    expect(listResp.statusCode).toBe(200);
    const listed = JSON.parse(listResp.body) as Array<{
      browser_tab_id: string;
      webSocketDebuggerUrl: string;
    }>;
    expect(listed.map((item) => item.browser_tab_id)).toEqual(['btab_scope_a']);
    expect(listed[0]?.webSocketDebuggerUrl).toBe(scopedUrlA);
    expect(listResp.body).not.toContain('btab_scope_b');
    expect(listResp.body).not.toContain(masterToken);

    // WebSocket upgrade to authorized btab_scope_a succeeds
    const wsA = new WebSocket(scopedUrlA);
    await new Promise<void>((resolve, reject) => {
      wsA.addEventListener(
        'open',
        () => {
          resolve();
        },
        { once: true },
      );
      wsA.addEventListener(
        'error',
        () => {
          reject(new Error('scoped wsA failed'));
        },
        { once: true },
      );
    });
    const evalReply = new Promise<Record<string, unknown>>((resolve) => {
      wsA.addEventListener(
        'message',
        (ev) => {
          resolve(JSON.parse(String(ev.data)) as Record<string, unknown>);
        },
        { once: true },
      );
    });
    wsA.send(
      JSON.stringify({
        id: 11,
        method: 'Runtime.evaluate',
        params: { expression: '2 + 2' },
      }),
    );
    expect(await evalReply).toMatchObject({
      id: 11,
      result: { echoedMethod: 'Runtime.evaluate' },
    });
    wsA.close(1000, 'done');

    // Cross-tab WebSocket upgrade to btab_scope_b with scopedTokenA is strictly rejected (403)
    const crossTabStatus = await new Promise<number>((resolve, reject) => {
      const req = http.request({
        host: '127.0.0.1',
        port: bound.port,
        path: `/cdp/btab_scope_b?token=${scopedTokenA}`,
        headers: {
          Connection: 'Upgrade',
          Upgrade: 'websocket',
          'Sec-WebSocket-Key': 'dGhlIHNhbXBsZSBub25jZQ==',
          'Sec-WebSocket-Version': '13',
        },
      });
      req.on('response', (res) => {
        resolve(res.statusCode ?? 0);
      });
      req.on('upgrade', () => {
        reject(new Error('Cross-tab upgrade must not succeed'));
      });
      req.on('error', reject);
      req.end();
    });
    expect(crossTabStatus).toBe(403);

    // Disconnecting tab revokes its scoped token immediately
    proxy.disconnectTab('btab_scope_a');
    const revokedResp = await httpRequest({
      port: bound.port,
      path: `/json/list?token=${scopedTokenA}`,
    });
    expect(revokedResp.statusCode).toBe(401);
  });
});
