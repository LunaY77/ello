import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { toast } from 'sonner';
import { describe, expect, it, vi } from 'vitest';

import { timerConflictText } from '../model/labels';

import { ActivityView } from './ActivityView';

import type { ActivityTab } from '@/config/paths';
import type { Timer } from '@/lib/api';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

vi.mock('sonner', () => ({
  toast: Object.assign(vi.fn(), { error: vi.fn() }),
}));

function open(backend: FakeBackend, tab: ActivityTab) {
  return renderWithProviders(<ActivityView tab={tab} />, {
    route: `/activity/${tab}`,
    shell: createTestShell(backend),
  });
}

describe('runs', () => {
  it('shows a running run and a failed one with its error', async () => {
    const backend = new FakeBackend();
    const busy = backend.createSession({ title: '整理待办' });
    const broken = backend.createSession({ title: '写周报' });
    backend.startRun(busy.id);
    backend.deliverEvent(busy.id, 'owner.message', '整理一下');
    backend.startRun(broken.id);
    backend.endRun(broken.id, 'failed', {
      code: 'M1001',
      message: '模型配置不可用',
    });
    open(backend, 'runs');
    const running = await screen.findByRole('region', { name: '进行中的任务' });
    expect(within(running).getByText('整理待办')).toBeInTheDocument();
    expect(within(running).getByText('你的消息')).toBeInTheDocument();
    const recent = screen.getByRole('region', { name: '最近' });
    expect(within(recent).getByText('失败')).toBeInTheDocument();
    expect(within(recent).getByText('模型配置不可用')).toBeInTheDocument();
    expect(within(running).getByRole('link')).toHaveAttribute(
      'href',
      `/s/${busy.id}`,
    );
  });

  it('shows the empty state', async () => {
    open(new FakeBackend(), 'runs');
    expect(await screen.findByText(/当前没有运行中的任务/)).toBeInTheDocument();
  });

  it('shows the error with a retry', async () => {
    const backend = new FakeBackend();
    backend.failNext((request) => request.path === '/v1/runs', {
      status: 500,
      code: 'A0001',
    });
    const user = userEvent.setup();
    open(backend, 'runs');
    expect(await screen.findByRole('alert')).toHaveTextContent('读取任务失败');
    await user.click(screen.getByRole('button', { name: '重试' }));
    expect(await screen.findByText(/当前没有运行中的任务/)).toBeInTheDocument();
  });

  it('cancels a running run only after confirming', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '整理待办' });
    backend.startRun(session.id);
    const user = userEvent.setup();
    open(backend, 'runs');
    await user.click(
      await screen.findByRole('button', { name: '取消任务：整理待办' }),
    );
    const dialog = await screen.findByRole('dialog');
    expect(backend.runs()[0]?.status).toBe('running');
    await user.click(
      within(dialog).getByRole('button', { name: '取消本次执行' }),
    );
    await waitFor(() => {
      expect(backend.runs()[0]?.status).toBe('cancelled');
    });
    expect(await screen.findByText('已取消')).toBeInTheDocument();
  });

  it('says why when the run already ended', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '整理待办' });
    backend.startRun(session.id);
    const user = userEvent.setup();
    open(backend, 'runs');
    await user.click(
      await screen.findByRole('button', { name: '取消任务：整理待办' }),
    );
    backend.failNext((request) => request.path.endsWith('/cancel'), {
      status: 409,
      code: 'A0006',
    });
    await user.click(
      within(await screen.findByRole('dialog')).getByRole('button', {
        name: '取消本次执行',
      }),
    );
    await waitFor(() => {
      expect(toast.error).toHaveBeenCalledWith(
        expect.stringContaining('该任务已经结束了'),
      );
    });
  });
});

