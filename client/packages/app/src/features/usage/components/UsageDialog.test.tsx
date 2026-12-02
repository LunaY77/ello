import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { UsageDialog } from './UsageDialog';

import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('UsageDialog (T3 Code layout + Contribution Activity Heatmap)', () => {
  beforeEach(() => {
    getPrefsState().setLocale('zh-CN');
    getUiState().openDialog('usage');
  });

  it('renders T3 Code minimalist top bar, Cost hero + daily chart, GitHub activity heatmap, 5-column Totals, and Model/Day breakdown without junk subtitle or C/T/L hints', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<UsageDialog />, {
      shell: createTestShell(backend),
    });

    const dialog = await screen.findByRole('dialog');
    // Zero visible junk shortcut hints
    expect(within(dialog).queryByText(/C 费用/)).toBeNull();
    expect(within(dialog).queryByText(/Shortcuts:/i)).toBeNull();

    // Daily cost chart + GitHub-style Activity heatmap grid
    expect(
      within(dialog).getByRole('img', { name: '每日费用' }),
    ).toBeInTheDocument();
    const heatmap = within(dialog).getByRole('grid', { name: '活跃度' });
    expect(within(heatmap).getAllByRole('gridcell').length).toBe(44 * 7);

    // 5-column flat Totals strip including Cache savings
    expect(within(dialog).getByText('已处理 Tokens')).toBeInTheDocument();
    expect(within(dialog).getByText('缓存输入')).toBeInTheDocument();
    expect(within(dialog).getByText('未缓存输入')).toBeInTheDocument();
    expect(within(dialog).getByText('缓存节省')).toBeInTheDocument();

    // Switch time range to 7 days
    const range7d = within(dialog).getByRole('button', { name: '7 天' });
    await user.click(range7d);
    expect(range7d).toHaveAttribute('aria-pressed', 'true');

    // Toggle Breakdown from Model to Day
    await user.click(within(dialog).getByRole('button', { name: '按日' }));
    expect(within(dialog).getByText('2026-12-01')).toBeInTheDocument();

    // Switch to Tokens tab -> renders Tokens by type
    await user.click(within(dialog).getByRole('tab', { name: 'Tokens' }));
    expect(
      within(dialog).getByRole('img', { name: '按类型 Tokens' }),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole('img', { name: '每日处理 Tokens' }),
    ).toBeInTheDocument();

    // Switch to Limits tab -> time range hidden, bilingual Chinese limits shown
    await user.click(within(dialog).getByRole('tab', { name: '限额' }));
    expect(within(dialog).queryByRole('button', { name: '7 天' })).toBeNull();
    expect(within(dialog).getByText('订阅配额窗口')).toBeInTheDocument();
    expect(within(dialog).getByText('5 小时滚动窗口')).toBeInTheDocument();
    expect(
      within(dialog).getByText('已用 42% 套餐突发配额'),
    ).toBeInTheDocument();
    expect(within(dialog).queryByText('5-hour rolling window')).toBeNull();
  });

  it('filters by provider via breadcrumb dropdown and shows clean empty state when no records match', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<UsageDialog />, {
      shell: createTestShell(backend),
    });

    const dialog = await screen.findByRole('dialog');

    // Filter Bot -> @daily-brief (native only) & Provider -> Claude Code -> empty state
    await user.click(
      within(dialog).getByRole('button', { name: '按 Bot 筛选' }),
    );
    await user.click(
      await screen.findByRole('menuitem', { name: '@daily-brief' }),
    );

    await user.click(
      within(dialog).getByRole('button', { name: '按引擎筛选' }),
    );
    await user.click(
      await screen.findByRole('menuitem', { name: 'Claude Code' }),
    );

    expect(
      await within(dialog).findByText('当前筛选条件下无用量记录'),
    ).toBeInTheDocument();

    await user.click(within(dialog).getByRole('button', { name: '重置筛选' }));
    expect(
      await within(dialog).findByRole('img', { name: '每日费用' }),
    ).toBeInTheDocument();
  });

  it('shows T3 Code quiet empty limits message when filtered to a pay-as-you-go provider', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<UsageDialog initialTab="limits" />, {
      shell: createTestShell(backend),
    });

    const dialog = await screen.findByRole('dialog');
    await user.click(
      within(dialog).getByRole('button', { name: '按引擎筛选' }),
    );
    await user.click(
      await screen.findByRole('menuitem', { name: 'Ello 内置' }),
    );

    expect(
      await within(dialog).findByText('所选范围内暂无报告订阅限额的引擎。'),
    ).toBeInTheDocument();
  });
});
