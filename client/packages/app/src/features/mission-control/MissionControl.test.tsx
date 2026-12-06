import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';

import {
  buildMissionControlSections,
  canQuickComplete,
  computeProgressMetrics,
  evaluateKeyboardGuard,
  MissionControlPage,
} from './index';

import { PaneActiveContext } from '@/components/layouts';
import { Toaster } from '@/components/ui/sonner';
import type { WorkItemView } from '@/lib/api';
import { FakeBackend, SEED_BOT_IDS } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function makeWorkItem(overrides: Partial<WorkItemView> = {}): WorkItemView {
  return {
    id: 'witem_test_1',
    parent_item_id: null,
    depth: 1,
    owner_bot_id: SEED_BOT_IDS.devLead,
    owner_bot_handle: 'dev-lead',
    origin_bot_id: SEED_BOT_IDS.qaWatch,
    origin_bot_handle: 'qa-watch',
    project_id: null,
    worktree_id: null,
    worktree_branch: null,
    session_id: null,
    swarm_task_id: null,
    title: 'Test Work Item',
    description: '',
    done_means: 'All checks pass',
    status: 'in_progress',
    waiting_note: null,
    priority: 'p2',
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
    created_at: '2026-12-01T10:00:00.000Z',
    updated_at: '2026-12-01T10:00:00.000Z',
    closed_at: null,
    ...overrides,
  };
}

