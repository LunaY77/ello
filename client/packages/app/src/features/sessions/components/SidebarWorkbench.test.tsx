import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { useBotGroupsStore } from '../model/bot-groups';
import { useWorkbenchWorktreesStore } from '../model/workbench-worktrees';

import { Sidebar } from './Sidebar';

import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('Sidebar workbench: Plan A group menu, Manage members modal, group mute isolation, zero WorktreeRow, and D6 delete', () => {
  beforeEach(() => {
    useBotGroupsStore.getState().reset();
    useWorkbenchWorktreesStore.getState().reset();
    const prefs = getPrefsState();
    prefs.setLocale('zh-CN');
    prefs.setTheme('light');
    prefs.setSidebarSort('recent');
    prefs.setPinnedBotIds([]);
    prefs.setTeamFolders([]);
    prefs.setMutedFolderIds([]);
    getUiState().openDialog(null);
  });

  it('exposes Orca 5-item group context menu and mutes only the group room without muting individual member bots', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    getPrefsState().setTeamFolders([
      {
        id: 'group-eng',
        name: 'Engineering',
        botIds: [SEED_BOT_IDS.devLead, SEED_BOT_IDS.qaWatch],
        collapsed: false,
      },
    ]);

    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    await screen.findByText('Dev Lead');
    fireEvent.contextMenu(screen.getByText('Engineering'));

    // Exact Orca 5 items
    expect(
      await screen.findByRole('menuitem', { name: '重命名' }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole('menuitem', { name: '管理成员…' }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole('menuitem', { name: '标为未读' }),
    ).toBeInTheDocument();
    const muteItem = screen.getByRole('menuitem', { name: '静音通知' });
    expect(muteItem).toBeInTheDocument();
    expect(
      screen.getByRole('menuitem', { name: '删除群聊…' }),
    ).toBeInTheDocument();

    // Muting group room must NOT mutate individual member bots
    await user.click(muteItem);
    await waitFor(() => {
      expect(getPrefsState().notifications.mutedFolderIds).toContain(
        'group-eng',
      );
    });
    const devLead = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
    const qaWatch = backend.bots.find((b) => b.id === SEED_BOT_IDS.qaWatch);
    expect(devLead?.muted).toBe(false);
    expect(qaWatch?.muted).toBe(false);
  });

  it('validates and saves member updates in centered Manage members modal, returning removed bots to standalone list', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    getPrefsState().setTeamFolders([
      {
        id: 'group-eng',
        name: 'Engineering',
        botIds: [SEED_BOT_IDS.devLead, SEED_BOT_IDS.qaWatch],
        collapsed: false,
      },
    ]);

    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    await screen.findByText('Engineering');
    fireEvent.contextMenu(screen.getByText('Engineering'));
    await user.click(
      await screen.findByRole('menuitem', { name: '管理成员…' }),
    );

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText('管理成员')).toBeInTheDocument();
    expect(within(dialog).getByText('已选 2 位')).toBeInTheDocument();

    const saveBtn = within(dialog).getByRole('button', { name: '保存' });
    expect(saveBtn).toBeDisabled();

    // Unchecking QA Watch drops count to 1 -> Save remains disabled with hint
    await user.click(
      within(dialog).getByRole('checkbox', { name: /QA Watch/ }),
    );
    expect(within(dialog).getByText('已选 1 位')).toBeInTheDocument();
    expect(within(dialog).getByText('至少选择 2 位 Bot')).toBeInTheDocument();
    expect(saveBtn).toBeDisabled();

    // Picking Researcher brings count back to 2 -> Save enabled
    await user.click(
      within(dialog).getByRole('checkbox', { name: /Researcher/ }),
    );
    expect(within(dialog).getByText('已选 2 位')).toBeInTheDocument();
    expect(saveBtn).toBeEnabled();

    await user.click(saveBtn);
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull();
    });

    const updated = getPrefsState().teamFolders.find(
      (f) => f.id === 'group-eng',
    );
    expect(updated?.botIds).toEqual([
      SEED_BOT_IDS.devLead,
      SEED_BOT_IDS.researcher,
    ]);
    // QA Watch was removed from its last group and automatically returns to standalone list
    expect(screen.getByText('QA Watch')).toBeInTheDocument();
  });

  it('deletes only the group room on confirmation and never deletes member bots', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    getPrefsState().setTeamFolders([
      {
        id: 'group-eng',
        name: 'Engineering',
        botIds: [SEED_BOT_IDS.devLead, SEED_BOT_IDS.qaWatch],
        collapsed: false,
      },
    ]);

    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    await screen.findByText('Engineering');
    fireEvent.contextMenu(screen.getByText('Engineering'));
    await user.click(
      await screen.findByRole('menuitem', { name: '删除群聊…' }),
    );

    const alertDialog = await screen.findByRole('alertdialog');
    const cancelBtn = within(alertDialog).getByRole('button', { name: '取消' });
    expect(document.activeElement).toBe(cancelBtn);

    await user.click(
      within(alertDialog).getByRole('button', { name: '删除群聊' }),
    );
    await waitFor(() => {
      expect(getPrefsState().teamFolders).toHaveLength(0);
    });
    // Both bots remain intact in backend and visible as standalone bots
    expect(backend.bots.some((b) => b.id === SEED_BOT_IDS.devLead)).toBe(true);
    expect(backend.bots.some((b) => b.id === SEED_BOT_IDS.qaWatch)).toBe(true);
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
    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    const sessionNode = await screen.findByText('Branch-bound side chat');
    expect(document.querySelector('[data-slot="worktree-row"]')).toBeNull();
    expect(screen.queryByText('Connectors daemon')).toBeNull();

    fireEvent.contextMenu(sessionNode);
    expect(
      await screen.findByRole('menuitem', { name: '移交给 Bot…' }),
    ).toBeInTheDocument();
    expect(screen.queryByRole('menuitem', { name: '在…中打开' })).toBeNull();
  });

  it('supports Bot action menu (Pause, Mute, Archive) and Hide paused bots filter', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    expect(await screen.findByText('QA Watch')).toBeInTheDocument();

    // Pause Dev Lead (since QA Watch starts paused in seed data)
    fireEvent.contextMenu(screen.getByText('Dev Lead'));
    await user.click(await screen.findByRole('menuitem', { name: '暂停 Bot' }));
    await waitFor(() => {
      expect(
        backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead)?.paused,
      ).toBe(true);
    });

    // Turn on Hide paused bots -> paused Dev Lead and QA Watch disappear
    await user.click(screen.getByTestId('sidebar-sort-menu'));
    await user.click(
      await screen.findByRole('menuitemcheckbox', { name: '隐藏已暂停 Bot' }),
    );
    await waitFor(() => {
      expect(screen.queryByText('Dev Lead')).toBeNull();
      expect(screen.queryByText('QA Watch')).toBeNull();
    });
    await user.keyboard('{Escape}');

    // Archive Daily Brief via two-step DeleteBotDialog
    fireEvent.contextMenu(screen.getByText('Daily Brief'));
    await user.click(
      await screen.findByRole('menuitem', { name: '删除 Bot…' }),
    );
    const dialog = await screen.findByRole('dialog');
    await user.click(within(dialog).getByRole('button', { name: '下一步' }));
    await user.click(
      within(dialog).getByRole('button', { name: '确认停用归档' }),
    );
    await waitFor(() => {
      expect(
        backend.bots.find((b) => b.id === SEED_BOT_IDS.dailyBrief)?.archived_at,
      ).not.toBeNull();
    });
  });
});
