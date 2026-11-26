import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useEffect } from 'react';
import { Route, Routes, useNavigate, useParams } from 'react-router';
import { toast } from 'sonner';
import { describe, expect, it, vi } from 'vitest';

import { SessionView } from './SessionView';

import { registerNavigator } from '@/lib/navigation';
import { CLAUDE_CODE_SAMPLE } from '@/testing/claude-code-sample';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

vi.mock('sonner', () => ({
  toast: Object.assign(vi.fn(), { error: vi.fn() }),
}));

function SessionRoute() {
  const { sessionId } = useParams();
  if (!sessionId) throw new Error('missing sessionId param');
  return <SessionView key={sessionId} sessionId={sessionId} />;
}

function Routed() {
  const go = useNavigate();
  useEffect(
    () => registerNavigator((to, options) => void go(to, options)),
    [go],
  );
  return (
    <Routes>
      <Route path="/s/:sessionId" element={<SessionRoute />} />
    </Routes>
  );
}

function open(backend: FakeBackend, id: string) {
  return renderWithProviders(<Routed />, {
    route: `/s/${id}`,
    shell: createTestShell(backend),
  });
}

function delegated(backend: FakeBackend, agent = 'coder') {
  const parent = backend.createSession({ title: '整理 PDF' });
  backend.startRun(parent.id);
  const child = backend.delegate(parent.id, {
    agent,
    task: '按月份归档 inbox 里的 PDF\n不要删原文件',
  });
  backend.endRun(parent.id);
  return { parent: parent.id, child };
}

