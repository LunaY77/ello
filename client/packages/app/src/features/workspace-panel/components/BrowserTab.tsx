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
  focusDesktopBrowserComment,
  goDesktopBrowserHistory,
  isElectronDesktop,
  navigateDesktopBrowserTab,
  reloadDesktopBrowserTab,
  setDesktopBrowserInspectMode,
  stopDesktopBrowserTab,
  subscribeDesktopBrowserEvents,
  syncBrowserTabBounds,
  syncDesktopBrowserComments,
  type BrowserAgentCursorEvent,
  type BrowserDevServer,
  type BrowserHandoffEvent,
  type BrowserInspectLabels,
  type BrowserTabSnapshot,
} from '@/lib/desktop';
import {
  draftKey,
  EMPTY_DRAFT,
  getUiState,
  useUiStore,
  type BrowserElementComment,
} from '@/store/ui';

const EMPTY_BROWSER_COMMENTS: readonly BrowserElementComment[] = [];

function normalizeComparableUrl(raw: string): string {
  try {
    const parsed = new URL(raw);
    const trimmedPath = parsed.pathname.replace(/\/+$/, '') || '/';
    return `${parsed.origin}${trimmedPath}${parsed.search}`;
  } catch {
    return raw.trim().replace(/\/+$/, '');
  }
}

/**
 * 检测页面上是否打开了会遮挡原生浏览器的 Radix 浮层（下拉菜单 / 弹窗 / 选择框 / Popover）。
 * 显式排除纯悬停 Tooltip 及显式标注 `data-ello-allow-native-browser="true"` 的左侧批注详情浮窗，
 * 避免悬停图标或查看左侧批注 Popover 时误隐藏右侧 `WebContentsView`。
 */
