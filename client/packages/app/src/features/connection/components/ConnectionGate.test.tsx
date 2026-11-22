import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { getPrefsState } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
  TEST_BASE_URL,
} from '@/testing/RenderWithProviders';

const Main = () => <p>主界面</p>;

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
    shell.credentials.load = async (connection) => {
      if (connection.source === 'local') throw new Error('读不到本机 token');
      return shell.credentials.tokens.get(connection.baseUrl) ?? null;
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
    const token = screen.getByLabelText('token');
    await user.type(token, 'wrong');
    await user.click(screen.getByRole('button', { name: '连接' }));
    // token 不对：留在连接页。
    expect(await screen.findByRole('alert')).toHaveTextContent(/token/);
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

  it('shows an explicit screen when the token is rejected', async () => {
    const shell = createTestShell();
    // 外壳换了 token，App 读到的还是旧的。
    shell.credentials.load = async () => 'old-token';
    renderWithProviders(<Main />, { gate: true, shell });
    expect(
      await screen.findByRole('heading', { name: 'token 被拒绝' }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: '重新读取本机 token' }),
    ).toBeInTheDocument();
  });

  it('shows an explicit screen when the shell cannot be reached', async () => {
    const backend = new FakeBackend();
    backend.mode = 'down';
    const shell = createTestShell(backend);
    const user = userEvent.setup();
    renderWithProviders(<Main />, { gate: true, shell });
    expect(
      await screen.findByRole('heading', { name: '连不上外壳' }),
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
      await screen.findByRole('heading', { name: '外壳暂时不可用' }),
    ).toBeInTheDocument();
  });

  it('keeps the main view after it has been live and the shell goes away', async () => {
    const backend = new FakeBackend();
    backend.createSession();
    const shell = createTestShell(backend);
    renderWithProviders(<Main />, { gate: true, shell });
    await screen.findByText('主界面');
    await waitFor(() => expect(backend.pollsWaiting).toBe(1));
    backend.mode = 'down';
    backend.releasePolls();
    await waitFor(() => expect(shell.sleep.pending).toContain(1000));
    expect(screen.getByText('主界面')).toBeInTheDocument();
  });
});
