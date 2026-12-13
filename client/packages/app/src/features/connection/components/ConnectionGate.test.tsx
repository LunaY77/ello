import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { LocalAddressError, loadToken } from '../model/credentials';

import { ConnectionGate } from './ConnectionGate';
import { ConnectionProvider } from './ConnectionProvider';

import type { ElloDesktopBridge, ProxyHttpRequest } from '@/lib/desktop';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
  TEST_BASE_URL,
  type TestShell,
} from '@/testing/RenderWithProviders';

const Main = () => <p>主界面</p>;

const REMOTE = 'https://remote.example';

/** 记下 App 发出的每个请求的地址与 Authorization。 */
function recordRequests(shell: TestShell) {
  const sent: { url: string; authorization: string | null }[] = [];
  const inner = shell.shellOptions.fetch;
  if (!inner) throw new Error('missing fetch in shellOptions');
  shell.shellOptions.fetch = (input, init) => {
    const url =
      typeof input === 'string'
        ? input
        : input instanceof URL
          ? input.href
          : input.url;
    sent.push({
      url,
      authorization: new Headers(init?.headers).get('Authorization'),
    });
    return inner(input, init);
  };
  return sent;
}

describe('ConnectionGate', () => {
  it('connects to the local shell from the connect screen', async () => {
    const user = userEvent.setup();
    renderWithProviders(<Main />, { gate: true, connection: null });
    await user.click(
      await screen.findByRole('button', {
        name: /使用这台(?: Mac |电脑)上的 Ello/,
      }),
    );
    expect(await screen.findByText('主界面')).toBeInTheDocument();
    expect(getPrefsState().connection).toEqual({
      source: 'local',
      baseUrl: TEST_BASE_URL,
    });
  });

  it('falls back to manual entry when the local token cannot be read', async () => {
    const user = userEvent.setup();
    const shell = createTestShell();
    shell.credentials.load = (connection) => {
      if (connection.source === 'local')
        return Promise.reject(new Error('读不到本机 token'));
      return Promise.resolve(
        shell.credentials.tokens.get(connection.baseUrl) ?? null,
      );
    };
    renderWithProviders(<Main />, { gate: true, connection: null, shell });
    await user.click(
      await screen.findByRole('button', {
        name: /使用这台(?: Mac |电脑)上的 Ello/,
      }),
    );
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '读不到本机 token',
    );
    // 远端只能是 https：明文 http 会被 CSP 拦下。
    const address = screen.getByLabelText('地址');
    await user.clear(address);
    await user.type(address, 'http://example.com');
    expect(address).toHaveAttribute('aria-invalid', 'true');
    await user.clear(address);
    await user.type(address, TEST_BASE_URL);
    expect(address).toHaveAttribute('aria-invalid', 'false');
    const token = screen.getByLabelText('Token');
    await user.type(token, 'wrong');
    await user.click(screen.getByRole('button', { name: '连接' }));
    // Token 无效：留在连接页。
    expect(await screen.findByRole('alert')).toHaveTextContent(/Token/);
    expect(screen.queryByText('主界面')).toBeNull();
    await user.clear(token);
    await user.type(token, shell.backend.token);
    await user.click(screen.getByRole('button', { name: '连接' }));
    expect(await screen.findByText('主界面')).toBeInTheDocument();
    expect(shell.credentials.tokens.get(TEST_BASE_URL)).toBe(
      shell.backend.token,
    );
    // 地址进偏好，token 不进。
    expect(JSON.stringify(localStorage)).not.toContain(shell.backend.token);
  });

  it('never sends the local token to the address in the form', async () => {
    const user = userEvent.setup();
    const shell = createTestShell();
    const sent = recordRequests(shell);
    renderWithProviders(<Main />, { gate: true, connection: null, shell });
    await user.click(
      await screen.findByRole('button', { name: '连接远端的 Ello…' }),
    );
    const address = screen.getByLabelText('地址');
    await user.clear(address);
    await user.type(address, REMOTE);
    await user.click(
      screen.getByRole('button', { name: /使用这台(?: Mac |电脑)上的 Ello/ }),
    );
    expect(await screen.findByText('主界面')).toBeInTheDocument();
    // 本机途径固定连回环地址：远端一个请求都没收到。
    expect(sent.length).toBeGreaterThan(0);
    expect(sent.some((request) => request.url.startsWith(REMOTE))).toBe(false);
    expect(
      sent.every((request) => request.url.startsWith(`${TEST_BASE_URL}/`)),
    ).toBe(true);
    expect(getPrefsState().connection).toEqual({
      source: 'local',
      baseUrl: TEST_BASE_URL,
    });
  });

  it('refuses a saved local connection whose address is not loopback', async () => {
    const shell = createTestShell();
    const sent = recordRequests(shell);
    renderWithProviders(<Main />, {
      gate: true,
      shell,
      connection: { source: 'local', baseUrl: REMOTE },
    });
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '本机连接的地址必须是',
    );
    expect(
      screen.getByRole('heading', { name: '连接 Ello' }),
    ).toBeInTheDocument();
    expect(sent).toEqual([]);
    // 重新读取本机 token 的路径同样拒绝。
    await expect(
      loadToken(shell.credentials, { source: 'local', baseUrl: REMOTE }),
    ).rejects.toThrow(LocalAddressError);
  });

  it('shows an explicit screen when the token is rejected', async () => {
    const shell = createTestShell();
    // 服务换了 Token，App 读到的还是旧的。
    shell.credentials.load = () => Promise.resolve('old-token');
    renderWithProviders(<Main />, { gate: true, shell });
    expect(
      await screen.findByRole('heading', { name: 'Token 被拒绝' }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: '重新读取本机 Token' }),
    ).toBeInTheDocument();
  });

  it('shows an explicit screen when the shell cannot be reached', async () => {
    const backend = new FakeBackend();
    backend.mode = 'down';
    const shell = createTestShell(backend);
    const user = userEvent.setup();
    renderWithProviders(<Main />, { gate: true, shell });
    expect(
      await screen.findByRole('heading', { name: '无法连接服务' }),
    ).toBeInTheDocument();
    backend.mode = 'up';
    await user.click(screen.getByRole('button', { name: '立即重试' }));
    expect(await screen.findByText('主界面')).toBeInTheDocument();
  });

  it('shows an explicit screen when the shell answers 503', async () => {
    const backend = new FakeBackend();
    backend.mode = 'unavailable';
    renderWithProviders(<Main />, {
      gate: true,
      shell: createTestShell(backend),
    });
    expect(
      await screen.findByRole('heading', { name: '服务暂时不可用' }),
    ).toBeInTheDocument();
  });

  it('keeps the main view after it has been live and the shell goes away', async () => {
    const backend = new FakeBackend();
    backend.addSession();
    const shell = createTestShell(backend);
    renderWithProviders(<Main />, { gate: true, shell });
    await screen.findByText('主界面');
    backend.mode = 'down';
    expect(screen.getByText('主界面')).toBeInTheDocument();
  });

  afterEach(() => {
    delete window.elloDesktop;
    getPrefsActions().setLocale('zh-CN');
  });

  it('auto-discovers non-8765 local port in Electron, routes probe/API through DesktopApiProxy, sanitizes IPC errors, and supports English UI', async () => {
    const user = userEvent.setup();
    const proxyRequests: ProxyHttpRequest[] = [];
    const bridge: Partial<ElloDesktopBridge> = {
      isElectron: true,
      platform: 'darwin',
      setZoomFactor: vi.fn((factor: number) => factor),
      getLocalApiPort: vi.fn(() => Promise.resolve(19876)),
      saveRemoteToken: vi.fn(() =>
        Promise.reject(
          new Error(
            "Error invoking remote method 'ello:desktop:token:remote-save': Error: safeStorage encryption unavailable",
          ),
        ),
      ),
      clearRemoteToken: vi.fn(() => Promise.resolve({ ok: true as const })),
      proxyHasToken: vi.fn(() => Promise.resolve(true)),
      proxyHttp: vi.fn<ElloDesktopBridge['proxyHttp']>((req) => {
        proxyRequests.push(req);
        return Promise.resolve({
          status: 200,
          headers: [['content-type', 'application/json']],
          bodyBase64: btoa(JSON.stringify({ status: 'ok', version: '0.1.0' })),
        });
      }),
      proxySseStart: vi.fn<ElloDesktopBridge['proxySseStart']>(() =>
        Promise.resolve({
          streamId: 'stream-1',
          status: 200,
          headers: [['content-type', 'text/event-stream']],
          bodyBase64: null,
        }),
      ),
      proxySseStop: vi.fn(() => Promise.resolve({ ok: true as const })),
      onProxySseEvent: vi.fn(() => () => undefined),
    };
    window.elloDesktop = bridge as ElloDesktopBridge;
    getPrefsActions().saveConnection(null);
    getPrefsActions().setLocale('en');

    render(
      <ConnectionProvider>
        <ConnectionGate>
          <Main />
        </ConnectionGate>
      </ConnectionProvider>,
    );

    expect(
      await screen.findByRole('heading', { name: 'Connect to Ello' }),
    ).toBeInTheDocument();

    // 自动发现 $ELLO_HOME/config.toml 中非 8765 端口并展示在「连接本机」卡片
    await waitFor(() => {
      expect(
        screen.getByRole('button', { name: /Use Ello on this Mac/ }),
      ).toHaveTextContent('http://127.0.0.1:19876');
    });

    // 切到手动连接：probe 必须走主进程 proxyHttp，且 safeStorage IPC 异常被清洗为友好文案
    await user.click(
      screen.getByRole('button', { name: 'Connect to a remote Ello…' }),
    );
    await user.type(screen.getByLabelText('Token'), 'manual-secret-token');
    await user.click(screen.getByRole('button', { name: 'Connect' }));

    const alert = await screen.findByRole('alert');
    expect(alert.textContent).not.toContain('Error invoking remote method');
    expect(alert.textContent).not.toContain('ello:desktop:token:remote-save');
    expect(alert.textContent).toMatch(/keychain/i);
    expect(proxyRequests.some((r) => r.path === '/v1/health')).toBe(true);
    expect(proxyRequests[0]?.baseUrl).toBe('http://127.0.0.1:19876');
  });

  it('never pulls plaintext tokens into renderer memory in Electron mode (local & manual connect use DesktopApiProxy only)', async () => {
    const user = userEvent.setup();
    const proxyRequests: ProxyHttpRequest[] = [];
    const savedTokens: string[] = [];
    const backend = new FakeBackend();

    const bridge: Partial<ElloDesktopBridge> = {
      isElectron: true,
      platform: 'darwin',
      setZoomFactor: vi.fn((factor: number) => factor),
      getLocalApiPort: vi.fn(() => Promise.resolve(19876)),
      saveRemoteToken: vi.fn((token: string) => {
        savedTokens.push(token);
        return Promise.resolve({ ok: true as const });
      }),
      clearRemoteToken: vi.fn(() => Promise.resolve({ ok: true as const })),
      proxyHasToken: vi.fn((source) =>
        Promise.resolve(source === 'local' || savedTokens.length > 0),
      ),
      proxyHttp: vi.fn<ElloDesktopBridge['proxyHttp']>(async (req) => {
        proxyRequests.push(req);
        const token =
          req.source === 'local'
            ? backend.token
            : (req.ephemeralToken ?? savedTokens.at(-1) ?? '');
        const headers = new Headers(req.headers);
        headers.set('Authorization', `Bearer ${token}`);
        const res = await backend.fetch(`http://127.0.0.1:19876${req.path}`, {
          method: req.method,
          headers,
          body: req.body,
        });
        const text = await res.text();
        const outHeaders: [string, string][] = [];
        res.headers.forEach((value, key) => {
          outHeaders.push([key, value]);
        });
        return {
          status: res.status,
          headers: outHeaders,
          bodyBase64: btoa(text),
        };
      }),
      proxySseStart: vi.fn<ElloDesktopBridge['proxySseStart']>(() =>
        Promise.resolve({
          streamId: 'stream-1',
          status: 200,
          headers: [['content-type', 'text/event-stream']],
          bodyBase64: null,
        }),
      ),
      proxySseStop: vi.fn(() => Promise.resolve({ ok: true as const })),
      onProxySseEvent: vi.fn(() => () => undefined),
    };
    window.elloDesktop = bridge as ElloDesktopBridge;
    getPrefsActions().saveConnection(null);

    expect('readLocalToken' in window.elloDesktop).toBe(false);
    expect('loadRemoteToken' in window.elloDesktop).toBe(false);

    render(
      <ConnectionProvider>
        <ConnectionGate>
          <Main />
        </ConnectionGate>
      </ConnectionProvider>,
    );

    await user.click(
      await screen.findByRole('button', { name: /使用这台 Mac 上的 Ello/ }),
    );
    expect(await screen.findByText('主界面')).toBeInTheDocument();

    // 所有本机代理请求都不携带 ephemeralToken 或 Authorization 头，主进程全权注入
    expect(proxyRequests.length).toBeGreaterThan(0);
    for (const req of proxyRequests) {
      expect(req.source).toBe('local');
      expect(req.ephemeralToken).toBeUndefined();
      expect(req.headers?.authorization).toBeUndefined();
      expect(req.headers?.Authorization).toBeUndefined();
    }
    expect(JSON.stringify(localStorage)).not.toContain(backend.token);
    expect(JSON.stringify(sessionStorage)).not.toContain(backend.token);
  });

  it('uses platform-aware local connect title on Windows and Linux (zh and en)', async () => {
    const createMinimalBridge = (
      platform: 'win32' | 'linux' | 'darwin',
    ): ElloDesktopBridge =>
      ({
        isElectron: true,
        platform,
        setZoomFactor: vi.fn((factor: number) => factor),
        getLocalApiPort: vi.fn(() => Promise.resolve(8765)),
        saveRemoteToken: vi.fn(() => Promise.resolve({ ok: true as const })),
        clearRemoteToken: vi.fn(() => Promise.resolve({ ok: true as const })),
        proxyHasToken: vi.fn(() => Promise.resolve(true)),
        proxyHttp: vi.fn(),
        proxySseStart: vi.fn(),
        proxySseStop: vi.fn(() => Promise.resolve({ ok: true as const })),
        onProxySseEvent: vi.fn(() => () => undefined),
      }) as unknown as ElloDesktopBridge;

    window.elloDesktop = createMinimalBridge('win32');
    getPrefsActions().saveConnection(null);
    getPrefsActions().setLocale('zh-CN');

    const { unmount } = render(
      <ConnectionProvider>
        <ConnectionGate>
          <Main />
        </ConnectionGate>
      </ConnectionProvider>,
    );
    expect(
      await screen.findByRole('button', { name: /使用这台电脑上的 Ello/ }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: /使用这台 Mac 上的 Ello/ }),
    ).toBeNull();
    unmount();

    window.elloDesktop = createMinimalBridge('linux');
    getPrefsActions().setLocale('en');
    const linuxRender = render(
      <ConnectionProvider>
        <ConnectionGate>
          <Main />
        </ConnectionGate>
      </ConnectionProvider>,
    );
    expect(
      await screen.findByRole('button', { name: /Use Ello on this computer/ }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: /Use Ello on this Mac/ }),
    ).toBeNull();
    linuxRender.unmount();
  });
});
