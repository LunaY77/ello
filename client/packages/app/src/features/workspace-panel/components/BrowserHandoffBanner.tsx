import { Check, KeyRound, ShieldAlert, X } from 'lucide-react';

import { handoffReasonMessageKey } from './browser-types';

import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';
import type { BrowserHandoffEvent } from '@/lib/desktop';

export interface BrowserHandoffBannerProps {
  handoff: BrowserHandoffEvent;
  submitting?: boolean;
  onContinue: () => void;
  onCancel: () => void;
}

/**
 * Passkey / 2FA / CAPTCHA / 登录人工接管提示条（`browser.handoff_required`）。
 * 采用冷静、非恐吓式语义强调色停靠在视口上方，不遮挡用户直接操作页面。
 */
export function BrowserHandoffBanner({
  handoff,
  submitting = false,
  onContinue,
  onCancel,
}: BrowserHandoffBannerProps) {
  const { t } = useI18n();
  const reasonLabel = t(handoffReasonMessageKey(handoff.reason));
  const description =
    handoff.message?.trim() ||
    t('browser.handoffDefaultMsg', { origin: handoff.origin });

  const isAuthReason =
    handoff.reason === 'passkey' || handoff.reason === 'login';

  return (
    <section
      role="status"
      aria-live="polite"
      aria-label={t('browser.handoffBadge')}
      data-testid="browser-handoff-banner"
      data-browser-tab-id={handoff.browser_tab_id}
      style={{
        backgroundColor: 'color-mix(in oklab, var(--running) 10%, var(--card))',
        borderColor: 'color-mix(in oklab, var(--running) 30%, var(--border))',
      }}
      className="flex min-w-0 flex-wrap items-start justify-between gap-2.5 border-b px-3 py-2.5"
    >
      <div className="flex min-w-[min(100%,220px)] flex-1 items-start gap-2.5">
        <span
          aria-hidden
          style={{
            backgroundColor:
              'color-mix(in oklab, var(--running) 16%, transparent)',
          }}
          className="mt-0.5 inline-grid size-6 shrink-0 place-items-center rounded-md text-running"
        >
          {isAuthReason ? (
            <KeyRound className="size-3.5" />
          ) : (
            <ShieldAlert className="size-3.5" />
          )}
        </span>

        <div className="min-w-0 flex-1 space-y-0.5">
          <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
            <span className="text-xs font-semibold text-foreground">
              {t('browser.handoffBadge')}
            </span>
            <span className="text-xs font-medium text-muted-foreground">
              {reasonLabel}
            </span>
            <span className="max-w-full truncate font-mono text-2xs text-muted-foreground">
              {handoff.origin}
            </span>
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
          onClick={onCancel}
        >
          <X aria-hidden className="size-3" />
          {t('browser.handoffCancel')}
        </Button>
        <Button
          type="button"
          variant="default"
          size="xs"
          disabled={submitting}
          onClick={onContinue}
        >
          <Check aria-hidden className="size-3" />
          {t('browser.handoffContinue')}
        </Button>
      </div>
    </section>
  );
}
