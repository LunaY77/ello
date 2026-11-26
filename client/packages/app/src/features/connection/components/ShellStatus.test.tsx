import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { ShellStatus } from './ShellStatus';

import { getUiState } from '@/store/ui';
import { brokenModels, FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';
import { timeOfDay } from '@/utils/format';

describe('ShellStatus', () => {
  it('shows the shell online when quiet hours are not built yet (null)', async () => {
    const backend = new FakeBackend();
    backend.quietHours = null;
    renderWithProviders(<ShellStatus />, { shell: createTestShell(backend) });
    expect(await screen.findByText('服务在线')).toBeInTheDocument();
    expect(screen.queryByText('免打扰时段')).toBeNull();
  });

  it('shows quiet hours when they are active', async () => {
    const backend = new FakeBackend();
    backend.quietHours = { active: true, until: '2026-11-24T00:00:00.000Z' };
    renderWithProviders(<ShellStatus />, { shell: createTestShell(backend) });
    expect(
      await screen.findByText(
        `免打扰时段，到 ${timeOfDay('2026-11-24T00:00:00.000Z')}`,
      ),
    ).toBeInTheDocument();
  });

  it('shows nothing about delivery while everything was delivered', async () => {
    const backend = new FakeBackend();
    backend.addOutbox({ session_id: backend.createSession().id });
    renderWithProviders(<ShellStatus />, { shell: createTestShell(backend) });
    expect(await screen.findByText('服务在线')).toBeInTheDocument();
    expect(screen.queryByText(/投递|送达|发送失败/)).toBeNull();
  });

  it('links uncertain and dead deliveries to the messages list', async () => {
    const backend = new FakeBackend();
    const { id } = backend.createSession();
    backend.addOutbox({ session_id: id, status: 'uncertain' });
    backend.addOutbox({ session_id: id, status: 'dead' });
    backend.addOutbox({ session_id: id, status: 'dead' });
    const user = userEvent.setup();
    renderWithProviders(<ShellStatus />, { shell: createTestShell(backend) });
    const uncertain = await screen.findByRole('button', {
      name: '1 条消息不确定是否送达',
    });
    expect(
      screen.getByRole('button', { name: '2 条消息发送失败' }),
    ).toBeInTheDocument();
    await user.click(uncertain);
    expect(location.hash).toBe('#/activity/messages');
  });

  it('opens the status page from the top line, and the model page from a model-source reason', async () => {
    const backend = new FakeBackend();
    backend.modelSource = brokenModels();
    const user = userEvent.setup();
    renderWithProviders(<ShellStatus />, { shell: createTestShell(backend) });
    const reason = await screen.findByRole('button', { name: '模型配置出错' });
    await user.click(reason);
    expect(getUiState().dialog).toBe('settings');
    expect(getUiState().settingsTab).toBe('models');

    await user.click(screen.getByTitle('服务状态'));
    expect(getUiState().settingsTab).toBe('status');
  });
});
