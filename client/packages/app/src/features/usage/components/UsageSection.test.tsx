import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  createEmptyUsageSectionReport,
  filterUsageSectionReport,
} from '../model/usage-mappers';

import type {
  UsageBotOption,
  UsageSectionReport,
  UsageSectionWindow,
} from './usage-section-types';
import { UsageSection } from './UsageSection';

import { ChromeLocaleContext } from '@/components/layouts/chrome';
import type { HarnessId } from '@/lib/api';
import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';

const CJK_RE = /[\u4e00-\u9fff]/;

function buildTestReport(
  window: UsageSectionWindow = '30d',
): UsageSectionReport {
  return {
    window,
    totalSessions: 48,
    totalRuns: 312,
    netSpendUsd: 38.42,
    cacheSavingsUsd: 14.6,
    tokens: {
      input: 9_600_000,
      output: 2_750_000,
      cacheRead: 28_600_000,
      cacheWrite: 1_850_000,
      total: 42_800_000,
    },
    providers: [
      {
        harness: 'claude',
        sessions: 24,
        runs: 162,
        costUsd: 21.8,
        costShare: 0.567,
        tokens: 24_000_000,
        tokenShare: 0.561,
      },
      {
        harness: 'agy',
        sessions: 15,
        runs: 96,
        costUsd: 11.42,
        costShare: 0.297,
        tokens: 12_600_000,
        tokenShare: 0.294,
      },
      {
        harness: 'codex',
        sessions: 9,
        runs: 54,
        costUsd: 5.2,
        costShare: 0.135,
        tokens: 6_200_000,
        tokenShare: 0.145,
      },
    ],
    daily: [
      {
        date: '2026-12-21',
        label: 'DEC 21',
        sessions: 12,
        runs: 80,
        costUsd: 10.2,
        cacheSavingsUsd: 3.9,
        tokens: 11_200_000,
        costByHarness: { claude: 5.8, agy: 3.0, codex: 1.4 },
        tokensByHarness: {
          claude: 6_300_000,
          agy: 3_300_000,
          codex: 1_600_000,
        },
      },
      {
        date: '2026-12-22',
        label: 'DEC 22',
        sessions: 16,
        runs: 104,
        costUsd: 12.6,
        cacheSavingsUsd: 4.8,
        tokens: 14_100_000,
        costByHarness: { claude: 7.2, agy: 3.8, codex: 1.6 },
        tokensByHarness: {
          claude: 8_000_000,
          agy: 4_100_000,
          codex: 2_000_000,
        },
      },
      {
        date: '2026-12-23',
        label: 'DEC 23',
        sessions: 20,
        runs: 128,
        costUsd: 15.62,
        cacheSavingsUsd: 5.9,
        tokens: 17_500_000,
        costByHarness: { claude: 8.8, agy: 4.62, codex: 2.2 },
        tokensByHarness: {
          claude: 9_700_000,
          agy: 5_200_000,
          codex: 2_600_000,
        },
      },
    ],
    byModel: [
      {
        id: 'm1',
        model: 'claude-sonnet-4-5',
        harness: 'claude',
        sessions: 24,
        runs: 162,
        costUsd: 21.8,
        cacheSavingsUsd: 8.3,
        inputTokens: 5_350_000,
        outputTokens: 1_560_000,
        cacheReadTokens: 16_060_000,
        cacheWriteTokens: 1_030_000,
        totalTokens: 24_000_000,
      },
      {
        id: 'm2',
        model: 'gemini-3-pro',
        harness: 'agy',
        sessions: 15,
        runs: 96,
        costUsd: 11.42,
        cacheSavingsUsd: 4.1,
        inputTokens: 2_800_000,
        outputTokens: 820_000,
        cacheReadTokens: 8_420_000,
        cacheWriteTokens: 560_000,
        totalTokens: 12_600_000,
      },
      {
        id: 'm3',
        model: 'gpt-5.3-codex',
        harness: 'codex',
        sessions: 9,
        runs: 54,
        costUsd: 5.2,
        cacheSavingsUsd: 2.2,
        inputTokens: 1_450_000,
        outputTokens: 370_000,
        cacheReadTokens: 4_120_000,
        cacheWriteTokens: 260_000,
        totalTokens: 6_200_000,
      },
    ],
    byBot: [
      {
        botId: 'bot-lead',
        botName: '@LeadCoordinator',
        avatar: 'preset:lead',
        sessions: 28,
        runs: 184,
        costUsd: 22.8,
        cacheSavingsUsd: 8.6,
        inputTokens: 5_600_000,
        outputTokens: 1_600_000,
        cacheReadTokens: 17_000_000,
        cacheWriteTokens: 1_100_000,
        totalTokens: 25_300_000,
      },
      {
        botId: 'bot-backend',
        botName: 'BackendEngineer',
        avatar: 'preset:backend',
        sessions: 20,
        runs: 128,
        costUsd: 15.62,
        cacheSavingsUsd: 6.0,
        inputTokens: 4_000_000,
        outputTokens: 1_150_000,
        cacheReadTokens: 11_600_000,
        cacheWriteTokens: 750_000,
        totalTokens: 17_500_000,
      },
    ],
    activity: {
      weeks: 2,
      activeDays: 11,
      currentStreak: 6,
      cells: Array.from({ length: 14 }, (_, i) => ({
        date: `2026-12-${String(10 + i).padStart(2, '0')}`,
        monthIndex: 11,
        weekIndex: Math.floor(i / 7),
        dayOfWeek: i % 7,
        level: (i % 5) as 0 | 1 | 2 | 3 | 4,
        sessions: i % 5 === 0 ? 0 : (i % 4) + 1,
        runs: i % 5 === 0 ? 0 : ((i % 4) + 1) * 4,
        tokens: i % 5 === 0 ? 0 : 900_000 * (i % 5),
        costUsd: i % 5 === 0 ? 0 : Number((0.85 * (i % 5)).toFixed(2)),
      })),
    },
    limits: [
      {
        id: 'global_runs',
        harness: null,
        windowLabel: 'Global concurrent runs',
        used: 2,
        limit: 6,
        unit: 'concurrent_runs',
        usedPercent: 33,
        resetsIn: '—',
      },
      {
        id: 'claude:5h',
        harness: 'claude',
        windowLabel: '5h window',
        used: 82,
        limit: 100,
        unit: 'quota_percent',
        usedPercent: 82,
        resetsIn: '45m',
      },
    ],
  };
}

