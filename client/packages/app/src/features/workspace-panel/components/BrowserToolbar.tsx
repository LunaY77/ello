import {
  ArrowLeft,
  ArrowRight,
  ChevronDown,
  Copy,
  ExternalLink,
  Globe,
  Laptop,
  Lock,
  RotateCw,
  TerminalSquare,
  UserRound,
  X,
} from 'lucide-react';
import { useId, type KeyboardEvent } from 'react';

import {
  classifyUrlTrust,
  localizedProfileName,
  type UrlTrustKind,
} from './browser-types';

import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import type { BrowserProfile } from '@/lib/desktop';
import { cn } from '@/utils/cn';

export interface BrowserToolbarProps {
  urlInput: string;
  committedUrl: string;
  urlError: string | null;
  canGoBack: boolean;
  canGoForward: boolean;
  loading: boolean;
  devToolsOpen: boolean;
  profiles: readonly BrowserProfile[];
  activeProfile: BrowserProfile;
  onUrlInputChange: (next: string) => void;
  onUrlSubmit: () => void;
  onUrlBlur: () => void;
  onBack: () => void;
  onForward: () => void;
  onReloadOrStop: () => void;
  onSelectProfile: (profileId: string) => void;
  onToggleDevTools: () => void;
  onOpenExternal: () => void;
  onCopyUrl: () => void;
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

export function BrowserToolbar({
  urlInput,
  committedUrl,
  urlError,
  canGoBack,
  canGoForward,
  loading,
  devToolsOpen,
  profiles,
  activeProfile,
  onUrlInputChange,
  onUrlSubmit,
  onUrlBlur,
  onBack,
  onForward,
  onReloadOrStop,
  onSelectProfile,
  onToggleDevTools,
  onOpenExternal,
  onCopyUrl,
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

  const activeProfileLabel = localizedProfileName(activeProfile, t);

  const handleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Enter') {
      event.preventDefault();
      onUrlSubmit();
    }
  };

  return (
    <div className="@container min-w-0 border-b border-border bg-sidebar">
      <div className="flex min-h-10 min-w-0 items-center gap-1 px-2 py-1.5">
        {/* Back / Forward / Reload */}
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

        {/* Omnibox URL Input */}
        <div
          className={cn(
            'flex h-7 min-w-0 flex-1 items-center gap-1.5 rounded-md border bg-muted px-2 focus-within:bg-background focus-within:ring-2 focus-within:ring-ring/25',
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

        {/* Right Actions: Profile Switcher, DevTools, Copy/External */}
        <div className="flex shrink-0 items-center gap-0.5">
          <DropdownMenu>
            <Tooltip>
              <TooltipTrigger asChild>
                <DropdownMenuTrigger asChild>
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    aria-label={`${t('browser.profile')}: ${activeProfileLabel}`}
                    className="h-7 max-w-[116px] gap-1 px-1.5 text-xs font-medium text-muted-foreground hover:text-foreground"
                  >
                    <UserRound aria-hidden className="size-3.5 shrink-0" />
                    <span className="hidden min-w-0 truncate @[420px]:inline">
                      {activeProfileLabel}
                    </span>
                    <ChevronDown
                      aria-hidden
                      className="size-3 shrink-0 opacity-70"
                    />
                  </Button>
                </DropdownMenuTrigger>
              </TooltipTrigger>
              <TooltipContent side="bottom">
                {t('browser.profile')}: {activeProfileLabel}
              </TooltipContent>
            </Tooltip>

            <DropdownMenuContent align="end" className="w-56">
              <DropdownMenuLabel className="text-xs font-semibold text-muted-foreground">
                {t('browser.profile')}
              </DropdownMenuLabel>
              <DropdownMenuSeparator />
              <DropdownMenuRadioGroup
                value={activeProfile.id}
                onValueChange={onSelectProfile}
              >
                {profiles.map((profile) => {
                  const displayName = localizedProfileName(profile, t);
                  return (
                    <DropdownMenuRadioItem
                      key={profile.id}
                      value={profile.id}
                      className="flex flex-col items-start gap-0.5 py-1.5"
                    >
                      <span className="max-w-full truncate text-xs font-medium text-foreground">
                        {displayName}
                      </span>
                      <span className="max-w-full truncate font-mono text-2xs text-muted-foreground">
                        {profile.partitionKey}
                      </span>
                    </DropdownMenuRadioItem>
                  );
                })}
              </DropdownMenuRadioGroup>
            </DropdownMenuContent>
          </DropdownMenu>

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-pressed={devToolsOpen}
                aria-label={
                  devToolsOpen
                    ? t('browser.devToolsOpen')
                    : t('browser.devToolsClosed')
                }
                onClick={onToggleDevTools}
                className={cn(devToolsOpen && 'bg-accent text-foreground')}
              >
                <TerminalSquare aria-hidden className="size-3.5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="bottom">
              {devToolsOpen
                ? t('browser.devToolsOpen')
                : t('browser.devToolsClosed')}
            </TooltipContent>
          </Tooltip>

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                disabled={!committedUrl}
                aria-label={t('browser.copyUrl')}
                onClick={onCopyUrl}
              >
                <Copy aria-hidden className="size-3.5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="bottom">
              {t('browser.copyUrl')}
            </TooltipContent>
          </Tooltip>

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                disabled={!committedUrl}
                aria-label={t('browser.openExternal')}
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
