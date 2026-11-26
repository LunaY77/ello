import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useEffect } from 'react';
import { Route, Routes, useNavigate, useParams } from 'react-router';
import { describe, expect, it } from 'vitest';

import { NewSessionView } from './NewSessionView';
import { SessionView } from './SessionView';

import { ConnectionBanner } from '@/features/connection';
import { registerNavigator } from '@/lib/navigation';
import { FakeBackend, type FakeRequest } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

const isMessages = (request: FakeRequest) =>
  request.method === 'POST' && request.path.endsWith('/messages');

function SessionRoute() {
  const { sessionId } = useParams();
  if (!sessionId) throw new Error('missing sessionId param');
  return <SessionView key={sessionId} sessionId={sessionId} />;
}

/** 和 App 一样的两个路由；`navigate()` 经 MemoryRouter 导航。 */
function Routed() {
  const go = useNavigate();
  useEffect(
    () => registerNavigator((to, options) => void go(to, options)),
    [go],
  );
  return (
    <Routes>
      <Route path="/" element={<NewSessionView />} />
      <Route path="/s/:sessionId" element={<SessionRoute />} />
    </Routes>
  );
}

function open(backend: FakeBackend, route: string) {
  return renderWithProviders(<Routed />, {
    route,
    shell: createTestShell(backend),
  });
}

