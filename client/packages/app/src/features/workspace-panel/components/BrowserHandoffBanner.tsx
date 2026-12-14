import { Hand, X } from 'lucide-react';

import type { BrowserControlOwner } from './browser-handoff-api';
import { handoffReasonMessageKey } from './browser-types';

import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';
import type { BrowserHandoffEvent } from '@/lib/desktop';

export interface BrowserHandoffBannerProps {
  browserTabId?: string;
  controlOwner?: BrowserControlOwner;
  controlEpoch?: number;
  agentActive?: boolean;
  handoff?: BrowserHandoffEvent | null;
  submitting?: boolean;
  onTakeover?: () => void;
  onContinue?: () => void;
  onCancel?: () => void;
}

/**
 * 浏览器控制权与原子人工接管提示条（严格遵守视觉红线）：
 * 1. Agent 正在操控态（`control_owner === 'agent'` 且 `agentActive`）：渲染安静单行状态条与「接管控制」按钮；
 * 2. Agent 请求人工介入（`browser.handoff_required`）或用户主动抢占后（`control_owner === 'human'`）：
 *    采用克制单色 `.security-surface` + `7px` 状态点，零大面积琥珀底色、零下方灰色解释小字，
 *    提供取消与「我已完成，交回给 Bot ▶」一键恢复并唤醒会话动作。
 */
export function BrowserHandoffBanner({
  browserTabId,
  controlOwner = 'agent',
  controlEpoch = 0,
  agentActive = false,
  handoff = null,
  submitting = false,
  onTakeover,
  onContinue,
  onCancel,
}: BrowserHandoffBannerProps) {
  const { t } = useI18n();
  const resolvedTabId = handoff?.browser_tab_id ?? browserTabId ?? '';

  // Mode 1: Agent is actively controlling the page — quiet compact status bar with takeover button
  if (!handoff && controlOwner === 'agent') {
    if (!agentActive) return null;
    return (
      <section
        role="status"
        aria-live="polite"
        aria-label={t('browser.agentControlling')}
        data-testid="browser-agent-control-bar"
        data-browser-tab-id={resolvedTabId}
        data-control-owner="agent"
        data-control-epoch={controlEpoch}
        className="flex min-w-0 flex-wrap items-center justify-between gap-2 border-b border-border bg-card px-3 py-1.5"
      >
        <div className="flex min-w-0 items-center gap-2">
          <span
            aria-hidden
            className="size-[7px] shrink-0 rounded-full bg-[var(--running)]"
          />
          <span className="truncate text-xs font-medium text-foreground">
            {t('browser.agentControlling')}
          </span>
        </div>

        <Button
          type="button"
          variant="outline"
          size="xs"
          loading={submitting}
          data-testid="browser-takeover-btn"
          onClick={onTakeover}
        >
          <Hand aria-hidden className="size-3" />
          {t('browser.takeoverControl')}
        </Button>
      </section>
    );
  }

  // Mode 2: Agent requested handoff (18 boundaries) OR human took over control
  // Strictly monochrome .security-surface + 7px status dot, zero amber background fill, zero gray subtext below.
  const isRequestedHandoff = handoff !== null;
  const reasonLabel = isRequestedHandoff
    ? t(handoffReasonMessageKey(handoff.reason))
    : null;

  return (
    <section
      role="status"
      aria-live="polite"
      aria-label={
        isRequestedHandoff
          ? t('browser.handoffBadge')
          : t('browser.humanControlling')
      }
      data-testid="browser-handoff-banner"
      data-security-surface="true"
      data-browser-tab-id={resolvedTabId}
      data-control-owner="human"
      data-control-epoch={controlEpoch}
      className="security-surface flex min-w-0 flex-wrap items-center justify-between gap-x-3 gap-y-1.5 border-b border-[var(--sec-border)] bg-[var(--sec-surface)] px-3 py-1.5 text-[var(--sec-fg)]"
    >
      <div className="flex min-w-[180px] flex-1 flex-wrap items-center gap-x-2 gap-y-0.5 overflow-hidden">
        <span
          aria-hidden
          data-testid="browser-handoff-status-dot"
          className="size-[7px] shrink-0 rounded-full bg-[var(--sec-dot-amber)]"
        />
        <span className="shrink-0 text-xs font-semibold text-[var(--sec-fg)]">
          {isRequestedHandoff
            ? t('browser.handoffBadge')
            : t('browser.humanControlling')}
        </span>
        {reasonLabel ? (
          <span className="shrink-0 text-xs font-medium text-[var(--sec-fg)]">
            {reasonLabel}
          </span>
        ) : null}
        {isRequestedHandoff && handoff.origin ? (
          <span
            title={handoff.origin}
            className="min-w-0 truncate font-mono text-2xs text-[var(--sec-fg)]/75"
          >
            {handoff.origin}
          </span>
        ) : null}
      </div>

      <div className="flex shrink-0 flex-wrap items-center gap-1.5">
        <Button
          type="button"
          variant="ghost"
          size="xs"
          disabled={submitting}
          data-testid="browser-handoff-cancel-btn"
          onClick={onCancel}
        >
          <X aria-hidden className="size-3" />
          {t('browser.handoffCancel')}
        </Button>
        <Button
          type="button"
          variant="default"
          size="xs"
          loading={submitting}
          data-testid="browser-handoff-resume-btn"
          onClick={onContinue}
        >
          {isRequestedHandoff
            ? t('browser.handoffContinue')
            : t('browser.handoffResumeAction')}
        </Button>
      </div>
    </section>
  );
}
