import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { SettingsPage } from './SettingsPage';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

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

    // Q4 sendKeyMode toggle & dynamic paired reverse Steer <-> Queue hint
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

    // Notification switch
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

    // Restore locale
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

    // Renders seeded repositories
    expect(await screen.findByText('ello')).toBeInTheDocument();
    expect(screen.getByText('~/code/ello')).toBeInTheDocument();

    // Clicking "添加本地仓库" opens AddProjectDialog
    await user.click(screen.getByRole('button', { name: '添加本地仓库' }));
    expect(getOverlaysState().dialog).toBe('add-project');
    getOverlaysActions().openDialog(null);

    // Expand first repository to manage worktrees and remove
    const expandButtons = screen.getAllByRole('button', { expanded: false });
    const firstExpand = expandButtons[0];
    if (!firstExpand) throw new Error('missing workspace expand button');
    await user.click(firstExpand);
    expect(
      await screen.findByRole('button', { name: '新增 Worktree' }),
    ).toBeInTheDocument();

    // Open remove confirmation dialog and verify Cancel is focused by default
    await user.click(screen.getByRole('button', { name: '移出列表' }));
    const dialog = await screen.findByRole('dialog');
    const cancelBtn = within(dialog).getByRole('button', { name: '取消' });
    expect(document.activeElement).toBe(cancelBtn);

    // Confirm remove calls DELETE /v1/projects/{pid}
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

    // Narrow layout hides 280px sidebar and shows compact top bar
    expect(screen.getByTestId('settings-page')).toHaveAttribute(
      'data-layout',
      'narrow',
    );
    expect(screen.getByTestId('settings-narrow-bar')).toBeInTheDocument();
    expect(screen.queryByTestId('settings-sidebar')).toBeNull();

    // Type nonsense query -> zero-match state
    const searchInput = screen.getByRole('searchbox', { name: '搜索设置' });
    await user.type(searchInput, 'zzzz-not-found-xyz');
    expect(
      await screen.findByTestId('settings-search-empty'),
    ).toBeInTheDocument();
    expect(screen.getByText('未找到匹配设置')).toBeInTheDocument();

    // First Esc clears search without leaving Settings
    await user.keyboard('{Escape}');
    expect(searchInput).toHaveValue('');
    expect(onBack).not.toHaveBeenCalled();

    // Second Esc returns to app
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

  it('syncs Shortcuts tab with active sendKeyMode and tests Search + Engines tabs', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    getPrefsActions().setSendKeyMode('cmd-enter');
    renderWithProviders(<SettingsPage viewportWidthOverride={1280} />, {
      shell: createTestShell(backend),
    });

    await user.click(screen.getByRole('tab', { name: '快捷键' }));
    expect(
      await screen.findByText(/当前为 ⌘Enter 发送模式/),
    ).toBeInTheDocument();

    await user.click(screen.getByRole('tab', { name: '联网搜索' }));
    expect(
      await screen.findByText('Google Gemini Grounding'),
    ).toBeInTheDocument();
    const testButtons = screen.getAllByRole('button', { name: '测试' });
    const geminiTest = testButtons[0];
    const deepseekTest = testButtons[1];
    if (!geminiTest || !deepseekTest) throw new Error('missing test buttons');

    await user.click(geminiTest);
    expect(await screen.findByText('连接正常')).toBeInTheDocument();

    await user.click(deepseekTest);
    expect(await screen.findByText('请先填写 API Key')).toBeInTheDocument();

    // Switch to Engines tab
    await user.click(screen.getByRole('tab', { name: '引擎管理' }));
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
});