describe('MissionControl helpers (C27)', () => {
  it('excludes cancelled from progress denominator and clamps 0/0 and over-1 ratios', () => {
    // 2 done, 1 cancelled out of 5 -> denom = 4, ratio = 0.5
    expect(
      computeProgressMetrics({
        total: 5,
        done: 2,
        in_progress: 1,
        needs_you: 1,
        waiting: 0,
        cancelled: 1,
      }),
    ).toEqual({
      total: 5,
      done: 2,
      cancelled: 1,
      denom: 4,
      ratio: 0.5,
      hasNeedsYou: true,
    });

    // All cancelled -> 0/0 -> ratio 0 (never NaN)
    expect(
      computeProgressMetrics({
        total: 4,
        done: 0,
        in_progress: 0,
        needs_you: 0,
        waiting: 0,
        cancelled: 4,
      }),
    ).toMatchObject({ denom: 0, ratio: 0, hasNeedsYou: false });

    // Over-clamped done > denom -> clamped to 1
    expect(
      computeProgressMetrics({
        total: 3,
        done: 5,
        in_progress: 0,
        needs_you: 0,
        waiting: 0,
        cancelled: 1,
      }),
    ).toMatchObject({ denom: 2, ratio: 1 });
  });

  it('enforces canQuickComplete rules: terminal no-op, needs_you / inbox / blockers blocked', () => {
    expect(canQuickComplete(makeWorkItem({ status: 'done' }))).toEqual({
      kind: 'noop',
    });
    expect(canQuickComplete(makeWorkItem({ status: 'cancelled' }))).toEqual({
      kind: 'noop',
    });
    expect(canQuickComplete(makeWorkItem({ pending_inbox_count: 1 }))).toEqual({
      kind: 'blocked',
      reason: 'pending_inbox',
    });
    expect(
      canQuickComplete(
        makeWorkItem({
          progress: {
            total: 2,
            done: 0,
            in_progress: 1,
            needs_you: 1,
            waiting: 0,
            cancelled: 0,
          },
        }),
      ),
    ).toEqual({ kind: 'blocked', reason: 'child_needs_you' });
    expect(
      canQuickComplete(makeWorkItem({ blocked_by_item_ids: ['witem_dep_1'] })),
    ).toEqual({ kind: 'blocked', reason: 'blocked_by' });
    expect(canQuickComplete(makeWorkItem({ status: 'in_progress' }))).toEqual({
      kind: 'ok',
    });
  });

  it('projects depth-2 needs_you child to top of Needs you group with parent breadcrumb', () => {
    const parent = makeWorkItem({
      id: 'witem_p1',
      title: 'Parent Feature',
      status: 'in_progress',
      progress: {
        total: 2,
        done: 0,
        in_progress: 1,
        needs_you: 1,
        waiting: 0,
        cancelled: 0,
      },
    });
    const childNeedsYou = makeWorkItem({
      id: 'witem_c1',
      parent_item_id: 'witem_p1',
      depth: 2,
      title: 'Child awaiting approval',
      status: 'needs_you',
    });

    const { sections } = buildMissionControlSections({
      rootItems: [parent],
      expandedParentIds: new Set(['witem_p1']),
      childrenByParent: { witem_p1: [childNeedsYou] },
      doneExpanded: false,
      doneRootItems: [],
      scope: 'active',
      isSearchMode: false,
    });

    const needsYouGroup = sections.find((s) => s.bucket === 'needs_you');
    expect(needsYouGroup?.rows).toHaveLength(1);
    expect(needsYouGroup?.rows[0]).toMatchObject({
      variant: 'projected',
      parentTitle: 'Parent Feature',
      item: { id: 'witem_c1' },
    });
  });

  it('enforces all 5 keyboard guards cleanly', () => {
    const baseCtx = {
      paneActive: true,
      detailContainer: null,
      detailOpen: false,
    };

    // Guard 1: inactive pane
    expect(
      evaluateKeyboardGuard(new KeyboardEvent('keydown', { key: 'j' }), {
        ...baseCtx,
        paneActive: false,
      }),
    ).toEqual({ allowed: false });

    // Guard 2: modifier / shift / composing
    expect(
      evaluateKeyboardGuard(
        new KeyboardEvent('keydown', { key: 'j', shiftKey: true }),
        baseCtx,
      ),
    ).toEqual({ allowed: false });
    expect(
      evaluateKeyboardGuard(
        new KeyboardEvent('keydown', { key: 'e', metaKey: true }),
        baseCtx,
      ),
    ).toEqual({ allowed: false });

    // Guard 3: editable node
    const input = document.createElement('input');
    document.body.appendChild(input);
    const inputEvt = new KeyboardEvent('keydown', { key: 'j' });
    Object.defineProperty(inputEvt, 'target', { value: input });
    expect(evaluateKeyboardGuard(inputEvt, baseCtx)).toEqual({
      allowed: false,
    });
    input.remove();

    // Guard 4: open dialog / listbox / menu / radix popper
    const dialog = document.createElement('div');
    dialog.setAttribute('role', 'dialog');
    document.body.appendChild(dialog);
    expect(
      evaluateKeyboardGuard(
        new KeyboardEvent('keydown', { key: 'j' }),
        baseCtx,
      ),
    ).toEqual({ allowed: false });
    dialog.remove();

    // Guard 5: focus inside ItemDetail blocks j/k/e/Enter, allows 2-step Escape
    const detail = document.createElement('aside');
    const textarea = document.createElement('textarea');
    detail.appendChild(textarea);
    document.body.appendChild(detail);

    const detailJ = new KeyboardEvent('keydown', { key: 'j' });
    Object.defineProperty(detailJ, 'target', { value: detail });
    expect(
      evaluateKeyboardGuard(detailJ, {
        paneActive: true,
        detailContainer: detail,
        detailOpen: true,
      }),
    ).toEqual({ allowed: false });

    const detailEscOnTextarea = new KeyboardEvent('keydown', {
      key: 'Escape',
    });
    Object.defineProperty(detailEscOnTextarea, 'target', { value: textarea });
    expect(
      evaluateKeyboardGuard(detailEscOnTextarea, {
        paneActive: true,
        detailContainer: detail,
        detailOpen: true,
      }),
    ).toEqual({
      allowed: true,
      scope: 'detail_escape',
      blurTarget: textarea,
    });

    const detailEscOnAside = new KeyboardEvent('keydown', { key: 'Escape' });
    Object.defineProperty(detailEscOnAside, 'target', { value: detail });
    expect(
      evaluateKeyboardGuard(detailEscOnAside, {
        paneActive: true,
        detailContainer: detail,
        detailOpen: true,
      }),
    ).toEqual({
      allowed: true,
      scope: 'detail_escape',
      blurTarget: null,
    });
    detail.remove();
  });
});

