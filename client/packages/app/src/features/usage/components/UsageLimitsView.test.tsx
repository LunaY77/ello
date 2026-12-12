import { act, screen } from '@testing-library/react';
import { beforeEach, describe, expect, it } from 'vitest';

import { emptyUsageReport } from '../model/usage-data';

import { UsageLimitsView } from './UsageLimitsView';

import { getPrefsActions } from '@/store/prefs';
import { renderWithProviders } from '@/testing/RenderWithProviders';

describe('UsageLimitsView quota_percent support (RFC-1C §3.2)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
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
});
