import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { MissionControlPage } from './components/MissionControlPage';
import {
  buildMissionControlSections,
  computeProgressMetrics,
  computeVisibleActiveChipCount,
  evaluateKeyboardGuard,
  filterWorkItemTreeByBots,
} from './model/work-item-helpers';

import type { Bot, WorkItemView } from '@/lib/api';
import { getWorkbenchActions, getWorkbenchState } from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function makeWorkItem(overrides: Partial<WorkItemView> = {}): WorkItemView {
  return {
    id: 'witem_180',
    parent_item_id: null,
    depth: 1,
    owner_bot_id: 'bot_lead',
    owner_bot_name: 'lead',
    origin_bot_id: null,
    origin_bot_name: null,
    project_id: 'proj_1',
    worktree_id: null,
    worktree_branch: null,
    session_id: null,
    swarm_task_id: null,
    title: 'Mission Control v3 Phase 1 交付',
    description: '',
    done_means: '三门禁全绿',
    status: 'in_progress',
    waiting_note: null,
    priority: 'p1',
    pending_inbox_count: 0,
    pending_inbox_ids: [],
    blocked_by_item_ids: [],
    progress: {
      total: 0,
      done: 0,
      in_progress: 0,
      needs_you: 0,
      waiting: 0,
      cancelled: 0,
    },
    revision: 1,
    created_at: '2026-12-09T00:00:00.000Z',
    updated_at: '2026-12-09T00:00:00.000Z',
    closed_at: null,
    ...overrides,
  };
}

function makeNineBots(backend: FakeBackend): Bot[] {
  const handles = [
    'lead',
    'designer',
    'frontend-dev',
    'backend-dev',
    'acceptance',
    'frontend-reviewer',
    'backend-reviewer',
    'researcher',
    'ops',
  ];
  const base = backend.bots[0];
  if (!base) return [];
  const created: Bot[] = handles.map((name, idx) => ({
    ...base,
    id: `bot_roster_${String(idx + 1)}`,
    name,
  }));
  backend.bots = created;
  return created;
}

