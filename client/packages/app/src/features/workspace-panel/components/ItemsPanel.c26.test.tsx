import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { extractMarkdownHeadings } from './artifacts-helpers';
import { ArtifactsPanel } from './ArtifactsPanel';
import { BotInfoPanel } from './BotInfoPanel';
import { formatWorkItemNum } from './items-helpers';
import { ItemsPanel } from './ItemsPanel';

import type { WorkItemComment, WorkItemView } from '@/lib/api';
import { getPrefsActions } from '@/store/prefs';
import {
  getWorkbenchState,
  hydrateWorkbenchTabs,
  sanitizePanelTabs,
  WORKBENCH_TABS_STORAGE_KEY,
} from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function makeWorkItem(overrides: Partial<WorkItemView> = {}): WorkItemView {
  const now = new Date().toISOString();
  return {
    id: 'wi_183',
    parent_item_id: null,
    parent_title: null,
    depth: 0,
    owner_bot_id: SEED_BOT_IDS.devLead,
    owner_bot_handle: 'designer',
    origin_bot_id: 'bot_lead',
    origin_bot_handle: 'lead',
    project_id: null,
    worktree_id: 'wt_ello',
    worktree_branch: 'feat/89-ui-ux-batch7b',
    session_id: 'sess_lead_183',
    swarm_task_id: null,
    title: '共创定稿：Ello 特色 Bot Home & ItemDetail',
    description: '承接 lead 交接的右栏工作台 UAT 共创任务，打磨方案 A+。',
    done_means: 'Owner 拍板方案 A+ 并完成三门禁验证',
    status: 'needs_you',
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
    links: [
      {
        id: 'lnk_wt',
        item_id: 'wi_183',
        link_kind: 'worktree',
        target_ref: 'wt_ello',
        inbox_item_id: null,
        label: 'worktree',
        created_at: now,
      },
      {
        id: 'lnk_sess',
        item_id: 'wi_183',
        link_kind: 'session',
        target_ref: 'sess_lead_183',
        inbox_item_id: null,
        label: 'lead: 共创交接',
        created_at: now,
      },
    ],
    revision: 1,
    created_at: now,
    updated_at: now,
    closed_at: null,
    ...overrides,
  };
}