describe('delegation in the parent conversation', () => {
  it('shows the delegate call as a card with live status and the agent description, linking to the child', async () => {
    const backend = new FakeBackend();
    const { parent, child } = delegated(backend);
    open(backend, parent);
    const card = await screen.findByRole('link', {
      name: '交给 coder：按月份归档 inbox 里的 PDF，打开看过程',
    });
    expect(card).toHaveAttribute('href', `/s/${child}`);
    // 不当成普通的工具调用。
    expect(screen.queryByRole('button', { name: /^delegate/ })).toBeNull();
    await within(card).findByText('运行中');
    expect(
      await within(card).findByText(/Coding agent that investigates/),
    ).toBeInTheDocument();

    backend.finishDelegation(child, 'completed', '归档好了，共 12 个。');
    await within(card).findByText('完成');
    const receipt = await screen.findByRole('region', {
      name: 'coder 做完了',
    });
    expect(within(receipt).getByText('归档好了，共 12 个。')).toBeVisible();
    expect(
      within(receipt).getByRole('link', { name: /查看过程/ }),
    ).toHaveAttribute('href', `/s/${child}`);
  });

  it('folds a continuation into the same card', async () => {
    const backend = new FakeBackend();
    const { parent, child } = delegated(backend);
    backend.finishDelegation(child, 'completed', '好了');
    backend.endRun(parent);
    backend.startRun(parent);
    backend.delegate(parent, {
      agent: 'coder',
      task: '再把文件改个名',
      continueSession: child,
    });
    open(backend, parent);
    const cards = await screen.findAllByRole('link', { name: /^交给 coder/ });
    expect(cards).toHaveLength(1);
    const firstCard = cards[0];
    if (!firstCard) throw new Error('missing card');
    expect(within(firstCard).getByText('再把文件改个名')).toBeInTheDocument();
    // 续接的一轮还没有结果：卡片不沿用上一轮的“完成”。
    await within(firstCard).findByText('运行中');
    expect(
      screen.getByRole('link', { name: /接着交给 coder/ }),
    ).toHaveAttribute('href', `/s/${child}`);
  });

  it('marks a continuation the shell rejected as failed with its reason, keeping earlier rounds', async () => {
    const backend = new FakeBackend();
    const { parent, child } = delegated(backend);
    backend.finishDelegation(child, 'completed', '好了');
    backend.endRun(parent);
    backend.startRun(parent);
    expect(
      backend.tryDelegate(parent, {
        agent: 'coder',
        task: '去别的目录再做一遍',
        continueSession: child,
        cwd: '/nope',
      }),
    ).toBeNull();
    backend.endRun(parent);
    open(backend, parent);
    const card = await screen.findByRole('link', { name: /^交给 coder/ });
    // 第一轮的结果不受影响，被拒绝的一轮是失败，写着外壳的原因。
    expect(within(card).getByText('完成')).toBeInTheDocument();
    const round = within(card).getByRole('listitem');
    expect(within(round).getByText('失败')).toBeInTheDocument();
    expect(
      within(round).getByText('没能交出去：执行目录不存在或不在授权目录内'),
    ).toBeInTheDocument();
    expect(within(card).queryByText('等待开始')).toBeNull();
    // 父会话里那一行也写原因，不链到子会话。
    expect(screen.queryByRole('link', { name: /接着交给 coder/ })).toBeNull();
    expect(
      screen.getAllByText('没能交出去：执行目录不存在或不在授权目录内'),
    ).toHaveLength(2);
  });

  it('marks a continuation with the wrong agent as failed', async () => {
    const backend = new FakeBackend();
    const { parent, child } = delegated(backend);
    backend.finishDelegation(child, 'completed', '好了');
    backend.endRun(parent);
    backend.startRun(parent);
    backend.tryDelegate(parent, {
      agent: 'claude-coder',
      task: '换个 Agent 接着做',
      continueSession: child,
    });
    backend.endRun(parent);
    open(backend, parent);
    const card = await screen.findByRole('link', { name: /^交给 coder/ });
    const round = within(card).getByRole('listitem');
    expect(within(round).getByText('失败')).toBeInTheDocument();
    expect(
      within(round).getByText('没能交出去：续接的 Agent 不符'),
    ).toBeInTheDocument();
    expect(within(card).getByText('完成')).toBeInTheDocument();
  });

  it('shows queueing from queued_behind until the child starts', async () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    const child = backend.delegate(parent.id, {
      agent: 'coder',
      task: '慢慢来',
      queuedBehind: 2,
    });
    open(backend, parent.id);
    const card = await screen.findByRole('link', {
      name: /交给 coder：慢慢来/,
    });
    expect(within(card).getByText('排队中')).toBeInTheDocument();
    // 是提交时的数，不是实时的排名：措辞写明“提交时”。
    expect(
      within(card).getByText('同时能做的任务数满了，提交时前面有 2 个任务'),
    ).toBeInTheDocument();
    backend.startQueued(child);
    await within(card).findByText('运行中');
  });

  it('shows a queued delegation withdrawn by Ello as cancelled, with the right words', async () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    const child = backend.delegate(parent.id, {
      agent: 'coder',
      task: '慢慢来',
      queuedBehind: 2,
    });
    backend.cancelDelegation(parent.id, child);
    backend.endRun(parent.id);
    open(backend, parent.id);
    const card = await screen.findByRole('link', {
      name: /交给 coder：慢慢来/,
    });
    expect(within(card).getByText('已取消')).toBeInTheDocument();
    expect(within(card).queryByText(/提交时前面有/)).toBeNull();
    expect(screen.getByText('Ello 撤销了还在排队的任务')).toBeInTheDocument();
    expect(screen.queryByText('Ello 要叫停的任务已经结束了')).toBeNull();
  });

  it('shows a failed delegate call without a link', async () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    backend.appendItem(parent.id, {
      type: 'function_call',
      call_id: 'c1',
      name: 'delegate',
      arguments: JSON.stringify({ agent: 'nobody', task: '做点事' }),
    });
    backend.appendItem(
      parent.id,
      { type: 'function_call_output', call_id: 'c1', output: '没有这个 Agent' },
      { outcome: 'failed' },
    );
    open(backend, parent.id);
    const card = await screen.findByRole('region', {
      name: '交给 nobody：做点事',
    });
    expect(within(card).getByText(/没能交出去：没有这个 Agent/)).toBeVisible();
  });

  it('expands a long receipt', async () => {
    const backend = new FakeBackend();
    const { parent, child } = delegated(backend);
    const long = Array.from({ length: 8 }, (_, i) => `第 ${i + 1} 行`).join(
      '\n',
    );
    backend.finishDelegation(child, 'failed', null, long);
    const user = userEvent.setup();
    open(backend, parent);
    const receipt = await screen.findByRole('region', {
      name: 'coder 没做成',
    });
    const more = within(receipt).getByRole('button', { name: '展开全文' });
    await user.click(more);
    expect(more).toHaveAttribute('aria-expanded', 'true');
  });
});

