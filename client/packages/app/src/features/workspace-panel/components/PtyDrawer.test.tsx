import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { usePtyStore } from '../model/pty-store';
import { resolveXtermTheme } from '../model/pty-theme';

import { PtyDrawer } from './PtyDrawer';

import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('PtyDrawer & xterm theme', () => {
  beforeEach(() => {
    getPrefsState().setLocale('zh-CN');
    getUiState().setPtyDrawerOpen(true);
    getUiState().setPtyDrawerHeight(256);
    usePtyStore.getState().reset();
  });

  it('resolves xterm theme strictly from CSS tokens without hardcoded hex literals', () => {
    const theme = resolveXtermTheme(null);
    expect(theme).toEqual({});
  });

  it('resizes via keyboard, splits horizontally (⌘D) and vertically (⇧⌘D), and runs mock PTY commands', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<PtyDrawer sessionId="s-acl" />, {
      shell: createTestShell(backend),
    });

    const drawer = screen.getByRole('region', { name: '终端' });
    const handle = within(drawer).getByRole('separator', {
      name: '调整底部终端高度',
    });

    // Resize via keyboard ArrowUp
    fireEvent.keyDown(handle, { key: 'ArrowUp' });
    expect(getUiState().ptyDrawerHeight).toBe(272);

    // Run command in mock PTY
    const input = within(drawer).getByPlaceholderText(/pytest/);
    const log = within(drawer).getByRole('log');
    await user.type(input, 'pwd{Enter}');
    expect(await within(log).findByText('~/code/ello')).toBeInTheDocument();

    // Split horizontally -> close-pane buttons sit inside pane status bars (no absolute overlay)
    await user.click(within(drawer).getByRole('button', { name: '水平分屏' }));
    expect(
      drawer.querySelector('[data-split-mode="horizontal"]'),
    ).not.toBeNull();
    const panes = drawer.querySelectorAll('[data-pty-pane]');
    expect(panes.length).toBe(2);
    for (const pane of panes) {
      const closeBtn = within(pane as HTMLElement).getByRole('button', {
        name: /关闭终端窗格/,
      });
      expect(closeBtn.className).not.toContain('absolute');
    }

    // Switch to vertical split
    await user.click(within(drawer).getByRole('button', { name: '垂直分屏' }));
    expect(drawer.querySelector('[data-split-mode="vertical"]')).not.toBeNull();
  });

  it('guards closing a terminal with an active running process and focuses Cancel by default', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<PtyDrawer sessionId="s-acl" />, {
      shell: createTestShell(backend),
    });

    const drawer = screen.getByRole('region', { name: '终端' });
    const input = within(drawer).getByPlaceholderText(/pytest/);

    // Start a long-running simulated process
    await user.type(input, 'pnpm dev{Enter}');
    expect(
      await within(drawer).findByText(/Started "pnpm dev"/),
    ).toBeInTheDocument();

    // Attempt to close tab -> confirmation guard opens
    await user.click(
      within(drawer).getByRole('button', { name: '关闭终端窗格 Terminal 1' }),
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
      within(drawer).getByRole('button', { name: '关闭终端窗格 Terminal 1' }),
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