const TEST_BOTS: readonly UsageBotOption[] = [
  { id: 'bot-lead', name: '@LeadCoordinator', avatar: 'preset:lead' },
  { id: 'bot-backend', name: 'BackendEngineer', avatar: 'preset:backend' },
];

function InteractiveTestHarness() {
  const [window, setWindow] = useState<UsageSectionWindow>('30d');
  const [botFilter, setBotFilter] = useState<string>('all');
  const [harnessFilter, setHarnessFilter] = useState<HarnessId | 'all'>('all');

  const baseReport = buildTestReport(window);
  const filtered = filterUsageSectionReport(baseReport, {
    botFilter,
    harnessFilter,
  });

  return (
    <UsageSection
      report={filtered}
      bots={TEST_BOTS}
      window={window}
      onWindowChange={setWindow}
      botFilter={botFilter}
      onBotFilterChange={setBotFilter}
      harnessFilter={harnessFilter}
      onHarnessFilterChange={setHarnessFilter}
    />
  );
}

describe('UsageSection (jsdom component tests)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    resetOverlaysState();
  });

  afterEach(() => {
    cleanup();
    resetOverlaysState();
    getPrefsActions().setLocale('zh-CN');
  });

  it('renders streamlined 3-block layout without heatmap or token mix bar, draws honest daily bars, strips @ from bot names, and switches breakdown tabs', async () => {
    const user = userEvent.setup();
    const onRefresh = vi.fn();

    render(
      <UsageSection
        report={buildTestReport('30d')}
        bots={TEST_BOTS}
        onRefresh={onRefresh}
      />,
    );

    expect(screen.queryByRole('dialog')).toBeNull();
    expect(screen.queryByRole('button', { name: '关闭' })).toBeNull();
    // 44-week heatmap and duplicate 4-color token mix card are removed
    expect(screen.queryByTestId('usage-heatmap-card')).toBeNull();
    expect(screen.queryByRole('grid', { name: '活跃度' })).toBeNull();
    expect(screen.queryByTestId('usage-provider-mix-card')).toBeNull();

    // 3 core KPI cards: cost, tokens, cache hit rate
    expect(screen.getByTestId('usage-section-kpi-cost')).toHaveTextContent(
      '$38.42',
    );
    expect(screen.getByTestId('usage-section-kpi-tokens')).toHaveTextContent(
      '42.8M',
    );
    expect(screen.getByTestId('usage-section-kpi-cache')).toHaveTextContent(
      '71.4%',
    );
    expect(screen.getByTestId('usage-section-subtitle')).toHaveTextContent(
      '48',
    );

    // Honest bar chart (no smooth cubic Bezier fake-peak curves)
    const trendCard = screen.getByTestId('usage-trend-card');
    const chartSvg = within(trendCard).getByRole('img', { name: '每日费用' });
    expect(chartSvg).toHaveAttribute('data-chart-type', 'bar');
    expect(chartSvg.querySelectorAll('path')).toHaveLength(0);
    expect(
      chartSvg.querySelectorAll('rect[data-testid^="usage-trend-bar-"]').length,
    ).toBeGreaterThan(0);

    // Unified breakdown card defaults to By Bot, strips @ prefix, and switches cleanly to By Model / By Day
    const breakdownCard = screen.getByTestId('usage-breakdown-card');
    expect(
      within(breakdownCard).getByText('LeadCoordinator'),
    ).toBeInTheDocument();
    expect(within(breakdownCard).queryByText('@LeadCoordinator')).toBeNull();

    const tokensToggle = screen.getByTestId('usage-trend-tokens');
    await user.click(tokensToggle);
    expect(tokensToggle).toHaveAttribute('aria-pressed', 'true');
    expect(
      screen.getByRole('img', { name: '每日处理 Tokens' }),
    ).toBeInTheDocument();

    fireEvent.mouseEnter(screen.getByTestId('usage-trend-col-0'));
    expect(screen.getByTestId('usage-trend-readout')).toHaveTextContent(
      '12月21日',
    );

    const modelToggle = screen.getByTestId('usage-breakdown-model');
    await user.click(modelToggle);
    expect(modelToggle).toHaveAttribute('aria-pressed', 'true');
    expect(
      within(breakdownCard).getByText('claude-sonnet-4-5'),
    ).toBeInTheDocument();

    const dayToggle = screen.getByTestId('usage-breakdown-day');
    await user.click(dayToggle);
    expect(dayToggle).toHaveAttribute('aria-pressed', 'true');
    expect(within(breakdownCard).getByText('2026-12-23')).toBeInTheDocument();

    const tableScroll = screen.getByTestId('usage-breakdown-table-scroll');
    expect(tableScroll.className).toContain('max-h-[420px]');
    expect(tableScroll.className).toContain('overflow-y-auto');
    expect(tableScroll.className).toContain('pb-3');

    const limitsCard = screen.getByTestId('usage-limits-card');
    expect(within(limitsCard).getByText('2 / 6 并发任务')).toBeInTheDocument();
    expect(
      within(limitsCard).getByText('已用 82% · 剩余 18%'),
    ).toBeInTheDocument();
    expect(
      within(limitsCard).queryByText(/concurrent_runs|quota_percent/),
    ).toBeNull();

    await user.click(screen.getByTestId('usage-section-refresh'));
    expect(onRefresh).toHaveBeenCalledTimes(1);
  });

  it('supports 4-window switch, Bot/Harness filters, and filtered empty state reset', async () => {
    const user = userEvent.setup();
    render(<InteractiveTestHarness />);

    const winGroup = screen.getByTestId('usage-section-window-group');
    expect(within(winGroup).getAllByRole('button')).toHaveLength(4);

    const win7d = screen.getByTestId('usage-section-window-7d');
    await user.click(win7d);
    expect(win7d).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByTestId('usage-section-subtitle')).toHaveTextContent(
      '最近 7 天',
    );

    await user.click(screen.getByTestId('usage-section-bot-filter'));
    await user.click(
      await screen.findByRole('menuitem', { name: 'LeadCoordinator' }),
    );
    expect(screen.getByTestId('usage-section-bot-filter')).toHaveTextContent(
      'LeadCoordinator',
    );
    expect(
      within(screen.getByTestId('usage-breakdown-card')).queryByText(
        'BackendEngineer',
      ),
    ).toBeNull();

    await user.click(screen.getByTestId('usage-section-harness-filter'));
    await user.click(
      await screen.findByRole('menuitem', { name: 'Ello 内置' }),
    );
    expect(screen.getByTestId('usage-section-empty')).toBeInTheDocument();
    const resetBtn = screen.getByTestId('usage-section-reset-filters');
    expect(resetBtn).toBeInTheDocument();

    await user.click(resetBtn);
    expect(screen.queryByTestId('usage-section-empty')).toBeNull();
    expect(screen.getByTestId('usage-section-window-30d')).toHaveAttribute(
      'aria-pressed',
      'true',
    );
  });

  it('renders zero-usage empty state, loading skeleton, and error retry state cleanly', async () => {
    const user = userEvent.setup();
    const onRetry = vi.fn();

    const { rerender } = render(
      <UsageSection
        report={createEmptyUsageSectionReport('30d')}
        bots={TEST_BOTS}
      />,
    );
    expect(screen.getByTestId('usage-section-empty')).toBeInTheDocument();
    expect(screen.queryByTestId('usage-section-reset-filters')).toBeNull();

    rerender(
      <UsageSection
        report={createEmptyUsageSectionReport('30d')}
        bots={TEST_BOTS}
        loading
      />,
    );
    expect(screen.getByTestId('usage-section-loading')).toBeInTheDocument();

    rerender(
      <UsageSection
        report={buildTestReport('30d')}
        bots={TEST_BOTS}
        error="GET /v1/usage returned 503"
        onRetry={onRetry}
      />,
    );
    expect(screen.getByTestId('usage-section-subtitle')).toHaveTextContent(
      '最近 30 天',
    );
    expect(screen.getByTestId('usage-section-subtitle')).not.toHaveTextContent(
      '48',
    );
    expect(screen.getByRole('alert')).toHaveTextContent(
      'GET /v1/usage returned 503',
    );
    const retryBtn = screen.getByTestId('usage-section-retry');
    expect(retryBtn).toHaveTextContent('重试');
    await user.click(retryBtn);
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it('maintains symmetric useNativeBrowserOcclusion counts across filter dropdowns on open, close, and unmount', async () => {
    const user = userEvent.setup();
    const report = buildTestReport('30d');

    const rendered = render(<UsageSection report={report} bots={TEST_BOTS} />);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    await user.click(screen.getByTestId('usage-section-bot-filter'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    await user.keyboard('{Escape}');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    await user.click(screen.getByTestId('usage-section-harness-filter'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    rendered.unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('sanitizes dirty NaN/Infinity/negative report fields and displays — when cache denominator is 0', () => {
    const dirtyReport: UsageSectionReport = {
      ...buildTestReport('30d'),
      totalSessions: Number.NaN,
      totalRuns: -5,
      netSpendUsd: Number.POSITIVE_INFINITY,
      cacheSavingsUsd: Number.NaN,
      tokens: {
        input: 0,
        output: 1200,
        cacheRead: 0,
        cacheWrite: 0,
        total: 1200,
      },
      providers: [
        {
          harness: 'claude',
          sessions: Number.NaN,
          runs: -1,
          costUsd: Number.NaN,
          costShare: Number.POSITIVE_INFINITY,
          tokens: 1200,
          tokenShare: Number.NaN,
        },
      ],
    };

    const { container } = render(
      <UsageSection report={dirtyReport} bots={TEST_BOTS} />,
    );
    expect(container.textContent).not.toContain('NaN');
    expect(container.textContent).not.toContain('Infinity');
    expect(screen.getByTestId('usage-section-kpi-cost')).toHaveTextContent(
      '$0.00',
    );
    expect(screen.getByTestId('usage-section-subtitle')).toHaveTextContent('0');
    expect(screen.getByTestId('usage-section-kpi-cache')).toHaveTextContent(
      '—',
    );
  });

  it('renders zero leaked Chinese under English locale', () => {
    const { container } = render(
      <ChromeLocaleContext.Provider value="en">
        <UsageSection report={buildTestReport('30d')} bots={TEST_BOTS} />
      </ChromeLocaleContext.Provider>,
    );

    expect(container.textContent).not.toMatch(CJK_RE);
    expect(
      screen.getByRole('heading', { level: 1, name: 'Usage' }),
    ).toBeInTheDocument();
  });

  it('renders strictly monotonic, non-duplicate 2-decimal Y-axis ticks on UsageTrendCard for tiny daily costs ($0.12)', () => {
    const tinyReport: UsageSectionReport = {
      ...buildTestReport('7d'),
      netSpendUsd: 0.12,
      daily: [
        {
          date: '2026-12-22',
          label: 'DEC 22',
          sessions: 1,
          runs: 1,
          costUsd: 0.04,
          cacheSavingsUsd: 0,
          tokens: 1200,
          costByHarness: { claude: 0.04 },
          tokensByHarness: { claude: 1200 },
        },
        {
          date: '2026-12-23',
          label: 'DEC 23',
          sessions: 1,
          runs: 2,
          costUsd: 0.12,
          cacheSavingsUsd: 0,
          tokens: 3600,
          costByHarness: { claude: 0.12 },
          tokensByHarness: { claude: 3600 },
        },
      ],
      providers: [
        {
          harness: 'claude',
          sessions: 2,
          runs: 3,
          costUsd: 0.16,
          costShare: 1,
          tokens: 4800,
          tokenShare: 1,
        },
      ],
    };

    render(<UsageSection report={tinyReport} bots={TEST_BOTS} />);

    const ticks = [0, 1, 2, 3].map(
      (idx) => screen.getByTestId(`usage-trend-y-tick-${idx}`).textContent,
    );
    expect(ticks).toEqual(['$0.15', '$0.10', '$0.05', '0']);
    expect(new Set(ticks).size).toBe(4);
  });

  it('renders all 9+ bots without max-h-[280px] avatar clipping and uses integer 11px chart axis ticks', () => {
    const nineBots = Array.from({ length: 9 }, (_, i) => ({
      botId: `bot-expert-${i + 1}`,
      botName: `expert-${i + 1}`,
      avatar: 'preset:lead',
      sessions: 10 - i,
      runs: 20 - i,
      costUsd: Number((1.2 - i * 0.1).toFixed(2)),
      cacheSavingsUsd: 0.2,
      inputTokens: 100_000,
      outputTokens: 20_000,
      cacheReadTokens: 300_000,
      cacheWriteTokens: 10_000,
      totalTokens: 430_000 - i * 10_000,
    }));

    const report: UsageSectionReport = {
      ...buildTestReport('30d'),
      byBot: nineBots,
    };

    render(<UsageSection report={report} bots={TEST_BOTS} />);

    // By Bot list renders all 9 bots cleanly without max-h-[280px] clipping and includes bottom safe padding
    const botList = screen.getByTestId('usage-breakdown-bot-list');
    expect(botList.className).not.toContain('max-h-[280px]');
    expect(botList.className).toContain('pb-3');
    expect(screen.getByTestId('usage-breakdown-bot-count')).toHaveTextContent(
      '9 位',
    );
    for (const bot of nineBots) {
      expect(
        screen.getByTestId(`usage-bot-row-${bot.botId}`),
      ).toBeInTheDocument();
    }

    // Daily trend chart Y-axis and X-axis ticks strictly use 11px integer font size (zero 9.5px/10px)
    const trendCard = screen.getByTestId('usage-trend-card');
    const axisTexts = trendCard.querySelectorAll('svg text');
    expect(axisTexts.length).toBeGreaterThanOrEqual(4);
    for (const textEl of axisTexts) {
      expect(textEl.getAttribute('font-size')).toBe('11');
    }
  });
});
