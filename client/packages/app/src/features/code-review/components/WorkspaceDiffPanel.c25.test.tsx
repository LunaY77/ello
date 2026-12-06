import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { WorkspaceDiffPanel } from './WorkspaceDiffPanel';

import type { DiffFileEntry } from '@/lib/api';
import { getPrefsState } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_WORKTREE_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

const TWO_HUNK_DIFF: DiffFileEntry[] = [
  {
    path: 'src/engine/diff_panel.ts',
    old_path: null,
    status: 'modified',
    is_binary: false,
    truncated: false,
    added: 4,
    deleted: 1,
    hunks: [
      {
        header: '@@ -10,3 +10,5 @@ function firstHunk()',
        old_start: 10,
        old_count: 3,
        new_start: 10,
        new_count: 5,
        lines: [
          { kind: 'ctx', old_line: 10, new_line: 10, text: 'const a = 1;' },
          { kind: 'add', old_line: null, new_line: 11, text: 'const b = 2;' },
        ],
      },
      {
        header: '@@ -10240,2 +10242,3 @@ function secondHunk()',
        old_start: 10240,
        old_count: 2,
        new_start: 10242,
        new_count: 3,
        lines: [
          { kind: 'del', old_line: 10240, new_line: null, text: 'oldLine();' },
          { kind: 'add', old_line: null, new_line: 10242, text: 'newLine();' },
        ],
      },
    ],
  },
];

