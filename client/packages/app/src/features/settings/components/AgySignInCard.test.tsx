import { act, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { AgySignInCard } from './AgySignInCard';

import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('AgySignInCard (RFC-1C §2.3)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  it('starts Google login flow, exposes open/copy OAuth actions, verifies pasted code, and notifies signedIn once', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.agyAuthStatus = {
      authenticated: false,
      auth_mode: 'unknown',
      flow: null,
    };
    const onSignedIn = vi.fn();
    const onOpenBrowser = vi.fn();
    const onCopyUrl = vi.fn();

    const { container } = renderWithProviders(
      <AgySignInCard
        onSignedIn={onSignedIn}
        onOpenBrowser={onOpenBrowser}
        onCopyUrl={onCopyUrl}
      />,
      { gate: true, shell: createTestShell(backend) },
    );

    await user.click(await screen.findByTestId('agy-signin-start-btn'));

    // Waiting state with OAuth URL controls and paste form
    const openBtn = await screen.findByTestId('agy-signin-open-browser');
    await user.click(openBtn);
    expect(onOpenBrowser).toHaveBeenCalledWith(
      expect.stringContaining('https://accounts.google.com/o/oauth2/v2/auth'),
    );

    await user.click(screen.getByTestId('agy-signin-copy-url'));
    expect(onCopyUrl).toHaveBeenCalledWith(
      expect.stringContaining('https://accounts.google.com/o/oauth2/v2/auth'),
    );

    // Paste valid authorization code and submit
    await user.type(
      screen.getByTestId('agy-signin-code-input'),
      '4/0AeanS0_valid_code',
    );
    await user.click(screen.getByTestId('agy-signin-submit-code'));

    expect(await screen.findByText(/Google 账号授权成功/)).toBeInTheDocument();
    expect(onSignedIn).toHaveBeenCalledTimes(1);

    const a11y = await axe.run(container, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(a11y.violations).toEqual([]);
  });

  it('surfaces readable error diagnostics for SUBSCRIPTION_REQUIRED and invalid_grant', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<AgySignInCard autoStart />, {
      shell: createTestShell(backend),
    });

    const input = await screen.findByTestId('agy-signin-code-input');
    await user.type(input, 'SUBSCRIPTION_REQUIRED');
    await user.click(screen.getByTestId('agy-signin-submit-code'));

    expect(await screen.findByTestId('agy-signin-error')).toHaveTextContent(
      '当前 Google 账号没有有效的 Antigravity 订阅',
    );

    // Retry and hit invalid_grant
    await user.click(screen.getByTestId('agy-signin-retry'));
    const retryInput = await screen.findByTestId('agy-signin-code-input');
    await user.type(retryInput, 'invalid_grant');
    await user.click(screen.getByTestId('agy-signin-submit-code'));

    expect(await screen.findByTestId('agy-signin-error')).toHaveTextContent(
      '授权码无效或已过期',
    );
  });

  it('cancels an active login flow via POST /v1/harnesses/agy/auth/cancel and supports English locale', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const onCancel = vi.fn();

    act(() => {
      getPrefsActions().setLocale('en');
    });

    renderWithProviders(<AgySignInCard autoStart onCancel={onCancel} />, {
      shell: createTestShell(backend),
    });

    const card = screen.getByTestId('agy-sign-in-card');
    expect(
      await within(card).findByRole('button', { name: 'Open in browser' }),
    ).toBeInTheDocument();

    await user.click(screen.getByTestId('agy-signin-cancel'));
    expect(onCancel).toHaveBeenCalledTimes(1);
    expect(
      backend.requests.some(
        (r) =>
          r.method === 'POST' && r.path === '/v1/harnesses/agy/auth/cancel',
      ),
    ).toBe(true);
  });

  it('ignores stale cancelled remoteFlow and starts a fresh login flow when reopened (P1-1)', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();

    const first = renderWithProviders(
      <AgySignInCard intent="change_account" autoStart />,
      { gate: true, shell: createTestShell(backend) },
    );
    await screen.findByTestId('agy-signin-open-browser');
    await user.click(screen.getByTestId('agy-signin-cancel'));
    expect(backend.agyAuthStatus.flow?.phase).toBe('cancelled');
    const cancelledFlowId = backend.agyAuthStatus.flow?.flow_id;
    first.unmount();

    // Reopen card while server still retains the terminal cancelled flow
    renderWithProviders(<AgySignInCard intent="change_account" autoStart />, {
      gate: true,
      shell: createTestShell(backend),
    });

    expect(
      await screen.findByTestId('agy-signin-open-browser'),
    ).toBeInTheDocument();
    expect(backend.agyAuthStatus.flow?.phase).toBe('waiting');
    expect(backend.agyAuthStatus.flow?.flow_id).not.toBe(cancelledFlowId);
  });

  it('ignores stale signedIn remoteFlow on subsequent switch-account and never fires a bogus onSignedIn (P1-1)', async () => {
    const backend = new FakeBackend();
    backend.agyAuthStatus = {
      authenticated: true,
      auth_mode: 'personal_subscription',
      flow: {
        flow_id: 'agy_login_previous_done',
        intent: 'sign_in',
        phase: 'signedIn',
        url: null,
        opens_host_browser: true,
        expires_at: null,
        error: null,
      },
    };
    const onSignedIn = vi.fn();

    renderWithProviders(
      <AgySignInCard
        intent="change_account"
        autoStart
        onSignedIn={onSignedIn}
      />,
      { gate: true, shell: createTestShell(backend) },
    );

    expect(
      await screen.findByTestId('agy-signin-open-browser'),
    ).toBeInTheDocument();
    expect(onSignedIn).not.toHaveBeenCalled();
    expect(backend.agyAuthStatus.flow?.flow_id).not.toBe(
      'agy_login_previous_done',
    );
    expect(backend.agyAuthStatus.flow?.phase).toBe('waiting');
  });
});
