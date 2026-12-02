import {
  AlertCircle,
  Copy,
  ExternalLink,
  Globe,
  Layers,
  MousePointer2,
  Radio,
  RefreshCw,
  Server,
} from 'lucide-react';
import { type RefObject } from 'react';

import {
  formatCompactHost,
  type BrowserLoadError,
  type BrowserRenderMode,
  type HeadlessBrowserSnapshot,
  type HeadlessSnapshotElement,
} from './browser-types';

import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import { useI18n } from '@/hooks/use-i18n';
import type {
  BrowserAgentCursorEvent,
  BrowserDevServer,
  BrowserProfile,
} from '@/lib/desktop';

export interface BrowserViewportStageProps {
  hostRef: RefObject<HTMLDivElement | null>;
  browserTabId: string;
  mode: BrowserRenderMode;
  url: string;
  activeProfile: BrowserProfile;
  viewportSize: { width: number; height: number };
  loading: boolean;
  slowLoading: boolean;
  error: BrowserLoadError | null;
  devServers: readonly BrowserDevServer[];
  agentCursor: BrowserAgentCursorEvent | null;
  headlessSnapshot: HeadlessBrowserSnapshot | null;
  onJumpToUrl: (url: string) => void;
  onRetry: () => void;
  onStopLoading: () => void;
  onCopyUrl: () => void;
  onOpenExternal: () => void;
  onHeadlessElementSelect?: (element: HeadlessSnapshotElement) => void;
}

/**
 * 浏览器视口承载区：
 * - Desktop 模式：通过 `hostRef` 精确同步原生 `WebContentsView` 边界（加载中保持原生视图可见，不遮挡真实页面）；
 * - Web / Headless 降级模式：有快照时渲染可交互快照，无快照时诚实引导启动 Electron 桌面壳层或新标签页打开。
 */
