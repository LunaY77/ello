import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useLocation } from 'react-router';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { resetPersistedDeckDrafts } from './deck-live-helpers';
import { LiveDeckOverlay } from './LiveDeckOverlay';

import type { InboxItem, WorkItemView } from '@/lib/api';
import { isMac } from '@/lib/platform';
import {
  getOverlaysActions,
  getOverlaysState,
  resetOverlaysState,
} from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend, SEED_BOT_IDS } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function LocationProbe() {
  const loc = useLocation();
  return <div data-testid="location-probe">{loc.pathname}</div>;
}

function makeWorkItem(overrides: Partial<WorkItemView> = {}): WorkItemView {
  return {
    id: 'wi_deck_1',
    owner_bot_id: SEED_BOT_IDS.devLead,
    owner_bot_name: 'Dev Lead',
    parent_item_id: null,
    depth: 0,
    title: '确认发布切流窗口',
    description: '核对所有依赖后切流',
    done_means: '线上验证通过且无回归',
    status: 'needs_you',
    priority: 'p0',
    project_id: null,
    worktree_id: null,
    session_id: null,
    swarm_task_id: null,
    pending_inbox_count: 1,
    pending_inbox_ids: ['inb_deck_choice_1'],
    blocked_by_item_ids: [],
    progress: {
      total: 0,
      done: 0,
      cancelled: 0,
      in_progress: 0,
      needs_you: 0,
      waiting: 0,
    },
    revision: 1,
    created_at: '2026-12-22T08:00:00.000Z',
    updated_at: '2026-12-22T08:30:00.000Z',
    waiting_since: '2026-12-22T08:00:00.000Z',
    ...overrides,
  };
}

function makeChoiceInbox(overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id: 'inb_deck_choice_1',
    kind: 'choice',
    state: 'pending',
    bot_id: SEED_BOT_IDS.devLead,
    session_id: null,
    run_id: 'run_deck_1',
    title: '何时执行切流？',
    summary: '',
    payload: {
      work_item_id: 'wi_deck_1',
      question: '何时执行切流？',
      options: [
        { id: 'now', label: '立即切流', recommended: true },
        { id: 'tonight', label: '今晚 22:00 切流', recommended: false },
      ],
    },
    resolution: null,
    created_at: '2026-12-22T08:00:00.000Z',
    resolved_at: null,
    expires_at: null,
    revision: 1,
    ...overrides,
  };
}

function mountLiveDeck(backend: FakeBackend, route = '/mission-control') {
  return renderWithProviders(
    <>
      <LocationProbe />
      <LiveDeckOverlay />
    </>,
    {
      route,
      shell: createTestShell(backend),
    },
  );
}

