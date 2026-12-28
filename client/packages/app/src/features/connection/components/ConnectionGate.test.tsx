import { useQueryClient } from '@tanstack/react-query';
import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { useConnection } from '../model/context';
import { LocalAddressError, loadToken } from '../model/credentials';
import {
  b64urlEncodeNoPad,
  buildPairingExchangeMessage,
  computePublicKeyFingerprint,
  generatePairingChallenge,
  sha256Hex,
} from '../model/pairing';

import { ConnectionGate } from './ConnectionGate';
import { ConnectionProvider } from './ConnectionProvider';
import { HostSwitcher } from './HostSwitcher';

import type { PairingExchangeResponse } from '@/lib/api';
import type { ElloDesktopBridge, ProxyHttpRequest } from '@/lib/desktop';
import { getOverlaysState } from '@/store/overlays';
import {
  DEFAULT_BASE_URL,
  getPrefsActions,
  getPrefsState,
  resetPrefsState,
} from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
  TEST_BASE_URL,
  type TestShell,
} from '@/testing/RenderWithProviders';

const Main = () => <p>主界面</p>;

const REMOTE = 'https://remote.example';

function requestUrl(input: RequestInfo | URL): string {
  if (typeof input === 'string') return input;
  if (input instanceof URL) return input.href;
  return input.url;
}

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

