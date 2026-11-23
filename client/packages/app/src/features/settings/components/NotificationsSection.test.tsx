import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { NotificationsSection } from './NotificationsSection';

import { NotificationSinkContext } from '@/features/notifications';
import type { NotificationPermission, NotificationSink } from '@/lib/notify';
import { getPrefsState } from '@/store/prefs';
import { renderWithProviders } from '@/testing/RenderWithProviders';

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

function render(sink: NotificationSink) {
  return renderWithProviders(
    <NotificationSinkContext.Provider value={sink}>
      <NotificationsSection />
    </NotificationSinkContext.Provider>,
  );
}

describe('Notifications page', () => {
  it('says it cannot confirm when the desktop plugin cannot read the system state', async () => {
    render(sinkWith('unknown'));
    expect(
      await screen.findByText(/无法确认系统是否允许通知，请到系统设置里查看/),
    ).toBeInTheDocument();
    expect(screen.queryByText('系统允许通知。')).toBeNull();
  });

  it('shows all switches on by default and that the system allows', async () => {
    render(sinkWith('granted'));
    expect(await screen.findByText('系统允许通知。')).toBeInTheDocument();
    for (const name of [
      '允许通知',
      'Ello 主动发来的消息',
      '你在 App 里问的事有了回答',
      '外壳状态变成需要注意',
      '有新的审批在等你回答',
    ])
      expect(screen.getByRole('checkbox', { name })).toBeChecked();
  });

  it('saves a switch locally, and the master switch disables the four', async () => {
    const user = userEvent.setup();
    render(sinkWith('granted'));
    await user.click(
      await screen.findByRole('checkbox', {
        name: '你在 App 里问的事有了回答',
      }),
    );
    expect(getPrefsState().notifications.answer).toBe(false);

    await user.click(screen.getByRole('checkbox', { name: '允许通知' }));
    expect(getPrefsState().notifications.enabled).toBe(false);
    expect(
      screen.getByRole('checkbox', { name: 'Ello 主动发来的消息' }),
    ).toBeDisabled();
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
    expect(
      await screen.findByText(/记在这台设备的本地设置/),
    ).toBeInTheDocument();
    expect(screen.getByText(/由浏览器\s*决定/)).toBeInTheDocument();
  });
});
