import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import {
  isInDndSchedule,
  isOvernightSchedule,
  normalizeTimeInput,
  validateDndSchedule,
} from './notifications-schedule';
import { NotificationsSection } from './NotificationsSection';
import { SettingsPage } from './SettingsPage';

import { NotificationSinkContext } from '@/features/notifications';
import type { NotificationPermission, NotificationSink } from '@/lib/notify';
import { getPrefsState, patchPrefsState } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function sinkWith(initial: NotificationPermission, answer = initial) {
  let current = initial;
  const sink: NotificationSink & { asked: number } = {
    asked: 0,
    permission: () => Promise.resolve(current),
    request: () => {
      sink.asked += 1;
      current = answer;
      return Promise.resolve(current);
    },
    show: () => Promise.resolve(),
  };
  return sink;
}

function render(sink: NotificationSink, backend = new FakeBackend()) {
  return renderWithProviders(
    <NotificationSinkContext.Provider value={sink}>
      <NotificationsSection />
    </NotificationSinkContext.Provider>,
    { shell: createTestShell(backend) },
  );
}

describe('DND schedule helpers', () => {
  it('handles overnight schedule 23:00-08:00 correctly', () => {
    expect(isOvernightSchedule('23:00', '08:00')).toBe(true);
    expect(validateDndSchedule('23:00', '08:00')).toBeNull();
    expect(
      isInDndSchedule('23:00', '08:00', new Date('2026-12-06T23:30:00')),
    ).toBe(true);
    expect(
      isInDndSchedule('23:00', '08:00', new Date('2026-12-06T02:15:00')),
    ).toBe(true);
    expect(
      isInDndSchedule('23:00', '08:00', new Date('2026-12-06T08:00:00')),
    ).toBe(false);
    expect(
      isInDndSchedule('23:00', '08:00', new Date('2026-12-06T14:00:00')),
    ).toBe(false);
  });

  it('handles same-day schedule and rejects start === end', () => {
    expect(isOvernightSchedule('12:00', '14:00')).toBe(false);
    expect(
      isInDndSchedule('12:00', '14:00', new Date('2026-12-06T13:00:00')),
    ).toBe(true);
    expect(
      isInDndSchedule('12:00', '14:00', new Date('2026-12-06T14:00:00')),
    ).toBe(false);
    expect(validateDndSchedule('22:00', '22:00')).toBe('起止时间不能相同');
    expect(
      isInDndSchedule('22:00', '22:00', new Date('2026-12-06T22:00:00')),
    ).toBe(false);
  });

  it('normalizes H:MM and HH:MM inputs while rejecting malformed or out-of-range times', () => {
    expect(normalizeTimeInput('23:15')).toBe('23:15');
    expect(normalizeTimeInput('8:05')).toBe('08:05');
    expect(normalizeTimeInput('0:00')).toBe('00:00');
    expect(normalizeTimeInput('24:00')).toBeNull();
    expect(normalizeTimeInput('23:60')).toBeNull();
    expect(normalizeTimeInput('23:5')).toBeNull();
    expect(normalizeTimeInput('invalid')).toBeNull();
  });
});

