import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { WorkspacePanel } from './WorkspacePanel';

import { useAnnounceStore } from '@/components/announcer/announce-store';
import { useWorkbenchWorktreesStore } from '@/features/sessions';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
import {
  DEFAULT_RP_TABS,
  getWorkbenchState,
  patchWorkbenchState,
} from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS, SEED_WORKTREE_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function resetStores() {
  useWorkbenchWorktreesStore.getState().reset();
  getPrefsActions().setLocale('zh-CN');
  getPrefsActions().setTheme('light');
  getPrefsActions().setRightPanelOpen(true);
  getPrefsActions().setRightPanelMaximized(false);
  patchWorkbenchState({
    rpMax: false,
    rpTabs: [...DEFAULT_RP_TABS],
    activeTab: 'info',
    botDrill: null,
    soulMode: 'read',
    launcherQuery: '',
    codeTreeOpen: false,
  });
}

describe('WorkspacePanel', () => {
  beforeEach(() => {
    resetStores();
  });

  it('renders pinned Home tab without close button, closable dynamic tabs without nested buttons, and zero printed shortcuts', async () => {
    const backend = new FakeBackend();
    const { container } = renderWithProviders(
      <WorkspacePanel
        botId={SEED_BOT_IDS.devLead}
        sessionId={`home-${SEED_BOT_IDS.devLead}`}
        renderCodeTab={(file) => <div data-testid="code-slot">{file}</div>}
      />,
      { shell: createTestShell(backend) },
    );

    await screen.findByTestId('bot-home-header');
    expect(screen.getByText('dev-lead')).toBeInTheDocument();

    const toolbar = screen.getByRole('toolbar', { name: '打开右侧栏' });
    expect(
      within(toolbar).getByRole('button', { name: /Home/ }),
    ).toBeInTheDocument();
    expect(
      within(toolbar).queryByRole('button', { name: /关闭标签页 Home/ }),
    ).not.toBeInTheDocument();

    // Dynamic tabs have separate close buttons; NEVER nested button inside button
    expect(
      within(toolbar).getByRole('button', { name: '关闭标签页 浏览器' }),
    ).toBeInTheDocument();
    expect(container.querySelector('button button')).toBeNull();

    // Zero <kbd> or shortcut text printed on visible button faces
    expect(container.querySelector('kbd')).toBeNull();
    const maxBtn = within(toolbar).getByRole('button', { name: '最大化面板' });
    const closeBtn = within(toolbar).getByRole('button', {
      name: '收起右侧栏',
    });
    const addBtn = within(toolbar).getByRole('button', { name: '新标签页' });
    expect(maxBtn.textContent).toBe('');
    expect(closeBtn.textContent).toBe('');
    expect(addBtn.textContent).toBe('');
  });

  it('switches tabs, closes dynamic tabs, and toggles maximize/collapse prefs', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <WorkspacePanel
        botId={SEED_BOT_IDS.devLead}
        sessionId={`home-${SEED_BOT_IDS.devLead}`}
        renderCodeTab={(file) => <div data-testid="code-slot">{file}</div>}
      />,
      { shell: createTestShell(backend) },
    );

    await screen.findByTestId('bot-home-header');

    await user.click(screen.getByRole('button', { name: '浏览器' }));
    expect(screen.getByTestId('browser-tab')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '关闭标签页 浏览器' }));
    expect(
      screen.queryByRole('button', { name: '浏览器' }),
    ).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '最大化面板' }));
    expect(getWorkbenchState().rpMax).toBe(true);

    await user.click(screen.getByRole('button', { name: '收起右侧栏' }));
    expect(getPrefsState().rightPanel.open).toBe(false);
  });

  it('opens NewTabLauncher via +, filters sections, opens URL in browser, and opens PR / SOUL.md tabs', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const boundSession = backend.addSession({
      id: 's-bound-launcher',
      title: 'Bound session',
      worktree_id: SEED_WORKTREE_IDS.elloMain,
    });
    renderWithProviders(
      <WorkspacePanel
        botId={SEED_BOT_IDS.devLead}
        sessionId={boundSession.id}
      />,
      { shell: createTestShell(backend) },
    );

    await screen.findByTestId('bot-home-header');

    await user.click(screen.getByRole('button', { name: '新标签页' }));
    const searchInput =
      screen.getByPlaceholderText('搜索文件、工具或输入网址…');

    // URL detection + Enter opens browser tab navigated to that URL
    await user.type(searchInput, 'localhost:3000{Enter}');
    expect(
      screen.getByDisplayValue('http://localhost:3000'),
    ).toBeInTheDocument();

    // Open launcher again and open PR #128
    await user.click(screen.getByRole('button', { name: '新标签页' }));
    await user.click(await screen.findByRole('button', { name: /#128/ }));
    expect(await screen.findByText('全部检查已通过')).toBeInTheDocument();

    // Open launcher and open SOUL.md standalone tab
    await user.click(screen.getByRole('button', { name: '新标签页' }));
    await user.click(screen.getByRole('button', { name: /SOUL\.md/ }));
    expect(await screen.findByText(/开发负责人/)).toBeInTheDocument();
  });

  it('inspects Bot info, opens 4-harness Agent picker, switches harness/model/effort/fast, and deletes memory', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <WorkspacePanel
        botId={SEED_BOT_IDS.devLead}
        sessionId={`home-${SEED_BOT_IDS.devLead}`}
      />,
      { shell: createTestShell(backend) },
    );

    await screen.findByTestId('bot-home-header');
    await user.click(screen.getByRole('button', { name: 'Bot Settings' }));
    await screen.findByTestId('bot-settings-view');

    // Row 1 is literally titled Agent with Harness name
    const agentRow = screen.getByRole('button', {
      name: /Agent\s*Claude Code/,
    });
    await user.click(agentRow);

    // Open unified 4-harness popover
    await user.click(screen.getByRole('button', { name: /Claude Opus 5\.5/ }));

    expect(
      screen.getByRole('tab', { name: 'Claude Code' }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole('tab', { name: 'Antigravity' }),
    ).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Codex' })).toBeInTheDocument();
    expect(
      screen.getByRole('tab', { name: 'Ello Native' }),
    ).toBeInTheDocument();

    await user.click(screen.getByRole('tab', { name: 'Codex' }));
    await user.click(screen.getByRole('option', { name: /GPT-5\.5 Codex/ }));
    await user.click(screen.getByRole('button', { name: 'High' }));
    await user.click(screen.getByRole('button', { name: 'Fast' }));

    await waitFor(() => {
      const updated = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
      expect(updated?.default_harness_id).toBe('codex');
      expect(updated?.default_effort).toBe('high');
      expect(updated?.default_fast).toBe(true);
    });

    // Navigate back to Bot info root and drill into Memory
    await user.click(screen.getByRole('button', { name: '返回' }));
    await user.click(screen.getByRole('button', { name: /记忆/ }));

    const initialMemCount = (backend.memoryTopics[SEED_BOT_IDS.devLead] ?? [])
      .length;
    const forgetButtons = await screen.findAllByRole('button', {
      name: '删除',
    });
    expect(forgetButtons.length).toBe(initialMemCount);
    const firstForget = forgetButtons[0];
    if (!firstForget) throw new Error('expected forget button');
    await user.click(firstForget);

    await waitFor(() => {
      expect((backend.memoryTopics[SEED_BOT_IDS.devLead] ?? []).length).toBe(
        initialMemCount - 1,
      );
    });
  });

  it('supports D6 two-step delete Bot modal with Archive vs Hard Delete & Reassign', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <WorkspacePanel
        botId={SEED_BOT_IDS.devLead}
        sessionId={`home-${SEED_BOT_IDS.devLead}`}
      />,
      { shell: createTestShell(backend) },
    );

    await screen.findByTestId('bot-home-header');
    await user.click(screen.getByRole('button', { name: 'Bot Settings' }));
    await screen.findByTestId('bot-settings-view');

    await user.click(screen.getByRole('button', { name: '删除 Bot…' }));
    expect(screen.getByText('停用归档（推荐）')).toBeInTheDocument();
    expect(screen.getByText('彻底删除并移交资产')).toBeInTheDocument();

    // Switch to Hard Delete, select reassign_to_bot_id, advance to Step 2 and confirm
    await user.click(screen.getByRole('radio', { name: /彻底删除并移交资产/ }));
    const reassignSelect = screen.getByLabelText('资产移交目标 Bot');
    await user.selectOptions(reassignSelect, SEED_BOT_IDS.researcher);
    await user.click(screen.getByRole('button', { name: '下一步' }));

    await user.click(
      screen.getByRole('button', { name: '确认彻底删除并移交' }),
    );

    await waitFor(() => {
      expect(backend.bots.some((b) => b.id === SEED_BOT_IDS.devLead)).toBe(
        false,
      );
    });
    expect(
      backend.worktrees.some(
        (wt) =>
          wt.id === SEED_WORKTREE_IDS.elloConnectors &&
          wt.owner_bot_id === SEED_BOT_IDS.researcher,
      ),
    ).toBe(true);
  });

  it('renders PTY TerminalTab and sends browser annotations in BrowserTab', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 's-demo',
      title: 'Demo',
      worktree_id: SEED_WORKTREE_IDS.elloMain,
    });
    patchWorkbenchState({
      rpTabs: [
        { id: 'terminal', kind: 'terminal' },
        { id: 'browser', kind: 'browser' },
      ],
      activeTab: 'terminal',
    });

    renderWithProviders(
      <WorkspacePanel botId={null} sessionId={session.id} />,
      { shell: createTestShell(backend) },
    );

    expect(await screen.findByTestId('terminal-surface')).toBeInTheDocument();
    expect(screen.getByTestId('terminal-microbar')).toBeInTheDocument();

    // Switch to BrowserTab (Antigravity single-row embedded browser workbench)
    await user.click(screen.getByRole('button', { name: '浏览器' }));
    expect(screen.getByTestId('browser-tab')).toBeInTheDocument();
    expect(screen.getByTestId('browser-toolbar')).toBeInTheDocument();

    const urlInput = screen.getByLabelText('页面地址');
    await user.clear(urlInput);
    await user.type(urlInput, 'localhost:3000{Enter}');
    expect(urlInput).toHaveValue('http://localhost:3000');

    expect(screen.getByTestId('browser-inspect-btn')).toBeEnabled();
    expect(screen.getByTestId('browser-screenshot-btn')).toBeEnabled();
    expect(screen.getByTestId('browser-more-btn')).toBeEnabled();
  });

  it('updates Bot avatar preset via popover and renames handle inline', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <WorkspacePanel
        botId={SEED_BOT_IDS.devLead}
        sessionId={`home-${SEED_BOT_IDS.devLead}`}
      />,
      { shell: createTestShell(backend) },
    );

    await screen.findByTestId('bot-home-header');
    await user.click(screen.getByRole('button', { name: 'Bot Settings' }));
    const handleInput = await screen.findByDisplayValue('dev-lead');

    await user.click(screen.getByRole('button', { name: '更换头像' }));
    await user.click(screen.getByRole('button', { name: '设计师' }));

    await waitFor(() => {
      const updated = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
      expect(updated?.avatar_ref).toBe('preset:fox');
    });

    await user.clear(handleInput);
    await user.type(handleInput, 'code-lead{Enter}');

    await waitFor(() => {
      const updated = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
      expect(updated?.handle).toBe('code-lead');
    });
  });

  it('closes dynamic tab on middle-click (auxclick button=1) and supports Space/Arrows/Enter/Esc keyboard reorder with announce()', () => {
    const backend = new FakeBackend();
    patchWorkbenchState({
      rpTabs: [
        { id: 'code', kind: 'code' },
        { id: 'terminal', kind: 'terminal' },
        { id: 'browser', kind: 'browser' },
      ],
      activeTab: 'code',
    });

    renderWithProviders(
      <WorkspacePanel
        botId={SEED_BOT_IDS.devLead}
        sessionId={`home-${SEED_BOT_IDS.devLead}`}
      />,
      { shell: createTestShell(backend) },
    );

    const codeBtn = screen.getByRole('button', { name: '文件' });
    codeBtn.focus();

    // Space grabs tab and announces
    fireEvent.keyDown(codeBtn, { key: ' ' });
    expect(codeBtn).toHaveAttribute('aria-pressed', 'true');
    expect(useAnnounceStore.getState().message).toContain('已抓取标签页');

    // ArrowRight moves code from index 0 -> 1
    fireEvent.keyDown(codeBtn, { key: 'ArrowRight' });
    expect(getWorkbenchState().rpTabs.map((tab) => tab.id)).toEqual([
      'terminal',
      'code',
      'browser',
    ]);
    expect(useAnnounceStore.getState().message).toContain('第 2 / 3 位');

    // Enter confirms drop
    fireEvent.keyDown(codeBtn, { key: 'Enter' });
    expect(codeBtn).not.toHaveAttribute('aria-pressed', 'true');
    expect(useAnnounceStore.getState().message).toContain('已放下标签页');

    // Grab again, move right, then Escape cancels and restores order
    fireEvent.keyDown(codeBtn, { key: ' ' });
    fireEvent.keyDown(codeBtn, { key: 'ArrowRight' });
    expect(getWorkbenchState().rpTabs.map((tab) => tab.id)).toEqual([
      'terminal',
      'browser',
      'code',
    ]);
    fireEvent.keyDown(codeBtn, { key: 'Escape' });
    expect(getWorkbenchState().rpTabs.map((tab) => tab.id)).toEqual([
      'terminal',
      'code',
      'browser',
    ]);
    expect(useAnnounceStore.getState().message).toContain('已取消移动标签页');

    // Middle-click closes dynamic tab
    const terminalWrap = screen
      .getByRole('button', { name: '终端' })
      .closest('[data-tab-id="terminal"]');
    if (!terminalWrap) throw new Error('missing terminal tab wrapper');
    fireEvent(
      terminalWrap,
      new MouseEvent('auxclick', { bubbles: true, button: 1 }),
    );
    expect(getWorkbenchState().rpTabs.map((tab) => tab.id)).toEqual([
      'code',
      'browser',
    ]);
  });

  it('does not leak bootstrapWorktrees[0] into NewTabLauncher when session has no bound worktree', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const unboundSession = backend.addSession({
      id: 's-unbound-panel',
      title: 'Unbound session',
      worktree_id: null,
    });

    renderWithProviders(
      <WorkspacePanel
        botId={SEED_BOT_IDS.devLead}
        sessionId={unboundSession.id}
      />,
      { shell: createTestShell(backend) },
    );

    await screen.findByTestId('bot-home-header');
    await user.click(screen.getByRole('button', { name: '新标签页' }));

    // PR #128 belongs to elloMain worktree and must NOT leak when worktree_id is null
    expect(screen.queryByRole('button', { name: /#128/ })).toBeNull();
  });

  it('keeps overflow trigger outside overflow-hidden and allows sole active tab to shrink at narrow 320px width', () => {
    const callbacks: ResizeObserverCallback[] = [];
    const OriginalRO = globalThis.ResizeObserver;
    class MockResizeObserver implements ResizeObserver {
      constructor(cb: ResizeObserverCallback) {
        callbacks.push(cb);
      }
      observe() {}
      unobserve() {}
      disconnect() {}
    }
    globalThis.ResizeObserver = MockResizeObserver;

    try {
      const backend = new FakeBackend();
      patchWorkbenchState({
        rpTabs: [
          { id: 'code', kind: 'code' },
          { id: 'terminal', kind: 'terminal' },
          {
            id: 'file:WorkspaceTabBar.tsx',
            kind: 'code',
            file: 'src/features/workspace-panel/components/WorkspaceTabBar.tsx',
          },
        ],
        activeTab: 'file:WorkspaceTabBar.tsx',
      });

      renderWithProviders(
        <WorkspacePanel
          botId={SEED_BOT_IDS.devLead}
          sessionId={`home-${SEED_BOT_IDS.devLead}`}
        />,
        { shell: createTestShell(backend) },
      );

      const track = screen.getByTestId('workspace-tab-track');
      const mockEntry: ResizeObserverEntry = {
        target: track,
        borderBoxSize: [],
        contentBoxSize: [],
        devicePixelContentBoxSize: [],
        contentRect: {
          x: 0,
          y: 0,
          width: 130,
          height: 36,
          top: 0,
          left: 0,
          right: 130,
          bottom: 36,
          toJSON: () => ({}),
        },
      };
      const mockObserver = new MockResizeObserver(() => {});
      act(() => {
        for (const cb of callbacks) {
          cb([mockEntry], mockObserver);
        }
      });

      const visibleList = screen.getByTestId('workspace-tab-visible-list');
      const overflowTrigger = screen.getByTestId(
        'workspace-tab-overflow-trigger',
      );
      // Overflow trigger is a sibling outside overflow-hidden visible list
      expect(visibleList.contains(overflowTrigger)).toBe(false);
      expect(track.contains(overflowTrigger)).toBe(true);
      expect(overflowTrigger.textContent).toContain('+2');

      // Sole active tab unlocks min-w-0 shrink max-w-full and uses transition-[background-color]
      const activeWrap = visibleList.querySelector(
        '[data-tab-id="file:WorkspaceTabBar.tsx"]',
      );
      if (!activeWrap) throw new Error('missing active tab wrapper');
      expect(activeWrap.className).toContain('min-w-0');
      expect(activeWrap.className).toContain('shrink');
      expect(activeWrap.className).toContain('max-w-full');
      expect(activeWrap.className).toContain('transition-[background-color]');
      expect(activeWrap.className).not.toContain('transition-colors');
    } finally {
      globalThis.ResizeObserver = OriginalRO;
    }
  });

  it('opens bot memory drill view when clicking Memory row in NewTabLauncher and never opens file:README.md', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();

    renderWithProviders(
      <WorkspacePanel
        botId={SEED_BOT_IDS.devLead}
        sessionId={`home-${SEED_BOT_IDS.devLead}`}
      />,
      { shell: createTestShell(backend) },
    );

    await screen.findByTestId('bot-home-header');
    await user.click(screen.getByRole('button', { name: '新标签页' }));

    const memoryBtn = await screen.findByTestId(
      `launcher-row-bot-memory:${SEED_BOT_IDS.devLead}`,
    );
    await user.click(memoryBtn);

    await waitFor(() => {
      expect(getWorkbenchState().botDrill).toBe('memory');
      expect(getWorkbenchState().activeTab).toBe('info');
      expect(
        getWorkbenchState().rpTabs.some((tab) => tab.id === 'file:README.md'),
      ).toBe(false);
    });
  });
});
