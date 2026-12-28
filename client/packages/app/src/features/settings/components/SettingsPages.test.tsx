import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { resolveCanonicalSettingsTab } from '../model/settings-tabs';

import { ConnectionSection } from './ConnectionSection';
import { EnginesSection } from './EnginesSection';
import { GeneralSection } from './GeneralSection';
import { SettingsPage } from './SettingsPage';
import { ShortcutsDialog } from './ShortcutsDialog';
import { WorkspacesSection } from './WorkspacesSection';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { ApiClient } from '@/lib/api';
import type { DesktopUpdateStatus, ElloDesktopBridge } from '@/lib/desktop';
import { SHORTCUTS, shortcutText } from '@/lib/keymap';
import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_PROJECT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function render(ui: React.ReactElement, backend = new FakeBackend()) {
  return renderWithProviders(ui, {
    gate: true,
    shell: createTestShell(backend),
  });
}

describe('SettingsPage 8-section directory & route aliases', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setTheme('dark');
    getPrefsActions().setSendKeyMode('enter');
    getPrefsActions().setNotification('enabled', true);
    getOverlaysActions().openDialog(null);
    getOverlaysActions().setSettingsTab('general');
    getOverlaysActions().setPreviousWorkspaceRoute('/b/dev-lead');
  });

  it('resolves all 8 canonical sections and maps removed sub-route aliases cleanly without dead links', () => {
    expect(resolveCanonicalSettingsTab('general')).toBe('general');
    expect(resolveCanonicalSettingsTab('appearance')).toBe('appearance');
    expect(resolveCanonicalSettingsTab('terminal')).toBe('terminal');
    expect(resolveCanonicalSettingsTab('workspaces')).toBe('workspaces');
    expect(resolveCanonicalSettingsTab('engines')).toBe('engines');
    expect(resolveCanonicalSettingsTab('notifications')).toBe('notifications');
    expect(resolveCanonicalSettingsTab('usage')).toBe('usage');
    expect(resolveCanonicalSettingsTab('connections')).toBe('connections');

    expect(resolveCanonicalSettingsTab('shortcuts')).toBe('general');
    expect(resolveCanonicalSettingsTab('search')).toBe('general');
    expect(resolveCanonicalSettingsTab('models')).toBe('engines');
    expect(resolveCanonicalSettingsTab('agents')).toBe('engines');
    expect(resolveCanonicalSettingsTab('status')).toBe('connections');
  });

  it('renders exactly 8 nav sections, switches cleanly including Usage and Connection & Diagnostics, and redirects status/models/agents aliases', async () => {
    const user = userEvent.setup();
    render(<SettingsPage viewportWidthOverride={1280} />);

    const navItems = await screen.findAllByTestId(/^chrome-settings-item-/);
    expect(navItems).toHaveLength(8);
    expect(navItems.map((el) => el.getAttribute('data-testid'))).toEqual([
      'chrome-settings-item-general',
      'chrome-settings-item-appearance',
      'chrome-settings-item-terminal',
      'chrome-settings-item-workspaces',
      'chrome-settings-item-engines',
      'chrome-settings-item-notifications',
      'chrome-settings-item-usage',
      'chrome-settings-item-connections',
    ]);
    expect(document.querySelectorAll('main')).toHaveLength(0);

    // Engines & Models section
    await user.click(screen.getByTestId('chrome-settings-item-engines'));
    expect(getOverlaysState().settingsTab).toBe('engines');
    expect(await screen.findByText('Claude Code')).toBeInTheDocument();

    // Usage section
    await user.click(screen.getByTestId('chrome-settings-item-usage'));
    expect(getOverlaysState().settingsTab).toBe('usage');
    expect(await screen.findByTestId('usage-section')).toBeInTheDocument();

    // Connection & Diagnostics section
    await user.click(screen.getByTestId('chrome-settings-item-connections'));
    expect(getOverlaysState().settingsTab).toBe('connections');
    expect(await screen.findByText('当前主脑')).toBeInTheDocument();
  });

  it('redirects status alias to connections with diagnostics auto-expanded and agents alias to engines with skills expanded', async () => {
    const first = render(
      <SettingsPage activeTab="status" viewportWidthOverride={1280} />,
    );
    expect(
      await screen.findByTestId('connection-diagnostics-panel'),
    ).toBeInTheDocument();
    expect(getOverlaysState().settingsTab).toBe('connections');
    first.unmount();

    render(<SettingsPage activeTab="agents" viewportWidthOverride={1280} />);
    expect(
      await screen.findByRole('list', { name: 'Skills 列表' }),
    ).toBeInTheDocument();
    expect(getOverlaysState().settingsTab).toBe('engines');
  });
});

