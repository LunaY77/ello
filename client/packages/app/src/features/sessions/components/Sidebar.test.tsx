import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { useWorkbenchWorktreesStore } from '../model/workbench-worktrees';

import { BotRow, type BotRowProps } from './BotRow';
import { Sidebar } from './Sidebar';

import type { Bot } from '@/lib/api';
import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
} from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS, SEED_PROJECT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function seedBackend(): FakeBackend {
  const backend = new FakeBackend({
    now: () => new Date('2026-11-23T10:00:00.000Z'),
  });
  backend.addSession({
    id: 's-acl',
    title: 'AgentCatalog 权限审查',
    bot_id: SEED_BOT_IDS.devLead,
    project_id: SEED_PROJECT_IDS.ello,
    session_kind: 'project',
    unread_count: 1,
  });

  backend.addSession({
    id: 's-wt5',
    title: 'wt-5-connectors',
    bot_id: SEED_BOT_IDS.devLead,
    project_id: SEED_PROJECT_IDS.ello,
    session_kind: 'project',
    unread_count: 0,
    active_run: {
      id: 'w'.repeat(32),
      status: 'waiting_for_user',
      started_at: '2026-11-23T09:59:00.000Z',
    },
  });

  backend.addSession({
    id: 's-arch',
    title: '已归档历史重构',
    bot_id: SEED_BOT_IDS.devLead,
    project_id: SEED_PROJECT_IDS.ello,
    session_kind: 'project',
    archived_at: '2026-11-22T10:00:00.000Z',
  });

  return backend;
}

