import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { WorkspacePanel } from './WorkspacePanel';

import { useWorkbenchWorktreesStore } from '@/features/sessions';
import { getPrefsState } from '@/store/prefs';
import { DEFAULT_RP_TABS, useUiStore } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS, SEED_WORKTREE_IDS } from '@/testing/fake-v2-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function resetStores() {
  useWorkbenchWorktreesStore.getState().reset();
  getPrefsState().setLocale('zh-CN');
  getPrefsState().setTheme('light');
  getPrefsState().setRightPanelOpen(true);
  getPrefsState().setRightPanelMaximized(false);
  useUiStore.setState({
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

  it('renders pinned Bot info tab without close button, closable dynamic tabs without nested buttons, and zero printed shortcuts', async () => {
    const backend = new FakeBackend();
    const { container } = renderWithProviders(
      <WorkspacePanel
        botId={SEED_BOT_IDS.devLead}
        sessionId={`home-${SEED_BOT_IDS.devLead}`}
        renderCodeTab={(file) => <div data-testid="code-slot">{file}</div>}
        renderDiffTab={() => <div data-testid="diff-slot">diff-view</div>}
      />,
      { shell: createTestShell(backend) },
    );

    await screen.findByDisplayValue('@dev-lead');

    const toolbar = screen.getByRole('toolbar', { name: '打开右侧栏' });
    expect(
      within(toolbar).getByRole('button', { name: 'Bot 信息' }),
    ).toBeInTheDocument();
    expect(
      within(toolbar).queryByRole('button', { name: /关闭标签页 Bot 信息/ }),
    ).not.toBeInTheDocument();

    // Dynamic tabs have separate close buttons; NEVER nested button inside button
    expect(
      within(toolbar).getByRole('button', { name: '关闭标签页 __init__.py' }),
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
        renderDiffTab={() => <div data-testid="diff-slot">diff-view</div>}
      />,
      { shell: createTestShell(backend) },
    );

    await screen.findByDisplayValue('@dev-lead');

    await user.click(screen.getByRole('button', { name: '__init__.py' }));
    expect(screen.getByTestId('code-slot')).toHaveTextContent(
      'python/ello/agents/__init__.py',
    );

    await user.click(
      screen.getByRole('button', { name: '关闭标签页 __init__.py' }),
    );
    expect(
      screen.queryByRole('button', { name: '__init__.py' }),
    ).not.toBeInTheDocument();
    expect(screen.getByTestId('diff-slot')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '最大化面板' }));
    expect(getPrefsState().rightPanel.maximized).toBe(true);

    await user.click(screen.getByRole('button', { name: '收起右侧栏' }));
    expect(getPrefsState().rightPanel.open).toBe(false);
  });

  it('opens NewTabLauncher via +, filters sections, opens URL in browser, and opens PR / SOUL.md tabs', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <WorkspacePanel
        botId={SEED_BOT_IDS.devLead}
        sessionId={`home-${SEED_BOT_IDS.devLead}`}
      />,
      { shell: createTestShell(backend) },
    );

    await screen.findByDisplayValue('@dev-lead');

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

    await screen.findByDisplayValue('@dev-lead');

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

    await screen.findByDisplayValue('@dev-lead');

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
    useUiStore.setState({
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

    expect(
      await screen.findByPlaceholderText(
        '输入命令，例如 pytest 或 git status…',
      ),
    ).toBeInTheDocument();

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
    expect(screen.getByTestId('browser-external-btn')).toBeEnabled();
  });

  it('updates Bot avatar icon/color via popover and renames handle inline', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <WorkspacePanel
        botId={SEED_BOT_IDS.devLead}
        sessionId={`home-${SEED_BOT_IDS.devLead}`}
      />,
      { shell: createTestShell(backend) },
    );

    const handleInput = await screen.findByDisplayValue('@dev-lead');

    await user.click(screen.getByRole('button', { name: '更换头像' }));
    await user.click(screen.getByRole('button', { name: 'shield' }));
    await user.click(screen.getByRole('button', { name: 'jade' }));

    await waitFor(() => {
      const updated = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
      expect(updated?.icon).toBe('shield');
      expect(updated?.color).toBe('jade');
    });

    await user.clear(handleInput);
    await user.type(handleInput, '@code-lead{Enter}');

    await waitFor(() => {
      const updated = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
      expect(updated?.handle).toBe('code-lead');
    });
  });
});