describe('C25 legacy diff tab hydration & C26 Scheme A+ Bot Home / Bot Settings / ItemDetail', () => {
  beforeEach(() => {
    HTMLElement.prototype.hasPointerCapture = () => false;
    HTMLElement.prototype.releasePointerCapture = () => undefined;
    HTMLElement.prototype.scrollIntoView = () => undefined;
    localStorage.clear();
    getPrefsActions().setLocale('zh-CN');
  });

  it('silently filters legacy kind="diff" and kind="items" tabs during localStorage hydration', () => {
    localStorage.setItem(
      WORKBENCH_TABS_STORAGE_KEY,
      JSON.stringify([
        { id: 'diff', kind: 'diff' },
        { id: 'items:sprint', kind: 'items', title: 'Old Items' },
        { id: 'browser', kind: 'browser' },
        { id: 'terminal:1', kind: 'terminal', title: 'Terminal 1' },
      ]),
    );

    const hydrated = hydrateWorkbenchTabs(localStorage);
    expect(hydrated.map((t) => t.kind)).toEqual(['browser', 'terminal']);

    const cleaned = sanitizePanelTabs([
      { id: 'diff', kind: 'diff' },
      { id: 'code', kind: 'code', file: 'README.md' },
      null,
      { id: '', kind: 'browser' },
    ]);
    expect(cleaned).toEqual([{ id: 'code', kind: 'code', file: 'README.md' }]);
  });

  it('formats work item numbers cleanly without underscore truncation fragments', () => {
    expect(formatWorkItemNum('wi_183')).toBe('#183');
    expect(formatWorkItemNum('witem_01seed_needs_you')).toBe('#1');
    expect(formatWorkItemNum('witem_02seed_in_progress')).toBe('#2');
    expect(formatWorkItemNum('witem_03seed_waiting')).toBe('#3');
    expect(formatWorkItemNum('witem_04seed_done')).toBe('#4');
    expect(formatWorkItemNum('item_alpha_beta')).toBe('#BETA');
    expect(formatWorkItemNum('witem_01seed_needs_you')).not.toContain('_');
    // Never renders fake #0 even for non-ULID trailing zero IDs
    expect(formatWorkItemNum('witem_sub_0')).not.toBe('#0');
    expect(formatWorkItemNum('witem_000')).not.toBe('#0');
    expect(formatWorkItemNum('01J00000000000000000000000')).toBe('#0000');
  });

  it('renders pure Bot Home with zero @ prefix, Closed > 5 Show N more collapse, and drills to Bot Settings with Esc focus return', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const botId = backend.bots[0]?.id ?? SEED_BOT_IDS.devLead;

    // Seed 7 closed items to verify Show 2 more collapse
    for (let i = 1; i <= 7; i += 1) {
      backend.workItems.push(
        makeWorkItem({
          id: `wi_closed_${String(i)}`,
          owner_bot_id: botId,
          owner_bot_handle: 'dev-lead',
          title: `归档任务 ${String(i)}`,
          status: 'done',
        }),
      );
    }

    const { container } = renderWithProviders(<BotInfoPanel botId={botId} />, {
      shell: createTestShell(backend),
    });

    const header = await screen.findByTestId('bot-home-header');
    expect(header.textContent).toContain('dev-lead');
    expect(header.textContent).not.toContain('@dev-lead');

    // Closed group shows 5 by default + localized expand/collapse button
    const showMoreBtn = await screen.findByRole('button', {
      name: /展开其余 \d+ 项/,
    });
    await user.click(showMoreBtn);
    expect(screen.getByRole('button', { name: '收起' })).toBeInTheDocument();

    // Real /v1/workflows automations section: never renders hardcoded fake "Tidy memory" or English prompt
    expect(screen.queryByText('Tidy memory')).toBeNull();
    expect(screen.queryByText(/Ask .* in chat/i)).toBeNull();
    // Unified BotAvatar renders inside bot-home-header
    expect(
      header.querySelector('[data-slot="bot-avatar"]'),
    ).toBeInTheDocument();

    // Drill into Bot Settings via ⚙️ button
    const gearBtn = screen.getByRole('button', { name: 'Bot Settings' });
    await user.click(gearBtn);
    const settingsView = await screen.findByTestId('bot-settings-view');
    expect(settingsView).toBeInTheDocument();
    expect(settingsView.textContent).not.toContain('@dev-lead');
    expect(container.querySelectorAll('select')).toHaveLength(0);

    // Esc returns to Bot Home
    settingsView.focus();
    await user.keyboard('{Escape}');
    expect(await screen.findByTestId('bot-home-header')).toBeInTheDocument();
  });

  it('supports MVP 6-state geometric icon dropdown (zero Snooze), 409 optimistic lock auto-refresh, and worktree pill opening Files tab', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const botId = backend.bots[0]?.id ?? SEED_BOT_IDS.devLead;
    const targetItem = backend.workItems[0];
    if (!targetItem) throw new Error('expected seed work item');

    renderWithProviders(<ItemsPanel botId={botId} />, {
      shell: createTestShell(backend),
    });

    await user.click(await screen.findByText(targetItem.title));
    const detail = await screen.findByTestId('item-detail-view');

    // Worktree pill opens Files (kind: "code"), never "diff"
    const worktreePill = within(detail).queryByRole('button', {
      name: /worktree|feat\//i,
    });
    if (worktreePill) {
      await user.click(worktreePill);
      expect(getWorkbenchState().activeTab).toBe('code');
    }

    // Resolve projected inbox item via POST /v1/inbox/{id}/resolve
    const firstInboxId = targetItem.pending_inbox_ids[0];
    if (firstInboxId) {
      const projected = await screen.findByTestId(
        `projected-inbox-${firstInboxId}`,
      );
      expect(projected).toHaveClass('security-surface');
      await user.click(
        within(projected).getByRole('button', { name: '允许本次' }),
      );
      await waitFor(() => {
        expect(
          backend.requests.some(
            (r) =>
              r.method === 'POST' &&
              r.path === `/v1/inbox/${firstInboxId}/resolve`,
          ),
        ).toBe(true);
      });
    }

    // Open 6-state status dropdown -> verify NO Snooze option
    targetItem.revision += 5;
    await user.click(within(detail).getByTestId('item-status-trigger'));
    const statusMenu = await screen.findByTestId('item-status-menu');
    expect(within(statusMenu).queryByText(/Snooze/i)).toBeNull();
    expect(within(statusMenu).getAllByRole('menuitem')).toHaveLength(6);

    // Click 进行中 -> triggers 409 REVISION_CONFLICT auto-refresh
    await user.click(
      within(statusMenu).getByRole('menuitem', { name: '进行中' }),
    );
    expect(
      await screen.findByTestId('item-revision-conflict'),
    ).toBeInTheDocument();
  });

  it('renders honest relay chain (hides for single-bot, shows planned downstream dashed) and live Sub-items toggle/create syncing Bot Home progress', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const botId = backend.bots[0]?.id ?? SEED_BOT_IDS.devLead;

    const parentItem = makeWorkItem({
      id: 'wi_300',
      owner_bot_id: botId,
      owner_bot_handle: 'designer',
      origin_bot_id: 'bot_lead',
      origin_bot_handle: 'lead',
      title: '方案 A+ 主事项',
      status: 'in_progress',
    });
    const child1 = makeWorkItem({
      id: 'wi_301',
      parent_item_id: 'wi_300',
      owner_bot_id: botId,
      owner_bot_handle: 'designer',
      origin_bot_id: null,
      origin_bot_handle: null,
      title: '完成原型定稿',
      status: 'done',
    });
    const child2 = makeWorkItem({
      id: 'wi_302',
      parent_item_id: 'wi_300',
      owner_bot_id: 'bot_acceptance',
      owner_bot_handle: 'acceptance',
      origin_bot_id: null,
      origin_bot_handle: null,
      title: '人工验收签收',
      status: 'planned',
    });

    backend.workItems = [parentItem, child1, child2];

    renderWithProviders(<ItemsPanel botId={botId} />, {
      shell: createTestShell(backend),
    });

    // Bot Home shows 1/2 progress chip
    expect(await screen.findByTestId('item-progress-wi_300')).toHaveTextContent(
      '1/2',
    );

    // Open ItemDetail
    await user.click(screen.getByText('方案 A+ 主事项'));
    const detail = await screen.findByTestId('item-detail-view');

    // Honest relay chain shows lead -> designer ⇢ acceptance 待开始 (zero @ prefix)
    const relay = await screen.findByTestId('honest-relay-strip');
    expect(relay.textContent).toContain('lead');
    expect(relay.textContent).toContain('designer');
    expect(relay.textContent).toContain('acceptance');
    expect(relay.textContent).not.toContain('@');
    expect(
      within(relay).getByTestId('relay-planned-bot_acceptance'),
    ).toBeInTheDocument();

    // Toggle child2 done -> progress ring updates to 2/2
    await user.click(
      within(detail).getByRole('button', { name: /切换 人工验收签收/ }),
    );
    expect(
      await within(detail).findByTestId('sub-items-ratio'),
    ).toHaveTextContent('2/2');

    // Add a new sub-item via "添加子步骤…"
    const addInput = within(detail).getByPlaceholderText('添加子步骤…');
    await user.type(addInput, '补充 E2E 冒烟用例{Enter}');
    expect(
      await within(detail).findByText('补充 E2E 冒烟用例'),
    ).toBeInTheDocument();
    expect(within(detail).getByTestId('sub-items-ratio')).toHaveTextContent(
      '2/3',
    );

    // Return to Bot Home -> progress chip synced to 2/3
    await user.click(within(detail).getByRole('button', { name: '返回概览' }));
    expect(await screen.findByTestId('item-progress-wi_300')).toHaveTextContent(
      '2/3',
    );
  });

  it('supports Activity Needs you 1-9 quick select, Shift+click into reply dock, and Replying to strip dismissal', async () => {
    const backend = new FakeBackend();
    const item = makeWorkItem({
      id: 'wi_400',
      origin_bot_id: null,
      origin_bot_handle: null,
    });
    const askComment: WorkItemComment = {
      id: 'cmt_ask_1',
      item_id: item.id,
      author_kind: 'bot',
      author_bot_id: item.owner_bot_id,
      author_handle: 'designer',
      body: '请确认方案 A+ 交互细节。',
      attachments_json: JSON.stringify({
        ask: {
          question: '按方案 A+ 冻结规格吗？',
          options: [
            { label: '定稿方案 A+', recommended: true },
            { label: '还有细节想微调' },
          ],
        },
      }),
      created_at: new Date().toISOString(),
    };
    backend.workItems.push(item);
    backend.workItemComments[item.id] = [askComment];

    renderWithProviders(
      <ItemsPanel botId={item.owner_bot_id} initialSelectedId={item.id} />,
      { shell: createTestShell(backend) },
    );

    const detail = await screen.findByTestId('item-detail-view');
    // Single-bot item with no sub-items hides relay strip and sub-items card
    expect(screen.queryByTestId('honest-relay-strip')).toBeNull();
    expect(screen.queryByTestId('sub-items-card')).toBeNull();

    // Replying to strip is visible and dismissible (comments load via TanStack Query)
    const strip = await screen.findByTestId('replying-to-strip');
    expect(strip).toHaveTextContent('按方案 A+ 冻结规格吗？');

    // Shift+click option 2 populates reply box instead of submitting
    const opt2 = detail.querySelector<HTMLButtonElement>(
      '[data-ask-option="2"]',
    );
    if (!opt2) throw new Error('missing ask option 2');
    fireEvent.click(opt2, { shiftKey: true });
    const replyBox = within(detail).getByLabelText('添加评论');
    expect(replyBox).toHaveValue('还有细节想微调 — ');

    // First Esc while reply box has draft only blurs textarea (does NOT close ItemDetail)
    fireEvent.keyDown(replyBox, { key: 'Escape' });
    expect(screen.getByTestId('item-detail-view')).toBeInTheDocument();

    // Keyboard '1' quick-selects option 1 and folds ask card
    detail.focus();
    fireEvent.keyDown(detail, { key: '1' });
    expect(await within(detail).findByText(/已答复/)).toBeInTheDocument();
    expect(within(detail).getByText('定稿方案 A+')).toBeInTheDocument();
  });

  it('resolves bot comment author_bot_id ULID to display_name/handle with truncate instead of exposing raw ULID', async () => {
    const backend = new FakeBackend();
    const rawUlidBotId = 'bot_01M9G5J4X8Q2K7R3W9N1P4G5JA';
    const baseBot = backend.bots[0];
    if (!baseBot) throw new Error('expected seed bot');
    backend.bots.push({
      ...baseBot,
      id: rawUlidBotId,
      handle: 'qa-specialist',
      display_name: 'QA Specialist Ultra Long Name',
    });

    const item = makeWorkItem({
      id: 'wi_401',
      owner_bot_id: baseBot.id,
      owner_bot_handle: baseBot.handle,
    });
    const ulidComment: WorkItemComment = {
      id: 'cmt_ulid_1',
      item_id: item.id,
      author_kind: 'bot',
      author_bot_id: rawUlidBotId,
      author_handle: null,
      body: '已复核 E2 回归用例并确认通过。',
      created_at: new Date().toISOString(),
    };
    backend.workItems = [item];
    backend.workItemComments[item.id] = [ulidComment];

    renderWithProviders(
      <ItemsPanel botId={item.owner_bot_id} initialSelectedId={item.id} />,
      { shell: createTestShell(backend) },
    );

    const detail = await screen.findByTestId('item-detail-view');
    const authorEl = await within(detail).findByText(
      'QA Specialist Ultra Long Name',
    );
    expect(authorEl).toBeInTheDocument();
    expect(authorEl).toHaveClass('truncate');
    expect(detail.textContent).not.toContain(rawUlidBotId);
  });

  it('renders real /v1/workflows automations for the bot and quiet empty hint when none exist', async () => {
    const backend = new FakeBackend();
    const botId = backend.bots[0]?.id ?? SEED_BOT_IDS.devLead;
    backend.workflows = [
      {
        id: 'wf_bot_real_1',
        name: '每日代码质量巡检',
        bot_id: botId,
        project_id: null,
        worktree_id: null,
        trigger_kind: 'cron',
        schedule_expr: '0 9 * * *',
        timezone: 'Asia/Shanghai',
        prompt: 'Run quality audit',
        enabled: true,
        precheck_cmd: null,
        precheck_timeout_s: 30,
        overlap_policy: 'skip',
        delivery_policy: 'never',
        target_connector_id: null,
        target_peer_id: null,
        last_run_id: null,
        last_status: 'idle',
        next_fire_at: null,
        revision: 1,
        created_at: '2026-06-01T00:00:00Z',
        updated_at: '2026-06-01T00:00:00Z',
      },
    ];

    const { unmount } = renderWithProviders(<BotInfoPanel botId={botId} />, {
      shell: createTestShell(backend),
    });

    expect(
      await screen.findByTestId('bot-automation-wf_bot_real_1'),
    ).toHaveTextContent('每日代码质量巡检');
    expect(screen.queryByText('Tidy memory')).toBeNull();
    unmount();

    backend.workflows = [];
    renderWithProviders(<BotInfoPanel botId={botId} />, {
      shell: createTestShell(backend),
    });
    expect(await screen.findByTestId('bot-automations-empty')).toBeVisible();
  });

  it('renders ArtifactsPanel with heading TOC toggle and markdown body', async () => {
    const user = userEvent.setup();
    const md = '# Title One\n\n## Section A\n\nBody text\n\n### Sub B\n';
    expect(extractMarkdownHeadings(md)).toHaveLength(3);

    renderWithProviders(
      <ArtifactsPanel
        title="spec.md"
        filePath="docs/spec.md"
        contentOverride={md}
      />,
    );

    expect(screen.getByTestId('artifacts-panel')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /目录/ }));
    const toc = screen.getByTestId('artifacts-toc');
    expect(
      within(toc).getByRole('button', { name: 'Section A' }),
    ).toBeVisible();
  });
});
