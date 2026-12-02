import {
  ArrowLeft,
  ArrowRight,
  Camera,
  ExternalLink,
  Globe,
  Laptop,
  Lock,
  MousePointerClick,
  RotateCw,
  X,
} from 'lucide-react';
import { useId, type KeyboardEvent } from 'react';

import { classifyUrlTrust, type UrlTrustKind } from './browser-types';

import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface BrowserToolbarProps {
  urlInput: string;
  committedUrl: string;
  urlError: string | null;
  canGoBack: boolean;
  canGoForward: boolean;
  loading: boolean;
  inspectMode: boolean;
  capturingScreenshot: boolean;
  onUrlInputChange: (next: string) => void;
  onUrlSubmit: () => void;
  onUrlBlur: () => void;
  onBack: () => void;
  onForward: () => void;
  onReloadOrStop: () => void;
  onToggleInspect: () => void;
  onAddScreenshot: () => void;
  onOpenExternal: () => void;
}

function TrustIcon({ kind, label }: { kind: UrlTrustKind; label: string }) {
  switch (kind) {
    case 'https':
      return (
        <Lock
          aria-label={label}
          className="size-3 shrink-0 text-success"
          data-trust="https"
        />
      );
    case 'localhost':
      return (
        <Laptop
          aria-label={label}
          className="size-3 shrink-0 text-running"
          data-trust="localhost"
        />
      );
    case 'http':
    case 'invalid':
      return (
        <Globe
          aria-label={label}
          className="size-3 shrink-0 text-muted-foreground"
          data-trust={kind}
        />
      );
  }
}

/**
 * Antigravity 极简单行浏览器顶栏：
 * 左侧 Back / Forward / Reload；中间胶囊地址栏；右侧仅 3 枚高频动作按钮（点选元素批注 / 截图入对话 / 外部浏览器打开）。
 */
