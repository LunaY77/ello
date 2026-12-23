import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { AgentsSection } from './AgentsSection';
import { ConnectionSection } from './ConnectionSection';
import { EnginesSection } from './EnginesSection';
import { GeneralSection } from './GeneralSection';
import { ModelsSection } from './ModelsSection';
import { SettingsPage } from './SettingsPage';
import { ShortcutsDialog } from './ShortcutsDialog';
import { StatusSection } from './StatusSection';
import { WorkspacesSection } from './WorkspacesSection';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { ApiClient } from '@/lib/api';
import { SHORTCUTS, shortcutText } from '@/lib/keymap';
import { isMac } from '@/lib/platform';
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

describe('Bots overview page (AgentsSection)', () => {
  it('lists all first-class bots without raw IDs or @ prefixes, navigates on click, and renders real Skills tab', async () => {
    const user = userEvent.setup();
    render(<AgentsSection />);

    const list = await screen.findByRole('list', { name: 'Bot 列表' });
    const cards = within(list).getAllByRole('listitem');
    expect(cards.length).toBeGreaterThanOrEqual(3);
    const firstCard = cards[0];
    if (!firstCard) throw new Error('expected at least one bot card');
    expect(firstCard.getAttribute('aria-label')).toBe('Dev Lead');
    expect(within(firstCard).getByText('Dev Lead')).toBeInTheDocument();
    expect(within(firstCard).getByText('启用中')).toBeInTheDocument();
    expect(within(firstCard).queryByText('不可变 ID')).toBeNull();
    expect(firstCard.textContent).not.toContain('@dev-lead');

    // Switch to Skills tab -> renders real GET /v1/skills catalog
    await user.click(screen.getByTestId('agents-subtab-skills'));
    expect(
      await screen.findByRole('list', { name: 'Skills 列表' }),
    ).toBeInTheDocument();
  });

  it('shows empty state when no bots exist', async () => {
    const backend = new FakeBackend();
    backend.bots = [];
    render(<AgentsSection />, backend);
    expect(
      await screen.findByText('控制面尚未创建任何 Bot。'),
    ).toBeInTheDocument();
  });

  it('shows a failed read with retry button', async () => {
    const failing = new FakeBackend();
    for (let i = 0; i < 20; i += 1) {
      failing.failNext((request) => request.path === '/v1/bots', 'network');
    }
    render(<AgentsSection />, failing);
    await waitFor(() => {
      expect(screen.getByText('读取 Bot 列表失败。')).toBeInTheDocument();
      expect(screen.getByRole('button', { name: '重试' })).toBeInTheDocument();
    });
  });
});

describe('Model catalog page (ModelsSection)', () => {
  it('renders dynamically probed harnesses and models from GET /v1/harnesses', async () => {
    render(<ModelsSection />);
    expect(await screen.findByText('已探测引擎数')).toBeInTheDocument();
    const list = await screen.findByRole('list', { name: '可用模型' });
    const items = within(list).getAllByRole('listitem');
    expect(items.length).toBeGreaterThan(0);
    expect(screen.queryByRole('textbox')).toBeNull();
  });

  it('shows empty message when no models are probed', async () => {
    const backend = new FakeBackend();
    backend.harnesses = backend.harnesses.map((h) => ({ ...h, models: [] }));
    render(<ModelsSection />, backend);
    expect(await screen.findByText('暂无探测到的模型。')).toBeInTheDocument();
  });
});

