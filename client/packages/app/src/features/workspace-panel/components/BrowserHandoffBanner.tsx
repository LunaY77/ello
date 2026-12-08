import { Check, Hand, KeyRound, ShieldAlert, X } from 'lucide-react';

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
 * 浏览器控制权与原子人工接管提示条（对接 BE-Wave 1 `control_owner` / `control_epoch`）：
 * 1. Agent 正在操控态（`control_owner === 'agent'` 且 `agentActive`）：渲染安静紧凑状态条与「接管控制」按钮；
 * 2. Agent 请求人工介入（`browser.handoff_required`）或用户主动抢占后（`control_owner === 'human'`）：
 *    采用 Batch 1 `--warning-surface` / `--warning-dot` Token 渲染沉稳提示横幅，提供取消与完成交回 Agent 动作。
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

  // Mode 1: Agent is actively controlling the page — compact quiet status bar with atomic takeover button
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
            className="size-1.5 shrink-0 rounded-full bg-[var(--running)]"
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

  // Mode 2: Agent requested handoff (Passkey/2FA/CAPTCHA) OR human took over control
  const isRequestedHandoff = handoff !== null;
  const reasonLabel = isRequestedHandoff
    ? t(handoffReasonMessageKey(handoff.reason))
    : null;
  const description = isRequestedHandoff
    ? handoff.message?.trim() ||
      t('browser.handoffDefaultMsg', { origin: handoff.origin })
    : t('browser.humanControllingDesc');

  const isAuthReason =
    isRequestedHandoff &&
    (handoff.reason === 'passkey' || handoff.reason === 'login');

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
      data-browser-tab-id={resolvedTabId}
      data-control-owner="human"
      data-control-epoch={controlEpoch}
      className="flex min-w-0 flex-wrap items-start justify-between gap-2.5 border-b border-[var(--warning-dot)]/35 bg-[var(--warning-surface)] px-3 py-2"
    >
      <div className="flex min-w-[min(100%,200px)] flex-1 items-start gap-2">
        <span
          aria-hidden
          className="mt-0.5 inline-grid size-6 shrink-0 place-items-center rounded-md bg-[var(--warning-dot)]/15 text-[var(--warning)]"
        >
          {isRequestedHandoff ? (
            isAuthReason ? (
              <KeyRound className="size-3.5" />
            ) : (
              <ShieldAlert className="size-3.5" />
            )
          ) : (
            <Hand className="size-3.5" />
          )}
        </span>

        <div className="min-w-0 flex-1 space-y-0.5">
          <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
            <span className="text-xs font-semibold text-foreground">
              {isRequestedHandoff
                ? t('browser.handoffBadge')
                : t('browser.humanControlling')}
            </span>
            {reasonLabel ? (
              <span className="text-xs font-medium text-muted-foreground">
                {reasonLabel}
              </span>
            ) : null}
            {isRequestedHandoff && handoff.origin ? (
              <span
                title={handoff.origin}
                className="max-w-full truncate font-mono text-2xs text-muted-foreground"
              >
                {handoff.origin}
              </span>
            ) : null}
          </div>
          <p className="text-xs leading-relaxed text-foreground/90">
            {description}
          </p>
        </div>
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
          <Check aria-hidden className="size-3" />
          {isRequestedHandoff
            ? t('browser.handoffContinue')
            : t('browser.handoffResumeAction')}
        </Button>
      </div>
    </section>
  );
}
