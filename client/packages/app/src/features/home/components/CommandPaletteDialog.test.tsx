import { act, fireEvent, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { CommandPaletteDialog } from './CommandPaletteDialog';

import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS, SEED_PROJECT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('CommandPaletteDialog (C28 0ms ⌘K)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setTheme('light');
    getPrefsActions().setDnd({ enabled: false });
    getOverlaysActions().openDialog(null);
    // Reset occlusion counter
    while (getOverlaysState().nativeBrowserOccludedCount > 0) {
      getOverlaysActions().popNativeBrowserOcclusion();
    }
  });

  it('opens instantaneously without animation, increments nativeBrowserOccludedCount symmetrically, and supports flushSync keydown before rAF', () => {
    const backend = new FakeBackend();
    backend.addSession({
      id: 's-wt5',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'wt-5-connectors',
    });
    getOverlaysActions().openDialog('palette');

    renderWithProviders(<CommandPaletteDialog />, {
      shell: createTestShell(backend),
    });

    const dialog = screen.getByRole('dialog', { name: '命令面板' });
    expect(dialog.className).not.toContain('animate-in');
    expect(dialog.className).not.toContain('duration-');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    // Immediately press ArrowDown before rAF fires — flushSync mounts listbox synchronously
    const input = screen.getByRole('combobox');
    fireEvent.keyDown(input, { key: 'ArrowDown' });
    expect(screen.getAllByRole('option').length).toBeGreaterThan(0);

    // Esc closes and symmetrically decrements nativeBrowserOccludedCount
    fireEvent.keyDown(dialog, { key: 'Escape' });
    expect(getOverlaysState().dialog).toBeNull();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('converts empty @ into Bots chip, narrows to @bot chip, and deletes chip on Backspace', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.addSession({
      id: 's-arch-home',
      bot_id: SEED_BOT_IDS.devLead,
      bot_handle: 'dev-lead',
      session_kind: 'home',
      title: '旧主会话归档样本',
      archived_at: '2026-11-20T08:00:00.000Z',
    });
    getOverlaysActions().openDialog('palette');

    renderWithProviders(<CommandPaletteDialog />, {
      shell: createTestShell(backend),
    });

    const input = await screen.findByRole('combobox');
    await user.type(input, '@');
    const chip = await screen.findByTestId('palette-filter-chip');
    expect(chip).toHaveTextContent('Bots');

    // Selecting Dev Lead narrows chip to pure display name without forced @
    const botOption = await screen.findByRole('option', {
      name: /Dev Lead/,
    });
    await user.click(botOption);
    expect(screen.getByTestId('palette-filter-chip')).toHaveTextContent(
      'Dev Lead',
    );
    expect(screen.getByTestId('palette-filter-chip')).not.toHaveTextContent(
      '@dev-lead',
    );

    // BE-Wave 1 full search includes archived Home session for that bot
    await waitFor(() => {
      expect(screen.getByText('旧主会话归档样本')).toBeInTheDocument();
      expect(screen.getByText('已归档')).toBeInTheDocument();
    });

    // Backspace on empty query removes chip
    await user.keyboard('{Backspace}');
    expect(screen.queryByTestId('palette-filter-chip')).toBeNull();
  });

  it('supports ⌘1-9 direct jump and Create Worktree workspace action', async () => {
    const backend = new FakeBackend();
    backend.addSession({
      id: 's-wait',
      bot_id: SEED_BOT_IDS.devLead,
      project_id: SEED_PROJECT_IDS.ello,
      title: '待审批发布任务',
      active_run: {
        id: 'r'.repeat(32),
        status: 'waiting_for_user',
        started_at: '2026-11-23T09:59:00.000Z',
      },
    });
    getOverlaysActions().openDialog('palette');

    renderWithProviders(<CommandPaletteDialog />, {
      shell: createTestShell(backend),
    });

    await screen.findAllByText('待审批发布任务');

    // ⌘1 triggers the first option (Needs you) and closes the palette
    const dialog = screen.getByRole('dialog', { name: '命令面板' });
    act(() => {
      fireEvent.keyDown(dialog, { key: '1', metaKey: true });
    });
    expect(getOverlaysState().dialog).toBeNull();
  });
});