describe('NotificationsSection (single source of truth)', () => {
  beforeEach(() => {
    patchPrefsState({
      notifications: {
        enabled: true,
        proactive: true,
        answer: true,
        degraded: true,
        approval: true,
        dnd: {
          enabled: false,
          untilIso: null,
          allowP0Bypass: true,
          schedule: { enabled: false, start: '23:00', end: '08:00' },
        },
        preset: 'all',
        tiers: { p0: true, p1: true, p2: true },
      },
    });
  });

  it('uses Radix Switch exclusively with zero gray subtitles, zero P0 duplicate shield, and includes foreground focus mute switch', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const { container } = render(sinkWith('granted'), backend);

    expect(await screen.findByText('已授权')).toBeInTheDocument();
    expect(container.querySelectorAll('input[type="checkbox"]')).toHaveLength(
      0,
    );
    expect(
      screen.getByRole('switch', { name: '允许系统通知' }),
    ).toHaveAttribute('aria-checked', 'true');

    // Foreground mute switch sends PATCH /v1/settings from NotificationsSection
    const focusMuteSwitch = screen.getByRole('switch', {
      name: '窗口在前台时不弹系统通知',
    });
    expect(focusMuteSwitch).toHaveAttribute('aria-checked', 'true');
    await user.click(focusMuteSwitch);
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'PATCH' &&
            req.path === '/v1/settings' &&
            (req.body as { suppress_notifications_while_focused?: boolean })
              .suppress_notifications_while_focused === false,
        ),
      ).toBe(true);
    });

    // No jargon ("DND", "Tasks 徽标") or duplicate orange P0 shield badge
    expect(container.textContent).not.toContain('DND');
    expect(container.textContent).not.toContain('Tasks 徽标');
    expect(screen.getByTestId('notify-tier-p0-row').textContent).not.toContain(
      'P0',
    );
  });

  it('shows only Unknown badge and Open System Settings button without NOT_READABLE disclaimer when permission is unknown', async () => {
    render(sinkWith('unknown'));
    const row = await screen.findByTestId('notification-permission-row');
    expect(within(row).getByText('未确认')).toBeInTheDocument();
    expect(
      within(row).getByTestId('notification-open-system-settings'),
    ).toHaveTextContent('打开系统设置');
    expect(row.textContent).not.toContain('桌面版的通知插件');
  });

  it('syncs presets with tier switches and switches to custom on manual toggle', async () => {
    const user = userEvent.setup();
    render(sinkWith('granted'));
    await screen.findByText('已授权');

    expect(screen.queryByTestId('notify-tier-p2-row')).toBeNull();

    await user.click(screen.getByRole('button', { name: '仅紧急' }));
    expect(getPrefsState().notifications.preset).toBe('p0-only');
    expect(getPrefsState().notifications.tiers).toEqual({
      p0: true,
      p1: false,
      p2: false,
    });

    await user.click(
      screen.getByRole('switch', { name: '常规任务完成与提及提醒' }),
    );
    expect(getPrefsState().notifications.preset).toBe('custom');
    expect(getPrefsState().notifications.tiers.p1).toBe(true);

    await user.click(screen.getByRole('switch', { name: '允许系统通知' }));
    expect(getPrefsState().notifications.enabled).toBe(false);
    expect(
      screen.getByRole('switch', { name: '待处理决策、审批与异常提醒' }),
    ).toBeDisabled();
  });

  it('toggles Do Not Disturb, urgent bypass, and shows overnight hint for 23:00-08:00', async () => {
    const user = userEvent.setup();
    render(sinkWith('granted'));
    await screen.findByText('已授权');

    expect(screen.getByTestId('dnd-overnight-hint')).toHaveTextContent(
      '次日 08:00',
    );

    await user.click(screen.getByRole('switch', { name: '立即开启免打扰' }));
    expect(getPrefsState().notifications.dnd.enabled).toBe(true);

    await user.click(
      screen.getByRole('switch', {
        name: '免打扰期间仍显示紧急审批与报错提醒',
      }),
    );
    expect(getPrefsState().notifications.dnd.allowP0Bypass).toBe(false);
  });

  it('mutes and rolls back on failure for individual bots', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const firstBot = backend.bots[0];
    if (!firstBot) throw new Error('expected seeded bots');

    render(sinkWith('granted'), backend);

    const botSwitch = await screen.findByRole('switch', {
      name: `静音 ${firstBot.name}`,
    });
    expect(botSwitch).toHaveAttribute('aria-checked', 'false');

    await user.click(botSwitch);
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'POST' &&
            req.path === `/v1/bots/${firstBot.id}/mute`,
        ),
      ).toBe(true);
      expect(botSwitch).toHaveAttribute('aria-checked', 'true');
    });

    backend.failNext(
      (req) =>
        req.method === 'POST' && req.path === `/v1/bots/${firstBot.id}/unmute`,
      'network',
    );
    await user.click(botSwitch);

    await waitFor(() => {
      expect(botSwitch).toHaveAttribute('aria-checked', 'true');
      expect(
        screen.getByText('更新静音状态失败，已回滚至上次状态。'),
      ).toBeInTheDocument();
    });
  });

  it('rolls back only the failed bot mute without clobbering concurrent mutations', async () => {
    const backend = new FakeBackend();
    const botA = backend.bots[0];
    const botB = backend.bots[1];
    if (!botA || !botB) throw new Error('expected at least two seeded bots');

    render(sinkWith('granted'), backend);
    const switchA = await screen.findByRole('switch', {
      name: `静音 ${botA.name}`,
    });
    const switchB = screen.getByRole('switch', { name: `静音 ${botB.name}` });

    backend.failNext(
      (req) => req.method === 'POST' && req.path === `/v1/bots/${botA.id}/mute`,
      'network',
    );

    fireEvent.click(switchA);
    fireEvent.click(switchB);

    await waitFor(() => {
      expect(
        screen.getByText('更新静音状态失败，已回滚至上次状态。'),
      ).toBeInTheDocument();
    });

    await waitFor(() => {
      expect(switchB).toHaveAttribute('aria-checked', 'true');
      expect(switchA).toHaveAttribute('aria-checked', 'false');
    });
  });

  it('handles denied, default (requestable), and unsupported permission states cleanly', async () => {
    const deniedView = render(sinkWith('denied'));
    expect(await screen.findByRole('alert')).toHaveTextContent('已拒绝');
    expect(
      screen.getByTestId('notification-open-system-settings'),
    ).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '申请通知权限' })).toBeNull();
    deniedView.unmount();

    const sink = sinkWith('default', 'granted');
    const user = userEvent.setup();
    const defaultView = render(sink);
    await user.click(
      await screen.findByRole('button', { name: '申请通知权限' }),
    );
    expect(sink.asked).toBe(1);
    expect(await screen.findByText('已授权')).toBeInTheDocument();
    defaultView.unmount();

    render(sinkWith('unsupported'));
    expect(await screen.findByText('当前环境不支持')).toBeInTheDocument();
  });

  it('supports keyboard time editing with arbitrary minutes, normalization, invalid guard, and same-time rejection', async () => {
    const user = userEvent.setup();
    render(sinkWith('granted'));
    await screen.findByText('已授权');

    await user.click(screen.getByRole('switch', { name: '定时免打扰' }));

    const startInput = screen.getByTestId('dnd-schedule-start');
    const endInput = screen.getByTestId('dnd-schedule-end');

    await user.clear(startInput);
    await user.type(startInput, '23:15{Enter}');
    expect(startInput).toHaveValue('23:15');
    expect(getPrefsState().notifications.dnd.schedule.start).toBe('23:15');

    await user.clear(endInput);
    await user.type(endInput, '8:05');
    fireEvent.blur(endInput);
    expect(endInput).toHaveValue('08:05');
    expect(getPrefsState().notifications.dnd.schedule.end).toBe('08:05');

    await user.clear(startInput);
    await user.type(startInput, '25:99');
    fireEvent.blur(startInput);
    expect(startInput).toHaveAttribute('aria-invalid', 'true');
    expect(screen.getByTestId('dnd-schedule-error')).toHaveTextContent(
      '请输入有效时间',
    );
    expect(getPrefsState().notifications.dnd.schedule.start).toBe('23:15');

    await user.clear(startInput);
    await user.type(startInput, '08:05{Enter}');
    expect(startInput).toHaveAttribute('aria-invalid', 'true');
    expect(endInput).toHaveAttribute('aria-invalid', 'true');
    expect(screen.getByTestId('dnd-schedule-error')).toHaveTextContent(
      '起止时间不能相同',
    );
    expect(getPrefsState().notifications.dnd.schedule.start).toBe('23:15');
  });

  it('picks hours/minutes and quick presets from compact dual-column popover and Esc closes popover without exiting SettingsPage', async () => {
    const user = userEvent.setup();
    const onBack = vi.fn();
    patchPrefsState((state) => ({
      notifications: {
        ...state.notifications,
        dnd: {
          ...state.notifications.dnd,
          schedule: { enabled: true, start: '23:00', end: '08:00' },
        },
      },
    }));

    renderWithProviders(
      <NotificationSinkContext.Provider value={sinkWith('granted')}>
        <SettingsPage activeTab="notifications" onBack={onBack} />
      </NotificationSinkContext.Provider>,
      { shell: createTestShell(new FakeBackend()) },
    );
    await screen.findByText('已授权');

    await user.click(screen.getByTestId('dnd-schedule-start-trigger'));
    const popover = await screen.findByTestId('dnd-schedule-start-popover');
    expect(popover).toBeVisible();

    const hoursList = within(popover).getByRole('listbox', { name: '小时' });
    const minutesList = within(popover).getByRole('listbox', { name: '分钟' });
    await user.click(within(hoursList).getByRole('option', { name: '22' }));
    await user.click(within(minutesList).getByRole('option', { name: '45' }));

    expect(screen.getByTestId('dnd-schedule-start')).toHaveValue('22:45');
    expect(getPrefsState().notifications.dnd.schedule.start).toBe('22:45');

    await user.keyboard('{Escape}');
    await waitFor(() => {
      expect(screen.queryByTestId('dnd-schedule-start-popover')).toBeNull();
    });
    expect(onBack).not.toHaveBeenCalled();

    await user.click(screen.getByTestId('dnd-schedule-start-trigger'));
    const reopened = await screen.findByTestId('dnd-schedule-start-popover');
    await user.click(within(reopened).getByRole('button', { name: '23:00' }));
    await waitFor(() => {
      expect(screen.queryByTestId('dnd-schedule-start-popover')).toBeNull();
    });
    expect(getPrefsState().notifications.dnd.schedule.start).toBe('23:00');
  });
});