describe('LiveDeckOverlay', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    resetOverlaysState();
    resetPersistedDeckDrafts();
  });

  afterEach(() => {
    cleanup();
    resetOverlaysState();
    resetPersistedDeckDrafts();
  });

  it('hydrates work item detail, bidirectional dependencies, anchored transcript with Load earlier/later, and jumps back to source session', async () => {
    const backend = new FakeBackend();
    backend.workItems = [];
    backend.inbox = [];

    const session = backend.addSession({ title: '发布切流讨论' });
    backend.startRun(session.id, 'run_deck_1');
    for (let i = 1; i <= 14; i += 1) {
      if (i % 2 === 1) {
        backend.appendOwnerMessage(session.id, `用户背景消息 #${i}`);
      } else {
        backend.appendItem(session.id, {
          type: 'message',
          role: 'assistant',
          content: [{ type: 'output_text', text: `助手进展汇报 #${i}` }],
        });
      }
    }
    backend.endRun(session.id);

    const anchorRec = backend
      .recordsOf(session.id)
      .find(
        (r) =>
          r.kind === 'item' &&
          r.data.item.type === 'message' &&
          r.data.item.role === 'assistant' &&
          r.data.item.content[0]?.type === 'output_text' &&
          r.data.item.content[0].text === '助手进展汇报 #8',
      );
    if (!anchorRec) throw new Error('missing anchor record');

    const upstream = makeWorkItem({
      id: 'wi_up',
      title: '后端原子附件落地',
      status: 'done',
      pending_inbox_count: 0,
      pending_inbox_ids: [],
    });
    const downstream = makeWorkItem({
      id: 'wi_down',
      title: 'Bot 空间右侧栏收口',
      status: 'waiting',
      pending_inbox_count: 0,
      pending_inbox_ids: [],
      blocked_by_item_ids: ['wi_deck_1'],
    });
    const main = makeWorkItem({
      id: 'wi_deck_1',
      session_id: session.id,
      blocked_by_item_ids: ['wi_up'],
      source: {
        session_id: session.id,
        node_id: anchorRec.node_id ?? `seq-${anchorRec.seq}`,
        seq: anchorRec.seq,
        reachable: true,
      },
    });
    backend.workItems.push(upstream, main, downstream);
    backend.workItemDependencies.wi_deck_1 = [
      {
        item_id: 'wi_deck_1',
        depends_on_item_id: 'wi_up',
        created_at: '2026-12-22T07:50:00.000Z',
        title: upstream.title,
        status: 'done',
      },
    ];
    backend.workItemDependencies.wi_down = [
      {
        item_id: 'wi_down',
        depends_on_item_id: 'wi_deck_1',
        created_at: '2026-12-22T07:55:00.000Z',
        title: main.title,
        status: 'needs_you',
      },
    ];
    backend.inbox.push(makeChoiceInbox({ session_id: session.id }));

    const user = userEvent.setup();
    mountLiveDeck(backend, '/mission-control');

    act(() => {
      getOverlaysActions().openDeckItem('wi_deck_1');
    });

    const dialog = await screen.findByTestId('deck-dialog');
    expect(
      await within(dialog).findByTestId('deck-item-title'),
    ).toHaveTextContent('确认发布切流窗口');
    expect(within(dialog).getByTestId('deck-done-means')).toHaveTextContent(
      '线上验证通过且无回归',
    );
    // URL stays untouched while Deck is open
    expect(screen.getByTestId('location-probe')).toHaveTextContent(
      '/mission-control',
    );

    // Bidirectional dependencies render both blocked_by & blocks
    expect(
      await within(dialog).findByTestId('deck-dependency-dep-wi_up'),
    ).toHaveTextContent('后端原子附件落地');

    // Right pane loads real around_seq slice & supports Jump to source
    const transcript = within(dialog).getByTestId('deck-readonly-transcript');
    await waitFor(() => {
      expect(transcript).toHaveTextContent('助手进展汇报 #8');
    });
    expect(
      backend.requests.some(
        (req) =>
          req.method === 'GET' &&
          req.path === `/v1/sessions/${session.id}/records` &&
          req.query.get('around_seq') === String(anchorRec.seq),
      ),
    ).toBe(true);

    // Clicking "回到原话" closes Deck and navigates to target session
    await user.click(within(transcript).getByTestId('deck-jump-to-source-btn'));
    await waitFor(() => {
      expect(getOverlaysState().deck).toBeNull();
    });
    expect(screen.getByTestId('location-probe')).toHaveTextContent(
      `/s/${session.id}`,
    );
  });

  it('submits choice decision atomically with attachments[], preserves draft on 500 retry, supports note-only plain: true, and auto-advances across locked queue', async () => {
    const backend = new FakeBackend();
    backend.workItems = [];
    backend.inbox = [];

    const item1 = makeWorkItem({
      id: 'wi_q_1',
      title: '队列第 1 件待决',
      pending_inbox_ids: ['inb_q_1'],
      waiting_since: '2026-12-22T07:00:00.000Z',
    });
    const item2 = makeWorkItem({
      id: 'wi_q_2',
      owner_bot_id: SEED_BOT_IDS.researcher,
      owner_bot_name: 'Researcher',
      title: '队列第 2 件待决',
      pending_inbox_ids: ['inb_q_2'],
      waiting_since: '2026-12-22T07:30:00.000Z',
    });
    backend.workItems.push(item1, item2);
    backend.inbox.push(
      makeChoiceInbox({
        id: 'inb_q_1',
        title: '第 1 题是否附截图放行？',
        payload: {
          work_item_id: 'wi_q_1',
          question: '第 1 题是否附截图放行？',
          options: [{ id: 'ship', label: '立即放行', recommended: true }],
        },
      }),
      makeChoiceInbox({
        id: 'inb_q_2',
        bot_id: SEED_BOT_IDS.researcher,
        title: '第 2 题是否开启灰度？',
        payload: {
          work_item_id: 'wi_q_2',
          question: '第 2 题是否开启灰度？',
          options: [
            { id: 'canary', label: '开启 10% 灰度', recommended: true },
          ],
        },
      }),
    );

    const user = userEvent.setup();
    mountLiveDeck(backend, '/mission-control');

    act(() => {
      getOverlaysActions().openDeckItem('wi_q_1', ['wi_q_1', 'wi_q_2'], {
        scopedQueue: true,
      });
    });

    const dialog = await screen.findByTestId('deck-dialog');
    expect(
      await within(dialog).findByTestId('deck-queue-counter'),
    ).toHaveTextContent('1 / 2');

    // 1. 「只补充」提交 plain: true 评论，不改变 needs_you
    await user.click(within(dialog).getByTestId('decision-mode-note'));
    await user.type(
      within(dialog).getByTestId('decision-reply-input'),
      '补充核对记录',
    );
    await user.click(within(dialog).getByTestId('decision-submit-btn'));
    await waitFor(() => {
      const cmtReq = backend.requests.find(
        (r) => r.method === 'POST' && r.path === '/v1/items/wi_q_1/comments',
      );
      expect(cmtReq?.body).toMatchObject({
        body: '补充核对记录',
        plain: true,
      });
    });
    expect(backend.inbox.find((i) => i.id === 'inb_q_1')?.state).toBe(
      'pending',
    );

    // 2. 切回「决定」模式，上传附件 -> 首次 500 保留草稿并暴露重试 -> 重试原子发送 attachments[]（零额外评论写）
    await user.click(within(dialog).getByTestId('decision-mode-decide'));
    const fileInput = screen.getByTestId<HTMLInputElement>(
      'deck-attachment-file-input',
    );
    await user.upload(
      fileInput,
      new File(['png-bytes'], 'gate-proof.png', { type: 'image/png' }),
    );
    await waitFor(() => {
      expect(
        within(dialog).getByTestId('decision-draft-attachments'),
      ).toHaveTextContent('gate-proof.png');
    });

    const commentsBeforeResolve = backend.requests.filter(
      (r) => r.method === 'POST' && r.path === '/v1/items/wi_q_1/comments',
    ).length;

    backend.failNext(
      (req) =>
        req.method === 'POST' && req.path === '/v1/inbox/inb_q_1/resolve',
      { status: 500, code: 'A0001' },
    );
    await user.click(within(dialog).getByTestId('decision-option-ship'));
    expect(
      await within(dialog).findByTestId('decision-submit-error'),
    ).toBeInTheDocument();

    const firstResolve = backend.requests.find(
      (r) => r.method === 'POST' && r.path === '/v1/inbox/inb_q_1/resolve',
    );
    const firstIdem =
      firstResolve?.headers?.['idempotency-key'] ??
      firstResolve?.headers?.['Idempotency-Key'];
    expect(firstIdem).toBeTruthy();

    await user.click(within(dialog).getByTestId('decision-retry-btn'));
    await waitFor(() => {
      expect(backend.inbox.find((i) => i.id === 'inb_q_1')?.state).toBe(
        'resolved',
      );
    });

    const resolveReqs = backend.requests.filter(
      (r) => r.method === 'POST' && r.path === '/v1/inbox/inb_q_1/resolve',
    );
    expect(resolveReqs).toHaveLength(2);
    expect(
      resolveReqs[1]?.headers?.['idempotency-key'] ??
        resolveReqs[1]?.headers?.['Idempotency-Key'],
    ).toBe(firstIdem);
    const resolvedBody = resolveReqs[1]?.body as Record<string, unknown>;
    expect(resolvedBody).toMatchObject({
      kind: 'choice',
      decision: 'selected',
      selected_option_ids: ['ship'],
    });
    expect(Array.isArray(resolvedBody.attachments)).toBe(true);
    expect((resolvedBody.attachments as string[]).length).toBe(1);
    expect(
      backend.requests.filter(
        (r) => r.method === 'POST' && r.path === '/v1/items/wi_q_1/comments',
      ),
    ).toHaveLength(commentsBeforeResolve);

    // 3. 点击「下一件」推进至第 2 件待决（跨 Bot 队列）
    await user.click(
      await within(dialog).findByTestId('deck-next-primary-btn'),
    );
    await waitFor(() => {
      expect(within(dialog).getByTestId('deck-item-title')).toHaveTextContent(
        '队列第 2 件待决',
      );
    });
  });

  it('handles 409 conflict gracefully without red alert and closes Deck on back shortcut without changing URL', async () => {
    const backend = new FakeBackend();
    backend.workItems = [
      makeWorkItem({ id: 'wi_409', pending_inbox_ids: ['inb_409'] }),
    ];
    backend.inbox = [
      makeChoiceInbox({
        id: 'inb_409',
        payload: {
          work_item_id: 'wi_409',
          question: '并发冲突测试？',
          options: [{ id: 'ok', label: '同意', recommended: true }],
        },
      }),
    ];

    const user = userEvent.setup();
    mountLiveDeck(backend, '/mission-control');

    act(() => {
      getOverlaysActions().openDeckItem('wi_409');
    });

    const dialog = await screen.findByTestId('deck-dialog');
    const optionOk = await within(dialog).findByTestId('decision-option-ok');
    backend.failNext(
      (req) =>
        req.method === 'POST' && req.path === '/v1/inbox/inb_409/resolve',
      { status: 409, code: 'B2013' },
    );
    await user.click(optionOk);

    await waitFor(() => {
      expect(within(dialog).getByTestId('deck-decision-zone')).toHaveAttribute(
        'data-conflict-resolved',
        'true',
      );
      expect(
        within(dialog).getByTestId('decision-input-conflict'),
      ).toBeInTheDocument();
    });
    expect(screen.queryByRole('alert')).toBeNull();

    // Alt+ArrowLeft (browser back shortcut) closes Deck first without navigating away
    await user.keyboard('{Alt>}{ArrowLeft}{/Alt}');
    await waitFor(() => {
      expect(getOverlaysState().deck).toBeNull();
    });
    expect(screen.getByTestId('location-probe')).toHaveTextContent(
      '/mission-control',
    );
  });

  it('supports non-needs_you follow-up comments and overflow menu force-complete & delete actions', async () => {
    const backend = new FakeBackend();
    backend.workItems = [
      makeWorkItem({
        id: 'wi_inprog',
        title: '进行中的联调任务',
        status: 'in_progress',
        pending_inbox_count: 0,
        pending_inbox_ids: [],
      }),
    ];
    backend.inbox = [];

    const user = userEvent.setup();
    mountLiveDeck(backend, '/mission-control');

    act(() => {
      getOverlaysActions().openDeckItem('wi_inprog');
    });

    const dialog = await screen.findByTestId('deck-dialog');
    // 1. 非待决「接着说」默认唤醒（plain: false）
    const followInput = await within(dialog).findByTestId(
      'deck-followup-input',
    );
    await user.type(followInput, '请顺手验证暗黑主题');
    await user.click(within(dialog).getByTestId('deck-followup-submit-btn'));
    await waitFor(() => {
      const req = backend.requests.find(
        (r) => r.method === 'POST' && r.path === '/v1/items/wi_inprog/comments',
      );
      expect(req?.body).toMatchObject({
        body: '请顺手验证暗黑主题',
        plain: false,
      });
    });

    // 2. 右上角 ⋯ 菜单：强制完成（携带原因）
    await user.click(within(dialog).getByTestId('deck-overflow-trigger'));
    await user.click(await screen.findByTestId('deck-overflow-force-complete'));
    await user.type(
      await within(dialog).findByTestId('deck-inline-reason-input'),
      '已由人工验收确认完成',
    );
    await user.click(
      within(dialog).getByTestId('deck-inline-confirm-reason-btn'),
    );
    await waitFor(() => {
      const patchReq = backend.requests.find(
        (r) => r.method === 'PATCH' && r.path === '/v1/items/wi_inprog',
      );
      expect(patchReq?.body).toMatchObject({
        status: 'done',
        force: true,
        force_reason: '已由人工验收确认完成',
      });
    });

    // 3. 右上角 ⋯ 菜单：删除任务（二次确认）-> 删除并关闭一叠
    await user.click(within(dialog).getByTestId('deck-overflow-trigger'));
    await user.click(await screen.findByTestId('deck-overflow-delete'));
    await user.click(
      await within(dialog).findByTestId('deck-inline-confirm-delete-btn'),
    );
    await waitFor(() => {
      expect(
        backend.requests.some(
          (r) => r.method === 'DELETE' && r.path === '/v1/items/wi_inprog',
        ),
      ).toBe(true);
      expect(getOverlaysState().deck).toBeNull();
    });
  });

  it('P1-1: hydrates cold-loading choice inbox before resolving when clicking an option from detail.active_ask instead of degrading to empty /comments', async () => {
    const backend = new FakeBackend();
    backend.workItems = [
      makeWorkItem({
        id: 'wi_cold_1',
        title: '冷加载选项点击回归',
        pending_inbox_ids: ['inb_cold_1'],
        active_ask: {
          comment_id: 'cmt_ask_1',
          inbox_item_id: 'inb_cold_1',
          question: '冷加载窗口直接点选项？',
          state: 'pending',
          multi_select: false,
          options: [
            { id: 'fast', label: '立即执行', recommended: true },
            { id: 'later', label: '稍后再说', recommended: false },
          ],
          created_at: '2026-12-22T08:00:00.000Z',
        },
      }),
    ];
    backend.inbox = [
      makeChoiceInbox({
        id: 'inb_cold_1',
        title: '冷加载窗口直接点选项？',
        payload: {
          work_item_id: 'wi_cold_1',
          question: '冷加载窗口直接点选项？',
          options: [
            { id: 'fast', label: '立即执行', recommended: true },
            { id: 'later', label: '稍后再说', recommended: false },
          ],
        },
      }),
    ];

    const shell = createTestShell(backend);
    const baseFetch = shell.shellOptions.fetch;
    if (!baseFetch) throw new Error('missing fetch');
    let inboxGetCount = 0;
    let releaseFirstInboxGet!: () => void;
    const firstInboxGate = new Promise<void>((resolve) => {
      releaseFirstInboxGet = resolve;
    });

    shell.shellOptions.fetch = async (input, init) => {
      const url = new URL(
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.href
            : input.url,
      );
      if (url.pathname === '/v1/inbox/inb_cold_1') {
        inboxGetCount += 1;
        // 挂起首轮背景拉取，确保用户点击选项时 activeChoiceInbox 仍为 null
        if (inboxGetCount === 1) {
          await firstInboxGate;
        }
      }
      return baseFetch(input, init);
    };

    const user = userEvent.setup();
    renderWithProviders(
      <>
        <LocationProbe />
        <LiveDeckOverlay />
      </>,
      { route: '/mission-control', shell },
    );

    act(() => {
      getOverlaysActions().openDeckItem('wi_cold_1');
    });

    const dialog = await screen.findByTestId('deck-dialog');
    const fastBtn = await within(dialog).findByTestId('decision-option-fast');

    // 在背景 GET /v1/inbox/inb_cold_1 尚未返回时点击单选选项 -> 显式补拉后走 /resolve，0 次误写 /comments
    await user.click(fastBtn);
    await waitFor(() => {
      expect(backend.inbox.find((i) => i.id === 'inb_cold_1')?.state).toBe(
        'resolved',
      );
    });
    const resolveReq = backend.requests.find(
      (r) => r.method === 'POST' && r.path === '/v1/inbox/inb_cold_1/resolve',
    );
    expect(resolveReq?.body).toMatchObject({
      kind: 'choice',
      decision: 'selected',
      selected_option_ids: ['fast'],
    });
    expect(
      backend.requests.filter(
        (r) => r.method === 'POST' && r.path === '/v1/items/wi_cold_1/comments',
      ),
    ).toHaveLength(0);

    releaseFirstInboxGet();
  });

  it('P1-2: preserves user draft on 409 IDEMPOTENCY_CONFLICT and mints a fresh Idempotency-Key on retry', async () => {
    const backend = new FakeBackend();
    backend.workItems = [
      makeWorkItem({
        id: 'wi_idem_409',
        pending_inbox_ids: ['inb_idem_409'],
      }),
    ];
    backend.inbox = [
      makeChoiceInbox({
        id: 'inb_idem_409',
        payload: {
          work_item_id: 'wi_idem_409',
          question: '幂等冲突保稿测试？',
          multi_select: true,
          options: [{ id: 'opt_1', label: '确认方案', recommended: true }],
        },
      }),
    ];

    const user = userEvent.setup();
    mountLiveDeck(backend, '/mission-control');
    act(() => {
      getOverlaysActions().openDeckItem('wi_idem_409');
    });

    const dialog = await screen.findByTestId('deck-dialog');
    await user.click(
      await within(dialog).findByTestId('decision-option-opt_1'),
    );
    await user.type(
      within(dialog).getByTestId('decision-reply-input'),
      '关键备注不可丢失',
    );

    backend.failNext(
      (r) => r.method === 'POST' && r.path === '/v1/inbox/inb_idem_409/resolve',
      { status: 409, code: 'IDEMPOTENCY_CONFLICT' },
    );
    await user.click(within(dialog).getByTestId('decision-submit-btn'));

    // 409 IDEMPOTENCY_CONFLICT 绝不误判为他端已答，完整保留草稿并展示重试按钮
    expect(
      await within(dialog).findByTestId('decision-submit-error'),
    ).toBeInTheDocument();
    expect(within(dialog).queryByTestId('decision-input-conflict')).toBeNull();
    expect(within(dialog).getByTestId('decision-reply-input')).toHaveValue(
      '关键备注不可丢失',
    );

    // 点重试签发全新 Idempotency-Key 并成功收敛
    await user.click(within(dialog).getByTestId('decision-retry-btn'));
    await waitFor(() => {
      expect(backend.inbox.find((i) => i.id === 'inb_idem_409')?.state).toBe(
        'resolved',
      );
    });
    const resolveReqs = backend.requests.filter(
      (r) => r.method === 'POST' && r.path === '/v1/inbox/inb_idem_409/resolve',
    );
    expect(resolveReqs).toHaveLength(2);
    const key1 =
      resolveReqs[0]?.headers?.['idempotency-key'] ??
      resolveReqs[0]?.headers?.['Idempotency-Key'];
    const key2 =
      resolveReqs[1]?.headers?.['idempotency-key'] ??
      resolveReqs[1]?.headers?.['Idempotency-Key'];
    expect(key1).toBeTruthy();
    expect(key2).toBeTruthy();
    expect(key2).not.toBe(key1);
  });

  it('P1-3: retains Load earlier transcript pagination across work-item/comment refreshes', async () => {
    const backend = new FakeBackend();
    backend.workItems = [];
    backend.inbox = [];
    const session = backend.addSession({ title: '长对话分页保活' });
    backend.startRun(session.id, 'run_page_1');
    for (let i = 1; i <= 30; i += 1) {
      if (i % 2 === 1) {
        backend.appendOwnerMessage(session.id, `历史消息 #${i}`);
      } else {
        backend.appendItem(session.id, {
          type: 'message',
          role: 'assistant',
          content: [{ type: 'output_text', text: `历史消息 #${i}` }],
        });
      }
    }
    backend.endRun(session.id);

    const anchorRec = backend.recordsOf(session.id).find((r) => r.seq === 24);
    if (!anchorRec) throw new Error('missing seq 24');
    backend.workItems.push(
      makeWorkItem({
        id: 'wi_page_keep',
        session_id: session.id,
        pending_inbox_ids: ['inb_page_keep'],
        source: {
          session_id: session.id,
          node_id: anchorRec.node_id ?? 'seq-24',
          seq: anchorRec.seq,
          reachable: true,
        },
      }),
    );
    backend.inbox.push(
      makeChoiceInbox({
        id: 'inb_page_keep',
        session_id: session.id,
        payload: {
          work_item_id: 'wi_page_keep',
          question: '补充评论不抹掉翻页？',
          options: [{ id: 'yes', label: '确认', recommended: true }],
        },
      }),
    );

    const user = userEvent.setup();
    mountLiveDeck(backend, '/mission-control');
    act(() => {
      getOverlaysActions().openDeckItem('wi_page_keep');
    });

    const dialog = await screen.findByTestId('deck-dialog');
    const transcript = await within(dialog).findByTestId(
      'deck-readonly-transcript',
    );
    const loadEarlierBtn = await within(transcript).findByTestId(
      'deck-transcript-load-earlier',
    );
    await user.click(loadEarlierBtn);
    await waitFor(() => {
      expect(transcript).toHaveTextContent('历史消息 #1');
    });

    const recordsGetCountBeforeNote = backend.requests.filter(
      (r) =>
        r.method === 'GET' && r.path === `/v1/sessions/${session.id}/records`,
    ).length;

    // 提交「只补充」触发工作项与评论 query 刷新：右栏已展开的历史消息 #1 必须完整保留且不重拉
    await user.click(within(dialog).getByTestId('decision-mode-note'));
    await user.type(
      within(dialog).getByTestId('decision-reply-input'),
      '补充上下文不影响右栏翻页',
    );
    await user.click(within(dialog).getByTestId('decision-submit-btn'));
    await waitFor(() => {
      expect(
        backend.requests.some(
          (r) =>
            r.method === 'POST' && r.path === '/v1/items/wi_page_keep/comments',
        ),
      ).toBe(true);
    });

    expect(transcript).toHaveTextContent('历史消息 #1');
    expect(
      backend.requests.filter(
        (r) =>
          r.method === 'GET' && r.path === `/v1/sessions/${session.id}/records`,
      ),
    ).toHaveLength(recordsGetCountBeforeNote);
  });

  it('P1-4: resets session state on batched closeOverlays + openDeckItem and prevents stale in-flight delete from closing another card', async () => {
    const backend = new FakeBackend();
    backend.workItems = [
      makeWorkItem({
        id: 'wi_del_a',
        title: '待删除卡 A',
        status: 'in_progress',
        pending_inbox_count: 0,
        pending_inbox_ids: [],
      }),
      makeWorkItem({
        id: 'wi_keep_b',
        title: '已切换停留卡 B',
        status: 'in_progress',
        pending_inbox_count: 0,
        pending_inbox_ids: [],
      }),
    ];
    backend.inbox = [];

    const shell = createTestShell(backend);
    const baseFetch = shell.shellOptions.fetch;
    if (!baseFetch) throw new Error('missing fetch');
    let releaseDelete!: () => void;
    const deleteGate = new Promise<void>((resolve) => {
      releaseDelete = resolve;
    });

    shell.shellOptions.fetch = async (input, init) => {
      const url = new URL(
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.href
            : input.url,
      );
      if (init?.method === 'DELETE' && url.pathname === '/v1/items/wi_del_a') {
        await deleteGate;
      }
      return baseFetch(input, init);
    };

    const user = userEvent.setup();
    renderWithProviders(
      <>
        <LocationProbe />
        <LiveDeckOverlay />
      </>,
      { route: '/mission-control', shell },
    );

    // 1. 打开 wi_del_a 并触发删除（DELETE 在途）
    act(() => {
      getOverlaysActions().openDeckItem('wi_del_a', ['wi_del_a'], {
        scopedQueue: true,
      });
    });
    const dialog = await screen.findByTestId('deck-dialog');
    await within(dialog).findByTestId('deck-item-title');
    await user.click(within(dialog).getByTestId('deck-overflow-trigger'));
    await user.click(await screen.findByTestId('deck-overflow-delete'));
    await user.click(
      await within(dialog).findByTestId('deck-inline-confirm-delete-btn'),
    );

    // 2. 在 DELETE 返回前，先同步批处理切到 wi_keep_b（不关闭一叠而是通过 setDeckItem 停留卡 B）
    act(() => {
      getOverlaysActions().setDeckItem('wi_keep_b', ['wi_del_a', 'wi_keep_b']);
    });
    await waitFor(() => {
      expect(within(dialog).getByTestId('deck-item-title')).toHaveTextContent(
        '已切换停留卡 B',
      );
    });

    // 3. 放行 wi_del_a 的 DELETE 回包：不得误关一叠，仍稳停在卡 B
    releaseDelete();
    await waitFor(() => {
      expect(
        backend.requests.some(
          (r) => r.method === 'DELETE' && r.path === '/v1/items/wi_del_a',
        ),
      ).toBe(true);
    });
    expect(getOverlaysState().deck?.itemId).toBe('wi_keep_b');
    expect(screen.getByTestId('deck-item-title')).toHaveTextContent(
      '已切换停留卡 B',
    );

    // 4. 同步批处理 closeOverlays() + openDeckItem() 递增 openSeq 彻底重挂会话
    const prevOpenSeq = getOverlaysState().deck?.openSeq ?? 0;
    act(() => {
      getOverlaysActions().closeOverlays();
      getOverlaysActions().openDeckItem('wi_keep_b');
    });
    expect(getOverlaysState().deck?.openSeq).toBeGreaterThan(prevOpenSeq);
  });

  it('P2: renders LiveDeckOverlay cleanly in English locale with zero CJK residue', async () => {
    const cjk = /[\u4e00-\u9fff]/;
    getPrefsActions().setLocale('en');
    const backend = new FakeBackend();
    const session = backend.addSession({ title: 'Release checklist' });
    backend.startRun(session.id, 'run_en_1');
    backend.appendOwnerMessage(session.id, 'Please review release scope.');
    backend.endRun(session.id);

    backend.workItems = [
      makeWorkItem({
        id: 'wi_en_1',
        title: 'Confirm desktop rollout window',
        done_means: 'All checks green and telemetry stable',
        session_id: session.id,
        pending_inbox_ids: ['inb_en_1'],
      }),
    ];
    backend.inbox = [
      makeChoiceInbox({
        id: 'inb_en_1',
        session_id: session.id,
        title: 'Ship desktop build now?',
        payload: {
          work_item_id: 'wi_en_1',
          question: 'Ship desktop build now?',
          options: [
            { id: 'now', label: 'Ship now', recommended: true },
            { id: 'later', label: 'Defer to tomorrow', recommended: false },
          ],
        },
      }),
    ];

    mountLiveDeck(backend, '/mission-control');
    act(() => {
      getOverlaysActions().openDeckItem('wi_en_1');
    });

    const dialog = await screen.findByTestId('deck-dialog');
    expect(
      await within(dialog).findByTestId('deck-item-title'),
    ).toHaveTextContent('Confirm desktop rollout window');
    await waitFor(() => {
      expect(
        within(dialog).getByTestId('deck-readonly-transcript'),
      ).toHaveTextContent('Please review release scope.');
    });
    expect(dialog.textContent).not.toMatch(cjk);
  });

  it('R2-1: isolates earlier and later transcript pagination abort controllers when triggered concurrently', async () => {
    const backend = new FakeBackend();
    backend.workItems = [];
    backend.inbox = [];
    const session = backend.addSession({ title: '双向并发翻页测试' });
    backend.startRun(session.id, 'run_bi_page');
    for (let i = 1; i <= 40; i += 1) {
      if (i % 2 === 1) {
        backend.appendOwnerMessage(session.id, `并发分页消息 #${i}`);
      } else {
        backend.appendItem(session.id, {
          type: 'message',
          role: 'assistant',
          content: [{ type: 'output_text', text: `并发分页消息 #${i}` }],
        });
      }
    }
    backend.endRun(session.id);

    const anchorRec = backend.recordsOf(session.id).find((r) => r.seq === 20);
    if (!anchorRec) throw new Error('missing seq 20');
    backend.workItems.push(
      makeWorkItem({
        id: 'wi_bi_page',
        status: 'in_progress',
        pending_inbox_count: 0,
        pending_inbox_ids: [],
        session_id: session.id,
        source: {
          session_id: session.id,
          node_id: anchorRec.node_id ?? 'seq-20',
          seq: anchorRec.seq,
          reachable: true,
        },
      }),
    );

    const shell = createTestShell(backend);
    const baseFetch = shell.shellOptions.fetch;
    if (!baseFetch) throw new Error('missing fetch');

    let releaseEarlier!: () => void;
    let releaseLater!: () => void;
    const earlierGate = new Promise<void>((resolve) => {
      releaseEarlier = resolve;
    });
    const laterGate = new Promise<void>((resolve) => {
      releaseLater = resolve;
    });
    let earlierSignal: AbortSignal | null | undefined;
    let laterSignal: AbortSignal | null | undefined;

    shell.shellOptions.fetch = async (input, init) => {
      const url = new URL(
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.href
            : input.url,
      );
      if (url.pathname === `/v1/sessions/${session.id}/records`) {
        if (url.searchParams.has('before_seq')) {
          earlierSignal = init?.signal;
          await earlierGate;
        } else if (url.searchParams.has('after_seq')) {
          laterSignal = init?.signal;
          await laterGate;
        }
      }
      return baseFetch(input, init);
    };

    const user = userEvent.setup();
    renderWithProviders(
      <>
        <LocationProbe />
        <LiveDeckOverlay />
      </>,
      { route: '/mission-control', shell },
    );

    act(() => {
      getOverlaysActions().openDeckItem('wi_bi_page');
    });

    const dialog = await screen.findByTestId('deck-dialog');
    const transcript = await within(dialog).findByTestId(
      'deck-readonly-transcript',
    );
    const loadEarlierBtn = await within(transcript).findByTestId(
      'deck-transcript-load-earlier',
    );
    const loadLaterBtn = await within(transcript).findByTestId(
      'deck-transcript-load-later',
    );

    // 并发点击「加载更早」与「加载后续」：两条请求互不中止
    await user.click(loadEarlierBtn);
    await user.click(loadLaterBtn);

    expect(earlierSignal?.aborted).toBe(false);
    expect(laterSignal?.aborted).toBe(false);

    releaseEarlier();
    releaseLater();

    await waitFor(() => {
      expect(transcript).toHaveTextContent('并发分页消息 #1');
      expect(transcript).toHaveTextContent('并发分页消息 #40');
    });
    expect(
      within(transcript).queryByTestId('deck-transcript-load-earlier'),
    ).toBeNull();
    expect(
      within(transcript).queryByTestId('deck-transcript-load-later'),
    ).toBeNull();
  });

  it('pushes navStack on subtask drill-down, pops back to parent on back shortcut before closing, and resolves ancestor breadcrumb on cold-open', async () => {
    const backend = new FakeBackend();
    backend.workItems = [];
    backend.inbox = [];

    const rootItem = makeWorkItem({
      id: 'wi_root_nav',
      parent_item_id: null,
      depth: 0,
      title: '根任务：全仓体验优化',
      status: 'in_progress',
      pending_inbox_count: 0,
      pending_inbox_ids: [],
    });
    const parentItem = makeWorkItem({
      id: 'wi_parent_nav',
      parent_item_id: 'wi_root_nav',
      depth: 1,
      title: '父任务：一叠导航与贴图',
      status: 'in_progress',
      pending_inbox_count: 0,
      pending_inbox_ids: [],
    });
    const childItem = makeWorkItem({
      id: 'wi_child_nav',
      parent_item_id: 'wi_parent_nav',
      depth: 2,
      title: '子任务：补齐返父按钮',
      status: 'in_progress',
      pending_inbox_count: 0,
      pending_inbox_ids: [],
    });
    backend.workItems.push(rootItem, parentItem, childItem);

    const user = userEvent.setup();
    mountLiveDeck(backend, '/mission-control');

    // 1. 打开父任务并下钻到子任务 -> 栈中压入父任务
    act(() => {
      getOverlaysActions().openDeckItem('wi_parent_nav');
    });

    const dialog = await screen.findByTestId('deck-dialog');
    await waitFor(() => {
      expect(within(dialog).getByTestId('deck-item-title')).toHaveTextContent(
        '父任务：一叠导航与贴图',
      );
    });

    await user.click(
      await within(dialog).findByTestId('deck-subtask-wi_child_nav'),
    );
    await waitFor(() => {
      expect(within(dialog).getByTestId('deck-item-title')).toHaveTextContent(
        '子任务：补齐返父按钮',
      );
    });

    // 顶部面包屑应展示「根任务 › 父任务」
    const breadcrumb = await within(dialog).findByTestId(
      'deck-parent-breadcrumb',
    );
    await waitFor(() => {
      expect(breadcrumb).toHaveTextContent('根任务：全仓体验优化');
      expect(breadcrumb).toHaveTextContent('父任务：一叠导航与贴图');
    });

    // 2. 首次按返回快捷键（Alt+← / ⌘[）：优先弹出栈退回父任务，绝不关闭 Deck
    const backKeyEvent = new KeyboardEvent('keydown', {
      key: 'ArrowLeft',
      code: 'ArrowLeft',
      altKey: true,
      bubbles: true,
      cancelable: true,
    });
    const macBackEvent = new KeyboardEvent('keydown', {
      key: '[',
      code: 'BracketLeft',
      metaKey: true,
      bubbles: true,
      cancelable: true,
    });
    act(() => {
      window.dispatchEvent(isMac() ? macBackEvent : backKeyEvent);
    });

    await waitFor(() => {
      expect(within(dialog).getByTestId('deck-item-title')).toHaveTextContent(
        '父任务：一叠导航与贴图',
      );
    });
    expect(getOverlaysState().deck).not.toBeNull();

    // 3. 栈空后再按一次返回快捷键：关闭 Deck 且不改 URL
    act(() => {
      window.dispatchEvent(
        new KeyboardEvent(
          'keydown',
          isMac()
            ? {
                key: '[',
                code: 'BracketLeft',
                metaKey: true,
                bubbles: true,
                cancelable: true,
              }
            : {
                key: 'ArrowLeft',
                code: 'ArrowLeft',
                altKey: true,
                bubbles: true,
                cancelable: true,
              },
        ),
      );
    });

    await waitFor(() => {
      expect(getOverlaysState().deck).toBeNull();
    });
    expect(screen.getByTestId('location-probe')).toHaveTextContent(
      '/mission-control',
    );

    // 4. 冷打开孙任务（未经过父任务下钻）：仍通过 parent_item_id 解析出祖先面包屑并可一键跳转根任务
    act(() => {
      getOverlaysActions().openDeckItem('wi_child_nav');
    });
    const coldDialog = await screen.findByTestId('deck-dialog');
    await waitFor(() => {
      expect(
        within(coldDialog).getByTestId('deck-item-title'),
      ).toHaveTextContent('子任务：补齐返父按钮');
    });
    const coldBreadcrumb = await within(coldDialog).findByTestId(
      'deck-parent-breadcrumb',
    );
    await waitFor(() => {
      expect(coldBreadcrumb).toHaveTextContent('根任务：全仓体验优化');
      expect(coldBreadcrumb).toHaveTextContent('父任务：一叠导航与贴图');
    });

    await user.click(
      within(coldDialog).getByTestId('deck-ancestor-wi_root_nav'),
    );
    await waitFor(() => {
      expect(
        within(coldDialog).getByTestId('deck-item-title'),
      ).toHaveTextContent('根任务：全仓体验优化');
    });
  });

  it('uploads pasted screenshots via POST /v1/items/{id}/attachments and localizes session.activity notices in Deck transcript', async () => {
    const backend = new FakeBackend();
    backend.workItems = [];
    backend.inbox = [];

    const session = backend.addSession({ title: 'UAT 专项排查' });
    backend.appendRecord(session.id, {
      kind: 'system.notice',
      data: {
        code: 'session.activity',
        text: '[UAT 专项] 长会话默认落底: Created (Planned)',
        metadata: {
          domain: 'work_item',
          verb: 'item_updated',
          entity_id: 'wi_paste_act',
          state: 'planned',
          subject_label: '[UAT 专项] 长会话默认落底',
          summary: 'Created (Planned)',
        },
      },
    });

    const item = makeWorkItem({
      id: 'wi_paste_act',
      title: '长会话默认落底',
      session_id: session.id,
      status: 'needs_you',
      pending_inbox_count: 1,
      pending_inbox_ids: ['inb_paste_act'],
    });
    backend.workItems.push(item);
    backend.inbox.push(
      makeChoiceInbox({
        id: 'inb_paste_act',
        session_id: session.id,
        payload: {
          work_item_id: 'wi_paste_act',
          question: '请补充现场截图',
          options: [],
        },
      }),
    );

    mountLiveDeck(backend, '/mission-control');
    act(() => {
      getOverlaysActions().openDeckItem('wi_paste_act');
    });

    const dialog = await screen.findByTestId('deck-dialog');
    const transcript = await within(dialog).findByTestId(
      'deck-readonly-transcript',
    );
    await waitFor(() => {
      expect(transcript).toHaveTextContent(
        '[UAT 专项] 长会话默认落底 · 已创建（已规划）',
      );
    });
    expect(transcript.textContent).not.toContain('Created (Planned)');

    // 在决策开放式输入框直接 Cmd+V 粘贴无文件名截图
    const input = await within(dialog).findByTestId('decision-reply-input');
    const screenshot = new File([new Uint8Array([137, 80, 78, 71])], '', {
      type: 'image/png',
    });
    const pasteEvent = new Event('paste', { bubbles: true, cancelable: true });
    Object.defineProperty(pasteEvent, 'clipboardData', {
      value: {
        files: [],
        items: [{ kind: 'file', getAsFile: () => screenshot }],
        types: ['Files'],
      },
    });
    fireEvent(input, pasteEvent);
    expect(pasteEvent.defaultPrevented).toBe(true);

    await waitFor(() => {
      expect(
        within(dialog).getByTestId('decision-draft-attachments'),
      ).toHaveTextContent(/pasted-image-\d+\.png/);
    });
    expect(
      backend.requests.some(
        (r) =>
          r.method === 'POST' &&
          r.path === '/v1/items/wi_paste_act/attachments',
      ),
    ).toBe(true);
  });

  it('guards Deck back shortcuts while a foreground dialog is open, skips redundant parent detail fetches when cached, and retains succeeded attachments on partial multi-file failure', async () => {
    const backend = new FakeBackend();
    backend.workItems = [];
    backend.inbox = [];

    const parentItem = makeWorkItem({
      id: 'wi_p_cache',
      parent_item_id: null,
      depth: 0,
      title: '父任务：缓存命中验证',
      status: 'in_progress',
      pending_inbox_count: 0,
      pending_inbox_ids: [],
    });
    const childItem = makeWorkItem({
      id: 'wi_c_cache',
      parent_item_id: 'wi_p_cache',
      depth: 1,
      title: '子任务：多文件上传校验',
      status: 'needs_you',
      pending_inbox_count: 1,
      pending_inbox_ids: ['inb_c_cache'],
    });
    backend.workItems.push(parentItem, childItem);
    backend.inbox.push(
      makeChoiceInbox({
        id: 'inb_c_cache',
        payload: {
          work_item_id: 'wi_c_cache',
          question: '请贴多张截图',
          options: [],
        },
      }),
    );

    const shell = createTestShell(backend);
    const baseFetch = backend.fetch;
    let uploadCalls = 0;
    shell.shellOptions.fetch = async (input, init) => {
      const target =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      if (
        init?.method === 'POST' &&
        target.includes('/v1/items/wi_c_cache/attachments')
      ) {
        uploadCalls += 1;
        if (uploadCalls === 2) {
          return new Response(
            JSON.stringify({
              error: { code: 'E500', message: 'storage error' },
            }),
            { status: 500, headers: { 'Content-Type': 'application/json' } },
          );
        }
      }
      return baseFetch(input, init);
    };

    const user = userEvent.setup();
    renderWithProviders(
      <>
        <LocationProbe />
        <LiveDeckOverlay />
      </>,
      { route: '/mission-control', shell },
    );

    act(() => {
      getOverlaysActions().openDeckItem('wi_p_cache');
    });

    const dialog = await screen.findByTestId('deck-dialog');
    await waitFor(() => {
      expect(within(dialog).getByTestId('deck-item-title')).toHaveTextContent(
        '父任务：缓存命中验证',
      );
    });
    const parentFetchesBeforeDrill = backend.requests.filter(
      (r) => r.method === 'GET' && r.path === '/v1/items/wi_p_cache',
    ).length;

    // 1. 下钻到子任务：父任务已在缓存中，绝不再发多余 GET /v1/items/wi_p_cache
    await user.click(
      await within(dialog).findByTestId('deck-subtask-wi_c_cache'),
    );
    await waitFor(() => {
      expect(within(dialog).getByTestId('deck-item-title')).toHaveTextContent(
        '子任务：多文件上传校验',
      );
    });
    expect(
      backend.requests.filter(
        (r) => r.method === 'GET' && r.path === '/v1/items/wi_p_cache',
      ),
    ).toHaveLength(parentFetchesBeforeDrill);

    // 2. 前景模态（dialog !== null）打开时，按返回快捷键绝不弹栈或关闭一叠
    act(() => {
      getOverlaysActions().openDialog('palette');
    });
    act(() => {
      window.dispatchEvent(
        new KeyboardEvent(
          'keydown',
          isMac()
            ? {
                key: '[',
                code: 'BracketLeft',
                metaKey: true,
                bubbles: true,
                cancelable: true,
              }
            : {
                key: 'ArrowLeft',
                code: 'ArrowLeft',
                altKey: true,
                bubbles: true,
                cancelable: true,
              },
        ),
      );
    });
    expect(getOverlaysState().deck?.itemId).toBe('wi_c_cache');
    act(() => {
      getOverlaysActions().openDialog(null);
    });

    // 3. 空文件与超限文件在 Base64 编码前即被拒绝，0 次上传请求
    const input = await within(dialog).findByTestId('decision-reply-input');
    const hugeFile = new File(['x'], 'too-big.bin', {
      type: 'application/octet-stream',
    });
    Object.defineProperty(hugeFile, 'size', { value: 20 * 1024 * 1024 + 5 });
    const hugePaste = new Event('paste', { bubbles: true, cancelable: true });
    Object.defineProperty(hugePaste, 'clipboardData', {
      value: { files: [hugeFile], items: [], types: ['Files'] },
    });
    fireEvent(input, hugePaste);
    await waitFor(() => {
      expect(
        within(dialog).getByTestId('decision-attachment-error'),
      ).toHaveTextContent('too-big.bin');
    });
    expect(
      backend.requests.filter((r) => r.path.endsWith('/attachments')),
    ).toHaveLength(0);

    // 4. 多文件上传：第 1 个成功、第 2 个服务端 500 -> 保留已成功的第 1 个附件
    const okFile = new File(['img-1'], 'kept-shot.png', { type: 'image/png' });
    const failFile = new File(['img-2'], 'bad-shot.png', { type: 'image/png' });
    const dropEvt = new Event('drop', { bubbles: true, cancelable: true });
    Object.defineProperty(dropEvt, 'dataTransfer', {
      value: { files: [okFile, failFile], items: [], types: ['Files'] },
    });
    fireEvent(within(dialog).getByTestId('decision-reply-dropzone'), dropEvt);

    await waitFor(() => {
      expect(
        within(dialog).getByTestId('decision-draft-attachments'),
      ).toHaveTextContent('kept-shot.png');
    });
    expect(
      within(dialog).getByTestId('decision-attachment-error'),
    ).toBeInTheDocument();
  });
});
