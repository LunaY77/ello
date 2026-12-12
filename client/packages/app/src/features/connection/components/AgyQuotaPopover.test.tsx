import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { AgyQuotaPopover, AgyQuotaPopoverPanel } from './AgyQuotaPopover';

import type { AgyQuotaSnapshot } from '@/lib/api';
import {
  getOverlaysActions,
  getOverlaysState,
  resetOverlaysState,
} from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { renderWithProviders } from '@/testing/RenderWithProviders';

const NOW_MS = Date.parse('2026-12-12T10:00:00.000Z');

const MULTI_HEALTH_SNAPSHOT: AgyQuotaSnapshot = {
  status: 'ok',
  fetched_at: '2026-12-12T09:50:00.000Z',
  stale: false,
  error_message: null,
  most_constrained_percent: 94,
  buckets: [
    {
      id: 'gemini-5h',
      group: 'Gemini models',
      label: '5h',
      window: '5h',
      window_minutes: 300,
      remaining_fraction: 0.06,
      used_percent: 94,
      resets_at: '2026-12-12T11:30:00.000Z',
    },
    {
      id: 'gemini-weekly',
      group: 'Gemini models',
      label: 'Weekly',
      window: 'weekly',
      window_minutes: 10080,
      remaining_fraction: 0.16,
      used_percent: 84,
      resets_at: '2026-12-16T10:00:00.000Z',
    },
    {
      id: 'claude-5h',
      group: 'Claude models',
      label: '5h',
      window: '5h',
      window_minutes: 300,
      remaining_fraction: 0.78,
      used_percent: 22,
      resets_at: '2026-12-12T13:00:00.000Z',
    },
  ],
};

describe('AgyQuotaPopover & AgyQuotaPopoverPanel (RFC-1C §3.3)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    resetOverlaysState();
  });

  it('toggles Used / Remaining percentages while preserving used-based health tones and triggers refresh/navigation', async () => {
    const user = userEvent.setup();
    const onRefresh = vi.fn();
    const onOpenUsage = vi.fn();
    const onOpenEngines = vi.fn();

    const { container } = renderWithProviders(
      <AgyQuotaPopoverPanel
        snapshot={MULTI_HEALTH_SNAPSHOT}
        nowMsOverride={NOW_MS}
        onRefresh={onRefresh}
        onOpenUsage={onOpenUsage}
        onOpenEngines={onOpenEngines}
      />,
    );

    // Default Used mode
    expect(screen.getByTestId('agy-bucket-pct-gemini-5h')).toHaveTextContent(
      '94%',
    );
    expect(
      screen.getByTestId('agy-bucket-pct-gemini-weekly'),
    ).toHaveTextContent('84%');
    expect(screen.getByTestId('agy-bucket-pct-claude-5h')).toHaveTextContent(
      '22%',
    );

    const bars = screen.getAllByRole('progressbar');
    expect(bars[0]).toHaveAttribute('data-health', 'critical');
    expect(bars[1]).toHaveAttribute('data-health', 'warning');
    expect(bars[2]).toHaveAttribute('data-health', 'healthy');

    // Toggle to Remaining mode -> numbers invert, health tone stays tied to used_percent
    await user.click(screen.getByTestId('agy-quota-mode-remaining'));
    expect(screen.getByTestId('agy-bucket-pct-gemini-5h')).toHaveTextContent(
      '6%',
    );
    expect(screen.getByTestId('agy-bucket-pct-claude-5h')).toHaveTextContent(
      '78%',
    );
    expect(bars[0]).toHaveAttribute('data-health', 'critical');
    expect(bars[2]).toHaveAttribute('data-health', 'healthy');

    await user.click(screen.getByTestId('agy-quota-refresh-btn'));
    expect(onRefresh).toHaveBeenCalledTimes(1);

    await user.click(screen.getByTestId('agy-quota-open-usage'));
    expect(onOpenUsage).toHaveBeenCalledTimes(1);

    await user.click(screen.getByTestId('agy-quota-open-engines'));
    expect(onOpenEngines).toHaveBeenCalledTimes(1);

    const a11y = await axe.run(container, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(a11y.violations).toEqual([]);
  });

  it('opens upward from AgyQuotaChip, balances native browser occlusion count, and navigates to Usage & Engines', async () => {
    const user = userEvent.setup();
    renderWithProviders(
      <AgyQuotaPopover
        snapshot={MULTI_HEALTH_SNAPSHOT}
        nowMsOverride={NOW_MS}
      />,
    );

    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    await user.click(screen.getByTestId('agy-quota-chip'));
    expect(await screen.findByTestId('agy-quota-popover')).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    await user.click(screen.getByTestId('agy-quota-open-usage'));
    expect(getOverlaysState().dialog).toBe('usage');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // Re-open and jump to Settings -> Engines
    getOverlaysActions().openDialog(null);
    await user.click(screen.getByTestId('agy-quota-chip'));
    await user.click(await screen.findByTestId('agy-quota-open-engines'));
    expect(getOverlaysState().settingsTab).toBe('engines');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('renders inline Google sign-in CTA when missing_credentials and stale notice when stale', async () => {
    const user = userEvent.setup();
    const onSignIn = vi.fn();
    const first = renderWithProviders(
      <AgyQuotaPopoverPanel
        snapshot={{
          status: 'missing_credentials',
          fetched_at: null,
          stale: false,
          error_message: null,
          most_constrained_percent: null,
          buckets: [],
        }}
        nowMsOverride={NOW_MS}
        onSignIn={onSignIn}
      />,
    );

    await user.click(screen.getByTestId('agy-quota-signin-btn'));
    expect(onSignIn).toHaveBeenCalledTimes(1);
    first.unmount();

    renderWithProviders(
      <AgyQuotaPopoverPanel
        snapshot={{
          ...MULTI_HEALTH_SNAPSHOT,
          fetched_at: '2026-12-12T09:15:00.000Z',
          stale: true,
        }}
        nowMsOverride={NOW_MS}
      />,
    );
    expect(screen.getByTestId('agy-quota-stale-notice')).toHaveTextContent(
      '数据于 45 分钟前更新，上次刷新失败',
    );
  });
});
