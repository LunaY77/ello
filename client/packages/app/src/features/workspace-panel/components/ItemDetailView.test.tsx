import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useLocation } from 'react-router';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { ItemDetailView } from './ItemDetailView';

import type { InboxItem, WorkItemCommentView, WorkItemView } from '@/lib/api';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function makeDetailWorkItem(
  overrides: Partial<WorkItemView> = {},
): WorkItemView {
  const now = '2026-12-20T08:00:00.000Z';
  return {
    id: 'witem_324_main',
    parent_item_id: null,
    depth: 1,
    owner_bot_id: SEED_BOT_IDS.devLead,
    owner_bot_name: 'developer',
    origin_bot_id: null,
    origin_bot_name: null,
    project_id: 'proj_1',
    worktree_id: null,
    worktree_branch: null,
    session_id: 'sess_324',
    swarm_task_id: null,
    title: '统一 Needs you 与 WorkItem 时间线',
    description: '全栈消除双轨决策卡，打通单吸底答复栏。',
    done_means: 'Tier 3 门禁与双二进制实证全绿',
    status: 'needs_you',
    waiting_note: null,
    priority: 'p1',
    pending_inbox_count: 1,
    pending_inbox_ids: ['inb_choice_324'],
    blocked_by_item_ids: [],
    progress: {
      total: 0,
      done: 0,
      in_progress: 0,
      needs_you: 0,
      waiting: 0,
      cancelled: 0,
    },
    revision: 2,
    created_at: now,
    updated_at: now,
    closed_at: null,
    ...overrides,
  };
}

