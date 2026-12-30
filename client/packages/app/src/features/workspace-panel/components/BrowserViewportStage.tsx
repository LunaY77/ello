import {
  AlertCircle,
  Clock,
  Copy,
  ExternalLink,
  Globe,
  Link2,
  PlugZap,
  Radio,
  RefreshCw,
  Server,
  Terminal,
} from 'lucide-react';
import { type RefObject } from 'react';

import {
  classifyBrowserLoadError,
  formatCompactHost,
  type BrowserLoadError,
  type BrowserRenderMode,
} from './browser-types';

import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import { useI18n } from '@/hooks/use-i18n';
import type { BrowserDevServer } from '@/lib/desktop';

export interface BrowserViewportStageProps {
  hostRef: RefObject<HTMLDivElement | null>;
  browserTabId: string;
  mode: BrowserRenderMode;
  url: string;
  loading: boolean;
  slowLoading: boolean;
  error: BrowserLoadError | null;
  devServers: readonly BrowserDevServer[];
  /** 可选静态冻结帧 `data:image/*` URL（侧栏/分屏过渡动画期间覆盖原生视图避免缩放穿帮）。 */
  freezeFrameDataUrl?: string | null;
  /** 页面加载完成后回填读取到的 `document.title`（消除空标题 Tab）。 */
  onDocumentTitle?: (title: string) => void;
  onJumpToUrl: (url: string) => void;
  onRetry: () => void;
  onStopLoading: () => void;
  onCopyUrl: () => void;
  onOpenExternal: () => void;
  onOpenTerminal?: () => void;
  onChangeUrl?: () => void;
}

/**
 * 浏览器视口承载区：
 * - 空态：极简打开引导与本地服务快捷入口；
 * - 可恢复异常空态：区分本地端口未启动 / Webview 崩溃 / 加载超时，提供一键重试、打开内置终端与更换地址；
 * - Desktop 模式：100% 高度让位给原生 `WebContentsView`；
 * - Web 降级模式：支持内联 `data:text/html` 预览，或诚实引导启动桌面端及新标签页打开。
 */