describe('Shell status page (StatusSection)', () => {
  it('shows healthy control plane status and observability export info', async () => {
    render(<StatusSection />);
    expect(await screen.findByText('一切正常')).toBeInTheDocument();
    expect(screen.getByText('2.0.0-fake')).toBeInTheDocument();
    expect(screen.getByText('正常 (WAL)')).toBeInTheDocument();
  });

  it('lists degradation reasons when db_ok is false', async () => {
    const backend = new FakeBackend();
    backend.degradedHealth = true;
    render(<StatusSection />, backend);
    const section = await screen.findByRole('region', { name: '异常项' });
    expect(within(section).getByText('控制面数据库异常')).toBeInTheDocument();
  });

  it('says when the shell is not reachable', async () => {
    const backend = new FakeBackend();
    backend.mode = 'down';
    renderWithProviders(<StatusSection />, { shell: createTestShell(backend) });
    expect(
      await screen.findByText('现在没有连上服务，读不到它的状态。'),
    ).toBeInTheDocument();
  });
  it('distinguishes Electron desktop shell from Web mode when desktop_host_online is false and omits $ELLO_HOME path', async () => {
    const prevBridge = (window as { elloDesktop?: unknown }).elloDesktop;
    (window as { elloDesktop?: unknown }).elloDesktop = { isElectron: true };
    try {
      render(<StatusSection />);
      expect(
        await screen.findByText(
          'Electron 桌面壳已运行 · 远端 Host Bridge 未连接',
        ),
      ).toBeInTheDocument();
      expect(screen.queryByText(/纯 Web 模式/)).toBeNull();
      expect(screen.queryByText(/\$ELLO_HOME\/config\.toml/)).toBeNull();
    } finally {
      (window as { elloDesktop?: unknown }).elloDesktop = prevBridge;
    }
  });
});

describe('SettingsPage full-page framework', () => {
  it('opens on the requested tab, switches tabs cleanly including embedded Usage, and introduces zero nested <main> landmarks', async () => {
    const user = userEvent.setup();
    getOverlaysActions().setSettingsTab('agents');
    render(<SettingsPage viewportWidthOverride={1280} />);
    expect(
      await screen.findByTestId('chrome-settings-item-agents'),
    ).toHaveAttribute('aria-current', 'page');
    expect(document.querySelectorAll('main')).toHaveLength(0);
    await user.click(screen.getByTestId('chrome-settings-item-models'));
    expect(getOverlaysState().settingsTab).toBe('models');
    expect(
      await screen.findByText(
        '由控制面按 Harness 动态探测的可用模型目录与能力矩阵。',
      ),
    ).toBeInTheDocument();
    await user.click(screen.getByTestId('chrome-settings-item-usage'));
    expect(getOverlaysState().settingsTab).toBe('usage');
    expect(await screen.findByTestId('usage-section')).toBeInTheDocument();
    await user.click(screen.getByTestId('chrome-settings-item-status'));
    expect(await screen.findByText('一切正常')).toBeInTheDocument();
  });
});

