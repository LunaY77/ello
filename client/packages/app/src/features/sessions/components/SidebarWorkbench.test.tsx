import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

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

describe('Sidebar workbench: TeamFolder mute, Bot menu, zero sidebar WorktreeRow, and D6 delete', () => {
  beforeEach(() => {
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

  it('mutes an entire TeamFolder in one click and updates member bots via API', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    getPrefsState().setTeamFolders([
      {
        id: 'folder-eng',
        name: 'Engineering',
        botIds: [SEED_BOT_IDS.devLead, SEED_BOT_IDS.qaWatch],
        collapsed: false,
      },
    ]);

    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    await screen.findByText('@dev-lead');
    fireEvent.contextMenu(screen.getByText('Engineering'));
    await user.click(
      await screen.findByRole('menuitem', { name: '一键静音整组' }),
    );

    await waitFor(() => {
      expect(getPrefsState().notifications.mutedFolderIds).toContain(
        'folder-eng',
      );
      const devLead = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
      const qaWatch = backend.bots.find((b) => b.id === SEED_BOT_IDS.qaWatch);
      expect(devLead?.muted).toBe(true);
      expect(qaWatch?.muted).toBe(true);
    });
  });

  it('rolls back only the failing TeamFolder incrementally without clobbering concurrent folder mute state', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    getPrefsState().setTeamFolders([
      {
        id: 'folder-a',
        name: 'Folder A',
        botIds: [SEED_BOT_IDS.devLead],
        collapsed: false,
      },
      {
        id: 'folder-b',
        name: 'Folder B',
        botIds: [SEED_BOT_IDS.dailyBrief],
        collapsed: false,
      },
    ]);

    // Fail muteBot for Folder A's member while Folder B succeeds
    backend.failNext(`/v1/bots/${SEED_BOT_IDS.devLead}/mute`, {
      status: 500,
      code: 'INTERNAL',
      message: 'mute failed',
    });

    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    await screen.findByText('@dev-lead');

    // Mute Folder B first -> succeeds
    fireEvent.contextMenu(screen.getByText('Folder B'));
    await user.click(
      await screen.findByRole('menuitem', { name: '一键静音整组' }),
    );
    await waitFor(() => {
      expect(getPrefsState().notifications.mutedFolderIds).toContain(
        'folder-b',
      );
    });

    // Mute Folder A -> fails and rolls back ONLY folder-a, preserving folder-b
    fireEvent.contextMenu(screen.getByText('Folder A'));
    await user.click(
      await screen.findByRole('menuitem', { name: '一键静音整组' }),
    );

    await waitFor(() => {
      const muted = getPrefsState().notifications.mutedFolderIds;
      expect(muted).not.toContain('folder-a');
      expect(muted).toContain('folder-b');
    });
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

    expect(await screen.findByText('@qa-watch')).toBeInTheDocument();

    // Pause @dev-lead (since @qa-watch starts paused in seed data)
    fireEvent.contextMenu(screen.getByText('@dev-lead'));
    await user.click(await screen.findByRole('menuitem', { name: '暂停 Bot' }));
    await waitFor(() => {
      expect(
        backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead)?.paused,
      ).toBe(true);
    });

    // Turn on Hide paused bots -> paused @dev-lead and @qa-watch disappear
    await user.click(screen.getByTestId('sidebar-sort-menu'));
    await user.click(
      await screen.findByRole('menuitemcheckbox', { name: '隐藏已暂停 Bot' }),
    );
    await waitFor(() => {
      expect(screen.queryByText('@dev-lead')).toBeNull();
      expect(screen.queryByText('@qa-watch')).toBeNull();
    });
    await user.keyboard('{Escape}');

    // Archive @daily-brief via two-step DeleteBotDialog
    fireEvent.contextMenu(screen.getByText('@daily-brief'));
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
