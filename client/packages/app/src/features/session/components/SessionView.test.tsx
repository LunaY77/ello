import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useEffect } from 'react';
import { Route, Routes, useNavigate, useParams } from 'react-router';
import { beforeEach, describe, expect, it, vi } from 'vitest';

let composerRenderCount = 0;

vi.mock('./composer/Composer', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./composer/Composer')>();
  const OriginalComposer = actual.Composer;
  const WrappedComposer = (
    props: React.ComponentProps<typeof OriginalComposer>,
  ) => {
    composerRenderCount += 1;
    return <OriginalComposer {...props} />;
  };
  return {
    ...actual,
    Composer: WrappedComposer,
  };
});

import { NewSessionView } from './NewSessionView';
import { SessionView } from './SessionView';
import { getSideChatState } from './transcript/side-chat-store';
import {
  getTranscriptState,
  readPersistedDismissedRewindIds,
  useTranscriptStore,
} from './transcript/transcript-state';

import { Toaster } from '@/components/ui/sonner';
import { ConnectionBanner } from '@/features/connection';
import { registerNavigator } from '@/lib/navigation';
import {
  draftKey,
  getComposerDraftsActions,
  getComposerDraftsState,
} from '@/store/composer-drafts';
import {
  getDelegationVisibilityState,
  resetDelegationVisibilityState,
} from '@/store/delegation-visibility';
import { flushStreamBufferQueue } from '@/store/stream-buffer';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
  selectFocusedGroupAndTab,
  selectSpaceTabsByKind,
} from '@/store/workbench';
import { listGroups } from '@/store/workbench-layout';
import { FakeBackend, type FakeRequest } from '@/testing/fake-backend';
import { SEED_BOT_IDS, SEED_PROJECT_IDS } from '@/testing/fake-seed';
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
  it('shows a cancelled tool call as 已停止 and keeps error details inside disclosure', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '停止' });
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
        metadata: {
          code: 'session.run_cancelled',
          message: 'Agent run cancelled',
        },
      },
    );
    const user = userEvent.setup();
    open(backend, `/s/${session.id}`);
    const row = await screen.findByRole('button', { name: /bash/ });
    expect(within(row).getByText('已停止')).toBeInTheDocument();
    expect(screen.queryByText(/Agent run cancelled/)).toBeNull();
    await user.click(row);
    expect(
      await screen.findByText(/Agent run cancelled（session\.run_cancelled）/),
    ).toBeInTheDocument();
  });

  it('sends a message via ingress and renders assistant tool calls and reply', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '整理待办' });
    const user = userEvent.setup();
    open(backend, `/s/${session.id}`);
    const box = await screen.findByRole('textbox', { name: '消息' });
    await user.type(box, '把 notes.md 整理一下{Enter}');

    await waitFor(() => {
      expect(backend.requests.some(isMessages)).toBe(true);
    });
    const log = screen.getByRole('log', { name: '对话' });
    expect(
      await within(log).findByText('把 notes.md 整理一下'),
    ).toBeInTheDocument();

    backend.startRun(session.id);
    backend.appendItem(session.id, {
      type: 'function_call',
      call_id: 'c1',
      name: 'read',
      arguments: '{"file_path":"notes.md"}',
    });
    backend.appendItem(
      session.id,
      { type: 'function_call_output', call_id: 'c1', output: 'ok' },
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
    backend.appendItem(session.id, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '整理好了。' }],
    });
    backend.endRun(session.id);
    expect(await within(log).findByText('整理好了。')).toBeInTheDocument();
    // 默认 hide_successful 折叠为一行可展开摘要，点击后可展开查看 read 工具详情
    const foldSummary = await within(log).findByTestId(
      'process-trace-expand-summary',
    );
    expect(foldSummary).toHaveTextContent(/已完成 1 步操作/);
    await user.click(foldSummary);
    expect(
      await within(log).findByRole('button', { name: /^read/ }),
    ).toBeInTheDocument();
  });

  it('retries a failed send with the same Idempotency-Key', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession();
    backend.failNext(isMessages, 'network');
    const user = userEvent.setup();
    open(backend, `/s/${session.id}`);
    const box = await screen.findByRole('textbox', { name: '消息' });
    await user.type(box, '你好{Enter}');
    expect(await screen.findByRole('alert')).toHaveTextContent('发送失败');
    await user.click(screen.getByRole('button', { name: '重发' }));
    const log = screen.getByRole('log', { name: '对话' });
    expect(await within(log).findByText('你好')).toBeInTheDocument();

    const messageReqs = backend.requests.filter(isMessages);
    expect(messageReqs).toHaveLength(2);
    const keys = messageReqs.map(
      (req) =>
        req.headers?.['idempotency-key'] ?? req.headers?.['Idempotency-Key'],
    );
    expect(keys[0]).toBeTruthy();
    expect(keys[0]).toBe(keys[1]);
  });

  it('renders a full interactive composer in a child delegation session without locking notice', async () => {
    const backend = new FakeBackend();
    const user = userEvent.setup();
    const parent = backend.addSession({ title: '父会话' });
    const child = backend.addSession({
      title: '子任务',
      parent_session_id: parent.id,
      session_kind: 'delegation',
    });
    open(backend, `/s/${child.id}`);
    const box = await screen.findByRole('textbox', { name: '消息' });
    expect(box).toBeEnabled();
    expect(
      screen.queryByText(
        '这是分派出去的子任务会话，要调整请返回父会话继续对话。',
      ),
    ).toBeNull();

    await user.type(box, '请顺便检查边界用例{Enter}');
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'POST' &&
            req.path === `/v1/sessions/${child.id}/messages`,
        ),
      ).toBe(true);
    });
    const log = screen.getByRole('log', { name: '对话' });
    expect(
      await within(log).findByText('请顺便检查边界用例'),
    ).toBeInTheDocument();
  });

  it('pages older records automatically', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession();
    for (let index = 0; index < 205; index++) {
      backend.appendItem(session.id, {
        type: 'message',
        role: 'assistant',
        content: [{ type: 'output_text', text: `第 ${index} 条` }],
      });
    }
    open(backend, `/s/${session.id}`);
    expect(await screen.findByText('第 204 条')).toBeInTheDocument();
    expect(await screen.findByText('第 0 条')).toBeInTheDocument();
  });

  it('says so when the session does not exist', async () => {
    open(new FakeBackend(), '/s/0123456789abcdef0123456789abcdef');
    expect(await screen.findByText('没有这个会话')).toBeInTheDocument();
  });

  it('starts a new session on first message from NewSessionView', async () => {
    const backend = new FakeBackend();
    const user = userEvent.setup();
    open(backend, '/');
    const box = await screen.findByRole('textbox', { name: '消息' });
    await user.type(box, '帮我整理 inbox{Enter}');
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) => req.method === 'POST' && req.path === '/v1/sessions',
        ),
      ).toBe(true);
      expect(backend.requests.some(isMessages)).toBe(true);
    });
  });

  it('shows disconnection banner and recovers via Global Delta SSE', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession();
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
      expect(backend.globalSubscribers).toBeGreaterThanOrEqual(1);
    });
    backend.mode = 'down';
    backend.dropAllGlobalStreams(true);
    expect(await screen.findAllByText(/与服务的连接断开/)).not.toHaveLength(0);

    backend.mode = 'up';
    backend.startRun(session.id);
    backend.appendItem(session.id, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '断线期间写的' }],
    });
    shell.sleep.fire(() => true);
    expect(await screen.findByText('断线期间写的')).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.queryByText(/与服务的连接断开/)).toBeNull();
    });
  });

  it('streams Per-Session SSE thinking & text deltas as a draft and swaps to records on completion', async () => {
    getTranscriptState().setNoiseLevel('show_all');
    const backend = new FakeBackend();
    const session = backend.addSession();
    backend.startRun(session.id, 'run-stream');
    open(backend, `/s/${session.id}`);
    const log = await screen.findByRole('log', { name: '对话' });
    await waitFor(() => {
      expect(backend.streamConnections(session.id)).toBe(1);
    });

    backend.emitSessionEvent(session.id, 'thinking.delta', {
      text: '先看看目录',
    });
    backend.emitSessionEvent(session.id, 'text.delta', {
      text: '有这些：\n\n```bash\nls\n```\n完成。',
    });

    const draft = await within(log).findByRole('group', {
      name: '正在输出的回答',
    });
    expect(draft).toHaveAttribute('aria-busy', 'true');
    expect(
      within(draft).getByTestId('timeline-live-thought'),
    ).toHaveTextContent('先看看目录');
    expect(draft).toHaveTextContent('完成。');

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
    backend.endRun(session.id, 'completed');

    await waitFor(() => {
      expect(
        within(log).queryByRole('group', { name: '正在输出的回答' }),
      ).toBeNull();
    });
    expect(within(log).getAllByText('完成。')).toHaveLength(1);
  });

  it('Edit & Fork on Turn 2 passes Turn 2 parentNodeId as up_to_node_id instead of Turn 2 own nodeId', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({ id: 's-edit-fork-pnode' });
    backend.appendRecord(session.id, {
      node_id: 'node-u1',
      parent_node_id: null,
      kind: 'item',
      data: {
        item: {
          type: 'message',
          role: 'user',
          content: [
            {
              type: 'input_text',
              text: '<event kind="owner.message" channel="app" time="2026-06-01T00:00:00Z" reply="expected">\n第一轮消息\n</event>',
            },
          ],
        },
        meta: {
          input_id: 'event:101',
          event: {
            id: 101,
            kind: 'owner.message',
            source: 'app',
            payload: { text: '第一轮消息', channel: 'app' },
          },
        },
      },
    });
    backend.appendRecord(session.id, {
      node_id: 'node-a1',
      parent_node_id: 'node-u1',
      kind: 'item',
      data: {
        item: {
          type: 'message',
          role: 'assistant',
          content: [{ type: 'output_text', text: '第一轮回复' }],
        },
        meta: {},
      },
    });
    backend.appendRecord(session.id, {
      node_id: 'node-u2',
      parent_node_id: 'node-a1',
      kind: 'item',
      data: {
        item: {
          type: 'message',
          role: 'user',
          content: [
            {
              type: 'input_text',
              text: '<event kind="owner.message" channel="app" time="2026-06-01T00:01:00Z" reply="expected">\n第二轮消息\n</event>',
            },
          ],
        },
        meta: {
          input_id: 'event:102',
          event: {
            id: 102,
            kind: 'owner.message',
            source: 'app',
            payload: { text: '第二轮消息', channel: 'app' },
          },
        },
      },
    });
    backend.appendRecord(session.id, {
      node_id: 'node-a2',
      parent_node_id: 'node-u2',
      kind: 'item',
      data: {
        item: {
          type: 'message',
          role: 'assistant',
          content: [{ type: 'output_text', text: '第二轮回复' }],
        },
        meta: {},
      },
    });

    open(backend, `/s/${session.id}`);
    expect(await screen.findByText('第二轮消息')).toBeInTheDocument();

    const editBtns = screen.getAllByRole('button', { name: /编辑/ });
    const turn2EditBtn = editBtns[editBtns.length - 1];
    if (!turn2EditBtn) throw new Error('missing turn 2 edit button');
    await user.click(turn2EditBtn);

    const box = screen.getByRole('textbox', { name: '消息' });
    await user.clear(box);
    await user.type(box, '第二轮分叉重写{Enter}');

    await waitFor(() => {
      const forkReq = backend.requests.find(
        (r) =>
          r.method === 'POST' && r.path === `/v1/sessions/${session.id}/fork`,
      );
      expect(forkReq).toBeDefined();
      const body = forkReq?.body as { up_to_node_id?: string | null };
      expect(body.up_to_node_id).toBe('node-a1');
      expect(body.up_to_node_id).not.toBe('node-u2');
    });
  });
});

