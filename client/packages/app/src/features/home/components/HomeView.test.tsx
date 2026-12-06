import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { AddProjectDialog } from './AddProjectDialog';
import { CommandPaletteDialog } from './CommandPaletteDialog';
import { HomeView } from './HomeView';
import { NewBotDialog } from './NewBotDialog';

import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('HomeView & Workbench Dialogs', () => {
  beforeEach(() => {
    getPrefsState().setLocale('zh-CN');
    getPrefsState().setTheme('light');
    getPrefsState().setRightPanelOpen(false);
    getUiState().openDialog(null);
    getUiState().clearComposerChips('__new__', false);
    getUiState().addComposerChip('__new__', {
      id: 'bot:dev-lead',
      type: 'bot',
      label: '@dev-lead',
      botId: 'dev-lead',
    });
  });

  it('renders hero title, @dev-lead chip, keyboard mention picker, and dispatches a new session', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend({
      now: () => new Date('2026-11-23T10:00:00.000Z'),
    });
    renderWithProviders(<HomeView />, {
      shell: createTestShell(backend),
    });

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: '今天交给哪位 Bot？',
      }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: '@dev-lead' }),
    ).toBeInTheDocument();

    const textarea = screen.getByPlaceholderText(
      '问点什么，@ 提及 Bot 或文件，/ 输入指令',
    );
    await user.type(textarea, '@res');

    const listbox = await screen.findByRole('listbox', { name: '选择 Bot' });
    expect(
      within(listbox).getByRole('option', { name: /@researcher/ }),
    ).toBeInTheDocument();

    await user.keyboard('{Enter}');
    expect(
      screen.getByRole('button', { name: '@researcher' }),
    ).toBeInTheDocument();

    await user.type(textarea, '帮我调研一下最新的 Agent 沙箱方案');
    await user.click(screen.getByRole('button', { name: '发送' }));

    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) => req.method === 'POST' && req.path === '/v1/sessions',
        ),
      ).toBe(true);
    });
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'POST' &&
            /^\/v1\/sessions\/[^/]+\/messages$/.test(req.path),
        ),
      ).toBe(true);
    });
  });

  it('removes handled cmd, choice, and fail inbox cards from pending and supports undo via handled tab', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend({
      now: () => new Date('2026-11-23T10:00:00.000Z'),
    });
    renderWithProviders(<HomeView />, {
      shell: createTestShell(backend),
    });

    // 1. Command approval: Allow -> immediately removed from pending -> visible in Handled tab
    expect(await screen.findByText('推送分支并创建 PR')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '允许' }));
    await waitFor(() => {
      expect(screen.queryByText('推送分支并创建 PR')).toBeNull();
    });

    const cmdResolveReq = backend.requests.find(
      (req) =>
        req.method === 'POST' && /^\/v1\/inbox\/[^/]+\/resolve$/.test(req.path),
    );
    expect(cmdResolveReq).toBeDefined();
    expect(cmdResolveReq?.body).toMatchObject({
      kind: 'cmd',
      decision: 'allow',
      decided_via: 'app',
      expected_args_hash: 'sha256:push-pr',
    });
    expect(
      cmdResolveReq?.headers?.['idempotency-key'] ??
        cmdResolveReq?.headers?.['Idempotency-Key'],
    ).toBeTruthy();

    await user.click(screen.getByRole('tab', { name: /已处理/ }));
    expect(await screen.findByText(/已允许执行/)).toBeInTheDocument();
    await user.click(screen.getByRole('tab', { name: /待处理/ }));

    // 2. Choice decision: select second option + add note + Send answer
    expect(screen.getByText('OneBot v11 默认连接模式？')).toBeInTheDocument();
    await user.click(screen.getByLabelText('仅反向 WS'));
    await user.type(
      screen.getByPlaceholderText('补充说明（可选）'),
      '先灰度测试',
    );
    await user.click(screen.getByRole('button', { name: '发送回答' }));
    await waitFor(() => {
      expect(screen.queryByText('OneBot v11 默认连接模式？')).toBeNull();
    });

    // 3. Delivery failure: Retry -> all caught up
    expect(screen.getByText('每日技术早报发送到 QQ 超时')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '重试发送' }));
    expect(await screen.findByText('全部处理完毕')).toBeInTheDocument();

    // Switch to Handled tab -> all 3 receipts visible
    await user.click(screen.getByRole('tab', { name: /已处理 3/ }));
    expect(await screen.findByText(/已允许执行/)).toBeInTheDocument();
    expect(screen.getByText('已回答：仅反向 WS')).toBeInTheDocument();
    expect(screen.getByText('已重新发送')).toBeInTheDocument();
  });

  it('filters and executes keyboard navigation in CommandPaletteDialog', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.addSession({ id: 's-wt5', title: 'wt-5-connectors' });
    getUiState().openDialog('palette');

    renderWithProviders(<CommandPaletteDialog />, {
      shell: createTestShell(backend),
    });

    const input = await screen.findByRole('combobox');
    await user.type(input, '切换到深色');
    expect(
      await screen.findByRole('option', { name: '切换到深色' }),
    ).toBeInTheDocument();

    await user.keyboard('{Enter}');
    expect(getPrefsState().theme).toBe('dark');
    expect(getUiState().dialog).toBeNull();
  });

  it('validates and creates a new Bot from template in NewBotDialog', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    getUiState().openDialog('new-bot');

    renderWithProviders(<NewBotDialog />, {
      shell: createTestShell(backend),
    });

    const createBtn = await screen.findByRole('button', { name: '创建 Bot' });
    // Submitting empty handle shows validation error
    await user.click(createBtn);
    expect(await screen.findByRole('alert')).toHaveTextContent('请填写名称');

    // Duplicate handle error
    const handleInput = screen.getByLabelText('名称');
    await user.type(handleInput, 'dev-lead');
    await user.click(createBtn);
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '这个名称已被使用',
    );

    // Apply Coding template & submit
    await user.click(screen.getByRole('button', { name: '代码开发' }));
    expect(handleInput).toHaveValue('coder');
    await user.click(createBtn);

    await waitFor(() => {
      expect(backend.bots.some((b) => b.handle === 'coder')).toBe(true);
    });
    expect(getUiState().dialog).toBeNull();
    expect(getPrefsState().rightPanel.open).toBe(true);
    expect(getUiState().activeTab).toBe('info');
  });

  it('validates path and creates a project in AddProjectDialog', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    getUiState().openDialog('add-project');

    renderWithProviders(<AddProjectDialog />, {
      shell: createTestShell(backend),
    });

    const addBtn = await screen.findByRole('button', { name: '添加' });
    await user.click(addBtn);
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '请填写项目名称',
    );

    await user.type(screen.getByLabelText('项目名称'), 'ello-desktop');
    const pathInput = screen.getByLabelText('本地路径');
    await user.clear(pathInput);
    await user.type(pathInput, 'bad/relative');
    await user.click(addBtn);
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '路径需要以 ~/ 或 / 开头',
    );

    await user.clear(pathInput);
    await user.type(pathInput, '~/code/ello-desktop');
    await user.click(addBtn);

    await waitFor(() => {
      expect(backend.projects.some((p) => p.name === 'ello-desktop')).toBe(
        true,
      );
    });
    expect(getUiState().dialog).toBeNull();
  });
});