describe('Engines & Models section (merged Engines + Models + Global Skills)', () => {
  it('expands per-engine probed models on demand, truncates >5 models cleanly, and expands collapsible Global Skills', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const firstHarness = backend.harnesses[0];
    if (!firstHarness) throw new Error('expected at least one harness');
    backend.harnesses = [
      {
        ...firstHarness,
        models: Array.from({ length: 8 }, (_, idx) => ({
          model_id: `model-${idx + 1}`,
          display_name: `Model ${idx + 1}`,
          available: idx !== 7,
          context_window: 200_000,
          effort_levels: ['medium'],
          fast: false,
          ultracode: false,
          supports_vision: true,
          provider_commands: [],
        })),
      },
    ];

    render(<EnginesSection />, backend);
    const toggleModelsBtn = await screen.findByTestId(
      `engine-models-toggle-${firstHarness.harness_id}`,
    );
    expect(
      screen.queryByTestId(`engine-models-panel-${firstHarness.harness_id}`),
    ).toBeNull();

    await user.click(toggleModelsBtn);
    const panel = await screen.findByTestId(
      `engine-models-panel-${firstHarness.harness_id}`,
    );
    const list = within(panel).getByRole('list');
    expect(within(list).getAllByRole('listitem')).toHaveLength(5);

    const overflowRegion = screen.getByTestId(
      `engine-models-${firstHarness.harness_id}-overflow`,
    );
    expect(overflowRegion).toHaveAttribute('data-open', 'false');
    expect(overflowRegion.querySelectorAll('li')).toHaveLength(0);

    const showMoreBtn = screen.getByTestId(
      `engine-models-${firstHarness.harness_id}-toggle`,
    );
    expect(showMoreBtn).toHaveTextContent('展开其余 3 个模型');
    await user.click(showMoreBtn);
    expect(overflowRegion).toHaveAttribute('data-open', 'true');
    expect(within(panel).getAllByRole('listitem')).toHaveLength(8);

    // Global Skills section starts collapsed and expands on click
    expect(screen.queryByRole('list', { name: 'Skills 列表' })).toBeNull();
    await user.click(screen.getByTestId('engines-skills-toggle'));
    expect(
      await screen.findByRole('list', { name: 'Skills 列表' }),
    ).toBeInTheDocument();
  });

  it('shows inline retry when engine probe fails and supports Antigravity sign-in + ToS breaker reset', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.failNext((req) => req.path === '/v1/harnesses/probe', 'network');

    const probeView = render(<EnginesSection />, backend);
    await user.click(
      await screen.findByRole('button', { name: '重新探测引擎' }),
    );
    expect(await screen.findByText('重新探测引擎失败')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '重试' })).toBeInTheDocument();
    probeView.unmount();

    const agyBackend = new FakeBackend();
    agyBackend.agyAuthStatus = {
      authenticated: false,
      auth_mode: 'unknown',
      flow: null,
    };
    agyBackend.harnesses = agyBackend.harnesses.map((h) =>
      h.harness_id === 'agy'
        ? {
            ...h,
            healthy: false,
            authenticated: false,
            circuit_breaker: {
              state: 'open',
              blocked_attempts: 1,
              error_code: 'harness.policy_violation',
              reason: '403 harness.policy_violation',
              tripped_at: '2026-12-12T09:50:00.000Z',
              appeal_url: null,
            },
          }
        : h,
    );

    render(<EnginesSection />, agyBackend);
    const agyRow = await screen.findByTestId('engine-row-agy');
    expect(await within(agyRow).findByText('ToS 熔断')).toBeInTheDocument();

    await user.click(screen.getByTestId('agy-reset-breaker-btn'));
    expect(
      agyBackend.requests.some(
        (r) =>
          r.method === 'POST' &&
          r.path === '/v1/harnesses/agy/circuit-breaker/reset',
      ),
    ).toBe(true);
    expect(await within(agyRow).findByText('未登录')).toBeInTheDocument();

    await user.click(screen.getByTestId('agy-engines-signin-btn'));
    const codeInput = await screen.findByTestId('agy-signin-code-input');
    await user.type(codeInput, '4/0AeanS0_engines_ok');
    await user.click(screen.getByTestId('agy-signin-submit-code'));

    expect(await within(agyRow).findByText('已登录')).toBeInTheDocument();
    expect(
      within(agyRow).getByTestId('agy-engines-switch-btn'),
    ).toBeInTheDocument();
  });
});

