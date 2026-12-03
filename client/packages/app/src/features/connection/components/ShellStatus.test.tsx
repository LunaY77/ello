import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { ShellStatus } from './ShellStatus';

import { getUiState } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('ShellStatus', () => {
  it('shows the shell online and connected connectors count', async () => {
    const backend = new FakeBackend();
    renderWithProviders(<ShellStatus />, { shell: createTestShell(backend) });
    expect(await screen.findByText(/服务在线/)).toBeInTheDocument();
  });

  it('shows active running count when a run is executing', async () => {
    const backend = new FakeBackend();
    const s = backend.addSession({ title: 'Run test' });
    backend.startRun(s.id, 'run-1');
    renderWithProviders(<ShellStatus />, { shell: createTestShell(backend) });
    expect(await screen.findByText(/1 个任务运行中/)).toBeInTheDocument();
  });

  it('shows health degradation reason and opens the status page on click', async () => {
    const backend = new FakeBackend();
    backend.degradedHealth = true;
    const user = userEvent.setup();
    renderWithProviders(<ShellStatus />, { shell: createTestShell(backend) });
    const reason = await screen.findByRole('button', {
      name: '控制面数据库异常',
    });
    await user.click(reason);
    expect(getUiState().dialog).toBe('settings');
    expect(getUiState().settingsTab).toBe('status');

    await user.click(screen.getByTitle('服务状态'));
    expect(getUiState().settingsTab).toBe('status');
  });
});
