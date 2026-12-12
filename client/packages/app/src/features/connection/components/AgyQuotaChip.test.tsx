import { act, screen } from '@testing-library/react';
import axe from 'axe-core';
import { beforeEach, describe, expect, it } from 'vitest';

import {
  formatFetchedAge,
  formatResetCompact,
  formatResetDetailed,
  groupQuotaBuckets,
  quotaHealthLevel,
  shortenGroupName,
} from './agy-quota-utils';
import { AgyQuotaChip } from './AgyQuotaChip';

import type { AgyQuotaSnapshot } from '@/lib/api';
import { getPrefsActions } from '@/store/prefs';
import { renderWithProviders } from '@/testing/RenderWithProviders';

const NOW_MS = Date.parse('2026-12-12T10:00:00.000Z');

const OK_SNAPSHOT: AgyQuotaSnapshot = {
  status: 'ok',
  fetched_at: '2026-12-12T09:50:00.000Z',
  stale: false,
  error_message: null,
  most_constrained_percent: 22,
  buckets: [
    {
      id: 'gemini-weekly',
      group: 'Gemini models',
      label: 'Weekly',
      window: 'weekly',
      window_minutes: 10080,
      remaining_fraction: 0.78,
      used_percent: 22,
      resets_at: '2026-12-16T10:00:00.000Z',
    },
    {
      id: 'claude-5h',
      group: 'Claude models',
      label: '5h',
      window: '5h',
      window_minutes: 300,
      remaining_fraction: 0.92,
      used_percent: 8,
      resets_at: '2026-12-12T13:00:00.000Z',
    },
  ],
};

describe('agy-quota-utils', () => {
  it('shortens group names, computes health thresholds, and formats bilingual reset/stale times', () => {
    expect(shortenGroupName('Gemini models')).toBe('Gemini');
    expect(shortenGroupName('Claude models')).toBe('Claude');
    expect(shortenGroupName('Claude and GPT models')).toBe('Claude/GPT');
    expect(quotaHealthLevel(79)).toBe('healthy');
    expect(quotaHealthLevel(80)).toBe('warning');
    expect(quotaHealthLevel(89)).toBe('warning');
    expect(quotaHealthLevel(90)).toBe('critical');

    expect(formatResetCompact('2026-12-12T12:00:00.000Z', NOW_MS)).toBe('2h');
    expect(
      formatResetDetailed('2026-12-12T12:15:00.000Z', 'zh-CN', NOW_MS),
    ).toBe('将于 2 小时 15 分钟后重置');
    expect(formatResetDetailed('2026-12-12T12:15:00.000Z', 'en', NOW_MS)).toBe(
      'Resets in 2h 15m',
    );
    expect(formatFetchedAge('2026-12-12T09:25:00.000Z', 'zh-CN', NOW_MS)).toBe(
      '数据于 35 分钟前更新',
    );
    expect(formatFetchedAge('2026-12-12T09:25:00.000Z', 'en', NOW_MS)).toBe(
      'Updated 35m ago',
    );

    const groups = groupQuotaBuckets(OK_SNAPSHOT.buckets ?? []);
    expect(groups.map((g) => g.shortName)).toEqual(['Gemini', 'Claude']);
  });
});

describe('AgyQuotaChip (Orca tone="plain" 5 states)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  it('renders grouped pools with strictly uncolored 4px plain progress bars in normal state', async () => {
    const { container } = renderWithProviders(
      <AgyQuotaChip snapshot={OK_SNAPSHOT} nowMsOverride={NOW_MS} />,
    );

    const chip = screen.getByTestId('agy-quota-chip');
    expect(chip).toHaveTextContent('Gemini');
    expect(chip).toHaveTextContent('22%');
    expect(chip).toHaveTextContent('Claude');
    expect(chip).toHaveTextContent('8%');

    // Bottom bar 4px bars must NEVER use colored health tokens
    const bars = screen.getAllByTestId('agy-quota-chip-bar');
    expect(bars).toHaveLength(2);
    for (const bar of bars) {
      expect(bar.innerHTML).toContain('bg-muted-foreground/40');
      expect(bar.innerHTML).not.toContain('--success');
      expect(bar.innerHTML).not.toContain('--warning');
      expect(bar.innerHTML).not.toContain('--destructive');
    }

    const a11y = await axe.run(container, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(a11y.violations).toEqual([]);
  });

  it('renders stale cache warning icon, missing_credentials, rate_limited countdown, and loading states', () => {
    const first = renderWithProviders(
      <AgyQuotaChip
        snapshot={{ ...OK_SNAPSHOT, stale: true }}
        nowMsOverride={NOW_MS}
      />,
    );
    expect(screen.getByTestId('agy-quota-stale-icon')).toBeInTheDocument();
    expect(screen.getByTestId('agy-quota-chip')).toHaveTextContent('22%');
    first.unmount();

    const signedOut = renderWithProviders(
      <AgyQuotaChip
        snapshot={{
          status: 'missing_credentials',
          fetched_at: null,
          stale: false,
          error_message: null,
          most_constrained_percent: null,
          buckets: [],
        }}
        nowMsOverride={NOW_MS}
      />,
    );
    expect(screen.getByTestId('agy-quota-chip-signed-out')).toHaveTextContent(
      '未登录',
    );
    signedOut.unmount();

    const rateLimited = renderWithProviders(
      <AgyQuotaChip
        snapshot={{
          status: 'rate_limited',
          fetched_at: '2026-12-12T09:58:00.000Z',
          stale: false,
          error_message: 'RESOURCE_EXHAUSTED',
          most_constrained_percent: 100,
          buckets: [
            {
              id: 'g-5h',
              group: 'Gemini models',
              label: '5h',
              window: '5h',
              window_minutes: 300,
              remaining_fraction: 0,
              used_percent: 100,
              resets_at: '2026-12-12T12:00:00.000Z',
            },
          ],
        }}
        nowMsOverride={NOW_MS}
      />,
    );
    expect(screen.getByTestId('agy-quota-chip-rate-limited')).toHaveTextContent(
      '已达上限',
    );
    expect(screen.getByTestId('agy-quota-chip-rate-limited')).toHaveTextContent(
      '2h',
    );
    rateLimited.unmount();

    const loadingView = renderWithProviders(
      <AgyQuotaChip snapshot={null} loading nowMsOverride={NOW_MS} />,
    );
    expect(screen.getByTestId('agy-quota-chip-loading')).toHaveTextContent(
      '···',
    );
    loadingView.unmount();

    act(() => {
      getPrefsActions().setLocale('en');
    });
    renderWithProviders(
      <AgyQuotaChip
        snapshot={{
          status: 'missing_credentials',
          fetched_at: null,
          stale: false,
          error_message: null,
          most_constrained_percent: null,
          buckets: [],
        }}
        nowMsOverride={NOW_MS}
      />,
    );
    expect(screen.getByTestId('agy-quota-chip-signed-out')).toHaveTextContent(
      'Signed out',
    );
  });
});