describe('child session view', () => {
  it('shows a breadcrumb, agent, harness, boundary and the task, and no composer', async () => {
    const backend = new FakeBackend();
    const { child } = delegated(backend);
    open(backend, child);
    const crumbs = await screen.findByRole('navigation', { name: '位置' });
    expect(
      await within(crumbs).findByRole('link', { name: '整理 PDF' }),
    ).toBeInTheDocument();
    expect(await screen.findByText('只在工作目录内')).toBeInTheDocument();
    expect(screen.getByText('原生')).toBeInTheDocument();
    expect(
      await screen.findByRole('region', { name: 'Ello 交代的任务' }),
    ).toBeInTheDocument();
    expect(screen.queryByRole('textbox', { name: '消息' })).toBeNull();
    expect(
      screen.getByText('这是 Ello 委派出去的任务，要调整请对 Ello 说。'),
    ).toBeInTheDocument();
  });

  it('cancels after a confirmation; the parent gets the cancelled receipt', async () => {
    const backend = new FakeBackend();
    const { parent, child } = delegated(backend);
    const user = userEvent.setup();
    open(backend, child);
    await user.click(await screen.findByRole('button', { name: /^叫停/ }));
    const dialog = screen.getByRole('dialog');
    await user.click(within(dialog).getByRole('button', { name: '叫停' }));
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull();
    });
    expect(
      await screen.findByText('已取消', { selector: 'span' }),
    ).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^叫停/ })).toBeNull();
    const receipt = backend.records(parent).at(-1) as {
      data: { meta: { event?: { payload: { status: string } } } };
    };
    expect(receipt.data.meta.event?.payload.status).toBe('cancelled');
  });

  it('shows a queued delegation that was cancelled as cancelled without reading parent records', async () => {
    const backend = new FakeBackend();
    const parent = backend.createSession({ title: '一堆事' });
    backend.startRun(parent.id);
    const queued = backend.delegate(parent.id, {
      agent: 'coder',
      task: '排在后面的事',
      queuedBehind: 3,
    });
    backend.cancelDelegation(parent.id, queued);
    backend.endRun(parent.id);
    open(backend, queued);
    expect(
      await screen.findByText('已取消', { selector: 'span' }),
    ).toBeInTheDocument();
    expect(screen.queryByText('等待开始')).toBeNull();
    expect(screen.queryByRole('button', { name: /^叫停/ })).toBeNull();
    expect(
      backend.requests.filter(
        (request) => request.path === `/v1/sessions/${parent.id}/records`,
      ),
    ).toHaveLength(0);
  });

  it('says so in plain words when the task already ended', async () => {
    const backend = new FakeBackend();
    const { child } = delegated(backend);
    const user = userEvent.setup();
    open(backend, child);
    await user.click(await screen.findByRole('button', { name: /^叫停/ }));
    // 确认之前它自己做完了。
    backend.finishDelegation(child, 'completed', '好了');
    await user.click(
      within(screen.getByRole('dialog')).getByRole('button', { name: '叫停' }),
    );
    await waitFor(() => {
      expect(toast).toHaveBeenCalledWith('它已经做完了，不用叫停。');
    });
  });

  it('keeps the dialog open with the reason when cancelling fails', async () => {
    const backend = new FakeBackend();
    const { child } = delegated(backend);
    backend.failNext((request) => request.path.endsWith('/cancel'), {
      status: 500,
      code: 'A0001',
    });
    const user = userEvent.setup();
    open(backend, child);
    await user.click(await screen.findByRole('button', { name: /^叫停/ }));
    const dialog = screen.getByRole('dialog');
    await user.click(within(dialog).getByRole('button', { name: '叫停' }));
    expect(await within(dialog).findByRole('alert')).toBeInTheDocument();
  });
});

