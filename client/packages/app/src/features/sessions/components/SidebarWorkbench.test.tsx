import { screen, waitFor, within } from '@testing-library/react';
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

describe('Sidebar workbench: TeamFolder mute, Bot menu, WorktreeRow, and D6 delete', () => {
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
    await screen.findByText('Engineering');
    await user.click(
      screen.getByRole('button', { name: 'Bot 操作 Engineering' }),
    );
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

  it('renders bot-owned worktrees under their owner Bot and omits fake Finder/Terminal/Editor menu items', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    expect(await screen.findByText('Connectors daemon')).toBeInTheDocument();
    await user.click(
      screen.getByRole('button', { name: 'Bot 操作 Connectors daemon' }),
    );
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
    await user.click(
      screen.getByRole('button', { name: 'Bot 操作 @dev-lead' }),
    );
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
    await user.click(
      screen.getByRole('button', { name: 'Bot 操作 @daily-brief' }),
    );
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
