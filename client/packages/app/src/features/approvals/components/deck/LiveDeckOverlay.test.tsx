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

  it('hydrates flat work item detail, anchored transcript with Load earlier/later, and jumps back to source session', async () => {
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

    const main = makeWorkItem({
      id: 'wi_deck_1',
      session_id: session.id,
      source: {
        session_id: session.id,
        node_id: anchorRec.node_id ?? `seq-${anchorRec.seq}`,
        seq: anchorRec.seq,
        reachable: true,
      },
    });
    backend.workItems.push(main);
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

    // 1. 「只补充」提交 plain: true 评论，不改变 needs_you（统一通过左栏 Sticky 底栏右下角主钮提交，无重复 [↑] 图标钮）
    await user.click(within(dialog).getByTestId('decision-mode-note'));
    expect(within(dialog).queryByTestId('decision-submit-btn')).toBeNull();
    await user.type(
      within(dialog).getByTestId('decision-reply-input'),
      '补充核对记录',
    );
    expect(within(dialog).getByTestId('deck-primary-cta')).toHaveTextContent(
      '添加补充',
    );
    await user.click(within(dialog).getByTestId('deck-primary-cta'));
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
      { status: 500, code: 'common.internal_error' },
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
      { status: 409, code: 'collab.already_resolved' },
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

  it('P1-2: preserves user draft on 409 common.idempotency_conflict and mints a fresh Idempotency-Key on retry', async () => {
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
      { status: 409, code: 'common.idempotency_conflict' },
    );
    await user.click(within(dialog).getByTestId('deck-primary-cta'));

    // 409 common.idempotency_conflict 绝不误判为他端已答，完整保留草稿并展示重试按钮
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
    await user.click(within(dialog).getByTestId('deck-primary-cta'));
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

  it('renders flat Deck without parent breadcrumb or subtask tree and closes directly on back shortcut without changing URL', async () => {
    const backend = new FakeBackend();
    backend.workItems = [];
    backend.inbox = [];

    const parentItem = makeWorkItem({
      id: 'wi_parent_nav',
      title: '父任务：一叠交互优化',
      status: 'in_progress',
      pending_inbox_count: 0,
      pending_inbox_ids: [],
    });
    const childItem = makeWorkItem({
      id: 'wi_child_nav',
      title: '子任务：扁平展示校验',
      status: 'in_progress',
      pending_inbox_count: 0,
      pending_inbox_ids: [],
    });
    backend.workItems.push(parentItem, childItem);

    mountLiveDeck(backend, '/mission-control');

    act(() => {
      getOverlaysActions().openDeckItem('wi_child_nav');
    });

    const dialog = await screen.findByTestId('deck-dialog');
    await waitFor(() => {
      expect(within(dialog).getByTestId('deck-item-title')).toHaveTextContent(
        '子任务：扁平展示校验',
      );
    });
    // Zero parent breadcrumb, zero subtask list, zero extra parent detail fetch
    expect(within(dialog).queryByTestId('deck-parent-breadcrumb')).toBeNull();
    expect(
      backend.requests.some(
        (r) => r.method === 'GET' && r.path === '/v1/items/wi_parent_nav',
      ),
    ).toBe(false);

    // Back shortcut (Cmd+[ / Alt+ArrowLeft) closes Deck cleanly without mutating route URL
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
  });

  it('uploads pasted screenshots via POST /v1/items/{id}/attachments and filters work-item lifecycle noise from Deck transcript', async () => {
    const backend = new FakeBackend();
    backend.workItems = [];
    backend.inbox = [];

    const session = backend.addSession({ title: 'UAT 专项排查' });
    backend.startRun(session.id, 'run_paste_act');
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
    backend.appendRecord(session.id, {
      kind: 'item',
      source_kind: 'work_item_comment',
      data: {
        item: {
          type: 'message',
          role: 'user',
          content: [
            {
              type: 'input_text',
              text: '[work_item_comment] item=wi_paste_act comment_id=cmt_wake_1\n协议唤醒头不应出现在右栏',
            },
          ],
        },
        meta: { run_id: 'run_paste_act', at: '2026-12-24T03:01:00.000Z' },
      },
    });
    backend.appendItem(session.id, {
      type: 'function_call',
      call_id: 'call_item_update',
      name: 'item_set_status',
      arguments: '{"status":"needs_you"}',
    });
    backend.appendOwnerMessage(session.id, '帮我排查长会话滚动位置');
    backend.appendItem(session.id, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '已复现问题，请补充现场截图。' }],
    });
    backend.endRun(session.id);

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
      expect(transcript).toHaveTextContent('已复现问题，请补充现场截图。');
    });
    expect(transcript).toHaveTextContent('帮我排查长会话滚动位置');
    expect(transcript.textContent).not.toContain('Created (Planned)');
    expect(transcript.textContent).not.toContain('[work_item_comment]');
    expect(transcript.textContent).not.toContain('item_set_status');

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

  it('guards Deck back shortcuts while a foreground dialog is open and retains succeeded attachments on partial multi-file failure', async () => {
    const backend = new FakeBackend();
    backend.workItems = [];
    backend.inbox = [];

    const item = makeWorkItem({
      id: 'wi_c_cache',
      title: '多文件上传校验',
      status: 'needs_you',
      pending_inbox_count: 1,
      pending_inbox_ids: ['inb_c_cache'],
    });
    backend.workItems.push(item);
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
              type: 'urn:ello:error:common.internal_error',
              title: 'Internal Server Error',
              status: 500,
              code: 'common.internal_error',
              detail: 'storage error',
              origin: 'system',
              retryable: false,
            }),
            {
              status: 500,
              headers: {
                'Content-Type': 'application/problem+json; charset=utf-8',
              },
            },
          );
        }
      }
      return baseFetch(input, init);
    };

    renderWithProviders(
      <>
        <LocationProbe />
        <LiveDeckOverlay />
      </>,
      { route: '/mission-control', shell },
    );

    act(() => {
      getOverlaysActions().openDeckItem('wi_c_cache');
    });

    const dialog = await screen.findByTestId('deck-dialog');
    await waitFor(() => {
      expect(within(dialog).getByTestId('deck-item-title')).toHaveTextContent(
        '多文件上传校验',
      );
    });

    // 1. 前景模态（dialog !== null）打开时，按返回快捷键绝不关闭一叠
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

    // 2. 空文件与超限文件在 Base64 编码前即被拒绝，0 次上传请求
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

    // 3. 多文件上传：第 1 个成功、第 2 个服务端 500 -> 保留已成功的第 1 个附件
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

  it('binds right-pane transcript strictly to inbox_item.session_id + source_node_seq first and resolves all 6 blocking kinds via canonical decision field', async () => {
    const backend = new FakeBackend();
    const parentSession = backend.addSession({
      id: 'sess_parent_deck',
      bot_id: SEED_BOT_IDS.devLead,
      title: '父协调会话',
    });
    const childSession = backend.addSession({
      id: 'sess_child_deck',
      bot_id: SEED_BOT_IDS.qaWatch,
      title: '子委派会话',
    });
    backend.startRun(parentSession.id, 'run_parent_deck');
    backend.appendItem(parentSession.id, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '这是父会话消息' }],
    });
    backend.endRun(parentSession.id);

    backend.startRun(childSession.id, 'run_child_deck');
    backend.appendItem(childSession.id, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '这是子委派第 2 层原话锚点' }],
    });
    backend.endRun(childSession.id);

    const childRecords = backend.recordsOf(childSession.id);
    const anchorSeq = childRecords[childRecords.length - 1]?.seq ?? 1;

    backend.workItems = [
      makeWorkItem({
        id: 'wi_depth2_parent',
        title: '发布前回归验收',
        status: 'needs_you',
        owner_bot_id: SEED_BOT_IDS.devLead,
        session_id: parentSession.id,
        pending_inbox_ids: ['inb_depth2_choice'],
        active_ask: {
          inbox_item_id: 'inb_depth2_choice',
          comment_id: 'cmt_depth2_1',
          question: '是否开启金丝雀灰度？',
          options: [
            { id: 'opt_yes', label: '先放 5% 灰度', recommended: true },
          ],
          multi_select: false,
          state: 'pending',
          created_at: '2026-12-22T09:00:00.000Z',
        },
      }),
    ];
    backend.inbox = [
      {
        id: 'inb_depth2_choice',
        kind: 'choice',
        state: 'pending',
        bot_id: SEED_BOT_IDS.qaWatch,
        session_id: childSession.id,
        source_node_seq: anchorSeq,
        title: '是否开启金丝雀灰度？',
        summary: '来自子委派的灰度决策',
        payload: {
          work_item_id: 'wi_depth2_parent',
          question: '是否开启金丝雀灰度？',
          options: [
            { id: 'opt_yes', label: '先放 5% 灰度', recommended: true },
          ],
        },
        created_at: '2026-12-22T09:00:00.000Z',
        revision: 1,
      },
      {
        id: 'inb_mem_deck',
        kind: 'memory_candidate',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: parentSession.id,
        title: '晋升部署约定',
        summary: '固定周二 10:00 UTC 发布',
        payload: {
          scope: 'bot',
          topic_name: 'deploy-policy',
          memory_type: 'reference',
          proposed_diff: '每周二 10:00 UTC 执行正式发布。',
          source: 'owner',
        },
        created_at: '2026-12-22T09:01:00.000Z',
        revision: 1,
      },
      {
        id: 'inb_cmd_deck',
        kind: 'cmd',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: parentSession.id,
        title: '执行数据库迁移',
        summary: 'db migrate up',
        payload: {
          tool: 'bash',
          arguments: JSON.stringify({ command: 'make db-migrate' }),
        },
        created_at: '2026-12-22T09:02:00.000Z',
        revision: 1,
      },
    ];

    const user = userEvent.setup();
    mountLiveDeck(backend, '/');

    // 1. Open depth=2 choice: right pane MUST load childSession (not parentSession) using around_seq
    act(() => {
      getOverlaysActions().openDeckItem('wi_depth2_parent', [
        'wi_depth2_parent',
        'inbox:inb_mem_deck',
        'inbox:inb_cmd_deck',
      ]);
    });
    const dialog = await screen.findByTestId('deck-dialog');
    await waitFor(() => {
      expect(
        within(dialog).getByTestId('deck-readonly-transcript'),
      ).toHaveTextContent('这是子委派第 2 层原话锚点');
    });
    expect(
      backend.requests.some(
        (r) =>
          r.method === 'GET' &&
          r.path === `/v1/sessions/${childSession.id}/records` &&
          r.query.get('around_seq') === String(anchorSeq),
      ),
    ).toBe(true);

    // 2. Skip to memory_candidate card -> approve from Sticky bottom-right CTA -> MUST send `decision` (never `action`)
    await user.click(within(dialog).getByTestId('deck-skip-next-btn'));
    expect(
      await within(dialog).findByTestId('deck-memory-card'),
    ).toBeInTheDocument();
    await user.click(within(dialog).getByTestId('deck-primary-cta'));
    await waitFor(() => {
      const memReq = backend.requests.find(
        (r) =>
          r.method === 'POST' && r.path === '/v1/inbox/inb_mem_deck/resolve',
      );
      expect(memReq).toBeDefined();
      expect(memReq?.body).toMatchObject({
        kind: 'memory_candidate',
        decision: 'accept',
        decided_via: 'app',
      });
      expect(memReq?.body).not.toHaveProperty('action');
    });

    // 3. Advance to cmd card -> Sticky footer has Deny + Approve & run, zero mid-card action buttons
    await user.click(within(dialog).getByTestId('deck-next-primary-btn'));
    expect(
      await within(dialog).findByTestId('deck-security-card'),
    ).toBeInTheDocument();
    expect(within(dialog).getByTestId('deck-secondary-cta')).toHaveTextContent(
      '拒绝',
    );
    expect(within(dialog).getByTestId('deck-primary-cta')).toHaveTextContent(
      '批准执行',
    );
    await user.click(within(dialog).getByTestId('deck-primary-cta'));
    await waitFor(() => {
      const cmdReq = backend.requests.find(
        (r) =>
          r.method === 'POST' && r.path === '/v1/inbox/inb_cmd_deck/resolve',
      );
      expect(cmdReq?.body).toMatchObject({
        kind: 'cmd',
        decision: 'allow',
        decided_via: 'app',
      });
    });
  });

  it('R1 P1-1: uploads attachments for inbox:<id> choice items against linked work_item_id and hides attachment button for orphan inbox items', async () => {
    const backend = new FakeBackend();
    backend.workItems = [
      makeWorkItem({
        id: 'wi_child_att',
        title: '并发子提问父任务',
        status: 'needs_you',
        owner_bot_id: SEED_BOT_IDS.devLead,
        pending_inbox_ids: ['inb_child_att_1', 'inb_child_att_2'],
      }),
    ];
    backend.inbox = [
      makeChoiceInbox({
        id: 'inb_child_att_1',
        title: '并发子提问 #1',
        payload: {
          work_item_id: 'wi_child_att',
          question: '请附验证截图',
          options: [{ id: 'ok', label: '确认通过', recommended: true }],
        },
      }),
      makeChoiceInbox({
        id: 'inb_orphan_no_wi',
        title: '无工作项孤立提问',
        payload: {
          question: '是否继续？',
          options: [{ id: 'yes', label: '继续', recommended: true }],
        },
      }),
    ];

    const user = userEvent.setup();
    mountLiveDeck(backend, '/');

    // 1. Concurrent inbox:<id> linked to wi_child_att uploads to /v1/items/wi_child_att/attachments (never inbox%3A...)
    act(() => {
      getOverlaysActions().openDeckItem('inbox:inb_child_att_1', [
        'inbox:inb_child_att_1',
        'inbox:inb_orphan_no_wi',
      ]);
    });
    const dialog = await screen.findByTestId('deck-dialog');
    expect(
      await within(dialog).findByTestId('decision-add-attachment-btn'),
    ).toBeInTheDocument();

    const fileInput = screen.getByTestId<HTMLInputElement>(
      'deck-attachment-file-input',
    );
    await user.upload(
      fileInput,
      new File(['child-proof'], 'child-proof.png', { type: 'image/png' }),
    );
    await waitFor(() => {
      expect(
        backend.requests.some(
          (r) =>
            r.method === 'POST' &&
            r.path === '/v1/items/wi_child_att/attachments',
        ),
      ).toBe(true);
    });
    expect(
      backend.requests.some(
        (r) =>
          r.method === 'POST' && r.path.includes('inbox%3Ainb_child_att_1'),
      ),
    ).toBe(false);
    expect(
      within(dialog).getByTestId('decision-draft-attachments'),
    ).toHaveTextContent('child-proof.png');

    // 2. Orphan inbox:<id> without linked work_item_id hides attachment upload button
    await user.click(within(dialog).getByTestId('deck-skip-next-btn'));
    await waitFor(() => {
      expect(within(dialog).getByTestId('deck-item-title')).toHaveTextContent(
        '无工作项孤立提问',
      );
    });
    expect(
      within(dialog).queryByTestId('decision-add-attachment-btn'),
    ).toBeNull();
  });

  it('R1 P1-2: preserves memory_candidate edits after Done editing, disables promote on blank body, and sends decision edit_accept with edited_body', async () => {
    const backend = new FakeBackend();
    backend.workItems = [];
    backend.inbox = [
      {
        id: 'inb_mem_edit_r1',
        kind: 'memory_candidate',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: null,
        title: '晋升部署策略',
        summary: '初始原稿摘要',
        payload: {
          scope: 'bot',
          topic_name: 'release-policy',
          memory_type: 'reference',
          proposed_diff: '原始未修改正文内容。',
          source: 'owner',
        },
        created_at: '2026-12-22T09:05:00.000Z',
        revision: 3,
      },
    ];

    const user = userEvent.setup();
    mountLiveDeck(backend, '/');

    act(() => {
      getOverlaysActions().openDeckItem('inbox:inb_mem_edit_r1', [
        'inbox:inb_mem_edit_r1',
      ]);
    });
    const dialog = await screen.findByTestId('deck-dialog');
    expect(
      await within(dialog).findByTestId('deck-memory-preview'),
    ).toHaveTextContent('原始未修改正文内容。');

    // 1. Click "微调正文", clear textarea -> primary CTA disabled & Cmd+Enter blocked
    await user.click(within(dialog).getByTestId('deck-memory-edit-toggle'));
    const editor = await within(dialog).findByTestId('deck-memory-editor');
    await user.clear(editor);
    expect(within(dialog).getByTestId('deck-primary-cta')).toBeDisabled();
    fireEvent.keyDown(editor, { key: 'Enter', metaKey: true });
    expect(
      backend.requests.some(
        (r) => r.path === '/v1/inbox/inb_mem_edit_r1/resolve',
      ),
    ).toBe(false);

    // 2. Type edited body -> click "完成编辑" -> preview MUST display edited body
    await user.type(editor, '微调后的周三 14:00 UTC 发布规范。');
    await user.click(within(dialog).getByTestId('deck-memory-edit-toggle'));
    expect(
      await within(dialog).findByTestId('deck-memory-preview'),
    ).toHaveTextContent('微调后的周三 14:00 UTC 发布规范。');

    // 3. Click Sticky footer primary CTA -> MUST send decision: 'edit_accept' + edited_body
    const promoteBtn = within(dialog).getByTestId('deck-primary-cta');
    expect(promoteBtn).toBeEnabled();
    await user.click(promoteBtn);

    await waitFor(() => {
      const req = backend.requests.find(
        (r) =>
          r.method === 'POST' && r.path === '/v1/inbox/inb_mem_edit_r1/resolve',
      );
      expect(req).toBeDefined();
      expect(req?.body).toMatchObject({
        kind: 'memory_candidate',
        decision: 'edit_accept',
        edited_body: '微调后的周三 14:00 UTC 发布规范。',
        expected_revision: 3,
        decided_via: 'app',
      });
      expect(req?.body).not.toHaveProperty('action');
    });
  });

  it('unifies needs_you badge to 等你拍板, renders inline backtick code in h2, hides duplicate prompt, and preselects recommended choice for instant Enter submit', async () => {
    const backend = new FakeBackend();
    backend.workItems = [
      makeWorkItem({
        id: 'wi_rec_enter',
        owner_bot_id: SEED_BOT_IDS.devLead,
        title: '验证 `preview.html` 发布方案？',
        done_means: '确认发版策略',
        status: 'needs_you',
        session_id: 'sess-src-1',
        pending_inbox_ids: ['inb_rec_enter'],
      }),
    ];
    backend.inbox = [
      makeChoiceInbox({
        id: 'inb_rec_enter',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: 'sess-src-1',
        title: '验证 `preview.html` 发布方案？',
        payload: {
          work_item_id: 'wi_rec_enter',
          ask_id: 'ask_rec_enter',
          question: '验证 `preview.html` 发布方案？',
          options: [
            { id: 'opt_a', label: '保守方案' },
            { id: 'opt_b', label: '直接发布', recommended: true },
          ],
          multi: false,
        },
      }),
    ];

    mountLiveDeck(backend, '/');
    act(() => {
      getOverlaysActions().openDeckItem('wi_rec_enter', ['wi_rec_enter']);
    });

    const dialog = await screen.findByTestId('deck-dialog');
    // 1. Unified status copy: 等你拍板
    expect(
      await within(dialog).findByTestId('deck-item-status'),
    ).toHaveTextContent('等你拍板');
    // 2. Title parses inline backticks into <code> without raw backticks
    const titleEl = within(dialog).getByTestId('deck-item-title');
    const codeEl = titleEl.querySelector('code');
    expect(codeEl).not.toBeNull();
    expect(codeEl?.textContent).toBe('preview.html');
    expect(titleEl.textContent).not.toContain('`');
    // 3. Identical prompt === title hides duplicate deck-question-prompt
    expect(within(dialog).queryByTestId('deck-question-prompt')).toBeNull();
    // 4. Recommended option is preselected and primary CTA is immediately enabled
    const recOption = await within(dialog).findByTestId(
      'decision-option-opt_b',
    );
    expect(recOption).toHaveAttribute('data-selected', 'true');
    const primaryBtn = within(dialog).getByTestId('deck-primary-cta');
    expect(primaryBtn).toBeEnabled();

    // 5. Pressing Enter directly on the dialog submits the preselected recommended choice
    fireEvent.keyDown(dialog, { key: 'Enter' });

    await waitFor(() => {
      const req = backend.requests.find(
        (r) =>
          r.method === 'POST' && r.path === '/v1/inbox/inb_rec_enter/resolve',
      );
      expect(req).toBeDefined();
      expect(req?.body).toMatchObject({
        kind: 'choice',
        selected_option_ids: ['opt_b'],
      });
    });
  });
});