describe('Claude Code child session', () => {
  it('renders the raw records: task, tool calls with results, the answer, the result', async () => {
    const backend = new FakeBackend();
    const { child } = delegated(backend, 'claude-coder');
    for (const line of CLAUDE_CODE_SAMPLE) backend.appendRaw(child, line);
    backend.appendRaw(child, { type: 'rate_limit_event' });
    backend.finishDelegation(child, 'completed', '好了');
    const user = userEvent.setup();
    open(backend, child);
    const log = await screen.findByRole('log', { name: 'Claude Code 的过程' });
    expect(
      await within(log).findByRole('region', { name: 'Ello 交代的任务' }),
    ).toBeInTheDocument();
    expect(screen.getByText('Claude Code')).toBeInTheDocument();
    const read = await within(log).findByRole('button', { name: /^Read/ });
    expect(read).toHaveTextContent('/private/tmp/a3cc/source.txt');
    await user.click(read);
    expect(within(log).getByRole('group', { name: '结果' })).toHaveTextContent(
      'a3-sample-content',
    );
    expect(
      within(log).getByRole('region', { name: '最终结果' }),
    ).toHaveTextContent('3 轮');
    const other = within(log).getByRole('button', { name: /其他记录/ });
    await user.click(other);
    expect(within(log).getByRole('group', { name: /原文/ })).toHaveTextContent(
      'rate_limit_event',
    );
  });

  it('follows new lines while it runs', async () => {
    const backend = new FakeBackend();
    const { child } = delegated(backend, 'claude-coder');
    open(backend, child);
    const log = await screen.findByRole('log', { name: 'Claude Code 的过程' });
    expect(
      await within(log).findByText('Claude Code 正在启动…'),
    ).toBeInTheDocument();
    for (const line of CLAUDE_CODE_SAMPLE.slice(0, 2))
      backend.appendRaw(child, line);
    const read = await within(log).findByRole('button', { name: /^Read/ });
    expect(within(read).getByText('运行中')).toBeInTheDocument();
    const line2 = CLAUDE_CODE_SAMPLE[2];
    if (!line2) throw new Error('missing CLAUDE_CODE_SAMPLE[2]');
    backend.appendRaw(child, line2);
    await within(read).findByLabelText('完成');
    expect(within(log).getAllByRole('button', { name: /^Read/ })).toHaveLength(
      1,
    );
  });

  it('shows a read failure with a retry', async () => {
    const backend = new FakeBackend();
    const { child } = delegated(backend, 'claude-coder');
    const line0 = CLAUDE_CODE_SAMPLE[0];
    if (!line0) throw new Error('missing CLAUDE_CODE_SAMPLE[0]');
    backend.appendRaw(child, line0);
    backend.failNext((request) => request.path.endsWith('/raw'), {
      status: 500,
      code: 'A0001',
    });
    const user = userEvent.setup();
    open(backend, child);
    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('读取过程失败');
    await user.click(within(alert).getByRole('button', { name: '重试' }));
    expect(await screen.findByText(/Claude Code 开始/)).toBeInTheDocument();
  });
});