describe('Sidebar (C09-C12 pure Bot-First)', () => {
  beforeEach(() => {
    resetWorkbenchState();
    useWorkbenchWorktreesStore.getState().reset();
    const prefs = getPrefsActions();
    prefs.setLocale('zh-CN');
    prefs.setTheme('light');
    prefs.setRightPanelOpen(false);
    prefs.setSidebarSort('recent');
    prefs.setPinnedBotIds([]);
    prefs.setManualBotOrder([]);
    prefs.setCollapsedFolderIds([]);
    getOverlaysActions().openDialog(null);
    const wb = getWorkbenchActions();
    wb.setSplit(null);
    if (getWorkbenchState().sidebarFilter.unreadOnly) wb.toggleUnreadFilter();
    if (getWorkbenchState().sidebarFilter.showArchived)
      wb.toggleArchivedFilter();
  });

  it('renders pure Bot-First sidebar without Projects tree, Inbox card, or border-r, and opens ⌘K from top Search bar', async () => {
    const user = userEvent.setup();
    const backend = seedBackend();
    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    const aside = await screen.findByRole('navigation', { name: 'Bots' });
    expect(aside.className).not.toContain('border-r');
    expect(within(aside).queryByText('项目')).toBeNull();
    expect(within(aside).queryByText('待办')).toBeNull();

    const searchBtn = within(aside).getByTestId('sidebar-search-trigger');
    await user.click(searchBtn);
    expect(getOverlaysState().dialog).toBe('palette');
  });

  it('deduplicates pinned Bots in top section, preserves folder_id for unpin restore, and shows subtle Pinned above hint when all folder members are pinned', async () => {
    const backend = seedBackend();
    backend.seedBotFolder({
      id: 'bfld_core',
      name: 'Core Squad',
      bot_ids: [SEED_BOT_IDS.devLead],
    });
    getPrefsActions().setPinnedBotIds([SEED_BOT_IDS.devLead]);

    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    await screen.findByText('Core Squad');
    await screen.findByText('Dev Lead');
    // Dev Lead renders once in Pinned, hidden inside Core Squad, with subtle "已置顶" line inside expanded folder
    expect(screen.getAllByText('Dev Lead')).toHaveLength(1);
    expect(screen.queryByText('@dev-lead')).toBeNull();
    expect(
      document.querySelector('[data-slot="folder-pinned-above-hint"]'),
    ).toHaveTextContent('已置顶');

    // Unpinning Dev Lead automatically restores it inside Core Squad
    getPrefsActions().setPinnedBotIds([]);
    await waitFor(() => {
      expect(
        document.querySelector('[data-slot="folder-pinned-above-hint"]'),
      ).toBeNull();
    });
    const folderChildren = document.querySelector<HTMLElement>(
      '[data-slot="bot-folder-children"]',
    );
    expect(folderChildren?.textContent).toContain('Dev Lead');
    expect(
      backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead)?.folder_id,
    ).toBe('bfld_core');
  });

  it('renders waiting_for_user session with amber needs_you StatusDot instead of blue running spinner', async () => {
    const backend = seedBackend();
    renderWithProviders(<Sidebar />, {
      route: '/s/s-wt5',
      shell: createTestShell(backend),
    });

    const link = await screen.findByRole('link', { name: /wt-5-connectors/ });
    expect(link).toHaveAttribute('aria-current', 'page');
    const dot = link.querySelector('[data-slot="status-dot"]');
    expect(dot).toHaveAttribute('data-status', 'needs_you');
  });

  it('matches collapsed older sessions during inline search and temporarily expands them without mutating collapsed state', async () => {
    const user = userEvent.setup();
    const backend = seedBackend();
    for (let idx = 1; idx <= 6; idx += 1) {
      backend.addSession({
        id: `s-old-${idx}`,
        title: idx === 1 ? 'Deep Needle Legacy Task' : `Routine Sync ${idx}`,
        bot_id: SEED_BOT_IDS.devLead,
        project_id: SEED_PROJECT_IDS.ello,
        session_kind: 'project',
        updated_at: `2026-11-20T0${idx}:00:00.000Z`,
      });
    }

    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    await screen.findByText('Dev Lead');
    // Older session is collapsed behind "展开其余 ... 条旧会话"
    expect(screen.queryByText('Deep Needle Legacy Task')).toBeNull();

    // Open inline search and type needle -> automatically expands older sessions
    await user.click(screen.getByTestId('sidebar-inline-search-toggle'));
    const input = screen.getByLabelText('筛选 Bot 或文件夹…');
    await user.type(input, 'Needle');

    expect(
      await screen.findByText('Deep Needle Legacy Task'),
    ).toBeInTheDocument();

    // Esc clears & collapses inline search, restoring collapsed older sessions
    await user.keyboard('{Escape}');
    await waitFor(() => {
      expect(screen.queryByText('Deep Needle Legacy Task')).toBeNull();
    });
  });

  it('filters conversations by unreadOnly and showArchived via sort & view menu', async () => {
    const user = userEvent.setup();
    const backend = seedBackend();
    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    expect(
      await screen.findByText('AgentCatalog 权限审查'),
    ).toBeInTheDocument();
    expect(screen.queryByText('已归档历史重构')).toBeNull();

    await user.click(screen.getByTestId('sidebar-sort-menu'));
    await user.click(
      await screen.findByRole('menuitemcheckbox', { name: '显示已归档' }),
    );
    expect(await screen.findByText('已归档历史重构')).toBeInTheDocument();

    await user.click(
      await screen.findByRole('menuitemcheckbox', { name: '只看未读' }),
    );
    await waitFor(() => {
      expect(screen.queryByText('wt-5-connectors')).toBeNull();
    });
    expect(screen.getByText('AgentCatalog 权限审查')).toBeInTheDocument();
  });

  it('starts fresh Home Chat directly on 200 OK and shows 409 HOME_SESSION_BUSY AlertDialog focusing Cancel first', async () => {
    const user = userEvent.setup();
    const backend = seedBackend();
    // Make @dev-lead home session busy with a pending inbox item
    const devLead = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
    const firstInbox = backend.inbox[0];
    if (devLead?.home_session_id && firstInbox) {
      firstInbox.state = 'pending';
      firstInbox.session_id = devLead.home_session_id;
    }

    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    await screen.findByText('Dev Lead');
    fireEvent.contextMenu(screen.getByText('Dev Lead'));
    await user.click(
      await screen.findByRole('menuitem', { name: '开启全新主会话' }),
    );

    // 409 HOME_SESSION_BUSY triggers AlertDialog with focus on Cancel button
    const dialog = await screen.findByRole('alertdialog');
    expect(within(dialog).getByText('当前主会话正在运行')).toBeInTheDocument();
    const cancelBtn = within(dialog).getByRole('button', { name: '取消' });
    expect(document.activeElement).toBe(cancelBtn);

    // Force confirm resets home session
    await user.click(
      within(dialog).getByRole('button', {
        name: '强制停止并开启全新主会话',
      }),
    );
    await waitFor(() => {
      expect(screen.queryByRole('alertdialog')).toBeNull();
    });
  });

  it('creates a new Side Chat in 1 click from BotRow + button', async () => {
    const backend = seedBackend();
    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    await screen.findByText('Dev Lead');
    const beforeCount = backend.allSessions().length;
    const newChatBtn = screen.getByRole('button', {
      name: '新建侧聊 Dev Lead',
      hidden: true,
    });
    fireEvent.click(newChatBtn);
    await waitFor(() => {
      expect(backend.allSessions().length).toBe(beforeCount + 1);
    });
  });

  it('supports Manual pointer drag on BotRow main body without triggering accidental Home Chat click', async () => {
    const backend = seedBackend();
    getPrefsActions().setSidebarSort('manual');
    const onNavigate = vi.fn();
    renderWithProviders(<Sidebar onNavigate={onNavigate} />, {
      shell: createTestShell(backend),
    });

    const devLeadText = await screen.findByText('Dev Lead');
    const dailyBriefText = await screen.findByText('Daily Brief');
    const devLeadRow = devLeadText.closest<HTMLElement>('[data-bot-id]');
    const dailyBriefRow = dailyBriefText.closest<HTMLElement>('[data-bot-id]');
    expect(devLeadRow).not.toBeNull();
    expect(dailyBriefRow).not.toBeNull();

    const origElementFromPoint = document.elementFromPoint;
    document.elementFromPoint = vi.fn(() => dailyBriefRow);
    try {
      // Press on the main <button> body (not excluded), drag >= 4px, drop on dailyBrief
      fireEvent.pointerDown(devLeadText, {
        button: 0,
        clientX: 40,
        clientY: 10,
      });
      fireEvent.pointerMove(window, { clientX: 40, clientY: 60 });
      fireEvent.pointerUp(window, { clientX: 40, clientY: 60 });

      // Subsequent click on the main button must be suppressed (no accidental navigation)
      fireEvent.click(devLeadText);
      expect(onNavigate).not.toHaveBeenCalled();

      await waitFor(() => {
        expect(getPrefsState().manualBotOrder.length).toBeGreaterThan(0);
      });
    } finally {
      document.elementFromPoint = origElementFromPoint;
    }
  });

  it('renders subtle empty guidance and New Bot action when there are 0 visible bots', async () => {
    const user = userEvent.setup();
    const backend = seedBackend();
    backend.bots = [];
    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    await waitFor(() => {
      const emptyRow = screen.getByTestId('sidebar-empty-bots');
      expect(within(emptyRow).getByText('还没有 Bot')).toBeInTheDocument();
    });
    const emptyRow = screen.getByTestId('sidebar-empty-bots');
    await user.click(
      within(emptyRow).getByRole('button', { name: '新建 Bot' }),
    );
    expect(getOverlaysState().dialog).toBe('new-bot');
  });

  it('renders explicit Home session as first child row with Home badge, Start Fresh Home Chat menu, no Delete, and deduplicates active highlight between BotRow and Home row', async () => {
    const user = userEvent.setup();
    const backend = seedBackend();
    backend.addSession({
      id: 'home-dev-lead',
      title: '',
      bot_id: SEED_BOT_IDS.devLead,
      project_id: SEED_PROJECT_IDS.ello,
      session_kind: 'home',
      unread_count: 0,
    });
    // Add 6 older side chats so "Show N older" appears; Home must remain pinned at row 1
    for (let idx = 1; idx <= 6; idx += 1) {
      backend.addSession({
        id: `s-extra-${idx}`,
        title: `Extra Side Chat ${idx}`,
        bot_id: SEED_BOT_IDS.devLead,
        project_id: SEED_PROJECT_IDS.ello,
        session_kind: 'project',
        branch: `feat/branch-${idx}`,
        updated_at: `2026-11-20T0${idx}:00:00.000Z`,
      });
    }

    renderWithProviders(<Sidebar />, {
      route: '/s/home-dev-lead',
      shell: createTestShell(backend),
    });

    const homeRow = await waitFor(() => {
      const el = document.querySelector<HTMLElement>(
        '[data-session-id="home-dev-lead"]',
      );
      if (!el) throw new Error('home row not rendered');
      return el;
    });

    // Home row is first session row, has Home icon + Home badge + active highlight
    const allSessionRows = Array.from(
      document.querySelectorAll<HTMLElement>('[data-slot="session-row"]'),
    );
    expect(allSessionRows[0]?.dataset.sessionId).toBe('home-dev-lead');
    expect(homeRow.querySelector('[data-icon="home"]')).not.toBeNull();
    expect(within(homeRow).getByText('主会话')).toBeInTheDocument();
    expect(within(homeRow).getByText('Home')).toBeInTheDocument();
    expect(homeRow.className).toContain('bg-accent');

    // Expanded BotRow must NOT double-highlight when Home row is visible and active
    const devLeadBotRow = document.querySelector<HTMLElement>(
      `[data-bot-id="${SEED_BOT_IDS.devLead}"]`,
    );
    if (!devLeadBotRow) throw new Error('dev-lead bot row not found');
    expect(devLeadBotRow.className).not.toContain('bg-accent ');
    expect(devLeadBotRow.querySelector('[aria-current="page"]')).toBeNull();

    // Ordinary branch-bound side chat uses MessageSquare icon, never GitBranch
    const aclRow = document.querySelector<HTMLElement>(
      '[data-session-id="s-acl"]',
    );
    expect(
      aclRow?.querySelector('[data-icon="message-square"]'),
    ).not.toBeNull();

    // Home row context menu offers Start Fresh Home Chat and forbids Delete
    fireEvent.contextMenu(within(homeRow).getByText('主会话'));
    expect(
      await screen.findByRole('menuitem', { name: '开启全新主会话' }),
    ).toBeInTheDocument();
    expect(screen.queryByRole('menuitem', { name: '删除' })).toBeNull();
    await user.keyboard('{Escape}');

    // Collapsing BotRow smoothly folds children via CSS Grid 0fr + inert and shifts active highlight onto BotRow
    const toggleBtn = within(devLeadBotRow).getByRole('button', {
      name: 'Dev Lead',
    });
    await user.click(toggleBtn);
    await waitFor(() => {
      const region = screen.getByTestId(`bot-children-${SEED_BOT_IDS.devLead}`);
      expect(region).toHaveAttribute('data-open', 'false');
      expect(region.className).toContain('grid-rows-[0fr]');
      expect(region.hasAttribute('inert')).toBe(true);
    });
    expect(devLeadBotRow.className).toContain('bg-accent');
  });

  it('renders single-level BotFolderRow with 0.0px guide rail, CSS Grid collapse, zero horizontal divider, and exclusive membership', async () => {
    const user = userEvent.setup();
    const backend = seedBackend();
    backend.seedBotFolder({
      id: 'bfld_core',
      name: 'Core Squad',
      bot_ids: [SEED_BOT_IDS.devLead, SEED_BOT_IDS.qaWatch],
    });
    backend.seedBotFolder({
      id: 'bfld_release',
      name: 'Release Room',
      bot_ids: [SEED_BOT_IDS.dailyBrief],
    });

    renderWithProviders(<Sidebar />, {
      route: `/b/${SEED_BOT_IDS.devLead}`,
      shell: createTestShell(backend),
    });

    await screen.findByText('Core Squad');
    await screen.findByText('Release Room');

    // Zero horizontal divider between folders and ungrouped bots (no pinned bots here)
    expect(screen.queryByRole('separator')).toBeNull();

    // Vertical guide rail aligns at 10.0px (ml-[9.5px] + 1px border-l + pl-[6px])
    const folderContainers = Array.from(
      document.querySelectorAll<HTMLElement>(
        '[data-slot="bot-folder-children"]',
      ),
    );
    expect(folderContainers).toHaveLength(2);
    expect(folderContainers[0]?.className).toContain('ml-[9.5px]');
    expect(folderContainers[0]?.className).toContain('border-l');
    expect(folderContainers[0]?.className).toContain('pl-[6px]');

    // Each bot renders exactly once: foldered bots in their single folder, Researcher in ungrouped area
    expect(screen.getAllByText('Dev Lead')).toHaveLength(1);
    expect(screen.getAllByText('QA Watch')).toHaveLength(1);
    expect(screen.getAllByText('Daily Brief')).toHaveLength(1);
    expect(screen.getAllByText('Researcher')).toHaveLength(1);

    // Clicking folder row toggles collapse and persists collapsedFolderIds
    const folderRow = document.querySelector<HTMLElement>(
      '[data-slot="bot-folder-row"][data-folder-id="bfld_core"]',
    );
    if (!folderRow) throw new Error('bfld_core folder row not found');
    const folderToggle = folderRow.querySelector<HTMLButtonElement>(
      '[data-slot="bot-folder-toggle"]',
    );
    if (!folderToggle) throw new Error('bfld_core toggle not found');
    expect(folderToggle).toHaveAttribute('aria-expanded', 'true');
    await user.click(folderToggle);
    await waitFor(() => {
      expect(getPrefsState().collapsedFolderIds).toContain('bfld_core');
    });
  });

  it('omits duplicate Home badge in EN locale when Home session uses default title "Home"', async () => {
    const backend = seedBackend();
    getPrefsActions().setLocale('en');
    backend.addSession({
      id: 'home-dev-lead',
      title: '',
      bot_id: SEED_BOT_IDS.devLead,
      project_id: SEED_PROJECT_IDS.ello,
      session_kind: 'home',
      unread_count: 0,
    });

    renderWithProviders(<Sidebar />, {
      route: '/s/home-dev-lead',
      shell: createTestShell(backend),
    });

    const homeRow = await waitFor(() => {
      const el = document.querySelector<HTMLElement>(
        '[data-session-id="home-dev-lead"]',
      );
      if (!el) throw new Error('home row not rendered');
      return el;
    });

    expect(within(homeRow).getByText('Home')).toBeInTheDocument();
    expect(homeRow.querySelector('[data-slot="home-badge"]')).toBeNull();
  });

  it('exposes New bot and New folder under the + dropdown menu with zero-modal inline folder creation', async () => {
    const user = userEvent.setup();
    const backend = seedBackend();

    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });
    await screen.findByText('Dev Lead');

    // Sort & view menu no longer contains group items
    await user.click(screen.getByTestId('sidebar-sort-menu'));
    expect(
      await screen.findByRole('menuitemcheckbox', { name: '只看未读' }),
    ).toBeInTheDocument();
    expect(screen.queryByRole('menuitem', { name: '新建群聊' })).toBeNull();
    await user.keyboard('{Escape}');

    // + dropdown menu exposes both "新建 Bot" and "新建文件夹"
    await user.click(screen.getByTestId('sidebar-add-menu'));
    const newBotItem = await screen.findByTestId('sidebar-menu-new-bot');
    const newFolderItem = await screen.findByTestId('sidebar-menu-new-folder');
    expect(newBotItem).toHaveTextContent('新建 Bot');
    expect(newFolderItem).toHaveTextContent('新建文件夹');

    // Selecting "新建 Bot" opens the new-bot dialog in UI store
    await user.click(newBotItem);
    expect(getOverlaysState().dialog).toBe('new-bot');
    getOverlaysActions().openDialog(null);

    // Selecting "新建文件夹" opens inline input without any modal dialog
    await user.click(screen.getByTestId('sidebar-add-menu'));
    await user.click(await screen.findByTestId('sidebar-menu-new-folder'));
    expect(screen.queryByRole('dialog')).toBeNull();
    const inlineInput = await screen.findByTestId('folder-inline-create-input');
    await user.clear(inlineInput);
    await user.type(inlineInput, '日常运营{Enter}');

    await waitFor(() => {
      expect(backend.botFolders.some((f) => f.name === '日常运营')).toBe(true);
    });
    expect(await screen.findByText('日常运营')).toBeInTheDocument();
  });

  it('clears pending folder binding when New Bot here is cancelled so subsequent standalone New Bot stays ungrouped', async () => {
    const user = userEvent.setup();
    const backend = seedBackend();
    backend.seedBotFolder({
      id: 'bfld_eng',
      name: '工程研发',
      bot_ids: [SEED_BOT_IDS.devLead],
    });
    const shell = createTestShell(backend);

    renderWithProviders(<Sidebar />, { shell });
    await screen.findByText('工程研发');

    // 1. Trigger "在此新建 Bot" from folder menu -> arms pending folder binding & opens new-bot dialog
    fireEvent.contextMenu(screen.getByText('工程研发'));
    await user.click(
      await screen.findByRole('menuitem', { name: '在此新建 Bot' }),
    );
    expect(getOverlaysState().dialog).toBe('new-bot');

    // 2. Simulate user cancelling NewBotDialog (Esc / Cancel / backdrop)
    getOverlaysActions().openDialog(null);
    await waitFor(() => {
      expect(getOverlaysState().dialog).toBeNull();
    });

    // 3. Re-open New Bot from top + menu (or external entry like ⌘K) and create a standalone bot
    await user.click(screen.getByTestId('sidebar-add-menu'));
    await user.click(await screen.findByTestId('sidebar-menu-new-bot'));
    expect(getOverlaysState().dialog).toBe('new-bot');

    const createRes = await backend.fetch('http://localhost/v1/bots', {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${backend.token}`,
        'Content-Type': 'application/json',
      },
      body: JSON.stringify({
        name: 'Standalone Bot',
        role: 'Independent',
        default_harness_id: 'native',
        default_model: 'auto/kimi-k3',
      }),
    });
    const created = (await createRes.json()) as { id: string };
    getOverlaysActions().openDialog(null);

    expect(await screen.findByText('Standalone Bot')).toBeInTheDocument();

    // Verify ZERO PATCH /v1/bots/{created.id} binding into bfld_eng was sent
    const patchCalls = backend.requests.filter(
      (req) => req.method === 'PATCH' && req.path === `/v1/bots/${created.id}`,
    );
    expect(patchCalls).toHaveLength(0);
    expect(
      backend.bots.find((b) => b.id === created.id)?.folder_id ?? null,
    ).toBeNull();
  });
});

describe('BotRow (deduplicate line 2 bot name)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  function makeBot(overrides: Partial<Bot> = {}): Bot {
    const seed = new FakeBackend().bots[0];
    if (!seed) throw new Error('expected seed bot');
    return {
      ...seed,
      id: 'bot_1',
      name: 'Claude Helper',
      role: '',
      ...overrides,
    };
  }

  function makeProps(overrides: Partial<BotRowProps> = {}): BotRowProps {
    return {
      bot: makeBot(),
      current: false,
      childCount: 0,
      expanded: false,
      pinned: false,
      attention: {
        needsYouCount: 0,
        isRunning: false,
        unreadCount: 0,
        lastActiveAt: null,
        latestPreview: null,
        avatarStatus: 'none',
      },
      folders: [],
      onToggle: vi.fn(),
      onOpenHome: vi.fn(),
      onNewChat: vi.fn(),
      onStartFreshHomeChat: vi.fn(),
      onTogglePin: vi.fn(),
      onMoveToFolder: vi.fn(),
      onOpenSettings: vi.fn(),
      onTogglePause: vi.fn(),
      onToggleMute: vi.fn(),
      onDeleteBot: vi.fn(),
      ...overrides,
    };
  }

  it('hides line 2 when latestPreview and role both duplicate bot.name or @bot.name', () => {
    const props = makeProps({
      bot: makeBot({ name: 'Claude Helper', role: '@claude helper' }),
      attention: {
        needsYouCount: 0,
        isRunning: false,
        unreadCount: 0,
        lastActiveAt: null,
        latestPreview: 'Claude Helper',
        avatarStatus: 'none',
      },
    });

    renderWithProviders(<BotRow {...props} />);
    expect(screen.getAllByText('Claude Helper')).toHaveLength(1);
    expect(screen.queryByText('@claude helper')).not.toBeInTheDocument();
  });

  it('falls back to non-duplicate role when latestPreview equals @bot.name', () => {
    const props = makeProps({
      bot: makeBot({ name: 'Claude Helper', role: '代码与架构助手' }),
      attention: {
        needsYouCount: 0,
        isRunning: false,
        unreadCount: 0,
        lastActiveAt: null,
        latestPreview: '@Claude Helper',
        avatarStatus: 'none',
      },
    });

    renderWithProviders(<BotRow {...props} />);
    expect(screen.getAllByText('Claude Helper')).toHaveLength(1);
    expect(screen.getByText('代码与架构助手')).toBeInTheDocument();
  });
});

describe('Sidebar workbench: BotFolder 4-item menu, inline rename, Move to folder, safe ungroup, zero WorktreeRow, and Bot actions', () => {
  beforeEach(() => {
    resetWorkbenchState();
    useWorkbenchWorktreesStore.getState().reset();
    const prefs = getPrefsActions();
    prefs.setLocale('zh-CN');
    prefs.setTheme('light');
    prefs.setSidebarSort('recent');
    prefs.setPinnedBotIds([]);
    prefs.setCollapsedFolderIds([]);
    getOverlaysActions().openDialog(null);
  });

  it('exposes 4-item folder context menu and supports inline rename & mark-all-read', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.seedBotFolder({
      id: 'bfld_eng',
      name: '工程研发',
      bot_ids: [SEED_BOT_IDS.devLead, SEED_BOT_IDS.qaWatch],
    });
    backend.addSession({
      id: 's-unread-eng',
      title: '未读任务',
      bot_id: SEED_BOT_IDS.devLead,
      unread_count: 2,
    });

    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    await screen.findByText('工程研发');
    fireEvent.contextMenu(screen.getByText('工程研发'));

    expect(
      await screen.findByRole('menuitem', { name: '在此新建 Bot' }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole('menuitem', { name: '重命名' }),
    ).toBeInTheDocument();
    const markReadItem = screen.getByRole('menuitem', { name: '全部标记已读' });
    expect(markReadItem).toBeInTheDocument();
    expect(
      screen.getByRole('menuitem', { name: '解散文件夹' }),
    ).toBeInTheDocument();

    await user.click(markReadItem);
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'POST' &&
            req.path === '/v1/bot-folders/bfld_eng/mark-read',
        ),
      ).toBe(true);
    });

    fireEvent.contextMenu(screen.getByText('工程研发'));
    await user.click(await screen.findByRole('menuitem', { name: '重命名' }));
    const renameInput = await screen.findByTestId(
      'folder-rename-input-bfld_eng',
    );
    await user.clear(renameInput);
    await user.type(renameInput, '核心研发{Enter}');

    await waitFor(() => {
      expect(backend.botFolders.find((f) => f.id === 'bfld_eng')?.name).toBe(
        '核心研发',
      );
    });
  });

  it('moves a bot into and out of a folder via BotRow Move to folder submenu', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.seedBotFolder({
      id: 'bfld_eng',
      name: '工程研发',
      bot_ids: [SEED_BOT_IDS.devLead],
    });

    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    await screen.findByText('Researcher');
    fireEvent.contextMenu(screen.getByText('Researcher'));
    const moveTrigger = await screen.findByRole('menuitem', {
      name: '移至文件夹',
    });
    await user.hover(moveTrigger);

    const folderChoice = await screen.findByTestId(
      'bot-move-to-folder-bfld_eng',
    );
    fireEvent.click(folderChoice);

    await waitFor(() => {
      expect(
        backend.bots.find((b) => b.id === SEED_BOT_IDS.researcher)?.folder_id,
      ).toBe('bfld_eng');
    });

    fireEvent.contextMenu(screen.getByText('Researcher'));
    await user.hover(
      await screen.findByRole('menuitem', { name: '移至文件夹' }),
    );
    const removeChoice = await screen.findByTestId('bot-remove-from-folder');
    fireEvent.click(removeChoice);

    await waitFor(() => {
      expect(
        backend.bots.find((b) => b.id === SEED_BOT_IDS.researcher)?.folder_id,
      ).toBeNull();
    });
  });

  it('ungroups a folder immediately without deleting any member bots and leaves bots in ungrouped area', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.seedBotFolder({
      id: 'bfld_eng',
      name: '工程研发',
      bot_ids: [SEED_BOT_IDS.devLead, SEED_BOT_IDS.qaWatch],
    });

    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    await screen.findByText('工程研发');
    fireEvent.contextMenu(screen.getByText('工程研发'));
    await user.click(
      await screen.findByRole('menuitem', { name: '解散文件夹' }),
    );

    await waitFor(() => {
      expect(backend.botFolders).toHaveLength(0);
    });
    const devLead = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
    const qaWatch = backend.bots.find((b) => b.id === SEED_BOT_IDS.qaWatch);
    expect(devLead).toBeDefined();
    expect(devLead?.folder_id).toBeNull();
    expect(qaWatch).toBeDefined();
    expect(qaWatch?.folder_id).toBeNull();
    expect(screen.getByText('Dev Lead')).toBeInTheDocument();
    expect(screen.getByText('QA Watch')).toBeInTheDocument();
  });

  it('keeps sidebar 100% Bot-First with zero WorktreeRow entries and omits fake Finder/Terminal/Editor menu items on sessions', async () => {
    const backend = new FakeBackend();
    backend.addSession({
      id: 's-branch-chat',
      title: 'Branch-bound side chat',
      bot_id: SEED_BOT_IDS.devLead,
      branch: 'feat/connectors',
      worktree_id: 'wt-connectors',
      session_kind: 'project',
    });
    getWorkbenchActions().openSessionTab({
      botId: SEED_BOT_IDS.devLead,
      sessionId: 's-branch-chat',
      title: 'Branch-bound side chat',
    });
    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    const sessionNode = await screen.findByText('Branch-bound side chat');
    expect(document.querySelector('[data-slot="worktree-row"]')).toBeNull();
    expect(screen.queryByText('Connectors daemon')).toBeNull();

    fireEvent.contextMenu(sessionNode);
    expect(
      await screen.findByRole('menuitem', { name: '移交会话…' }),
    ).toBeInTheDocument();
    expect(screen.queryByRole('menuitem', { name: '在…中打开' })).toBeNull();
  });

  it('shows active incoming delegation with ArrowDownLeft + pure source bot chip, opens workspace tab on click, and removes closed inactive tabs immediately', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.addSession({
      id: 's-parent-researcher',
      title: 'Origin Research',
      bot_id: SEED_BOT_IDS.researcher,
      bot_name: '@Researcher',
      session_kind: 'project',
    });
    backend.addSession({
      id: 's-incoming-delegation',
      title: '复原 Needs you 单行',
      bot_id: SEED_BOT_IDS.devLead,
      parent_session_id: 's-parent-researcher',
      session_kind: 'delegation',
      unread_count: 1,
      active_run: {
        id: 'd'.repeat(32),
        status: 'running',
        started_at: '2026-11-23T09:59:00.000Z',
      },
    });
    backend.addSession({
      id: 's-open-workspace-chat',
      title: '工作区已开标签',
      bot_id: SEED_BOT_IDS.devLead,
      session_kind: 'project',
      unread_count: 0,
    });
    backend.addSession({
      id: 's-closed-history-chat',
      title: '已关闭历史会话',
      bot_id: SEED_BOT_IDS.devLead,
      session_kind: 'project',
      unread_count: 0,
    });

    getWorkbenchActions().openSessionTab({
      botId: SEED_BOT_IDS.devLead,
      sessionId: 's-open-workspace-chat',
      title: '工作区已开标签',
    });

    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    // Active incoming delegation renders under target Bot with ArrowDownLeft + compact `← Researcher` chip (zero `@`)
    const delRow = await waitFor(() => {
      const el = document.querySelector<HTMLElement>(
        '[data-session-id="s-incoming-delegation"]',
      );
      if (!el) throw new Error('incoming delegation row not rendered');
      return el;
    });
    expect(delRow.querySelector('[data-icon="delegation"]')).not.toBeNull();
    const chip = delRow.querySelector<HTMLElement>(
      '[data-slot="delegation-source-chip"]',
    );
    expect(chip).not.toBeNull();
    expect(chip?.textContent).toBe('← Researcher');
    expect(chip?.textContent).not.toContain('@');

    // Open workspace tab is shown; closed inactive history session retreats to right-panel Chats
    expect(screen.getByText('工作区已开标签')).toBeInTheDocument();
    expect(screen.queryByText('已关闭历史会话')).toBeNull();

    // Clicking the incoming delegation row opens it as a workspace session tab
    await user.click(within(delRow).getByRole('link'));
    expect(
      getWorkbenchState().spacesByKey[
        botSpaceKey(SEED_BOT_IDS.devLead)
      ]?.primary.tabs.some(
        (t) => t.kind === 'session' && t.sessionId === 's-incoming-delegation',
      ),
    ).toBe(true);

    // Closing the inactive workspace tab (`×`) immediately removes it from left sidebar
    getWorkbenchActions().closeSpaceTab(
      botSpaceKey(SEED_BOT_IDS.devLead),
      'primary',
      'session:s-open-workspace-chat',
    );
    await waitFor(() => {
      expect(screen.queryByText('工作区已开标签')).toBeNull();
    });
  });

  it('supports Bot action menu (Pause, Mark read, Hard Delete with reassignment & single-bot orphan delete) and Hide paused bots filter', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.addSession({
      id: 's-daily-unread',
      bot_id: SEED_BOT_IDS.dailyBrief,
      session_kind: 'project',
      title: 'Unread Digest',
      latest_seq: 3,
      last_read_seq: 0,
      unread_count: 3,
    });

    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    expect(await screen.findByText('QA Watch')).toBeInTheDocument();

    // Mark single Bot unread sessions as read from context menu
    fireEvent.contextMenu(screen.getByText('Daily Brief'));
    await user.click(await screen.findByRole('menuitem', { name: '标为已读' }));
    await waitFor(() => {
      expect(backend.session('s-daily-unread')?.unread_count).toBe(0);
    });

    fireEvent.contextMenu(screen.getByText('Dev Lead'));
    await user.click(await screen.findByRole('menuitem', { name: '暂停 Bot' }));
    await waitFor(() => {
      expect(
        backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead)?.paused,
      ).toBe(true);
    });

    await user.click(screen.getByTestId('sidebar-sort-menu'));
    await user.click(
      await screen.findByRole('menuitemcheckbox', { name: '隐藏已暂停 Bot' }),
    );
    await waitFor(() => {
      expect(screen.queryByText('Dev Lead')).toBeNull();
      expect(screen.queryByText('QA Watch')).toBeNull();
    });
    await user.keyboard('{Escape}');

    // Single-step hard delete (no half-baked archive option)
    fireEvent.contextMenu(screen.getByText('Daily Brief'));
    await user.click(
      await screen.findByRole('menuitem', { name: '删除 Bot…' }),
    );
    const dialog = await screen.findByRole('dialog');
    expect(
      within(dialog).queryByRole('button', { name: '确认停用归档' }),
    ).toBeNull();
    await user.click(
      within(dialog).getByRole('button', { name: '确认删除并移交' }),
    );
    await waitFor(() => {
      expect(backend.bots.some((b) => b.id === SEED_BOT_IDS.dailyBrief)).toBe(
        false,
      );
    });
  });

  it('allows deleting the last remaining Bot via allow_orphan_archive without deadlocking', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.bots = backend.bots.filter((b) => b.id === SEED_BOT_IDS.devLead);

    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    expect(await screen.findByText('Dev Lead')).toBeInTheDocument();
    fireEvent.contextMenu(screen.getByText('Dev Lead'));
    await user.click(
      await screen.findByRole('menuitem', { name: '删除 Bot…' }),
    );
    const dialog = await screen.findByRole('dialog');
    const confirmBtn = within(dialog).getByRole('button', {
      name: '确认彻底删除',
    });
    expect(confirmBtn).not.toBeDisabled();
    await user.click(confirmBtn);

    await waitFor(() => {
      expect(backend.bots).toHaveLength(0);
    });
  });

  it('opens right panel to Home tab (clearing stale item drill) when clicking a BotRow with Needs you pending items and never nests buttons', async () => {
    const user = userEvent.setup();
    const backend = seedBackend();
    // Ensure Dev Lead has a pending Needs you item while Daily Brief has 0
    backend.inbox = [
      {
        id: 'inb_needs_you_sidebar',
        kind: 'choice',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: null,
        run_id: null,
        title: '确认发布窗口',
        summary: '请选择发布时间',
        payload: { question: '确认发布窗口？', options: [] },
        resolution: null,
        created_at: '2026-12-20T09:00:00.000Z',
        resolved_at: null,
        expires_at: null,
        revision: 1,
      },
    ];
    for (const bot of backend.bots) {
      bot.runtime_summary = {
        ...bot.runtime_summary,
        pending_inbox_count: bot.id === SEED_BOT_IDS.devLead ? 1 : 0,
      };
    }

    // Start with right panel collapsed and pointing at settings + stale selected item
    getPrefsActions().setRightPanelOpen(false);
    const wb = getWorkbenchActions();
    wb.selectItem('witem_stale_99');
    wb.setInspectorTab('settings');

    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    const devLeadRow = await waitFor(() => {
      const el = document.querySelector<HTMLElement>(
        `[data-bot-id="${SEED_BOT_IDS.devLead}"]`,
      );
      if (!el) throw new Error('devLead row not found');
      return el;
    });
    // Strictly forbid nested <button> inside <button>
    expect(devLeadRow.querySelector('button button')).toBeNull();

    const needsPrompt = within(devLeadRow).getByTestId('bot-row-needs-you');
    expect(needsPrompt).toHaveTextContent('待处理');
    await user.click(needsPrompt);

    expect(getPrefsState().rightPanel.open).toBe(true);
    expect(getWorkbenchState().inspectorTab).toBe('home');
    expect(getWorkbenchState().selectedItemId).toBeNull();
    expect(getWorkbenchState().selectedInboxId).toBeNull();

    // Clicking a Bot without Needs you keeps right panel collapsed
    getPrefsActions().setRightPanelOpen(false);
    wb.setInspectorTab('memory');
    const dailyBriefRow = document.querySelector<HTMLElement>(
      `[data-bot-id="${SEED_BOT_IDS.dailyBrief}"]`,
    );
    if (!dailyBriefRow) throw new Error('dailyBrief row not found');
    expect(within(dailyBriefRow).queryByTestId('bot-row-needs-you')).toBeNull();
    await user.click(within(dailyBriefRow).getByText('Daily Brief'));
    expect(getPrefsState().rightPanel.open).toBe(false);
    expect(getWorkbenchState().inspectorTab).toBe('memory');
  });
});