export function BrowserViewportStage({
  hostRef,
  browserTabId,
  mode,
  url,
  activeProfile,
  viewportSize,
  loading,
  slowLoading,
  error,
  devServers,
  agentCursor,
  headlessSnapshot,
  onJumpToUrl,
  onRetry,
  onStopLoading,
  onCopyUrl,
  onOpenExternal,
  onHeadlessElementSelect,
}: BrowserViewportStageProps) {
  const { t } = useI18n();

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
            <div className="flex flex-wrap justify-center gap-1.5 pt-1">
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

  // 2. Error state (never wipes user's URL input)
  if (error) {
    return (
      <div
        ref={hostRef}
        data-browser-host={mode}
        data-browser-tab-id={browserTabId}
        role="alert"
        className="flex h-full min-h-0 min-w-0 flex-col items-center justify-center overflow-auto bg-background p-6 text-center"
      >
        <div className="w-full max-w-sm space-y-3.5">
          <div className="mx-auto inline-grid size-10 place-items-center rounded-lg border border-destructive/30 bg-destructive/10 text-destructive">
            <AlertCircle aria-hidden className="size-5" />
          </div>
          <div className="space-y-1">
            <h3 className="text-sm font-semibold text-foreground">
              {t('browser.errorTitle')}
            </h3>
            <p className="truncate font-mono text-xs text-muted-foreground">
              {error.url}
            </p>
            <p className="pt-0.5 text-xs leading-relaxed text-muted-foreground">
              {error.message?.trim() || t('browser.errorDefaultReason')}
            </p>
            {error.code ? (
              <p className="font-mono text-2xs text-destructive">
                {error.code}
              </p>
            ) : null}
          </div>
          <div className="flex flex-wrap justify-center gap-2 pt-1">
            <Button type="button" size="sm" onClick={onRetry}>
              <RefreshCw aria-hidden className="size-3.5" />
              {t('browser.retry')}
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
        /* Desktop Mode: positioned WebContentsView host slot (原生视图始终处于顶层，加载中不以整屏骨架遮挡) */
        <div className="flex h-full min-h-0 flex-col justify-between overflow-auto p-4">
          <div className="flex min-w-0 items-center justify-between gap-2 border-b border-border pb-2.5">
            <div className="flex min-w-0 items-center gap-2">
              {loading ? (
                <RefreshCw
                  aria-hidden
                  className="size-4 shrink-0 animate-spin text-running"
                />
              ) : (
                <Layers aria-hidden className="size-4 shrink-0 text-running" />
              )}
              <div className="min-w-0">
                <p className="truncate text-xs font-semibold text-foreground">
                  {loading
                    ? t('browser.loadingTitle')
                    : t('browser.desktopHostActive')}
                </p>
                <p className="truncate font-mono text-2xs text-muted-foreground">
                  {url}
                </p>
              </div>
            </div>
            <div className="flex shrink-0 items-center gap-2">
              {loading ? (
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  onClick={onStopLoading}
                >
                  {t('browser.stopLoading')}
                </Button>
              ) : null}
              <span className="font-mono text-2xs text-muted-foreground tabular-nums">
                {viewportSize.width > 0 && viewportSize.height > 0
                  ? `${viewportSize.width}×${viewportSize.height}`
                  : browserTabId}
              </span>
            </div>
          </div>

          <div className="my-auto flex flex-col items-center justify-center gap-2 py-8 text-center">
            {loading && slowLoading ? (
              <p
                role="status"
                aria-live="polite"
                className="max-w-xs text-xs leading-relaxed text-foreground"
              >
                {t('browser.loadingSlow')}
              </p>
            ) : null}
            <p className="max-w-xs text-xs leading-relaxed text-muted-foreground">
              {t('browser.desktopHostDesc')}
            </p>
            <p className="max-w-full truncate font-mono text-2xs text-muted-foreground">
              {t('browser.profilePartition', {
                partition: activeProfile.partitionKey,
              })}
            </p>
          </div>

          <div className="flex items-center justify-between gap-2 border-t border-border pt-2 font-mono text-2xs text-muted-foreground">
            <span className="truncate">{browserTabId}</span>
            <span className="shrink-0">{t('browser.modeDesktop')}</span>
          </div>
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
      ) : headlessSnapshot ? (
        /* Web / Headless Fallback Mode: HeadlessBrowserPool interactive preview */
        <div className="flex h-full min-h-0 flex-col overflow-auto p-3">
          <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-lg border border-border bg-card">
            <div className="flex min-w-0 items-center justify-between gap-2 border-b border-border bg-muted px-3 py-2">
              <div className="flex min-w-0 items-center gap-2">
                <Server
                  aria-hidden
                  className="size-3.5 shrink-0 text-muted-foreground"
                />
                <span className="truncate text-xs font-medium text-foreground">
                  {headlessSnapshot.title || formatCompactHost(url)}
                </span>
              </div>
              {headlessSnapshot.capturedAt ? (
                <span className="shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
                  {t('browser.headlessUpdatedAt', {
                    time: headlessSnapshot.capturedAt,
                  })}
                </span>
              ) : null}
            </div>

            {headlessSnapshot.screenshotDataUrl ? (
              <div className="flex min-h-0 flex-1 items-start justify-center overflow-auto bg-background p-2">
                <img
                  src={headlessSnapshot.screenshotDataUrl}
                  alt={
                    headlessSnapshot.title || t('browser.headlessStageTitle')
                  }
                  className="max-w-full rounded border border-border object-contain"
                />
              </div>
            ) : (
              <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-auto p-3">
                <p className="text-xs leading-relaxed text-muted-foreground">
                  {headlessSnapshot.summary ||
                    t('browser.headlessSnapshotEmpty')}
                </p>

                {headlessSnapshot.elements &&
                headlessSnapshot.elements.length > 0 ? (
                  <div className="space-y-1.5">
                    <p className="text-2xs font-medium text-muted-foreground">
                      {t('browser.headlessElements')}
                    </p>
                    <ul className="divide-y divide-border overflow-hidden rounded-md border border-border bg-background">
                      {headlessSnapshot.elements.map((el) => (
                        <li key={el.ref} className="min-w-0">
                          <button
                            type="button"
                            onClick={() => {
                              if (el.href) {
                                onJumpToUrl(el.href);
                              }
                              onHeadlessElementSelect?.(el);
                            }}
                            className="flex w-full min-w-0 items-center gap-2 px-2.5 py-1.5 text-left text-xs hover:bg-accent"
                          >
                            <span className="shrink-0 font-mono text-2xs text-link">
                              @{el.ref}
                            </span>
                            <span className="shrink-0 text-2xs text-muted-foreground">
                              {el.role}
                            </span>
                            <span className="min-w-0 flex-1 truncate font-medium text-foreground">
                              {el.name}
                            </span>
                          </button>
                        </li>
                      ))}
                    </ul>
                  </div>
                ) : null}
              </div>
            )}
          </div>
        </div>
      ) : (
        /* Pure Web mode without headlessSnapshot: honest guidance + open in new tab */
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
            <div className="rounded-md border border-border bg-card px-3 py-2 text-left">
              <p className="text-2xs font-medium text-muted-foreground">
                {t('browser.desktopLaunchCmdLabel')}
              </p>
              <code className="mt-1 block overflow-x-auto font-mono text-xs text-foreground">
                pnpm --dir client desktop:dev:mock
              </code>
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

      {/* Non-intrusive Agent Virtual Cursor Overlay (browser.agent_cursor) */}
      {agentCursor && !loading ? (
        <div
          aria-live="polite"
          data-testid="browser-agent-cursor"
          style={{
            left: `${Math.max(4, Math.min(92, agentCursor.x))}%`,
            top: `${Math.max(4, Math.min(90, agentCursor.y))}%`,
          }}
          className="pointer-events-none absolute z-20 flex items-center gap-1.5 transition-[transform,opacity] duration-150 ease-out"
        >
          <span className="inline-grid size-5 place-items-center rounded-full bg-primary text-primary-foreground shadow-sm">
            <MousePointer2 aria-hidden className="size-3" />
          </span>
          <span className="max-w-44 truncate rounded-md border border-border bg-popover px-2 py-0.5 text-2xs font-medium text-popover-foreground shadow-sm">
            {agentCursor.label?.trim() ||
              t('browser.agentCursorActive', { action: agentCursor.action })}
          </span>
        </div>
      ) : null}
    </div>
  );
}