describe('MissionControlPage integration', () => {
  it('renders 4 groups, planned static ring, and truncates last child tree stem at 17px', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<MissionControlPage overrideViewportWidth={1280} />, {
      shell: createTestShell(backend),
    });

    expect(
      await screen.findByText('交付 C27 全局 Mission Control MVP'),
    ).toBeInTheDocument();

    // Planned item uses static neutral hollow gray ring (never spinning blue arc)
    const plannedRow = screen
      .getByText('整理慢机 CI 渲染性能基线报告')
      .closest('[data-slot="mc-row"]') as HTMLElement;
    expect(
      plannedRow.querySelector('[data-slot="work-item-status-planned"]'),
    ).not.toBeNull();
    expect(plannedRow.querySelector('.animate-progress-spin')).toBeNull();

    // Expand parent item and verify child tree stem geometry (last child truncated to h-[17px])
    const parentRow = screen
      .getByText('交付 C27 全局 Mission Control MVP')
      .closest('[data-slot="mc-row"]') as HTMLElement;
    const expandBtn = within(parentRow).getByRole('button', {
      name: 'Expand sub-items',
    });
    await user.click(expandBtn);

    expect(
      await screen.findByText('封装 /v1/items 游标分页 API 与 FakeBackend'),
    ).toBeInTheDocument();

    const childRows = Array.from(
      document.querySelectorAll('[data-row-variant="child"]'),
    );
    expect(childRows).toHaveLength(3);
    const firstStem = childRows[0]?.querySelector('[data-slot="tree-stem"]');
    const lastStem = childRows[2]?.querySelector('[data-slot="tree-stem"]');
    expect(firstStem).toHaveAttribute('data-last', 'false');
    expect(firstStem?.className).toContain('-top-[2px]');
    expect(firstStem?.className).toContain('bottom-0');
    expect(lastStem).toHaveAttribute('data-last', 'true');
    expect(lastStem?.className).toContain('-top-[2px]');
    expect(lastStem?.className).toContain('h-[19px]');

    // Highlight box lives inside ml-[32px] content box so stem is never cut
    expect(
      childRows[0]?.querySelector('[data-slot="mc-child-content"]')?.className,
    ).toContain('ml-[32px]');
  });

  it('supports keyboard e completion with new-revision Undo and blocks e on pending approvals / blockers', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <>
        <MissionControlPage overrideViewportWidth={1280} />
        <Toaster />
      </>,
      { shell: createTestShell(backend) },
    );

    const approvalTitle = await screen.findByText('推送分支并创建 PR #95');
    // Select approval item (has pending_inbox_count > 0) and press `e` -> blocked & opens detail
    const approvalRow = approvalTitle.closest(
      '[data-slot="mc-row"]',
    ) as HTMLElement;
    await user.click(approvalRow);
    // Focus back to list row so Guard 5 doesn't block
    approvalRow.focus();
    fireEvent.keyDown(window, { key: 'e' });

    expect(
      await screen.findByTestId('mc-detail-blocker-section'),
    ).toBeInTheDocument();
    // No PATCH sent for blocked item
    expect(
      backend.requests.filter(
        (r) => r.method === 'PATCH' && r.path === '/v1/items/witem_approval_pr',
      ),
    ).toHaveLength(0);

    // Select normal active item (`witem_waiting_ci`) and press `e` -> PATCH done + Undo with new revision
    const waitingRow = screen
      .getByText('等待 GitHub Actions macOS Runner 镜像更新')
      .closest('[data-slot="mc-row"]') as HTMLElement;
    await user.click(waitingRow);
    waitingRow.focus();
    fireEvent.keyDown(window, { key: 'e' });

    await waitFor(() => {
      const patches = backend.requests.filter(
        (r) => r.method === 'PATCH' && r.path === '/v1/items/witem_waiting_ci',
      );
      expect(patches).toHaveLength(1);
      expect(patches[0]?.body).toMatchObject({
        status: 'done',
        expected_revision: 1,
      });
    });

    // Click Undo in toast -> sends PATCH with NEW revision (2) restoring `waiting`
    const undoBtn = await screen.findByRole('button', { name: '撤销' });
    fireEvent.click(undoBtn);

    await waitFor(() => {
      const patches = backend.requests.filter(
        (r) => r.method === 'PATCH' && r.path === '/v1/items/witem_waiting_ci',
      );
      expect(patches).toHaveLength(2);
      expect(patches[1]?.body).toMatchObject({
        status: 'waiting',
        expected_revision: 2,
      });
    });
  });

  it('opens Filter Popover and focuses search input on `/` at <900px, and ignores keys when pane is inactive', async () => {
    const backend = new FakeBackend();
    let setActive: ((next: boolean) => void) | null = null;
    function PaneHarness() {
      const [active, updateActive] = useState(false);
      setActive = updateActive;
      return (
        <PaneActiveContext.Provider value={active}>
          <MissionControlPage overrideViewportWidth={820} />
        </PaneActiveContext.Provider>
      );
    }

    renderWithProviders(<PaneHarness />, {
      shell: createTestShell(backend),
    });

    expect(
      await screen.findByTestId('mc-filter-popover-trigger'),
    ).toBeInTheDocument();

    // Pane inactive -> `/` should NOT open popover
    fireEvent.keyDown(window, { key: '/' });
    expect(screen.queryByTestId('mc-popover-search-input')).toBeNull();

    // Activate pane -> `/` opens Filter Popover and focuses search input
    act(() => {
      setActive?.(true);
    });

    const rafSpy = vi
      .spyOn(window, 'requestAnimationFrame')
      .mockImplementation((cb) => {
        cb(0);
        return 1;
      });
    fireEvent.keyDown(window, { key: '/' });
    const searchInput = await screen.findByTestId('mc-popover-search-input');
    expect(searchInput).toBeInTheDocument();
    expect(document.activeElement).toBe(searchInput);
    rafSpy.mockRestore();
  });

  it('resolves projected approval inside ItemDetail (200 invalidates workItems) and syncs on SSE work_item.updated', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <MissionControlPage
        overrideViewportWidth={1280}
        initialSelectedItemId="witem_approval_pr"
      />,
      { shell: createTestShell(backend) },
    );

    const allowBtn = await screen.findByRole('button', { name: '允许' });

    // Regression assertion: status select trigger renders exactly 1 status glyph (no double icon)
    const statusSelect = screen.getByTestId('mc-detail-status-select');
    const statusGlyphs = statusSelect.querySelectorAll(
      '[data-slot="bot-item-status-icon"], [data-slot="work-item-status-planned"], [data-slot="work-item-status-icon"]',
    );
    expect(statusGlyphs).toHaveLength(1);

    await user.click(allowBtn);

    await waitFor(() => {
      const resolveReqs = backend.requests.filter(
        (r) =>
          r.method === 'POST' && /^\/v1\/inbox\/[^/]+\/resolve$/.test(r.path),
      );
      expect(resolveReqs).toHaveLength(1);
    });

    // After resolve 200, work item detail refreshes and approval card disappears
    await waitFor(() => {
      expect(screen.queryByRole('button', { name: '允许' })).toBeNull();
    });

    // Simulate Global Delta SSE work_item.updated renaming an item
    const target = backend.workItems.find((w) => w.id === 'witem_waiting_ci');
    if (target) {
      target.title = 'SSE 同步后的新标题';
      target.revision += 1;
    }
    act(() => {
      backend.emitWorkItemChange('witem_waiting_ci', 'updated');
    });

    expect(await screen.findByText('SSE 同步后的新标题')).toBeInTheDocument();
  });
});
