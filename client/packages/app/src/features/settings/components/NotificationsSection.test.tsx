import { fireEvent, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import {
  isInDndSchedule,
  isOvernightSchedule,
  validateDndSchedule,
} from './notifications-schedule';
import { NotificationsSection } from './NotificationsSection';

import { NotificationSinkContext } from '@/features/notifications';
import type { NotificationPermission, NotificationSink } from '@/lib/notify';
import { getPrefsState, usePrefsStore } from '@/store/prefs';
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
});

describe('Notifications page (C32)', () => {
  beforeEach(() => {
    usePrefsStore.setState({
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

  it('mutes and rolls back on failure for individual bots and TeamFolders', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const firstBot = backend.bots[0];
    if (!firstBot) throw new Error('expected seeded bot');

    usePrefsStore.setState({
      teamFolders: [
        {
          id: 'folder-eng',
          name: 'Core Eng',
          botIds: [firstBot.id],
          collapsed: false,
        },
      ],
    });

    render(sinkWith('granted'), backend);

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

    // Folder mute fails -> rolls back mutedFolderIds
    backend.failNext(
      (req) => req.path === `/v1/bots/${firstBot.id}/mute`,
      'network',
    );
    const folderSwitch = screen.getByRole('switch', {
      name: '静音分组 Core Eng',
    });
    await user.click(folderSwitch);

    await waitFor(() => {
      expect(getPrefsState().notifications.mutedFolderIds).toEqual([]);
      expect(
        screen.getByText('更新静音状态失败，已回滚至上次状态。'),
      ).toBeInTheDocument();
    });
  });

  it('rolls back only the failed folder/bot without clobbering concurrent mutations', async () => {
    const backend = new FakeBackend();
    const botA = backend.bots[0];
    const botB = backend.bots[1];
    if (!botA || !botB) throw new Error('expected at least two seeded bots');

    usePrefsStore.setState({
      teamFolders: [
        {
          id: 'folder-a',
          name: 'Alpha',
          botIds: [botA.id],
          collapsed: false,
        },
        {
          id: 'folder-b',
          name: 'Beta',
          botIds: [botB.id],
          collapsed: false,
        },
      ],
    });

    render(sinkWith('granted'), backend);
    await screen.findByRole('switch', { name: `静音 @${botA.handle}` });

    // Folder B succeeds while Folder A fails -> Folder B must remain muted
    backend.failNext(
      (req) => req.path === `/v1/bots/${botA.id}/mute`,
      'network',
    );

    const folderASwitch = screen.getByRole('switch', {
      name: '静音分组 Alpha',
    });
    const folderBSwitch = screen.getByRole('switch', {
      name: '静音分组 Beta',
    });

    fireEvent.click(folderASwitch);
    fireEvent.click(folderBSwitch);

    await waitFor(() => {
      expect(getPrefsState().notifications.mutedFolderIds).toEqual([
        'folder-b',
      ]);
      expect(
        screen.getByText('更新静音状态失败，已回滚至上次状态。'),
      ).toBeInTheDocument();
    });

    await waitFor(() => {
      expect(
        screen.getByRole('switch', { name: `静音 @${botB.handle}` }),
      ).toHaveAttribute('aria-checked', 'true');
      expect(
        screen.getByRole('switch', { name: `静音 @${botA.handle}` }),
      ).toHaveAttribute('aria-checked', 'false');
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

  it('tells where it is stored and where the system decides', async () => {
    render(sinkWith('granted'));
    expect(await screen.findByText(/保存在本机/)).toBeInTheDocument();
    expect(screen.getByText(/由浏览器决定/)).toBeInTheDocument();
  });
});
