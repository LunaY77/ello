import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { WorkspacePanel } from './WorkspacePanel';

import { useWorkbenchWorktreesStore } from '@/features/sessions';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
import { getWorkbenchState, patchWorkbenchState } from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function resetStores() {
  useWorkbenchWorktreesStore.getState().reset();
  getPrefsActions().setLocale('zh-CN');
  getPrefsActions().setTheme('light');
  getPrefsActions().setRightPanelOpen(true);
  patchWorkbenchState({
    inspectorTab: 'home',
    botDrill: null,
    soulMode: 'read',
  });
}

describe('WorkspacePanel (Bot Spaces v2 Orca 3-tab inspector)', () => {
  beforeEach(() => {
    resetStores();
  });

  it('renders fixed 3 inspector tabs (Home / Memory / Settings) with zero dynamic tool tabs and collapses cleanly', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const { container } = renderWithProviders(
      <WorkspacePanel botId={SEED_BOT_IDS.devLead} />,
      { shell: createTestShell(backend) },
    );

    await screen.findByTestId('bot-home-header');
    expect(screen.getByText('Dev Lead')).toBeInTheDocument();

    const header = screen.getByTestId('inspector-tab-bar');
    expect(within(header).getByTestId('inspector-tab-home')).toHaveAttribute(
      'aria-selected',
      'true',
    );
    expect(
      within(header).getByTestId('inspector-tab-memory'),
    ).toBeInTheDocument();
    expect(
      within(header).getByTestId('inspector-tab-settings'),
    ).toBeInTheDocument();

    // No dynamic Browser/Terminal/Launcher tabs in the right inspector
    expect(within(header).queryByText('浏览器')).not.toBeInTheDocument();
    expect(container.querySelector('button button')).toBeNull();

    // Switch to Memory tab (SOUL.md + MEMORY.md segmented toggle)
    await user.click(screen.getByTestId('inspector-tab-memory'));
    expect(getWorkbenchState().inspectorTab).toBe('memory');
    expect(screen.getByTestId('bot-memory-inspector')).toBeInTheDocument();
    expect(screen.getByTestId('bot-memory-tab-soul')).toHaveAttribute(
      'aria-selected',
      'true',
    );

    await user.click(screen.getByTestId('bot-memory-tab-topics'));
    expect(screen.getByTestId('bot-memory-tab-topics')).toHaveAttribute(
      'aria-selected',
      'true',
    );

    // Switch to Settings tab
    await user.click(screen.getByTestId('inspector-tab-settings'));
    expect(getWorkbenchState().inspectorTab).toBe('settings');

    // Collapse right panel
    await user.click(screen.getByTestId('inspector-collapse-button'));
    expect(getPrefsState().rightPanel.open).toBe(false);
  });

  it('switches from Home gear button into Settings inspector tab', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<WorkspacePanel botId={SEED_BOT_IDS.devLead} />, {
      shell: createTestShell(backend),
    });

    await screen.findByTestId('bot-home-header');
    await user.click(screen.getByRole('button', { name: 'Bot Settings' }));
    expect(getWorkbenchState().inspectorTab).toBe('settings');
    expect(screen.getByTestId('inspector-tab-settings')).toHaveAttribute(
      'aria-selected',
      'true',
    );
  });

  it('shows clean empty hint when no botId is active', () => {
    const backend = new FakeBackend();
    renderWithProviders(<WorkspacePanel botId={null} />, {
      shell: createTestShell(backend),
    });
    expect(
      screen.getByText('选择一个 Bot 以查看主页与记忆'),
    ).toBeInTheDocument();
  });
});