describe('C25 WorkspaceDiffPanel MVP', () => {
  beforeEach(() => {
    getPrefsState().setLocale('zh-CN');
  });

  it('renders quiet unbound empty state without falling back to bootstrapWorktrees[0]', async () => {
    const user = userEvent.setup();
    const onBindWorktree = vi.fn();
    const backend = new FakeBackend();
    const session = backend.addSession({
      title: 'Unbound session',
      worktree_id: null,
    });

    const { container } = renderWithProviders(
      <WorkspaceDiffPanel
        sessionId={session.id}
        onBindWorktree={onBindWorktree}
      />,
      { shell: createTestShell(backend) },
    );

    expect(await screen.findByTestId('diff-panel-unbound')).toBeInTheDocument();
    expect(screen.getByText('当前会话未绑定工作目录')).toBeInTheDocument();
    expect(container.querySelectorAll('select')).toHaveLength(0);

    await user.click(screen.getByRole('button', { name: '绑定工作目录' }));
    expect(onBindWorktree).toHaveBeenCalledTimes(1);
  });

  it('has zero native <select> elements and computes dynamic ch gutter for 10000+ line numbers', () => {
    const { container } = renderWithProviders(
      <WorkspaceDiffPanel
        sessionId={null}
        worktreeId={SEED_WORKTREE_IDS.elloMain}
        diffsOverride={TWO_HUNK_DIFF}
      />,
    );

    expect(container.querySelectorAll('select')).toHaveLength(0);
    const stacked = container.querySelector('[data-diff-layout="stacked"]');
    expect(stacked).toHaveAttribute('data-gutter-ch', '5');
  });

  it('opens Discard confirmation dialog focused on Cancel by default and discards on confirm', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      title: 'Discard confirm test',
      worktree_id: SEED_WORKTREE_IDS.elloMain,
    });

    renderWithProviders(<WorkspaceDiffPanel sessionId={session.id} />, {
      shell: createTestShell(backend),
    });

    await screen.findByText('2 个文件');
    const firstPath = backend.diffs[0]?.path;
    if (!firstPath) throw new Error('expected seed diff');

    await user.click(
      screen.getByRole('button', { name: `丢弃 ${firstPath} 的更改` }),
    );

    const dialog = await screen.findByRole('dialog');
    const cancelBtn = within(dialog).getByRole('button', { name: '取消' });
    await waitFor(() => {
      expect(document.activeElement).toBe(cancelBtn);
    });

    await user.click(within(dialog).getByRole('button', { name: '丢弃更改' }));
    await waitFor(() => {
      expect(screen.getByText('1 个文件')).toBeInTheDocument();
    });
  });

  it('jumps hunks with scoped n/p keys and ignores n/p when typing in commit input', async () => {
    const user = userEvent.setup();
    const { container } = renderWithProviders(
      <WorkspaceDiffPanel
        sessionId={null}
        worktreeId={SEED_WORKTREE_IDS.elloMain}
        diffsOverride={TWO_HUNK_DIFF}
      />,
    );

    const panel = screen.getByTestId('workspace-diff-panel');
    panel.focus();

    await user.keyboard('n');
    expect(
      container.querySelector(
        '[data-diff-hunk="src/engine/diff_panel.ts::hunk:0"][data-active-hunk="true"]',
      ),
    ).not.toBeNull();

    await user.keyboard('n');
    expect(
      container.querySelector(
        '[data-diff-hunk="src/engine/diff_panel.ts::hunk:1"][data-active-hunk="true"]',
      ),
    ).not.toBeNull();

    await user.keyboard('p');
    expect(
      container.querySelector(
        '[data-diff-hunk="src/engine/diff_panel.ts::hunk:0"][data-active-hunk="true"]',
      ),
    ).not.toBeNull();

    // Typing n/p inside commit input must NOT jump hunks
    const commitInput = screen.getByLabelText('提交暂存变更');
    await user.click(commitInput);
    await user.type(commitInput, 'np');
    expect(commitInput).toHaveValue('np');
    expect(
      container.querySelector(
        '[data-diff-hunk="src/engine/diff_panel.ts::hunk:0"][data-active-hunk="true"]',
      ),
    ).not.toBeNull();
  });

  it('preserves commit draft and displays inline error banner on 409 RUN_ACTIVE or merge conflict', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      title: 'Commit conflict test',
      worktree_id: SEED_WORKTREE_IDS.elloMain,
    });
    backend.failNext(
      (req) => req.method === 'POST' && req.path.endsWith('/git/commit'),
      {
        status: 409,
        code: 'RUN_ACTIVE',
        message: '409 RUN_ACTIVE: merge conflict detected while run is active',
      },
    );

    renderWithProviders(<WorkspaceDiffPanel sessionId={session.id} />, {
      shell: createTestShell(backend),
    });

    await screen.findByText('2 个文件');

    const footer = screen.getByTestId('diff-commit-footer');
    const stageAllCheckbox = within(footer).getByRole('checkbox', {
      name: '提交时暂存全部',
    });
    const commitInput = within(footer).getByLabelText('提交暂存变更');
    const commitBtn = within(footer).getByRole('button', { name: '提交' });

    // Disabled when nothing staged and stage-all unchecked
    await user.type(commitInput, 'feat(diff): keep draft on 409');
    expect(commitBtn).toBeDisabled();

    await user.click(stageAllCheckbox);
    expect(commitBtn).toBeEnabled();

    await user.click(commitBtn);

    const errBanner = await screen.findByTestId('diff-commit-error');
    expect(errBanner).toHaveTextContent(/RUN_ACTIVE|merge conflict/i);
    // Draft MUST be preserved untouched
    expect(commitInput).toHaveValue('feat(diff): keep draft on 409');
    expect(
      within(errBanner).getByRole('button', { name: '重试' }),
    ).toBeInTheDocument();
  });

  it('isolates Split diff left/right columns with overflow-hidden inside a unified w-max grid and suppresses counts/commit bar on load error', () => {
    const { container, unmount } = renderWithProviders(
      <WorkspaceDiffPanel
        sessionId={null}
        worktreeId={SEED_WORKTREE_IDS.elloMain}
        initialViewMode="split"
        diffsOverride={TWO_HUNK_DIFF}
      />,
    );

    const splitOuter = container.querySelector('[data-diff-layout="split"]');
    expect(splitOuter).toHaveClass('overflow-x-auto');
    expect(splitOuter).toHaveAttribute('data-gutter-ch', '5');

    const splitGrid = container.querySelector('[data-diff-split-grid="true"]');
    expect(splitGrid).not.toBeNull();
    expect(splitGrid).toHaveClass('grid', 'w-max', 'min-w-full');

    const hunks = container.querySelectorAll('[data-diff-hunk]');
    expect(hunks.length).toBe(2);
    for (const hunk of hunks) {
      expect(hunk).toHaveClass('col-span-2', 'whitespace-nowrap');
    }

    const leftCells = container.querySelectorAll(
      '[data-diff-split-col="left"]',
    );
    const rightCells = container.querySelectorAll(
      '[data-diff-split-col="right"]',
    );
    expect(leftCells.length).toBeGreaterThan(0);
    expect(leftCells.length).toBe(rightCells.length);
    for (const cell of [...leftCells, ...rightCells]) {
      expect(cell).toHaveClass('overflow-hidden');
    }

    unmount();

    // Error state suppresses stale top counts & bottom commit footer
    renderWithProviders(
      <WorkspaceDiffPanel
        sessionId={null}
        worktreeId={SEED_WORKTREE_IDS.elloMain}
        errorOverride="git diff exited with status 128"
      />,
    );
    expect(screen.queryByTestId('diff-commit-footer')).toBeNull();
    expect(screen.queryByText(/个文件/)).toBeNull();
  });
});
