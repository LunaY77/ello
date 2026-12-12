import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { useWorkbenchWorktreesStore } from '../model/workbench-worktrees';

import { Sidebar } from './Sidebar';

import { getOverlaysActions } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('Sidebar workbench: BotFolder 4-item menu, inline rename, Move to folder, safe ungroup, zero WorktreeRow, and Bot actions', () => {
  beforeEach(() => {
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

    // Mark all read clears unread count inside folder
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

    // Inline rename via context menu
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

    // Now move Researcher back out to ungrouped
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
    // Both bots remain 100% intact with folder_id cleared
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