describe('Connection & Diagnostics section (merged Connection + Service Status)', () => {
  it('collapses healthy diagnostics by default under Active Host and expands metrics on click', async () => {
    const user = userEvent.setup();
    render(<ConnectionSection />);

    expect(await screen.findByText('当前主脑')).toBeInTheDocument();
    expect(screen.getByText('已配对设备与执行节点')).toBeInTheDocument();
    expect(screen.getByText('已保存主机')).toBeInTheDocument();

    const toggle = screen.getByTestId('connection-diagnostics-toggle');
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(toggle).toHaveTextContent('一切正常');
    expect(screen.queryByTestId('connection-diagnostics-panel')).toBeNull();

    await user.click(toggle);
    const panel = await screen.findByTestId('connection-diagnostics-panel');
    expect(within(panel).getByText('2.0.0-fake')).toBeInTheDocument();
    expect(within(panel).getByText('正常 (WAL)')).toBeInTheDocument();
  });

  it('auto-expands and highlights diagnostics when control plane health is degraded', async () => {
    const backend = new FakeBackend();
    backend.degradedHealth = true;
    render(<ConnectionSection />, backend);

    const block = await screen.findByTestId('connection-diagnostics-block');
    expect(block).toHaveAttribute('data-issue', 'true');
    const panel = await screen.findByTestId('connection-diagnostics-panel');
    const section = within(panel).getByRole('region', { name: '异常项' });
    expect(within(section).getByText('控制面数据库异常')).toBeInTheDocument();
  });

  it('distinguishes Electron desktop shell from Web mode inside diagnostics', async () => {
    const prevBridge = (window as { elloDesktop?: unknown }).elloDesktop;
    (window as { elloDesktop?: unknown }).elloDesktop = { isElectron: true };
    try {
      render(<ConnectionSection defaultDiagnosticsExpanded />);
      expect(
        await screen.findByText(
          'Electron 桌面壳已运行 · 远端 Host Bridge 未连接',
        ),
      ).toBeInTheDocument();
      expect(screen.queryByText(/纯 Web 模式/)).toBeNull();
    } finally {
      (window as { elloDesktop?: unknown }).elloDesktop = prevBridge;
    }
  });
});