function hasActiveDomOverlay(): boolean {
  if (typeof document === 'undefined') return false;
  const roleMatches = document.body.querySelectorAll(
    '[role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"]',
  );
  for (const el of roleMatches) {
    if (el.getAttribute('aria-hidden') === 'true') continue;
    if (el.getAttribute('data-state') === 'closed') continue;
    if (el.closest('[data-ello-allow-native-browser="true"]')) continue;
    return true;
  }
  const poppers = document.body.querySelectorAll(
    '[data-radix-popper-content-wrapper]',
  );
  for (const wrapper of poppers) {
    if (wrapper.querySelector('[data-slot="tooltip-content"]')) continue;
    if (wrapper.querySelector('[data-ello-allow-native-browser="true"]')) {
      continue;
    }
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
  const [tabReadySeq, setTabReadySeq] = useState(0);

  const sessionDraftKey = draftKey(sessionId);
  const nativeBrowserOccludedCount = useUiStore(
    (s) => s.nativeBrowserOccludedCount,
  );
  const browserNavRequest = useUiStore((s) => s.browserNavRequest);
  const clearBrowserNavRequest = useUiStore((s) => s.clearBrowserNavRequest);
  const sessionComments = useUiStore(
    (s) => s.drafts[sessionDraftKey]?.browserComments ?? EMPTY_BROWSER_COMMENTS,
  );

  const inspectLabels = useMemo<BrowserInspectLabels>(
    () => ({
      placeholder: t('browser.commentPlaceholder'),
      cancelLabel: t('browser.commentCancel'),
      submitLabel: t('browser.commentAdd'),
      deleteLabel: t('browser.commentDelete'),
      saveLabel: t('browser.commentSave'),
    }),
    [t],
  );

  const hostRef = useRef<HTMLDivElement>(null);
  const mountedRef = useRef(true);
  const latestUrlRef = useRef(url);
  const tabCreatedRef = useRef(false);
  const occludedRef = useRef(nativeBrowserOccludedCount > 0);
  const slowTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    occludedRef.current = nativeBrowserOccludedCount > 0;
  }, [nativeBrowserOccludedCount]);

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
    mode === 'desktop' &&
    !overlayOpen &&
    nativeBrowserOccludedCount === 0 &&
    Boolean(url.trim()) &&
    !loadError;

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
    const initialVisible =
      Boolean(initialUrl) && !hasActiveDomOverlay() && !occludedRef.current;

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
          if (mountedRef.current) {
            setTabReadySeq((prev) => prev + 1);
          }
        })
        .catch(() => undefined);
    }

    pushCurrentBounds(initialVisible);

    let resizeObserver: ResizeObserver | null = null;
    if (typeof ResizeObserver !== 'undefined') {
      resizeObserver = new ResizeObserver((entries) => {
        const rect = entries[0]?.contentRect;
        if (rect && (rect.width === 0 || rect.height === 0)) {
          pushCurrentBounds(false);
          return;
        }
        pushCurrentBounds(
          !hasActiveDomOverlay() &&
            !occludedRef.current &&
            Boolean(latestUrlRef.current.trim()),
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
          faviconUrl: payload.faviconUrl || undefined,
          tagName: payload.tagName,
          cssSelector: payload.cssSelector,
          textSnippet: payload.textSnippet,
          rect: payload.rect,
          comment: payload.comment,
          screenshotDataUrl: payload.screenshotDataUrl || undefined,
          createdAt: payload.createdAt,
        });
        toast.success(t('browser.commentAdded'));
      },
      onElementCommentUpdated: (payload) => {
        if (payload.browser_tab_id !== browserTabId) return;
        getUiState().updateBrowserComment(
          draftKey(sessionId),
          payload.id,
          payload.comment,
        );
      },
      onElementCommentDeleted: (payload) => {
        if (payload.browser_tab_id !== browserTabId) return;
        getUiState().removeBrowserComment(draftKey(sessionId), payload.id);
      },
    });
  }, [applyDesktopSnapshot, browserTabId, sessionId, t]);

  // 实时双向同步当前会话的网页批注到右侧页面边缘 Pin 图标（切换会话/删改/清空立即清理幽灵 Pin）
  useEffect(() => {
    if (mode !== 'desktop' || !isElectronDesktop() || !tabCreatedRef.current) {
      return;
    }
    const pins = sessionComments.map((item) => ({
      id: item.id,
      url: item.url,
      cssSelector: item.cssSelector,
      comment: item.comment,
      rect: item.rect,
    }));
    void syncDesktopBrowserComments(browserTabId, pins, inspectLabels).catch(
      () => undefined,
    );
  }, [browserTabId, inspectLabels, mode, sessionComments, tabReadySeq]);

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
            if (mountedRef.current) {
              setTabReadySeq((prev) => prev + 1);
            }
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

  // 消费来自左侧批注 Popover（站点标题跳转 / 点击 Edit 定位编辑）的跨面板请求
  useEffect(() => {
    if (!browserNavRequest) return;
    const req = browserNavRequest;
    const isDesktopEnv = mode === 'desktop' && isElectronDesktop();
    const needsNav =
      normalizeComparableUrl(latestUrlRef.current) !==
      normalizeComparableUrl(req.url);

    if (isDesktopEnv && !needsNav && tabReadySeq === 0) {
      // 等待首次 createDesktopBrowserTab 完成后再触发 sync/focus，避免竞态
      return;
    }

    if (needsNav) {
      startNavigation(req.url, { pushHistory: true });
      if (isDesktopEnv && req.kind === 'focus-comment' && tabReadySeq === 0) {
        return;
      }
    }

    if (req.kind === 'focus-comment' && isDesktopEnv) {
      const pins = sessionComments.map((item) => ({
        id: item.id,
        url: item.url,
        cssSelector: item.cssSelector,
        comment: item.comment,
        rect: item.rect,
      }));
      void syncDesktopBrowserComments(browserTabId, pins, inspectLabels)
        .then(() =>
          focusDesktopBrowserComment(
            browserTabId,
            req.commentId,
            inspectLabels,
          ),
        )
        .catch(() => undefined);
    }

    clearBrowserNavRequest(req.nonce);
  }, [
    browserNavRequest,
    browserTabId,
    clearBrowserNavRequest,
    inspectLabels,
    mode,
    sessionComments,
    startNavigation,
    tabReadySeq,
  ]);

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
        inspectLabels,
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
