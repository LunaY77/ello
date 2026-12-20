import { act, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { emptyUsageReport } from '../model/usage-data';

import { UsageDialog } from './UsageDialog';
import { UsageLimitsView } from './UsageLimitsView';

import { getOverlaysActions } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('UsageDialog (T3 Code layout + Contribution Activity Heatmap)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getOverlaysActions().openDialog('usage');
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

    // Daily cost chart + GitHub-style Activity heatmap grid + honest Reference est. cost label
    expect(
      await within(dialog).findByRole('img', { name: '每日费用' }),
    ).toBeInTheDocument();
    expect(within(dialog).getAllByText('参考估算费用').length).toBeGreaterThan(
      0,
    );
    expect(
      within(dialog).getByRole('button', { name: '按 Bot' }),
    ).toHaveAttribute('aria-pressed', 'true');
    expect(
      within(dialog).getByRole('columnheader', { name: 'Bot' }),
    ).toBeInTheDocument();
    expect(
      within(dialog).queryByRole('columnheader', { name: '模型' }),
    ).toBeNull();
    const heatmap = within(dialog).getByRole('grid', { name: '活跃度' });
    expect(within(heatmap).getAllByRole('gridcell').length).toBeGreaterThan(0);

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
    expect(within(dialog).getAllByText(/2026-12-/).length).toBeGreaterThan(0);

    // Switch to Tokens tab -> renders Tokens by type
    await user.click(within(dialog).getByRole('tab', { name: 'Tokens' }));
    expect(
      await within(dialog).findByRole('img', { name: '按类型 Tokens' }),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole('img', { name: '每日处理 Tokens' }),
    ).toBeInTheDocument();

    // Switch to Limits tab -> time range hidden, limits shown
    await user.click(within(dialog).getByRole('tab', { name: '限额' }));
    expect(within(dialog).queryByRole('button', { name: '7 天' })).toBeNull();
    expect(await within(dialog).findByText('订阅配额窗口')).toBeInTheDocument();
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
      await screen.findByRole('menuitem', { name: 'Daily Brief' }),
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

  it('renders global concurrency limit label for harness: null, localizes concurrent_runs, and hides reset button on default empty report', async () => {
    renderWithProviders(
      <UsageDialog
        initialTab="limits"
        reportOverride={{
          range: '30d',
          totalSessions: 0,
          netSpendUsd: 0,
          cacheSavingsUsd: 0,
          breakdownDimension: 'bot',
          tokens: {
            input: 0,
            output: 0,
            cacheRead: 0,
            cacheWrite: 0,
            total: 0,
          },
          providers: [],
          daily: [],
          activity: { weeks: 0, activeDays: 0, currentStreak: 0, cells: [] },
          models: [],
          limits: [
            {
              id: 'global-conc',
              harness: null,
              windowLabel: '当前并发',
              usedPercent: 33,
              usedDetail: '2 / 6 concurrent_runs',
              used: 2,
              limit: 6,
              unit: 'concurrent_runs',
              resetsIn: '—',
            },
          ],
        }}
      />,
    );

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText('全局并发上限')).toBeInTheDocument();
    expect(within(dialog).getByText('2 / 6 并发任务')).toBeInTheDocument();
    expect(within(dialog).queryByText('Ello 内置')).toBeNull();
    expect(within(dialog).queryByText(/concurrent_runs/)).toBeNull();

    // Switch to Cost tab (empty default filters) -> Reset filters button must NOT appear
    const user = userEvent.setup();
    await user.click(within(dialog).getByRole('tab', { name: '费用' }));
    expect(
      await within(dialog).findByText('当前筛选条件下无用量记录'),
    ).toBeInTheDocument();
    expect(
      within(dialog).queryByRole('button', { name: '重置筛选' }),
    ).toBeNull();
  });

  it('formats quota_percent limits cleanly in zh-CN and en without leaking raw unit names', () => {
    const report = {
      ...emptyUsageReport('7d'),
      limits: [
        {
          id: 'agy:gemini-weekly',
          harness: 'agy' as const,
          windowLabel: 'Gemini models · Weekly',
          usedPercent: 22,
          usedDetail: '22 / 100 quota_percent',
          used: 22,
          limit: 100,
          unit: 'quota_percent',
          resetsIn: '4d',
        },
        {
          id: 'global:concurrent',
          harness: null,
          windowLabel: 'Concurrency',
          usedPercent: 50,
          usedDetail: '2 / 4 concurrent_runs',
          used: 2,
          limit: 4,
          unit: 'concurrent_runs',
          resetsIn: 'now',
        },
      ],
    };

    renderWithProviders(<UsageLimitsView report={report} />);

    expect(screen.getByText('已用 22% · 剩余 78%')).toBeInTheDocument();
    expect(screen.queryByText(/quota_percent/)).toBeNull();
    expect(screen.getByText('2 / 4 并发任务')).toBeInTheDocument();

    act(() => {
      getPrefsActions().setLocale('en');
    });
    expect(screen.getByText('Used 22% · 78% remaining')).toBeInTheDocument();
    expect(screen.getByText('2 / 4 concurrent runs')).toBeInTheDocument();
  });

  it('shows Model breakdown toggle and per-model cost/token rows when byModel data is present', async () => {
    const user = userEvent.setup();
    renderWithProviders(
      <UsageDialog
        reportOverride={{
          ...emptyUsageReport('30d'),
          totalSessions: 8,
          netSpendUsd: 4.5,
          cacheSavingsUsd: 0.9,
          tokens: {
            input: 80_000,
            output: 20_000,
            cacheRead: 30_000,
            cacheWrite: 0,
            total: 130_000,
          },
          providers: [
            {
              harness: 'claude',
              sessions: 8,
              costUsd: 4.5,
              costShare: 1,
              tokens: 130_000,
              tokenShare: 1,
            },
          ],
          models: [
            {
              id: 'bot:dev',
              model: 'Dev Lead',
              harness: 'claude',
              botId: 'bot_dev',
              sessions: 8,
              costUsd: 4.5,
              cacheSavingsUsd: 0.9,
              inputTokens: 80_000,
              outputTokens: 20_000,
              cacheReadTokens: 30_000,
              cacheWriteTokens: 0,
            },
          ],
          byModel: [
            {
              id: 'model:claude:claude-sonnet-4-6:0',
              model: 'claude-sonnet-4-6',
              harness: 'claude',
              botId: 'all',
              sessions: 6,
              costUsd: 3.5,
              cacheSavingsUsd: 0.7,
              inputTokens: 60_000,
              outputTokens: 15_000,
              cacheReadTokens: 25_000,
              cacheWriteTokens: 0,
            },
            {
              id: 'model:codex:gpt-5.4:1',
              model: 'gpt-5.4',
              harness: 'codex',
              botId: 'all',
              sessions: 2,
              costUsd: 1.0,
              cacheSavingsUsd: 0.2,
              inputTokens: 20_000,
              outputTokens: 5_000,
              cacheReadTokens: 5_000,
              cacheWriteTokens: 0,
            },
          ],
        }}
      />,
    );

    const dialog = await screen.findByRole('dialog');
    const modelBtn = within(dialog).getByTestId('usage-breakdown-model');
    expect(modelBtn).toHaveTextContent('按模型');
    await user.click(modelBtn);
    expect(modelBtn).toHaveAttribute('aria-pressed', 'true');
    expect(
      within(dialog).getByRole('columnheader', { name: '模型' }),
    ).toBeInTheDocument();
    expect(within(dialog).getByText('claude-sonnet-4-6')).toBeInTheDocument();
    expect(within(dialog).getByText('gpt-5.4')).toBeInTheDocument();
  });
});
