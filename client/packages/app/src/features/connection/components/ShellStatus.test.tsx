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

  it('renders bottom-left Antigravity grouped quota chip, opens popover, refreshes, and syncs on harness/agy/updated SSE', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);

    renderWithProviders(<ShellStatus />, { shell });

    expect(await screen.findByText('Gemini')).toBeInTheDocument();
    const agyChip = screen.getByTestId('agy-quota-chip');
    expect(agyChip).toHaveTextContent('22%');

    // Open upward popover and toggle Remaining
    await user.click(agyChip);
    const popover = await screen.findByTestId('agy-quota-popover');
    expect(popover).toHaveTextContent('Antigravity 额度');
    await user.click(screen.getByTestId('agy-quota-mode-remaining'));
    expect(
      screen.getByTestId('agy-bucket-pct-gemini-weekly'),
    ).toHaveTextContent('78%');

    // Trigger manual refresh -> POST /v1/harnesses/agy/quota/refresh
    await user.click(screen.getByTestId('agy-quota-refresh-btn'));
    expect(
      backend.requests.some(
        (r) =>
          r.method === 'POST' && r.path === '/v1/harnesses/agy/quota/refresh',
      ),
    ).toBe(true);

    // Emit Global Delta SSE harness/agy/updated with updated quota -> chip updates reactively
    backend.agyQuota = {
      ...backend.agyQuota,
      most_constrained_percent: 64,
      buckets: (backend.agyQuota.buckets ?? []).map((b) =>
        b.id === 'gemini-weekly'
          ? { ...b, used_percent: 64, remaining_fraction: 0.36 }
          : b,
      ),
    };
    act(() => {
      backend.emitAgyUpdated({
        auth_changed: false,
        quota_updated: true,
        flow_phase: null,
      });
    });

    expect(await screen.findByText('64%')).toBeInTheDocument();
  });

  it('excludes quota_percent AGY limits from status-quota-chip when AgyQuotaChip is active so bottom bar never duplicates 92% or leaks amber warning (P1-3)', async () => {
    const backend = new FakeBackend();
    backend.agyQuota = {
      status: 'ok',
      fetched_at: '2026-12-12T10:00:00.000Z',
      stale: false,
      error_message: null,
      most_constrained_percent: 92,
      buckets: [
        {
          id: 'gemini-weekly',
          group: 'Gemini models',
          label: 'Weekly',
          window: 'weekly',
          window_minutes: 10080,
          remaining_fraction: 0.08,
          used_percent: 92,
          resets_at: '2026-12-13T03:00:00.000Z',
        },
      ],
    };
    const shell = createTestShell(backend);
    // Inject AGY quota_percent (92%) alongside normal concurrency limit (0%) into /v1/usage cache
    const baseFetch = backend.fetch;
    shell.shellOptions.fetch = async (input, init) => {
      const res = await baseFetch(input, init);
      const url =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.href
            : input.url;
      if (url.includes('/v1/usage')) {
        const json = (await res.json()) as {
          limits: Record<string, unknown>[];
        };
        json.limits = [
          {
            id: 'global:concurrent',
            harness: null,
            label: 'Global concurrent runs',
            used: 0,
            limit: 6,
            used_percent: 0,
            unit: 'concurrent_runs',
            resets_at: null,
          },
          {
            id: 'agy:gemini-weekly',
            harness: 'agy',
            label: 'Gemini models · Weekly',
            used: 92,
            limit: 100,
            used_percent: 92,
            unit: 'quota_percent',
            resets_at: '2026-12-13T03:00:00.000Z',
          },
        ];
        return new Response(JSON.stringify(json), {
          status: 200,
          headers: { 'content-type': 'application/json' },
        });
      }
      return res;
    };

    renderWithProviders(<ShellStatus />, { shell });

    expect(await screen.findByText('92%')).toBeInTheDocument();
    const agyChip = screen.getByTestId('agy-quota-chip');
    expect(agyChip).toHaveTextContent('Gemini');
    expect(agyChip).toHaveTextContent('92%');

    // Adjacent status-quota-chip must NOT duplicate 92% or highlight in amber warning color
    const statusChip = screen.getByTestId('status-quota-chip');
    expect(statusChip).not.toHaveTextContent('92%');
    expect(statusChip.className).not.toContain('text-[var(--warning)]');
  });
});