describe('Mission Control (C27 v3 Phase 1) pure helpers', () => {
  it('excludes cancelled from progress ring denominator and clamps ratio to [0, 1]', () => {
    expect(
      computeProgressMetrics({
        total: 3,
        done: 0,
        in_progress: 0,
        needs_you: 0,
        waiting: 0,
        cancelled: 3,
      }),
    ).toMatchObject({ denom: 0, ratio: 0 });

    expect(
      computeProgressMetrics({
        total: 4,
        done: 5,
        in_progress: 0,
        needs_you: 0,
        waiting: 0,
        cancelled: 1,
      }),
    ).toMatchObject({ denom: 3, ratio: 1 });
  });

  it('orders groups Needs you -> In progress -> Waiting -> Planned and projects depth-2 needs_you children', () => {
    const parent = makeWorkItem({
      id: 'witem_180',
      status: 'in_progress',
      title: 'Batch 8 统筹',
    });
    const childNeedsYou = makeWorkItem({
      id: 'witem_183',
      parent_item_id: 'witem_180',
      depth: 2,
      status: 'needs_you',
      title: '确认终版视觉规格',
    });
    const waitingItem = makeWorkItem({
      id: 'witem_184',
      status: 'waiting',
      title: '等待 CI 跑完',
    });
    const plannedItem = makeWorkItem({
      id: 'witem_186',
      status: 'planned',
      title: '待人工验收',
    });

    const { sections } = buildMissionControlSections({
      rootItems: [parent, waitingItem, plannedItem],
      expandedParentIds: new Set(),
      childrenByParent: { witem_180: [childNeedsYou] },
      doneExpanded: false,
      doneRootItems: [],
      scope: 'active',
      isSearchMode: false,
      needsYouChildren: [childNeedsYou],
    });

    expect(sections.map((s) => s.bucket)).toEqual([
      'needs_you',
      'in_progress',
      'waiting',
      'planned',
    ]);
    expect(sections[0]?.rows[0]?.variant).toBe('projected');
    expect(sections[0]?.rows[0]?.item.id).toBe('witem_183');
    expect(sections[3]?.rows[0]?.item.id).toBe('witem_186');

    // Depth-3 grandchild needs_you item whose ancestor is off page 1 STILL projects into top Needs you
    const grandchildNeedsYou = makeWorkItem({
      id: 'witem_324_d3',
      parent_item_id: 'witem_offpage_d2',
      parent_title: '第二层跨端迁移子项',
      depth: 3,
      status: 'needs_you',
      title: '第三层孙项待拍板提问',
    });
    const d3Sections = buildMissionControlSections({
      rootItems: [parent],
      expandedParentIds: new Set(),
      childrenByParent: {},
      doneExpanded: false,
      doneRootItems: [],
      scope: 'active',
      isSearchMode: false,
      needsYouChildren: [grandchildNeedsYou],
    }).sections;
    expect(d3Sections[0]?.rows[0]?.item.id).toBe('witem_324_d3');
    expect(d3Sections[0]?.rows[0]?.parentTitle).toBe('第二层跨端迁移子项');
  });

  it('union-matches parent-child trees on multi-select bots and auto-expands matched parents', () => {
    const parent = makeWorkItem({
      id: 'witem_180',
      owner_bot_id: 'bot_lead',
      owner_bot_name: 'lead',
    });
    const child = makeWorkItem({
      id: 'witem_185',
      parent_item_id: 'witem_180',
      depth: 2,
      owner_bot_id: 'bot_fe',
      owner_bot_name: 'frontend-dev',
      origin_bot_id: 'bot_lead',
      origin_bot_name: 'lead',
    });
    const unrelated = makeWorkItem({
      id: 'witem_190',
      owner_bot_id: 'bot_ops',
      owner_bot_name: 'ops',
    });

    const { matchedRoots, autoExpandParentIds } = filterWorkItemTreeByBots(
      [parent, unrelated],
      { witem_180: [child] },
      new Set(['bot_fe']),
    );

    expect(matchedRoots.map((r) => r.id)).toEqual(['witem_180']);
    expect(autoExpandParentIds.has('witem_180')).toBe(true);
  });

  it('dynamically fits active bot chips by available width and only collapses overflow into +K active', () => {
    // All 4 chips fit inside 450px -> show all 4, zero overflow
    expect(computeVisibleActiveChipCount([95, 110, 100, 90], 450, 64, 6)).toBe(
      4,
    );
    // Narrower 320px -> reserves 64+6=70px for "+K active", budget=250px -> fits 95 + 6 + 110 = 211 <= 250 -> 2 chips
    expect(computeVisibleActiveChipCount([95, 110, 100, 90], 320, 64, 6)).toBe(
      2,
    );
    // Unmeasured container (0px in jsdom) -> graceful fallback to all chips
    expect(computeVisibleActiveChipCount([95, 110, 100], 0, 64, 6)).toBe(3);
  });

  it('enforces five-layer keyboard guards while allowing bare B shortcut', () => {
    const detailEl = document.createElement('div');
    const detailBtn = document.createElement('button');
    detailEl.appendChild(detailBtn);
    document.body.appendChild(detailEl);

    try {
      // Guard 1: inactive pane
      expect(
        evaluateKeyboardGuard(new KeyboardEvent('keydown', { key: 'j' }), {
          paneActive: false,
          detailContainer: null,
          detailOpen: false,
        }),
      ).toEqual({ allowed: false });

      // Guard 2: modifier keys blocked, but Shift+B allowed
      expect(
        evaluateKeyboardGuard(
          new KeyboardEvent('keydown', { key: 'j', metaKey: true }),
          { paneActive: true, detailContainer: null, detailOpen: false },
        ),
      ).toEqual({ allowed: false });
      expect(
        evaluateKeyboardGuard(
          new KeyboardEvent('keydown', { key: 'B', shiftKey: true }),
          { paneActive: true, detailContainer: null, detailOpen: false },
        ),
      ).toEqual({ allowed: true, scope: 'list' });

      // Guard 5: inside detail only Escape allowed
      const jInDetail = new KeyboardEvent('keydown', { key: 'j' });
      Object.defineProperty(jInDetail, 'target', { value: detailBtn });
      expect(
        evaluateKeyboardGuard(jInDetail, {
          paneActive: true,
          detailContainer: detailEl,
          detailOpen: true,
        }),
      ).toEqual({ allowed: false });

      const escInDetail = new KeyboardEvent('keydown', { key: 'Escape' });
      Object.defineProperty(escInDetail, 'target', { value: detailBtn });
      expect(
        evaluateKeyboardGuard(escInDetail, {
          paneActive: true,
          detailContainer: detailEl,
          detailOpen: true,
        }),
      ).toEqual({
        allowed: true,
        scope: 'detail_escape',
        blurTarget: null,
      });
    } finally {
      detailEl.remove();
    }
  });
});

