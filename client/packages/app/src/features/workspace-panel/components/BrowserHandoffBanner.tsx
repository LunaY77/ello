import { Check, Download, Hand, X } from 'lucide-react';

import type { BrowserControlOwner } from './browser-handoff-api';
import {
  extractHandoffDomain,
  formatDownloadBytes,
  isDownloadHandoffEvent,
  resolveHandoffReasonLabel,
} from './browser-types';

import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';
import type { AttributedBrowserHandoffEvent } from '@/lib/desktop';

export interface BrowserDownloadBannerProps {
  browserTabId?: string;
  domain?: string;
  filename: string;
  sizeBytes?: number | null;
  initiatedByBotName?: string | null;
  triggerAction?: string | null;
  submitting?: boolean;
  onAllow?: () => void;
  onBlock?: () => void;
}

/**
 * Agent 触发文件下载的来源归属确认条：
 * 严格遵循 `.security-surface` 中性底 + `7px bg-warning-dot`（零大面积琥珀铺底），
 * 明确展示触发 Bot 纯名、动作 `download`、文件名与体积，支持一键拦截或允许下载。
 */
export function BrowserDownloadBanner({
  browserTabId = '',
  domain = '',
  filename,
  sizeBytes,
  initiatedByBotName,
  triggerAction = 'download',
  submitting = false,
  onAllow,
  onBlock,
}: BrowserDownloadBannerProps) {
  const { pick } = useI18n();
  const botName = initiatedByBotName?.trim().replace(/^@+/, '') || '';
  const sizeLabel = formatDownloadBytes(sizeBytes);
  const actionLabel = triggerAction?.trim() || 'download';

  return (
    <section
      role="status"
      aria-live="polite"
      aria-label={pick({ zh: '确认下载文件', en: 'Confirm file download' })}
      data-testid="browser-download-banner"
      data-browser-tab-id={browserTabId}
      className="security-surface flex min-w-0 flex-wrap items-center justify-between gap-2.5 rounded-none border-x-0 border-t-0 border-b border-border px-3 py-2"
    >
      <div className="flex min-w-[min(100%,200px)] flex-1 items-start gap-2">
        <span
          aria-hidden
          data-testid="browser-download-warning-dot"
          className="mt-1.5 size-[7px] shrink-0 rounded-full bg-warning-dot"
        />

        <div className="min-w-0 flex-1 space-y-0.5">
          <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
            <span className="text-xs font-semibold text-foreground">
              {pick({ zh: '确认下载文件', en: 'Confirm file download' })}
            </span>
            {domain ? (
              <span
                title={domain}
                className="max-w-full truncate font-mono text-[11px] text-muted-foreground"
              >
                {domain}
              </span>
            ) : null}
          </div>

          <div
            data-testid="browser-download-attribution"
            className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs text-muted-foreground"
          >
            {botName ? (
              <>
                <span>
                  {pick({ zh: '由', en: 'By' })}{' '}
                  <span className="font-medium text-foreground">{botName}</span>{' '}
                  {pick({ zh: '发起', en: '' })}
                </span>
                <span aria-hidden>·</span>
              </>
            ) : null}
            <span className="inline-flex items-center gap-1">
              <span>{pick({ zh: '动作:', en: 'Action:' })}</span>
              <code className="rounded bg-muted px-1 py-0.25 font-mono text-[11px] text-foreground">
                {actionLabel}
              </code>
            </span>
            <span aria-hidden>·</span>
            <span className="truncate font-medium text-foreground">
              {filename}
            </span>
            {sizeLabel ? (
              <span className="shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums">
                {sizeLabel}
              </span>
            ) : null}
          </div>
        </div>
      </div>

      <div className="flex shrink-0 flex-wrap items-center gap-1.5">
        <Button
          type="button"
          variant="ghost"
          size="xs"
          disabled={submitting}
          data-testid="browser-download-block-btn"
          onClick={onBlock}
        >
          <X aria-hidden className="size-3" />
          {pick({ zh: '拦截', en: 'Block' })}
        </Button>
        <Button
          type="button"
          variant="default"
          size="xs"
          loading={submitting}
          data-testid="browser-download-allow-btn"
          onClick={onAllow}
        >
          <Download aria-hidden className="size-3" />
          {pick({ zh: '允许下载', en: 'Allow download' })}
        </Button>
      </div>
    </section>
  );
}

export interface BrowserHandoffBannerProps {
  browserTabId?: string;
  controlOwner?: BrowserControlOwner;
  controlEpoch?: number;
  agentActive?: boolean;
  handoff?: AttributedBrowserHandoffEvent | null;
  submitting?: boolean;
  onTakeover?: () => void;
  onContinue?: () => void;
  onCancel?: () => void;
}