describe('General, Appearance, Workspaces, Shortcuts & Responsive shell', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setTheme('dark');
    getPrefsActions().setSendKeyMode('enter');
    getPrefsActions().setNotification('enabled', true);
    getOverlaysActions().openDialog(null);
    getOverlaysActions().setSettingsTab('general');
    getOverlaysActions().setPreviousWorkspaceRoute('/b/dev-lead');
  });

  it('removes duplicate notification switches and gray subtitles from General, switches sendKeyMode, and opens ShortcutsDialog from bottom row', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <SettingsPage activeTab="general" viewportWidthOverride={1280} />,
      { shell: createTestShell(backend) },
    );

    // Notification toggles belong solely to NotificationsSection
    expect(screen.queryByRole('switch', { name: '系统通知' })).toBeNull();
    expect(
      screen.queryByRole('switch', { name: /窗口聚焦时静默通知|窗口在前台时/ }),
    ).toBeNull();

    // Zero jargon or gray subtitles in GeneralSection
    const content = screen.getByTestId('settings-content');
    expect(content.textContent).not.toContain('Steer ↔ Queue');
    expect(content.textContent).not.toContain('控制面设置：');
    const sendKeyRow = screen.getByTestId('general-send-key-row');
    expect(sendKeyRow.firstElementChild?.children).toHaveLength(1);

    const cmdEnterBtn = screen.getByRole('button', {
      name: /⌘Enter 发送|Ctrl\+Enter 发送/,
    });
    await user.click(cmdEnterBtn);
    expect(getPrefsState().composer.sendKeyMode).toBe('cmd-enter');

    // Clicking bottom "查看全部快捷键" opens ShortcutsDialog
    await user.click(screen.getByTestId('general-open-shortcuts-btn'));
    expect(getOverlaysState().dialog).toBe('shortcuts');
  });

  it('updates neutral theme wireframe and switches locale zh-CN <-> en without gray row subtitles', async () => {
    const user = userEvent.setup();
    renderWithProviders(
      <SettingsPage activeTab="appearance" viewportWidthOverride={1280} />,
    );

    const lightBtn = await screen.findByRole('button', { name: '浅色' });
    expect(screen.getByTestId('theme-wireframe-light').className).toContain(
      'theme-preview-light',
    );
    expect(screen.getByTestId('theme-wireframe-dark').className).toContain(
      'theme-preview-dark',
    );
    await user.click(lightBtn);
    expect(getPrefsState().theme).toBe('light');

    await user.click(screen.getByRole('button', { name: 'English' }));
    expect(getPrefsState().locale).toBe('en');
    expect(
      await screen.findByRole('heading', { name: 'Appearance & language' }),
    ).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '简体中文' }));
    expect(getPrefsState().locale).toBe('zh-CN');
  });

  it('manages local repositories and worktrees in Workspaces tab with cancel-focused remove confirm', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <SettingsPage activeTab="workspaces" viewportWidthOverride={1280} />,
      { shell: createTestShell(backend) },
    );

    expect(await screen.findByText('ello')).toBeInTheDocument();
    expect(screen.getByText('~/code/ello')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '添加本地仓库' }));
    expect(getOverlaysState().dialog).toBe('add-project');
    getOverlaysActions().openDialog(null);

    const expandButtons = screen.getAllByRole('button', { expanded: false });
    const firstExpand = expandButtons[0];
    if (!firstExpand) throw new Error('missing workspace expand button');
    await user.click(firstExpand);
    expect(
      await screen.findByRole('button', { name: '新增 Worktree' }),
    ).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '移出列表' }));
    const dialog = await screen.findByRole('dialog');
    const cancelBtn = within(dialog).getByRole('button', { name: '取消' });
    expect(document.activeElement).toBe(cancelBtn);

    await user.click(within(dialog).getByRole('button', { name: '移出列表' }));
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'DELETE' && req.path.startsWith('/v1/projects/'),
        ),
      ).toBe(true);
    });
  });

  it('supports Esc hierarchy (clear search first, then back to app), narrow 720px layout, and zero-match state', async () => {
    const user = userEvent.setup();
    const onBack = vi.fn();
    renderWithProviders(
      <SettingsPage
        activeTab="general"
        onBack={onBack}
        viewportWidthOverride={720}
      />,
    );

    expect(screen.getByTestId('settings-page')).toHaveAttribute(
      'data-layout',
      'narrow',
    );
    expect(screen.getByTestId('settings-narrow-bar')).toBeInTheDocument();
    expect(screen.queryByTestId('chrome-settings-nav')).toBeNull();

    const searchInput = screen.getByRole('searchbox', { name: '搜索设置' });
    await user.type(searchInput, 'zzzz-not-found-xyz');
    expect(
      await screen.findByTestId('settings-search-empty'),
    ).toBeInTheDocument();
    expect(screen.getByText('未找到匹配设置')).toBeInTheDocument();

    await user.keyboard('{Escape}');
    expect(searchInput).toHaveValue('');
    expect(onBack).not.toHaveBeenCalled();

    await user.keyboard('{Escape}');
    expect(onBack).toHaveBeenCalledTimes(1);
  });

  it('allows Esc to exit Settings when only tooltips or closed poppers exist, while blocking on open dialogs', async () => {
    const user = userEvent.setup();
    const onBack = vi.fn();
    renderWithProviders(
      <>
        <Tooltip open>
          <TooltipTrigger asChild>
            <button type="button">账户与设置</button>
          </TooltipTrigger>
          <TooltipContent>账户与设置</TooltipContent>
        </Tooltip>
        <SettingsPage
          activeTab="general"
          onBack={onBack}
          viewportWidthOverride={1280}
        />
      </>,
    );

    const closedPopper = document.createElement('div');
    closedPopper.setAttribute('data-radix-popper-content-wrapper', '');
    const closedContent = document.createElement('div');
    closedContent.setAttribute('data-state', 'closed');
    closedPopper.appendChild(closedContent);
    document.body.appendChild(closedPopper);

    try {
      await user.keyboard('{Escape}');
      expect(onBack).toHaveBeenCalledTimes(1);

      const openDialog = document.createElement('div');
      openDialog.setAttribute('role', 'dialog');
      openDialog.setAttribute('data-state', 'open');
      document.body.appendChild(openDialog);
      try {
        await user.keyboard('{Escape}');
        expect(onBack).toHaveBeenCalledTimes(1);
      } finally {
        openDialog.remove();
      }
    } finally {
      closedPopper.remove();
    }
  });

  it('requires cancel-focused confirmation before deleting a Worktree and deduplicates ShortcutsDialog rows', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.worktrees.push({
      id: 'wt_cleanup_329',
      project_id: SEED_PROJECT_IDS.ello,
      repo_rel_path: '',
      display_name: 'wt-cleanup-329',
      branch: 'fix/cleanup-329',
      path: '/tmp/wt-cleanup-329',
      is_primary: false,
      kanban_status: 'in_progress',
      sleep_state: 'active',
      linked_refs: [],
      notes_md: '',
      revision: 1,
      created_at: '2026-12-01T00:00:00.000Z',
      updated_at: '2026-12-01T00:00:00.000Z',
    });

    const first = renderWithProviders(<WorkspacesSection />, {
      shell: createTestShell(backend),
    });
    expect(await screen.findByText('ello')).toBeInTheDocument();
    const row = screen.getByTestId(`workspace-row-${SEED_PROJECT_IDS.ello}`);
    await user.click(within(row).getByRole('button', { expanded: false }));

    expect(within(row).queryByRole('button', { name: '设为默认' })).toBeNull();

    const removeWtBtn = await within(row).findByRole('button', {
      name: '移除工作树 wt-cleanup-329',
    });
    await user.click(removeWtBtn);
    const confirmDialog = await screen.findByRole('dialog');
    const cancelBtn = within(confirmDialog).getByRole('button', {
      name: '取消',
    });
    expect(document.activeElement).toBe(cancelBtn);
    await user.click(
      within(confirmDialog).getByRole('button', { name: '确认移除' }),
    );
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'DELETE' &&
            req.path === '/v1/worktrees/wt_cleanup_329',
        ),
      ).toBe(true);
    });
    first.unmount();

    expect(SHORTCUTS['app.zoom-all-bots'].chord).toEqual({
      key: 'h',
      shift: true,
    });
    expect(SHORTCUTS['app.zoom-bot-overview'].chord).toEqual({
      key: 'l',
      shift: true,
    });
    expect(SHORTCUTS['app.split-pane'].chord.key).toBe('\\');
    expect(shortcutText('app.zoom-bot-overview')).not.toBe(
      shortcutText('app.split-pane'),
    );

    getPrefsActions().setSendKeyMode('cmd-enter');
    getOverlaysActions().openDialog('shortcuts');
    renderWithProviders(<ShortcutsDialog />);
    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getAllByText('新会话')).toHaveLength(1);
    expect(within(dialog).getByText('插入换行')).toBeInTheDocument();

    act(() => {
      getPrefsActions().setLocale('en');
    });
    expect(
      within(dialog).getByRole('heading', { name: 'Keyboard shortcuts' }),
    ).toBeInTheDocument();
    expect(dialog.textContent).not.toMatch(/[\u4e00-\u9fff]/);
    act(() => {
      getPrefsActions().setLocale('zh-CN');
    });
  });

  it('wires desktop keep_awake and quit_hold switches without gray subtitles and sends bot_root/project_root to listSkills', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const setKeepAwake = vi.fn().mockResolvedValue({ keepAwake: true });
    const setQuitHold = vi.fn().mockResolvedValue({ quitHold: true });
    const prevDesktop = (window as { elloDesktop?: unknown }).elloDesktop;
    (window as { elloDesktop?: unknown }).elloDesktop = {
      isElectron: true,
      setKeepAwake,
      setQuitHold,
    };

    try {
      const shell = createTestShell(backend);
      const view = renderWithProviders(<GeneralSection desktopOverride />, {
        shell,
      });

      const keepAwakeRow = await screen.findByTestId('general-keep-awake-row');
      const quitHoldRow = screen.getByTestId('general-quit-hold-row');
      expect(
        keepAwakeRow.firstElementChild?.querySelector('.text-muted-foreground'),
      ).toBeNull();
      expect(
        quitHoldRow.firstElementChild?.querySelector('.text-muted-foreground'),
      ).toBeNull();

      backend.failNext(
        (r) => r.method === 'PATCH' && r.path === '/v1/settings',
        'network',
      );
      await user.click(screen.getByTestId('general-keep-awake-switch'));
      await waitFor(() => {
        expect(
          backend.requests.some(
            (r) =>
              r.method === 'PATCH' &&
              r.path === '/v1/settings' &&
              (r.body as { keep_awake?: boolean }).keep_awake === true,
          ),
        ).toBe(true);
      });
      expect(setKeepAwake).not.toHaveBeenCalledWith(true);

      await user.click(screen.getByTestId('general-keep-awake-switch'));
      await waitFor(() => {
        expect(setKeepAwake).toHaveBeenCalledWith(true);
      });

      await user.click(screen.getByTestId('general-quit-hold-switch'));
      await waitFor(() => {
        expect(setQuitHold).toHaveBeenCalledWith(true);
      });
      view.unmount();

      const api = new ApiClient(
        {
          baseUrl: 'http://127.0.0.1:18421',
          token: backend.token,
        },
        backend.fetch,
      );
      await api.listSkills({
        bot_root: '/Users/demo/.ello/bots/coder',
        project_root: '/Users/demo/code/ello',
      });
      const skillsReq = backend.requests.find((r) =>
        r.path.startsWith('/v1/skills'),
      );
      expect(skillsReq?.query.get('bot_root')).toBe(
        '/Users/demo/.ello/bots/coder',
      );
      expect(skillsReq?.query.get('project_root')).toBe(
        '/Users/demo/code/ello',
      );
    } finally {
      (window as { elloDesktop?: unknown }).elloDesktop = prevDesktop;
    }
  });

  it('resets narrow section Select and releases nativeBrowserOccludedCount when viewport widens across 960px', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);

    while (getOverlaysState().nativeBrowserOccludedCount > 0) {
      getOverlaysActions().popNativeBrowserOcclusion();
    }

    let setViewportWidth!: (nextWidth: number) => void;
    function ResizeHarness() {
      const [width, setWidth] = useState(720);
      setViewportWidth = setWidth;
      return <SettingsPage activeTab="general" viewportWidthOverride={width} />;
    }

    renderWithProviders(<ResizeHarness />, { shell });

    const narrowBar = screen.getByTestId('settings-narrow-bar');
    const selectTrigger = within(narrowBar).getByRole('combobox', {
      name: '选择设置分区',
    });
    selectTrigger.focus();
    await user.keyboard('{Enter}');
    await waitFor(() => {
      expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    });

    act(() => {
      setViewportWidth(1280);
    });
    await waitFor(() => {
      expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    });
    expect(screen.queryByTestId('settings-narrow-bar')).toBeNull();

    act(() => {
      setViewportWidth(720);
    });
    expect(screen.getByTestId('settings-narrow-bar')).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('expands diagnostics and global skills when mounted sections receive route-alias prop updates', async () => {
    const backend = new FakeBackend();
    const shell = createTestShell(backend);

    let setDiagExpanded!: (next: boolean) => void;
    function ConnectionAliasHarness() {
      const [expanded, setExpanded] = useState(false);
      setDiagExpanded = setExpanded;
      return <ConnectionSection defaultDiagnosticsExpanded={expanded} />;
    }

    const connView = renderWithProviders(<ConnectionAliasHarness />, {
      gate: true,
      shell,
    });
    expect(
      await screen.findByTestId('connection-diagnostics-toggle'),
    ).toBeInTheDocument();
    expect(screen.queryByTestId('connection-diagnostics-panel')).toBeNull();

    act(() => {
      setDiagExpanded(true);
    });
    expect(
      await screen.findByTestId('connection-diagnostics-panel'),
    ).toBeInTheDocument();
    connView.unmount();

    let setSkillsExpanded!: (next: boolean) => void;
    function EnginesAliasHarness() {
      const [expanded, setExpanded] = useState(false);
      setSkillsExpanded = setExpanded;
      return <EnginesSection defaultSkillsExpanded={expanded} />;
    }

    const engView = renderWithProviders(<EnginesAliasHarness />, {
      gate: true,
      shell,
    });
    const skillsToggle = await screen.findByTestId('engines-skills-toggle');
    expect(skillsToggle).toHaveAttribute('aria-expanded', 'false');

    act(() => {
      setSkillsExpanded(true);
    });
    await waitFor(() => {
      expect(screen.getByTestId('engines-skills-toggle')).toHaveAttribute(
        'aria-expanded',
        'true',
      );
    });
    engView.unmount();
  });
});