describe('a delegation held for approval (ask_tools = ["delegate"])', () => {
  function heldDelegation(backend: FakeBackend) {
    const parent = backend.createSession({ title: '整理 PDF' });
    backend.startRun(parent.id);
    const id = backend.holdDelegate(parent.id, {
      agent: 'coder',
      task: '按月份归档 inbox 里的 PDF',
    });
    backend.endRun(parent.id);
    return { parent: parent.id, id };
  }

  it('asks in the conversation with the agent and the task, and becomes a normal card after allow', async () => {
    const backend = new FakeBackend();
    const { parent, id } = heldDelegation(backend);
    const user = userEvent.setup();
    open(backend, parent);
    const ask = await screen.findByRole('region', { name: `等你批准 #${id}` });
    expect(within(ask).getByText('coder')).toBeInTheDocument();
    expect(
      within(ask).getByText('按月份归档 inbox 里的 PDF'),
    ).toBeInTheDocument();
    expect(screen.queryByText(/没能交出去/)).toBeNull();

    await user.click(within(ask).getByRole('button', { name: `允许 #${id}` }));
    // 执行器还没执行完：沿用审批卡片的状态。
    const row = await screen.findByRole('region', { name: `审批 #${id}` });
    expect(within(row).getByText('已同意，等待执行')).toBeInTheDocument();

    const child = backend.executeHeldDelegation(id);
    if (!child) throw new Error('missing child session');
    const card = await screen.findByRole('link', {
      name: '交给 coder：按月份归档 inbox 里的 PDF，打开看过程',
    });
    expect(card).toHaveAttribute('href', `/s/${child}`);
    await within(card).findByText('运行中');
    expect(screen.queryByText(/没能交出去/)).toBeNull();
    // 审批回执只说同意了，不显示执行结果的 JSON。
    const receipt = await screen.findByRole('region', {
      name: `你同意了 #${id}`,
    });
    expect(receipt).not.toHaveTextContent('child_session_id');

    backend.finishDelegation(child, 'completed', '归档好了');
    await within(card).findByText('完成');
    expect(
      await screen.findByRole('region', { name: 'coder 做完了' }),
    ).toBeInTheDocument();
  });

  it('says it was not handed over when denied, not that it failed', async () => {
    const backend = new FakeBackend();
    const { parent, id } = heldDelegation(backend);
    const user = userEvent.setup();
    open(backend, parent);
    await user.click(
      await screen.findByRole('button', { name: `拒绝 #${id}` }),
    );
    const card = await screen.findByRole('region', {
      name: '交给 coder：按月份归档 inbox 里的 PDF',
    });
    expect(
      within(card).getByText('你没有批准，没有交出去'),
    ).toBeInTheDocument();
    expect(within(card).queryByText('失败')).toBeNull();
    expect(screen.queryByText(/没能交出去：/)).toBeNull();
    expect(screen.queryByRole('link', { name: /^交给 coder/ })).toBeNull();
  });

  it('shows failed with the shell reason when the allowed call is refused at execution', async () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    const id = backend.holdDelegate(parent.id, {
      agent: 'coder',
      task: '去别处做',
      cwd: '/nope',
    });
    backend.approvals.answer(id, true);
    backend.executeHeldDelegation(id);
    open(backend, parent.id);
    const card = await screen.findByRole('region', {
      name: '交给 coder：去别处做',
    });
    expect(within(card).getByText('失败')).toBeInTheDocument();
    expect(
      within(card).getByText(
        '批准后外壳没有执行：执行目录不存在或不在授权目录内',
      ),
    ).toBeInTheDocument();
  });

  it('uses the approval card for an uncertain result', async () => {
    const backend = new FakeBackend();
    const { parent, id } = heldDelegation(backend);
    backend.approvals.answer(id, true);
    backend.approvals.startExecuting(id);
    backend.approvals.crash(id);
    open(backend, parent);
    const row = await screen.findByRole('region', { name: `审批 #${id}` });
    expect(within(row).getByText('结果不确定')).toBeInTheDocument();
  });

  it('still links to the child after a reload', async () => {
    const backend = new FakeBackend();
    const { parent, id } = heldDelegation(backend);
    backend.approvals.answer(id, true, 'feishu');
    const child = backend.executeHeldDelegation(id);
    if (!child) throw new Error('missing child session');
    backend.finishDelegation(child, 'completed', '好了');
    open(backend, parent);
    const card = await screen.findByRole('link', {
      name: '交给 coder：按月份归档 inbox 里的 PDF，打开看过程',
    });
    expect(card).toHaveAttribute('href', `/s/${child}`);
    await within(card).findByText('完成');
  });

  it('asks for a held continuation on its own line and keeps the earlier round', async () => {
    const backend = new FakeBackend();
    const { parent, child } = delegated(backend);
    backend.finishDelegation(child, 'completed', '好了');
    backend.endRun(parent);
    backend.startRun(parent);
    const id = backend.holdDelegate(parent, {
      agent: 'coder',
      task: '再把文件改个名',
      continueSession: child,
    });
    backend.endRun(parent);
    const user = userEvent.setup();
    open(backend, parent);
    const card = await screen.findByRole('link', { name: /^交给 coder/ });
    expect(within(card).getByText('完成')).toBeInTheDocument();
    const round = within(card).getByRole('listitem');
    expect(within(round).getByText('等你批准')).toBeInTheDocument();
    const ask = await screen.findByRole('region', { name: `等你批准 #${id}` });
    await user.click(within(ask).getByRole('button', { name: `允许 #${id}` }));
    await screen.findByRole('region', { name: `审批 #${id}` });
    backend.executeHeldDelegation(id);
    await within(card).findByText('运行中');
    expect(
      await screen.findByRole('link', { name: /接着交给 coder/ }),
    ).toHaveAttribute('href', `/s/${child}`);
    expect(within(round).queryByText('等你批准')).toBeNull();
  });
});

