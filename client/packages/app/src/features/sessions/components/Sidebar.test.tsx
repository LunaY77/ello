import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { useWorkbenchWorktreesStore } from '../model/workbench-worktrees';

import { Sidebar } from './Sidebar';

import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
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
    context: { tokens: 52_800, prev_tokens: 47_500, window: 1_000_000 },
  });

  backend.addSession({
    id: 's-wt5',
    title: 'wt-5-connectors',
    bot_id: SEED_BOT_IDS.devLead,
    project_id: SEED_PROJECT_IDS.ello,
    session_kind: 'project',
    unread_count: 0,
    context: { tokens: 186_400, prev_tokens: 181_200, window: 1_000_000 },
  });

  backend.addSession({
    id: 's-arch',
    title: '已归档历史重构',
    bot_id: SEED_BOT_IDS.devLead,
    project_id: SEED_PROJECT_IDS.ello,
    session_kind: 'project',
    archived_at: '2026-11-22T10:00:00.000Z',
    context: { tokens: 20_000, prev_tokens: 20_000, window: 1_000_000 },
  });

  return backend;
}

describe('Sidebar', () => {
  beforeEach(() => {
    useWorkbenchWorktreesStore.getState().reset();
    getPrefsState().setLocale('zh-CN');
    getPrefsState().setTheme('light');
    getPrefsState().setRightPanelOpen(false);
    getUiState().openDialog(null);
    getUiState().setSplit(null);
    const ui = getUiState();
    if (ui.sidebarFilter.unreadOnly) ui.toggleUnreadFilter();
    if (ui.sidebarFilter.showArchived) ui.toggleArchivedFilter();
  });

  it('renders clean Ello brand, zero printed shortcuts, neutral Inbox card, Bots and Projects', async () => {
    const backend = seedBackend();
    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    const nav = await screen.findByRole('navigation', { name: 'Bots & 项目' });
    expect(within(nav).getByText('Ello')).toBeInTheDocument();
    expect(nav.textContent).not.toMatch(/Ello\s+v\d/i);
    expect(nav.querySelectorAll('kbd')).toHaveLength(0);

    // Search trigger opens command palette without shortcut printed on face
    const searchBtn = within(nav).getByRole('button', { name: '搜索' });
    expect(searchBtn.textContent).toBe('搜索');
    await userEvent.click(searchBtn);
    expect(getUiState().dialog).toBe('palette');

    // Neutral Inbox card shows count 3 and at most 2 pending previews
    const inboxCard = within(nav).getByRole('button', { name: /待办/ });
    expect(within(inboxCard).getByText('待办')).toBeInTheDocument();
    expect(within(inboxCard).getByText('3')).toBeInTheDocument();
    expect(
      within(inboxCard).getByText('推送分支并创建 PR'),
    ).toBeInTheDocument();
    expect(
      within(inboxCard).getByText('OneBot v11 默认连接模式？'),
    ).toBeInTheDocument();
    expect(
      within(inboxCard).queryByText('每日技术早报发送到 QQ 超时'),
    ).toBeNull();
  });

  it('synchronizes active highlight across Bots and Projects views', async () => {
    const backend = seedBackend();
    renderWithProviders(<Sidebar />, {
      route: '/s/s-wt5',
      shell: createTestShell(backend),
    });

    const links = await screen.findAllByRole('link', {
      name: /wt-5-connectors/,
    });
    expect(links).toHaveLength(2);
    for (const link of links) {
      expect(link).toHaveAttribute('aria-current', 'page');
    }
  });

  it('filters project conversations by unreadOnly and showArchived', async () => {
    const user = userEvent.setup();
    const backend = seedBackend();
    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    const projectsSec = await screen.findByRole('region', { name: '项目' });
    await within(projectsSec).findByText('wt-5-connectors');
    expect(within(projectsSec).queryByText('已归档历史重构')).toBeNull();

    await user.click(within(projectsSec).getByRole('button', { name: '筛选' }));
    await user.click(
      await screen.findByRole('menuitemcheckbox', { name: '只看未读' }),
    );
    await waitFor(() => {
      expect(within(projectsSec).queryByText('wt-5-connectors')).toBeNull();
    });
    expect(
      within(projectsSec).getByText('AgentCatalog 权限审查'),
    ).toBeInTheDocument();

    // Uncheck unreadOnly and enable showArchived
    await user.click(within(projectsSec).getByRole('button', { name: '筛选' }));
    await user.click(
      await screen.findByRole('menuitemcheckbox', { name: '只看未读' }),
    );
    await user.click(within(projectsSec).getByRole('button', { name: '筛选' }));
    await user.click(
      await screen.findByRole('menuitemcheckbox', { name: '显示已归档' }),
    );
    expect(
      await within(projectsSec).findByText('已归档历史重构'),
    ).toBeInTheDocument();
  });

  it('supports 9-item SessionRow menu: pin, split right (auto-collapsing right panel), archive, delete', async () => {
    const user = userEvent.setup();
    const backend = seedBackend();
    getPrefsState().setRightPanelOpen(true);
    Object.defineProperty(window, 'innerWidth', {
      configurable: true,
      value: 1400,
    });

    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    const projectsSec = await screen.findByRole('region', { name: '项目' });
    await within(projectsSec).findByText('wt-5-connectors');

    const moreButtons = within(projectsSec).getAllByRole('button', {
      name: '更多操作',
    });
    const secondMore = moreButtons[1];
    if (!secondMore) throw new Error('missing more button');

    // Pin
    await user.click(secondMore);
    await user.click(await screen.findByRole('menuitem', { name: '置顶' }));
    await waitFor(() => {
      expect(backend.session('s-wt5')?.pinned).toBe(true);
    });

    // Split right auto-collapses right panel on < 1600px
    const updatedMore = within(projectsSec).getAllByRole('button', {
      name: '更多操作',
    })[0];
    if (!updatedMore) throw new Error('missing updated more button');
    await user.click(updatedMore);
    const splitTrigger = await screen.findByRole('menuitem', {
      name: '拆分视图',
    });
    act(() => {
      splitTrigger.focus();
    });
    await user.keyboard('{ArrowRight}');
    const splitRightItem = await screen.findByRole('menuitem', {
      name: '向右拆分',
    });
    act(() => {
      splitRightItem.focus();
    });
    await user.keyboard('{Enter}');
    expect(getUiState().split).toEqual({
      sessionId: 's-wt5',
      direction: 'right',
    });
    expect(getPrefsState().rightPanel.open).toBe(false);

    // Archive hides session from project list
    await user.click(updatedMore);
    await user.click(await screen.findByRole('menuitem', { name: '归档' }));
    await waitFor(() => {
      expect(backend.session('s-wt5')?.archived_at).not.toBeNull();
    });
    await waitFor(() => {
      expect(within(projectsSec).queryByText('wt-5-connectors')).toBeNull();
    });

    // Delete remaining session
    const remainingMore = within(projectsSec).getAllByRole('button', {
      name: '更多操作',
    })[0];
    if (!remainingMore) throw new Error('missing remaining more button');
    await user.click(remainingMore);
    await user.click(await screen.findByRole('menuitem', { name: '删除' }));
    await waitFor(() => {
      expect(
        within(projectsSec).queryByText('AgentCatalog 权限审查'),
      ).toBeNull();
    });
  });

  it('creates new workbench session from Bot + and opens Bot info panel from gear button', async () => {
    const user = userEvent.setup();
    const backend = seedBackend();
    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    const botsSec = await screen.findByRole('region', { name: 'Bots' });
    const newChatBtn = await within(botsSec).findByRole('button', {
      name: '新建对话 @dev-lead',
    });
    await user.click(newChatBtn);

    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) => req.method === 'POST' && req.path === '/v1/sessions',
        ),
      ).toBe(true);
    });

    const gearBtn = within(botsSec).getByRole('button', {
      name: 'Bot 信息 @dev-lead',
    });
    await user.click(gearBtn);
    expect(getPrefsState().rightPanel.open).toBe(true);
    expect(getUiState().activeTab).toBe('info');
  });

  it('toggles language and theme from the bottom dock without a terminal button', async () => {
    const user = userEvent.setup();
    const backend = seedBackend();
    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    const nav = await screen.findByRole('navigation', { name: 'Bots & 项目' });
    await screen.findByText('待办');

    // Bottom dock retains Workflows, Connectors, Usage, Settings, and omits Terminal
    expect(
      within(nav).getByRole('button', { name: '工作流' }),
    ).toBeInTheDocument();
    expect(
      within(nav).getByRole('button', { name: '连接器' }),
    ).toBeInTheDocument();
    expect(
      within(nav).getByRole('button', { name: '用量' }),
    ).toBeInTheDocument();
    expect(
      within(nav).getByRole('button', { name: '设置' }),
    ).toBeInTheDocument();
    expect(within(nav).queryByRole('button', { name: '终端' })).toBeNull();

    await user.click(screen.getByRole('button', { name: 'EN' }));
    expect(await screen.findByText('Inbox')).toBeInTheDocument();
    expect(getPrefsState().locale).toBe('en');
    expect(within(nav).queryByRole('button', { name: 'Terminal' })).toBeNull();

    await user.click(screen.getByRole('button', { name: 'Switch to dark' }));
    expect(getPrefsState().theme).toBe('dark');
  });

  it('picks up a session created elsewhere through Global Delta SSE', async () => {
    const backend = seedBackend();
    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });
    await screen.findAllByText('wt-5-connectors');
    await waitFor(() => {
      expect(backend.globalSubscribers).toBeGreaterThanOrEqual(1);
    });
    backend.addSession({
      title: '飞书上新开的',
      bot_id: SEED_BOT_IDS.devLead,
      project_id: SEED_PROJECT_IDS.ello,
      session_kind: 'project',
    });
    expect(
      (await screen.findAllByText('飞书上新开的')).length,
    ).toBeGreaterThanOrEqual(1);
  });
});
