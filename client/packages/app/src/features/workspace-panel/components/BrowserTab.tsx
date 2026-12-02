import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import {
  buildBrowserScreenshotAttachment,
  deriveLocalDevServers,
  parseBrowserAddress,
  type BrowserLoadError,
  type BrowserRenderMode,
  type HeadlessBrowserSnapshot,
  type HeadlessSnapshotElement,
} from './browser-types';
import { BrowserHandoffBanner } from './BrowserHandoffBanner';
import { BrowserToolbar } from './BrowserToolbar';
import { BrowserViewportStage } from './BrowserViewportStage';

import { useI18n } from '@/hooks/use-i18n';
import {
  captureDesktopBrowserScreenshot,
  createDesktopBrowserTab,
  desktopOpenExternalUrl,
  goDesktopBrowserHistory,
  isElectronDesktop,
  navigateDesktopBrowserTab,
  reloadDesktopBrowserTab,
  setDesktopBrowserInspectMode,
  stopDesktopBrowserTab,
  subscribeDesktopBrowserEvents,
  syncBrowserTabBounds,
  type BrowserAgentCursorEvent,
  type BrowserDevServer,
  type BrowserHandoffEvent,
  type BrowserTabSnapshot,
} from '@/lib/desktop';
import { draftKey, EMPTY_DRAFT, getUiState } from '@/store/ui';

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
  /** 后端或宿主自动发现的本地监听开发服务端口（仅在空态引导页展示）。 */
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
  initialInspectMode?: boolean;
  onHandoffContinue?: (handoff: BrowserHandoffEvent) => Promise<void> | void;
  onHandoffCancel?: (handoff: BrowserHandoffEvent) => Promise<void> | void;
  onHeadlessElementSelect?: (element: HeadlessSnapshotElement) => void;
}