/**
 * 浏览器控制权与原子人工接管提示条（绑定 `control_owner` / `control_epoch`）：
 * 1. Agent 正在操控态（`control_owner === 'agent'` 且 `agentActive`）：渲染安静紧凑状态条与「接管控制」按钮；
 * 2. Agent 触发文件下载拦截（`category === 'download'` 或含 `filename`）：委托 `BrowserDownloadBanner` 呈现完整归属确认条；
 * 3. Agent 请求人工介入（`browser.handoff_required`）或用户主动抢占后（`control_owner === 'human'`）：
 *    严格使用 `.security-surface` 中性底 + `7px` 暖琥珀圆点（`bg-warning-dot`，零大面积琥珀铺底），
 *    单行展示触发 Bot 纯名、动作芯片与终端用户可读原因短语（严禁裸露内部英文规则码）。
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
  const { t, pick, locale } = useI18n();
  const lang = locale.startsWith('en') ? 'en' : 'zh';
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

  // Mode 2: Agent-triggered file download confirmation
  if (handoff && isDownloadHandoffEvent(handoff)) {
    return (
      <BrowserDownloadBanner
        browserTabId={resolvedTabId}
        domain={extractHandoffDomain(handoff)}
        filename={
          handoff.filename?.trim() ||
          pick({ zh: '未命名文件', en: 'Unnamed file' })
        }
        sizeBytes={handoff.size_bytes}
        initiatedByBotName={handoff.initiated_by_bot_name}
        triggerAction={handoff.trigger_action ?? 'download'}
        submitting={submitting}
        onAllow={onContinue}
        onBlock={onCancel}
      />
    );
  }

  // Mode 3: Agent requested handoff (Passkey/2FA/CAPTCHA/Payment) OR human took over control
  const isRequestedHandoff = handoff !== null;
  const domain = isRequestedHandoff
    ? handoff.domain?.trim() ||
      (handoff.origin && handoff.origin !== 'unknown'
        ? handoff.origin.trim()
        : '')
    : '';
  const botName = isRequestedHandoff
    ? handoff.initiated_by_bot_name?.trim().replace(/^@+/, '') || ''
    : '';
  const triggerAction = isRequestedHandoff
    ? handoff.trigger_action?.trim() || ''
    : '';
  const reasonPhrase = isRequestedHandoff
    ? resolveHandoffReasonLabel(handoff, lang)
    : null;
  const hasExplicitAttribution = Boolean(botName || triggerAction);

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
      className="security-surface flex min-w-0 flex-wrap items-center justify-between gap-2.5 rounded-none border-x-0 border-t-0 border-b border-border px-3 py-2"
    >
      <div className="flex min-w-[min(100%,200px)] flex-1 items-start gap-2">
        <span
          aria-hidden
          data-testid="browser-handoff-warning-dot"
          className="mt-1.5 size-[7px] shrink-0 rounded-full bg-warning-dot"
        />

        <div className="min-w-0 flex-1 space-y-0.5">
          <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
            <span className="text-xs font-semibold text-foreground">
              {isRequestedHandoff
                ? t('browser.handoffBadge')
                : t('browser.humanControlling')}
            </span>
            {domain ? (
              <span
                title={handoff?.origin || domain}
                className="max-w-full truncate font-mono text-[11px] text-muted-foreground"
              >
                {domain}
              </span>
            ) : null}
          </div>

          {isRequestedHandoff ? (
            <div
              data-testid="browser-handoff-attribution"
              className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs text-muted-foreground"
            >
              {botName ? (
                <>
                  <span>
                    {pick({ zh: '由', en: 'By' })}{' '}
                    <span className="font-medium text-foreground">
                      {botName}
                    </span>{' '}
                    {pick({ zh: '发起', en: '' })}
                  </span>
                  <span aria-hidden>·</span>
                </>
              ) : null}
              {triggerAction ? (
                <>
                  <span className="inline-flex items-center gap-1">
                    <span>{pick({ zh: '动作:', en: 'Action:' })}</span>
                    <code className="rounded bg-muted px-1 py-0.25 font-mono text-[11px] text-foreground">
                      {triggerAction}
                    </code>
                  </span>
                  <span aria-hidden>·</span>
                </>
              ) : null}
              {reasonPhrase ? (
                <span>
                  {pick({ zh: '原因: ', en: 'Reason: ' })}
                  <span className="text-foreground/90">{reasonPhrase}</span>
                </span>
              ) : null}
              {!hasExplicitAttribution &&
              handoff.message?.trim() &&
              !/^[A-Z][A-Z0-9_]{2,}$/.test(handoff.message.trim()) ? (
                <>
                  <span aria-hidden>·</span>
                  <span className="truncate text-foreground/85">
                    {handoff.message.trim()}
                  </span>
                </>
              ) : null}
            </div>
          ) : (
            <p className="text-xs leading-relaxed text-muted-foreground">
              {t('browser.humanControllingDesc')}
            </p>
          )}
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
