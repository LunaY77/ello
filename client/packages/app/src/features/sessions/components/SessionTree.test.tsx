import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { Sidebar } from './Sidebar';

import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function render(backend: FakeBackend, route = '/') {
  return renderWithProviders(<Sidebar footer={null} />, {
    route,
    shell: createTestShell(backend),
  });
}

/** 一个父会话，交出一件任务；`done` 时子会话已经做完、父会话也答完了。 */
function delegation(backend: FakeBackend, done: boolean) {
  const parent = backend.createSession({ title: '整理 PDF' });
  backend.startRun(parent.id);
  const child = backend.delegate(parent.id, {
    agent: 'coder',
    task: '按月份归档 inbox 里的 PDF',
  });
  backend.endRun(parent.id);
  if (done) {
    backend.finishDelegation(child, 'completed', '归档好了');
    backend.endRun(parent.id);
  }
  return { parent: parent.id, child };
}

describe('Sidebar child sessions', () => {
  it('hangs a running child under its parent, open, with agent, task and status', async () => {
    const backend = new FakeBackend({ now: () => new Date() });
    delegation(backend, false);
    render(backend);
    const group = await screen.findByRole('group', {
      name: '整理 PDF及委派的任务',
    });
    const child = await within(group).findByRole('link', {
      name: 'coder：按月份归档 inbox 里的 PDF，运行中',
    });
    expect(child).toHaveTextContent('coder');
    // 父会话自己没在跑，但有委派的任务在跑：一个不抢眼的标记，读屏读得出来。
    expect(within(group).getByText('1 个委派的任务在运行')).toBeInTheDocument();
    // 子会话不出现在按日期的平铺列表里。
    expect(
      screen.getAllByText('按月份归档 inbox 里的 PDF', { exact: false }),
    ).toHaveLength(1);
  });

  it('keeps finished children folded, and opens them on demand', async () => {
    const backend = new FakeBackend({ now: () => new Date() });
    delegation(backend, true);
    const user = userEvent.setup();
    render(backend);
    const toggle = await screen.findByRole('button', {
      name: '展开委派的任务',
    });
    expect(screen.queryByRole('list', { name: '委派的任务' })).toBeNull();
    await user.click(toggle);
    const list = screen.getByRole('list', { name: '委派的任务' });
    expect(
      await within(list).findByRole('link', { name: /，完成$/ }),
    ).toBeInTheDocument();
    expect(screen.queryByText('1 个委派的任务在运行')).toBeNull();
  });

  it('opens the parent when the child being watched is under it', async () => {
    const backend = new FakeBackend({ now: () => new Date() });
    const { child } = delegation(backend, true);
    render(backend, `/s/${child}`);
    const link = await screen.findByRole('link', { name: /，完成$/ });
    expect(link).toHaveAttribute('aria-current', 'page');
  });

  it('follows a child through to cancelled', async () => {
    const backend = new FakeBackend({ now: () => new Date() });
    const { child } = delegation(backend, false);
    render(backend);
    await screen.findByRole('link', { name: /，运行中$/ });
    backend.finishDelegation(child, 'cancelled');
    // 没有在跑的了：按默认折起，标记也去掉。
    const toggle = await screen.findByRole('button', {
      name: '展开委派的任务',
    });
    expect(screen.queryByText('1 个委派的任务在运行')).toBeNull();
    await userEvent.setup().click(toggle);
    expect(
      await screen.findByRole('link', { name: /，已取消$/ }),
    ).toBeInTheDocument();
  });

  it('shows a queued delegation that was cancelled as cancelled without reading parent records', async () => {
    const backend = new FakeBackend({ now: () => new Date() });
    const parent = backend.createSession({ title: '一堆事' });
    backend.startRun(parent.id);
    const queued = backend.delegate(parent.id, {
      agent: 'coder',
      task: '排在后面的事',
      queuedBehind: 1,
    });
    backend.endRun(parent.id);
    const user = userEvent.setup();
    render(backend);
    await user.click(
      await screen.findByRole('button', { name: '展开委派的任务' }),
    );
    await screen.findByRole('link', { name: /排在后面的事，等待开始$/ });
    // 撤销时外壳将子会话的 last_run_status 置为 cancelled 并通知会话变更。
    backend.startRun(parent.id);
    backend.cancelDelegation(parent.id, queued);
    expect(
      await screen.findByRole('link', { name: /排在后面的事，已取消$/ }),
    ).toBeInTheDocument();
  });

  it('shows cancelled for an unrun child with last_run_status cancelled without fetching parent records even past 1000 records', async () => {
    const backend = new FakeBackend({ now: () => new Date() });
    const parent = backend.createSession({ title: '一堆事' });
    backend.startRun(parent.id);
    const queued = backend.delegate(parent.id, {
      agent: 'coder',
      task: '排在后面的事',
      queuedBehind: 1,
    });
    backend.cancelDelegation(parent.id, queued);
    // 父会话已有超过 1000 条记录，旧的翻页上限触不到回执，但子会话自带 last_run_status: 'cancelled'。
    for (let index = 0; index < 1050; index++)
      backend.appendItem(parent.id, {
        type: 'message',
        role: 'assistant',
        content: [{ type: 'output_text', text: `第 ${index} 句` }],
      });
    backend.endRun(parent.id);
    const user = userEvent.setup();
    render(backend);
    await user.click(
      await screen.findByRole('button', { name: '展开委派的任务' }),
    );
    expect(
      await screen.findByRole('link', { name: /排在后面的事，已取消$/ }),
    ).toBeInTheDocument();
    expect(
      backend.requests.filter(
        (request) => request.path === `/v1/sessions/${parent.id}/records`,
      ),
    ).toHaveLength(0);
  });

  it('lists a new delegation when the parent says it has one more child', async () => {
    const backend = new FakeBackend({ now: () => new Date() });
    const { parent } = delegation(backend, false);
    render(backend);
    await screen.findByRole('link', { name: /按月份归档/ });
    backend.startRun(parent);
    backend.delegate(parent, { agent: 'coder', task: '再查一下发票' });
    expect(
      await screen.findByRole('link', { name: /再查一下发票/ }),
    ).toBeInTheDocument();
  });

  it('shows a failure to read the children with a retry', async () => {
    const backend = new FakeBackend({ now: () => new Date() });
    const { parent } = delegation(backend, false);
    backend.failNext(
      (request) =>
        request.path === '/v1/sessions' &&
        request.query.get('parent') === parent,
      { status: 500, code: 'A0001' },
    );
    const user = userEvent.setup();
    render(backend);
    // 读不到子会话时不知道有没有在跑的：默认折着，主人展开后看到原因。
    await user.click(
      await screen.findByRole('button', { name: '展开委派的任务' }),
    );
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '读取委派的任务失败',
    );
    await user.click(screen.getByRole('button', { name: '重试' }));
    await waitFor(() =>
      expect(
        screen.getByRole('link', { name: /按月份归档/ }),
      ).toBeInTheDocument(),
    );
  });
});
