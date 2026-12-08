import {
  ArrowLeft,
  ArrowRight,
  Camera,
  Code2,
  ExternalLink,
  Globe,
  Laptop,
  Lock,
  MoreHorizontal,
  MousePointerClick,
  Plus,
  RotateCw,
  X,
} from 'lucide-react';
import {
  useEffect,
  useId,
  useRef,
  useState,
  type KeyboardEvent,
  type RefObject,
} from 'react';

import { classifyUrlTrust, type UrlTrustKind } from './browser-types';

import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import { getUiState } from '@/store/ui';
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
  devtoolsOpen?: boolean;
  urlInputRef?: RefObject<HTMLInputElement | null>;
  onUrlInputChange: (next: string) => void;
  onUrlSubmit: () => void;
  onUrlBlur: () => void;
  onBack: () => void;
  onForward: () => void;
  onReloadOrStop: () => void;
  onToggleInspect: () => void;
  onAddScreenshot: () => void;
  onOpenExternal: () => void;
  onToggleDevTools?: () => void;
  onNewSubTab?: () => void;
  onMoreMenuOpenChange?: (open: boolean) => void;
}

function TrustIcon({ kind, label }: { kind: UrlTrustKind; label: string }) {
  switch (kind) {
    case 'https':
      return (
        <Lock
          aria-label={label}
          className="size-3 shrink-0 text-foreground/75"
          data-trust="https"
        />
      );
    case 'localhost':
      return (
        <Laptop
          aria-label={label}
          className="size-3 shrink-0 text-muted-foreground"
          data-trust="localhost"
        />
      );
    case 'http':
    case 'invalid':
      return (
        <Globe
          aria-label={label}
          className="size-3 shrink-0 text-muted-foreground/75"
          data-trust={kind}
        />
      );
  }
}

/**
 * Antigravity 极简单行 36px 浏览器顶栏：
 * 左侧 Back / Forward / Reload(Stop)（size-7）；
 * 中间 h-7 圆角地址栏（95% 中性单色发丝边，320px 窄右栏不压扁）；
 * 右侧精准 3 枚高频动作钮（Inspect 元素批注 / Screenshot 截图入对话 / ⋯ 更多菜单收口外部打开与 Detach DevTools）。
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
  devtoolsOpen = false,
  urlInputRef,
  onUrlInputChange,
  onUrlSubmit,
  onUrlBlur,
  onBack,
  onForward,
  onReloadOrStop,
  onToggleInspect,
  onAddScreenshot,
  onOpenExternal,
  onToggleDevTools,
  onNewSubTab,
  onMoreMenuOpenChange,
}: BrowserToolbarProps) {
  const { t } = useI18n();
  const inputId = useId();
  const errorId = useId();
  const [menuOpen, setMenuOpen] = useState(false);
  const occludedByMenuRef = useRef(false);

  const handleMenuOpenChange = (nextOpen: boolean) => {
    setMenuOpen(nextOpen);
    if (nextOpen && !occludedByMenuRef.current) {
      occludedByMenuRef.current = true;
      getUiState().pushNativeBrowserOcclusion();
    } else if (!nextOpen && occludedByMenuRef.current) {
      occludedByMenuRef.current = false;
      getUiState().popNativeBrowserOcclusion();
    }
    onMoreMenuOpenChange?.(nextOpen);
  };

  useEffect(() => {
    return () => {
      if (occludedByMenuRef.current) {
        occludedByMenuRef.current = false;
        getUiState().popNativeBrowserOcclusion();
      }
    };
  }, []);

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
      className="relative min-w-0 border-b border-border bg-card"
    >
      <div className="relative flex h-9 min-w-0 items-center gap-1 px-1.5">
        {/* Left: Back / Forward / Reload(Stop) */}
        <div className="flex shrink-0 items-center gap-0.5">
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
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
                size="icon-sm"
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
                size="icon-sm"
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

        {/* Center: Compact single-row URL bar */}
        <div
          className={cn(
            'flex h-7 min-w-0 flex-1 items-center gap-1.5 rounded-[6px] border bg-background/80 px-2 transition-colors focus-within:bg-background focus-within:ring-1 focus-within:ring-ring/40',
            urlError
              ? 'border-destructive focus-within:border-destructive'
              : 'border-border focus-within:border-ring hover:border-[var(--input)]',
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
            ref={urlInputRef}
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
            className="min-w-0 flex-1 border-0 bg-transparent font-mono text-[12px] text-foreground placeholder:font-sans placeholder:text-muted-foreground focus:outline-none"
          />
        </div>

        {/* Right: Exactly 3 high-frequency Antigravity action buttons */}
        <div
          data-testid="browser-toolbar-actions"
          className="flex shrink-0 items-center gap-0.5"
        >
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                disabled={!hasCommittedUrl}
                aria-pressed={inspectMode}
                aria-label={inspectLabel}
                data-testid="browser-inspect-btn"
                onClick={onToggleInspect}
                className={cn(
                  inspectMode &&
                    'bg-accent text-foreground hover:bg-accent/85 hover:text-foreground',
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
                size="icon-sm"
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

          <DropdownMenu open={menuOpen} onOpenChange={handleMenuOpenChange}>
            <Tooltip>
              <TooltipTrigger asChild>
                <DropdownMenuTrigger asChild>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    aria-label={t('browser.moreActions')}
                    data-testid="browser-more-btn"
                  >
                    <MoreHorizontal aria-hidden className="size-3.5" />
                  </Button>
                </DropdownMenuTrigger>
              </TooltipTrigger>
              <TooltipContent side="bottom">
                {t('browser.moreActions')}
              </TooltipContent>
            </Tooltip>

            <DropdownMenuContent
              align="end"
              sideOffset={6}
              data-testid="browser-more-menu"
            >
              {onNewSubTab ? (
                <>
                  <DropdownMenuItem
                    data-testid="browser-menu-new-tab"
                    onSelect={() => {
                      onNewSubTab();
                    }}
                  >
                    <Plus aria-hidden className="size-3.5" />
                    {t('browser.newSubTab')}
                  </DropdownMenuItem>
                  <DropdownMenuSeparator />
                </>
              ) : null}

              <DropdownMenuItem
                disabled={!hasCommittedUrl}
                data-testid="browser-menu-external"
                onSelect={() => {
                  onOpenExternal();
                }}
              >
                <ExternalLink aria-hidden className="size-3.5" />
                {t('browser.openExternal')}
              </DropdownMenuItem>

              {onToggleDevTools ? (
                <DropdownMenuItem
                  disabled={!hasCommittedUrl}
                  data-testid="browser-menu-devtools"
                  onSelect={() => {
                    onToggleDevTools();
                  }}
                >
                  <Code2 aria-hidden className="size-3.5" />
                  {devtoolsOpen
                    ? t('browser.closeDevTools')
                    : t('browser.detachDevTools')}
                </DropdownMenuItem>
              ) : null}
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
        {/* 2px slim progress hairline anchored to the 36px toolbar row */}
        {loading ? (
          <div
            aria-hidden
            data-testid="browser-loading-bar"
            className="pointer-events-none absolute inset-x-0 bottom-0 h-0.5 bg-running motion-safe:animate-pulse"
          />
        ) : null}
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
