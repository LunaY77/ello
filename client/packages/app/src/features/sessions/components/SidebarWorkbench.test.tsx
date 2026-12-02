import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { useWorkbenchWorktreesStore } from '../model/workbench-worktrees';

import { Sidebar } from './Sidebar';

import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('Sidebar workbench v2: deduplication, worktrees, Hand to bot, D6 delete', () => {
  beforeEach(() => {
    useWorkbenchWorktreesStore.getState().reset();
    getPrefsState().setLocale('zh-CN');
    getPrefsState().setTheme('light');
    getUiState().openDialog(null);
  });

  it('deduplicates bot-owned worktrees when Hide bot workspaces is ON by default, and shows them when OFF', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    const botsSec = await screen.findByRole('region', { name: 'Bots' });
    const projectsSec = screen.getByRole('region', { name: '项目' });

    // Bot-owned worktree appears under @dev-lead, NOT under project ello by default
    expect(within(botsSec).getByText('Connectors daemon')).toBeInTheDocument();
    expect(within(projectsSec).queryByText('Connectors daemon')).toBeNull();
    // User-owned worktree appears under project ello
    expect(
      within(projectsSec).getByText('DAG v4 latency eval'),
    ).toBeInTheDocument();

    // Turn OFF Hide bot workspaces -> Connectors daemon now also appears under project ello
    await user.click(within(projectsSec).getByRole('button', { name: '筛选' }));
    const hideToggle = await screen.findByRole('menuitemcheckbox', {
      name: '隐藏 Bot 工作区',
    });
    expect(hideToggle).toHaveAttribute('aria-checked', 'true');
    await user.click(hideToggle);

    expect(
      await within(projectsSec).findByText('Connectors daemon'),
    ).toBeInTheDocument();
  });

  it('creates coordinated multi-repo worktrees and supports Edit Details, Sleep, and Live Ports pill', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    const projectsSec = await screen.findByRole('region', { name: '项目' });
    await within(projectsSec).findByText('DAG v4 latency eval');

    // Open Create worktree multi-repo picker for ello (auto-discovered nested repos)
    await user.click(
      within(projectsSec).getByRole('button', { name: '新建工作树… ello' }),
    );
    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText('ello-bench')).toBeInTheDocument();
    expect(within(dialog).getByText('integrations/magpie')).toBeInTheDocument();

    // Select second nested repo alongside root
    await user.click(
      within(dialog).getByRole('checkbox', { name: /ello-bench/ }),
    );
    await user.type(within(dialog).getByLabelText('工作树名称'), 'sync-pty');
    await user.click(within(dialog).getByRole('button', { name: '创建' }));

    await waitFor(() => {
      expect(
        useWorkbenchWorktreesStore
          .getState()
          .worktrees.filter((wt) => wt.name === 'sync-pty'),
      ).toHaveLength(2);
    });

    // Live Ports pill opens localhost port popover
    const portsBtn = within(projectsSec).getByRole('button', {
      name: /DAG v4 latency eval · 活跃端口 1/,
    });
    await user.click(portsBtn);
    expect(await screen.findByText(':3000')).toBeInTheDocument();

    // Edit Details & Sleep via worktree action menu
    await user.click(
      within(projectsSec).getByRole('button', {
        name: 'DAG v4 latency eval · 工作树操作',
      }),
    );
    await user.click(
      await screen.findByRole('menuitem', { name: '编辑详情…' }),
    );
    const editDialog = await screen.findByRole('dialog');
    const nameInput = within(editDialog).getByLabelText('展示名称');
    await user.clear(nameInput);
    await user.type(nameInput, 'DAG v4 benchmark');
    await user.type(
      within(editDialog).getByLabelText('关联 PR（可选）'),
      '205',
    );
    await user.click(within(editDialog).getByRole('button', { name: '保存' }));

    expect(
      await within(projectsSec).findByText('DAG v4 benchmark'),
    ).toBeInTheDocument();

    // Put worktree to sleep -> releases ports
    await user.click(
      within(projectsSec).getByRole('button', {
        name: 'DAG v4 benchmark · 工作树操作',
      }),
    );
    await user.click(
      await screen.findByRole('menuitem', { name: '休眠工作树' }),
    );
    await waitFor(() => {
      const updated = useWorkbenchWorktreesStore
        .getState()
        .worktrees.find((wt) => wt.id === 'wt-bench-eval');
      expect(updated?.sleeping).toBe(true);
      expect(updated?.livePorts).toEqual([]);
    });
  });

  it('hands worktree to a bot without interrupting agent and deduplicates immediately', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    const projectsSec = await screen.findByRole('region', { name: '项目' });
    await within(projectsSec).findByText('DAG v4 latency eval');

    await user.click(
      within(projectsSec).getByRole('button', {
        name: 'DAG v4 latency eval · 工作树操作',
      }),
    );
    await user.click(
      await screen.findByRole('menuitem', { name: '移交给 Bot…' }),
    );

    const dialog = await screen.findByRole('dialog');
    expect(
      within(dialog).getByText(/运行中的 Agent 不会中断/),
    ).toBeInTheDocument();

    await user.click(
      within(dialog).getByRole('radio', { name: /@researcher/ }),
    );
    const note = within(dialog).getByLabelText('交接说明（可选）');
    await user.type(note, '跑完基准后总结延迟分布');
    await user.click(within(dialog).getByRole('button', { name: /确认移交/ }));

    await waitFor(() => {
      expect(within(projectsSec).queryByText('DAG v4 latency eval')).toBeNull();
    });
    const handed = useWorkbenchWorktreesStore
      .getState()
      .worktrees.find((wt) => wt.id === 'wt-bench-eval');
    expect(handed?.ownerBotId).toBe('researcher');
  });

  it('supports Bot 7-action context menu (Pause, decoupled Mute, D6 Archive) and Hide paused bots filter', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<Sidebar />, {
      shell: createTestShell(backend),
    });

    const botsSec = await screen.findByRole('region', { name: 'Bots' });
    const qaRow = await within(botsSec).findByText('@qa-watch');
    expect(qaRow).toBeInTheDocument();

    // Hide paused bots hides @qa-watch (seeded paused=true)
    await user.click(
      within(botsSec).getByRole('button', { name: 'Bot 筛选选项' }),
    );
    await user.click(
      await screen.findByRole('menuitemcheckbox', { name: '隐藏已暂停 Bot' }),
    );
    await waitFor(() => {
      expect(within(botsSec).queryByText('@qa-watch')).toBeNull();
    });

    // Right-click @dev-lead -> 7 actions incl. Pause bot & decoupled Mute & Delete bot
    const devLeadRow = within(botsSec).getByText('@dev-lead');
    fireEvent.contextMenu(devLeadRow);

    const menu = await screen.findByRole('menu');
    expect(
      within(menu).getByRole('menuitem', { name: 'Bot 设置…' }),
    ).toBeInTheDocument();
    expect(
      within(menu).getByRole('menuitem', { name: '暂停 Bot' }),
    ).toBeInTheDocument();
    expect(
      within(menu).getByRole('menuitemcheckbox', { name: '静音通知' }),
    ).toBeInTheDocument();
    expect(
      within(menu).getByRole('menuitem', { name: '移交给 Bot…' }),
    ).toBeInTheDocument();
    expect(
      within(menu).getByRole('menuitem', { name: '复制路径' }),
    ).toBeInTheDocument();
    expect(
      within(menu).getByRole('menuitem', { name: '标为未读' }),
    ).toBeInTheDocument();
    expect(
      within(menu).getByRole('menuitem', { name: '删除 Bot…' }),
    ).toBeInTheDocument();

    // Trigger Delete bot… -> D6 Step 1 defaults to Archive / Deactivate (Recommended)
    await user.click(within(menu).getByRole('menuitem', { name: '删除 Bot…' }));
    const deleteDialog = await screen.findByRole('dialog');
    expect(
      within(deleteDialog).getByRole('radio', { name: /停用归档（推荐）/ }),
    ).toBeChecked();
    await user.click(
      within(deleteDialog).getByRole('button', { name: '下一步' }),
    );
    await user.click(
      within(deleteDialog).getByRole('button', { name: '确认停用归档' }),
    );

    await waitFor(() => {
      const updatedBot = backend.workbench.bots.find(
        (b) => b.id === 'dev-lead',
      );
      expect(updatedBot?.enabled).toBe(false);
      expect(
        useWorkbenchWorktreesStore.getState().botExtras['dev-lead']?.archived,
      ).toBe(true);
    });
  });
});