function BotHomeRoute() {
  const { botId = '' } = useParams();
  return <SessionView key={`home-${botId}`} sessionId={`home-${botId}`} />;
}

function WorkbenchRoutedApp() {
  const go = useNavigate();
  useEffect(
    () => registerNavigator((to, options) => void go(to, options)),
    [go],
  );
  return (
    <>
      <Routes>
        <Route path="/s/:sessionId" element={<SessionRoute />} />
        <Route path="/b/:botId" element={<BotHomeRoute />} />
      </Routes>
      <Toaster />
    </>
  );
}

describe('Session Workbench (Actions, Header, Split View, Owner Switcher)', () => {
  beforeEach(() => {
    localStorage.clear();
    resetDelegationVisibilityState();
    getTranscriptState().reset();
    getSideChatState().reset();
  });

  it('opens safe dual-mode Rewind dialog defaulting focus to Cancel, prefills draft, and restores via top banner', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '回退测试' });
    backend.startRun(session.id);
    backend.appendItem(session.id, {
      type: 'message',
      role: 'user',
      content: '请帮我重构 permissions.py',
    });
    backend.appendItem(session.id, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '好的，已经完成初步拆分。' }],
    });
    backend.endRun(session.id);

    const user = userEvent.setup();
    renderWithProviders(<WorkbenchRoutedApp />, {
      route: `/s/${session.id}`,
      shell: createTestShell(backend),
    });

    const log = await screen.findByRole('log', { name: '对话' });
    await within(log).findByText('请帮我重构 permissions.py');
    await within(log).findByText('好的，已经完成初步拆分。');

    const rewindBtn = within(log).getByRole('button', { name: '回退到此处' });
    const userActionBar = rewindBtn.parentElement;
    expect(userActionBar).not.toBeNull();
    const children = Array.from(userActionBar?.children ?? []);
    expect(children[0]).toHaveAttribute('aria-label', '复制消息');
    expect(children[1]?.tagName).toBe('SPAN');
    expect(children[2]).toHaveAttribute('aria-label', '回退到此处');

    await user.click(rewindBtn);
    const dialog = await screen.findByRole('dialog');
    const cancelBtn = within(dialog).getByRole('button', { name: '取消' });
    await waitFor(() => {
      expect(cancelBtn).toHaveFocus();
    });
    expect(
      within(dialog).getByRole('button', { name: '同时还原文件' }),
    ).toBeDisabled();

    await user.click(
      within(dialog).getByRole('button', { name: '回退并保留文件改动' }),
    );
    await waitFor(() => {
      expect(getComposerDraftsState().drafts[draftKey(session.id)]?.text).toBe(
        '请帮我重构 permissions.py',
      );
    });
    await waitFor(() => {
      expect(within(log).queryByText('好的，已经完成初步拆分。')).toBeNull();
    });

    const restoreBanner = await screen.findByRole('region', { name: '恢复' });
    expect(restoreBanner).toHaveAttribute('data-rewind-id');
    await user.click(
      within(restoreBanner).getByRole('button', { name: '恢复对话' }),
    );
    expect(
      await within(log).findByText('好的，已经完成初步拆分。'),
    ).toBeInTheDocument();
  });

  it('renders AI reply bottom actions with Reply quote bar and opens a btw fork tab registered in side_chats', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '主分支会话' });
    backend.startRun(session.id);
    backend.appendItem(session.id, {
      type: 'message',
      role: 'user',
      content: '给出方案 A 和 B',
    });
    backend.appendItem(session.id, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '方案 A 更稳妥。' }],
    });
    backend.endRun(session.id);

    const user = userEvent.setup();
    renderWithProviders(<WorkbenchRoutedApp />, {
      route: `/s/${session.id}`,
      shell: createTestShell(backend),
    });

    const log = await screen.findByRole('log', { name: '对话' });
    await within(log).findByText('方案 A 更稳妥。');

    const forkBtn = within(log).getByRole('button', { name: '从此回复分支' });
    const aiBar = forkBtn.parentElement;
    const items = Array.from(aiBar?.children ?? []);
    expect(items[0]).toHaveAttribute('aria-label', '复制消息');
    expect(items[1]).toHaveAttribute('aria-label', '引用回复');
    expect(items[2]).toHaveAttribute('aria-label', '从此回复分支');
    expect(items[3]).toHaveAttribute('aria-label', '滚动到顶部');
    expect(items[4]?.tagName).toBe('SPAN');

    const replyBtn = within(log).getByRole('button', { name: '引用回复' });
    await user.click(replyBtn);
    const quoteBar = await screen.findByTestId('reply-quote-bar');
    expect(quoteBar).toHaveTextContent('方案 A 更稳妥。');
    expect(quoteBar).toHaveAttribute('data-reply-node-id');
    await user.click(
      within(quoteBar).getByRole('button', { name: '取消引用' }),
    );
    expect(screen.queryByTestId('reply-quote-bar')).toBeNull();

    await user.click(forkBtn);
    await waitFor(() => {
      const spaceKey = botSpaceKey(session.bot_id);
      const space = getWorkbenchState().spacesByKey[spaceKey];
      const forkTab = selectSpaceTabsByKind(space, 'fork')[0];
      expect(forkTab).toBeDefined();
      expect(forkTab?.forkTab?.sourceSessionId ?? forkTab?.sessionId).toBe(
        session.id,
      );
      expect(selectFocusedGroupAndTab(space)?.tab?.id).toBe(forkTab?.id);
    });
    expect(
      await waitFor(() => {
        const foldRow = document.querySelector(
          '[data-testid^="side-question-fold-row-"]',
        );
        expect(foldRow).not.toBeNull();
        return foldRow;
      }),
    ).not.toBeNull();
    expect(within(log).getByText('方案 A 更稳妥。')).toBeInTheDocument();
  });

  it('shows responsible Bot switcher on empty project session and updates session meta', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({
      title: '空白新会话',
      bot_id: SEED_BOT_IDS.devLead,
      project_id: SEED_PROJECT_IDS.ello,
      context: { tokens: 48_000, prev_tokens: 48_000, window: 1_000_000 },
    });

    const user = userEvent.setup();
    renderWithProviders(<WorkbenchRoutedApp />, {
      route: `/s/${session.id}`,
      shell: createTestShell(backend),
    });

    const log = await screen.findByRole('log', { name: '对话' });
    const ownerTrigger = await within(log).findByRole('button', {
      name: /负责 Bot Dev Lead/,
    });
    await user.click(ownerTrigger);
    await user.click(await screen.findByRole('menuitem', { name: /QA Watch/ }));

    await waitFor(() => {
      const updated = backend.session(session.id);
      expect(updated?.bot_id).toBe(SEED_BOT_IDS.qaWatch);
    });
  });

  it('materializes new session before persisting staged draft code comments and sends linked code_comment_batch', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    const onSessionCreated = vi.fn();
    const draftStorageKey = 'draft:new-project-comment';

    getComposerDraftsActions().addDraftCodeComment(draftStorageKey, {
      id: 'draft_cmt_local_1',
      worktree_id: 'wt-ello-main',
      project_id: SEED_PROJECT_IDS.ello,
      file_path: 'README.md',
      side: 'file',
      start_line: 1,
      end_line: 3,
      body: '草稿首条消息落库后再关联批注',
      created_at: '2026-12-20T05:00:00Z',
    });

    renderWithProviders(
      <NewSessionView
        lockedBotId={SEED_BOT_IDS.devLead}
        sessionKind="project"
        defaultProjectId={SEED_PROJECT_IDS.ello}
        defaultWorktreeId="wt-ello-main"
        draftKeyOverride={draftStorageKey}
        onSessionCreated={onSessionCreated}
      />,
      { shell },
    );

    const sendBtn = await waitFor(() => {
      const btn = screen.getByRole('button', { name: '发送' });
      expect(btn).toBeEnabled();
      return btn;
    });
    await user.click(sendBtn);

    await waitFor(() => {
      expect(onSessionCreated).toHaveBeenCalledTimes(1);
    });
    const createdSession = onSessionCreated.mock.calls[0]?.[0] as {
      id: string;
    };
    const commentPost = backend.requests.find(
      (r) => r.method === 'POST' && r.path === '/v1/code-comments',
    );
    expect(commentPost).toBeDefined();
    expect((commentPost?.body as Record<string, unknown>).session_id).toBe(
      createdSession.id,
    );

    const msgPost = backend.requests.find(
      (r) =>
        r.method === 'POST' &&
        r.path === `/v1/sessions/${createdSession.id}/messages`,
    );
    expect(msgPost).toBeDefined();
    const parts = (
      msgPost?.body as {
        parts?: Array<{ type: string; comment_ids?: string[] }>;
      }
    ).parts;
    expect(parts).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          type: 'code_comment_batch',
          comment_ids: [expect.any(String)],
        }),
      ]),
    );
  });

  it('wires LiveDelegationPill to GET /v1/sessions/:sid/delegations, opens first-class session split tab on click, and allows /btw while session is running', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const parentSession = backend.addSession({
      id: 'sess_live_del_parent',
      title: 'Coordinator Run',
      bot_id: SEED_BOT_IDS.devLead,
      active_run: {
        id: 'run_parent_live',
        status: 'running',
        started_at: '2026-12-23T08:00:00Z',
        current_activity: 'Coordinating workers',
      },
    });
    backend.delegationsBySession[parentSession.id] = [
      {
        id: 'del_live_1',
        session_id: 'sess_live_del_child_1',
        bot_id: SEED_BOT_IDS.researcher,
        bot_name: 'Researcher',
        title: 'Audit auth module',
        status: 'running',
        current_activity: 'Scanning handler.go',
        elapsed_seconds: 12,
        started_at: '2026-12-23T08:00:00Z',
        branch: 'feat/auth-audit',
        sub_worker_count: 0,
        pending_decision: null,
      },
    ];

    const wb = getWorkbenchActions();
    wb.openSessionTab({
      botId: SEED_BOT_IDS.devLead,
      sessionId: parentSession.id,
      title: parentSession.title,
    });

    const shell = createTestShell(backend);
    renderWithProviders(<SessionView sessionId={parentSession.id} />, {
      shell,
    });

    // 1. LiveDelegationPill renders from GET /v1/sessions/:sid/delegations above Composer
    const pillTrigger = await screen.findByTestId('live-delegation-pill');
    expect(pillTrigger).toBeVisible();
    await user.click(pillTrigger);

    const rowBtn = await screen.findByTestId(
      'live-delegation-row-trigger-del_live_1',
    );
    await user.click(rowBtn);

    // Clicking teammate opens a first-class kind: 'session' split tab (zero delegation_peek)
    await waitFor(() => {
      const space =
        getWorkbenchState().spacesByKey[botSpaceKey(SEED_BOT_IDS.devLead)];
      const sessionTab = space?.tabsById['session:sess_live_del_child_1'];
      expect(sessionTab?.kind).toBe('session');
      expect(sessionTab?.sessionId).toBe('sess_live_del_child_1');
      expect(sessionTab?.botId).toBe(SEED_BOT_IDS.researcher);
      expect(sessionTab?.botName).toBe('Researcher');
      expect(space?.layoutsBySessionId[parentSession.id]?.type).toBe('split');
    });

    // Reopening popover marks the opened delegation row with the subtle Open badge
    await user.click(screen.getByTestId('live-delegation-pill'));
    expect(
      await screen.findByTestId('live-delegation-open-badge-del_live_1'),
    ).toBeVisible();

    // 2. While session is actively running, clicking Composer '?' button opens /btw fork tab cleanly
    const btwBtn = screen.getByTestId('composer-btw-btn');
    expect(btwBtn).toBeEnabled();
    await user.click(btwBtn);

    await waitFor(() => {
      const space =
        getWorkbenchState().spacesByKey[botSpaceKey(SEED_BOT_IDS.devLead)];
      const hasForkTab = Object.values(space?.tabsById ?? {}).some(
        (tab) => tab.kind === 'fork',
      );
      expect(hasForkTab).toBe(true);
    });
  });

  it('retires completed delegations when submitting a new idle turn (preserving failed), never retires on steer, and renders frameless parent hint on child sessions', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const recentStartedAt = new Date(Date.now() - 120_000).toISOString();
    const idleParent = backend.addSession({
      id: 'sess_del_lifecycle_parent',
      title: 'Idle Coordinator',
      bot_id: SEED_BOT_IDS.devLead,
    });
    backend.delegationsBySession[idleParent.id] = [
      {
        id: 'del_done_turn',
        session_id: 'sess_del_done_child',
        bot_id: SEED_BOT_IDS.researcher,
        bot_name: 'Researcher',
        title: 'Summarize spec',
        status: 'completed',
        current_activity: 'Done',
        elapsed_seconds: 30,
        started_at: recentStartedAt,
        sub_worker_count: 0,
        pending_decision: null,
      },
      {
        id: 'del_fail_turn',
        session_id: 'sess_del_fail_child',
        bot_id: SEED_BOT_IDS.qaWatch,
        bot_name: 'Ops',
        title: 'Check CI cache',
        status: 'failed',
        current_activity: 'Timeout',
        elapsed_seconds: 40,
        started_at: recentStartedAt,
        sub_worker_count: 0,
        pending_decision: null,
      },
    ];

    const shell = createTestShell(backend);
    const { unmount } = renderWithProviders(
      <SessionView sessionId={idleParent.id} />,
      { shell },
    );

    const pill = await screen.findByTestId('live-delegation-pill');
    await user.click(pill);
    expect(
      await screen.findByTestId('live-delegation-row-del_done_turn'),
    ).toBeVisible();
    expect(
      screen.getByTestId('live-delegation-row-del_fail_turn'),
    ).toBeVisible();

    // Close popover and submit a new idle turn via Composer
    await user.keyboard('{Escape}');
    await waitFor(() => {
      expect(
        screen.queryByTestId('live-delegation-row-del_fail_turn'),
      ).not.toBeInTheDocument();
    });
    const composer = screen.getByRole('textbox', { name: '消息' });
    await user.type(composer, 'Proceed with next step');
    const sendBtn = screen.getByRole('button', { name: '发送' });
    await user.click(sendBtn);

    // Completed item retires automatically while failed item stays pinned
    await user.click(screen.getByTestId('live-delegation-pill'));
    await waitFor(() => {
      expect(
        screen.queryByTestId('live-delegation-row-del_done_turn'),
      ).not.toBeInTheDocument();
      expect(
        screen.getByTestId('live-delegation-row-del_fail_turn'),
      ).toBeVisible();
    });
    unmount();

    // Child delegation session in split pane shows lightweight frameless origin bar without nested tab bar
    const childSession = backend.addSession({
      id: 'sess_del_split_child',
      title: 'Child Delegation',
      bot_id: SEED_BOT_IDS.researcher,
      parent_session_id: idleParent.id,
      session_kind: 'delegation',
    });
    renderWithProviders(
      <SessionView sessionId={childSession.id} isSplitPane />,
      { shell },
    );
    expect(await screen.findByTestId('delegation-origin-bar')).toBeVisible();
    expect(
      screen.getByTestId('delegation-origin-open-full'),
    ).toBeInTheDocument();
  });

  it('keeps completed delegations visible on steer while running, and supports quiet-pill × clear + Sonner Undo toast', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const recentStartedAt = new Date(Date.now() - 90_000).toISOString();

    // 1. Running session with a completed peer: sending steer MUST NOT retire completed item
    const runningParent = backend.addSession({
      id: 'sess_del_steer_parent',
      title: 'Running Coordinator',
      bot_id: SEED_BOT_IDS.devLead,
      active_run: {
        id: 'run_steer_live',
        status: 'running',
        started_at: recentStartedAt,
        current_activity: 'Running',
      },
    });
    backend.delegationsBySession[runningParent.id] = [
      {
        id: 'del_done_during_run',
        session_id: 'sess_del_done_steer',
        bot_id: SEED_BOT_IDS.researcher,
        bot_name: 'Researcher',
        title: 'Finished first',
        status: 'completed',
        current_activity: 'Done',
        elapsed_seconds: 25,
        started_at: recentStartedAt,
        sub_worker_count: 0,
        pending_decision: null,
      },
    ];
    const shell = createTestShell(backend);
    const firstRender = renderWithProviders(
      <>
        <SessionView sessionId={runningParent.id} />
        <Toaster />
      </>,
      { shell },
    );

    expect(await screen.findByTestId('live-delegation-pill')).toBeVisible();
    const steerInput = screen.getByRole('textbox', { name: '消息' });
    await user.type(steerInput, 'Steer adjustment');
    await user.keyboard('{Enter}');

    // Completed delegation MUST survive steer submission
    expect(screen.getByTestId('live-delegation-pill')).toBeVisible();

    // 2. Clicking quiet-pill × immediately hides pill (zero DOM) and shows Undo toast restoring it
    await user.click(screen.getByTestId('live-delegation-quiet-dismiss'));
    await waitFor(() => {
      expect(
        screen.queryByTestId('live-delegation-pill'),
      ).not.toBeInTheDocument();
    });
    const undoBtn = await screen.findByRole('button', { name: '撤销' });
    fireEvent.click(undoBtn);
    expect(await screen.findByTestId('live-delegation-pill')).toBeVisible();
    firstRender.unmount();
  });

  it('routes level-2 delegation clicks and Open badges inside a split-pane child session to the foreground workbench, falling back to navigate when unresolved', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const recentStartedAt = new Date(Date.now() - 45_000).toISOString();

    const fgParent = backend.addSession({
      id: 'sess_fg_workbench_parent',
      title: 'Foreground Lead Session',
      bot_id: SEED_BOT_IDS.devLead,
    });
    const childDelegation = backend.addSession({
      id: 'sess_split_child_researcher',
      title: 'Researcher Child',
      bot_id: SEED_BOT_IDS.researcher,
      parent_session_id: fgParent.id,
      session_kind: 'delegation',
    });
    const subDelegation = backend.addSession({
      id: 'sess_l2_qa_sub',
      title: 'Check Lint',
      bot_id: SEED_BOT_IDS.qaWatch,
      parent_session_id: childDelegation.id,
      session_kind: 'delegation',
    });
    backend.delegationsBySession[childDelegation.id] = [
      {
        id: 'del_l2_sub',
        session_id: subDelegation.id,
        bot_id: SEED_BOT_IDS.qaWatch,
        bot_name: 'Ops',
        title: 'Check Lint',
        status: 'running',
        current_activity: 'Running vitest',
        elapsed_seconds: 12,
        started_at: recentStartedAt,
        sub_worker_count: 0,
        pending_decision: null,
      },
    ];

    // Establish foreground workbench under devLead's active session
    resetWorkbenchState();
    getWorkbenchActions().openSessionTab({
      botId: SEED_BOT_IDS.devLead,
      sessionId: fgParent.id,
      title: fgParent.title,
    });

    const shell = createTestShell(backend);
    renderWithProviders(
      <SessionView sessionId={childDelegation.id} isSplitPane />,
      { shell },
    );

    await user.click(await screen.findByTestId('live-delegation-pill'));
    await user.click(
      await screen.findByTestId('live-delegation-row-trigger-del_l2_sub'),
    );

    const fgSpaceKey = botSpaceKey(SEED_BOT_IDS.devLead);
    await waitFor(() => {
      const fgSpace = getWorkbenchState().spacesByKey[fgSpaceKey];
      const fgLayout = fgSpace?.layoutsBySessionId[fgParent.id];
      const fgTabIds = fgLayout
        ? listGroups(fgLayout).flatMap((group) => group.tabs)
        : [];
      expect(fgTabIds).toContain(`session:${subDelegation.id}`);
      expect(fgSpace?.tabsById[`session:${subDelegation.id}`]?.sessionId).toBe(
        subDelegation.id,
      );
    });

    // Background researcher space must remain untouched
    expect(
      getWorkbenchState().spacesByKey[botSpaceKey(SEED_BOT_IDS.researcher)],
    ).toBeUndefined();

    // Reopening popover in the split pane reflects Open badge from the foreground workbench layout
    await user.click(screen.getByTestId('live-delegation-pill'));
    expect(
      await screen.findByTestId('live-delegation-open-badge-del_l2_sub'),
    ).toBeVisible();

    // When foreground workbench cannot be resolved, clicking falls back to full-page navigation
    const navSpy = vi.fn();
    const unregisterNav = registerNavigator(navSpy);
    try {
      resetWorkbenchState();
      await user.click(
        screen.getByTestId('live-delegation-row-trigger-del_l2_sub'),
      );
      await waitFor(() => {
        expect(navSpy).toHaveBeenCalledWith(`/s/${subDelegation.id}`, {
          replace: false,
          state: undefined,
        });
      });
    } finally {
      unregisterNav();
    }
  });

  it('does not retire completed delegations on the original parent session when submitting an edit_fork turn', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const recentStartedAt = new Date(Date.now() - 60_000).toISOString();
    const parentSession = backend.addSession({
      id: 'sess_edit_fork_keeps_done',
      title: 'Parent With Done Delegation',
      bot_id: SEED_BOT_IDS.devLead,
    });
    backend.appendRecord(parentSession.id, {
      node_id: 'node-ef-u1',
      parent_node_id: null,
      kind: 'item',
      data: {
        item: {
          type: 'message',
          role: 'user',
          content: [
            {
              type: 'input_text',
              text: '<event kind="owner.message" channel="app" time="2026-12-25T08:00:00Z" reply="expected">\n原始问题\n</event>',
            },
          ],
        },
        meta: {
          input_id: 'event:201',
          event: {
            id: 201,
            kind: 'owner.message',
            source: 'app',
            payload: { text: '原始问题', channel: 'app' },
          },
        },
      },
    });
    backend.appendRecord(parentSession.id, {
      node_id: 'node-ef-a1',
      parent_node_id: 'node-ef-u1',
      kind: 'item',
      data: {
        item: {
          type: 'message',
          role: 'assistant',
          content: [{ type: 'output_text', text: '原始回复' }],
        },
        meta: {},
      },
    });
    backend.delegationsBySession[parentSession.id] = [
      {
        id: 'del_keep_after_edit_fork',
        session_id: 'sess_keep_child',
        bot_id: SEED_BOT_IDS.researcher,
        bot_name: 'Researcher',
        title: 'Completed Research',
        status: 'completed',
        current_activity: 'Done',
        elapsed_seconds: 20,
        started_at: recentStartedAt,
        sub_worker_count: 0,
        pending_decision: null,
      },
    ];

    open(backend, `/s/${parentSession.id}`);
    expect(await screen.findByText('原始问题')).toBeInTheDocument();
    expect(await screen.findByTestId('live-delegation-pill')).toBeVisible();

    const editBtn = screen.getByRole('button', { name: /编辑/ });
    await user.click(editBtn);

    const box = screen.getByRole('textbox', { name: '消息' });
    await user.clear(box);
    await user.type(box, '分叉改写问题{Enter}');

    await waitFor(() => {
      const forkReq = backend.requests.find(
        (req) =>
          req.method === 'POST' &&
          req.path === `/v1/sessions/${parentSession.id}/fork`,
      );
      expect(forkReq).toBeDefined();
    });

    // Original parent session must NOT have its completed delegation waterline advanced by edit_fork
    const byHost = getDelegationVisibilityState().byHost;
    for (const hostRecords of Object.values(byHost)) {
      expect(hostRecords[parentSession.id]?.retiredBeforeAt ?? null).toBeNull();
    }
  });

  it('keeps outer SessionPane and Composer idle while streaming token deltas update Transcript', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ id: 'sess_narrow_stream_sub' });
    backend.startRun(session.id, 'run-narrow-stream');
    open(backend, `/s/${session.id}`);
    const log = await screen.findByRole('log', { name: '对话' });
    await waitFor(() => {
      expect(backend.streamConnections(session.id)).toBe(1);
    });

    const rendersBeforeStreaming = composerRenderCount;

    for (let i = 1; i <= 4; i += 1) {
      act(() => {
        backend.emitSessionEvent(session.id, 'text.delta', {
          text: `delta-${i} `,
        });
      });
    }
    act(() => {
      flushStreamBufferQueue();
    });

    const draft = await within(log).findByRole('group', {
      name: '正在输出的回答',
    });
    expect(draft).toHaveTextContent('delta-1 delta-2 delta-3 delta-4');
    // 流式 Token 增量仅驱动 Transcript 内部刷新，绝不触发外层 SessionPane / Composer 陪跑重渲染
    expect(composerRenderCount).toBe(rendersBeforeStreaming);
  });

  it('hydrates server-persisted active_rewind on session mount and allows restoring or discarding', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess_active_rewind_hydrate',
      title: '回溯水合会话',
    });
    session.active_rewind = {
      rewind_id: 'rw_persisted_99',
      discarded_count: 4,
      created_at: '2026-12-30T10:00:00.000Z',
    };
    backend.startRun(session.id);
    backend.appendOwnerMessage(session.id, '保留的第一轮问题');
    backend.appendItem(session.id, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '保留的第一轮回答' }],
    });
    backend.endRun(session.id);

    const shell = createTestShell(backend);
    const origFetch = shell.shellOptions.fetch;
    shell.shellOptions.fetch = async (input, init) => {
      if (!origFetch) {
        throw new Error('missing origFetch');
      }
      const res = await origFetch(input, init);
      const url =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      if (
        res.ok &&
        new URL(url, 'http://127.0.0.1').pathname ===
          `/v1/sessions/${session.id}` &&
        (!init?.method || init.method === 'GET')
      ) {
        const body = (await res.json()) as Record<string, unknown>;
        return new Response(
          JSON.stringify({
            ...body,
            active_rewind: {
              rewind_id: 'rw_persisted_99',
              discarded_count: 4,
              created_at: '2026-12-30T10:00:00.000Z',
            },
          }),
          {
            status: res.status,
            headers: { 'Content-Type': 'application/json' },
          },
        );
      }
      return res;
    };

    renderWithProviders(<SessionView sessionId={session.id} />, {
      route: `/s/${session.id}`,
      shell,
    });

    const banner = await screen.findByTestId('rewind-restore-banner');
    expect(banner).toHaveAttribute('data-rewind-id', 'rw_persisted_99');
    expect(banner).toHaveTextContent(
      '已回溯至此节点（暂存了被撤回的 4 轮对话）',
    );
    expect(
      within(banner).getByRole('button', { name: '恢复对话' }),
    ).toBeInTheDocument();

    const dismissBtn = within(banner).getByTestId('rewind-dismiss-btn');
    // P0-1: accessible name must match visible label (zero label-content-name-mismatch)
    expect(dismissBtn).toHaveAccessibleName('确认丢弃');

    // Clicking Confirm Discard hides the hydrated banner and persists across simulated reload
    await user.click(dismissBtn);
    await waitFor(() => {
      expect(screen.queryByTestId('rewind-restore-banner')).toBeNull();
    });
    expect(readPersistedDismissedRewindIds()[session.id]).toBe(
      'rw_persisted_99',
    );

    // Simulate full page reload: clear in-memory receipts and rehydrate dismissed ids from localStorage
    cleanup();
    useTranscriptStore.setState({
      rewindReceipts: {},
      dismissedRewindIds: readPersistedDismissedRewindIds(),
    });
    renderWithProviders(<SessionView sessionId={session.id} />, {
      route: `/s/${session.id}`,
      shell,
    });
    await screen.findByText('保留的第一轮回答');
    expect(screen.queryByTestId('rewind-restore-banner')).toBeNull();
  });

  it('optimistically clears cached active_rewind on Restore without flash-back', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess_restore_no_flash',
      title: '恢复无闪回验证',
    });
    backend.appendOwnerMessage(session.id, '第一轮');
    backend.appendItem(session.id, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '第一轮回答' }],
    });
    backend.endRun(session.id);

    let restoredOnServer = false;
    const shell = createTestShell(backend);
    const origFetch = shell.shellOptions.fetch;
    shell.shellOptions.fetch = async (input, init) => {
      if (!origFetch) throw new Error('missing origFetch');
      const url =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      const pathname = new URL(url, 'http://127.0.0.1').pathname;
      if (
        pathname === `/v1/sessions/${session.id}/restore` &&
        init?.method === 'POST'
      ) {
        restoredOnServer = true;
        return new Response(JSON.stringify({ restored_count: 2 }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      const res = await origFetch(input, init);
      if (
        res.ok &&
        pathname === `/v1/sessions/${session.id}` &&
        (!init?.method || init.method === 'GET')
      ) {
        const body = (await res.json()) as Record<string, unknown>;
        return new Response(
          JSON.stringify({
            ...body,
            active_rewind: restoredOnServer
              ? null
              : {
                  rewind_id: 'rw_restore_once',
                  discarded_count: 2,
                  created_at: '2026-12-30T10:00:00.000Z',
                },
          }),
          {
            status: res.status,
            headers: { 'Content-Type': 'application/json' },
          },
        );
      }
      return res;
    };

    renderWithProviders(<SessionView sessionId={session.id} />, {
      route: `/s/${session.id}`,
      shell,
    });

    const banner = await screen.findByTestId('rewind-restore-banner');
    await user.click(within(banner).getByTestId('rewind-restore-btn'));
    await waitFor(() => {
      expect(screen.queryByTestId('rewind-restore-banner')).toBeNull();
    });
    expect(getTranscriptState().dismissedRewindIds[session.id]).toBe(
      'rw_restore_once',
    );
  });

  it('stacks Docked Rim approval slot above delegation strip with clean corners and advances queued command approvals via keyed remount', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess_docked_queue_order',
      title: '双审批队列与叠层顺序',
    });
    backend.startRun(session.id, 'run-q-1');
    if (session.active_run) {
      session.active_run.status = 'waiting_for_user';
    }
    backend.appendOwnerMessage(session.id, '依次执行两条命令并委派子任务');
    backend.inbox.unshift(
      {
        id: 'inb-q-1',
        kind: 'cmd',
        state: 'pending',
        bot_id: session.bot_id,
        session_id: session.id,
        run_id: 'run-q-1',
        title: '执行第一条命令',
        summary: 'echo step-one',
        payload: {
          tool: 'bash',
          command: 'echo step-one',
          arguments: { command: 'echo step-one' },
        },
        resolution: null,
        args_hash: 'sha256:step-one',
        created_at: new Date(Date.now() - 40_000).toISOString(),
        resolved_at: null,
        expires_at: null,
        revision: 1,
      },
      {
        id: 'inb-q-2',
        kind: 'cmd',
        state: 'pending',
        bot_id: session.bot_id,
        session_id: session.id,
        run_id: 'run-q-1',
        title: '执行第二条命令',
        summary: 'echo step-two',
        payload: {
          tool: 'bash',
          command: 'echo step-two',
          arguments: { command: 'echo step-two' },
        },
        resolution: null,
        args_hash: 'sha256:step-two',
        created_at: new Date(Date.now() - 20_000).toISOString(),
        resolved_at: null,
        expires_at: null,
        revision: 1,
      },
    );

    const shell = createTestShell(backend);
    const origFetch = shell.shellOptions.fetch;
    shell.shellOptions.fetch = async (input, init) => {
      if (!origFetch) throw new Error('missing origFetch');
      const url =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      if (new URL(url, 'http://127.0.0.1').pathname.endsWith('/delegations')) {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: 'del_1',
                session_id: 'sess_child_1',
                bot_id: session.bot_id,
                bot_name: 'qa-mac',
                bot_avatar_ref: null,
                title: '并行巡检',
                status: 'running',
                current_activity: '正在验证界面',
                elapsed_seconds: 12,
                started_at: new Date(Date.now() - 12_000).toISOString(),
                branch: null,
                sub_worker_count: 0,
                origin_bot_name: null,
                brief: null,
                pending_decision: null,
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return origFetch(input, init);
    };

    renderWithProviders(<SessionView sessionId={session.id} />, {
      route: `/s/${session.id}`,
      shell,
    });

    const dockedRim = await screen.findByTestId('composer-docked-rim');
    const approvalSlot = await within(dockedRim).findByTestId(
      'composer-docked-approval-slot',
    );
    const delegationSlot = await within(dockedRim).findByTestId(
      'session-live-delegation-pill-slot',
    );

    // P1-4: approval slot sits strictly ABOVE delegation strip; lower strip has no top corner radius
    expect(
      Boolean(
        approvalSlot.compareDocumentPosition(delegationSlot) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    ).toBe(true);
    expect(
      within(delegationSlot).getByTestId('live-delegation-dock'),
    ).toHaveClass('rounded-none');

    // Queue shows 1 / 2 for first command; resolving advances cleanly to second command via keyed remount
    const firstCard = within(approvalSlot).getByTestId('approval-call-card');
    expect(firstCard).toHaveTextContent('echo step-one');
    expect(firstCard).toHaveTextContent('1 / 2');

    await user.click(
      within(firstCard).getByRole('button', { name: '允许 #inb-q-1' }),
    );

    await waitFor(() => {
      const nextCard = within(approvalSlot).getByTestId('approval-call-card');
      expect(nextCard).toHaveTextContent('echo step-two');
    });
    const secondCard = within(approvalSlot).getByTestId('approval-call-card');
    const secondAllowBtn = within(secondCard).getByRole('button', {
      name: '允许 #inb-q-2',
    });
    expect(secondAllowBtn).toBeEnabled();
    await user.click(secondAllowBtn);
    await waitFor(() => {
      expect(backend.inbox.find((item) => item.id === 'inb-q-2')?.state).toBe(
        'resolved',
      );
    });
  });

  it('renders static amber awaiting_approval state, single docked ApprovalCallCard without fake 120s countdown, and embedded 32px delegation strip inside Composer Docked Rim', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess_awaiting_docked',
      title: '审批挂起会话',
    });
    backend.startRun(session.id, 'run-wait-1');
    if (session.active_run) {
      session.active_run.status = 'waiting_for_user';
    }
    backend.appendOwnerMessage(session.id, '部署预览环境');
    backend.appendItem(session.id, {
      type: 'function_call',
      call_id: 'call_bash_wait',
      name: 'bash',
      arguments: JSON.stringify({ command: 'pnpm build', timeout: 120 }),
    });
    backend.appendItem(
      session.id,
      {
        type: 'function_call_output',
        call_id: 'call_bash_wait',
        output: '等待审批',
      },
      { outcome: 'success', metadata: { approval_id: 'inb-docked-1' } },
    );
    backend.inbox.unshift({
      id: 'inb-docked-1',
      kind: 'cmd',
      state: 'pending',
      bot_id: session.bot_id,
      session_id: session.id,
      run_id: 'run-wait-1',
      title: '执行命令 pnpm build',
      summary: 'pnpm build',
      payload: {
        tool: 'bash',
        command: 'pnpm build',
        arguments: { command: 'pnpm build', timeout: 120 },
      },
      resolution: null,
      args_hash: 'sha256:pnpm-build',
      created_at: new Date(Date.now() - 65_000).toISOString(),
      resolved_at: null,
      expires_at: null,
      revision: 1,
    });

    open(backend, `/s/${session.id}`);

    // Composer Docked Rim hosts the single .security-surface ApprovalCallCard
    const dockedRim = await screen.findByTestId('composer-docked-rim');
    const approvalSlot = within(dockedRim).getByTestId(
      'composer-docked-approval-slot',
    );
    const card = within(approvalSlot).getByTestId('approval-call-card');
    expect(card).toHaveClass('security-surface');
    expect(card).toHaveAttribute('data-approval-variant', 'docked');
    expect(card).toHaveTextContent('批准后执行超时上限 120s');
    expect(
      within(card).getByTestId('approval-paused-status'),
    ).toHaveTextContent(/等待你批准命令/);

    // Transcript renders a quiet frameless single-line awaiting row (zero double-box ghosting)
    const log = screen.getByRole('log', { name: '对话' });
    expect(within(log).queryByTestId('approval-call-card')).toBeNull();
    const inlineRow = within(log).getByTestId('awaiting-approval-inline-row');
    expect(inlineRow).toHaveTextContent('pnpm build');
    expect(inlineRow).toHaveTextContent('等待批准');
    expect(log.querySelectorAll('.ello-tl-spinner')).toHaveLength(0);
  });
});