describe('a cancel held for approval', () => {
  function twoTasks(backend: FakeBackend) {
    const parent = backend.createSession({ title: '两件事' });
    backend.startRun(parent.id);
    const running = backend.delegate(parent.id, { agent: 'coder', task: '慢' });
    const queued = backend.delegate(parent.id, {
      agent: 'coder',
      task: '排着',
      queuedBehind: 1,
    });
    return { parent: parent.id, running, queued };
  }

  it('says it withdrew the queued task after it is allowed in the conversation', async () => {
    const backend = new FakeBackend();
    const { parent, queued } = twoTasks(backend);
    const id = backend.holdCancel(parent, queued);
    backend.endRun(parent);
    const user = userEvent.setup();
    open(backend, parent);
    const ask = await screen.findByRole('region', { name: `等你批准 #${id}` });
    expect(within(ask).getByText('取消一个委派的任务')).toBeInTheDocument();
    await user.click(within(ask).getByRole('button', { name: `允许 #${id}` }));
    await screen.findByRole('region', { name: `审批 #${id}` });
    backend.executeHeldDelegation(id);
    expect(
      await screen.findByText('Ello 撤销了还在排队的任务'),
    ).toBeInTheDocument();
    expect(screen.queryByText('Ello 要叫停的任务已经结束了')).toBeNull();
  });

  it('says it did not stop the task, with the reason, when the shell refused to run it', async () => {
    const backend = new FakeBackend();
    const { parent, running } = twoTasks(backend);
    const id = backend.holdCancel(parent, running, {
      extra: { agent: 'coder' },
    });
    backend.approvals.answer(id, true);
    backend.executeHeldDelegation(id);
    backend.endRun(parent);
    open(backend, parent);
    expect(
      await screen.findByText('Ello 没有叫停成：取消需要 session_id'),
    ).toBeInTheDocument();
    expect(screen.queryByText('Ello 要叫停的任务已经结束了')).toBeNull();
    // 任务还在跑，卡片照实显示。
    const card = screen.getByRole('link', { name: /^交给 coder：慢/ });
    await within(card).findByText('运行中');
  });

  it('still says the task had already ended when it had', async () => {
    const backend = new FakeBackend();
    const { parent, running } = twoTasks(backend);
    backend.finishDelegation(running, 'completed', '好了');
    const id = backend.holdCancel(parent, running);
    backend.approvals.answer(id, true);
    backend.executeHeldDelegation(id);
    backend.endRun(parent);
    open(backend, parent);
    expect(
      await screen.findByText('Ello 要叫停的任务已经结束了'),
    ).toBeInTheDocument();
  });

  it('says the task had already ended if it was cancelled elsewhere before approval', async () => {
    const backend = new FakeBackend();
    const { parent, running } = twoTasks(backend);
    const id = backend.holdCancel(parent, running);
    backend.finishDelegation(running, 'cancelled');
    backend.approvals.answer(id, true);
    backend.executeHeldDelegation(id);
    backend.endRun(parent);
    open(backend, parent);
    expect(
      await screen.findByText('Ello 要叫停的任务已经结束了'),
    ).toBeInTheDocument();
    expect(screen.queryByText('Ello 撤销了还在排队的任务')).toBeNull();
  });
});