export function BrowserViewportStage({
  hostRef,
  browserTabId,
  mode,
  url,
  loading,
  slowLoading,
  error,
  devServers,
  freezeFrameDataUrl = null,
  onDocumentTitle,
  onJumpToUrl,
  onRetry,
  onStopLoading,
  onCopyUrl,
  onOpenExternal,
  onOpenTerminal,
  onChangeUrl,
}: BrowserViewportStageProps) {
  const { t } = useI18n();
  const trimmedFreezeFrame = freezeFrameDataUrl?.trim() ?? '';
  const activeFreezeFrame = /^data:image\//i.test(trimmedFreezeFrame)
    ? trimmedFreezeFrame
    : null;

  // 1. Empty state (no active URL)
  if (!url.trim()) {
    return (
      <div
        ref={hostRef}
        data-browser-host={mode}
        data-browser-tab-id={browserTabId}
        className="flex h-full min-h-0 min-w-0 flex-col items-center justify-center overflow-auto bg-background p-6 text-center"
      >
        <div className="w-full max-w-sm space-y-4">
          <div className="mx-auto inline-grid size-10 place-items-center rounded-lg border border-border bg-card text-muted-foreground">
            <Globe aria-hidden className="size-5" />
          </div>
          <div className="space-y-1.5">
            <h3 className="text-sm font-semibold text-foreground">
              {t('browser.emptyTitle')}
            </h3>
            <p className="text-xs leading-relaxed text-muted-foreground">
              {t('browser.emptyDesc')}
            </p>
          </div>

          {devServers.length > 0 ? (
            <div
              role="group"
              aria-label={t('browser.devServers')}
              className="flex flex-wrap justify-center gap-1.5 pt-1"
            >
              {devServers.map((server) => (
                <Button
                  key={`${server.host}:${server.port}`}
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    onJumpToUrl(server.url);
                  }}
                  className="font-mono text-xs"
                >
                  <Radio aria-hidden className="size-3 text-success" />:
                  {server.port}
                  <span className="font-sans text-muted-foreground">
                    {server.processName}
                  </span>
                </Button>
              ))}
            </div>
          ) : (
            <div className="pt-1">
              <Button
                type="button"
                size="sm"
                onClick={() => {
                  onJumpToUrl('http://localhost:5173');
                }}
              >
                {t('browser.emptyCta')}
              </Button>
            </div>
          )}
        </div>
      </div>
    );
  }

  // 2. Quiet recoverable error / crash / port-offline state (never wipes user's URL input)
  if (error) {
    const errorKind = classifyBrowserLoadError(error);
    const errorTitle =
      errorKind === 'port_offline'
        ? t('browser.portOfflineTitle')
        : errorKind === 'crashed'
          ? t('browser.crashedTitle')
          : errorKind === 'timeout'
            ? t('browser.timeoutTitle')
            : t('browser.errorTitle');

    const errorDescription =
      error.message?.trim() ||
      (errorKind === 'port_offline'
        ? t('browser.portOfflineDesc')
        : errorKind === 'crashed'
          ? t('browser.crashedDesc')
          : errorKind === 'timeout'
            ? t('browser.timeoutDesc')
            : t('browser.errorDefaultReason'));

    const ErrorIcon =
      errorKind === 'port_offline'
        ? PlugZap
        : errorKind === 'timeout'
          ? Clock
          : AlertCircle;

    return (
      <div
        ref={hostRef}
        data-browser-host={mode}
        data-browser-tab-id={browserTabId}
        data-testid="browser-error-stage"
        data-error-kind={errorKind}
        role="alert"
        className="flex h-full min-h-0 min-w-0 flex-col items-center justify-center overflow-auto bg-background p-6 text-center"
      >
        <div className="w-full max-w-sm space-y-3.5 rounded-lg border border-border bg-card p-5">
          <div className="mx-auto inline-grid size-9 place-items-center rounded-lg border border-border bg-muted text-muted-foreground">
            <ErrorIcon aria-hidden className="size-4" />
          </div>
          <div className="space-y-1">
            <h3 className="text-sm font-semibold text-foreground">
              {errorTitle}
            </h3>
            <p
              title={error.url}
              className="truncate font-mono text-xs text-muted-foreground"
            >
              {error.url}
            </p>
            <p className="pt-0.5 text-xs leading-relaxed text-muted-foreground">
              {errorDescription}
            </p>
            {error.code ? (
              <p className="font-mono text-2xs text-muted-foreground">
                {error.code}
              </p>
            ) : null}
          </div>
          <div className="flex flex-wrap justify-center gap-1.5 pt-1">
            <Button
              type="button"
              size="sm"
              data-testid="browser-error-retry-btn"
              onClick={onRetry}
            >
              <RefreshCw aria-hidden className="size-3.5" />
              {t('browser.retry')}
            </Button>
            {onOpenTerminal && errorKind === 'port_offline' ? (
              <Button
                type="button"
                variant="outline"
                size="sm"
                data-testid="browser-error-terminal-btn"
                onClick={onOpenTerminal}
              >
                <Terminal aria-hidden className="size-3.5" />
                {t('browser.openTerminal')}
              </Button>
            ) : null}
            {onChangeUrl ? (
              <Button
                type="button"
                variant="outline"
                size="sm"
                data-testid="browser-error-change-url-btn"
                onClick={onChangeUrl}
              >
                <Link2 aria-hidden className="size-3.5" />
                {t('browser.changeUrl')}
              </Button>
            ) : (
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={onCopyUrl}
              >
                <Copy aria-hidden className="size-3.5" />
                {t('browser.copyUrl')}
              </Button>
            )}
          </div>
        </div>
      </div>
    );
  }

  // 3. Active viewport (Desktop native WebContentsView host OR Web Headless fallback)
  return (
    <div
      ref={hostRef}
      data-browser-host={mode}
      data-browser-tab-id={browserTabId}
      className="relative flex h-full min-h-0 min-w-0 flex-col overflow-hidden bg-background"
    >
      {mode === 'desktop' ? (
        /* Desktop Mode: clean positioned host slot behind native WebContentsView */
        <div className="flex h-full min-h-0 flex-col items-center justify-center gap-2 overflow-auto p-6 text-center">
          {loading ? (
            <>
              <RefreshCw
                aria-hidden
                className="size-4 animate-spin text-running"
              />
              <p className="text-xs font-medium text-foreground">
                {t('browser.loadingTitle')}
              </p>
              <p className="max-w-full truncate font-mono text-2xs text-muted-foreground">
                {formatCompactHost(url)}
              </p>
              {slowLoading ? (
                <p
                  role="status"
                  aria-live="polite"
                  className="max-w-xs text-xs leading-relaxed text-muted-foreground"
                >
                  {t('browser.loadingSlow')}
                </p>
              ) : null}
              <Button
                type="button"
                variant="ghost"
                size="xs"
                onClick={onStopLoading}
              >
                {t('browser.stopLoading')}
              </Button>
            </>
          ) : (
            <>
              <p className="text-xs font-medium text-foreground">
                {t('browser.desktopHostActive')}
              </p>
              <p className="max-w-full truncate font-mono text-2xs text-muted-foreground">
                {formatCompactHost(url)}
              </p>
              <p className="max-w-xs text-xs leading-relaxed text-muted-foreground">
                {t('browser.desktopHostDesc')}
              </p>
            </>
          )}
        </div>
      ) : loading ? (
        /* Headless loading skeleton */
        <div
          role="status"
          aria-live="polite"
          className="flex h-full min-h-0 flex-col gap-3 overflow-auto p-4"
        >
          <div className="flex items-center justify-between gap-2">
            <div className="flex min-w-0 items-center gap-2">
              <RefreshCw
                aria-hidden
                className="size-3.5 shrink-0 animate-spin text-running"
              />
              <span className="truncate text-xs font-medium text-foreground">
                {t('browser.loadingTitle')}
              </span>
              <span className="truncate font-mono text-2xs text-muted-foreground">
                {formatCompactHost(url)}
              </span>
            </div>
            <Button
              type="button"
              variant="ghost"
              size="xs"
              onClick={onStopLoading}
            >
              {t('browser.stopLoading')}
            </Button>
          </div>

          {slowLoading ? (
            <p className="text-xs text-muted-foreground">
              {t('browser.loadingSlow')}
            </p>
          ) : null}

          <div className="flex-1 space-y-3 rounded-lg border border-border bg-card p-4">
            <Skeleton className="h-5 w-2/5" />
            <Skeleton className="h-3.5 w-4/5" />
            <Skeleton className="h-3.5 w-3/5" />
            <div className="grid grid-cols-2 gap-3 pt-2">
              <Skeleton className="h-24 w-full" />
              <Skeleton className="h-24 w-full" />
            </div>
          </div>
        </div>
      ) : /^data:text\/html/i.test(url.trim()) ? (
        /* Inline data:text/html visual preview in Web mode */
        <iframe
          data-testid="browser-data-html-iframe"
          title={browserTabId}
          sandbox="allow-scripts"
          referrerPolicy="no-referrer"
          src={url}
          onLoad={(event) => {
            if (!onDocumentTitle) return;
            let resolvedTitle = '';
            try {
              resolvedTitle =
                event.currentTarget.contentDocument?.title.trim() ?? '';
            } catch {
              // 跨源 iframe 忽略访问异常，下方按 URL 兜底
            }
            onDocumentTitle(resolvedTitle || formatCompactHost(url));
          }}
          className="block h-full min-h-0 w-full flex-1 border-0 bg-background"
        />
      ) : (
        /* Pure Web mode: honest guidance + open in new tab */
        <div
          data-testid="browser-web-guidance"
          className="flex h-full min-h-0 min-w-0 flex-col items-center justify-center overflow-auto bg-background p-6 text-center"
        >
          <div className="w-full max-w-md space-y-4">
            <div className="mx-auto inline-grid size-10 place-items-center rounded-lg border border-border bg-card text-muted-foreground">
              <Server aria-hidden className="size-5" />
            </div>
            <div className="space-y-1.5">
              <h3 className="text-sm font-semibold text-foreground">
                {t('browser.webModeGuideTitle')}
              </h3>
              <p className="truncate font-mono text-xs text-foreground">
                {url}
              </p>
              <p className="text-xs leading-relaxed text-muted-foreground">
                {t('browser.webModeGuideDesc')}
              </p>
            </div>
            <div className="flex flex-wrap justify-center gap-2 pt-1">
              <Button type="button" size="sm" onClick={onOpenExternal}>
                <ExternalLink aria-hidden className="size-3.5" />
                {t('browser.openInNewTab')}
              </Button>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={onCopyUrl}
              >
                <Copy aria-hidden className="size-3.5" />
                {t('browser.copyUrl')}
              </Button>
            </div>
          </div>
        </div>
      )}

      {/* Static freeze-frame slot shown over the desktop host while the native WebContentsView hides during transitions */}
      {activeFreezeFrame ? (
        <img
          src={activeFreezeFrame}
          alt=""
          aria-hidden="true"
          draggable={false}
          decoding="sync"
          data-testid="browser-freeze-frame"
          className="pointer-events-none absolute inset-0 z-10 block size-full bg-background object-cover object-top-left select-none"
        />
      ) : null}
    </div>
  );
}
