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

describe('DND schedule helpers (C32)', () => {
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

describe('Notifications page (C32)', () => {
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
        mutedFolderIds: [],
      },
      teamFolders: [],
    });
  });

  it('uses Radix Switch exclusively with zero native checkbox inputs', async () => {
    const { container } = render(sinkWith('granted'));
    expect(await screen.findByText('系统允许通知。')).toBeInTheDocument();
    expect(container.querySelectorAll('input[type="checkbox"]')).toHaveLength(
      0,
    );
    expect(screen.getByRole('switch', { name: '允许通知' })).toHaveAttribute(
      'aria-checked',
      'true',
    );
  });

  it('says it cannot confirm when the desktop plugin cannot read the system state', async () => {
    render(sinkWith('unknown'));
    expect(
      await screen.findByText(/无法确认系统是否允许通知，请到系统设置里查看/),
    ).toBeInTheDocument();
    expect(screen.queryByText('系统允许通知。')).toBeNull();
  });

  it('syncs 4-way presets with P0/P1/P2 switches and switches to custom on manual toggle', async () => {
    const user = userEvent.setup();
    render(sinkWith('granted'));
    await screen.findByText('系统允许通知。');

    // Select P0 Only preset
    await user.click(screen.getByRole('button', { name: '仅紧急' }));
    expect(getPrefsState().notifications.preset).toBe('p0-only');
    expect(getPrefsState().notifications.tiers).toEqual({
      p0: true,
      p1: false,
      p2: false,
    });
    expect(getPrefsState().notifications.answer).toBe(false);
    expect(getPrefsState().notifications.proactive).toBe(false);

    // Manually toggle P1 on -> automatically switches preset to custom
    await user.click(
      screen.getByRole('switch', { name: 'P1 · 常规完成与 @ 提及' }),
    );
    expect(getPrefsState().notifications.preset).toBe('custom');
    expect(getPrefsState().notifications.tiers.p1).toBe(true);
    expect(getPrefsState().notifications.answer).toBe(true);

    // Turning off master switch disables tier switches
    await user.click(screen.getByRole('switch', { name: '允许通知' }));
    expect(getPrefsState().notifications.enabled).toBe(false);
    expect(
      screen.getByRole('switch', { name: 'P0 · Needs you / 审批与报错' }),
    ).toBeDisabled();
  });

  it('toggles DND, allowP0Bypass, and shows overnight hint for 23:00-08:00', async () => {
    const user = userEvent.setup();
    render(sinkWith('granted'));
    await screen.findByText('系统允许通知。');

    expect(screen.getByTestId('dnd-overnight-hint')).toHaveTextContent(
      '次日 08:00',
    );

    await user.click(screen.getByRole('switch', { name: '立即开启免打扰' }));
    expect(getPrefsState().notifications.dnd.enabled).toBe(true);

    await user.click(screen.getByRole('switch', { name: 'P0 Needs you 穿透' }));
    expect(getPrefsState().notifications.dnd.allowP0Bypass).toBe(false);
  });

  it('mutes and rolls back on failure for individual bots and real bot groups', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const firstBot = backend.bots[0];
    const secondBot = backend.bots[1];
    if (!firstBot || !secondBot) throw new Error('expected seeded bots');

    const now = new Date().toISOString();
    backend.botGroups = [
      {
        id: 'grp_core',
        name: 'Core Eng',
        member_bot_ids: [firstBot.id, secondBot.id],
        reply_policy: { kind: 'all' },
        muted: false,
        unread: false,
        last_message: null,
        last_message_at: null,
        revision: 1,
        created_at: now,
        updated_at: now,
      },
    ];

    render(sinkWith('granted'), backend);

    expect(screen.queryByText(/TeamFolder/)).toBeNull();
    expect(screen.queryByText(/跨设备同步/)).toBeNull();

    const botSwitch = await screen.findByRole('switch', {
      name: `静音 @${firstBot.handle}`,
    });
    expect(botSwitch).toHaveAttribute('aria-checked', 'false');

    // Mute bot succeeds
    await user.click(botSwitch);
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'POST' &&
            req.path === `/v1/bots/${firstBot.id}/mute`,
        ),
      ).toBe(true);
    });

    // Group mute succeeds via PATCH /v1/bot-groups/{id}
    const groupSwitch = await screen.findByRole('switch', {
      name: '静音群聊 Core Eng',
    });
    expect(groupSwitch).toHaveAttribute('aria-checked', 'false');
    await user.click(groupSwitch);
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'PATCH' && req.path === '/v1/bot-groups/grp_core',
        ),
      ).toBe(true);
    });
    expect(groupSwitch).toHaveAttribute('aria-checked', 'true');

    // Group unmute fails -> rolls back to muted=true and displays inline error
    backend.failNext(
      (req) => req.method === 'PATCH' && req.path === '/v1/bot-groups/grp_core',
      'network',
    );
    await user.click(groupSwitch);

    await waitFor(() => {
      expect(groupSwitch).toHaveAttribute('aria-checked', 'true');
      expect(
        screen.getByText('更新静音状态失败，已回滚至上次状态。'),
      ).toBeInTheDocument();
    });
  });

  it('rolls back only the failed group mute without clobbering concurrent mutations', async () => {
    const backend = new FakeBackend();
    const botA = backend.bots[0];
    const botB = backend.bots[1];
    if (!botA || !botB) throw new Error('expected at least two seeded bots');
    const now = new Date().toISOString();

    backend.botGroups = [
      {
        id: 'grp_alpha',
        name: 'Alpha',
        member_bot_ids: [botA.id, botB.id],
        reply_policy: { kind: 'all' },
        muted: false,
        unread: false,
        last_message: null,
        last_message_at: null,
        revision: 1,
        created_at: now,
        updated_at: now,
      },
      {
        id: 'grp_beta',
        name: 'Beta',
        member_bot_ids: [botA.id, botB.id],
        reply_policy: { kind: 'all' },
        muted: false,
        unread: false,
        last_message: null,
        last_message_at: null,
        revision: 1,
        created_at: now,
        updated_at: now,
      },
    ];

    render(sinkWith('granted'), backend);
    const alphaSwitch = await screen.findByRole('switch', {
      name: '静音群聊 Alpha',
    });
    const betaSwitch = screen.getByRole('switch', { name: '静音群聊 Beta' });

    backend.failNext(
      (req) =>
        req.method === 'PATCH' && req.path === '/v1/bot-groups/grp_alpha',
      'network',
    );

    fireEvent.click(alphaSwitch);
    fireEvent.click(betaSwitch);

    await waitFor(() => {
      expect(
        screen.getByText('更新静音状态失败，已回滚至上次状态。'),
      ).toBeInTheDocument();
    });

    await waitFor(() => {
      expect(betaSwitch).toHaveAttribute('aria-checked', 'true');
      expect(alphaSwitch).toHaveAttribute('aria-checked', 'false');
    });
  });

  it('says plainly that the system does not allow notifications, and how to turn them on', async () => {
    render(sinkWith('denied'));
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '系统没有允许通知',
    );
    expect(screen.getByRole('alert')).toHaveTextContent('站点');
    expect(screen.queryByRole('button', { name: '申请通知权限' })).toBeNull();
  });

  it('offers to ask the system when it has not been asked yet', async () => {
    const sink = sinkWith('default', 'granted');
    const user = userEvent.setup();
    render(sink);
    await user.click(
      await screen.findByRole('button', { name: '申请通知权限' }),
    );
    expect(sink.asked).toBe(1);
    expect(await screen.findByText('系统允许通知。')).toBeInTheDocument();
  });

  it('says so when the environment has no notifications', async () => {
    render(sinkWith('unsupported'));
    expect(
      await screen.findByText('这个浏览器不支持系统通知。'),
    ).toBeInTheDocument();
  });

  it('tells where mute states persist and where the system decides', async () => {
    render(sinkWith('granted'));
    expect(await screen.findByText(/持久化在控制面服务端/)).toBeInTheDocument();
    expect(screen.getByText(/由浏览器决定/)).toBeInTheDocument();
  });

  it('supports keyboard time editing with arbitrary minutes, normalization, invalid guard, and same-time rejection', async () => {
    const user = userEvent.setup();
    render(sinkWith('granted'));
    await screen.findByText('系统允许通知。');

    // Enable scheduled DND
    await user.click(screen.getByRole('switch', { name: '定时免打扰' }));

    const startInput = screen.getByTestId('dnd-schedule-start');
    const endInput = screen.getByTestId('dnd-schedule-end');

    // Direct keyboard input: arbitrary minute 23:15
    await user.clear(startInput);
    await user.type(startInput, '23:15{Enter}');
    expect(startInput).toHaveValue('23:15');
    expect(getPrefsState().notifications.dnd.schedule.start).toBe('23:15');

    // Single-digit hour 8:05 normalizes to 08:05 on blur
    await user.clear(endInput);
    await user.type(endInput, '8:05');
    fireEvent.blur(endInput);
    expect(endInput).toHaveValue('08:05');
    expect(getPrefsState().notifications.dnd.schedule.end).toBe('08:05');

    // Invalid format blocks save and sets aria-invalid
    await user.clear(startInput);
    await user.type(startInput, '25:99');
    fireEvent.blur(startInput);
    expect(startInput).toHaveAttribute('aria-invalid', 'true');
    expect(screen.getByTestId('dnd-schedule-error')).toHaveTextContent(
      '请输入有效时间',
    );
    expect(getPrefsState().notifications.dnd.schedule.start).toBe('23:15');

    // Restore valid time and test start === end rejection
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
    await screen.findByText('系统允许通知。');

    // Open start time dual-column popover via clock trigger
    await user.click(screen.getByTestId('dnd-schedule-start-trigger'));
    const popover = await screen.findByTestId('dnd-schedule-start-popover');
    expect(popover).toBeVisible();

    const hoursList = within(popover).getByRole('listbox', { name: '小时' });
    const minutesList = within(popover).getByRole('listbox', { name: '分钟' });
    await user.click(within(hoursList).getByRole('option', { name: '22' }));
    await user.click(within(minutesList).getByRole('option', { name: '45' }));

    expect(screen.getByTestId('dnd-schedule-start')).toHaveValue('22:45');
    expect(getPrefsState().notifications.dnd.schedule.start).toBe('22:45');

    // Pressing Escape closes the popover without triggering SettingsPage onBack
    await user.keyboard('{Escape}');
    await waitFor(() => {
      expect(screen.queryByTestId('dnd-schedule-start-popover')).toBeNull();
    });
    expect(onBack).not.toHaveBeenCalled();

    // Quick preset button applies value and closes popover
    await user.click(screen.getByTestId('dnd-schedule-start-trigger'));
    const reopened = await screen.findByTestId('dnd-schedule-start-popover');
    await user.click(within(reopened).getByRole('button', { name: '23:00' }));
    await waitFor(() => {
      expect(screen.queryByTestId('dnd-schedule-start-popover')).toBeNull();
    });
    expect(getPrefsState().notifications.dnd.schedule.start).toBe('23:00');
  });
});