describe('ConnectionGate multi-host / pairing / 401 flows', () => {
  afterEach(() => {
    delete window.elloDesktop;
    resetPrefsState();
    getPrefsActions().setLocale('zh-CN');
  });

  it('connects to the local service via one-click shortcut on ConnectScreen', async () => {
    const user = userEvent.setup();
    renderWithProviders(<Main />, { gate: true, connection: null });
    await user.click(await screen.findByTestId('connect-local-btn'));
    expect(await screen.findByText('主界面')).toBeInTheDocument();
    expect(getPrefsState().connection).toMatchObject({
      source: 'local',
      baseUrl: DEFAULT_BASE_URL,
    });
  });

  it('falls back to collapsible manual entry when local token cannot be read and never stores token in localStorage', async () => {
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
    await user.click(await screen.findByTestId('connect-local-btn'));
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '读不到本机 token',
    );
    // 公网明文 HTTP 仍被拦截；回环与 Tailscale HTTP 放行
    const address = screen.getByTestId('connect-manual-url');
    await user.clear(address);
    await user.type(address, 'http://example.com');
    expect(address).toHaveAttribute('aria-invalid', 'true');
    await user.clear(address);
    await user.type(address, TEST_BASE_URL);
    expect(address).toHaveAttribute('aria-invalid', 'false');
    const token = screen.getByTestId('connect-manual-token');
    await user.type(token, 'wrong');
    await user.click(screen.getByTestId('connect-manual-submit'));
    // Token 无效：留在连接页
    expect(
      await screen.findByTestId('connect-error-banner'),
    ).toBeInTheDocument();
    expect(screen.queryByText('主界面')).toBeNull();

    await user.clear(token);
    await user.type(token, shell.backend.token);
    await user.click(screen.getByTestId('connect-manual-submit'));
    expect(await screen.findByText('主界面')).toBeInTheDocument();
    expect(shell.credentials.tokens.get(TEST_BASE_URL)).toBe(
      shell.backend.token,
    );
    expect(JSON.stringify(localStorage)).not.toContain(shell.backend.token);
  });

  it('never sends the local token to the address typed in the manual form', async () => {
    const user = userEvent.setup();
    const shell = createTestShell();
    const sent = recordRequests(shell);
    renderWithProviders(<Main />, { gate: true, connection: null, shell });
    await user.click(await screen.findByTestId('connect-manual-toggle'));
    const address = screen.getByTestId('connect-manual-url');
    await user.clear(address);
    await user.type(address, REMOTE);
    await user.click(screen.getByTestId('connect-local-btn'));
    expect(await screen.findByText('主界面')).toBeInTheDocument();
    expect(sent.length).toBeGreaterThan(0);
    expect(sent.some((request) => request.url.startsWith(REMOTE))).toBe(false);
    expect(
      sent.every((request) => request.url.startsWith(`${DEFAULT_BASE_URL}/`)),
    ).toBe(true);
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
      screen.getByRole('heading', { name: '添加 Ello 主机' }),
    ).toBeInTheDocument();
    expect(sent).toEqual([]);
    await expect(
      loadToken(shell.credentials, { source: 'local', baseUrl: REMOTE }),
    ).rejects.toThrow(LocalAddressError);
  });

  it('shows monochrome .security-surface 401 card, stops retries, clears ONLY revoked host token, and preserves other hosts', async () => {
    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    const sleepSpy = vi.fn(shell.sleep.sleep);
    shell.shellOptions.sleep = sleepSpy;
    const clearedKeys: string[] = [];

    // 预置两台已保存主机：主机 A（将被 401 吊销）和主机 B（应保持完好）
    const tokenByProfile = new Map<string, string>([
      ['host_win_brain', 'revoked-token'],
      ['host_other_brain', 'healthy-other-token'],
    ]);
    shell.credentials.load = (conn) =>
      Promise.resolve(
        conn.profileId ? (tokenByProfile.get(conn.profileId) ?? null) : null,
      );
    shell.credentials.clear = (conn) => {
      if (conn.profileId) {
        clearedKeys.push(conn.profileId);
        tokenByProfile.delete(conn.profileId);
      }
      return Promise.resolve();
    };

    getPrefsActions().upsertHostProfile(
      {
        id: 'host_win_brain',
        name: 'Windows 主脑',
        source: 'paired',
        baseUrl: TEST_BASE_URL,
        deviceId: 'dev_01JW8M',
        deviceName: 'Mac 桌面端',
      },
      { activate: true },
    );
    getPrefsActions().upsertHostProfile({
      id: 'host_other_brain',
      name: '备机主脑',
      source: 'paired',
      baseUrl: 'http://100.64.12.9:8765',
      deviceId: 'dev_02OTHER',
      deviceName: 'Mac 桌面端',
    });

    render(
      <ConnectionProvider
        credentials={shell.credentials}
        shellOptions={shell.shellOptions}
      >
        <ConnectionGate>
          <Main />
        </ConnectionGate>
      </ConnectionProvider>,
    );

    expect(
      await screen.findByRole('heading', { name: '设备访问权限已失效' }),
    ).toBeInTheDocument();
    expect(screen.getByTestId('revoked-401-badge')).toHaveTextContent('401');
    expect(screen.getByText('Windows 主脑')).toBeInTheDocument();
    expect(screen.getByText('dev_01JW8M')).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: '重新配对' }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: '切换其他主机' }),
    ).toBeInTheDocument();

    // 仅清理失效主机 A 的 Token，主机 B 的 Token 完整保留
    await waitFor(() => {
      expect(clearedKeys).toContain('host_win_brain');
    });
    expect(tokenByProfile.has('host_win_brain')).toBe(false);
    expect(tokenByProfile.get('host_other_brain')).toBe('healthy-other-token');

    // 401 后立即停止重连循环：不登记任何退避 sleep，推进假时钟与微任务均不触发新请求
    const reqCountAt401 = backend.requests.length;
    expect(sleepSpy).not.toHaveBeenCalled();
    expect(shell.sleep.pending).toEqual([]);
    expect(shell.sleep.fire()).toBe(0);
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(backend.requests.length).toBe(reqCountAt401);
  });

  it('switches hosts via HostSwitcher with QueryClient epoch isolation and symmetrical native browser occlusion', async () => {
    const user = userEvent.setup();
    const backendA = new FakeBackend();
    const backendB = new FakeBackend();

    const tokenByProfile = new Map<string, string>([
      ['host_a', backendA.token],
      ['host_b', backendB.token],
    ]);
    const shell = createTestShell(backendA);
    shell.credentials.load = (conn) =>
      Promise.resolve(
        conn.profileId ? (tokenByProfile.get(conn.profileId) ?? null) : null,
      );
    shell.shellOptions.fetch = (input, init) => {
      const url = requestUrl(input);
      if (url.startsWith('http://100.64.12.9:8765')) {
        return backendB.fetch(input, init);
      }
      return backendA.fetch(input, init);
    };

    getPrefsActions().upsertHostProfile(
      {
        id: 'host_a',
        name: 'Windows 主脑',
        source: 'paired',
        baseUrl: 'http://100.64.12.8:8765',
      },
      { activate: true },
    );
    getPrefsActions().upsertHostProfile({
      id: 'host_b',
      name: '备机主脑',
      source: 'paired',
      baseUrl: 'http://100.64.12.9:8765',
    });

    const observedQueryClients: object[] = [];
    function ProbeWorkspace() {
      const qc = useQueryClient();
      if (observedQueryClients.at(-1) !== qc) {
        observedQueryClients.push(qc);
        qc.setQueryData(
          ['probe-host-marker'],
          getPrefsState().activeHostProfileId,
        );
      }
      const marker = qc.getQueryData<string>(['probe-host-marker']);
      return (
        <div>
          <span data-testid="active-marker">{marker}</span>
          <HostSwitcher />
        </div>
      );
    }

    render(
      <ConnectionProvider
        credentials={shell.credentials}
        shellOptions={shell.shellOptions}
      >
        <ConnectionGate>
          <ProbeWorkspace />
        </ConnectionGate>
      </ConnectionProvider>,
    );

    expect(await screen.findByTestId('active-marker')).toHaveTextContent(
      'host_a',
    );
    const beforeOcclusion = getOverlaysState().nativeBrowserOccludedCount;

    // 打开主机选择器 Popover -> pushNativeBrowserOcclusion
    await user.click(screen.getByTestId('sidebar-host-switcher-trigger'));
    expect(
      await screen.findByTestId('sidebar-host-switcher-popover'),
    ).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(
      beforeOcclusion + 1,
    );

    // 单击备机主脑 -> 立刻关闭 Popover、pop occlusion、递增 epoch 销毁旧 QueryClient
    await user.click(screen.getByTestId('host-switcher-item-host_b'));
    await waitFor(() => {
      expect(screen.getByTestId('active-marker')).toHaveTextContent('host_b');
    });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(beforeOcclusion);
    expect(observedQueryClients.length).toBeGreaterThanOrEqual(2);
    expect(observedQueryClients[0]).not.toBe(observedQueryClients.at(-1));
  });

  it('pairs via ello://pair link with Ed25519 challenge verification and rejects tampered fingerprint before saving', async () => {
    const user = userEvent.setup();
    const keyPair = await crypto.subtle.generateKey({ name: 'Ed25519' }, true, [
      'sign',
      'verify',
    ]);
    const rawPub = new Uint8Array(
      await crypto.subtle.exportKey('raw', keyPair.publicKey),
    );
    const pubB64 = b64urlEncodeNoPad(rawPub);
    const fp = await computePublicKeyFingerprint(rawPub);
    const code = generatePairingChallenge();
    const endpoint = 'http://100.64.12.8:8765';
    const encodedEndpoint = b64urlEncodeNoPad(
      new TextEncoder().encode(endpoint),
    );
    const exp = Math.floor(Date.now() / 1000) + 300;
    const validUri = `ello://pair?v=1&e=${encodedEndpoint}&c=${code}&fp=${fp}&r=u&x=${exp}`;
    const tamperedFp = fp === 'AAAAAAAAAAA' ? 'BBBBBBBBBBB' : 'AAAAAAAAAAA';
    const tamperedUri = `ello://pair?v=1&e=${encodedEndpoint}&c=${code}&fp=${tamperedFp}&r=u&x=${exp}`;

    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    shell.credentials = { ...shell.credentials, localAvailable: false };
    const baseFetch = shell.shellOptions.fetch;
    if (!baseFetch) throw new Error('missing baseFetch');
    shell.shellOptions.fetch = async (input, init) => {
      const url = requestUrl(input);
      if (url.endsWith('/v1/pairing/exchange')) {
        const rawBody = typeof init?.body === 'string' ? init.body : '{}';
        const body = JSON.parse(rawBody) as {
          code: string;
          challenge: string;
        };
        const msg = buildPairingExchangeMessage({
          challenge: body.challenge,
          serverId: 'srv_win',
          deviceId: 'dev_01PAIRED',
          codeSha256Hex: await sha256Hex(body.code),
        });
        const sig = new Uint8Array(
          await crypto.subtle.sign('Ed25519', keyPair.privateKey, msg),
        );
        const resp: PairingExchangeResponse = {
          device_id: 'dev_01PAIRED',
          device_token: backend.token,
          role: 'ui_client',
          scopes: ['api:read', 'api:write'],
          server_id: 'srv_win',
          server_name: 'Windows 主脑',
          server_public_key: pubB64,
          server_fingerprint: fp,
          challenge_signature: b64urlEncodeNoPad(sig),
        };
        return new Response(JSON.stringify(resp), {
          status: 200,
          headers: { 'content-type': 'application/json' },
        });
      }
      return baseFetch(input, init);
    };

    const originalFetch = globalThis.fetch;
    globalThis.fetch = shell.shellOptions.fetch;
    try {
      renderWithProviders(<Main />, { gate: true, connection: null, shell });
      const pairInput = await screen.findByTestId('connect-pair-input');

      // 1) 篡改 fp：验签拒绝且绝不入库 SavedHostProfile
      await user.type(pairInput, tamperedUri);
      expect(screen.getByTestId('connect-pair-preview')).toHaveTextContent(
        `fp: ${tamperedFp}`,
      );
      await user.click(screen.getByTestId('connect-pair-submit'));
      expect(
        await screen.findByTestId('connect-error-banner'),
      ).toHaveTextContent('主脑身份校验未通过');
      expect(getPrefsState().hostProfiles).toHaveLength(0);

      // 2) 合法链接：无多余「客户端」角标、自动折叠手动表单，Ed25519 验签通过后入库并进入主工作台
      await user.clear(pairInput);
      await user.type(pairInput, validUri);
      expect(screen.queryByTestId('connect-pair-role-pill')).toBeNull();
      expect(screen.getByTestId('connect-manual-toggle')).toHaveAttribute(
        'aria-expanded',
        'false',
      );
      await user.click(screen.getByTestId('connect-pair-submit'));
      expect(await screen.findByText('主界面')).toBeInTheDocument();
      expect(getPrefsState().hostProfiles).toHaveLength(1);
      expect(getPrefsState().hostProfiles[0]).toMatchObject({
        name: 'Windows 主脑',
        source: 'paired',
        baseUrl: endpoint,
        serverId: 'srv_win',
        serverFingerprint: fp,
        deviceId: 'dev_01PAIRED',
      });
    } finally {
      globalThis.fetch = originalFetch;
    }
  });

  it('shows an explicit screen when the shell cannot be reached and when it answers 503', async () => {
    const backend = new FakeBackend();
    backend.mode = 'down';
    const shell = createTestShell(backend);
    const user = userEvent.setup();
    const { unmount } = renderWithProviders(<Main />, { gate: true, shell });
    expect(
      await screen.findByRole('heading', { name: '无法连接服务' }),
    ).toBeInTheDocument();
    backend.mode = 'up';
    await user.click(screen.getByRole('button', { name: '立即重试' }));
    expect(await screen.findByText('主界面')).toBeInTheDocument();
    unmount();

    const unavail = new FakeBackend();
    unavail.mode = 'unavailable';
    renderWithProviders(<Main />, {
      gate: true,
      shell: createTestShell(unavail),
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

  it('auto-discovers non-8765 local port in Electron, routes probe/API through DesktopApiProxy, sanitizes IPC errors, and never leaks plaintext token', async () => {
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
      await screen.findByRole('heading', { name: 'Add Ello Host' }),
    ).toBeInTheDocument();
    expect('readLocalToken' in window.elloDesktop).toBe(false);
    expect('loadRemoteToken' in window.elloDesktop).toBe(false);

    await waitFor(() => {
      expect(screen.getByTestId('connect-local-btn')).toHaveTextContent(
        '127.0.0.1:19876',
      );
    });

    await user.click(screen.getByTestId('connect-manual-toggle'));
    await user.type(
      screen.getByTestId('connect-manual-token'),
      'manual-secret-token',
    );
    await user.click(screen.getByTestId('connect-manual-submit'));

    const alert = await screen.findByTestId('connect-error-banner');
    expect(alert.textContent).not.toContain('Error invoking remote method');
    expect(alert.textContent).not.toContain('ello:desktop:token:remote-save');
    expect(alert.textContent).toMatch(/keychain/i);
    expect(proxyRequests.some((r) => r.path === '/v1/health')).toBe(true);
    expect(proxyRequests[0]?.baseUrl).toBe('http://127.0.0.1:19876');
  });

  it('prefers Electron getLocalApiPort() over loopback paired host when opening Add Host and never triggers 401 on the paired port', async () => {
    const user = userEvent.setup();
    const pairedBaseUrl = 'http://127.0.0.1:18805';
    const localBaseUrl = 'http://127.0.0.1:18806';
    const pairedBackend = new FakeBackend();
    const localBackend = new FakeBackend();
    const requestedUrls: { url: string; auth: string | null }[] = [];

    const bridge: Partial<ElloDesktopBridge> = {
      isElectron: true,
      platform: 'win32',
      setZoomFactor: vi.fn((factor: number) => factor),
      getLocalApiPort: vi.fn(() => Promise.resolve(18806)),
      saveRemoteToken: vi.fn(() => Promise.resolve({ ok: true as const })),
      clearRemoteToken: vi.fn(() => Promise.resolve({ ok: true as const })),
      proxyHasToken: vi.fn(() => Promise.resolve(true)),
    };
    window.elloDesktop = bridge as ElloDesktopBridge;

    const shell = createTestShell(pairedBackend);
    shell.credentials.load = (conn) => {
      if (conn.source === 'local') {
        return Promise.resolve(localBackend.token);
      }
      if (conn.profileId === 'host_paired_loopback') {
        return Promise.resolve(pairedBackend.token);
      }
      return Promise.resolve(null);
    };
    shell.shellOptions.fetch = (input, init) => {
      const url = requestUrl(input);
      requestedUrls.push({
        url,
        auth: new Headers(init?.headers).get('Authorization'),
      });
      if (url.startsWith(localBaseUrl)) {
        return localBackend.fetch(input, init);
      }
      return pairedBackend.fetch(input, init);
    };

    getPrefsActions().upsertHostProfile(
      {
        id: 'host_paired_loopback',
        name: '配对回环主脑',
        source: 'paired',
        baseUrl: pairedBaseUrl,
        deviceId: 'dev_loopback_1',
      },
      { activate: true },
    );

    render(
      <ConnectionProvider
        credentials={shell.credentials}
        shellOptions={shell.shellOptions}
      >
        <ConnectionGate>
          <div>
            <Main />
            <HostSwitcher />
          </div>
        </ConnectionGate>
      </ConnectionProvider>,
    );

    expect(await screen.findByText('主界面')).toBeInTheDocument();

    // 通过侧栏 HostSwitcher 点击「+ 添加主机」进入 ConnectScreen
    await user.click(screen.getByTestId('sidebar-host-switcher-trigger'));
    await user.click(await screen.findByTestId('host-switcher-add-btn'));

    // 「本机服务」快捷入口必须展示 Electron 探测到的 18806，而非当前回环配对主机 18805
    const localBtn = await screen.findByTestId('connect-local-btn');
    await waitFor(() => {
      expect(localBtn).toHaveTextContent('127.0.0.1:18806');
    });
    expect(localBtn).not.toHaveTextContent('127.0.0.1:18805');

    const reqCountBeforeClick = requestedUrls.length;
    await user.click(localBtn);

    expect(await screen.findByText('主界面')).toBeInTheDocument();
    expect(screen.queryByTestId('revoked-401-screen')).toBeNull();
    expect(getPrefsState().connection).toMatchObject({
      source: 'local',
      baseUrl: localBaseUrl,
    });

    const postClickRequests = requestedUrls.slice(reqCountBeforeClick);
    expect(postClickRequests.length).toBeGreaterThan(0);
    expect(
      postClickRequests.every((r) => r.url.startsWith(`${localBaseUrl}/`)),
    ).toBe(true);
    expect(
      postClickRequests.some((r) => r.url.startsWith(`${pairedBaseUrl}/`)),
    ).toBe(false);
  });

  it('connects to Electron discovered local port 18806 when adding host from a Tailscale paired host', async () => {
    const user = userEvent.setup();
    const tailscaleBaseUrl = 'http://100.64.12.8:8765';
    const localBaseUrl = 'http://127.0.0.1:18806';
    const remoteBackend = new FakeBackend();
    const localBackend = new FakeBackend();

    const bridge: Partial<ElloDesktopBridge> = {
      isElectron: true,
      platform: 'win32',
      setZoomFactor: vi.fn((factor: number) => factor),
      getLocalApiPort: vi.fn(() => Promise.resolve(18806)),
      saveRemoteToken: vi.fn(() => Promise.resolve({ ok: true as const })),
      clearRemoteToken: vi.fn(() => Promise.resolve({ ok: true as const })),
      proxyHasToken: vi.fn(() => Promise.resolve(true)),
    };
    window.elloDesktop = bridge as ElloDesktopBridge;

    const shell = createTestShell(remoteBackend);
    shell.credentials.load = (conn) => {
      if (conn.source === 'local') {
        return Promise.resolve(localBackend.token);
      }
      if (conn.profileId === 'host_tailscale') {
        return Promise.resolve(remoteBackend.token);
      }
      return Promise.resolve(null);
    };
    shell.shellOptions.fetch = (input, init) => {
      const url = requestUrl(input);
      if (url.startsWith(localBaseUrl)) {
        return localBackend.fetch(input, init);
      }
      return remoteBackend.fetch(input, init);
    };

    getPrefsActions().upsertHostProfile(
      {
        id: 'host_tailscale',
        name: 'Tailscale 主脑',
        source: 'paired',
        baseUrl: tailscaleBaseUrl,
        deviceId: 'dev_tailscale_1',
      },
      { activate: true },
    );

    render(
      <ConnectionProvider
        credentials={shell.credentials}
        shellOptions={shell.shellOptions}
      >
        <ConnectionGate>
          <div>
            <Main />
            <HostSwitcher />
          </div>
        </ConnectionGate>
      </ConnectionProvider>,
    );

    expect(await screen.findByText('主界面')).toBeInTheDocument();

    await user.click(screen.getByTestId('sidebar-host-switcher-trigger'));
    await user.click(await screen.findByTestId('host-switcher-add-btn'));

    const localBtn = await screen.findByTestId('connect-local-btn');
    await waitFor(() => {
      expect(localBtn).toHaveTextContent('127.0.0.1:18806');
    });

    await user.click(localBtn);
    expect(await screen.findByText('主界面')).toBeInTheDocument();
    expect(getPrefsState().connection).toMatchObject({
      source: 'local',
      baseUrl: localBaseUrl,
    });
  });

  it('never falls back to a loopback paired host URL for the local shortcut when Electron port discovery is unavailable, while keeping manual entry intact', async () => {
    const user = userEvent.setup();
    const pairedLoopbackUrl = 'http://127.0.0.1:18805';
    const pairedBackend = new FakeBackend();
    const defaultLocalBackend = new FakeBackend();

    const shell = createTestShell(pairedBackend);
    shell.credentials.load = (conn) => {
      if (conn.source === 'local') {
        return Promise.resolve(defaultLocalBackend.token);
      }
      if (conn.profileId === 'host_paired_loopback_non_electron') {
        return Promise.resolve(pairedBackend.token);
      }
      return Promise.resolve(
        shell.credentials.tokens.get(conn.baseUrl) ?? null,
      );
    };
    shell.shellOptions.fetch = (input, init) => {
      const url = requestUrl(input);
      if (url.startsWith(TEST_BASE_URL)) {
        return defaultLocalBackend.fetch(input, init);
      }
      return pairedBackend.fetch(input, init);
    };

    getPrefsActions().upsertHostProfile(
      {
        id: 'host_paired_loopback_non_electron',
        name: '回环配对实例',
        source: 'paired',
        baseUrl: pairedLoopbackUrl,
        deviceId: 'dev_loopback_2',
      },
      { activate: true },
    );

    render(
      <ConnectionProvider
        credentials={shell.credentials}
        shellOptions={shell.shellOptions}
      >
        <ConnectionGate>
          <div>
            <Main />
            <HostSwitcher />
          </div>
        </ConnectionGate>
      </ConnectionProvider>,
    );

    expect(await screen.findByText('主界面')).toBeInTheDocument();

    await user.click(screen.getByTestId('sidebar-host-switcher-trigger'));
    await user.click(await screen.findByTestId('host-switcher-add-btn'));

    // 非 Electron 环境下，回环配对主机绝不劫持「本机服务」，应回落到默认本地地址 127.0.0.1:18421
    const localBtn = await screen.findByTestId('connect-local-btn');
    expect(localBtn).toHaveTextContent('127.0.0.1:18421');
    expect(localBtn).not.toHaveTextContent('127.0.0.1:18805');

    // 手动填写路径仍可正常连接自定义地址
    await user.click(screen.getByTestId('connect-manual-toggle'));
    const manualUrl = screen.getByTestId('connect-manual-url');
    await user.clear(manualUrl);
    await user.type(manualUrl, pairedLoopbackUrl);
    await user.type(
      screen.getByTestId('connect-manual-token'),
      pairedBackend.token,
    );
    await user.click(screen.getByTestId('connect-manual-submit'));

    expect(await screen.findByText('主界面')).toBeInTheDocument();
    expect(getPrefsState().connection).toMatchObject({
      source: 'manual',
      baseUrl: pairedLoopbackUrl,
    });
  });

  it('prefills full ello://pair URI params in disconnected ConnectScreen and queues non-pair route deep links until connected', async () => {
    const user = userEvent.setup();
    const endpoint = 'http://100.64.12.8:8765';
    const encodedEndpoint = b64urlEncodeNoPad(
      new TextEncoder().encode(endpoint),
    );
    const code = generatePairingChallenge();
    const fp = b64urlEncodeNoPad(new Uint8Array([1, 2, 3, 4, 5, 6, 7, 8]));
    const exp = Math.floor(Date.now() / 1000) + 600;
    const coldPairUri = `ello://pair?v=1&e=${encodedEndpoint}&c=${code}&fp=${fp}&r=u&x=${exp}`;
    const routeDeepLink = 'ello://sessions/ses_queued_42';

    const deepLinkListeners = new Set<(payload: { url: string }) => void>();
    const bridge: Partial<ElloDesktopBridge> = {
      isElectron: true,
      platform: 'darwin',
      setZoomFactor: vi.fn((factor: number) => factor),
      getLocalApiPort: vi.fn(() => Promise.resolve(18421)),
      consumePendingDeepLinks: vi.fn(() =>
        Promise.resolve([coldPairUri, routeDeepLink]),
      ),
      onDeepLink: vi.fn((listener: (payload: { url: string }) => void) => {
        deepLinkListeners.add(listener);
        return () => {
          deepLinkListeners.delete(listener);
        };
      }),
    };
    window.elloDesktop = bridge as ElloDesktopBridge;

    const consumedRoutes: string[] = [];
    function RouteProbe() {
      const { pendingRouteDeepLinks, consumePendingRouteDeepLinks } =
        useConnection();
      if (pendingRouteDeepLinks?.length && consumePendingRouteDeepLinks) {
        consumedRoutes.push(...consumePendingRouteDeepLinks());
      }
      return <p>主界面</p>;
    }

    const shell = createTestShell();
    renderWithProviders(<RouteProbe />, {
      gate: true,
      connection: null,
      shell,
    });

    // 未连接首次启动态：冷启动 ello://pair?... 完整参数直接预填并渲染配对预览
    const pairInput = await screen.findByTestId('connect-pair-input');
    await waitFor(() => {
      expect(pairInput).toHaveValue(coldPairUri);
    });
    expect(screen.getByTestId('connect-pair-preview')).toHaveTextContent(
      `fp: ${fp}`,
    );
    expect(screen.getByTestId('connect-pair-preview')).toHaveTextContent(
      endpoint,
    );
    expect(consumedRoutes).toEqual([]);

    // 连接成功后，未连接期暂存的非 pair 路由型深链被主界面一次性消费
    await user.click(screen.getByTestId('connect-local-btn'));
    expect(await screen.findByText('主界面')).toBeInTheDocument();
    await waitFor(() => {
      expect(consumedRoutes).toEqual([routeDeepLink]);
    });
  });

  it('opens ConnectScreen with full pairing URI prefilled when ello://pair arrives while already connected', async () => {
    const endpoint = 'http://100.64.99.2:8765';
    const encodedEndpoint = b64urlEncodeNoPad(
      new TextEncoder().encode(endpoint),
    );
    const code = generatePairingChallenge();
    const fp = b64urlEncodeNoPad(new Uint8Array([8, 7, 6, 5, 4, 3, 2, 1]));
    const exp = Math.floor(Date.now() / 1000) + 600;
    const livePairUri = `ello://pair?v=1&e=${encodedEndpoint}&c=${code}&fp=${fp}&r=u&x=${exp}`;

    const deepLinkListeners = new Set<(payload: { url: string }) => void>();
    const bridge: Partial<ElloDesktopBridge> = {
      isElectron: true,
      platform: 'darwin',
      setZoomFactor: vi.fn((factor: number) => factor),
      getLocalApiPort: vi.fn(() => Promise.resolve(18421)),
      consumePendingDeepLinks: vi.fn(() => Promise.resolve([])),
      onDeepLink: vi.fn((listener: (payload: { url: string }) => void) => {
        deepLinkListeners.add(listener);
        return () => {
          deepLinkListeners.delete(listener);
        };
      }),
    };
    window.elloDesktop = bridge as ElloDesktopBridge;

    const shell = createTestShell();
    renderWithProviders(<Main />, { gate: true, shell });
    expect(await screen.findByText('主界面')).toBeInTheDocument();

    act(() => {
      for (const listener of deepLinkListeners) {
        listener({ url: livePairUri });
      }
    });

    const pairInput = await screen.findByTestId('connect-pair-input');
    expect(pairInput).toHaveValue(livePairUri);
    expect(screen.getByTestId('connect-pair-preview')).toHaveTextContent(
      `fp: ${fp}`,
    );
    expect(screen.getByTestId('connect-pair-preview')).toHaveTextContent(
      endpoint,
    );
  });
});
