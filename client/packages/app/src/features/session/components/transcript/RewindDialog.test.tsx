import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { buildSteps } from '../../model/steps';

import { RewindDialog } from './RewindDialog';
import { RewindRestoreBanner } from './RewindRestoreBanner';
import {
  countDiscardedAfter,
  detectFileChangesAfter,
  restoreRewindById,
} from './transcript-rewind';

import { demoRecords, RecordBuilder } from '@/testing/record-builder';
import { renderWithProviders } from '@/testing/RenderWithProviders';

describe('RewindDialog & RewindRestoreBanner (FE-P0-6 / D4)', () => {
  it('defaults keyboard focus to Cancel and disables Revert files too with clear explanation when hasFileChangesAfter is false', async () => {
    const onConfirm = vi.fn();
    renderWithProviders(
      <RewindDialog
        open
        onOpenChange={vi.fn()}
        messageText="解释一下 WAL 锁机制"
        discardedCount={2}
        hasFileChangesAfter={false}
        onConfirm={onConfirm}
      />,
    );

    const cancelBtn = await screen.findByRole('button', { name: '取消' });
    await waitFor(() => {
      expect(cancelBtn).toHaveFocus();
    });

    const revertFilesBtn = screen.getByRole('button', { name: '同时还原文件' });
    expect(revertFilesBtn).toBeDisabled();
    expect(
      screen.getByText('此节点之后没有磁盘文件改动，无需还原文件。'),
    ).toBeInTheDocument();

    const keepBtn = screen.getByRole('button', { name: '回退并保留文件改动' });
    expect(keepBtn).toBeEnabled();

    const user = userEvent.setup();
    await user.click(keepBtn);
    expect(onConfirm).toHaveBeenCalledWith(false);
  });

  it('enables Revert files too when hasFileChangesAfter is true and calls onConfirm(true)', async () => {
    const onConfirm = vi.fn();
    renderWithProviders(
      <RewindDialog
        open
        onOpenChange={vi.fn()}
        messageText="重构 permissions.py"
        attachmentCount={2}
        discardedCount={3}
        hasFileChangesAfter
        onConfirm={onConfirm}
      />,
    );

    expect(screen.getByText('附带 2 个附件')).toBeInTheDocument();
    const revertFilesBtn = screen.getByRole('button', { name: '同时还原文件' });
    expect(revertFilesBtn).toBeEnabled();

    const user = userEvent.setup();
    await user.click(revertFilesBtn);
    expect(onConfirm).toHaveBeenCalledWith(true);
  });

  it('detects file changes after an owner step accurately', () => {
    const withEdit = buildSteps(demoRecords()).steps;
    const ownerWithEdit = withEdit.find((s) => s.kind === 'owner');
    expect(ownerWithEdit).toBeDefined();
    if (ownerWithEdit) {
      expect(detectFileChangesAfter(withEdit, ownerWithEdit.key)).toBe(true);
      expect(countDiscardedAfter(withEdit, ownerWithEdit.key)).toBeGreaterThan(
        0,
      );
    }

    const readOnly = buildSteps(
      new RecordBuilder()
        .runStarted()
        .owner('只读查询', 1)
        .call('r1', 'read', { file_path: 'README.md' })
        .result('r1', 'ok', {
          path: 'README.md',
          start_line: 1,
          num_lines: 10,
          total_lines: 10,
        })
        .text('读完了。')
        .runEnded()
        .build(),
    ).steps;
    const ownerReadOnly = readOnly.find((s) => s.kind === 'owner');
    expect(ownerReadOnly).toBeDefined();
    if (ownerReadOnly) {
      expect(detectFileChangesAfter(readOnly, ownerReadOnly.key)).toBe(false);
    }
  });

  it('Restore banner passes ONLY rewind_id (no records array) to server restore transport', async () => {
    const onRestore = vi.fn();
    const onDismiss = vi.fn();
    renderWithProviders(
      <RewindRestoreBanner
        receipt={{
          rewindId: 'rw_server_42',
          sessionId: 's-demo',
          discardedCount: 3,
          diskChangesKept: true,
          rewoundAt: '2026-12-01T08:00:00.000Z',
          targetExcerpt: '原始提问',
        }}
        onRestore={onRestore}
        onDismiss={onDismiss}
      />,
    );

    const user = userEvent.setup();
    await user.click(screen.getByRole('button', { name: '恢复对话' }));
    expect(onRestore).toHaveBeenCalledWith('rw_server_42');

    // Verify transport contract receives strictly { rewind_id } and never a records array
    const restoreRewind = vi.fn().mockResolvedValue({
      restored: true,
      session_id: 's-demo',
      rewind_id: 'rw_server_42',
      revision: 2,
    });
    await restoreRewindById(
      { api: { restoreRewind } } as unknown as Parameters<
        typeof restoreRewindById
      >[0],
      's-demo',
      'rw_server_42',
    );
    expect(restoreRewind).toHaveBeenCalledWith('s-demo', {
      rewind_id: 'rw_server_42',
    });
  });

  it('displays scope boundary notice clarifying cross-bot tasks and work items are not reverted', () => {
    renderWithProviders(
      <RewindDialog
        open
        onOpenChange={() => undefined}
        messageText="测试回退消息"
        discardedCount={2}
        hasFileChangesAfter={false}
        onConfirm={() => undefined}
      />,
    );
    expect(screen.getByTestId('rewind-scope-boundary-hint')).toHaveTextContent(
      /不会撤销已发出的跨 Bot 任务或已创建的工作项/,
    );
  });
});