describe('C31 technical sections unification', () => {
  it('truncates long model lists at 5 items and expands smoothly on demand', async () => {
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

    render(<ModelsSection />, backend);
    const list = await screen.findByRole('list', { name: '可用模型' });
    const container = list.closest('[data-slot="collapsible-settings-list"]');
    if (!container) throw new Error('missing collapsible-settings-list');
    expect(within(list).getAllByRole('listitem')).toHaveLength(5);
    expect(
      within(container as HTMLElement).getAllByRole('listitem'),
    ).toHaveLength(5);

    const overflowRegion = screen.getByTestId('models-overflow');
    expect(overflowRegion).toHaveAttribute('data-open', 'false');
    expect(overflowRegion.className).toContain('grid-rows-[0fr]');
    expect(overflowRegion.hasAttribute('inert')).toBe(true);
    // 折叠态溢出项不挂在主 divide-y <ul> 内，彻底杜绝 Tailwind v4 border-bottom 堆叠出百像素实体灰块
    expect(overflowRegion.querySelectorAll('li')).toHaveLength(0);

    const toggle = screen.getByTestId('models-toggle');
    expect(toggle).toHaveTextContent('展开其余 3 项');
    await user.click(toggle);
    expect(overflowRegion).toHaveAttribute('data-open', 'true');
    expect(
      within(container as HTMLElement).getAllByRole('listitem'),
    ).toHaveLength(8);
    expect(toggle).toHaveTextContent('收起');
  });

  it('keeps zero collapsed border stack when 138 models overflow', async () => {
    const backend = new FakeBackend();
    const firstHarness = backend.harnesses[0];
    if (!firstHarness) throw new Error('expected at least one harness');
    backend.harnesses = [
      {
        ...firstHarness,
        models: Array.from({ length: 138 }, (_, idx) => ({
          model_id: `claude-bulk-${idx + 1}`,
          display_name: `Claude Bulk ${idx + 1}`,
          available: true,
          context_window: 200_000,
          effort_levels: ['medium'],
          fast: false,
          ultracode: false,
          supports_vision: true,
          provider_commands: [],
        })),
      },
    ];

    render(<ModelsSection />, backend);
    const list = await screen.findByRole('list', { name: '可用模型' });
    // 主 divide-y 列表仅保留前 5 项，绝不渲染 133 个折叠态 <li> 堆叠 1px border-bottom
    expect(list.querySelectorAll('li')).toHaveLength(5);
    const overflowRegion = screen.getByTestId('models-overflow');
    expect(overflowRegion).toHaveAttribute('data-open', 'false');
    expect(overflowRegion.querySelectorAll('li')).toHaveLength(0);
    expect(screen.getByTestId('models-toggle')).toHaveTextContent(
      '展开其余 133 项',
    );
  });

  it('renders ConnectionSection groups without gray subtitles', async () => {
    render(<ConnectionSection />);
    expect(await screen.findByText('当前主脑')).toBeInTheDocument();
    expect(screen.getByText('已配对设备与执行节点')).toBeInTheDocument();
    expect(screen.getByText('已保存主机')).toBeInTheDocument();
    expect(screen.getByTestId('connection-add-host-btn')).toBeInTheDocument();
    expect(screen.getByTestId('devices-add-btn')).toBeInTheDocument();
  });

  it('shows inline retry when engine probe fails', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.failNext((req) => req.path === '/v1/harnesses/probe', 'network');

    render(<EnginesSection />, backend);
    await user.click(
      await screen.findByRole('button', { name: '重新探测引擎' }),
    );
    expect(await screen.findByText('重新探测引擎失败')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '重试' })).toBeInTheDocument();
  });

  it('displays Antigravity signed-out state with Google sign-in card and ToS breaker reset action', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.agyAuthStatus = {
      authenticated: false,
      auth_mode: 'unknown',
      flow: null,
    };
    backend.harnesses = backend.harnesses.map((h) =>
      h.harness_id === 'agy'
        ? {
            ...h,
            healthy: false,
            authenticated: false,
            circuit_breaker: {
              state: 'open',
              blocked_attempts: 1,
              error_code: 'HARNESS_TOS_SUSPENDED',
              reason: '403 TOS_VIOLATION',
              tripped_at: '2026-12-12T09:50:00.000Z',
              appeal_url: null,
            },
          }
        : h,
    );

    render(<EnginesSection />, backend);

    const agyRow = await screen.findByTestId('engine-row-agy');
    expect(await within(agyRow).findByText('ToS 熔断')).toBeInTheDocument();

    // Reset ToS circuit breaker -> POST /v1/harnesses/agy/circuit-breaker/reset
    await user.click(screen.getByTestId('agy-reset-breaker-btn'));
    expect(
      backend.requests.some(
        (r) =>
          r.method === 'POST' &&
          r.path === '/v1/harnesses/agy/circuit-breaker/reset',
      ),
    ).toBe(true);
    expect(await within(agyRow).findByText('未登录')).toBeInTheDocument();

    // Start Google sign-in inline and verify code
    await user.click(screen.getByTestId('agy-engines-signin-btn'));
    const codeInput = await screen.findByTestId('agy-signin-code-input');
    await user.type(codeInput, '4/0AeanS0_engines_ok');
    await user.click(screen.getByTestId('agy-signin-submit-code'));

    expect(await within(agyRow).findByText('已登录')).toBeInTheDocument();
    expect(
      within(agyRow).getByTestId('agy-engines-switch-btn'),
    ).toBeInTheDocument();
  });

  it('keeps Google sign-in button available when AGY authenticated state is null/unknown', async () => {
    const backend = new FakeBackend();
    backend.agyAuthStatus = {
      authenticated: null,
      auth_mode: 'unknown',
      flow: null,
    };
    backend.harnesses = backend.harnesses.map((h) =>
      h.harness_id === 'agy' ? { ...h, authenticated: null } : h,
    );

    render(<EnginesSection />, backend);

    const agyRow = await screen.findByTestId('engine-row-agy');
    expect(
      await within(agyRow).findByTestId('agy-engines-signin-btn'),
    ).toBeInTheDocument();
  });
});

