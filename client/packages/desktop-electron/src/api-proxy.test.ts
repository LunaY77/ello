import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { createServer, type Server } from 'node:http';
import { tmpdir } from 'node:os';
import path from 'node:path';

import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  DesktopApiProxy,
  buildProxyHeaders,
  parseProxyMethod,
  validateProxyTargetUrl,
  type ProxySseEventPayload,
} from './api-proxy.js';
import { DesktopTokenStore } from './token-store.js';

const servers: Server[] = [];
const tempDirs: string[] = [];

afterEach(async () => {
  while (servers.length > 0) {
    const server = servers.pop();
    if (server) {
      await new Promise<void>((resolve) => {
        server.close(() => {
          resolve();
        });
      });
    }
  }
  while (tempDirs.length > 0) {
    const dir = tempDirs.pop();
    if (dir) {
      rmSync(dir, { recursive: true, force: true });
    }
  }
});

describe('DesktopApiProxy security validation', () => {
  it('enforces local loopback-only, manual HTTPS/loopback-HTTP, and /v1 path restrictions', () => {
    // local 仅允许 loopback + /v1
    expect(
      validateProxyTargetUrl('local', 'http://127.0.0.1:8080', '/v1/sessions')
        .href,
    ).toBe('http://127.0.0.1:8080/v1/sessions');
    expect(
      validateProxyTargetUrl('local', 'http://localhost:8080', '/v1/health')
        .href,
    ).toBe('http://localhost:8080/v1/health');
    expect(() =>
      validateProxyTargetUrl(
        'local',
        'https://api.example.com',
        '/v1/sessions',
      ),
    ).toThrow(/回环地址/);

    // manual 允许远程 https 和回环 http，拒绝明文非环回 http
    expect(
      validateProxyTargetUrl(
        'manual',
        'https://api.example.com',
        '/v1/sessions',
      ).href,
    ).toBe('https://api.example.com/v1/sessions');
    expect(
      validateProxyTargetUrl('manual', 'http://127.0.0.1:8080', '/v1/sessions')
        .href,
    ).toBe('http://127.0.0.1:8080/v1/sessions');
    expect(() =>
      validateProxyTargetUrl(
        'manual',
        'http://api.example.com',
        '/v1/sessions',
      ),
    ).toThrow(/HTTPS/);

    // 拒绝内嵌凭证、非 /v1 路径、路径穿越与控制字符
    expect(() =>
      validateProxyTargetUrl(
        'local',
        'http://user:pass@127.0.0.1:8080',
        '/v1/a',
      ),
    ).toThrow(/用户名或密码/);
    expect(() =>
      validateProxyTargetUrl('local', 'http://127.0.0.1:8080', '/api/sessions'),
    ).toThrow(/\/v1/);
    expect(() =>
      validateProxyTargetUrl(
        'local',
        'http://127.0.0.1:8080',
        '/v1/../etc/passwd',
      ),
    ).toThrow(/相对跳转/);
    expect(() =>
      validateProxyTargetUrl(
        'local',
        'http://127.0.0.1:8080',
        '/v1/%2e%2e/secret',
      ),
    ).toThrow(/相对跳转/);
    expect(() =>
      validateProxyTargetUrl('local', 'http://127.0.0.1:8080', '/v1/test\r\n'),
    ).toThrow(/非法字符/);
  });

  it('validates HTTP methods and strips Authorization/Host/Cookie/Proxy-Authorization headers before injecting Bearer', () => {
    expect(parseProxyMethod('post')).toBe('POST');
    expect(() => parseProxyMethod('CONNECT')).toThrow(/不支持的 HTTP 方法/);

    const headers = buildProxyHeaders(
      {
        Authorization: 'Bearer attacker-token',
        host: 'evil.test',
        Cookie: 'sid=1',
        'Proxy-Authorization': 'Basic xxx',
        'X-Custom': 'ok-value',
        'Content-Type': 'application/json',
      },
      'real-main-token',
    );
    expect(headers.get('authorization')).toBe('Bearer real-main-token');
    expect(headers.get('host')).toBeNull();
    expect(headers.get('cookie')).toBeNull();
    expect(headers.get('proxy-authorization')).toBeNull();
    expect(headers.get('x-custom')).toBe('ok-value');
    expect(headers.get('content-type')).toBe('application/json');
  });

  it('proxies real loopback HTTP requests and abortable SSE streams with main-process Bearer injection', async () => {
    const tempHome = mkdtempSync(path.join(tmpdir(), 'ello-proxy-home-'));
    tempDirs.push(tempHome);
    mkdirSync(path.join(tempHome, 'run'), { recursive: true });
    writeFileSync(
      path.join(tempHome, 'run', 'api.token'),
      'local-injected-secret',
      'utf8',
    );

    const tokenStore = new DesktopTokenStore({
      elloHome: tempHome,
      userDataDir: tempHome,
    });
    const proxy = new DesktopApiProxy({ tokenStore });

    let lastAuthHeader: string | undefined;
    let sseStreamClosed = false;

    const server = createServer((req, res) => {
      lastAuthHeader = req.headers.authorization;
      if (req.url === '/v1/echo') {
        res.writeHead(200, { 'content-type': 'application/json' });
        res.end(JSON.stringify({ ok: true, auth: lastAuthHeader }));
        return;
      }
      if (req.url === '/v1/stream') {
        res.writeHead(200, {
          'content-type': 'text/event-stream',
          'cache-control': 'no-cache',
        });
        res.write('event: ping\ndata: {"n":1}\n\n');
        req.on('close', () => {
          sseStreamClosed = true;
        });
        return;
      }
      res.writeHead(404);
      res.end('not found');
    });
    servers.push(server);

    await new Promise<void>((resolve) => {
      server.listen(0, '127.0.0.1', () => {
        resolve();
      });
    });
    const address = server.address();
    if (!address || typeof address === 'string') {
      throw new Error('Expected TCP address');
    }
    const baseUrl = `http://127.0.0.1:${address.port}`;

    expect(proxy.hasToken('local')).toBe(true);
    expect(proxy.hasToken('manual')).toBe(false);

    const httpResp = await proxy.proxyHttp({
      source: 'local',
      baseUrl,
      path: '/v1/echo',
      method: 'GET',
      headers: { Authorization: 'Bearer spoofed' },
    });
    expect(httpResp.status).toBe(200);
    expect(lastAuthHeader).toBe('Bearer local-injected-secret');
    expect(httpResp.bodyBytes).toBeInstanceOf(Uint8Array);
    expect(httpResp.bodyBase64).toBeUndefined();
    const decodedBody = new TextDecoder('utf-8').decode(httpResp.bodyBytes);
    expect(JSON.parse(decodedBody)).toEqual({
      ok: true,
      auth: 'Bearer local-injected-secret',
    });

    const events: ProxySseEventPayload[] = [];
    const sseStart = await proxy.proxySseStart(
      {
        source: 'local',
        baseUrl,
        path: '/v1/stream',
        headers: {},
      },
      (payload) => {
        events.push(payload);
      },
    );
    expect(sseStart.status).toBe(200);
    expect(sseStart.bodyBytes).toBeNull();
    expect(sseStart.bodyBase64).toBeUndefined();

    // 等待首个 SSE 分片抵达
    await vi.waitFor(() => {
      expect(events.some((e) => e.type === 'data')).toBe(true);
    });

    const dataEvents = events.filter(
      (e): e is Extract<ProxySseEventPayload, { type: 'data' }> =>
        e.type === 'data',
    );
    for (const evt of dataEvents) {
      expect(evt.chunkBytes).toBeInstanceOf(Uint8Array);
      expect(evt.chunkBase64).toBeUndefined();
    }
    const receivedText = dataEvents
      .map((e) => new TextDecoder('utf-8').decode(e.chunkBytes))
      .join('');
    expect(receivedText).toContain('{"n":1}');

    // 非 2xx SSE 响应也直接返回 Uint8Array 错误载荷
    const notFoundSse = await proxy.proxySseStart(
      {
        source: 'local',
        baseUrl,
        path: '/v1/missing-stream',
        headers: {},
      },
      () => undefined,
    );
    expect(notFoundSse.status).toBe(404);
    expect(notFoundSse.bodyBytes).toBeInstanceOf(Uint8Array);
    expect(
      new TextDecoder('utf-8').decode(notFoundSse.bodyBytes ?? undefined),
    ).toBe('not found');

    proxy.proxySseStop(sseStart.streamId);

    // 等待服务端观察到流中断
    await vi.waitFor(() => {
      expect(sseStreamClosed).toBe(true);
    });
    proxy.dispose();
  });

  it('allows Tailscale/private LAN HTTP, isolates per-profile tokens, and restricts anonymous proxy to POST /v1/pairing/exchange', async () => {
    // Tailscale CGNAT / IPv6 / RFC1918 LAN HTTP 放行，公网明文 HTTP 仍拒绝
    expect(
      validateProxyTargetUrl('paired', 'http://100.64.12.8:8765', '/v1/devices')
        .href,
    ).toBe('http://100.64.12.8:8765/v1/devices');
    expect(
      validateProxyTargetUrl(
        'paired',
        'http://[fd7a:115c:a1e0::12]:8765',
        '/v1/hosts',
      ).href,
    ).toBe('http://[fd7a:115c:a1e0::12]:8765/v1/hosts');
    expect(
      validateProxyTargetUrl('manual', 'http://192.168.1.50:8765', '/v1/health')
        .href,
    ).toBe('http://192.168.1.50:8765/v1/health');
    expect(() =>
      validateProxyTargetUrl('paired', 'http://8.8.8.8:8765', '/v1/devices'),
    ).toThrow(/HTTPS/);
    expect(() =>
      validateProxyTargetUrl(
        'paired',
        'http://100.64.1.1.evil.example',
        '/v1/devices',
      ),
    ).toThrow(/HTTPS/);

    const userDataDir = mkdtempSync(path.join(tmpdir(), 'ello-proxy-multi-'));
    tempDirs.push(userDataDir);
    const tokenStore = new DesktopTokenStore({
      userDataDir,
      safeStorage: {
        isEncryptionAvailable: () => true,
        encryptString: (plain) => Buffer.from(`enc:${plain}`, 'utf8'),
        decryptString: (buf) => buf.toString('utf8').slice('enc:'.length),
      },
    });
    tokenStore.saveRemoteToken('tok-alpha', 'host_alpha');
    tokenStore.saveRemoteToken('tok-beta', 'host_beta');

    const observedAuths: (string | null)[] = [];
    const proxy = new DesktopApiProxy({
      tokenStore,
      fetchImpl: (_input, init) => {
        const headers = new Headers(init?.headers);
        observedAuths.push(headers.get('authorization'));
        return Promise.resolve(
          new Response(JSON.stringify({ ok: true }), {
            status: 200,
            headers: { 'content-type': 'application/json' },
          }),
        );
      },
    });

    expect(proxy.hasToken('paired', 'host_alpha')).toBe(true);
    expect(proxy.hasToken('paired', 'host_missing')).toBe(false);

    await proxy.proxyHttp({
      source: 'paired',
      baseUrl: 'http://100.64.12.8:8765',
      profileId: 'host_alpha',
      method: 'GET',
      path: '/v1/devices',
    });
    await proxy.proxyHttp({
      source: 'paired',
      baseUrl: 'http://100.64.12.9:8765',
      profileId: 'host_beta',
      method: 'GET',
      path: '/v1/devices',
    });
    // 匿名代理仅放行 POST /v1/pairing/exchange，且不注入 Authorization 头
    await proxy.proxyHttp({
      source: 'paired',
      baseUrl: 'http://100.64.12.8:8765',
      method: 'POST',
      path: '/v1/pairing/exchange',
      anonymous: true,
      headers: { Authorization: 'Bearer spoofed' },
      body: JSON.stringify({ code: 'abc' }),
    });
    expect(observedAuths).toEqual([
      'Bearer tok-alpha',
      'Bearer tok-beta',
      null,
    ]);

    await expect(
      proxy.proxyHttp({
        source: 'paired',
        baseUrl: 'http://100.64.12.8:8765',
        method: 'GET',
        path: '/v1/devices',
        anonymous: true,
      }),
    ).rejects.toThrow(/pairing\/exchange/);
  });

  it('blocks baseUrl query/hash/path traversal bypasses and enforces normalized finalUrl.pathname on anonymous and authenticated proxy calls', async () => {
    const userDataDir = mkdtempSync(path.join(tmpdir(), 'ello-proxy-sec-'));
    tempDirs.push(userDataDir);
    const tokenStore = new DesktopTokenStore({
      userDataDir,
      safeStorage: {
        isEncryptionAvailable: () => true,
        encryptString: (plain) => Buffer.from(`enc:${plain}`, 'utf8'),
        decryptString: (buf) => buf.toString('utf8').slice('enc:'.length),
      },
    });
    tokenStore.saveRemoteToken('tok-secret', 'host_sec');

    let fetchCalls = 0;
    const proxy = new DesktopApiProxy({
      tokenStore,
      fetchImpl: () => {
        fetchCalls += 1;
        return Promise.resolve(
          new Response(JSON.stringify({ ok: true }), { status: 200 }),
        );
      },
    });

    // 1. 匿名白名单绕过向量：baseUrl 携带 `#` 或 `?` 试图劫持真实路径，全部拒绝
    await expect(
      proxy.proxyHttp({
        source: 'paired',
        baseUrl: 'http://100.64.12.8:8765/v1/devices#',
        method: 'POST',
        path: '/v1/pairing/exchange',
        anonymous: true,
      }),
    ).rejects.toThrow();

    await expect(
      proxy.proxyHttp({
        source: 'paired',
        baseUrl: 'http://100.64.12.8:8765/admin/reset?x=1',
        method: 'POST',
        path: '/v1/pairing/exchange',
        anonymous: true,
      }),
    ).rejects.toThrow();

    // 2. reqPath 相对段穿越 / 片段 / 查询参数绕过匿名白名单，全部拒绝
    await expect(
      proxy.proxyHttp({
        source: 'paired',
        baseUrl: 'http://100.64.12.8:8765',
        method: 'POST',
        path: '/v1/pairing/exchange/../devices',
        anonymous: true,
      }),
    ).rejects.toThrow();

    await expect(
      proxy.proxyHttp({
        source: 'paired',
        baseUrl: 'http://100.64.12.8:8765',
        method: 'POST',
        path: '/v1/pairing/exchange?foo=1',
        anonymous: true,
      }),
    ).rejects.toThrow(/pairing\/exchange/);

    await expect(
      proxy.proxyHttp({
        source: 'paired',
        baseUrl: 'http://100.64.12.8:8765',
        method: 'POST',
        path: '/v1/pairing/exchange?',
        anonymous: true,
      }),
    ).rejects.toThrow(/pairing\/exchange/);

    await expect(
      proxy.proxyHttp({
        source: 'paired',
        baseUrl: 'http://100.64.12.8:8765',
        method: 'POST',
        path: '/v1/pairing/exchange#frag',
        anonymous: true,
      }),
    ).rejects.toThrow(/非法字符/);

    // 3. 非匿名请求经由 baseUrl `#` / `?` / `..` / `/v1/*` 前缀或 reqPath `#` 逃逸 `/v1/*`，全部拒绝
    for (const badBase of [
      'http://100.64.12.8:8765/non-v1/secret#',
      'http://100.64.12.8:8765/non-v1/secret?a=1',
      'http://100.64.12.8:8765/non-v1/secret?',
      'http://100.64.12.8:8765/v1/devices',
      'http://100.64.12.8:8765/proxy/../admin',
      'http://100.64.12.8:8765/proxy/%2e%2e/admin',
      'http://100.64.12.8:8765\\admin',
    ]) {
      expect(() =>
        validateProxyTargetUrl('paired', badBase, '/v1/health'),
      ).toThrow();
      await expect(
        proxy.proxyHttp({
          source: 'paired',
          baseUrl: badBase,
          profileId: 'host_sec',
          method: 'GET',
          path: '/v1/health',
        }),
      ).rejects.toThrow();
    }

    expect(() =>
      validateProxyTargetUrl(
        'local',
        'http://127.0.0.1:8765/sub',
        '/v1/health',
      ),
    ).toThrow(/子路径/);
    expect(() =>
      validateProxyTargetUrl(
        'paired',
        'http://100.64.12.8:8765',
        '/v1/health#frag',
      ),
    ).toThrow(/非法字符/);
    expect(() =>
      validateProxyTargetUrl(
        'paired',
        'http://100.64.12.8:8765',
        '/v1/pairing/exchange/../devices',
      ),
    ).toThrow(/相对跳转/);

    // 所有拒绝场景均不应触发任何底层网络请求
    expect(fetchCalls).toBe(0);

    // 4. 合法 HTTPS 反向代理子路径仍正常工作且严格限定 `${basePath}/v1/*`
    expect(
      validateProxyTargetUrl(
        'manual',
        'https://ello.example.com/proxy/ello/v1/',
        '/v1/health',
      ).href,
    ).toBe('https://ello.example.com/proxy/ello/v1/health');
  });
});
