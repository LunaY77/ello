import { Radio, Server } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import {
  DEFAULT_BROWSER_PROFILES,
  deriveLocalDevServers,
  localizedProfileName,
  parseBrowserAddress,
  type BrowserLoadError,
  type BrowserRenderMode,
  type HeadlessBrowserSnapshot,
  type HeadlessSnapshotElement,
} from './browser-types';
import { BrowserHandoffBanner } from './BrowserHandoffBanner';
import { BrowserToolbar } from './BrowserToolbar';
import { BrowserViewportStage } from './BrowserViewportStage';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import {
  createDesktopBrowserTab,
  desktopOpenExternalUrl,
  goDesktopBrowserHistory,
  isElectronDesktop,
  navigateDesktopBrowserTab,
  reloadDesktopBrowserTab,
  subscribeDesktopBrowserEvents,
  switchDesktopBrowserProfile,
  syncBrowserTabBounds,
  toggleDesktopBrowserDevTools,
  type BrowserAgentCursorEvent,
  type BrowserDevServer,
  type BrowserHandoffEvent,
  type BrowserProfile,
} from '@/lib/desktop';
import { cn } from '@/utils/cn';

export interface BrowserTabProps {
  sessionId: string | null;
  url: string;
  onUrlChange: (url: string) => void;
  /** 统一标签页 ID（`btab_...`，遵循 A2 裁决）。 */
  browserTabId?: string;
  /** 可选隔离 Profile 列表；缺省提供 Default / Work / Clean。 */
  profiles?: readonly BrowserProfile[];
  initialProfileId?: string;
  /** 后端或宿主自动发现的本地监听开发服务端口。 */
  devServers?: readonly BrowserDevServer[];
  /** 显式覆盖渲染模式（Storybook / 单测使用）；缺省按 `window.elloDesktop` 自动探测。 */
  modeOverride?: BrowserRenderMode;
  /** 受控或初始 `browser.handoff_required` 人工接管状态。 */
  handoff?: BrowserHandoffEvent | null;
  /** 受控或初始 `browser.agent_cursor` 代理虚拟光标状态。 */
  agentCursor?: BrowserAgentCursorEvent | null;
  /** Web / Headless 降级模式下的交互快照数据。 */
  headlessSnapshot?: HeadlessBrowserSnapshot | null;
  initialLoading?: boolean;
  initialSlowLoading?: boolean;
  initialError?: BrowserLoadError | null;
  initialDevToolsOpen?: boolean;
  onProfileChange?: (profileId: string) => void;
  onDevToolsToggle?: (open: boolean) => void;
  onHandoffContinue?: (handoff: BrowserHandoffEvent) => Promise<void> | void;
  onHandoffCancel?: (handoff: BrowserHandoffEvent) => Promise<void> | void;
  onHeadlessElementSelect?: (element: HeadlessSnapshotElement) => void;
}

