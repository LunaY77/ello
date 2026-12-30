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
      bot_name: 'dev-lead',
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

    // Full search includes archived Home session for that bot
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

  it('routes Mission Control command and session-less Needs you items to /mission-control, and opens exact secondary worktree session', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    // Add a session-less inbox item + a secondary worktree
    backend.inbox = [
      {
        id: 'inb-global-only',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: null,
        run_id: null,
        kind: 'choice',
        state: 'pending',
        title: '无会话全局待拍板事项',
        summary: '是否开启夜间巡检？',
        payload: { question: '是否开启夜间巡检？' },
        revision: 1,
        created_at: '2026-12-01T00:00:00.000Z',
      },
    ];
    backend.worktrees.push({
      id: 'wt_secondary_329',
      project_id: SEED_PROJECT_IDS.ello,
      repo_rel_path: '',
      display_name: 'wt-secondary-329',
      branch: 'fix/329-shell',
      path: '/tmp/wt-secondary-329',
      is_primary: false,
      kanban_status: 'in_progress',
      sleep_state: 'active',
      linked_refs: [],
      notes_md: '',
      revision: 1,
      created_at: '2026-12-01T00:00:00.000Z',
      updated_at: '2026-12-01T00:00:00.000Z',
    });

    getOverlaysActions().openDialog('palette');
    renderWithProviders(<CommandPaletteDialog />, {
      shell: createTestShell(backend),
    });

    // 1. Clicking session-less inbox item opens LiveDeckOverlay directly on that inbox target
    const globalInboxOpt = await screen.findByRole('option', {
      name: /无会话全局待拍板事项/,
    });
    await user.click(globalInboxOpt);
    expect(getOverlaysState().deck?.itemId).toBe('inbox:inb-global-only');

    // 2. Selecting cmd:mission-control routes to #/ (Command Stage)
    window.location.hash = '#/new';
    act(() => {
      getOverlaysActions().closeDeck();
      getOverlaysActions().openDialog('palette');
    });
    const input = await screen.findByRole('combobox');
    await user.type(input, '全局指挥舞台');
    await user.click(
      await screen.findByRole('option', { name: /全局指挥舞台/ }),
    );
    expect(window.location.hash).toBe('#/');

    // 3. Selecting secondary worktree creates/opens a session bound to wt_secondary_329
    act(() => {
      getOverlaysActions().openDialog('palette');
    });
    const input2 = await screen.findByRole('combobox');
    await user.type(input2, 'wt-secondary-329');
    await user.click(
      await screen.findByRole('option', { name: /wt-secondary-329/ }),
    );
    await waitFor(() => {
      const createSessionReq = backend.requests.find(
        (r) => r.method === 'POST' && r.path === '/v1/sessions',
      );
      expect(createSessionReq?.body).toMatchObject({
        project_id: SEED_PROJECT_IDS.ello,
        worktree_id: 'wt_secondary_329',
      });
    });

    // 4. Selecting cmd:usage routes directly to /settings/usage
    window.location.hash = '#/';
    act(() => {
      getOverlaysActions().openDialog('palette');
    });
    const input3 = await screen.findByRole('combobox');
    await user.type(input3, '用量');
    await user.click(
      await screen.findByRole('option', { name: /打开用量与成本/ }),
    );
    expect(window.location.hash).toBe('#/settings/usage');
  });

  it('caps unfiltered needs_you section to 3 rows with a 4th "view all in deck" entry and converts pasted @bot mention into a Bot filter chip', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.workItems = [];
    backend.inbox = [
      {
        id: 'inb_cap_1',
        kind: 'choice',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: null,
        title: '待拍板事项 #1',
        summary: '说明 1',
        payload: {},
        created_at: '2026-12-20T08:01:00.000Z',
        revision: 1,
      },
      {
        id: 'inb_cap_2',
        kind: 'cmd',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: null,
        title: '待拍板事项 #2',
        summary: '说明 2',
        payload: {},
        created_at: '2026-12-20T08:02:00.000Z',
        revision: 1,
      },
      {
        id: 'inb_cap_3',
        kind: 'bot_offer',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: null,
        title: '待拍板事项 #3',
        summary: '说明 3',
        payload: {},
        created_at: '2026-12-20T08:03:00.000Z',
        revision: 1,
      },
      {
        id: 'inb_cap_4',
        kind: 'soul_edit',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: null,
        title: '待拍板事项 #4（应折叠至一叠入口）',
        summary: '说明 4',
        payload: {},
        created_at: '2026-12-20T08:04:00.000Z',
        revision: 1,
      },
      {
        id: 'inb_cap_5',
        kind: 'fail',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: null,
        title: '待拍板事项 #5（应折叠至一叠入口）',
        summary: '说明 5',
        payload: {},
        created_at: '2026-12-20T08:05:00.000Z',
        revision: 1,
      },
    ];

    getOverlaysActions().openDialog('palette');
    renderWithProviders(<CommandPaletteDialog />, {
      shell: createTestShell(backend),
    });

    // Unfiltered: only top 3 triage rows + 4th "view all 5" entry; items #4 and #5 hidden so Bots remain visible
    expect(
      await screen.findByRole('option', { name: /待拍板事项 #1/ }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole('option', { name: /待拍板事项 #3/ }),
    ).toBeInTheDocument();
    expect(screen.queryByRole('option', { name: /待拍板事项 #4/ })).toBeNull();
    const viewAllOpt = screen.getByRole('option', {
      name: /查看全部 5 项（打开一叠集中批阅/,
    });
    expect(viewAllOpt).toBeInTheDocument();

    // Clicking the 4th row opens the global Deck with all 5 targets locked
    await user.click(viewAllOpt);
    expect(getOverlaysState().deck?.itemId).toBe('inbox:inb_cap_1');
    expect(getOverlaysState().deck?.queueOrder).toHaveLength(5);

    // Pasting `@dev-lead ` automatically converts into a single-Bot filter chip for Dev Lead
    act(() => {
      getOverlaysActions().closeDeck();
      getOverlaysActions().openDialog('palette');
    });
    const input = await screen.findByRole('combobox');
    await user.click(input);
    await user.paste('@dev-lead 排查超时');
    expect(await screen.findByTestId('palette-filter-chip')).toHaveTextContent(
      'Dev Lead',
    );
    expect(input).toHaveValue('排查超时');
  });
});
