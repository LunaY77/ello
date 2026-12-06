import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { CodeBrowserPanel } from './CodeBrowserPanel';
import { CodeTreeDrawer } from './CodeTreeDrawer';
import { WorkspaceDiffPanel } from './WorkspaceDiffPanel';

import type { TreeNode } from '@/lib/api';
import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_WORKTREE_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

const SAMPLE_FILE = 'python/ello/agents/__init__.py';

function resetStores() {
  getPrefsState().setLocale('zh-CN');
  getUiState().setCodeTreeOpen(false);
  getUiState().setCodeFlash(null);
  getUiState().clearComposerChips('s-acl', false);
  getUiState().clearComposerChips('__new__', false);
}

describe('CodeBrowserPanel', () => {
  beforeEach(() => {
    resetStores();
  });

  it('renders breadcrumb, syntax tokens, and supports free drag-selection to quote lines', async () => {
    const user = userEvent.setup();
    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
      />,
    );

    const region = await screen.findByRole('region', { name: '__init__.py' });
    await waitFor(() => {
      expect(region.querySelector('.code-line[data-line="14"]')).not.toBeNull();
    });

    // Breadcrumb segments
    expect(screen.getByText('__init__.py')).toBeInTheDocument();

    const line14 = region.querySelector('.code-line[data-line="14"]');
    const line18 = region.querySelector('.code-line[data-line="18"]');
    if (!line14 || !line18) throw new Error('missing expected code lines');

    // Drag-select L14 -> L18
    fireEvent.pointerDown(line14, { button: 0 });
    fireEvent.pointerEnter(line18);
    fireEvent.pointerUp(window);

    // Floating glass pill appears with Comment & Quote (no printed shortcuts)
    const toolbar = await screen.findByRole('toolbar', { name: 'L14-18' });
    expect(toolbar.querySelector('kbd')).toBeNull();
    const quoteBtn = within(toolbar).getByRole('button', { name: '引用' });
    expect(quoteBtn.textContent).toBe('引用');

    await user.click(quoteBtn);

    const chips = getUiState().composerChips['s-acl'] ?? [];
    expect(chips).toContainEqual({
      id: `file:${SAMPLE_FILE}#L14-18`,
      type: 'file',
      label: '@__init__.py#L14-18',
    });
  });

  it('supports Shift+Click extension and single-line toggle clear', async () => {
    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
      />,
    );

    const region = await screen.findByRole('region', { name: '__init__.py' });
    await waitFor(() => {
      expect(region.querySelector('.code-line[data-line="10"]')).not.toBeNull();
    });

    const line10 = region.querySelector('.code-line[data-line="10"]');
    const line13 = region.querySelector('.code-line[data-line="13"]');
    if (!line10 || !line13) throw new Error('missing code lines');

    fireEvent.pointerDown(line10, { button: 0 });
    fireEvent.pointerUp(window);
    expect(screen.getByRole('toolbar', { name: 'L10' })).toBeInTheDocument();

    // Shift+Click extends selection to L10-13
    fireEvent.pointerDown(line13, { button: 0, shiftKey: true });
    expect(screen.getByRole('toolbar', { name: 'L10-13' })).toBeInTheDocument();

    // Click single line again to select L10, then click L10 again to clear
    fireEvent.pointerDown(line10, { button: 0 });
    fireEvent.pointerUp(window);
    expect(screen.getByRole('toolbar', { name: 'L10' })).toBeInTheDocument();

    fireEvent.pointerDown(line10, { button: 0 });
    expect(screen.queryByRole('toolbar')).toBeNull();
  });

  it('adds and deletes inline code comments and persists to backend', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
      />,
      { shell: createTestShell(backend) },
    );

    const region = await screen.findByRole('region', { name: '__init__.py' });
    await waitFor(() => {
      expect(region.querySelector('.code-line[data-line="20"]')).not.toBeNull();
    });

    // Seeded comment for s-acl exists at L44-48
    expect(await screen.findByText(/这里改成显式白名单后/)).toBeInTheDocument();

    const line20 = region.querySelector('.code-line[data-line="20"]');
    const line22 = region.querySelector('.code-line[data-line="22"]');
    if (!line20 || !line22) throw new Error('missing lines 20-22');

    fireEvent.pointerDown(line20, { button: 0 });
    fireEvent.pointerEnter(line22);
    fireEvent.pointerUp(window);

    await user.click(screen.getByRole('button', { name: '批注' }));
    const editor = screen.getByPlaceholderText('写下批注…');
    await user.type(editor, '请确认这里的异常处理');
    await user.click(screen.getByRole('button', { name: '保存' }));

    expect(await screen.findByText('请确认这里的异常处理')).toBeInTheDocument();
    expect(
      backend.codeComments.some(
        (c) => c.body === '请确认这里的异常处理' && c.start_line === 20,
      ),
    ).toBe(true);
    expect(getUiState().composerChips['s-acl'] ?? []).toContainEqual({
      id: `note:${SAMPLE_FILE}#L20-22`,
      type: 'note',
      label: '__init__.py#L20-22',
    });

    // Delete the newly created comment
    const createdText = screen.getByText('请确认这里的异常处理');
    const createdCard = createdText.closest('[data-note-id]');
    if (!(createdCard instanceof HTMLElement)) {
      throw new Error('missing created comment card');
    }
    await user.click(
      within(createdCard).getByRole('button', { name: '移除批注' }),
    );

    await waitFor(() => {
      expect(screen.queryByText('请确认这里的异常处理')).toBeNull();
    });
  });

  it('toggles right file tree drawer and switches file tab on click', async () => {
    const user = userEvent.setup();
    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
      />,
    );

    await screen.findByRole('region', { name: '__init__.py' });
    expect(screen.queryByRole('navigation', { name: '工作区' })).toBeNull();

    await user.click(screen.getByRole('button', { name: '目录树' }));
    const treeNav = await screen.findByRole('navigation', { name: '工作区' });
    await user.click(
      within(treeNav).getByRole('button', { name: /permissions\.py/ }),
    );

    expect(getUiState().activeTab).toBe(
      'file:python/ello/agents/permissions.py',
    );
  });

  it('flashes lines when codeFlash targets the current file', async () => {
    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
      />,
    );

    const region = await screen.findByRole('region', { name: '__init__.py' });
    await waitFor(() => {
      expect(region.querySelector('.code-line[data-line="44"]')).not.toBeNull();
    });

    act(() => {
      getUiState().setCodeFlash({ file: SAMPLE_FILE, start: 44, end: 46 });
    });

    await waitFor(() => {
      expect(
        region
          .querySelector('.code-line[data-line="44"]')
          ?.getAttribute('data-flashing'),
      ).toBe('true');
    });
    expect(getUiState().codeFlash).toBeNull();
  });

  it('renders quiet empty state with Bind working directory action when worktreeId is null (no wrong-repo fallback)', async () => {
    const user = userEvent.setup();
    const onBind = vi.fn();
    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-unbound"
        worktreeId={null}
        onBindWorktree={onBind}
      />,
    );

    expect(screen.getByTestId('code-browser-unbound')).toBeInTheDocument();
    expect(screen.getByText('当前会话未绑定工作目录')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '绑定工作目录' }));
    expect(onBind).toHaveBeenCalledTimes(1);
  });

  it('supports >5-level deep tree indentation, 24px rows, and monochrome M/A/D badges in CodeTreeDrawer', () => {
    const deepTree: TreeNode[] = [
      {
        name: 'l0',
        path: 'l0',
        kind: 'dir',
        has_children: true,
        ignored: false,
        children: [
          {
            name: 'l1',
            path: 'l0/l1',
            kind: 'dir',
            has_children: true,
            ignored: false,
            children: [
              {
                name: 'l2',
                path: 'l0/l1/l2',
                kind: 'dir',
                has_children: true,
                ignored: false,
                children: [
                  {
                    name: 'l3',
                    path: 'l0/l1/l2/l3',
                    kind: 'dir',
                    has_children: true,
                    ignored: false,
                    children: [
                      {
                        name: 'l4',
                        path: 'l0/l1/l2/l3/l4',
                        kind: 'dir',
                        has_children: true,
                        ignored: false,
                        children: [
                          {
                            name: 'l5',
                            path: 'l0/l1/l2/l3/l4/l5',
                            kind: 'dir',
                            has_children: true,
                            ignored: false,
                            children: [
                              {
                                name: 'deep.ts',
                                path: 'l0/l1/l2/l3/l4/l5/deep.ts',
                                kind: 'file',
                                has_children: false,
                                ignored: false,
                              },
                            ],
                          },
                        ],
                      },
                    ],
                  },
                ],
              },
            ],
          },
        ],
      },
    ];

    renderWithProviders(
      <CodeTreeDrawer
        worktreeId={SEED_WORKTREE_IDS.elloMain}
        tree={deepTree}
        fileStatuses={new Map([['l0/l1/l2/l3/l4/l5/deep.ts', 'A']])}
        activeFile="l0/l1/l2/l3/l4/l5/deep.ts"
        onSelectFile={() => {}}
      />,
    );

    const deepBtn = screen.getByRole('button', { name: /deep\.ts/ });
    // Depth 6 -> 8 + 6 * 12 = 80px
    expect(deepBtn).toHaveStyle({ paddingLeft: '80px' });
    expect(deepBtn).toHaveAttribute('title', 'l0/l1/l2/l3/l4/l5/deep.ts');
    expect(deepBtn.className).toContain('h-6');
    expect(within(deepBtn).getByText('A')).toHaveAttribute(
      'data-git-status',
      'A',
    );
  });
});