export function BrowserToolbar({
  urlInput,
  committedUrl,
  urlError,
  canGoBack,
  canGoForward,
  loading,
  inspectMode,
  capturingScreenshot,
  onUrlInputChange,
  onUrlSubmit,
  onUrlBlur,
  onBack,
  onForward,
  onReloadOrStop,
  onToggleInspect,
  onAddScreenshot,
  onOpenExternal,
}: BrowserToolbarProps) {
  const { t } = useI18n();
  const inputId = useId();
  const errorId = useId();

  const trustKind = classifyUrlTrust(committedUrl || urlInput);
  const trustLabel =
    trustKind === 'https'
      ? t('browser.httpsSecure')
      : trustKind === 'localhost'
        ? t('browser.localhostDev')
        : t('browser.httpUnencrypted');

  const inspectLabel = inspectMode
    ? t('browser.inspectElementStop')
    : t('browser.inspectElement');

  const hasCommittedUrl = Boolean(committedUrl.trim());

  const handleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Enter') {
      event.preventDefault();
      onUrlSubmit();
    }
  };

  return (
    <div
      data-testid="browser-toolbar"
      className="relative min-w-0 border-b border-border bg-sidebar"
    >
      <div className="flex min-h-10 min-w-0 items-center gap-1.5 px-2 py-1.5">
        {/* Left: Back / Forward / Reload */}
        <div className="flex shrink-0 items-center gap-0.5">
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                disabled={!canGoBack}
                aria-label={t('browser.back')}
                onClick={onBack}
              >
                <ArrowLeft aria-hidden className="size-3.5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="bottom">{t('browser.back')}</TooltipContent>
          </Tooltip>

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                disabled={!canGoForward}
                aria-label={t('browser.forward')}
                onClick={onForward}
              >
                <ArrowRight aria-hidden className="size-3.5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="bottom">
              {t('browser.forward')}
            </TooltipContent>
          </Tooltip>

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                disabled={!hasCommittedUrl && !loading}
                aria-label={
                  loading ? t('browser.stopLoading') : t('browser.reload')
                }
                onClick={onReloadOrStop}
              >
                {loading ? (
                  <X aria-hidden className="size-3.5" />
                ) : (
                  <RotateCw aria-hidden className="size-3.5" />
                )}
              </Button>
            </TooltipTrigger>
            <TooltipContent side="bottom">
              {loading ? t('browser.stopLoading') : t('browser.reload')}
            </TooltipContent>
          </Tooltip>
        </div>

        {/* Center: Pill-shaped Omnibox URL Input */}
        <div
          className={cn(
            'flex h-7 min-w-0 flex-1 items-center gap-1.5 rounded-full border bg-muted px-3 focus-within:bg-background focus-within:ring-2 focus-within:ring-ring/25',
            urlError
              ? 'border-destructive focus-within:border-destructive'
              : 'border-border focus-within:border-ring',
          )}
        >
          <Tooltip>
            <TooltipTrigger asChild>
              <span className="inline-flex shrink-0 items-center">
                {loading ? (
                  <RotateCw
                    aria-label={t('browser.loadingTitle')}
                    className="size-3 shrink-0 animate-spin text-running"
                  />
                ) : (
                  <TrustIcon kind={trustKind} label={trustLabel} />
                )}
              </span>
            </TooltipTrigger>
            <TooltipContent side="bottom">
              {loading ? t('browser.loadingTitle') : trustLabel}
            </TooltipContent>
          </Tooltip>

          <label className="sr-only" htmlFor={inputId}>
            {t('browser.urlLabel')}
          </label>
          <input
            id={inputId}
            type="text"
            value={urlInput}
            onChange={(event) => {
              onUrlInputChange(event.target.value);
            }}
            onBlur={onUrlBlur}
            onKeyDown={handleKeyDown}
            placeholder={t('browser.urlPlaceholder')}
            aria-invalid={Boolean(urlError)}
            aria-describedby={urlError ? errorId : undefined}
            spellCheck={false}
            autoComplete="off"
            className="min-w-0 flex-1 border-0 bg-transparent font-mono text-xs text-foreground placeholder:font-sans placeholder:text-muted-foreground focus:outline-none"
          />
        </div>

        {/* Right: Exactly 3 Antigravity action buttons */}
        <div
          data-testid="browser-toolbar-actions"
          className="flex shrink-0 items-center gap-0.5"
        >
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                disabled={!hasCommittedUrl}
                aria-pressed={inspectMode}
                aria-label={inspectLabel}
                data-testid="browser-inspect-btn"
                onClick={onToggleInspect}
                className={cn(
                  inspectMode &&
                    'bg-primary/15 text-primary hover:bg-primary/20 hover:text-primary',
                )}
              >
                <MousePointerClick aria-hidden className="size-3.5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="bottom">{inspectLabel}</TooltipContent>
          </Tooltip>

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                disabled={!hasCommittedUrl || capturingScreenshot}
                aria-label={t('browser.addScreenshot')}
                data-testid="browser-screenshot-btn"
                onClick={onAddScreenshot}
              >
                <Camera aria-hidden className="size-3.5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="bottom">
              {t('browser.addScreenshot')}
            </TooltipContent>
          </Tooltip>

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                disabled={!hasCommittedUrl}
                aria-label={t('browser.openExternal')}
                data-testid="browser-external-btn"
                onClick={onOpenExternal}
              >
                <ExternalLink aria-hidden className="size-3.5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="bottom">
              {t('browser.openExternal')}
            </TooltipContent>
          </Tooltip>
        </div>
      </div>

      {/* 2px slim progress hairline while navigating */}
      {loading ? (
        <div
          aria-hidden
          data-testid="browser-loading-bar"
          className="pointer-events-none absolute inset-x-0 bottom-0 h-0.5 bg-running motion-safe:animate-pulse"
        />
      ) : null}

      {urlError ? (
        <p
          id={errorId}
          role="alert"
          className="border-t border-destructive/25 bg-destructive/10 px-3 py-1 text-xs text-destructive"
        >
          {urlError}
        </p>
      ) : null}
    </div>
  );
}