describe('SettingsPage (C29 + C30)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setTheme('dark');
    getPrefsActions().setSendKeyMode('enter');
    getPrefsActions().setNotification('enabled', true);
    getOverlaysActions().openDialog(null);
    getOverlaysActions().setSettingsTab('general');
    getOverlaysActions().setPreviousWorkspaceRoute('/b/dev-lead');
  });

  it('switches General controls, Q4 sendKeyMode with paired reverse hint, and updates preferences', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <SettingsPage activeTab="general" viewportWidthOverride={1280} />,
      { shell: createTestShell(backend) },
    );

    expect(screen.getByTestId('general-send-key-row')).toHaveTextContent(
      /Enter 发送.*Steer ↔ Queue/,
    );
    const cmdEnterBtn = screen.getByRole('button', {
      name: /⌘Enter 发送|Ctrl\+Enter 发送/,
    });
    await user.click(cmdEnterBtn);
    expect(getPrefsState().composer.sendKeyMode).toBe('cmd-enter');
    expect(screen.getByTestId('general-send-key-row')).toHaveTextContent(
      /⌥⌘Enter|Ctrl\+Alt\+Enter/,
    );

    const notifSwitch = await screen.findByRole('switch', { name: '系统通知' });
    expect(notifSwitch).toHaveAttribute('aria-checked', 'true');
    await user.click(notifSwitch);
    expect(getPrefsState().notifications.enabled).toBe(false);
  });

  it('updates neutral theme wireframe without colorful accent dots and switches locale zh-CN <-> en', async () => {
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
    expect(lightBtn.className).toContain('border-foreground');
    expect(lightBtn.className).not.toContain('border-primary');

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

  it('syncs Shortcuts tab with active sendKeyMode, shows honest read-only Search tab, and tests Engines tab', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    getPrefsActions().setSendKeyMode('cmd-enter');
    renderWithProviders(<SettingsPage viewportWidthOverride={1280} />, {
      shell: createTestShell(backend),
    });

    await user.click(screen.getByTestId('chrome-settings-item-shortcuts'));
    expect(
      await screen.findByText(
        isMac() ? '当前为 ⌘Enter 发送模式' : '当前为 Ctrl+Enter 发送模式',
      ),
    ).toBeInTheDocument();
    expect(screen.getAllByText('新会话')).toHaveLength(1);

    await user.click(screen.getByTestId('chrome-settings-item-search'));
    expect(
      await screen.findByText('Google Gemini Grounding'),
    ).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '测试' })).toBeNull();
    expect(screen.queryByDisplayValue(/AIzaSy-demo/)).toBeNull();
    expect(screen.getAllByText('环境变量托管').length).toBeGreaterThanOrEqual(
      2,
    );

    await user.click(screen.getByTestId('chrome-settings-item-engines'));
    expect(await screen.findByText('Claude Code')).toBeInTheDocument();
    const probeBtn = await screen.findByRole('button', {
      name: /探测|检查更新/,
    });
    await user.click(probeBtn);
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) => req.method === 'POST' && req.path === '/v1/harnesses/probe',
        ),
      ).toBe(true);
    });
  });

  it('hides unwired defaultWorkspaceId badge, requires cancel-focused confirmation before deleting a Worktree, and deduplicates Orca-aligned ShortcutsDialog rows', async () => {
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

    // Unwired defaultWorkspaceId button/badge must NOT appear
    expect(within(row).queryByRole('button', { name: '设为默认' })).toBeNull();

    // Deleting a secondary worktree opens cancel-focused confirmation dialog first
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

    // Global zoom and split-pane keymaps have zero collision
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
    expect(shortcutText('app.zoom-all-bots')).not.toBe(
      shortcutText('app.zoom-bot-overview'),
    );

    getPrefsActions().setSendKeyMode('cmd-enter');
    getOverlaysActions().openDialog('shortcuts');
    renderWithProviders(<ShortcutsDialog />);
    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getAllByText('新会话')).toHaveLength(1);
    expect(within(dialog).getByText('插入换行')).toBeInTheDocument();
    expect(within(dialog).getByText('前往所有 Bot 画布')).toBeInTheDocument();
    expect(within(dialog).getByText('前往当前 Bot 概览')).toBeInTheDocument();
    expect(
      within(dialog).getByText('向上变焦（会话 → Bot → 所有 Bot）'),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByText('向下变焦（所有 Bot → Bot → 会话）'),
    ).toBeInTheDocument();
    expect(within(dialog).getByText('后退上一视图')).toBeInTheDocument();
    expect(within(dialog).getByText('前进下一视图')).toBeInTheDocument();
    expect(
      within(dialog).getByText('切换侧栏第 1–9 个 Bot 工作区'),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByText('切换当前分屏第 1–9 个标签页'),
    ).toBeInTheDocument();

    // Switching to English removes all Chinese characters from ShortcutsDialog
    act(() => {
      getPrefsActions().setLocale('en');
    });
    expect(
      within(dialog).getByRole('heading', { name: 'Keyboard shortcuts' }),
    ).toBeInTheDocument();
    expect(within(dialog).getAllByText('New conversation')).toHaveLength(1);
    expect(dialog.textContent).not.toMatch(/[\u4e00-\u9fff]/);
    act(() => {
      getPrefsActions().setLocale('zh-CN');
    });
  });

  it('wires desktop keep_awake and quit_hold switches without gray subtitles, hides unwired fallback_model, and sends bot_root/project_root to listSkills', async () => {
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
      // Owner UI rule: newly added switch rows must have zero gray subtitle lines
      expect(
        keepAwakeRow.firstElementChild?.querySelector('.text-muted-foreground'),
      ).toBeNull();
      expect(
        quitHoldRow.firstElementChild?.querySelector('.text-muted-foreground'),
      ).toBeNull();

      // If PATCH /v1/settings fails, desktopSetKeepAwake must NOT be called (avoid main-process/server drift)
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

      // Succeeding PATCH syncs updated keep_awake to Electron main process
      await user.click(screen.getByTestId('general-keep-awake-switch'));
      await waitFor(() => {
        expect(setKeepAwake).toHaveBeenCalledWith(true);
      });

      await user.click(screen.getByTestId('general-quit-hold-switch'));
      await waitFor(() => {
        expect(setQuitHold).toHaveBeenCalledWith(true);
        expect(
          backend.requests.some(
            (r) =>
              r.method === 'PATCH' &&
              r.path === '/v1/settings' &&
              (r.body as { quit_hold?: boolean }).quit_hold === true,
          ),
        ).toBe(true);
      });
      view.unmount();

      // ModelsSection hides unwired global fallback_model
      const modelsView = renderWithProviders(<ModelsSection />, {
        shell: createTestShell(backend),
      });
      await screen.findByText('已探测引擎数');
      expect(screen.queryByText(/备选模型|Fallback model/i)).toBeNull();
      modelsView.unmount();

      // listSkills sends bot_root & project_root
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

    // 视口拖宽至 >= 960px 卸载窄屏 Select：必须立刻归零遮罩计数且复位状态
    act(() => {
      setViewportWidth(1280);
    });
    await waitFor(() => {
      expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    });
    expect(screen.queryByTestId('settings-narrow-bar')).toBeNull();

    // 再次缩回窄屏时不得恢复为打开状态或重新累加遮罩计数
    act(() => {
      setViewportWidth(720);
    });
    expect(screen.getByTestId('settings-narrow-bar')).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });
});