describe('WorkspaceDiffPanel', () => {
  beforeEach(() => {
    resetStores();
  });

  it('renders diff summary, collapses file blocks, attaches review notes, and sends to chat', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      title: 'Diff test',
      worktree_id: SEED_WORKTREE_IDS.elloMain,
    });

    renderWithProviders(<WorkspaceDiffPanel sessionId={session.id} />, {
      shell: createTestShell(backend),
    });

    expect(await screen.findByText('2 个文件')).toBeInTheDocument();
    expect(screen.getByText('+10')).toBeInTheDocument();
    expect(screen.getByText('-3')).toBeInTheDocument();

    // Attach a review note to a diff line
    const addNoteBtn = screen.getByRole('button', {
      name: '添加评审意见 L47',
    });
    await user.click(addNoteBtn);
    const noteInput = screen.getByPlaceholderText('写下评审意见…');
    await user.type(noteInput, '建议补充空值检查');
    await user.click(screen.getByRole('button', { name: '保存' }));

    expect(await screen.findByText('建议补充空值检查')).toBeInTheDocument();
    expect(screen.getByText('条评审意见')).toBeInTheDocument();

    // Send review notes to active session
    await user.click(screen.getByRole('button', { name: '发送到对话' }));

    await waitFor(() => {
      expect(screen.queryByText('条评审意见')).toBeNull();
    });

    await waitFor(() => {
      const records = backend.recordsOf(session.id);
      expect(
        records.some(
          (rec) =>
            rec.kind === 'item' &&
            JSON.stringify(rec.data).includes('建议补充空值检查'),
        ),
      ).toBe(true);
    });
  });
});