describe('timers', () => {
  it('splits followups and schedules, with a readable schedule', async () => {
    const backend = new FakeBackend();
    backend.createTimer({ kind: 'followup' });
    backend.createTimer({ kind: 'schedule' });
    open(backend, 'timers');
    const followups = await screen.findByRole('region', { name: '单次提醒' });
    expect(within(followups).getByText('提醒我喝水')).toBeInTheDocument();
    expect(within(followups).getByText('一次性')).toBeInTheDocument();
    const schedules = screen.getByRole('region', { name: '周期日程' });
    expect(within(schedules).getByText('早间简报')).toBeInTheDocument();
    expect(within(schedules).getByText('每天 09:00')).toBeInTheDocument();
    expect(within(schedules).getByText(/下次/)).toBeInTheDocument();
  });

  it('shows the empty state with an example', async () => {
    open(new FakeBackend(), 'timers');
    expect(await screen.findByText(/对 Ello 说一句就行/)).toBeInTheDocument();
  });

  it('shows the error with a retry', async () => {
    const backend = new FakeBackend();
    backend.failNext((request) => request.path === '/v1/timers', {
      status: 500,
      code: 'A0001',
    });
    const user = userEvent.setup();
    open(backend, 'timers');
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '读取定时器失败',
    );
    await user.click(screen.getByRole('button', { name: '重试' }));
    expect(await screen.findByText(/对 Ello 说一句就行/)).toBeInTheDocument();
  });

  it('pauses and resumes a timer', async () => {
    const backend = new FakeBackend();
    const timer = backend.createTimer({ kind: 'followup' });
    const user = userEvent.setup();
    open(backend, 'timers');
    await user.click(
      await screen.findByRole('button', { name: '暂停：提醒我喝水' }),
    );
    expect(await screen.findByText('已暂停')).toBeInTheDocument();
    expect(backend.timer(timer.id)?.status).toBe('paused');
    await user.click(screen.getByRole('button', { name: '恢复：提醒我喝水' }));
    await waitFor(() => {
      expect(backend.timer(timer.id)?.status).toBe('active');
    });
    expect(await screen.findByText(/下次/)).toBeInTheDocument();
  });

  it('deletes a timer after confirming', async () => {
    const backend = new FakeBackend();
    const timer = backend.createTimer({ kind: 'followup' });
    const user = userEvent.setup();
    open(backend, 'timers');
    await user.click(
      await screen.findByRole('button', { name: '删除：提醒我喝水' }),
    );
    await user.click(
      within(await screen.findByRole('dialog')).getByRole('button', {
        name: '删除',
      }),
    );
    await waitFor(() => {
      expect(backend.timer(timer.id)?.status).toBe('cancelled');
    });
    // 取消的折起来，点开才看得到。
    expect(screen.queryByText('提醒我喝水')).toBeNull();
    await user.click(
      await screen.findByRole('button', { name: /已完成和已取消/ }),
    );
    expect(await screen.findByText('提醒我喝水')).toBeInTheDocument();
  });

  it('marks a system timer and gives it no delete button', async () => {
    const backend = new FakeBackend();
    backend.createTimer({ created_by: 'system', name: '整理记忆' });
    open(backend, 'timers');
    expect(await screen.findByText('整理记忆')).toBeInTheDocument();
    expect(screen.getByText('系统日程')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /删除/ })).toBeNull();
    expect(screen.getByRole('button', { name: /暂停/ })).toBeInTheDocument();
  });

  it('shows a live system schedule behind more than 200 ended timers, and pages the history', async () => {
    const backend = new FakeBackend();
    backend.createTimer({
      id: 1,
      created_by: 'system',
      name: '整理记忆',
      cron: '0 4 * * *',
    });
    for (let id = 2; id <= 251; id++)
      backend.createTimer({
        id,
        kind: 'followup',
        status: 'done',
        prompt: `旧提醒 ${id}`,
      });
    const user = userEvent.setup();
    open(backend, 'timers');
    expect(await screen.findByText('整理记忆')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '暂停：整理记忆' }));
    await waitFor(() => {
      expect(backend.timer(1)?.status).toBe('paused');
    });
    expect(screen.queryByText('旧提醒 251')).toBeNull();
    await user.click(screen.getByRole('button', { name: /已完成和已取消/ }));
    expect(await screen.findByText('旧提醒 251')).toBeInTheDocument();
    expect(screen.queryByText('旧提醒 2')).toBeNull();
    const more = screen.getByRole('button', { name: '加载更多' });
    await user.click(more);
    expect(await screen.findByText('旧提醒 201')).toBeInTheDocument();
  });

  it('says why a delete was refused and brings the list back to the real state', async () => {
    const backend = new FakeBackend();
    const timer = backend.createTimer({ kind: 'followup' });
    const user = userEvent.setup();
    open(backend, 'timers');
    await screen.findByText('提醒我喝水');
    // 服务那边已经触发并结束了这条单次提醒，界面还没来得及重读。
    const hold = backend.hold(
      (request) => request.method === 'GET' && request.path === '/v1/timers',
    );
    backend.fireTimer(timer.id);
    await user.click(screen.getByRole('button', { name: '删除：提醒我喝水' }));
    await user.click(
      within(await screen.findByRole('dialog')).getByRole('button', {
        name: '删除',
      }),
    );
    hold.release();
    await waitFor(() => {
      expect(toast.error).toHaveBeenCalledWith(
        expect.stringContaining('这条单次提醒已经结束了'),
      );
    });
    await waitFor(() => {
      expect(screen.queryByRole('region', { name: '单次提醒' })).toBeNull();
    });
    // 409 之后确认框已经关闭，原因只在提示里说。
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('shows an owner-made schedule called dream as dream, and a system one as 整理记忆', async () => {
    const backend = new FakeBackend();
    backend.createTimer({ created_by: 'agent', name: 'dream' });
    backend.createTimer({ created_by: 'system', name: 'dream' });
    backend.createTimer({ created_by: 'agent', name: 'constructor' });
    open(backend, 'timers');
    expect(await screen.findByText('整理记忆')).toBeInTheDocument();
    expect(screen.getByText('dream')).toBeInTheDocument();
    expect(screen.getByText('constructor')).toBeInTheDocument();
  });

  it('explains why a system schedule cannot be deleted', () => {
    const system = { created_by: 'system', kind: 'schedule' } as Timer;
    expect(timerConflictText('delete', system, system)).toBe(
      '这是系统的日程，不能删除，可以暂停。',
    );
    // 其余操作被拒绝时的说明里不会把系统日程说成别的原因。
    expect(timerConflictText('delete', system, undefined)).toBe(
      '这是系统的日程，不能删除，可以暂停。',
    );
    expect(timerConflictText('delete', system, system)).not.toContain(
      '现在不能这样操作',
    );
    const paused = { ...system, status: 'paused' } as Timer;
    expect(timerConflictText('pause', system, paused)).toMatch(/已经是暂停/);
    expect(timerConflictText('pause', system, undefined)).toMatch(
      /日程已经结束/,
    );
  });

  it('folds done timers and lists the sessions a schedule produced', async () => {
    const backend = new FakeBackend();
    const done = backend.createTimer({ kind: 'followup' });
    backend.fireTimer(done.id);
    const schedule = backend.createTimer();
    backend.fireTimer(schedule.id);
    const user = userEvent.setup();
    open(backend, 'timers');
    expect(await screen.findByText('早间简报')).toBeInTheDocument();
    expect(screen.queryByText('提醒我喝水')).toBeNull();
    await user.click(screen.getByRole('button', { name: '它产生的会话' }));
    expect(
      await screen.findByRole('link', { name: /早间简报 · 2026-11-24/ }),
    ).toBeInTheDocument();
  });
});

