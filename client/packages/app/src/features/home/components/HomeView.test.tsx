import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { resetBootRestoreGuard } from '../model/boot-restore';

import { AddProjectDialog } from './AddProjectDialog';
import { CommandPaletteDialog } from './CommandPaletteDialog';
import { HomeView } from './HomeView';
import { NewBotDialog } from './NewBotDialog';

import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
import { getWorkbenchState } from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('HomeView (C08) & MissionControl & Workbench Dialogs', () => {
  beforeEach(() => {
    resetBootRestoreGuard();
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setTheme('light');
    getPrefsActions().setRightPanelOpen(false);
    getPrefsActions().setLastActiveRoute(null);
    getOverlaysActions().openDialog(null);
  });

  it('renders clean starting canvas without inbox waterfall, allows switching @Bot, and shows cold-start CTA when empty', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend({
      now: () => new Date('2026-11-23T10:00:00.000Z'),
    });
    renderWithProviders(<HomeView explicitNew />, {
      shell: createTestShell(backend),
    });

    const picker = await screen.findByTestId('home-bot-picker');
    expect(picker).toHaveTextContent('Dev Lead');
    // Zero inbox waterfall on HomeView
    expect(screen.queryByText('推送分支并创建 PR')).toBeNull();
    expect(screen.getByTestId('composer-editor')).toBeInTheDocument();

    await user.click(picker);
    const researcher = await screen.findByRole('menuitem', {
      name: /Researcher/,
    });
    await user.click(researcher);
    expect(screen.getByTestId('home-bot-picker')).toHaveTextContent(
      'Researcher',
    );
  });

  it('disables Composer and renders minimalist skippable 3-step readiness card on 0-bot cold start', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.harnesses = backend.harnesses.map((h) => ({
      ...h,
      healthy: false,
      authenticated: false,
    }));
    renderWithProviders(
      <HomeView explicitNew emptyBotsOverride emptyProjectsOverride />,
      { shell: createTestShell(backend) },
    );

    const card = await screen.findByTestId('home-readiness-card');
    expect(card).toBeInTheDocument();
    expect(
      screen.getByTestId('home-readiness-step-engine'),
    ).toBeInTheDocument();
    expect(
      screen.getByTestId('home-readiness-step-workspace'),
    ).toBeInTheDocument();
    expect(screen.getByTestId('home-readiness-step-bot')).toBeInTheDocument();

    const createBotBtn = screen.getByTestId('home-create-first-bot');
    expect(createBotBtn).toBeInTheDocument();
    expect(screen.getByTestId('composer-editor')).toHaveAttribute(
      'aria-disabled',
      'true',
    );
    expect(
      screen.getByTestId('composer-zero-projects-strip'),
    ).toBeInTheDocument();

    // Per-step skip works for step 1 & step 2
    await user.click(screen.getByTestId('home-readiness-skip-engine'));
    expect(
      screen.queryByTestId('home-readiness-skip-engine'),
    ).not.toBeInTheDocument();
    await user.click(screen.getByTestId('home-readiness-skip-workspace'));
    expect(
      screen.queryByTestId('home-readiness-skip-workspace'),
    ).not.toBeInTheDocument();

    // Step 1 CTA opens Settings -> Engines
    await user.click(screen.getByTestId('home-readiness-open-engines'));
    expect(getOverlaysState().settingsTab).toBe('engines');

    // Step 2 CTA opens Add Project dialog
    await user.click(screen.getByTestId('home-readiness-add-workspace'));
    expect(getOverlaysState().dialog).toBe('add-project');
    getOverlaysActions().openDialog(null);

    // Step 3 also exposes uniform Skip control that cleanly dismisses readiness card
    await user.click(screen.getByTestId('home-readiness-skip-bot'));
    expect(screen.queryByTestId('home-readiness-card')).toBeNull();
    expect(screen.getByTestId('home-create-first-bot')).toBeInTheDocument();
  });

  it('filters and executes keyboard navigation in CommandPaletteDialog', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.addSession({ id: 's-wt5', title: 'wt-5-connectors' });
    getOverlaysActions().openDialog('palette');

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
    expect(getOverlaysState().dialog).toBeNull();
  });

  it('validates and creates a new Bot from template in NewBotDialog', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    getOverlaysActions().openDialog('new-bot');

    renderWithProviders(<NewBotDialog />, {
      shell: createTestShell(backend),
    });

    const createBtn = await screen.findByRole('button', { name: /创建 Bot/ });
    await user.click(createBtn);
    expect(await screen.findByRole('alert')).toHaveTextContent('请填写名称');

    const handleInput = screen.getByLabelText('名称');
    await user.type(handleInput, 'Dev Lead');
    await user.click(createBtn);
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '这个名称已被使用',
    );

    await user.click(screen.getByTestId('new-bot-template-trigger'));
    await user.click(await screen.findByRole('option', { name: '代码开发' }));
    expect(handleInput).toHaveValue('coder');
    await user.click(createBtn);

    await waitFor(() => {
      expect(backend.bots.some((b) => b.name === 'coder')).toBe(true);
    });
    expect(getOverlaysState().dialog).toBeNull();
    expect(getPrefsState().rightPanel.open).toBe(true);
    expect(getWorkbenchState().activeTab).toBe('info');
  });

  it('validates path and creates a project in AddProjectDialog', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    getOverlaysActions().openDialog('add-project');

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
      '路径需为绝对路径（如 /path、C:\\path）或以 ~/ 开头',
    );

    await user.clear(pathInput);
    await user.type(pathInput, '~/code/ello-desktop');
    await user.click(addBtn);

    await waitFor(() => {
      expect(backend.projects.some((p) => p.name === 'ello-desktop')).toBe(
        true,
      );
    });
    expect(getOverlaysState().dialog).toBeNull();
  });

  it('supports switching Windows drives from drive root (parent=null) and via drive switcher in AddProjectDialog', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    const listings: Record<string, import('@/lib/api').DirectoryListing> = {
      '': {
        path: 'C:\\',
        parent: null,
        truncated: false,
        roots: ['C:\\', 'E:\\'],
        entries: [
          {
            name: 'Users',
            path: 'C:\\Users',
            is_git_repo: false,
            is_git_worktree: false,
            readable: true,
          },
        ],
      },
      'C:\\': {
        path: 'C:\\',
        parent: null,
        truncated: false,
        roots: ['C:\\', 'E:\\'],
        entries: [
          {
            name: 'Users',
            path: 'C:\\Users',
            is_git_repo: false,
            is_git_worktree: false,
            readable: true,
          },
        ],
      },
      'E:\\': {
        path: 'E:\\',
        parent: null,
        truncated: false,
        roots: ['C:\\', 'E:\\'],
        entries: [
          {
            name: 'code',
            path: 'E:\\code',
            is_git_repo: false,
            is_git_worktree: false,
            readable: true,
          },
        ],
      },
      'E:\\code': {
        path: 'E:\\code',
        parent: 'E:\\',
        truncated: false,
        roots: ['C:\\', 'E:\\'],
        entries: [
          {
            name: 'ello',
            path: 'E:\\code\\ello',
            is_git_repo: true,
            is_git_worktree: false,
            readable: true,
          },
        ],
      },
    };
    const innerFetch = shell.shellOptions.fetch;
    if (!innerFetch) throw new Error('missing fetch in shellOptions');
    shell.shellOptions.fetch = (input, init) => {
      const url = new URL(
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.href
            : input.url,
      );
      if (url.pathname === '/v1/fs/dirs') {
        const key = url.searchParams.get('path') ?? '';
        const payload = listings[key] ?? listings[''];
        return Promise.resolve(
          new Response(JSON.stringify(payload), {
            status: 200,
            headers: { 'content-type': 'application/json; charset=utf-8' },
          }),
        );
      }
      return innerFetch(input, init);
    };

    getOverlaysActions().openDialog('add-project');
    renderWithProviders(<AddProjectDialog />, { shell });

    // 1. 初始处于 C:\（parent=null），上一级按钮应可点击进入本机盘符列表并切到 E:\
    expect(await screen.findByText('Users')).toBeInTheDocument();
    const upBtn = screen.getByRole('button', { name: '上一级' });
    expect(upBtn).toBeEnabled();
    await user.click(upBtn);

    const driveEBtn = await screen.findByRole('button', { name: 'E:\\' });
    await user.click(driveEBtn);
    expect(await screen.findByText('code')).toBeInTheDocument();

    // 2. 进入 E:\code 并点选 ello，随后点击添加提交 Windows 绝对路径
    const codeBtns = screen.getAllByRole('button', { name: 'code' });
    const enterCodeBtn = codeBtns[1] ?? codeBtns[0];
    if (!enterCodeBtn) throw new Error('expected code directory button');
    await user.click(enterCodeBtn);
    const elloBtns = await screen.findAllByRole('button', { name: /ello/ });
    const selectElloBtn = elloBtns[0];
    if (!selectElloBtn) throw new Error('expected ello directory button');
    await user.click(selectElloBtn);
    expect(screen.getByLabelText('本地路径')).toHaveValue('E:\\code\\ello');
    expect(screen.getByLabelText('项目名称')).toHaveValue('ello');

    // 3. 顶部盘符切换按钮也应存在并展示当前盘符 E:\，且点击下拉可直接切回 C:\
    const switcher = screen.getByTestId('dir-root-switcher');
    expect(switcher).toHaveTextContent('E:\\');
    await user.click(switcher);
    await user.click(await screen.findByRole('menuitem', { name: 'C:\\' }));
    expect(await screen.findByText('Users')).toBeInTheDocument();

    // 4. 提交已选中的 Windows 绝对路径 E:\code\ello 成功创建项目
    await user.click(screen.getByRole('button', { name: '添加' }));
    await waitFor(() => {
      expect(backend.projects.some((p) => p.name === 'ello')).toBe(true);
    });
  });

  it('does not leave orphaned rows or emit duplicate key warnings for Windows junctions sharing the same target path', async () => {
    const user = userEvent.setup();
    const consoleErrorSpy = vi
      .spyOn(console, 'error')
      .mockImplementation(() => {});
    try {
      const backend = new FakeBackend();
      const shell = createTestShell(backend);
      // 模拟 Windows C:\ 下的系统 Junction（Documents and Settings -> C:\Users）与真实目录 Users 返回相同 path
      const listings: Record<string, import('@/lib/api').DirectoryListing> = {
        '': {
          path: 'C:\\',
          parent: null,
          truncated: false,
          roots: ['C:\\', 'E:\\'],
          entries: [
            {
              name: 'Documents and Settings',
              path: 'C:\\Users',
              is_git_repo: false,
              is_git_worktree: false,
              readable: true,
            },
            {
              name: 'Users',
              path: 'C:\\Users',
              is_git_repo: false,
              is_git_worktree: false,
              readable: true,
            },
          ],
        },
        'C:\\': {
          path: 'C:\\',
          parent: null,
          truncated: false,
          roots: ['C:\\', 'E:\\'],
          entries: [
            {
              name: 'Documents and Settings',
              path: 'C:\\Users',
              is_git_repo: false,
              is_git_worktree: false,
              readable: true,
            },
            {
              name: 'Users',
              path: 'C:\\Users',
              is_git_repo: false,
              is_git_worktree: false,
              readable: true,
            },
          ],
        },
        'E:\\': {
          path: 'E:\\',
          parent: null,
          truncated: false,
          roots: ['C:\\', 'E:\\'],
          entries: [
            {
              name: 'code',
              path: 'E:\\code',
              is_git_repo: false,
              is_git_worktree: false,
              readable: true,
            },
          ],
        },
      };
      const innerFetch = shell.shellOptions.fetch;
      if (!innerFetch) throw new Error('missing fetch in shellOptions');
      shell.shellOptions.fetch = (input, init) => {
        const url = new URL(
          typeof input === 'string'
            ? input
            : input instanceof URL
              ? input.href
              : input.url,
        );
        if (url.pathname === '/v1/fs/dirs') {
          const key = url.searchParams.get('path') ?? '';
          const payload = listings[key] ?? listings[''];
          return Promise.resolve(
            new Response(JSON.stringify(payload), {
              status: 200,
              headers: { 'content-type': 'application/json; charset=utf-8' },
            }),
          );
        }
        return innerFetch(input, init);
      };

      getOverlaysActions().openDialog('add-project');
      renderWithProviders(<AddProjectDialog />, { shell });

      // 初始 C:\ 同时渲染 Documents and Settings 与 Users
      expect(
        await screen.findByText('Documents and Settings'),
      ).toBeInTheDocument();
      expect(screen.getByText('Users')).toBeInTheDocument();

      // 1. 点击「上一级」切到本机盘符列表后，不应残留任何 C:\ 条目
      await user.click(screen.getByRole('button', { name: '上一级' }));
      expect(
        await screen.findByRole('button', { name: 'E:\\' }),
      ).toBeInTheDocument();
      expect(screen.queryByText('Documents and Settings')).toBeNull();
      expect(screen.queryByText('Users')).toBeNull();

      // 2. 进入 E:\ 后再通过盘符下拉切回 C:\ 并切到 E:\，同样不残留孤立 DOM 行
      await user.click(screen.getByRole('button', { name: 'E:\\' }));
      expect(await screen.findByText('code')).toBeInTheDocument();
      expect(screen.queryByText('Documents and Settings')).toBeNull();

      await user.click(screen.getByTestId('dir-root-switcher'));
      await user.click(await screen.findByRole('menuitem', { name: 'C:\\' }));
      expect(
        await screen.findByText('Documents and Settings'),
      ).toBeInTheDocument();

      await user.click(screen.getByTestId('dir-root-switcher'));
      await user.click(await screen.findByRole('menuitem', { name: 'E:\\' }));
      expect(await screen.findByText('code')).toBeInTheDocument();
      expect(screen.queryByText('Documents and Settings')).toBeNull();
      expect(screen.queryByText('Users')).toBeNull();

      // 全程不应触发 React duplicate key 告警
      const duplicateKeyCalls = consoleErrorSpy.mock.calls.filter((args) =>
        args.some(
          (arg) =>
            typeof arg === 'string' && /same key|duplicate key/i.test(arg),
        ),
      );
      expect(duplicateKeyCalls).toEqual([]);
    } finally {
      consoleErrorSpy.mockRestore();
    }
  });
});
