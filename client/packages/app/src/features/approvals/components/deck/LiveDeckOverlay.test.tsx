import { act, cleanup, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useLocation } from 'react-router';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { resetPersistedDeckDrafts } from './deck-live-helpers';
import { LiveDeckOverlay } from './LiveDeckOverlay';

import type { InboxItem, WorkItemView } from '@/lib/api';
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
    title: '确认 Wave 2 切流窗口',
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

    const session = backend.addSession({ title: 'Wave 2 发布讨论' });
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
    ).toHaveTextContent('确认 Wave 2 切流窗口');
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
});