describe('messages', () => {
  it('lists proactive messages with channel and status', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '早间简报' });
    backend.addOutbox({ session_id: session.id, channel: 'feishu' });
    backend.addOutbox({
      session_id: session.id,
      status: 'pending',
      text: '晚点再告诉你',
      not_before: new Date(Date.now() + 3_600_000).toISOString(),
    });
    open(backend, 'messages');
    expect(
      await screen.findByText('早上好，今天有两封需要回复的邮件。'),
    ).toBeInTheDocument();
    expect(screen.getByText(/飞书 · 已发出/)).toBeInTheDocument();
    expect(screen.getByText(/顺延到/)).toBeInTheDocument();
    const links = await screen.findAllByRole('link', { name: '早间简报' });
    expect(links[0]).toHaveAttribute('href', `/s/${session.id}`);
  });

  it('shows the empty state', async () => {
    open(new FakeBackend(), 'messages');
    expect(await screen.findByText(/还没有主动找过你/)).toBeInTheDocument();
    expect(screen.queryByText('待确认')).toBeNull();
  });

  it('shows the error with a retry', async () => {
    const backend = new FakeBackend();
    backend.failNext(
      (request) => request.path === '/v1/outbox' && request.query.has('kind'),
      { status: 500, code: 'A0001' },
    );
    const user = userEvent.setup();
    open(backend, 'messages');
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '读取主动消息失败',
    );
    await user.click(screen.getByRole('button', { name: '重试' }));
    expect(await screen.findByText(/还没有主动找过你/)).toBeInTheDocument();
  });

  it('asks the owner to check Feishu and resolves an uncertain delivery', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '早间简报' });
    const row = backend.addOutbox({
      session_id: session.id,
      channel: 'feishu',
      status: 'uncertain',
      parts: [{ status: 'sent' }, { status: 'uncertain' }],
    });
    const user = userEvent.setup();
    open(backend, 'messages');
    const attention = await screen.findByRole('region', {
      name: '待确认',
    });
    expect(
      within(attention).getByText(/第 2 段（共 2 段）/),
    ).toBeInTheDocument();
    expect(
      within(attention).getByText(/请先在飞书中确认是否收到/),
    ).toBeInTheDocument();
    await user.click(
      within(attention).getByRole('button', { name: '确认已送达' }),
    );
    await waitFor(() => {
      expect(backend.outboxRow(row.id)?.status).toBe('sent');
    });
    await waitFor(() => {
      expect(screen.queryByRole('region', { name: '待确认' })).toBeNull();
    });
  });

  it('says so when the delivery was already settled elsewhere', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const row = backend.addOutbox({
      session_id: session.id,
      status: 'uncertain',
    });
    const user = userEvent.setup();
    open(backend, 'messages');
    const button = await screen.findByRole('button', { name: '确认已送达' });
    const hold = backend.hold(
      (request) => request.method === 'GET' && request.path === '/v1/outbox',
    );
    // 在飞书那边核对掉了：服务已经不是 uncertain。
    await backend.fetch(`http://127.0.0.1/v1/outbox/${row.id}/resolve`, {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${backend.token}`,
        'Content-Type': 'application/json',
      },
      body: JSON.stringify({ action: 'mark_sent' }),
    });
    await user.click(button);
    hold.release();
    await waitFor(() => {
      expect(toast.error).toHaveBeenCalledWith(
        expect.stringContaining('已经处理过了'),
      );
    });
  });

  it('resends an uncertain delivery', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const row = backend.addOutbox({
      session_id: session.id,
      status: 'uncertain',
    });
    const user = userEvent.setup();
    open(backend, 'messages');
    await user.click(await screen.findByRole('button', { name: '重新发送' }));
    await waitFor(() => {
      expect(backend.outboxRow(row.id)?.status).toBe('pending');
    });
  });

  it('shows why a dead delivery failed', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    backend.addOutbox({
      session_id: session.id,
      status: 'dead',
      error: '飞书返回 429',
    });
    open(backend, 'messages');
    const attention = await screen.findByRole('region', {
      name: '待确认',
    });
    expect(within(attention).getByText('飞书返回 429')).toBeInTheDocument();
    expect(within(attention).queryByRole('button')).toBeNull();
  });
});
