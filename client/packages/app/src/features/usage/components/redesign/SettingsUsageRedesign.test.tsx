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
  createEmptySettingsUsageReport,
  filterSettingsUsageReport,
} from './settings-usage-helpers';
import type {
  SettingsUsageBotOption,
  SettingsUsageReport,
  SettingsUsageWindow,
} from './settings-usage-types';
import { SettingsUsageRedesign } from './SettingsUsageRedesign';
import { SettingsUsageShell } from './SettingsUsageShell';

import { RedesignLocaleContext } from '@/components/layouts/redesign';
import type { HarnessId } from '@/lib/api';
import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';

const CJK_RE = /[\u4e00-\u9fff]/;

function buildTestReport(
  window: SettingsUsageWindow = '30d',
): SettingsUsageReport {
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
        id: 'global:concurrent',
        harness: null,
        windowLabel: 'Concurrency',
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

const TEST_BOTS: readonly SettingsUsageBotOption[] = [
  { id: 'bot-lead', name: '@LeadCoordinator', avatar: 'preset:lead' },
  { id: 'bot-backend', name: 'BackendEngineer', avatar: 'preset:backend' },
];

function InteractiveTestHarness() {
  const [window, setWindow] = useState<SettingsUsageWindow>('30d');
  const [botFilter, setBotFilter] = useState<string>('all');
  const [harnessFilter, setHarnessFilter] = useState<HarnessId | 'all'>('all');

  const baseReport = buildTestReport(window);
  const filtered = filterSettingsUsageReport(baseReport, {
    botFilter,
    harnessFilter,
  });

  return (
    <SettingsUsageRedesign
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

describe('SettingsUsageRedesign (jsdom component tests)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    resetOverlaysState();
  });

  afterEach(() => {
    cleanup();
    resetOverlaysState();
    getPrefsActions().setLocale('zh-CN');
  });

  it('renders all 4 layers without dialog chrome, strips @ from bot names, and toggles chart/breakdown dimensions', async () => {
    const user = userEvent.setup();
    const onRefresh = vi.fn();

    render(
      <SettingsUsageRedesign
        report={buildTestReport('30d')}
        bots={TEST_BOTS}
        onRefresh={onRefresh}
      />,
    );

    // 彻底去掉弹窗壳，无 dialog 角色与关闭按钮
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(screen.queryByRole('button', { name: '关闭' })).toBeNull();

    // 4 项核心 KPI 真实呈现
    expect(screen.getByTestId('settings-usage-kpi-tokens')).toHaveTextContent(
      '42.8M',
    );
    expect(screen.getByTestId('settings-usage-kpi-cost')).toHaveTextContent(
      '$38.42',
    );
    expect(screen.getByTestId('settings-usage-kpi-sessions')).toHaveTextContent(
      '48',
    );
    expect(screen.getByTestId('settings-usage-kpi-cache')).toHaveTextContent(
      '71.4%',
    );

    // 具体 Bot 纯名零 @ 前缀
    const botCard = screen.getByTestId('settings-usage-bot-card');
    expect(within(botCard).getByText('LeadCoordinator')).toBeInTheDocument();
    expect(within(botCard).queryByText('@LeadCoordinator')).toBeNull();

    // 切换趋势指标：费用 -> Tokens
    const tokensToggle = screen.getByTestId('settings-usage-trend-tokens');
    await user.click(tokensToggle);
    expect(tokensToggle).toHaveAttribute('aria-pressed', 'true');
    expect(
      screen.getByRole('img', { name: '每日处理 Tokens' }),
    ).toBeInTheDocument();

    // 悬停趋势列查看单日明细
    fireEvent.mouseEnter(screen.getByTestId('settings-usage-trend-col-0'));
    expect(
      screen.getByTestId('settings-usage-trend-readout'),
    ).toHaveTextContent('12月21日');

    // 切换按模型 -> 按日分解
    const dayToggle = screen.getByTestId('settings-usage-breakdown-day');
    await user.click(dayToggle);
    expect(dayToggle).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByText('2026-12-23')).toBeInTheDocument();

    // 44 周热力图星期纵轴独立固定在横向滚动容器之外，支持悬停读数
    const heatmapWeekdays = screen.getByTestId(
      'settings-usage-heatmap-weekdays',
    );
    const heatmapScroll = screen.getByTestId('settings-usage-heatmap-scroll');
    expect(heatmapScroll.contains(heatmapWeekdays)).toBe(false);
    const heatmap = screen.getByRole('grid', { name: '活跃度' });
    const cells = within(heatmap).getAllByRole('gridcell');
    expect(cells).toHaveLength(14);
    const secondCell = cells[1];
    expect(secondCell).toBeDefined();
    if (secondCell) {
      fireEvent.mouseEnter(secondCell);
    }
    expect(
      screen.getByTestId('settings-usage-heatmap-readout'),
    ).toHaveTextContent('2026-12-11');

    // 明细表容器具备 max-h-[280px] 纵向滚动边界防按日视图撑爆右侧卡片
    const tableScroll = screen.getByTestId(
      'settings-usage-breakdown-table-scroll',
    );
    expect(tableScroll.className).toContain('max-h-[280px]');
    expect(tableScroll.className).toContain('overflow-y-auto');

    // 并发与订阅限额渲染正确且零 raw unit 泄露
    const limitsCard = screen.getByTestId('settings-usage-limits-card');
    expect(within(limitsCard).getByText('2 / 6 并发任务')).toBeInTheDocument();
    expect(
      within(limitsCard).getByText('已用 82% · 剩余 18%'),
    ).toBeInTheDocument();
    expect(
      within(limitsCard).queryByText(/concurrent_runs|quota_percent/),
    ).toBeNull();

    // 点击刷新按钮
    await user.click(screen.getByTestId('settings-usage-refresh'));
    expect(onRefresh).toHaveBeenCalledTimes(1);
  });

  it('supports real 4-window switch, Bot/Harness filters, and filtered empty state reset', async () => {
    const user = userEvent.setup();
    render(<InteractiveTestHarness />);

    // 仅存在 4 档真实时间窗，绝无虚构「全部」时间窗
    const winGroup = screen.getByTestId('settings-usage-window-group');
    expect(within(winGroup).getAllByRole('button')).toHaveLength(4);

    // 切换 7d 时间窗
    const win7d = screen.getByTestId('settings-usage-window-7d');
    await user.click(win7d);
    expect(win7d).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByTestId('settings-usage-subtitle')).toHaveTextContent(
      '最近 7 天',
    );

    // 按 Bot 筛选（菜单中零 @）
    await user.click(screen.getByTestId('settings-usage-bot-filter'));
    await user.click(
      await screen.findByRole('menuitem', { name: 'LeadCoordinator' }),
    );
    expect(screen.getByTestId('settings-usage-bot-filter')).toHaveTextContent(
      'LeadCoordinator',
    );
    expect(
      within(screen.getByTestId('settings-usage-bot-card')).queryByText(
        'BackendEngineer',
      ),
    ).toBeNull();

    // 再叠加筛选一个无数据的引擎（Ello Native）-> 触发筛选无结果空态
    await user.click(screen.getByTestId('settings-usage-harness-filter'));
    await user.click(
      await screen.findByRole('menuitem', { name: 'Ello 内置' }),
    );
    expect(screen.getByTestId('settings-usage-empty')).toBeInTheDocument();
    const resetBtn = screen.getByTestId('settings-usage-reset-filters');
    expect(resetBtn).toBeInTheDocument();

    // 点击重置筛选 -> 恢复完整报告与 30d 窗口
    await user.click(resetBtn);
    expect(screen.queryByTestId('settings-usage-empty')).toBeNull();
    expect(screen.getByTestId('settings-usage-window-30d')).toHaveAttribute(
      'aria-pressed',
      'true',
    );
  });

  it('renders zero-usage empty state, loading skeleton, and error retry state cleanly', async () => {
    const user = userEvent.setup();
    const onRetry = vi.fn();

    // 1. 全新零用量空态（无误导重置筛选钮）
    const { rerender } = render(
      <SettingsUsageRedesign
        report={createEmptySettingsUsageReport('30d')}
        bots={TEST_BOTS}
      />,
    );
    expect(screen.getByTestId('settings-usage-empty')).toBeInTheDocument();
    expect(screen.queryByTestId('settings-usage-reset-filters')).toBeNull();

    // 2. 加载骨架态
    rerender(
      <SettingsUsageRedesign
        report={createEmptySettingsUsageReport('30d')}
        bots={TEST_BOTS}
        loading
      />,
    );
    expect(screen.getByTestId('settings-usage-loading')).toBeInTheDocument();

    // 3. 报错重试态：页头隐藏旧会话数（仅保留时间窗）且按钮为简短「重试」
    rerender(
      <SettingsUsageRedesign
        report={buildTestReport('30d')}
        bots={TEST_BOTS}
        error="GET /v1/usage returned 503"
        onRetry={onRetry}
      />,
    );
    expect(screen.getByTestId('settings-usage-subtitle')).toHaveTextContent(
      '最近 30 天',
    );
    expect(screen.getByTestId('settings-usage-subtitle')).not.toHaveTextContent(
      '48',
    );
    expect(screen.getByRole('alert')).toHaveTextContent(
      'GET /v1/usage returned 503',
    );
    const retryBtn = screen.getByTestId('settings-usage-retry');
    expect(retryBtn).toHaveTextContent('重试');
    await user.click(retryBtn);
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it('maintains symmetric useNativeBrowserOcclusion counts across all three dropdowns on open, close, and unmount', async () => {
    const user = userEvent.setup();
    const report = buildTestReport('30d');

    // 1. Bot 筛选与引擎筛选 DropdownMenu
    const first = render(
      <SettingsUsageRedesign report={report} bots={TEST_BOTS} />,
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    await user.click(screen.getByTestId('settings-usage-bot-filter'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    await user.keyboard('{Escape}');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    await user.click(screen.getByTestId('settings-usage-harness-filter'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    // 打开状态下卸载组件必须对称归零
    first.unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 2. SettingsUsageShell 窄屏分区 DropdownMenu + macOS 红绿灯安全区与动态图标
    const second = render(
      <SettingsUsageShell
        simulateMacTrafficLights
        usageProps={{ report, bots: TEST_BOTS }}
      />,
    );
    const compactNav = screen.getByTestId('settings-usage-compact-nav');
    expect(compactNav).toHaveAttribute('data-mac-traffic-lights', 'true');
    expect(compactNav.className).toContain('app-drag-region');
    expect(compactNav.className).toContain('pl-[76px]');

    const sectionTrigger = screen.getByTestId(
      'settings-usage-compact-section-trigger',
    );
    expect(sectionTrigger).toHaveAttribute('data-active-section', 'usage');
    await user.click(sectionTrigger);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    await user.click(await screen.findByRole('menuitem', { name: '通用' }));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    expect(
      screen.getByTestId('settings-usage-compact-section-trigger'),
    ).toHaveAttribute('data-active-section', 'general');

    // 再次打开并在打开态卸载，遮挡计数必须归零
    await user.click(
      screen.getByTestId('settings-usage-compact-section-trigger'),
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    second.unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('sanitizes dirty NaN/Infinity/negative report fields and displays — when cache denominator is 0', () => {
    const dirtyReport: SettingsUsageReport = {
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
      <SettingsUsageRedesign report={dirtyReport} bots={TEST_BOTS} />,
    );
    expect(container.textContent).not.toContain('NaN');
    expect(container.textContent).not.toContain('Infinity');
    expect(screen.getByTestId('settings-usage-kpi-cost')).toHaveTextContent(
      '$0.00',
    );
    expect(screen.getByTestId('settings-usage-kpi-sessions')).toHaveTextContent(
      '0',
    );
    expect(screen.getByTestId('settings-usage-kpi-cache')).toHaveTextContent(
      '—',
    );
  });

  it('renders SettingsUsageShell with RedesignSettingsNav and zero leaked Chinese under English locale', async () => {
    const user = userEvent.setup();
    const report = buildTestReport('30d');

    const { container } = render(
      <RedesignLocaleContext.Provider value="en">
        <SettingsUsageShell
          simulateMacTrafficLights={false}
          usageProps={{
            report,
            bots: TEST_BOTS,
          }}
        />
      </RedesignLocaleContext.Provider>,
    );

    // 英文模式下整棵 DOM 文本零漏中文
    expect(container.textContent).not.toMatch(CJK_RE);
    expect(
      screen.getByRole('heading', { level: 1, name: 'Usage' }),
    ).toBeInTheDocument();
    expect(screen.getByTestId('redesign-settings-item-usage')).toHaveAttribute(
      'aria-current',
      'page',
    );

    // 在设置目录点击其他分区可平滑切换并支持一键返回用量页
    await user.click(screen.getByTestId('redesign-settings-item-general'));
    expect(
      screen.getByTestId('settings-usage-other-tab-panel'),
    ).toBeInTheDocument();
    expect(container.textContent).not.toMatch(CJK_RE);

    await user.click(screen.getByRole('button', { name: 'Back to Usage' }));
    expect(screen.getByTestId('settings-usage-redesign')).toBeInTheDocument();
  });
});
