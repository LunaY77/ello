import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { LocalAddressError, loadToken } from '../model/credentials';

import { getPrefsState } from '@/store/prefs';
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
      await screen.findByRole('button', { name: /使用这台 Mac 上的 Ello/ }),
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
      await screen.findByRole('button', { name: /使用这台 Mac 上的 Ello/ }),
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
      screen.getByRole('button', { name: /使用这台 Mac 上的 Ello/ }),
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
    backend.createSession();
    const shell = createTestShell(backend);
    renderWithProviders(<Main />, { gate: true, shell });
    await screen.findByText('主界面');
    await waitFor(() => {
      expect(backend.pollsWaiting).toBe(1);
    });
    backend.mode = 'down';
    backend.releasePolls();
    await waitFor(() => {
      expect(shell.sleep.pending).toContain(1000);
    });
    expect(screen.getByText('主界面')).toBeInTheDocument();
  });
});
