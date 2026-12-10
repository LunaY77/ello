import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { describe, expect, it, vi } from 'vitest';

import { MemoryTidyReceipt } from './MemoryTidyReceipt';
import {
  defaultMemoryTidyForBot,
  type MemoryTidyRun,
} from './transcript-state';

import { getPrefsActions } from '@/store/prefs';
import { renderWithProviders } from '@/testing/RenderWithProviders';

describe('MemoryTidyReceipt (FE-P0-9)', () => {
  it('opens auditable modal from frameless receipt, displays structured diff, and triggers undo with index_only or full scope', async () => {
    const run = defaultMemoryTidyForBot('dev-lead');
    const onUndo = vi.fn();
    const user = userEvent.setup();
    const { container } = renderWithProviders(
      <MemoryTidyReceipt run={run} onUndo={onUndo} />,
    );

    const receiptBtn = screen.getByRole('button', {
      name: /已整理记忆 · 查看 3 项变更/,
    });
    await user.click(receiptBtn);

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText('9')).toBeInTheDocument();
    expect(within(dialog).getByText('3.8s')).toBeInTheDocument();
    expect(
      within(dialog).getByRole('region', { name: '新增条目' }),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole('region', { name: '更新主题' }),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole('region', { name: '归档/移除' }),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole('region', { name: '已跳过（受保护）' }),
    ).toHaveTextContent('人工精修保护');

    // Expand MEMORY.md diff
    await user.click(
      within(dialog).getByRole('button', { name: '查看 MEMORY.md 差异' }),
    );
    expect(
      within(dialog).getByText(/\+- \[sqlite-wal-uow\]/),
    ).toBeInTheDocument();

    // Default scope is index_only
    await user.click(within(dialog).getByRole('button', { name: '撤回整理' }));
    await waitFor(() => {
      expect(onUndo).toHaveBeenCalledWith(run.id, 'index_only');
    });

    // Switch scope to full and trigger again
    await user.click(within(dialog).getByText('完整回滚索引与未修改主题'));
    await user.click(within(dialog).getByRole('button', { name: '撤回整理' }));
    await waitFor(() => {
      expect(onUndo).toHaveBeenCalledWith(run.id, 'full');
    });

    const result = await axe.run(container, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(result.violations).toEqual([]);
  });

  it('shows empty state with no undo button when zero changes occurred', async () => {
    const emptyRun: MemoryTidyRun = {
      id: 'tidy_empty',
      botId: 'qa-watch',
      createdAt: '2026-12-01T02:00:00.000Z',
      sessionsScanned: 4,
      durationMs: 420,
      changesCount: 0,
      status: 'completed',
      diffSummary: { adds: [], updates: [], deletes: [], skipped: [] },
    };
    renderWithProviders(
      <MemoryTidyReceipt run={emptyRun} defaultOpen onUndo={vi.fn()} />,
    );

    const dialog = await screen.findByRole('dialog');
    expect(
      within(dialog).getByText('本次扫描未发现需要更新的记忆条目。'),
    ).toBeInTheDocument();
    expect(
      within(dialog).queryByRole('button', { name: '撤回整理' }),
    ).toBeNull();
  });

  it('surfaces inline error alert when undo throws without crashing', async () => {
    const run = defaultMemoryTidyForBot('dev-lead');
    const onUndo = vi.fn().mockRejectedValue(new Error('Snapshot locked'));
    const user = userEvent.setup();
    renderWithProviders(
      <MemoryTidyReceipt run={run} defaultOpen onUndo={onUndo} />,
    );

    const dialog = await screen.findByRole('dialog');
    await user.click(within(dialog).getByRole('button', { name: '撤回整理' }));
    expect(await within(dialog).findByRole('alert')).toHaveTextContent(
      'Snapshot locked',
    );
  });

  it('renders full English audit copy with zero Chinese fallback when locale is en', async () => {
    getPrefsActions().setLocale('en');
    try {
      const run = defaultMemoryTidyForBot('dev-lead', 'en');
      renderWithProviders(
        <MemoryTidyReceipt run={run} defaultOpen onUndo={vi.fn()} />,
      );

      const dialog = await screen.findByRole('dialog');
      expect(within(dialog).getByText('Memory tidy-up audit')).toBeVisible();
      expect(dialog.textContent).not.toMatch(/[\u4e00-\u9fff]/);
    } finally {
      getPrefsActions().setLocale('zh-CN');
    }
  });
});
