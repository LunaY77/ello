import { act, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useEffect } from 'react';
import { beforeEach, describe, expect, it } from 'vitest';

import { useShell } from '../model/context';

import { ShellStatus } from './ShellStatus';

import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('ShellStatus (C07 24px StatusBar)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setDnd({
      enabled: false,
      untilIso: null,
      allowP0Bypass: true,
    });
    getOverlaysActions().openDialog(null);
  });

  it('shows the shell online and opens Usage dialog on quota chip click', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<ShellStatus quotaPercentOverride={4} />, {
      shell: createTestShell(backend),
    });
    expect(await screen.findByText(/在线/)).toBeInTheDocument();
    expect(screen.getByTestId('status-quota-chip')).toHaveTextContent(
      '已用 4%',
    );
    await user.click(screen.getByTestId('status-quota-chip'));
    expect(getOverlaysState().dialog).toBe('usage');
  });

  it('shows active running count when a run is executing', async () => {
    const backend = new FakeBackend();
    const s = backend.addSession({ title: 'Run test' });
    backend.startRun(s.id, 'run-1');
    renderWithProviders(<ShellStatus />, { shell: createTestShell(backend) });
    expect(await screen.findByText(/1 运行中/)).toBeInTheDocument();
  });

  it('shows health degradation reason and opens the status page on click', async () => {
    const backend = new FakeBackend();
    backend.degradedHealth = true;
    const user = userEvent.setup();
    renderWithProviders(<ShellStatus />, { shell: createTestShell(backend) });
    const connBtn = await screen.findByRole('button', {
      name: '控制面数据库异常',
    });
    await user.click(connBtn);
    expect(getOverlaysState().dialog).toBeNull();
    expect(getOverlaysState().settingsTab).toBe('status');
    expect(window.location.hash).toBe('#/settings/status');
  });

  it('toggles neutral DND from the Q8 popover without colorful pills', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<ShellStatus />, { shell: createTestShell(backend) });
    const trigger = screen.getByTestId('status-dnd-trigger');
    expect(trigger).toHaveAttribute('aria-pressed', 'false');
    await user.click(trigger);
    await user.click(await screen.findByRole('button', { name: '30m' }));
    expect(getPrefsState().notifications.dnd.enabled).toBe(true);
    expect(screen.getByTestId('status-dnd-trigger')).toHaveTextContent('DND');
  });

  it('updates Used % in real time when active session context changes via CONTEXT_UPDATED', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: 'Long multi-turn run' });
    const shell = createTestShell(backend);

    function LiveShellStatusHost() {
      const liveShell = useShell();
      useEffect(() => liveShell?.openStream(session.id), [liveShell]);
      return <ShellStatus sessionId={session.id} />;
    }

    renderWithProviders(<LiveShellStatusHost />, { shell });

    // 等待初始连接与会话加载完成
    expect(await screen.findByText(/在线/)).toBeInTheDocument();

    // 通过真实 SSE 通道广播 context.updated 事件（与后端 SessionEventType.CONTEXT_UPDATED 一致）
    act(() => {
      backend.emitSessionEvent(session.id, 'context.updated', {
        tokens: 74_000,
        window: 200_000,
      });
    });

    expect(await screen.findByTestId('status-quota-chip')).toHaveTextContent(
      '已用 37%',
    );

    // 切换英文模式后文案同步对齐
    act(() => {
      getPrefsActions().setLocale('en');
    });
    expect(screen.getByTestId('status-quota-chip')).toHaveTextContent(
      'Used 37%',
    );
  });
});