export function BrowserTab({
  sessionId,
  url,
  onUrlChange,
  browserTabId: browserTabIdProp,
  devServers: devServersProp,
  modeOverride,
  handoff: handoffProp = null,
  agentCursor: agentCursorProp = null,
  headlessSnapshot = null,
  initialLoading = false,
  initialSlowLoading = false,
  initialError = null,
  initialInspectMode = false,
  onHandoffContinue,
  onHandoffCancel,
  onHeadlessElementSelect,
}: BrowserTabProps) {
  const { t } = useI18n();
  const browserTabId =
    browserTabIdProp ?? (sessionId ? `btab_${sessionId}` : 'btab_default');

  const mode: BrowserRenderMode =
    modeOverride ?? (isElectronDesktop() ? 'desktop' : 'headless');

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
  const [inspectMode, setInspectMode] = useState(initialInspectMode);
  const [capturingScreenshot, setCapturingScreenshot] = useState(false);
  const [liveHandoff, setLiveHandoff] = useState<BrowserHandoffEvent | null>(
    handoffProp,
  );
  const [handoffBusy, setHandoffBusy] = useState(false);
  const [liveCursor, setLiveCursor] = useState<BrowserAgentCursorEvent | null>(
    agentCursorProp,
  );
  const [overlayOpen, setOverlayOpen] = useState(false);

  const hostRef = useRef<HTMLDivElement>(null);
  const mountedRef = useRef(true);
  const latestUrlRef = useRef(url);
  const tabCreatedRef = useRef(false);
  const slowTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    latestUrlRef.current = url;
  }, [url]);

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
      setDesktopCanGoBack(snapshot.can_go_back);
      setDesktopCanGoForward(snapshot.can_go_forward);
      if (typeof snapshot.inspect_mode === 'boolean') {
        setInspectMode(snapshot.inspect_mode);
      }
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
      if (!isElectronDesktop() || !tabCreatedRef.current) return;
      const rect = hostEl.getBoundingClientRect();
      void syncBrowserTabBounds(browserTabId, {
        x: Math.max(0, Math.round(rect.left)),
        y: Math.max(0, Math.round(rect.top)),
        width: Math.max(0, Math.round(rect.width)),
        height: Math.max(0, Math.round(rect.height)),
        visible,
      }).catch(() => undefined);
    },
    [browserTabId],
  );

  // Electron Desktop Mode: 仅依赖 [browserTabId, mode]，切换 URL 绝不拆卸重挂载原生视图；底层静默使用单一默认持久化分区。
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
        profileId: 'default',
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

  // Subscribe to Electron main process browser events (agent cursor, handoff banner, tab lifecycle, element comments)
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
      onElementCommentAdded: (payload) => {
        if (payload.browser_tab_id !== browserTabId) return;
        const key = draftKey(sessionId);
        getUiState().addBrowserComment(key, {
          id: payload.id,
          url: payload.url,
          pageTitle: payload.pageTitle,
          tagName: payload.tagName,
          cssSelector: payload.cssSelector,
          textSnippet: payload.textSnippet,
          comment: payload.comment,
          screenshotDataUrl: payload.screenshotDataUrl || undefined,
          createdAt: payload.createdAt,
        });
        toast.success(t('browser.commentAdded'));
      },
    });
  }, [applyDesktopSnapshot, browserTabId, sessionId, t]);

  const startNavigation = useCallback(
    (targetUrl: string, options?: { pushHistory?: boolean }) => {
      clearSlowTimer();
      setLoadError(null);
      setUrlError(null);
      setInspectMode(false);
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
                profileId: 'default',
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

  const handleToggleInspect = async () => {
    if (!url.trim()) return;
    if (!isDesktopRuntime) {
      toast.info(t('browser.inspectDesktopOnly'));
      return;
    }
    const nextEnabled = !inspectMode;
    setInspectMode(nextEnabled);
    try {
      const snap = await setDesktopBrowserInspectMode(
        browserTabId,
        nextEnabled,
        {
          placeholder: t('browser.commentPlaceholder'),
          cancelLabel: t('browser.commentCancel'),
          submitLabel: t('browser.commentAdd'),
        },
      );
      if (snap) {
        applyDesktopSnapshot(snap);
      }
    } catch {
      if (mountedRef.current) {
        setInspectMode(!nextEnabled);
      }
    }
  };

  const handleAddScreenshot = async () => {
    if (!url.trim() || capturingScreenshot) return;
    const key = draftKey(sessionId);

    if (isDesktopRuntime) {
      setCapturingScreenshot(true);
      try {
        const result = await captureDesktopBrowserScreenshot(browserTabId);
        if (!result?.dataUrl) {
          toast.error(t('browser.screenshotFailed'));
          return;
        }
        const attachment = buildBrowserScreenshotAttachment(
          result.dataUrl,
          result.url || url,
        );
        if (!attachment) {
          toast.error(t('browser.screenshotFailed'));
          return;
        }
        const current = getUiState().drafts[key] ?? EMPTY_DRAFT;
        getUiState().setDraft(key, {
          ...current,
          attachments: [...current.attachments, attachment],
        });
        toast.success(t('browser.screenshotAdded'));
      } catch {
        toast.error(t('browser.screenshotFailed'));
      } finally {
        if (mountedRef.current) setCapturingScreenshot(false);
      }
      return;
    }

    if (headlessSnapshot?.screenshotDataUrl) {
      const attachment = buildBrowserScreenshotAttachment(
        headlessSnapshot.screenshotDataUrl,
        headlessSnapshot.url || url,
      );
      if (attachment) {
        const current = getUiState().drafts[key] ?? EMPTY_DRAFT;
        getUiState().setDraft(key, {
          ...current,
          attachments: [...current.attachments, attachment],
        });
        toast.success(t('browser.screenshotAdded'));
        return;
      }
    }

    toast.info(t('browser.screenshotDesktopOnly'));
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
      {/* Single-row Antigravity browser toolbar */}
      <BrowserToolbar
        urlInput={urlInput}
        committedUrl={url}
        urlError={urlError}
        canGoBack={canGoBack}
        canGoForward={canGoForward}
        loading={loading}
        inspectMode={inspectMode}
        capturingScreenshot={capturingScreenshot}
        onUrlInputChange={handleUrlInputChange}
        onUrlSubmit={handleUrlSubmit}
        onUrlBlur={handleUrlBlur}
        onBack={handleBack}
        onForward={handleForward}
        onReloadOrStop={handleReloadOrStop}
        onToggleInspect={() => {
          void handleToggleInspect();
        }}
        onAddScreenshot={() => {
          void handleAddScreenshot();
        }}
        onOpenExternal={() => {
          void handleOpenExternal();
        }}
      />

      {/* Optional: Non-alarmist Needs You Handoff Banner */}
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

      {/* Main Viewport Stage (100% remaining vertical height) */}
      <div className="min-h-0 min-w-0 flex-1 overflow-hidden">
        <BrowserViewportStage
          hostRef={hostRef}
          browserTabId={browserTabId}
          mode={mode}
          url={url}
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
            handleReloadOrStop();
          }}
          onStopLoading={() => {
            handleReloadOrStop();
          }}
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
