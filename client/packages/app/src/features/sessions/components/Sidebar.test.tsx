import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { Sidebar } from './Sidebar';

import { SessionView } from '@/features/session';
import { useRoute } from '@/lib/navigation';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('Sidebar', () => {
  it('folds the sessions of a schedule into one group, closed by default', async () => {
    const backend = new FakeBackend({ now: () => new Date() });
    const timer = backend.createTimer();
    backend.fireTimer(timer.id);
    const run0 = backend.runs()[0];
    if (!run0) throw new Error('missing run 0');
    backend.endRun(run0.session_id);
    backend.fireTimer(timer.id);
    const run1 = backend.runs()[1];
    if (!run1) throw new Error('missing run 1');
    backend.endRun(run1.session_id);
    const user = userEvent.setup();
    renderWithProviders(<Sidebar footer={null} />, {
      shell: createTestShell(backend),
    });
    const group = await screen.findByRole('group', { name: '早间简报' });
    const toggle = within(group).getByRole('button', { expanded: false });
    expect(toggle).toHaveTextContent('2');
    expect(within(group).queryByRole('link')).toBeNull();
    await user.click(toggle);
    expect(within(group).getAllByRole('link')).toHaveLength(2);
  });

  it('names the system dream schedule 整理记忆 but leaves an owner-made one called dream', async () => {
    const backend = new FakeBackend({ now: () => new Date() });
    const system = backend.createTimer({ created_by: 'system', name: 'dream' });
    const owner = backend.createTimer({ created_by: 'agent', name: 'dream' });
    const odd = backend.createTimer({
      created_by: 'agent',
      name: 'constructor',
    });
    for (const timer of [system, owner, odd]) {
      backend.fireTimer(timer.id);
      const lastRun = backend.runs().at(-1);
      if (!lastRun) throw new Error('missing lastRun');
      backend.endRun(lastRun.session_id);
    }
    renderWithProviders(<Sidebar footer={null} />, {
      shell: createTestShell(backend),
    });
    const nav = await screen.findByRole('navigation', { name: '会话' });
    const schedules = await within(nav).findByRole('region', { name: '日程' });
    expect(
      await within(schedules).findByRole('group', { name: '整理记忆' }),
    ).toBeInTheDocument();
    expect(
      within(schedules).getByRole('group', { name: 'dream' }),
    ).toBeInTheDocument();
    expect(
      within(schedules).getByRole('group', { name: 'constructor' }),
    ).toBeInTheDocument();
    expect(within(schedules).getAllByRole('group')).toHaveLength(3);
  });

  it('does not read the timers again when a schedule session is opened from the sidebar', async () => {
    const backend = new FakeBackend({ now: () => new Date() });
    const timer = backend.createTimer({ created_by: 'system', name: 'dream' });
    backend.fireTimer(timer.id);
    const run = backend.runs()[0];
    if (!run) throw new Error('missing run');
    backend.endRun(run.session_id);
    const user = userEvent.setup();
    // 点侧栏里的日程链接换了路由，路由对应的会话页挂上，会话头部也订阅定时器。
    function Page() {
      const route = useRoute();
      return route?.sessionId ? (
        <SessionView sessionId={route.sessionId} />
      ) : null;
    }
    const test = createTestShell(backend);
    renderWithProviders(
      <>
        <Sidebar footer={null} />
        <Page />
      </>,
      { shell: test },
    );
    const group = await screen.findByRole('group', { name: '整理记忆' });
    const isTimers = (request: { method: string; path: string }) =>
      request.method === 'GET' && request.path === '/v1/timers';
    await waitFor(() => {
      expect(backend.requests.filter(isTimers).length).toBeGreaterThan(0);
    });
    const reads = backend.requests.filter(isTimers).length;

    await user.click(within(group).getByRole('button', { expanded: false }));
    await user.click(within(group).getByRole('link'));
    expect(
      await screen.findByRole('heading', { level: 1 }),
    ).toBeInTheDocument();
    expect(backend.requests.filter(isTimers)).toHaveLength(reads);
  });

  it('lists top-level sessions, running first, without child sessions', async () => {
    const backend = new FakeBackend({ now: () => new Date() });
    const idle = backend.createSession({ title: '整理笔记' });
    const busy = backend.createSession({ title: '查报销' });
    backend.createSession({
      title: '子会话',
      parent_id: busy.id,
      parent_call_id: 'c1',
      agent: 'worker',
    });
    backend.startRun(busy.id);
    backend.createSession({
      title: '每日简报',
      timer_id: 1,
      timer_name: '每日简报',
    });
    // 让 idle 比 busy 更新，以确认“运行中”排在最前不靠时间。
    backend.setTitle(idle.id, '整理笔记');
    renderWithProviders(<Sidebar footer={null} />, {
      shell: createTestShell(backend),
    });
    const nav = screen.getByRole('navigation', { name: '会话' });
    const running = await within(nav).findByRole('region', { name: '运行中' });
    expect(within(running).getByText('查报销')).toBeInTheDocument();
    const today = within(nav).getByRole('region', { name: '今天' });
    expect(within(today).getByText('整理笔记')).toBeInTheDocument();
    // 日程的会话不混在按日期的分段里，折在“日程”下面。
    expect(within(today).queryByText('每日简报')).toBeNull();
    const schedules = within(nav).getByRole('region', { name: '日程' });
    expect(within(schedules).getByText('每日简报')).toBeInTheDocument();
    expect(within(nav).queryByText('子会话')).toBeNull();
  });

  it('shows the empty state', async () => {
    renderWithProviders(<Sidebar footer={null} />);
    expect(
      await screen.findByText(
        '还没有会话。发一句话开始，或者在飞书上找 Ello。',
      ),
    ).toBeInTheDocument();
  });

  it('shows a read failure with a retry', async () => {
    const backend = new FakeBackend();
    backend.createSession({ title: '会话一' });
    backend.failNext((request) => request.path === '/v1/sessions', {
      status: 500,
      code: 'B0001',
    });
    const { shell } = renderWithProviders(<Sidebar footer={null} />, {
      shell: createTestShell(backend),
    });
    expect(await screen.findByRole('alert')).toHaveTextContent('读取会话失败');
    screen.getByRole('button', { name: '重试' }).click();
    expect(await screen.findByText('会话一')).toBeInTheDocument();
    expect(shell.backend.requests.length).toBeGreaterThan(0);
  });

  it('picks up a session created elsewhere through the long poll', async () => {
    const backend = new FakeBackend();
    backend.createSession({ title: '会话一' });
    renderWithProviders(<Sidebar footer={null} />, {
      shell: createTestShell(backend),
    });
    await screen.findByText('会话一');
    await waitFor(() => {
      expect(backend.pollsWaiting).toBe(1);
    });
    backend.createSession({ title: '飞书上新开的' });
    expect(await screen.findByText('飞书上新开的')).toBeInTheDocument();
  });
});