describe('ItemDetailView unified Needs you & timeline interactions', () => {
  beforeEach(() => {
    HTMLElement.prototype.hasPointerCapture = () => false;
    HTMLElement.prototype.releasePointerCapture = () => undefined;
    HTMLElement.prototype.scrollIntoView = () => undefined;
    localStorage.clear();
    getPrefsActions().setLocale('zh-CN');
  });

  it('renders timeline ask card without duplicate inline input, filters choice out of .security-surface, supports x plain comment vs option click, and Shift+click prefill', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const item = makeDetailWorkItem({
      pending_inbox_count: 2,
      pending_inbox_ids: ['inb_choice_324', 'inb_cmd_324'],
    });
    const choiceInbox: InboxItem = {
      id: 'inb_choice_324',
      kind: 'choice',
      state: 'pending',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: 'sess_324',
      title: '确认发布策略？',
      summary: '',
      payload: {
        work_item_id: item.id,
        question: '确认发布策略？',
        options: [
          { id: 'opt_1', label: '立即发布', recommended: true },
          { id: 'opt_2', label: '暂缓观察', recommended: false },
        ],
      },
      resolution: null,
      created_at: '2026-12-20T08:00:00.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    };
    const cmdInbox: InboxItem = {
      id: 'inb_cmd_324',
      kind: 'cmd',
      state: 'pending',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: 'sess_324',
      title: '执行发版脚本',
      summary: '',
      payload: { command: './scripts/release.sh' },
      args_hash: 'sha256:release-script',
      resolution: null,
      created_at: '2026-12-20T08:00:01.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 3,
    };
    const askComment: WorkItemCommentView = {
      id: 'wicmt_ask_324',
      item_id: item.id,
      author_kind: 'bot',
      author_bot_id: SEED_BOT_IDS.devLead,
      kind: 'ask',
      body: '预检全部通过，请确认发布策略。',
      ask: {
        comment_id: 'wicmt_ask_324',
        inbox_item_id: 'inb_choice_324',
        question: '确认发布策略？',
        options: [
          {
            id: 'opt_1',
            label: '立即发布',
            description: '直接推送生产标签',
            recommended: true,
          },
          {
            id: 'opt_2',
            label: '暂缓观察',
            description: '保留候选环境 24h',
            recommended: false,
          },
        ],
        recommended: 'opt_1',
        state: 'open',
        multi_select: false,
        created_at: '2026-12-20T08:00:00.000Z',
      },
      created_at: '2026-12-20T08:00:00.000Z',
    };

    backend.setWorkItems([item], { comments: { [item.id]: [askComment] } });
    backend.inbox.unshift(choiceInbox, cmdInbox);

    renderWithProviders(
      <ItemDetailView
        item={item}
        canStepPrev={false}
        canStepNext={false}
        onBack={vi.fn()}
        onStepPrev={vi.fn()}
        onStepNext={vi.fn()}
      />,
      { shell: createTestShell(backend) },
    );

    const askCard = await screen.findByTestId('ask-card-wicmt_ask_324');
    // 1. Strictly ZERO <input> inside the ask card; recommended badge displays localized pill
    expect(askCard.querySelector('input')).toBeNull();
    expect(within(askCard).getByText('直接推送生产标签')).toBeInTheDocument();
    expect(
      within(askCard).getByTestId('ask-option-recommended-badge'),
    ).toHaveTextContent('推荐');

    // 2. Choice inbox item is excluded from .security-surface, while real cmd inbox item renders and forwards expected_args_hash
    expect(screen.queryByTestId('projected-inbox-inb_choice_324')).toBeNull();
    const projectedCmd = await screen.findByTestId(
      'projected-inbox-inb_cmd_324',
    );
    expect(projectedCmd).toHaveClass('security-surface');
    await user.click(
      within(projectedCmd).getByRole('button', { name: '允许本次' }),
    );
    await waitFor(() => {
      const resolveReq = backend.requests.find(
        (r) =>
          r.method === 'POST' && r.path === '/v1/inbox/inb_cmd_324/resolve',
      );
      expect(resolveReq?.body).toMatchObject({
        kind: 'cmd',
        decision: 'allow',
        expected_revision: 3,
        expected_args_hash: 'sha256:release-script',
      });
    });

    // 3. Clicking Other… focuses the single bottom reply textarea
    const replyBox = screen.getByRole('textbox', { name: '添加评论' });
    await user.click(screen.getByTestId('ask-other-btn-wicmt_ask_324'));
    await waitFor(() => {
      expect(document.activeElement).toBe(replyBox);
    });

    // 4. Clicking x on Replying to strip switches to plain comment mode (sends plain: true without reply_to_ask_id)
    expect(screen.getByTestId('replying-to-strip')).toBeInTheDocument();
    await user.click(screen.getByTestId('dismiss-reply-strip-btn'));
    expect(screen.queryByTestId('replying-to-strip')).toBeNull();

    await user.type(replyBox, '先补一条普通备注{Enter}');
    await waitFor(() => {
      const commentReqs = backend.requests.filter(
        (r) =>
          r.method === 'POST' && r.path === `/v1/items/${item.id}/comments`,
      );
      expect(commentReqs).toHaveLength(1);
      expect(commentReqs[0]?.body).toMatchObject({
        body: '先补一条普通备注',
        plain: true,
      });
      expect(commentReqs[0]?.body).not.toHaveProperty('reply_to_ask_id');
    });
    // Open ask card remains open!
    expect(screen.getByTestId('needs-you-pill')).toBeInTheDocument();

    // 5. Re-attach reply target, Shift+click option 2 prefills bottom box, then click option 1 submits formal answer
    await user.click(screen.getByTestId('reattach-reply-target-btn'));
    expect(screen.getByTestId('replying-to-strip')).toBeInTheDocument();

    const opt2Btn = askCard.querySelector(
      '[data-ask-option="2"]',
    ) as HTMLButtonElement;
    fireEvent.click(opt2Btn, { shiftKey: true });
    expect(replyBox).toHaveValue('暂缓观察 — ');

    const opt1Btn = askCard.querySelector(
      '[data-ask-option="1"]',
    ) as HTMLButtonElement;
    await user.click(opt1Btn);
    await waitFor(() => {
      const commentReqs = backend.requests.filter(
        (r) =>
          r.method === 'POST' && r.path === `/v1/items/${item.id}/comments`,
      );
      expect(commentReqs.length).toBeGreaterThanOrEqual(2);
      expect(commentReqs[1]?.body).toMatchObject({
        body: '',
        reply_to_ask_id: 'wicmt_ask_324',
        selected_option_id: 'opt_1',
      });
    });

    // Ask card collapses in-place to 已答复 确认发布策略？
    await waitFor(() => {
      expect(screen.getByTestId('ask-card-wicmt_ask_324')).toHaveAttribute(
        'data-ask-state',
        'answered',
      );
    });
  });

  it('hides sub-item input at depth === 3, disables illegal status transitions, offers Force Done on WORK_ITEM_GATE_FAILED, and stops Escape propagation', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const onBack = vi.fn();
    const parentSpy = vi.fn();

    const grandchild = makeDetailWorkItem({
      id: 'witem_324_d3',
      parent_item_id: 'witem_324_d2',
      depth: 3,
      status: 'in_progress',
      pending_inbox_count: 0,
      pending_inbox_ids: [],
      blocked_by_item_ids: ['witem_dep_1'],
      progress: {
        total: 1,
        done: 0,
        in_progress: 1,
        needs_you: 0,
        waiting: 0,
        cancelled: 0,
      },
    });
    backend.setWorkItems([grandchild], { comments: { [grandchild.id]: [] } });

    renderWithProviders(
      <div onKeyDown={parentSpy}>
        <ItemDetailView
          item={grandchild}
          canStepPrev={false}
          canStepNext={false}
          onBack={onBack}
          onStepPrev={vi.fn()}
          onStepNext={vi.fn()}
        />
      </div>,
      { shell: createTestShell(backend) },
    );

    const detail = await screen.findByTestId('item-detail-view');
    // depth === 3 hides quick add sub-item input
    expect(within(detail).queryByPlaceholderText('添加子步骤…')).toBeNull();
    // Blocked-by row renders
    expect(
      within(detail).getByTestId('item-blocked-by-row'),
    ).toBeInTheDocument();

    // Open status menu: needs_you is disabled when there is no open ask
    await user.click(within(detail).getByTestId('item-status-trigger'));
    const statusMenu = await screen.findByTestId('item-status-menu');
    const needsYouMenuItem = within(statusMenu).getByRole('menuitem', {
      name: '待你处理',
    });
    expect(needsYouMenuItem).toHaveAttribute('data-disabled');

    // Simulate WORK_ITEM_GATE_FAILED on Done -> opens Force Done reason box -> submits force + force_reason
    backend.failNext(
      (req) =>
        req.method === 'PATCH' && req.path === `/v1/items/${grandchild.id}`,
      {
        status: 409,
        code: 'WORK_ITEM_GATE_FAILED',
        message: 'upstream dependency witem_dep_1 is not done',
      },
    );
    await user.click(
      within(statusMenu).getByRole('menuitem', { name: '已完成' }),
    );

    const forcePrompt = await screen.findByTestId('force-done-prompt');
    expect(forcePrompt).toHaveTextContent('upstream dependency witem_dep_1');
    await user.type(
      screen.getByTestId('force-done-reason-input'),
      '紧急人工放行关闭',
    );
    await user.click(screen.getByTestId('force-done-confirm-btn'));

    await waitFor(() => {
      const patchReqs = backend.requests.filter(
        (r) => r.method === 'PATCH' && r.path === `/v1/items/${grandchild.id}`,
      );
      expect(patchReqs.at(-1)?.body).toMatchObject({
        status: 'done',
        force: true,
        force_reason: '紧急人工放行关闭',
      });
    });

    // Escape triggers onBack once and stops propagation to parent wrapper
    parentSpy.mockClear();
    detail.focus();
    fireEvent.keyDown(detail, { key: 'Escape' });
    expect(onBack).toHaveBeenCalledTimes(1);
    expect(parentSpy).not.toHaveBeenCalled();
  });

  it('pressing Escape while status dropdown menu is open closes only the menu and NEVER calls onBack', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const onBack = vi.fn();
    const item = makeDetailWorkItem({
      id: 'witem_324_esc_menu',
      status: 'in_progress',
      pending_inbox_count: 0,
      pending_inbox_ids: [],
    });
    backend.setWorkItems([item], { comments: { [item.id]: [] } });

    renderWithProviders(
      <ItemDetailView
        item={item}
        canStepPrev={false}
        canStepNext={false}
        onBack={onBack}
        onStepPrev={vi.fn()}
        onStepNext={vi.fn()}
      />,
      { shell: createTestShell(backend) },
    );

    const detail = await screen.findByTestId('item-detail-view');
    await user.click(within(detail).getByTestId('item-status-trigger'));
    const statusMenu = await screen.findByTestId('item-status-menu');
    expect(statusMenu).toBeVisible();

    // 1. Real user Escape while Radix menu is open closes ONLY the menu and NEVER calls onBack
    await user.keyboard('{Escape}');
    await waitFor(() => {
      expect(screen.queryByTestId('item-status-menu')).toBeNull();
    });
    expect(onBack).not.toHaveBeenCalled();
    expect(screen.getByTestId('item-detail-view')).toBeInTheDocument();

    // 2. Re-open menu: synthetic Escape dispatched on detail container while menu is open ALSO ignores onBack
    await user.click(within(detail).getByTestId('item-status-trigger'));
    expect(await screen.findByTestId('item-status-menu')).toBeVisible();
    fireEvent.keyDown(detail, { key: 'Escape' });
    await waitFor(() => {
      expect(screen.queryByTestId('item-status-menu')).toBeNull();
    });
    expect(onBack).not.toHaveBeenCalled();

    // 3. Once no overlay is open, pressing Escape on detail calls onBack normally
    detail.focus();
    fireEvent.keyDown(detail, { key: 'Escape' });
    expect(onBack).toHaveBeenCalledTimes(1);
  });

  it('renders lightweight Swarm dispatch:<id> status pills and jumps directly to the child session on click', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const childWorkItem = makeDetailWorkItem({
      id: 'witem_swarm_child_1',
      parent_item_id: 'witem_swarm_parent_1',
      depth: 2,
      owner_bot_id: SEED_BOT_IDS.devLead,
      owner_bot_name: 'developer-mac',
      session_id: 'sess_swarm_worker_343',
      swarm_task_id: 'st_343_worker',
      title: '完成 HostBridge 同屏联动',
      status: 'in_progress',
      pending_inbox_count: 0,
      pending_inbox_ids: [],
    });
    const parentWorkItem = makeDetailWorkItem({
      id: 'witem_swarm_parent_1',
      status: 'in_progress',
      pending_inbox_count: 0,
      pending_inbox_ids: [],
      links: [
        {
          id: 'lnk_disp_1',
          item_id: 'witem_swarm_parent_1',
          link_kind: 'swarm_dispatch',
          target_ref: 'dispatch:st_343_worker',
          inbox_item_id: null,
          label: 'HostBridge 同屏联动',
          created_at: '2026-12-20T08:05:00.000Z',
        },
        {
          id: 'lnk_disp_direct',
          item_id: 'witem_swarm_parent_1',
          link_kind: 'swarm_task',
          target_ref: 'sess_swarm_review_343',
          inbox_item_id: null,
          label: '独立盲审 · completed',
          created_at: '2026-12-20T08:06:00.000Z',
        },
      ],
    });
    backend.setWorkItems([parentWorkItem, childWorkItem], {
      comments: { [parentWorkItem.id]: [] },
      links: { [parentWorkItem.id]: parentWorkItem.links ?? [] },
    });

    function LocationProbe() {
      const loc = useLocation();
      return <div data-testid="swarm-nav-path">{loc.pathname}</div>;
    }

    renderWithProviders(
      <>
        <LocationProbe />
        <ItemDetailView
          item={parentWorkItem}
          canStepPrev={false}
          canStepNext={false}
          onBack={vi.fn()}
          onStepPrev={vi.fn()}
          onStepNext={vi.fn()}
        />
      </>,
      { shell: createTestShell(backend) },
    );

    const swarmSection = await screen.findByTestId('item-swarm-dispatches');
    expect(swarmSection).toHaveTextContent('Swarm 派发');
    expect(swarmSection).not.toHaveTextContent('@');

    await waitFor(() => {
      const workerPill = within(swarmSection).getByTestId(
        'swarm-dispatch-pill-lnk_disp_1',
      );
      expect(workerPill.tagName).toBe('BUTTON');
      expect(workerPill).toHaveTextContent('developer-mac');
      expect(workerPill).toHaveTextContent('运行中');
    });

    const reviewPill = within(swarmSection).getByTestId(
      'swarm-dispatch-pill-lnk_disp_direct',
    );
    expect(reviewPill).toHaveTextContent('已完成');

    await user.click(
      within(swarmSection).getByTestId('swarm-dispatch-pill-lnk_disp_1'),
    );
    expect(screen.getByTestId('swarm-nav-path')).toHaveTextContent(
      '/s/sess_swarm_worker_343',
    );
  });

  it('resolves bare-filename and relative image attachments in published comments to authenticated 56x56 thumbnails with lightbox preview', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const item = makeDetailWorkItem({
      id: 'witem_att_366',
      status: 'in_progress',
      pending_inbox_count: 0,
      pending_inbox_ids: [],
    });
    const tinyPngB64 =
      'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+X2XcAAAAASUVORK5CYII=';
    backend.workItemAttachments[item.id] = [
      {
        item_id: item.id,
        filename: 'b8b7a5e9-uat-thumb.png',
        uri: `/v1/items/${item.id}/attachments/b8b7a5e9-uat-thumb.png`,
        content_type: 'image/png',
        size_bytes: 68,
        data_base64: tinyPngB64,
      },
      {
        item_id: item.id,
        filename: 'full-path-shot.png',
        uri: `/v1/items/${item.id}/attachments/full-path-shot.png`,
        content_type: 'image/png',
        size_bytes: 68,
        data_base64: tinyPngB64,
      },
      {
        item_id: item.id,
        filename: 'same-origin-shot.png',
        uri: `/v1/items/${item.id}/attachments/same-origin-shot.png`,
        content_type: 'image/png',
        size_bytes: 68,
        data_base64: tinyPngB64,
      },
    ];
    backend.workItemAttachments['witem_other_999'] = [
      {
        item_id: 'witem_other_999',
        filename: 'cross-item-secret.png',
        uri: '/v1/items/witem_other_999/attachments/cross-item-secret.png',
        content_type: 'image/png',
        size_bytes: 68,
        data_base64: tinyPngB64,
      },
    ];
    const commentWithAttachments: WorkItemCommentView = {
      id: 'wicmt_att_366',
      item_id: item.id,
      author_kind: 'user',
      author_bot_id: null,
      body: '已上传验收截图',
      attachments: [
        'b8b7a5e9-uat-thumb.png',
        `/v1/items/${item.id}/attachments/full-path-shot.png`,
        `http://127.0.0.1:8765/v1/items/${item.id}/attachments/same-origin-shot.png`,
        '/v1/items/witem_other_999/attachments/cross-item-secret.png',
        `https://evil.example/v1/items/${item.id}/attachments/evil-origin.png`,
        '../escape.png',
        'javascript:alert(1)',
      ],
      created_at: '2026-12-20T09:00:00.000Z',
    };
    backend.setWorkItems([item], {
      comments: { [item.id]: [commentWithAttachments] },
    });

    renderWithProviders(
      <ItemDetailView
        item={item}
        canStepPrev={false}
        canStepNext={false}
        onBack={vi.fn()}
        onStepPrev={vi.fn()}
        onStepNext={vi.fn()}
      />,
      { shell: createTestShell(backend) },
    );

    const bareThumbBtn = await screen.findByTestId(
      'comment-attachment-image-b8b7a5e9-uat-thumb.png',
    );
    const fullThumbBtn = await screen.findByTestId(
      'comment-attachment-image-full-path-shot.png',
    );
    const sameOriginThumbBtn = await screen.findByTestId(
      'comment-attachment-image-same-origin-shot.png',
    );
    expect(bareThumbBtn.className).toContain('size-14');
    expect(fullThumbBtn.className).toContain('size-14');
    expect(sameOriginThumbBtn.className).toContain('size-14');
    expect(
      within(bareThumbBtn).getByRole('img', { name: 'b8b7a5e9-uat-thumb.png' }),
    ).toHaveAttribute('src', `data:image/png;base64,${tinyPngB64}`);

    // Unsafe traversal, script schemes, cross-item paths, and cross-origin URLs are rejected fail-closed.
    for (const blocked of [
      'escape.png',
      'cross-item-secret.png',
      'evil-origin.png',
    ]) {
      expect(
        screen.queryByTestId(`comment-attachment-image-${blocked}`),
      ).toBeNull();
      expect(
        screen.queryByTestId(`comment-attachment-file-${blocked}`),
      ).toBeNull();
    }

    // Clicking the 56x56 thumbnail opens ImageLightboxModal preview.
    await user.click(bareThumbBtn);
    const lightboxDialog = await screen.findByRole('dialog');
    expect(
      within(lightboxDialog).getByRole('img', {
        name: 'b8b7a5e9-uat-thumb.png',
      }),
    ).toBeInTheDocument();
  });

  it('renders borderless wrapped system timeline rows, localizes historical English entries to natural Chinese, and folds >4 consecutive system events with expandable toggle', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const item = makeDetailWorkItem({
      id: 'witem_sys_369',
      status: 'in_progress',
      pending_inbox_count: 0,
      pending_inbox_ids: [],
    });

    const systemComments: WorkItemCommentView[] = [
      {
        id: 'wicmt_sys_1',
        item_id: item.id,
        author_kind: 'system',
        kind: 'status_change',
        body: 'Reopened work item to In progress',
        created_at: '2026-12-21T01:01:00.000Z',
      },
      {
        id: 'wicmt_sys_2',
        item_id: item.id,
        author_kind: 'system',
        kind: 'status_change',
        body: 'Answered question; moved back to In progress',
        created_at: '2026-12-21T01:02:00.000Z',
      },
      {
        id: 'wicmt_sys_3',
        item_id: item.id,
        author_kind: 'system',
        kind: 'status_change',
        body: 'Dismissed question; moved back to In progress',
        created_at: '2026-12-21T01:03:00.000Z',
      },
      {
        id: 'wicmt_sys_4',
        item_id: item.id,
        author_kind: 'system',
        kind: 'status_change',
        body: 'Ask cancelled (cancelled_by_bot).',
        created_at: '2026-12-21T01:04:00.000Z',
      },
      {
        id: 'wicmt_sys_5',
        item_id: item.id,
        author_kind: 'system',
        kind: 'status_change',
        body: '状态变更为 等待中：等待 CI 流水线与独立盲审结果全部返回后再继续收尾',
        created_at: '2026-12-21T01:05:00.000Z',
      },
      {
        id: 'wicmt_sys_6',
        item_id: item.id,
        author_kind: 'system',
        kind: 'status_change',
        body: 'PR 监听触发（LunaY77/ello#369）：CI 检查已通过',
        created_at: '2026-12-21T01:06:00.000Z',
      },
    ];
    backend.setWorkItems([item], { comments: { [item.id]: systemComments } });

    renderWithProviders(
      <ItemDetailView
        item={item}
        canStepPrev={false}
        canStepNext={false}
        onBack={vi.fn()}
        onStepPrev={vi.fn()}
        onStepNext={vi.fn()}
      />,
      { shell: createTestShell(backend) },
    );

    // 1. Consecutive 6 system events fold the earlier 4 into a toggle and always show the latest 2 directly.
    const toggleBtn = await screen.findByTestId('item-system-event-run-toggle');
    expect(toggleBtn).toHaveAttribute('aria-expanded', 'false');
    expect(toggleBtn).toHaveTextContent('4 条早期系统动态');

    const tail5 = await screen.findByTestId('system-event-row-wicmt_sys_5');
    const tail6 = await screen.findByTestId('system-event-row-wicmt_sys_6');
    expect(tail5).toHaveTextContent(
      '状态变更为 等待中：等待 CI 流水线与独立盲审结果全部返回后再继续收尾',
    );
    expect(tail6).toHaveTextContent(
      'PR 监听触发（LunaY77/ello#369）：CI 检查已通过',
    );
    // Borderless compact row: no card border, no "系" avatar box, and break-words instead of truncate.
    expect(tail5.className).not.toContain('border-border');
    expect(tail5).not.toHaveTextContent('系');
    expect(tail5.querySelector('.break-words')).not.toBeNull();
    expect(tail5.querySelector('.truncate')).toBeNull();

    // 2. Expanding the toggle reveals all 4 earlier events localized cleanly into Chinese (zero English leak).
    await user.click(toggleBtn);
    expect(toggleBtn).toHaveAttribute('aria-expanded', 'true');
    expect(toggleBtn).toHaveTextContent('收起 4 条早期系统动态');

    const foldedList = screen.getByTestId('item-system-event-run-list');
    expect(foldedList).toHaveTextContent('已重新开启为进行中');
    expect(foldedList).toHaveTextContent('已回答提问，恢复为进行中');
    expect(foldedList).toHaveTextContent('已忽略提问，恢复为进行中');
    expect(foldedList).toHaveTextContent('提问已取消');
    expect(foldedList).not.toHaveTextContent('Reopened work item');
    expect(foldedList).not.toHaveTextContent('Answered question');
    expect(foldedList).not.toHaveTextContent('Dismissed question');
    expect(foldedList).not.toHaveTextContent('Ask cancelled');

    // 3. Clicking toggle again collapses the group cleanly.
    await user.click(toggleBtn);
    expect(toggleBtn).toHaveAttribute('aria-expanded', 'false');
    expect(toggleBtn).toHaveTextContent('4 条早期系统动态');
  });

  it('renders user icon avatar without duplicate "我" label, localizes header relative time, and localizes untitled chat fallback', async () => {
    const backend = new FakeBackend();
    const recentIso = new Date(Date.now() - 2 * 60_000).toISOString();
    const item = makeDetailWorkItem({
      id: 'witem_372_polish',
      status: 'in_progress',
      pending_inbox_count: 0,
      pending_inbox_ids: [],
      created_at: recentIso,
      updated_at: recentIso,
      links: [],
    });
    const userComment: WorkItemCommentView = {
      id: 'wicmt_user_372',
      item_id: item.id,
      author_kind: 'user',
      author_bot_id: null,
      body: '已核对最新截图',
      created_at: recentIso,
    };
    backend.setWorkItems([item], { comments: { [item.id]: [userComment] } });

    const { unmount } = renderWithProviders(
      <ItemDetailView
        item={item}
        canStepPrev={false}
        canStepNext={false}
        onBack={vi.fn()}
        onStepPrev={vi.fn()}
        onStepNext={vi.fn()}
      />,
      { shell: createTestShell(backend) },
    );

    const detail = await screen.findByTestId('item-detail-view');
    // 1. User comment avatar renders an SVG User icon with zero text, so "我" appears only once in the card header.
    const userAvatar = await within(detail).findByTestId('user-comment-avatar');
    expect(userAvatar.querySelector('svg')).not.toBeNull();
    expect(userAvatar.textContent).toBe('');
    const headerText = userAvatar.parentElement?.textContent ?? '';
    expect(headerText).toContain('我');
    expect(headerText.match(/我/g)).toHaveLength(1);

    // 2. Top status meta uses localized Chinese relative time (2 分钟前), not English shorthand (2m / now).
    const statusMeta = within(detail).getByTestId('item-status-meta');
    expect(statusMeta.textContent).toContain('2 分钟前');
    expect(statusMeta.textContent).not.toMatch(/\b(?:now|\d+[mhd])\b/);

    // 3. Untitled session fallback renders "<bot> 会话" in zh-CN.
    expect(within(detail).getByTestId('item-chat-row')).toHaveTextContent(
      'developer 会话',
    );
    unmount();

    // Verify English locale keeps "<bot> chat", "You", and localized English relative time.
    getPrefsActions().setLocale('en');
    renderWithProviders(
      <ItemDetailView
        item={item}
        canStepPrev={false}
        canStepNext={false}
        onBack={vi.fn()}
        onStepPrev={vi.fn()}
        onStepNext={vi.fn()}
      />,
      { shell: createTestShell(backend) },
    );

    const detailEn = await screen.findByTestId('item-detail-view');
    const userAvatarEn = await within(detailEn).findByTestId(
      'user-comment-avatar',
    );
    expect(userAvatarEn.textContent).toBe('');
    const headerTextEn = userAvatarEn.parentElement?.textContent ?? '';
    expect(headerTextEn.match(/You/g)).toHaveLength(1);
    expect(within(detailEn).getByTestId('item-status-meta')).toHaveTextContent(
      '2m ago',
    );
    expect(within(detailEn).getByTestId('item-chat-row')).toHaveTextContent(
      'developer chat',
    );
  });

  it('submits multi_select ask choices via resolveInboxItem with full selected_option_ids array', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const item = makeDetailWorkItem({
      id: 'witem_378_multi',
      pending_inbox_count: 1,
      pending_inbox_ids: ['inb_choice_378'],
    });
    const choiceInbox: InboxItem = {
      id: 'inb_choice_378',
      kind: 'choice',
      state: 'pending',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: 'sess_324',
      title: '请选择需要执行的门禁？',
      summary: '',
      payload: {
        work_item_id: item.id,
        question: '请选择需要执行的门禁？',
        multi_select: true,
        options: [
          { id: 'opt_1', label: 'Unit Tests', recommended: true },
          { id: 'opt_2', label: 'Lint', recommended: false },
          { id: 'opt_3', label: 'Storybook', recommended: false },
        ],
      },
      resolution: null,
      created_at: '2026-12-21T08:00:00.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    };
    const askComment: WorkItemCommentView = {
      id: 'wicmt_ask_378',
      item_id: item.id,
      author_kind: 'bot',
      author_bot_id: SEED_BOT_IDS.devLead,
      kind: 'ask',
      body: '勾选至少一项后点击确认提交。',
      ask: {
        comment_id: 'wicmt_ask_378',
        inbox_item_id: 'inb_choice_378',
        question: '请选择需要执行的门禁？',
        options: [
          { id: 'opt_1', label: 'Unit Tests', recommended: true },
          { id: 'opt_2', label: 'Lint', recommended: false },
          { id: 'opt_3', label: 'Storybook', recommended: false },
        ],
        recommended: 'opt_1',
        state: 'open',
        multi_select: true,
        created_at: '2026-12-21T08:00:00.000Z',
      },
      attachments: [],
      created_at: '2026-12-21T08:00:00.000Z',
    };

    backend.setWorkItems([item], { comments: { [item.id]: [askComment] } });
    backend.inbox = [choiceInbox];

    const shell = createTestShell(backend);

    renderWithProviders(
      <ItemDetailView
        item={item}
        canStepPrev={false}
        canStepNext={false}
        onBack={vi.fn()}
        onStepPrev={vi.fn()}
        onStepNext={vi.fn()}
      />,
      { shell },
    );

    const card = await screen.findByTestId('ask-card-wicmt_ask_378');
    const [firstBox, secondBox, thirdBox] =
      within(card).getAllByRole('checkbox');
    expect(firstBox).toBeDefined();
    expect(secondBox).toBeDefined();
    expect(thirdBox).toBeDefined();
    if (!firstBox || !thirdBox) {
      throw new Error('Expected 3 checkboxes');
    }

    await user.click(thirdBox);
    await user.click(firstBox);
    await user.click(
      within(card).getByTestId('ask-multi-submit-wicmt_ask_378'),
    );

    await waitFor(() => {
      const updatedInbox = backend.inbox.find(
        (entry) => entry.id === 'inb_choice_378',
      );
      expect(updatedInbox?.state).toBe('resolved');
      expect(updatedInbox?.resolution).toMatchObject({
        kind: 'choice',
        decision: 'selected',
        selected_option_ids: ['opt_1', 'opt_3'],
        decided_via: 'app',
      });
    });
  });

  it('preserves uploaded attachments on multi_select ask both when submitting attachment-only and when combining with selected options', async () => {
    const user = userEvent.setup();

    // Case A: zero options checked + uploaded attachment -> Confirm routes to answer comment without dead-button drop.
    {
      const backend = new FakeBackend();
      const item = makeDetailWorkItem({
        id: 'witem_378_att_only',
        pending_inbox_count: 1,
        pending_inbox_ids: ['inb_choice_att_only'],
      });
      const askComment: WorkItemCommentView = {
        id: 'wicmt_ask_att_only',
        item_id: item.id,
        author_kind: 'bot',
        author_bot_id: SEED_BOT_IDS.devLead,
        kind: 'ask',
        body: '可选择或直接上传截图。',
        ask: {
          comment_id: 'wicmt_ask_att_only',
          inbox_item_id: 'inb_choice_att_only',
          question: '请确认验收结果',
          options: [
            { id: 'opt_1', label: '通过', recommended: true },
            { id: 'opt_2', label: '打回', recommended: false },
          ],
          state: 'open',
          multi_select: true,
          created_at: '2026-12-21T08:00:00.000Z',
        },
        attachments: [],
        created_at: '2026-12-21T08:00:00.000Z',
      };
      backend.setWorkItems([item], { comments: { [item.id]: [askComment] } });
      backend.inbox = [
        {
          id: 'inb_choice_att_only',
          kind: 'choice',
          state: 'pending',
          bot_id: SEED_BOT_IDS.devLead,
          session_id: 'sess_324',
          title: '请确认验收结果',
          summary: '',
          payload: { work_item_id: item.id, multi_select: true },
          resolution: null,
          created_at: '2026-12-21T08:00:00.000Z',
          resolved_at: null,
          expires_at: null,
          revision: 1,
        },
      ];

      const shell = createTestShell(backend);
      const { unmount } = renderWithProviders(
        <ItemDetailView
          item={item}
          canStepPrev={false}
          canStepNext={false}
          onBack={vi.fn()}
          onStepPrev={vi.fn()}
          onStepNext={vi.fn()}
        />,
        { shell },
      );

      await screen.findByTestId('ask-card-wicmt_ask_att_only');
      const fileInput = screen.getByTestId('item-attachment-file-input');
      const file = new File(['proof'], 'evidence.txt', { type: 'text/plain' });
      await user.upload(fileInput, file);
      await screen.findByText('evidence.txt');

      // Truly zero checkboxes + zero text + 1 attachment: Confirm MUST be enabled and submit cleanly.
      const confirmBtn = screen.getByTestId(
        'ask-multi-submit-wicmt_ask_att_only',
      );
      expect(confirmBtn).toBeEnabled();
      await user.click(confirmBtn);

      await waitFor(() => {
        const savedComments = backend.workItemComments[item.id] ?? [];
        expect(
          savedComments.some(
            (c) =>
              c.author_kind === 'user' && (c.attachments?.length ?? 0) === 1,
          ),
        ).toBe(true);
      });
      unmount();
    }

    // Case B: multi options checked + uploaded attachment -> persists attachment comment BEFORE resolveInboxItem.
    {
      const backend = new FakeBackend();
      const item = makeDetailWorkItem({
        id: 'witem_378_att_multi',
        pending_inbox_count: 1,
        pending_inbox_ids: ['inb_choice_att_multi'],
      });
      const askComment: WorkItemCommentView = {
        id: 'wicmt_ask_att_multi',
        item_id: item.id,
        author_kind: 'bot',
        author_bot_id: SEED_BOT_IDS.devLead,
        kind: 'ask',
        body: '多选并可附带日志。',
        ask: {
          comment_id: 'wicmt_ask_att_multi',
          inbox_item_id: 'inb_choice_att_multi',
          question: '选择要开启的通道',
          options: [
            { id: 'opt_1', label: 'macOS', recommended: true },
            { id: 'opt_2', label: 'Linux', recommended: false },
          ],
          state: 'open',
          multi_select: true,
          created_at: '2026-12-21T08:00:00.000Z',
        },
        attachments: [],
        created_at: '2026-12-21T08:00:00.000Z',
      };
      backend.setWorkItems([item], { comments: { [item.id]: [askComment] } });
      backend.inbox = [
        {
          id: 'inb_choice_att_multi',
          kind: 'choice',
          state: 'pending',
          bot_id: SEED_BOT_IDS.devLead,
          session_id: 'sess_324',
          title: '选择要开启的通道',
          summary: '',
          payload: { work_item_id: item.id, multi_select: true },
          resolution: null,
          created_at: '2026-12-21T08:00:00.000Z',
          resolved_at: null,
          expires_at: null,
          revision: 1,
        },
      ];

      const shell = createTestShell(backend);
      const { unmount } = renderWithProviders(
        <ItemDetailView
          item={item}
          canStepPrev={false}
          canStepNext={false}
          onBack={vi.fn()}
          onStepPrev={vi.fn()}
          onStepNext={vi.fn()}
        />,
        { shell },
      );

      const card = await screen.findByTestId('ask-card-wicmt_ask_att_multi');
      const [firstBox, secondBox] = within(card).getAllByRole('checkbox');
      if (!firstBox || !secondBox) {
        throw new Error('Expected 2 checkboxes');
      }
      await user.click(firstBox);
      await user.click(secondBox);

      const fileInput = screen.getByTestId('item-attachment-file-input');
      const file = new File(['trace-log'], 'trace.log', { type: 'text/plain' });
      await user.upload(fileInput, file);
      await screen.findByText('trace.log');

      await user.click(
        within(card).getByTestId('ask-multi-submit-wicmt_ask_att_multi'),
      );

      await waitFor(() => {
        const updatedInbox = backend.inbox.find(
          (entry) => entry.id === 'inb_choice_att_multi',
        );
        expect(updatedInbox?.state).toBe('resolved');
        expect(updatedInbox?.resolution).toMatchObject({
          kind: 'choice',
          decision: 'selected',
          selected_option_ids: ['opt_1', 'opt_2'],
        });
      });

      const savedComments = backend.workItemComments[item.id] ?? [];
      expect(
        savedComments.some(
          (c) => c.author_kind === 'user' && (c.attachments?.length ?? 0) === 1,
        ),
      ).toBe(true);
      unmount();
    }

    // Case C: when persisting the attachment comment fails, keep pendingAttachments intact and abort resolveInboxItem.
    {
      const backend = new FakeBackend();
      const item = makeDetailWorkItem({
        id: 'witem_378_att_fail',
        pending_inbox_count: 1,
        pending_inbox_ids: ['inb_choice_att_fail'],
      });
      const askComment: WorkItemCommentView = {
        id: 'wicmt_ask_att_fail',
        item_id: item.id,
        author_kind: 'bot',
        author_bot_id: SEED_BOT_IDS.devLead,
        kind: 'ask',
        body: '测试附件落库失败保护。',
        ask: {
          comment_id: 'wicmt_ask_att_fail',
          inbox_item_id: 'inb_choice_att_fail',
          question: '选择环境',
          options: [
            { id: 'opt_1', label: 'Staging', recommended: true },
            { id: 'opt_2', label: 'Prod', recommended: false },
          ],
          state: 'open',
          multi_select: true,
          created_at: '2026-12-21T08:00:00.000Z',
        },
        attachments: [],
        created_at: '2026-12-21T08:00:00.000Z',
      };
      backend.setWorkItems([item], { comments: { [item.id]: [askComment] } });
      backend.inbox = [
        {
          id: 'inb_choice_att_fail',
          kind: 'choice',
          state: 'pending',
          bot_id: SEED_BOT_IDS.devLead,
          session_id: 'sess_324',
          title: '选择环境',
          summary: '',
          payload: { work_item_id: item.id, multi_select: true },
          resolution: null,
          created_at: '2026-12-21T08:00:00.000Z',
          resolved_at: null,
          expires_at: null,
          revision: 1,
        },
      ];

      const shell = createTestShell(backend);
      backend.failNext(
        (req) =>
          req.method === 'POST' && req.path === `/v1/items/${item.id}/comments`,
        {
          status: 500,
          code: 'INTERNAL_ERROR',
          message: 'attachment write boom',
        },
      );
      const { unmount } = renderWithProviders(
        <ItemDetailView
          item={item}
          canStepPrev={false}
          canStepNext={false}
          onBack={vi.fn()}
          onStepPrev={vi.fn()}
          onStepNext={vi.fn()}
        />,
        { shell },
      );

      const card = await screen.findByTestId('ask-card-wicmt_ask_att_fail');
      const [firstBox] = within(card).getAllByRole('checkbox');
      if (!firstBox) {
        throw new Error('Expected checkbox');
      }
      await user.click(firstBox);

      const fileInput = screen.getByTestId('item-attachment-file-input');
      const file = new File(['keep-me'], 'keep-me.txt', { type: 'text/plain' });
      await user.upload(fileInput, file);
      await screen.findByText('keep-me.txt');

      await user.click(
        within(card).getByTestId('ask-multi-submit-wicmt_ask_att_fail'),
      );

      await waitFor(() => {
        expect(screen.getByText('keep-me.txt')).toBeInTheDocument();
        const unchangedInbox = backend.inbox.find(
          (entry) => entry.id === 'inb_choice_att_fail',
        );
        expect(unchangedInbox?.state).toBe('pending');
      });
      unmount();
    }
  });
});