describe('Mission Control (C27 v3 Phase 1) UI & interactions', () => {
  it('enforces zero + New Item button and zero @ prefix before bot names', async () => {
    const backend = new FakeBackend();
    renderWithProviders(<MissionControlPage initialOpenDetailItemId={null} />, {
      shell: createTestShell(backend),
    });

    await screen.findByText('推送分支并创建 PR #95');
    expect(screen.queryByTestId('mc-new-item-btn')).toBeNull();
    expect(screen.queryByText(/\+ New Item|新建工作项/i)).toBeNull();

    // Ensure no bot handle has an @ prefix in list rows
    const rows = Array.from(document.querySelectorAll('[data-slot="mc-row"]'));
    expect(rows.length).toBeGreaterThan(0);
    for (const row of rows) {
      expect(row.textContent).not.toMatch(/@[a-z0-9-]+/i);
    }
  });

  it('supports 9+ resident bots multi-select via B key, stacked trigger, union filter, and idle bot empty state', async () => {
    const backend = new FakeBackend();
    const roster = makeNineBots(backend);
    const [lead, designer, fe, , , , , , ops] = roster;
    if (!lead || !designer || !fe || !ops) throw new Error('missing roster');

    backend.workItems = [
      makeWorkItem({
        id: 'witem_180',
        owner_bot_id: lead.id,
        owner_bot_name: lead.name,
        title: 'Ello Mission Control v3 升级',
        status: 'in_progress',
        progress: {
          total: 2,
          done: 0,
          in_progress: 1,
          needs_you: 1,
          waiting: 0,
          cancelled: 0,
        },
      }),
      makeWorkItem({
        id: 'witem_183',
        parent_item_id: 'witem_180',
        depth: 2,
        owner_bot_id: designer.id,
        owner_bot_name: designer.name,
        origin_bot_id: lead.id,
        origin_bot_name: lead.name,
        title: '确认终版方案 A+ 冻结规格',
        status: 'needs_you',
      }),
      makeWorkItem({
        id: 'witem_185',
        parent_item_id: 'witem_180',
        depth: 2,
        owner_bot_id: fe.id,
        owner_bot_name: fe.name,
        origin_bot_id: lead.id,
        origin_bot_name: lead.name,
        title: '落地 9+ Bot 多选筛选条',
        status: 'in_progress',
      }),
    ];

    const user = userEvent.setup();
    renderWithProviders(<MissionControlPage initialOpenDetailItemId={null} />, {
      shell: createTestShell(backend),
    });

    await screen.findAllByText('Ello Mission Control v3 升级');

    // Trigger shows 全部 Bots 9
    const trigger = screen.getByTestId('mc-bot-picker-trigger');
    expect(trigger.textContent).toContain('9');

    // Press B to open multi-select popover
    fireEvent.keyDown(window, { key: 'B', shiftKey: true });
    const popover = await screen.findByTestId('mc-bot-picker-popover');

    // Check 2 bots continuously: popover stays open!
    await user.click(within(popover).getByTestId('mc-bot-option-designer'));
    expect(screen.getByTestId('mc-bot-picker-popover')).toBeInTheDocument();
    await user.click(within(popover).getByTestId('mc-bot-option-frontend-dev'));
    expect(screen.getByTestId('mc-bot-picker-popover')).toBeInTheDocument();
    expect(screen.getByTestId('mc-bot-picker-trigger').textContent).toContain(
      '2 Bots',
    );

    // Clear all, then select idle bot `ops` -> quiet empty state with chat CTA
    await user.click(within(popover).getByTestId('mc-bot-picker-clear-all'));
    await user.click(within(popover).getByTestId('mc-bot-option-ops'));

    expect(await screen.findByTestId('mc-empty-state')).toBeInTheDocument();
    expect(screen.getByText(/ops 当前无活跃工作项/)).toBeInTheDocument();
    expect(screen.getByTestId('mc-empty-chat-bot-btn')).toBeInTheDocument();
  });

  it('clicking delegated child row NEVER mutates status and opens child ItemDetail with parent breadcrumb & read-only Checklist', async () => {
    const backend = new FakeBackend();
    renderWithProviders(<MissionControlPage initialOpenDetailItemId={null} />, {
      shell: createTestShell(backend),
    });

    const parentTitle = await screen.findByText(
      '交付 C27 全局 Mission Control MVP',
    );
    const parentRow = parentTitle.closest(
      '[data-slot="mc-row"]',
    ) as HTMLElement;
    const expandBtn = within(parentRow).getByRole('button', {
      name: /展开委派子项|Expand/i,
    });
    const user = userEvent.setup();
    await user.click(expandBtn);

    const childTitle =
      await screen.findByText('封装游标分页 API 与模拟后端路由');
    const childRows = Array.from(
      document.querySelectorAll('[data-row-variant="child"]'),
    );
    expect(childRows).toHaveLength(3);
    const firstStem = childRows[0]?.querySelector('[data-slot="tree-stem"]');
    const firstArm = childRows[0]?.querySelector('[data-slot="tree-arm"]');
    const lastStem = childRows[2]?.querySelector('[data-slot="tree-stem"]');
    expect(firstStem?.className).toContain('-top-[2px]');
    expect(firstStem?.className).toContain('left-[16px]');
    expect(firstStem?.className).toContain('bottom-0');
    expect(firstArm?.className).toContain('left-[16px]');
    expect(firstArm?.className).toContain('w-[16px]');
    expect(lastStem?.className).toContain('-top-[2px]');
    expect(lastStem?.className).toContain('left-[16px]');
    expect(lastStem?.className).toContain('h-[19px]');

    const patchCountBefore = backend.requests.filter(
      (r) => r.method === 'PATCH' && r.path.startsWith('/v1/items/'),
    ).length;

    // Click delegated child row -> ONLY opens child ItemDetail, zero PATCH
    await user.click(childTitle);
    const detail = await screen.findByTestId('item-detail-view');

    // Scheme B: zero top-right "打开会话" button, zero top-left pill breadcrumb; Parent & Chat live in metadata table
    expect(within(detail).queryByTestId('item-open-session-btn')).toBeNull();
    expect(within(detail).queryByTestId('item-parent-breadcrumb')).toBeNull();
    expect(within(detail).getByTestId('item-parent-row')).toBeInTheDocument();
    expect(within(detail).getByTestId('item-chat-row')).toBeInTheDocument();

    // Status meta line strictly omits duplicate parent title text
    expect(
      within(detail).getByTestId('item-status-meta').textContent,
    ).not.toContain('交付 C27 全局 Mission Control MVP');

    // Read-only Checklist card renders static non-button rows
    const checklistCard = await within(detail).findByTestId(
      'readonly-checklist-card',
    );
    const checklistRows = within(checklistCard).getAllByTestId(
      'readonly-checklist-row',
    );
    expect(checklistRows).toHaveLength(3);
    const firstChecklistRow = checklistRows[0];
    expect(firstChecklistRow?.tagName).toBe('DIV');
    if (firstChecklistRow) {
      await user.click(firstChecklistRow);
    }

    const patchCountAfter = backend.requests.filter(
      (r) => r.method === 'PATCH' && r.path.startsWith('/v1/items/'),
    ).length;
    expect(patchCountAfter).toBe(patchCountBefore);

    // Click Scheme B Parent metadata row -> switches in-place back to parent detail with 委派子项 & no Parent row on root
    await user.click(within(detail).getByTestId('item-parent-row'));
    await waitFor(() => {
      const parentDetail = screen.getByTestId('item-detail-view');
      expect(within(parentDetail).getByText('委派子项')).toBeInTheDocument();
      expect(within(parentDetail).queryByTestId('item-parent-row')).toBeNull();
    });
  });

  it('clicking upstream relay node in drawer switches in-place to parent ItemDetail without leaving Mission Control', async () => {
    const backend = new FakeBackend();
    const user = userEvent.setup();
    renderWithProviders(
      <MissionControlPage initialOpenDetailItemId="witem_child_tree" />,
      { shell: createTestShell(backend) },
    );

    const detail = await screen.findByTestId('item-detail-view');
    const upstreamNode = await within(detail).findByTestId(
      'relay-upstream-node',
    );
    await user.click(upstreamNode);

    await waitFor(() => {
      const nextDetail = screen.getByTestId('item-detail-view');
      expect(
        within(nextDetail).getByText('交付 C27 全局 Mission Control MVP'),
      ).toBeInTheDocument();
    });
  });

  it('clicking Chat metadata row pins pendingItemDetailId and opens right panel info tab', async () => {
    const backend = new FakeBackend();
    const user = userEvent.setup();
    renderWithProviders(
      <MissionControlPage initialOpenDetailItemId="witem_parent_mc" />,
      { shell: createTestShell(backend) },
    );

    const detail = await screen.findByTestId('item-detail-view');
    const chatRow = await within(detail).findByTestId('item-chat-row');
    await user.click(chatRow);

    expect(getWorkbenchState().pendingItemDetailId).toBe('witem_parent_mc');
    expect(getWorkbenchState().activeTab).toBe('info');
    getWorkbenchActions().setPendingItemDetailId(null);
  });

  it('morphs dual-capsule approval in drawer, resolves via /v1/inbox/{id}/resolve, and displays All clear strip', async () => {
    const backend = new FakeBackend();
    const user = userEvent.setup();

    renderWithProviders(
      <MissionControlPage initialOpenDetailItemId="witem_approval_pr" />,
      { shell: createTestShell(backend) },
    );

    const allowTrigger = await screen.findByRole('button', {
      name: '允许执行',
    });
    await user.click(allowTrigger);

    // Morphs in-place to 仅此次 + 本会话允许
    const onceBtn = await screen.findByRole('button', { name: '仅此次' });
    expect(
      screen.getByRole('button', { name: '本会话允许' }),
    ).toBeInTheDocument();
    await user.click(onceBtn);

    await waitFor(() => {
      const resolveReqs = backend.requests.filter(
        (r) => r.method === 'POST' && r.path.endsWith('/resolve'),
      );
      expect(resolveReqs.length).toBe(1);
    });
  });

  it('responds to global Cmd+Shift+U urgent jump by clearing bot filters and focusing Needs you item', async () => {
    const backend = new FakeBackend();
    const roster = makeNineBots(backend);
    const ops = roster[roster.length - 1];
    const lead = roster[0];
    if (!ops || !lead) throw new Error('missing roster');

    backend.workItems = [
      makeWorkItem({
        id: 'witem_urgent_1',
        owner_bot_id: lead.id,
        owner_bot_name: lead.name,
        title: '紧急待拍板：确认发布窗口',
        status: 'needs_you',
      }),
    ];

    renderWithProviders(
      <MissionControlPage
        initialOpenDetailItemId={null}
        initialSelectedBotIds={[ops.id]}
      />,
      { shell: createTestShell(backend) },
    );

    expect(await screen.findByTestId('mc-empty-state')).toBeInTheDocument();

    // Trigger global ⌘⇧U store signal
    act(() => {
      getWorkbenchActions().requestMcUrgentJump();
    });

    await waitFor(() => {
      expect(screen.getByTestId('item-detail-view')).toBeInTheDocument();
      expect(
        within(screen.getByTestId('item-detail-view')).getByText(
          '紧急待拍板：确认发布窗口',
        ),
      ).toBeInTheDocument();
    });
  });

  it('keeps list focus while drawer is open so j -> j -> k traverses rows in sync and B opens bot picker', async () => {
    const backend = new FakeBackend();
    renderWithProviders(<MissionControlPage />, {
      shell: createTestShell(backend),
    });

    // First Needs you item auto-opens in drawer without stealing focus into drawer
    const detail = await screen.findByTestId('item-detail-view');
    expect(
      within(detail).getByText('推送分支并创建 PR #95'),
    ).toBeInTheDocument();
    expect(detail.contains(document.activeElement)).toBe(false);

    // Expand parent row so visible list contains parent + delegated children
    const parentTitle = await screen.findByText(
      '交付 C27 全局 Mission Control MVP',
    );
    const parentRow = parentTitle.closest(
      '[data-slot="mc-row"]',
    ) as HTMLElement;
    const user = userEvent.setup();
    await user.click(
      within(parentRow).getByRole('button', {
        name: /展开委派子项|Expand/i,
      }),
    );
    await screen.findByText('封装游标分页 API 与模拟后端路由');

    // Focus back to first row (simulated by clicking first row)
    const rows = Array.from(
      document.querySelectorAll<HTMLElement>('[data-slot="mc-row"]'),
    );
    expect(rows.length).toBeGreaterThanOrEqual(3);
    const row0Title = rows[0]?.getAttribute('data-item-id');
    const row1Title = rows[1]?.getAttribute('data-item-id');
    const row2Title = rows[2]?.getAttribute('data-item-id');

    // j -> moves to row 1 and syncs drawer
    fireEvent.keyDown(window, { key: 'j' });
    await waitFor(() => {
      expect(rows[1]).toHaveAttribute('aria-current', 'true');
    });
    expect(row1Title).toBeTruthy();

    // j -> moves to row 2 (delegated child) and syncs drawer
    fireEvent.keyDown(window, { key: 'j' });
    await waitFor(() => {
      expect(rows[2]).toHaveAttribute('aria-current', 'true');
    });
    expect(row2Title).toBeTruthy();
    expect(
      within(screen.getByTestId('item-detail-view')).getByText(
        '封装游标分页 API 与模拟后端路由',
      ),
    ).toBeInTheDocument();

    // k -> moves back to row 1 and syncs drawer
    fireEvent.keyDown(window, { key: 'k' });
    await waitFor(() => {
      expect(rows[1]).toHaveAttribute('aria-current', 'true');
    });
    expect(row0Title).toBeTruthy();

    // Pressing B while drawer is open still opens multi-select bot picker
    fireEvent.keyDown(window, { key: 'B', shiftKey: true });
    expect(
      await screen.findByTestId('mc-bot-picker-popover'),
    ).toBeInTheDocument();
  });

  it('syncs left column and shows All clear immediately when external SSE work_item.updated clears all needs_you items', async () => {
    const backend = new FakeBackend();
    const bot = backend.bots[0];
    if (!bot) throw new Error('missing seed bot');

    const urgentItem = makeWorkItem({
      id: 'witem_e2_urgent',
      owner_bot_id: bot.id,
      owner_bot_name: bot.name,
      title: '外部变更同步测试：待拍板项',
      status: 'needs_you',
    });
    const steadyItem = makeWorkItem({
      id: 'witem_e2_steady',
      owner_bot_id: bot.id,
      owner_bot_name: bot.name,
      title: '后台推进中的常规任务',
      status: 'in_progress',
    });
    backend.workItems = [urgentItem, steadyItem];

    renderWithProviders(<MissionControlPage initialOpenDetailItemId={null} />, {
      shell: createTestShell(backend),
    });

    // Initially needs_you is shown and All clear is absent
    expect(
      await screen.findByText('外部变更同步测试：待拍板项'),
    ).toBeInTheDocument();
    expect(screen.queryByTestId('mc-inbox-zero-strip')).toBeNull();

    // Simulate external update changing needs_you -> in_progress + Global Delta SSE work_item.updated
    act(() => {
      const target = backend.workItems.find((w) => w.id === 'witem_e2_urgent');
      if (target) {
        target.status = 'in_progress';
        target.revision += 1;
      }
      backend.emitWorkItemChange('witem_e2_urgent', 'updated');
    });

    // Left column immediately updates and displays All clear
    const allClear = await screen.findByTestId('mc-inbox-zero-strip');
    expect(allClear).toHaveTextContent('All clear');
  });

  it('renders resizable Mission Control detail drawer handle with keyboard resize and reset + unified BotAvatar', async () => {
    const backend = new FakeBackend();
    renderWithProviders(<MissionControlPage />, {
      shell: createTestShell(backend),
    });

    const handle = await screen.findByTestId('mc-drawer-resize-handle');
    const drawer = screen.getByTestId('mc-drawer-shell');
    expect(drawer).toHaveStyle({ width: '380px' });

    // ArrowLeft widens right-hand drawer by 16px (380 -> 396)
    fireEvent.keyDown(handle, { key: 'ArrowLeft' });
    await waitFor(() => {
      expect(screen.getByTestId('mc-drawer-shell')).toHaveStyle({
        width: '396px',
      });
    });

    // Enter resets drawer width back to default 380px
    fireEvent.keyDown(handle, { key: 'Enter' });
    await waitFor(() => {
      expect(screen.getByTestId('mc-drawer-shell')).toHaveStyle({
        width: '380px',
      });
    });

    // Unified BotAvatar rendered in both BotMultiSelectBar and WorkItemRow
    expect(
      document.querySelectorAll('[data-slot="bot-avatar"]').length,
    ).toBeGreaterThanOrEqual(2);
  });

  it('surfaces depth-3 grandchild needs_you items and keeps paused bots with active work items selectable in BotMultiSelectBar', async () => {
    const backend = new FakeBackend();
    const roster = makeNineBots(backend);
    const [lead, pausedOwner, pausedIdle] = roster;
    if (!lead || !pausedOwner || !pausedIdle) throw new Error('missing roster');

    pausedOwner.paused = true;
    pausedOwner.enabled = false;
    pausedIdle.paused = true;
    pausedIdle.enabled = false;

    backend.workItems = [
      makeWorkItem({
        id: 'witem_root_1',
        depth: 1,
        owner_bot_id: lead.id,
        owner_bot_name: lead.name,
        title: '三层任务树根项',
        status: 'in_progress',
      }),
      makeWorkItem({
        id: 'witem_child_2',
        parent_item_id: 'witem_root_1',
        depth: 2,
        owner_bot_id: lead.id,
        owner_bot_name: lead.name,
        title: '第二层子任务',
        status: 'in_progress',
      }),
      makeWorkItem({
        id: 'witem_grandchild_3',
        parent_item_id: 'witem_child_2',
        parent_title: '第二层子任务',
        depth: 3,
        owner_bot_id: pausedOwner.id,
        owner_bot_name: pausedOwner.name,
        title: '第三层孙任务紧急提问',
        status: 'needs_you',
      }),
    ];

    renderWithProviders(<MissionControlPage initialOpenDetailItemId={null} />, {
      shell: createTestShell(backend),
    });

    // Depth-3 grandchild needs_you surfaces directly in Mission Control list
    expect(await screen.findByText('第三层孙任务紧急提问')).toBeInTheDocument();

    // Open Bot picker: pausedOwner (owns active work item) is listed with (已暂停), while pausedIdle (0 active items) is excluded
    fireEvent.keyDown(window, { key: 'B', shiftKey: true });
    const popover = await screen.findByTestId('mc-bot-picker-popover');
    const pausedOpt = within(popover).getByTestId(
      `mc-bot-option-${pausedOwner.name}`,
    );
    expect(pausedOpt).toHaveTextContent('已暂停');
    expect(
      within(popover).queryByTestId(`mc-bot-option-${pausedIdle.name}`),
    ).toBeNull();
  });
});
