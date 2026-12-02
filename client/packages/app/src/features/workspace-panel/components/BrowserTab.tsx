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
  stopDesktopBrowserTab,
  subscribeDesktopBrowserEvents,
  switchDesktopBrowserProfile,
  syncBrowserTabBounds,
  toggleDesktopBrowserDevTools,
  type BrowserAgentCursorEvent,
  type BrowserDevServer,
  type BrowserHandoffEvent,
  type BrowserProfile,
  type BrowserTabSnapshot,
} from '@/lib/desktop';
import { cn } from '@/utils/cn';

/**
 * 检测页面上是否打开了 Radix 浮层（下拉菜单 / 弹窗 / 选择框 / Popover）。
 * 显式排除纯悬停 Tooltip，避免悬停工具栏图标时误隐藏原生 `WebContentsView`。
 */
function hasActiveDomOverlay(): boolean {
  if (typeof document === 'undefined') return false;
  const roleMatches = document.body.querySelectorAll(
    '[role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"]',
  );
  for (const el of roleMatches) {
    if (el.getAttribute('aria-hidden') === 'true') continue;
    if (el.getAttribute('data-state') === 'closed') continue;
    return true;
  }
  const poppers = document.body.querySelectorAll(
    '[data-radix-popper-content-wrapper]',
  );
  for (const wrapper of poppers) {
    if (wrapper.querySelector('[data-slot="tooltip-content"]')) continue;
    const closed = wrapper.querySelector('[data-state="closed"]');
    const open = wrapper.querySelector('[data-state="open"]');
    if (open || !closed) {
      return true;
    }
  }
  return false;
}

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
  const [desktopCanGoBack, setDesktopCanGoBack] = useState(false);
  const [desktopCanGoForward, setDesktopCanGoForward] = useState(false);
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
  const [overlayOpen, setOverlayOpen] = useState(false);

  const hostRef = useRef<HTMLDivElement>(null);
  const mountedRef = useRef(true);
  const latestUrlRef = useRef(url);
  const latestProfileIdRef = useRef(profileId);
  const tabCreatedRef = useRef(false);
  const slowTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    latestUrlRef.current = url;
  }, [url]);

  useEffect(() => {
    latestProfileIdRef.current = profileId;
  }, [profileId]);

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

  const clearSlowTimer = useCallback(() => {
    if (slowTimerRef.current !== null) {
      clearTimeout(slowTimerRef.current);
      slowTimerRef.current = null;
    }
  }, []);

  const applyDesktopSnapshot = useCallback(
    (snapshot: BrowserTabSnapshot | null) => {
      if (!snapshot || !mountedRef.current) return;
      setDevToolsOpen(snapshot.devtools_open);
      setDesktopCanGoBack(snapshot.can_go_back);
      setDesktopCanGoForward(snapshot.can_go_forward);
      if (typeof snapshot.is_loading === 'boolean') {
        setLoading(snapshot.is_loading);
        if (!snapshot.is_loading) {
          clearSlowTimer();
          setSlowLoading(false);
        }
      }
      if (snapshot.load_error !== undefined) {
        setLoadError(snapshot.load_error);
      }
      if (snapshot.url && snapshot.url !== latestUrlRef.current) {
        latestUrlRef.current = snapshot.url;
        setUrlInput(snapshot.url);
        onUrlChange(snapshot.url);
      }
    },
    [clearSlowTimer, onUrlChange],
  );

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      clearSlowTimer();
    };
  }, [clearSlowTimer]);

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

  const nativeViewVisible =
    mode === 'desktop' && !overlayOpen && Boolean(url.trim()) && !loadError;

  const pushCurrentBounds = useCallback(
    (visible: boolean) => {
      const hostEl = hostRef.current;
      if (!hostEl) return;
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
      if (!isElectronDesktop() || !tabCreatedRef.current) return;
      void syncBrowserTabBounds(browserTabId, {
        x: Math.max(0, Math.round(rect.left)),
        y: Math.max(0, Math.round(rect.top)),
        width,
        height,
        visible,
      }).catch(() => undefined);
    },
    [browserTabId],
  );

  // Electron Desktop Mode: 仅依赖 [browserTabId, mode]，切 URL 或 Profile 绝不拆卸重挂载原生视图
  useEffect(() => {
    if (mode !== 'desktop') return;
    const hostEl = hostRef.current;
    if (!hostEl) return;

    tabCreatedRef.current = false;
    const initialUrl = latestUrlRef.current.trim();
    const initialVisible = Boolean(initialUrl) && !hasActiveDomOverlay();

    if (isElectronDesktop() && initialUrl) {
      const rect = hostEl.getBoundingClientRect();
      tabCreatedRef.current = true;
      void createDesktopBrowserTab({
        browserTabId,
        profileId: latestProfileIdRef.current,
        url: initialUrl,
        bounds: {
          x: Math.max(0, Math.round(rect.left)),
          y: Math.max(0, Math.round(rect.top)),
          width: Math.max(0, Math.round(rect.width)),
          height: Math.max(0, Math.round(rect.height)),
          visible: initialVisible,
        },
      })
        .then((snap) => {
          applyDesktopSnapshot(snap);
        })
        .catch(() => undefined);
    }

    pushCurrentBounds(initialVisible);

    let resizeObserver: ResizeObserver | null = null;
    if (typeof ResizeObserver !== 'undefined') {
      resizeObserver = new ResizeObserver(() => {
        pushCurrentBounds(
          !hasActiveDomOverlay() && Boolean(latestUrlRef.current.trim()),
        );
      });
      resizeObserver.observe(hostEl);
    }

    // 监听 DOM 浮层开关，确保下拉菜单/弹窗打开时原生 WebContentsView 立即退让，关闭后立即恢复
    let mutationObserver: MutationObserver | null = null;
    if (typeof MutationObserver !== 'undefined') {
      const syncOverlayState = () => {
        const nextOverlay = hasActiveDomOverlay();
        setOverlayOpen((prev) => (prev === nextOverlay ? prev : nextOverlay));
      };
      syncOverlayState();
      mutationObserver = new MutationObserver(syncOverlayState);
      mutationObserver.observe(document.body, {
        childList: true,
        subtree: true,
        attributes: true,
        attributeFilter: ['data-state', 'role', 'hidden', 'aria-hidden'],
      });
    }

    return () => {
      resizeObserver?.disconnect();
      mutationObserver?.disconnect();
      if (isElectronDesktop() && tabCreatedRef.current) {
        void syncBrowserTabBounds(browserTabId, {
          x: 0,
          y: 0,
          width: 0,
          height: 0,
          visible: false,
        }).catch(() => undefined);
      }
    };
  }, [applyDesktopSnapshot, browserTabId, mode, pushCurrentBounds]);

  // 当浮层状态、空状态或错误态切换时，实时同步原生视图可见性与最新坐标
  useEffect(() => {
    if (mode !== 'desktop') return;
    pushCurrentBounds(nativeViewVisible);
  }, [mode, nativeViewVisible, pushCurrentBounds]);

  // Subscribe to Electron main process browser events (agent cursor, handoff banner, tab lifecycle)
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
        applyDesktopSnapshot(snapshot);
      },
    });
  }, [applyDesktopSnapshot, browserTabId]);

  const startNavigation = useCallback(
    (targetUrl: string, options?: { pushHistory?: boolean }) => {
      clearSlowTimer();
      setLoadError(null);
      setUrlError(null);
      setUrlInput(targetUrl);
      latestUrlRef.current = targetUrl;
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

        const navPromise = !tabCreatedRef.current
          ? (() => {
              tabCreatedRef.current = true;
              const rect = hostRef.current?.getBoundingClientRect();
              return createDesktopBrowserTab({
                browserTabId,
                profileId,
                url: targetUrl,
                bounds: rect
                  ? {
                      x: Math.max(0, Math.round(rect.left)),
                      y: Math.max(0, Math.round(rect.top)),
                      width: Math.max(0, Math.round(rect.width)),
                      height: Math.max(0, Math.round(rect.height)),
                      visible: !hasActiveDomOverlay(),
                    }
                  : undefined,
              });
            })()
          : navigateDesktopBrowserTab(browserTabId, targetUrl);

        void navPromise
          .then((snap) => {
            applyDesktopSnapshot(snap);
            if (snap && snap.is_loading === undefined && mountedRef.current) {
              clearSlowTimer();
              setLoading(false);
              setSlowLoading(false);
            }
          })
          .catch((err: unknown) => {
            if (mountedRef.current) {
              clearSlowTimer();
              setLoading(false);
              setSlowLoading(false);
              setLoadError({
                code: 'ERR_NAVIGATION_FAILED',
                message: err instanceof Error ? err.message : String(err),
                url: targetUrl,
              });
            }
          });
      }
    },
    [
      applyDesktopSnapshot,
      browserTabId,
      clearSlowTimer,
      history,
      historyIndex,
      onUrlChange,
      profileId,
    ],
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
      latestUrlRef.current = '';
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

  const isDesktopRuntime = isElectronDesktop();
  const canGoBack = isDesktopRuntime ? desktopCanGoBack : historyIndex > 0;
  const canGoForward = isDesktopRuntime
    ? desktopCanGoForward
    : historyIndex >= 0 && historyIndex < history.length - 1;

  const handleBack = () => {
    if (!canGoBack) return;
    if (isDesktopRuntime) {
      void goDesktopBrowserHistory(browserTabId, 'back')
        .then((snap) => {
          applyDesktopSnapshot(snap);
        })
        .catch(() => undefined);
      return;
    }
    const prevUrl = history[historyIndex - 1];
    if (!prevUrl) return;
    setHistoryIndex((idx) => Math.max(0, idx - 1));
    startNavigation(prevUrl, { pushHistory: false });
  };

  const handleForward = () => {
    if (!canGoForward) return;
    if (isDesktopRuntime) {
      void goDesktopBrowserHistory(browserTabId, 'forward')
        .then((snap) => {
          applyDesktopSnapshot(snap);
        })
        .catch(() => undefined);
      return;
    }
    const nextUrl = history[historyIndex + 1];
    if (!nextUrl) return;
    setHistoryIndex((idx) => Math.min(history.length - 1, idx + 1));
    startNavigation(nextUrl, { pushHistory: false });
  };

  const handleReloadOrStop = () => {
    if (loading) {
      clearSlowTimer();
      setLoading(false);
      setSlowLoading(false);
      if (isDesktopRuntime) {
        void stopDesktopBrowserTab(browserTabId)
          .then((snap) => {
            applyDesktopSnapshot(snap);
          })
          .catch(() => undefined);
      }
      return;
    }
    if (!url.trim()) return;
    setLoadError(null);
    if (isDesktopRuntime) {
      setLoading(true);
      void reloadDesktopBrowserTab(browserTabId)
        .then((snap) => {
          applyDesktopSnapshot(snap);
        })
        .catch(() => {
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
    if (isDesktopRuntime) {
      void switchDesktopBrowserProfile(browserTabId, nextProfileId)
        .then((snap) => {
          applyDesktopSnapshot(snap);
        })
        .catch(() => undefined);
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
    if (isDesktopRuntime) {
      void toggleDesktopBrowserDevTools(browserTabId, nextOpen)
        .then((snap) => {
          applyDesktopSnapshot(snap);
        })
        .catch(() => undefined);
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
          onOpenExternal={() => {
            void handleOpenExternal();
          }}
          onHeadlessElementSelect={onHeadlessElementSelect}
        />
      </div>
    </div>
  );
}