describe('SessionView', () => {
  it('shows a cancelled tool call as 已停止 and keeps the shell text in the details', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '停止' });
    backend.startRun(session.id);
    backend.appendItem(session.id, {
      type: 'function_call',
      call_id: 'c1',
      name: 'bash',
      arguments: JSON.stringify({ command: 'sleep 100' }),
    });
    backend.appendItem(
      session.id,
      { type: 'function_call_output', call_id: 'c1', output: 'cancelled' },
      {
        outcome: 'failed',
        metadata: { code: 'B2003', message: 'Agent run cancelled' },
      },
    );
    const user = userEvent.setup();
    open(backend, `/s/${session.id}`);
    const row = await screen.findByRole('button', { name: /bash/ });
    expect(within(row).getByText('已停止')).toBeInTheDocument();
    expect(screen.queryByText(/Agent run cancelled/)).toBeNull();
    await user.click(row);
    expect(
      await screen.findByText(/Agent run cancelled（B2003）/),
    ).toBeInTheDocument();
  });

  it('shows a proactive message as a card from Ello, with channel and status', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '早间简报' });
    backend.startRun(session.id);
    backend.endRun(session.id);
    const run = backend.runs()[0];
    if (!run) throw new Error('missing run');
    backend.addOutbox({
      session_id: session.id,
      channel: 'feishu',
      text: '今天有两封邮件要回。',
      run_id: run.id,
    });
    open(backend, `/s/${session.id}`);
    const card = await screen.findByRole('region', {
      name: 'Ello 主动发给你',
    });
    expect(within(card).getByText('今天有两封邮件要回。')).toBeInTheDocument();
    expect(within(card).getByText(/飞书 · 已发出/)).toBeInTheDocument();
  });

  it('marks a reply that was not sent, and says nothing about one that was', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    backend.addOutbox({ session_id: session.id, kind: 'reply' });
    backend.addOutbox({
      session_id: session.id,
      kind: 'reply',
      channel: 'feishu',
      status: 'dead',
    });
    open(backend, `/s/${session.id}`);
    expect(await screen.findByText(/飞书 · 发送失败/)).toBeInTheDocument();
    expect(screen.queryByText(/已发出/)).toBeNull();
    expect(
      screen.queryByRole('region', { name: 'Ello 主动发给你' }),
    ).toBeNull();
  });

  it('lets the owner resolve an uncertain delivery from the conversation', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const row = backend.addOutbox({
      session_id: session.id,
      channel: 'feishu',
      status: 'uncertain',
    });
    const user = userEvent.setup();
    open(backend, `/s/${session.id}`);
    expect(
      await screen.findByText(/请先在飞书中确认是否收到/),
    ).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '确认已送达' }));
    await waitFor(() => {
      expect(backend.outboxRow(row.id)?.status).toBe('sent');
    });
    await waitFor(() => {
      expect(screen.queryByText(/请先在飞书中确认是否收到/)).toBeNull();
    });
    expect(await screen.findByText(/飞书 · 已发出/)).toBeInTheDocument();
  });

  it('still shows the conversation when the outbox cannot be read', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    backend.failNext((request) => request.path.endsWith('/outbox'), {
      status: 500,
      code: 'A0001',
    });
    open(backend, `/s/${session.id}`);
    expect(
      await screen.findByRole('textbox', { name: '消息' }),
    ).toBeInTheDocument();
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('resends a message the shell took but never delivered as a new message', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '整理待办' });
    const user = userEvent.setup();
    open(backend, `/s/${session.id}`);
    const box = await screen.findByRole('textbox', { name: '消息' });
    await user.type(box, '帮我看看{Enter}');
    await screen.findByText('已送达，等待处理');
    backend.failEvent(1, 'C1002');
    expect(await screen.findByText(/未处理/)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '重新发送' }));
    // 换了新的 client_id，服务把它当作新消息收下；原来那条移除。
    await waitFor(() => {
      expect(backend.events()).toHaveLength(2);
    });
    const [first, second] = backend.events();
    if (!first || !second) throw new Error('missing events');
    expect(second.clientId).not.toBe(first.clientId);
    expect(second.text).toBe('帮我看看');
    expect(await screen.findByText('已送达，等待处理')).toBeInTheDocument();
    expect(screen.queryByText(/未处理/)).toBeNull();
    expect(screen.getAllByText('帮我看看')).toHaveLength(1);
  });

  it('sends a message, shows it pending, then follows a run step by step', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '整理待办' });
    const user = userEvent.setup();
    open(backend, `/s/${session.id}`);
    const box = await screen.findByRole('textbox', { name: '消息' });
    await user.type(box, '把 notes.md 整理一下{Enter}');
    expect(await screen.findByText('已送达，等待处理')).toBeInTheDocument();
    expect(backend.events()).toHaveLength(1);

    backend.startRun(session.id);
    backend.deliver(session.id);
    await waitFor(() => {
      expect(screen.queryByText('已送达，等待处理')).toBeNull();
    });
    const log = screen.getByRole('log', { name: '对话' });
    expect(within(log).getByText('把 notes.md 整理一下')).toBeInTheDocument();
    expect(box).toBeEnabled();

    backend.toolCall(
      session.id,
      { call_id: 'c1', name: 'read', arguments: '{"file_path":"notes.md"}' },
      '…',
      {
        outcome: 'success',
        metadata: {
          path: 'notes.md',
          start_line: 1,
          num_lines: 3,
          total_lines: 3,
        },
      },
    );
    expect(
      await within(log).findByRole('button', { name: /^read/ }),
    ).toBeInTheDocument();

    backend.appendItem(session.id, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '整理好了。' }],
    });
    backend.endRun(session.id);
    expect(await within(log).findByText('整理好了。')).toBeInTheDocument();
    await waitFor(() => {
      expect(
        screen.queryByText('任务执行中 · 新消息将并入当前任务'),
      ).toBeNull();
    });
  });

  it('retries a failed send with the same client_id', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    backend.failNext(isMessages, 'network');
    const user = userEvent.setup();
    open(backend, `/s/${session.id}`);
    const box = await screen.findByRole('textbox', { name: '消息' });
    await user.type(box, '你好{Enter}');
    expect(await screen.findByRole('alert')).toHaveTextContent('发送失败');
    await user.click(screen.getByRole('button', { name: '重发' }));
    expect(await screen.findByText('已送达，等待处理')).toBeInTheDocument();
    const ids = backend.requests
      .filter(isMessages)
      .map((request) => (request.body as { client_id: string }).client_id);
    expect(ids).toHaveLength(2);
    expect(new Set(ids).size).toBe(1);
    expect(backend.events()).toHaveLength(1);
  });

  it('has no composer in a child session: the owner talks to Ello instead', async () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    const child = backend.createSession({
      parent_id: parent.id,
      parent_call_id: 'c1',
      agent: 'coder',
    });
    open(backend, `/s/${child.id}`);
    expect(
      await screen.findByText('这是 Ello 分派出去的任务，要调整请对 Ello 说。'),
    ).toBeInTheDocument();
    expect(screen.queryByRole('textbox', { name: '消息' })).toBeNull();
  });

  it('says a message was not processed when the shell gave up on it before the records', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const user = userEvent.setup();
    open(backend, `/s/${session.id}`);
    const box = await screen.findByRole('textbox', { name: '消息' });
    await user.type(box, '你好{Enter}');
    expect(await screen.findByText('已送达，等待处理')).toBeInTheDocument();
    const firstEvent = backend.events()[0];
    if (!firstEvent) throw new Error('missing event');
    backend.failEvent(firstEvent.id, 'C1002');
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '未处理：模型服务鉴权失败',
    );
    expect(screen.queryByRole('button', { name: '重发' })).toBeNull();
    expect(screen.getByRole('button', { name: '放弃' })).toBeInTheDocument();
  });

  it('pages older records', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    for (let index = 0; index < 205; index++)
      backend.appendItem(session.id, {
        type: 'message',
        role: 'assistant',
        content: [{ type: 'output_text', text: `第 ${index} 条` }],
      });
    open(backend, `/s/${session.id}`);
    expect(await screen.findByText('第 204 条')).toBeInTheDocument();
    // jsdom 里视口没有高度，最近一页“填不满”，视图自己向上补了一页。
    expect(await screen.findByText('第 0 条')).toBeInTheDocument();
    const reads = backend.requests.filter((request) =>
      request.path.endsWith('/records'),
    );
    expect(reads.map((request) => request.query.get('before'))).toContain('6');
    expect(screen.queryByRole('button', { name: '加载更早的记录' })).toBeNull();
  });

  it('says so when the session does not exist', async () => {
    open(new FakeBackend(), '/s/0123456789abcdef0123456789abcdef');
    expect(await screen.findByText('没有这个会话')).toBeInTheDocument();
  });

  it('starts a new session with the first message and opens it', async () => {
    const backend = new FakeBackend();
    const user = userEvent.setup();
    open(backend, '/');
    const box = await screen.findByRole('textbox', { name: '消息' });
    await user.type(box, '帮我整理 inbox{Enter}');
    expect(await screen.findByText('已送达，等待处理')).toBeInTheDocument();
    const [event] = backend.events();
    expect(event).toMatchObject({ text: '帮我整理 inbox' });
    if (!event) throw new Error('missing event');
    // 打开的是新建的会话：消息去了它那里。
    backend.startRun(event.sessionId);
    backend.deliver(event.sessionId);
    expect(
      await within(screen.getByRole('log', { name: '对话' })).findByText(
        '帮我整理 inbox',
      ),
    ).toBeInTheDocument();
  });

  it('shows the banner while disconnected and recovers', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const shell = createTestShell(backend);
    renderWithProviders(
      <>
        <ConnectionBanner />
        <Routed />
      </>,
      { route: `/s/${session.id}`, shell },
    );
    await screen.findByRole('textbox', { name: '消息' });
    await waitFor(() => {
      expect(backend.pollsWaiting).toBe(1);
    });
    backend.mode = 'down';
    backend.releasePolls();
    expect(await screen.findAllByText(/与服务的连接断开/)).not.toHaveLength(0);
    backend.mode = 'up';
    backend.startRun(session.id);
    backend.appendItem(session.id, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '断线期间写的' }],
    });
    shell.sleep.fire((ms) => ms === 1000);
    expect(await screen.findByText('断线期间写的')).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.queryByText(/与服务的连接断开/)).toBeNull();
    });
  });

  it('shows the streamed answer as a draft and swaps it for the record', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const user = userEvent.setup();
    open(backend, `/s/${session.id}`);
    const box = await screen.findByRole('textbox', { name: '消息' });
    await user.type(box, '列一下文件{Enter}');
    await screen.findByText('已送达，等待处理');
    await waitFor(() => {
      expect(backend.streamConnections(session.id)).toBe(1);
    });
    backend.startRun(session.id);
    backend.deliver(session.id);
    const log = screen.getByRole('log', { name: '对话' });
    await within(log).findByText('列一下文件');

    backend.streamDelta(session.id, 'reasoning', '先看看目录');
    backend.streamDelta(session.id, 'text', '有这些：\n\n```bash\nls');
    const draft = await within(log).findByRole('group', {
      name: '正在输出的回答',
    });
    expect(draft).toHaveAttribute('aria-busy', 'true');
    expect(draft).toHaveClass('select-none');
    expect(
      within(draft).getByRole('button', { name: /思考/ }),
    ).toHaveTextContent('先看看目录');
    expect(within(draft).getByText('正在输出')).toBeInTheDocument();
    // 未闭合的代码块照样渲染成代码块，不把后面的界面吞进去；草稿里不给复制按钮。
    await waitFor(() => {
      expect(draft.querySelector('pre')).not.toBeNull();
    });
    expect(
      within(draft).queryByRole('button', { name: '复制代码' }),
    ).toBeNull();
    // 草稿里的读屏标签，加上末尾活动行的“正在输出”。
    expect(screen.getAllByText('正在输出')).toHaveLength(2);
    expect(box).toBeEnabled();

    backend.streamDelta(session.id, 'text', '\n```\n完成。');
    await waitFor(() => expect(draft).toHaveTextContent('完成。'));

    backend.appendItem(session.id, {
      type: 'reasoning',
      id: 'rs',
      summary: [{ type: 'summary_text', text: '先看看目录' }],
    });
    backend.appendItem(session.id, {
      type: 'message',
      role: 'assistant',
      content: [
        { type: 'output_text', text: '有这些：\n\n```bash\nls\n```\n完成。' },
      ],
    });
    backend.streamEnd(session.id);
    await waitFor(() => {
      expect(
        within(log).queryByRole('group', { name: '正在输出的回答' }),
      ).toBeNull();
    });
    // 只剩记录里的那一份。
    expect(within(log).getAllByText('完成。')).toHaveLength(1);
    expect(within(log).getAllByRole('button', { name: /思考/ })).toHaveLength(
      1,
    );
  });

  it('shows no copy button on an ended draft while the records are still loading', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    backend.startRun(session.id);
    open(backend, `/s/${session.id}`);
    const log = await screen.findByRole('log', { name: '对话' });
    await waitFor(() => {
      expect(backend.streamConnections(session.id)).toBe(1);
    });
    backend.streamDelta(session.id, 'text', '```bash\nls\n```\n');
    const draft = await within(log).findByRole('group', {
      name: '正在输出的回答',
    });
    await waitFor(() => {
      expect(draft.querySelector('pre')).not.toBeNull();
    });
    // `end` 到了，重读挂着还没返回：草稿还在，仍然没有复制按钮。
    const gate = backend.hold((request) => request.path.endsWith('/records'));
    backend.streamEnd(session.id);
    await waitFor(() => expect(draft).toHaveAttribute('aria-busy', 'false'));
    expect(
      within(draft).queryByRole('button', { name: '复制代码' }),
    ).toBeNull();
    gate.release();
  });

  it('hides a draft early once the same output is in the records', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    backend.startRun(session.id);
    open(backend, `/s/${session.id}`);
    const log = await screen.findByRole('log', { name: '对话' });
    await waitFor(() => {
      expect(backend.streamConnections(session.id)).toBe(1);
    });
    backend.streamDelta(session.id, 'text', '马上就好');
    await within(log).findByRole('group', { name: '正在输出的回答' });
    // 记录先到（changes），end 还没来：不同时显示两份。
    backend.appendItem(session.id, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '马上就好。' }],
    });
    expect(await within(log).findByText('马上就好。')).toBeInTheDocument();
    expect(
      within(log).queryByRole('group', { name: '正在输出的回答' }),
    ).toBeNull();
  });

  it('cancels its reads when unmounted', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const gate = backend.hold((request) => request.path.endsWith('/records'));
    const { unmount } = open(backend, `/s/${session.id}`);
    await waitFor(() => {
      expect(
        backend.requests.some((request) => request.path.endsWith('/records')),
      ).toBe(true);
    });
    unmount();
    await waitFor(() => {
      expect(backend.pollsWaiting).toBe(0);
    });
    gate.release();
  });
});