describe('GeneralSection live update status sync and manual update check', () => {
  afterEach(() => {
    delete window.elloDesktop;
  });

  it('subscribes to live update pushes and supports explicit manual update checks in About', async () => {
    const user = userEvent.setup();
    const listeners = new Set<(status: DesktopUpdateStatus) => void>();
    const checkForUpdates = vi.fn<() => Promise<DesktopUpdateStatus>>(() =>
      Promise.resolve({
        currentVersion: '0.1.0',
        latestVersion: '0.1.0',
        updateAvailable: false,
        releaseUrl: 'https://github.com/LunaY77/ello/releases/tag/v0.1.0',
        checkedAt: '2026-12-27T08:00:00.000Z',
      }),
    );

    const bridge: Partial<ElloDesktopBridge> = {
      isElectron: true,
      platform: 'darwin',
      setZoomFactor: vi.fn((factor: number) => factor),
      setKeepAwake: vi.fn((enabled: boolean) => Promise.resolve({ enabled })),
      setQuitHold: vi.fn((enabled: boolean) => Promise.resolve({ enabled })),
      getUpdateStatus: vi.fn(() =>
        Promise.resolve({
          currentVersion: '0.1.0',
          latestVersion: null,
          updateAvailable: false,
          releaseUrl: null,
          checkedAt: null,
        }),
      ),
      checkForUpdates,
      onUpdateStatus: vi.fn((cb: (status: DesktopUpdateStatus) => void) => {
        listeners.add(cb);
        return () => {
          listeners.delete(cb);
        };
      }),
    };
    window.elloDesktop = bridge as ElloDesktopBridge;

    render(<GeneralSection />);
    const checkBtn = await screen.findByTestId(
      'general-about-check-updates-btn',
    );
    expect(
      screen.getByTestId('general-about-current-version'),
    ).toHaveTextContent('v0.1.0');

    // 手动触发检查 -> 展示「已是最新」
    await user.click(checkBtn);
    expect(checkForUpdates).toHaveBeenCalledTimes(1);
    expect(await screen.findByText('已是最新')).toBeInTheDocument();

    // 后台推送发现更新 -> 无需重新打开设置页即实时渲染下载入口
    act(() => {
      for (const cb of listeners) {
        cb({
          currentVersion: '0.1.0',
          latestVersion: '0.2.0',
          updateAvailable: true,
          releaseUrl: 'https://github.com/LunaY77/ello/releases/tag/v0.2.0',
          checkedAt: '2026-12-27T08:05:00.000Z',
        });
      }
    });

    expect(
      await screen.findByTestId('general-about-update-link'),
    ).toHaveTextContent('v0.2.0');
  });
});
