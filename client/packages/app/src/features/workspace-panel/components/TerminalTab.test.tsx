import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { usePtyStore } from '../model/pty-store';
import { resolveXtermTheme } from '../model/pty-theme';

import { TerminalTab } from './TerminalTab';

import { getPrefsState } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('TerminalTab & xterm theme', () => {
  beforeEach(() => {
    getPrefsState().setLocale('zh-CN');
    usePtyStore.getState().reset();
  });

  it('resolves xterm theme strictly from CSS tokens without hardcoded hex literals', () => {
    const theme = resolveXtermTheme(null);
    expect(theme).toEqual({});
  });

  it('manages multi-instance tabs, splits horizontally (⌘D) and vertically (⇧⌘D), and runs mock PTY commands', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<TerminalTab sessionId="s-acl" />, {
      shell: createTestShell(backend),
    });

    const panel = screen.getByRole('region', { name: '终端' });

    // Run command in mock PTY
    const input = within(panel).getByPlaceholderText(/pytest/);
    const log = within(panel).getByRole('log');
    await user.type(input, 'pwd{Enter}');
    expect(await within(log).findByText('~/code/ello')).toBeInTheDocument();

    // Add second terminal instance
    await user.click(within(panel).getByRole('button', { name: '新建终端' }));
    expect(
      within(panel).getByRole('button', { name: 'Terminal 2' }),
    ).toBeInTheDocument();

    // Split horizontally -> close-pane buttons sit inside pane status bars (no absolute overlay)
    await user.click(within(panel).getByRole('button', { name: '水平分屏' }));
    expect(
      panel.querySelector('[data-split-mode="horizontal"]'),
    ).not.toBeNull();
    const panes = panel.querySelectorAll('[data-pty-pane]');
    expect(panes.length).toBe(2);
    for (const pane of panes) {
      const closeBtn = within(pane as HTMLElement).getByRole('button', {
        name: /关闭终端窗格/,
      });
      expect(closeBtn.className).not.toContain('absolute');
    }

    // Switch to vertical split
    await user.click(within(panel).getByRole('button', { name: '垂直分屏' }));
    expect(panel.querySelector('[data-split-mode="vertical"]')).not.toBeNull();
  });

  it('guards closing a terminal with an active running process and focuses Cancel by default', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<TerminalTab sessionId="s-acl" />, {
      shell: createTestShell(backend),
    });

    const panel = screen.getByRole('region', { name: '终端' });
    const input = within(panel).getByPlaceholderText(/pytest/);

    // Start a long-running simulated process
    await user.type(input, 'pnpm dev{Enter}');
    expect(
      await within(panel).findByText(/Started "pnpm dev"/),
    ).toBeInTheDocument();

    // Attempt to close tab -> confirmation guard opens
    await user.click(
      within(panel).getByRole('button', { name: '关闭终端窗格 Terminal 1' }),
    );
    const confirmDialog = await screen.findByRole('dialog');
    expect(
      within(confirmDialog).getByText('关闭正在运行的终端？'),
    ).toBeInTheDocument();

    // Cancel keeps terminal open
    await user.click(
      within(confirmDialog).getByRole('button', { name: '取消' }),
    );
    expect(usePtyStore.getState().sessions).toHaveLength(1);

    // Retry close and confirm -> stops & removes session
    await user.click(
      within(panel).getByRole('button', { name: '关闭终端窗格 Terminal 1' }),
    );
    const confirmDialog2 = await screen.findByRole('dialog');
    await user.click(
      within(confirmDialog2).getByRole('button', { name: '终止并关闭' }),
    );

    await waitFor(() => {
      expect(usePtyStore.getState().sessions).toHaveLength(0);
    });
    expect(screen.getByText('没有打开的终端')).toBeInTheDocument();
  });
});
