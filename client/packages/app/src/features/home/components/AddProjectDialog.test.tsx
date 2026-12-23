import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { AddProjectDialog } from './AddProjectDialog';

import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('AddProjectDialog', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setTheme('light');
    getOverlaysActions().openDialog(null);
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

    expect(await screen.findByText('Users')).toBeInTheDocument();
    const upBtn = screen.getByRole('button', { name: '上一级' });
    expect(upBtn).toBeEnabled();
    await user.click(upBtn);

    const driveEBtn = await screen.findByRole('button', { name: 'E:\\' });
    await user.click(driveEBtn);
    expect(await screen.findByText('code')).toBeInTheDocument();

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

    const switcher = screen.getByTestId('dir-root-switcher');
    expect(switcher).toHaveTextContent('E:\\');
    await user.click(switcher);
    await user.click(await screen.findByRole('menuitem', { name: 'C:\\' }));
    expect(await screen.findByText('Users')).toBeInTheDocument();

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

      expect(
        await screen.findByText('Documents and Settings'),
      ).toBeInTheDocument();
      expect(screen.getByText('Users')).toBeInTheDocument();

      await user.click(screen.getByRole('button', { name: '上一级' }));
      expect(
        await screen.findByRole('button', { name: 'E:\\' }),
      ).toBeInTheDocument();
      expect(screen.queryByText('Documents and Settings')).toBeNull();
      expect(screen.queryByText('Users')).toBeNull();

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