export function BrowserTab({
  sessionId,
  url,
  onUrlChange,
  browserTabId: browserTabIdProp,
  profiles: profilesProp,
  initialProfileId = 'default',
  devServers: devServersProp,
  modeOverride,
  handoff: handoffProp = null,
  agentCursor: agentCursorProp = null,
  headlessSnapshot = null,
  initialLoading = false,
  initialSlowLoading = false,
  initialError = null,
  initialDevToolsOpen = false,
  onProfileChange,
  onDevToolsToggle,
  onHandoffContinue,
  onHandoffCancel,
  onHeadlessElementSelect,
}: BrowserTabProps) {
  const { t } = useI18n();
  const browserTabId =
    browserTabIdProp ?? (sessionId ? `btab_${sessionId}` : 'btab_default');

  const mode: BrowserRenderMode =
    modeOverride ?? (isElectronDesktop() ? 'desktop' : 'headless');

  const profiles = useMemo(
    () =>
      profilesProp && profilesProp.length > 0
        ? profilesProp
        : DEFAULT_BROWSER_PROFILES,
    [profilesProp],
  );

  const [profileId, setProfileId] = useState(initialProfileId);
  const [urlInput, setUrlInput] = useState(url);
  const [urlError, setUrlError] = useState<string | null>(null);
  const [history, setHistory] = useState<string[]>(() =>
    url.trim() ? [url] : [],
  );
  const [historyIndex, setHistoryIndex] = useState(() => (url.trim() ? 0 : -1));
  const [loading, setLoading] = useState(initialLoading);
  const [slowLoading, setSlowLoading] = useState(initialSlowLoading);
  const [loadError, setLoadError] = useState<BrowserLoadError | null>(
    initialError,
  );
  const [devToolsOpen, setDevToolsOpen] = useState(initialDevToolsOpen);
  const [liveHandoff, setLiveHandoff] = useState<BrowserHandoffEvent | null>(
    handoffProp,
  );
  const [handoffBusy, setHandoffBusy] = useState(false);
  const [liveCursor, setLiveCursor] = useState<BrowserAgentCursorEvent | null>(
    agentCursorProp,
  );
  const [viewportSize, setViewportSize] = useState({ width: 0, height: 0 });

  const hostRef = useRef<HTMLDivElement>(null);
  const mountedRef = useRef(true);
  const loadTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const slowTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const activeProfile = useMemo((): BrowserProfile => {
    const matched = profiles.find((p) => p.id === profileId);
    if (matched) return matched;
    return (
      profiles[0] ?? {
        id: 'default',
        name: 'Default',
        partitionKey: 'persist:ello-profile-default',
        isDefault: true,
      }
    );
  }, [profiles, profileId]);

  const devServers = useMemo(
    () => deriveLocalDevServers(devServersProp, url),
    [devServersProp, url],
  );

  const clearLoadTimers = useCallback(() => {
    if (loadTimerRef.current !== null) {
      clearTimeout(loadTimerRef.current);
      loadTimerRef.current = null;
    }
    if (slowTimerRef.current !== null) {
      clearTimeout(slowTimerRef.current);
      slowTimerRef.current = null;
    }
  }, []);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      clearLoadTimers();
    };
  }, [clearLoadTimers]);

  useEffect(() => {
    setUrlInput(url);
    setUrlError(null);
  }, [url]);

  useEffect(() => {
    setLiveHandoff(handoffProp);
  }, [handoffProp]);

  useEffect(() => {
    setLiveCursor(agentCursorProp);
  }, [agentCursorProp]);

  // Electron Desktop Mode: register WebContentsView & sync ResizeObserver bounds
  useEffect(() => {
    if (mode !== 'desktop') return;
    const hostEl = hostRef.current;
    if (!hostEl) return;

    const pushBounds = (visible: boolean) => {
      const rect = hostEl.getBoundingClientRect();
      const width = Math.max(0, Math.round(rect.width));
      const height = Math.max(0, Math.round(rect.height));
      if (mountedRef.current) {
        setViewportSize((prev) =>
          prev.width === width && prev.height === height
            ? prev
            : { width, height },
        );
      }
      if (!isElectronDesktop()) return;
      void syncBrowserTabBounds(browserTabId, {
        x: Math.max(0, Math.round(rect.left)),
        y: Math.max(0, Math.round(rect.top)),
        width,
        height,
        visible,
      }).catch(() => undefined);
    };

    if (isElectronDesktop() && url.trim()) {
      const rect = hostEl.getBoundingClientRect();
      void createDesktopBrowserTab({
        browserTabId,
        profileId,
        url,
        bounds: {
          x: Math.max(0, Math.round(rect.left)),
          y: Math.max(0, Math.round(rect.top)),
          width: Math.max(0, Math.round(rect.width)),
          height: Math.max(0, Math.round(rect.height)),
          visible: true,
        },
      }).catch(() => undefined);
    }

    pushBounds(true);

    let observer: ResizeObserver | null = null;
    if (typeof ResizeObserver !== 'undefined') {
      observer = new ResizeObserver(() => {
        pushBounds(true);
      });
      observer.observe(hostEl);
    }

    return () => {
      observer?.disconnect();
      if (isElectronDesktop()) {
        void syncBrowserTabBounds(browserTabId, {
          x: 0,
          y: 0,
          width: 0,
          height: 0,
          visible: false,
        }).catch(() => undefined);
      }
    };
  }, [browserTabId, mode, profileId, url]);

  // Subscribe to Electron main process browser events (agent cursor & handoff banner)
  useEffect(() => {
    if (!isElectronDesktop()) return;
    return subscribeDesktopBrowserEvents({
      onAgentCursor: (payload) => {
        if (payload.browser_tab_id === browserTabId) {
          setLiveCursor(payload);
        }
      },
      onHandoffRequired: (payload) => {
        if (payload.browser_tab_id === browserTabId) {
          setLiveHandoff(payload);
        }
      },
      onTabUpdated: (snapshot) => {
        if (snapshot.browser_tab_id !== browserTabId) return;
        setDevToolsOpen(snapshot.devtools_open);
        if (snapshot.url && snapshot.url !== url) {
          onUrlChange(snapshot.url);
        }
      },
    });
  }, [browserTabId, onUrlChange, url]);

  const startNavigation = useCallback(
    (targetUrl: string, options?: { pushHistory?: boolean }) => {
      clearLoadTimers();
      setLoadError(null);
      setUrlError(null);
      setUrlInput(targetUrl);
      onUrlChange(targetUrl);

      if (options?.pushHistory !== false) {
        setHistory((prev) => {
          const base =
            historyIndex >= 0 ? prev.slice(0, historyIndex + 1) : prev;
          if (base.at(-1) === targetUrl) return base;
          return [...base, targetUrl];
        });
        setHistoryIndex((prev) => {
          const currentEntry = prev >= 0 ? history[prev] : undefined;
          if (currentEntry === targetUrl) return prev;
          return prev + 1;
        });
      }

      if (isElectronDesktop()) {
        setLoading(true);
        setSlowLoading(false);
        slowTimerRef.current = setTimeout(() => {
          if (mountedRef.current) setSlowLoading(true);
        }, 15_000);
        void navigateDesktopBrowserTab(browserTabId, targetUrl)
          .catch((err: unknown) => {
            if (mountedRef.current) {
              setLoadError({
                code: 'ERR_NAVIGATION_FAILED',
                message: err instanceof Error ? err.message : String(err),
                url: targetUrl,
              });
            }
          })
          .finally(() => {
            if (mountedRef.current) {
              clearLoadTimers();
              setLoading(false);
              setSlowLoading(false);
            }
          });
      } else {
        setLoading(true);
        setSlowLoading(false);
        loadTimerRef.current = setTimeout(() => {
          if (mountedRef.current) {
            setLoading(false);
            setSlowLoading(false);
          }
        }, 160);
      }
    },
    [browserTabId, clearLoadTimers, history, historyIndex, onUrlChange],
  );

  const handleUrlInputChange = (next: string) => {
    setUrlInput(next);
    if (urlError && (!next.trim() || parseBrowserAddress(next) !== null)) {
      setUrlError(null);
    }
  };

  const handleUrlSubmit = () => {
    if (!urlInput.trim()) {
      setUrlError(null);
      onUrlChange('');
      return;
    }
    const parsed = parseBrowserAddress(urlInput);
    if (!parsed) {
      setUrlError(t('browser.urlInvalid'));
      return;
    }
    startNavigation(parsed, { pushHistory: true });
  };

  // 表单三态：onBlur 才提示非法格式，绝不在首字符输入时报错
  const handleUrlBlur = () => {
    const trimmed = urlInput.trim();
    if (!trimmed) {
      setUrlError(null);
      return;
    }
    const parsed = parseBrowserAddress(trimmed);
    if (!parsed) {
      setUrlError(t('browser.urlInvalid'));
    } else {
      setUrlError(null);
    }
  };

  const canGoBack = historyIndex > 0;
  const canGoForward = historyIndex >= 0 && historyIndex < history.length - 1;

  const handleBack = () => {
    if (!canGoBack) return;
    const prevUrl = history[historyIndex - 1];
    if (!prevUrl) return;
    setHistoryIndex((idx) => Math.max(0, idx - 1));
    if (isElectronDesktop()) {
      void goDesktopBrowserHistory(browserTabId, 'back').catch(() => undefined);
    }
    startNavigation(prevUrl, { pushHistory: false });
  };

  const handleForward = () => {
    if (!canGoForward) return;
    const nextUrl = history[historyIndex + 1];
    if (!nextUrl) return;
    setHistoryIndex((idx) => Math.min(history.length - 1, idx + 1));
    if (isElectronDesktop()) {
      void goDesktopBrowserHistory(browserTabId, 'forward').catch(
        () => undefined,
      );
    }
    startNavigation(nextUrl, { pushHistory: false });
  };

  const handleReloadOrStop = () => {
    if (loading) {
      clearLoadTimers();
      setLoading(false);
      setSlowLoading(false);
      return;
    }
    if (!url.trim()) return;
    setLoadError(null);
    if (isElectronDesktop()) {
      setLoading(true);
      void reloadDesktopBrowserTab(browserTabId)
        .catch(() => undefined)
        .finally(() => {
          if (mountedRef.current) setLoading(false);
        });
    } else {
      startNavigation(url, { pushHistory: false });
    }
  };

  const handleSelectProfile = (nextProfileId: string) => {
    setProfileId(nextProfileId);
    onProfileChange?.(nextProfileId);
    const chosen = profiles.find((p) => p.id === nextProfileId);
    if (isElectronDesktop()) {
      void switchDesktopBrowserProfile(browserTabId, nextProfileId).catch(
        () => undefined,
      );
    }
    if (chosen) {
      toast.success(
        t('browser.profileSwitched', {
          name: localizedProfileName(chosen, t),
        }),
      );
    }
  };

  const handleToggleDevTools = () => {
    const nextOpen = !devToolsOpen;
    setDevToolsOpen(nextOpen);
    onDevToolsToggle?.(nextOpen);
    if (isElectronDesktop()) {
      void toggleDesktopBrowserDevTools(browserTabId, nextOpen).catch(
        () => undefined,
      );
    }
  };

  const handleCopyUrl = async () => {
    if (!url.trim()) return;
    try {
      await navigator.clipboard.writeText(url);
      toast.success(t('browser.urlCopied'));
    } catch {
      toast.error(t('desktop.openInFailed'));
    }
  };

  const handleOpenExternal = async () => {
    if (!url.trim()) return;
    const outcome = await desktopOpenExternalUrl(url);
    if (outcome === 'rejected') {
      toast.error(t('browser.urlInvalid'));
    }
  };

  const handleHandoffContinue = async () => {
    if (!liveHandoff || handoffBusy) return;
    setHandoffBusy(true);
    try {
      await onHandoffContinue?.(liveHandoff);
      if (mountedRef.current) {
        setLiveHandoff(null);
        toast.success(t('browser.handoffResumed'));
      }
    } catch (err) {
      if (mountedRef.current) {
        toast.error(err instanceof Error ? err.message : String(err));
      }
    } finally {
      if (mountedRef.current) setHandoffBusy(false);
    }
  };

  const handleHandoffCancel = async () => {
    if (!liveHandoff || handoffBusy) return;
    setHandoffBusy(true);
    try {
      await onHandoffCancel?.(liveHandoff);
      if (mountedRef.current) {
        setLiveHandoff(null);
        toast(t('browser.handoffCancelled'));
      }
    } finally {
      if (mountedRef.current) setHandoffBusy(false);
    }
  };

  return (
    <div
      data-testid="browser-tab"
      data-browser-mode={mode}
      className="flex h-full min-h-0 min-w-0 flex-col overflow-hidden bg-background"
    >
      {/* Row 1: Compact browser toolbar */}
      <BrowserToolbar
        urlInput={urlInput}
        committedUrl={url}
        urlError={urlError}
        canGoBack={canGoBack}
        canGoForward={canGoForward}
        loading={loading}
        devToolsOpen={devToolsOpen}
        profiles={profiles}
        activeProfile={activeProfile}
        onUrlInputChange={handleUrlInputChange}
        onUrlSubmit={handleUrlSubmit}
        onUrlBlur={handleUrlBlur}
        onBack={handleBack}
        onForward={handleForward}
        onReloadOrStop={handleReloadOrStop}
        onSelectProfile={handleSelectProfile}
        onToggleDevTools={handleToggleDevTools}
        onOpenExternal={() => {
          void handleOpenExternal();
        }}
        onCopyUrl={() => {
          void handleCopyUrl();
        }}
      />

      {/* Row 2: Contextual Dev-Server Quick-Jump & Honest Mode Strip */}
      <div className="flex min-h-8 min-w-0 items-center gap-1.5 border-b border-border bg-sidebar px-2.5 py-1">
        {devServers.length > 0 ? (
          <div
            role="group"
            aria-label={t('browser.devServers')}
            className="flex min-w-0 flex-1 [scrollbar-width:none] items-center gap-1 overflow-x-auto [&::-webkit-scrollbar]:hidden"
          >
            {devServers.map((server) => {
              const isCurrent = url.startsWith(server.url);
              return (
                <Tooltip key={`${server.host}:${server.port}`}>
                  <TooltipTrigger asChild>
                    <button
                      type="button"
                      aria-pressed={isCurrent}
                      onClick={() => {
                        startNavigation(server.url, { pushHistory: true });
                      }}
                      className={cn(
                        'inline-flex h-5.5 shrink-0 items-center gap-1 rounded-full border px-2 font-mono text-2xs focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-ring',
                        isCurrent
                          ? 'border-border bg-card font-medium text-foreground'
                          : 'border-transparent bg-muted text-muted-foreground hover:border-border hover:bg-card hover:text-foreground',
                      )}
                    >
                      <Radio
                        aria-hidden
                        className={cn(
                          'size-2.5 shrink-0',
                          isCurrent ? 'text-success' : 'text-muted-foreground',
                        )}
                      />
                      <span>:{server.port}</span>
                      <span
                        className={cn(
                          'font-sans',
                          isCurrent
                            ? 'text-foreground/80'
                            : 'text-muted-foreground',
                        )}
                      >
                        {server.processName}
                      </span>
                    </button>
                  </TooltipTrigger>
                  <TooltipContent side="bottom">
                    {t('browser.jumpToServer', { url: server.url })}
                  </TooltipContent>
                </Tooltip>
              );
            })}
          </div>
        ) : (
          <span className="min-w-0 flex-1 truncate font-mono text-2xs text-muted-foreground">
            {activeProfile.partitionKey}
          </span>
        )}

        <Tooltip>
          <TooltipTrigger asChild>
            <span
              data-testid="browser-mode-badge"
              className="inline-flex shrink-0 items-center gap-1 border-l border-border pl-2 text-2xs font-medium text-muted-foreground"
            >
              {mode === 'headless' ? (
                <Server aria-hidden className="size-3 shrink-0" />
              ) : null}
              <span>
                {mode === 'desktop'
                  ? t('browser.modeDesktop')
                  : t('browser.modeHeadless')}
              </span>
            </span>
          </TooltipTrigger>
          <TooltipContent side="bottom" align="end">
            {mode === 'desktop'
              ? t('browser.desktopHostDesc')
              : t('browser.modeHeadlessHint')}
          </TooltipContent>
        </Tooltip>
      </div>

      {/* Row 3 (Optional): Non-alarmist Needs You Handoff Banner */}
      {liveHandoff ? (
        <BrowserHandoffBanner
          handoff={liveHandoff}
          submitting={handoffBusy}
          onContinue={() => {
            void handleHandoffContinue();
          }}
          onCancel={() => {
            void handleHandoffCancel();
          }}
        />
      ) : null}

      {/* Row 4: Main Viewport Stage */}
      <div className="min-h-0 min-w-0 flex-1 overflow-hidden">
        <BrowserViewportStage
          hostRef={hostRef}
          browserTabId={browserTabId}
          mode={mode}
          url={url}
          activeProfile={activeProfile}
          viewportSize={viewportSize}
          loading={loading}
          slowLoading={slowLoading}
          error={loadError}
          devServers={devServers}
          agentCursor={liveCursor}
          headlessSnapshot={headlessSnapshot}
          onJumpToUrl={(targetUrl) => {
            startNavigation(targetUrl, { pushHistory: true });
          }}
          onRetry={() => {
            if (url.trim()) {
              startNavigation(url, { pushHistory: false });
            }
          }}
          onStopLoading={handleReloadOrStop}
          onCopyUrl={() => {
            void handleCopyUrl();
          }}
          onHeadlessElementSelect={onHeadlessElementSelect}
        />
      </div>
    </div>
  );
}
