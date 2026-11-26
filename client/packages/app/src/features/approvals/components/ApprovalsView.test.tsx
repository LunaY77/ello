import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { toast } from 'sonner';
import { describe, expect, it, vi } from 'vitest';

import { ALREADY_ANSWERED_TEXT } from '../model/use-answer';

import { ApprovalNavEntry } from './ApprovalNavEntry';
import { ApprovalsView } from './ApprovalsView';

import { FakeBackend, type FakeRequest } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

vi.mock('sonner', () => ({
  toast: Object.assign(vi.fn(), { error: vi.fn() }),
}));

const isAnswer = (request: FakeRequest) =>
  request.method === 'POST' && request.path.startsWith('/v1/approvals/');

function open(backend: FakeBackend) {
  return renderWithProviders(<ApprovalsView />, {
    route: '/approvals',
    shell: createTestShell(backend),
  });
}

function seed() {
  const backend = new FakeBackend();
  const session = backend.createSession({ title: '整理仓库' });
  return { backend, session };
}

describe('ApprovalsView', () => {
  it('shows the empty states and where the questions come from', async () => {
    open(new FakeBackend());
    expect(await screen.findByText(/现在没有要你回答的/)).toBeInTheDocument();
    expect(screen.getByText('还没有回答过的审批。')).toBeInTheDocument();
    expect(screen.getByText(/改配置文件后重启 Ello/)).toBeInTheDocument();
    expect(screen.getByText('[permissions]')).toBeInTheDocument();
  });

  it('shows the error with a retry', async () => {
    const backend = new FakeBackend();
    backend.failNext(
      (request) =>
        request.path === '/v1/approvals' && request.query.has('status'),
      { status: 500, code: 'A0001' },
    );
    const user = userEvent.setup();
    open(backend);
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '读取待回答的审批失败',
    );
    await user.click(screen.getByRole('button', { name: '重试' }));
    expect(await screen.findByText(/现在没有要你回答的/)).toBeInTheDocument();
  });

  it('shows a pending bash command in full, with number, session link and time', async () => {
    const { backend, session } = seed();
    const command = `git push origin main && echo ${'x'.repeat(100)}`;
    backend.approvals.add({
      sessionId: session.id,
      tool: 'bash',
      arguments: { command, run_in_background: true },
    });
    open(backend);
    const card = await screen.findByRole('listitem', { name: '审批 #1' });
    expect(within(card).getByText('#1')).toBeInTheDocument();
    expect(
      within(card).getByText('运行一条命令（批准后会等它跑完）'),
    ).toBeInTheDocument();
    expect(
      within(card).getByText('想放到后台跑，批准后会改为等它跑完'),
    ).toBeInTheDocument();
    expect(
      within(card).getByText('超时 120 秒（默认），超时会被结束'),
    ).toBeInTheDocument();
    expect(within(card).getByText(command)).toBeInTheDocument();
    expect(
      within(card).getByRole('link', { name: '整理仓库' }),
    ).toHaveAttribute('href', `/s/${session.id}`);
    expect(within(card).getByText(/提出/)).toBeInTheDocument();
    expect(within(card).getByText('等你回答')).toBeInTheDocument();
  });

  it('shows edit as before and after', async () => {
    const { backend, session } = seed();
    backend.approvals.add({
      sessionId: session.id,
      tool: 'edit',
      arguments: {
        file_path: '/work/app.py',
        old_string: 'print("a")',
        new_string: 'print("b")\nprint("c")',
      },
    });
    open(backend);
    const card = await screen.findByRole('listitem', { name: '审批 #1' });
    expect(within(card).getByText('修改文件 app.py')).toBeInTheDocument();
    expect(within(card).getByText('改动前')).toBeInTheDocument();
    expect(within(card).getByText('改动后')).toBeInTheDocument();
    expect(within(card).getByText('print("a")')).toBeInTheDocument();
    expect(within(card).getByText('print("c")')).toBeInTheDocument();
  });

  it('folds a long write and expands it on request', async () => {
    const { backend, session } = seed();
    const content = Array.from({ length: 30 }, (_, i) => `line ${i}`).join(
      '\n',
    );
    backend.approvals.add({
      sessionId: session.id,
      tool: 'write',
      arguments: { file_path: '/work/out.txt', content },
    });
    const user = userEvent.setup();
    open(backend);
    const card = await screen.findByRole('listitem', { name: '审批 #1' });
    const toggle = within(card).getByRole('button', {
      name: '展开全部文件内容',
    });
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    await user.click(toggle);
    expect(
      within(card).getByRole('button', { name: '收起文件内容' }),
    ).toHaveAttribute('aria-expanded', 'true');
  });

  it('renders the other tools as plain words and unknown ones as formatted arguments', async () => {
    const { backend, session } = seed();
    backend.approvals.add({
      sessionId: session.id,
      tool: 'send_message',
      arguments: { text: '早上好，今天有两封邮件' },
    });
    backend.approvals.add({
      sessionId: session.id,
      tool: 'delegate',
      arguments: { agent: 'coder', task: '修复登录页' },
    });
    backend.approvals.add({
      sessionId: session.id,
      tool: 'timer',
      arguments: {
        action: 'recurring',
        name: '晚间复盘',
        cron: '0 21 * * *',
        prompt: '复盘今天的工作',
      },
    });
    backend.approvals.add({
      sessionId: session.id,
      tool: 'schedule',
      arguments: { action: 'schedule', name: '早间简报', cron: '0 9 * * *' },
    });
    backend.approvals.add({
      sessionId: session.id,
      tool: 'memory_write',
      arguments: { path: 'a.md' },
    });
    open(backend);
    expect(
      await screen.findByText('早上好，今天有两封邮件'),
    ).toBeInTheDocument();
    expect(screen.getByText('委派任务给 coder')).toBeInTheDocument();
    expect(screen.getByText('修复登录页')).toBeInTheDocument();
    expect(screen.getByText('设一个周期日程「晚间复盘」')).toBeInTheDocument();
    expect(screen.getByText('0 21 * * *')).toBeInTheDocument();
    expect(screen.getByText('设一个日程「早间简报」')).toBeInTheDocument();
    expect(screen.getByText('0 9 * * *')).toBeInTheDocument();
    expect(screen.getByText('调用 memory_write')).toBeInTheDocument();
    expect(screen.getByText(/"path": "a.md"/)).toBeInTheDocument();
  });

  it('allows once: the buttons go busy, a second click sends nothing, then the card moves to history', async () => {
    const { backend, session } = seed();
    backend.approvals.add({
      sessionId: session.id,
      tool: 'bash',
      arguments: { command: 'touch approved.txt' },
    });
    const gate = backend.hold(isAnswer);
    const user = userEvent.setup();
    open(backend);
    const allow = await screen.findByRole('button', { name: '允许 #1' });
    await user.click(allow);
    expect(await screen.findByText('处理中…')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '允许 #1' })).toBeDisabled();
    expect(screen.getByRole('button', { name: '拒绝 #1' })).toBeDisabled();
    await user.click(screen.getByRole('button', { name: '允许 #1' }));
    await user.click(screen.getByRole('button', { name: '拒绝 #1' }));
    gate.release();
    await waitFor(() => {
      expect(screen.queryByRole('button', { name: '允许 #1' })).toBeNull();
    });
    expect(backend.requests.filter(isAnswer)).toHaveLength(1);
    expect(backend.approvals.get(1)).toMatchObject({
      status: 'allowed',
      decided_via: 'app',
    });
    const history = screen.getByRole('region', { name: '已经回答的' });
    expect(within(history).getByText('已同意，等待执行')).toBeInTheDocument();
    expect(within(history).getByText('在 App 里回答')).toBeInTheDocument();
  });

  it('denies from the page', async () => {
    const { backend, session } = seed();
    backend.approvals.add({
      sessionId: session.id,
      tool: 'bash',
      arguments: { command: 'rm -rf build' },
    });
    const user = userEvent.setup();
    open(backend);
    await user.click(await screen.findByRole('button', { name: '拒绝 #1' }));
    const history = screen.getByRole('region', { name: '已经回答的' });
    expect(await within(history).findByText('已拒绝')).toBeInTheDocument();
    expect(backend.approvals.get(1)?.status).toBe('denied');
  });

  it('explains a 409 in plain words, reads again, and does not call it an error', async () => {
    const { backend, session } = seed();
    backend.approvals.add({
      sessionId: session.id,
      tool: 'bash',
      arguments: { command: 'touch a' },
    });
    const user = userEvent.setup();
    open(backend);
    const allow = await screen.findByRole('button', { name: '允许 #1' });
    // 主人在飞书里已经回答了，App 还没来得及知道。
    // 挡住 App 的重读，直到点击之后：点击时 App 还不知道已经回答过。
    const gate = backend.hold(
      (request) => request.method === 'GET' && request.path === '/v1/approvals',
    );
    backend.approvals.answer(1, false, 'feishu');
    await user.click(allow);
    gate.release();
    await waitFor(() => {
      expect(toast).toHaveBeenCalledWith(ALREADY_ANSWERED_TEXT);
    });
    expect(screen.queryByRole('alert')).toBeNull();
    const history = screen.getByRole('region', { name: '已经回答的' });
    expect(await within(history).findByText('已拒绝')).toBeInTheDocument();
    expect(within(history).getByText('在飞书里回答')).toBeInTheDocument();
  });

  it('keeps the buttons usable and says why when answering fails', async () => {
    const { backend, session } = seed();
    backend.approvals.add({
      sessionId: session.id,
      tool: 'bash',
      arguments: { command: 'touch a' },
    });
    backend.failNext(isAnswer, { status: 500, code: 'A0001' });
    const user = userEvent.setup();
    open(backend);
    await user.click(await screen.findByRole('button', { name: '允许 #1' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('没有提交成功');
    expect(screen.getByRole('button', { name: '允许 #1' })).toBeEnabled();
  });

  it('follows an answer made outside the app', async () => {
    const { backend, session } = seed();
    backend.approvals.add({
      sessionId: session.id,
      tool: 'bash',
      arguments: { command: 'touch a' },
    });
    open(backend);
    await screen.findByRole('button', { name: '允许 #1' });
    backend.approvals.answer(1, true, 'feishu');
    await waitFor(() => {
      expect(screen.queryByRole('button', { name: '允许 #1' })).toBeNull();
    });
    expect(await screen.findByText('在飞书里回答')).toBeInTheDocument();
  });
});

describe('what the card shows is what will run', () => {
  it('shows delegate cwd and the session it continues, and lists unknown arguments', async () => {
    const { backend, session } = seed();
    backend.approvals.add({
      sessionId: session.id,
      tool: 'delegate',
      arguments: {
        agent: 'coder',
        task: '修复登录页',
        cwd: '/work/web',
        continue_session: 'child-7',
        priority: 'high',
      },
    });
    backend.approvals.add({
      sessionId: session.id,
      tool: 'bash',
      arguments: { command: 'ls', timeout: 30, nice: 5 },
    });
    open(backend);
    const card = await screen.findByRole('listitem', { name: '审批 #1' });
    expect(within(card).getByText('/work/web')).toBeInTheDocument();
    expect(within(card).getByRole('link', { name: 'child-7' })).toHaveAttribute(
      'href',
      '/s/child-7',
    );
    const extras = within(card).getByRole('region', { name: '其他参数' });
    expect(within(extras).getByText('priority')).toBeInTheDocument();
    expect(within(extras).getByText('high')).toBeInTheDocument();
    const bash = screen.getByRole('listitem', { name: '审批 #2' });
    expect(
      within(bash).getByText('超时 30 秒，超时会被结束'),
    ).toBeInTheDocument();
    expect(
      within(within(bash).getByRole('region', { name: '其他参数' })).getByText(
        'nice',
      ),
    ).toBeInTheDocument();
    expect(
      within(card).queryByText('想放到后台跑，批准后会改为等它跑完'),
    ).toBeNull();
  });
});

describe('history', () => {
  function history() {
    const { backend, session } = seed();
    const add = (command: string) =>
      backend.approvals.add({
        sessionId: session.id,
        tool: 'bash',
        arguments: { command },
      });
    // 1 拒绝，2 同意等待执行，3 执行中，4 已执行，5 执行出错（旧 executed 形式），6 不确定，7 执行失败（failed）。
    backend.approvals.answer(add('rm a').id, false);
    backend.approvals.answer(add('touch b').id, true);
    backend.approvals.answer(add('touch c').id, true);
    backend.approvals.startExecuting(3);
    backend.approvals.answer(add('touch d').id, true);
    backend.approvals.startExecuting(4);
    backend.approvals.finish(4, '已创建 d');
    backend.approvals.answer(add('cat missing').id, true, 'feishu');
    backend.approvals.startExecuting(5);
    backend.approvals.finish(5, 'cat: missing: No such file or directory');
    backend.approvals.answer(add('make deploy').id, true);
    backend.approvals.startExecuting(6);
    backend.approvals.crash(6);
    backend.approvals.answer(add('rm /protected').id, true);
    backend.approvals.startExecuting(7);
    backend.approvals.fail(7, '执行失败（B2101）：目录不在授权范围内');
    return backend;
  }

  it('says each of the seven states in plain words', async () => {
    open(history());
    const region = await screen.findByRole('region', { name: '已经回答的' });
    await within(region).findByText('已拒绝');
    expect(within(region).getByText('已同意，等待执行')).toBeInTheDocument();
    expect(within(region).getByText('执行中')).toBeInTheDocument();
    expect(within(region).getAllByText('已执行')).toHaveLength(2);
    expect(within(region).getByText('执行失败')).toBeInTheDocument();
    expect(within(region).getByText('结果不确定')).toBeInTheDocument();
    expect(
      within(region).getByText(
        /执行到一半时 Ello 重启了，不确定做完没有，请自己检查/,
      ),
    ).toBeInTheDocument();
    expect(screen.getByText(/没有要你回答的/)).toBeInTheDocument();
  });

  it('shows a failed approval in history with error styling and expands to reveal the reason', async () => {
    const user = userEvent.setup();
    open(history());
    const failed = await screen.findByRole('listitem', { name: '审批 #7' });
    const badge = within(failed).getByText('执行失败');
    expect(badge).toHaveClass('text-destructive');
    await user.click(
      within(failed).getByRole('button', { name: '看内容和结果' }),
    );
    expect(
      within(failed).getByText('执行失败，原因如下：'),
    ).toBeInTheDocument();
    expect(
      within(failed).getByText('执行失败（B2101）：目录不在授权范围内'),
    ).toBeInTheDocument();
  });

  it('shows an executed result as is, including an error text, without a success mark', async () => {
    const user = userEvent.setup();
    open(history());
    const failed = await screen.findByRole('listitem', { name: '审批 #5' });
    expect(within(failed).getByText('在飞书里回答')).toBeInTheDocument();
    await user.click(
      within(failed).getByRole('button', { name: '看内容和结果' }),
    );
    expect(
      within(failed).getByText('cat: missing: No such file or directory'),
    ).toBeInTheDocument();
    expect(
      within(failed).getByText(/做没做成以下面的结果为准/),
    ).toBeInTheDocument();
    expect(failed.querySelector('svg.lucide-check')).toBeNull();
    expect(failed.querySelector('svg.lucide-circle-check')).toBeNull();
  });

  it('shows what was denied and that nothing ran', async () => {
    const user = userEvent.setup();
    open(history());
    const denied = await screen.findByRole('listitem', { name: '审批 #1' });
    await user.click(
      within(denied).getByRole('button', { name: '看内容和结果' }),
    );
    expect(within(denied).getByText('rm a')).toBeInTheDocument();
    expect(
      within(denied).getByText('你拒绝了，没有执行。'),
    ).toBeInTheDocument();
  });
});

describe('history behind many waiting approvals', () => {
  it('keeps a way to read older answers when 500 waiting ones cover the first pages', async () => {
    const { backend, session } = seed();
    const add = (command: string) =>
      backend.approvals.add({
        sessionId: session.id,
        tool: 'bash',
        arguments: { command },
      });
    backend.approvals.answer(add('rm old').id, false);
    for (let index = 0; index < 500; index++) add(`touch ${index}`);
    const user = userEvent.setup();
    open(backend);
    const region = await screen.findByRole('region', { name: '已经回答的' });
    const more = await within(region).findByRole('button', {
      name: '加载更多',
    });
    expect(within(region).queryByText('还没有回答过的审批。')).toBeNull();
    expect(within(region).queryAllByRole('listitem')).toHaveLength(0);
    await user.click(more);
    expect(await within(region).findByText('已拒绝')).toBeInTheDocument();
    expect(
      within(region).queryByRole('button', { name: '加载更多' }),
    ).toBeNull();
  });
});

describe('ApprovalNavEntry', () => {
  it('shows the number waiting from health, and nothing when there is none', async () => {
    const { backend, session } = seed();
    const view = renderWithProviders(<ApprovalNavEntry />, {
      shell: createTestShell(backend),
    });
    expect(await screen.findByRole('link', { name: /审批/ })).toHaveAttribute(
      'href',
      '/approvals',
    );
    expect(screen.queryByLabelText(/张审批等你回答/)).toBeNull();
    backend.approvals.add({
      sessionId: session.id,
      tool: 'bash',
      arguments: { command: 'touch a' },
    });
    expect(await screen.findByLabelText('1 张审批等你回答')).toHaveTextContent(
      '1',
    );
    backend.approvals.answer(1, false);
    await waitFor(() => {
      expect(screen.queryByLabelText(/张审批等你回答/)).toBeNull();
    });
    view.unmount();
  });
});
