import { Plus, X } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import {
  createBrowserHandoffApi,
  type BrowserControlOwner,
  type BrowserHandoffApi,
  type BrowserHandoffTabState,
} from './browser-handoff-api';
import {
  buildBrowserScreenshotAttachment,
  createBrowserSubTabId,
  deriveLocalDevServers,
  formatCompactHost,
  parseBrowserAddress,
  type BrowserLoadError,
  type BrowserRenderMode,
  type BrowserSubTabSeed,
  type HeadlessBrowserSnapshot,
  type HeadlessSnapshotElement,
} from './browser-types';
import { BrowserHandoffBanner } from './BrowserHandoffBanner';
import { BrowserToolbar } from './BrowserToolbar';
import { BrowserViewportStage } from './BrowserViewportStage';

import { usePaneActive } from '@/components/layouts';
import { Button } from '@/components/ui/button';
import { useConnection } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  captureDesktopBrowserScreenshot,
  clearPendingBrowserHandoff,
  closeDesktopBrowserTab,
  createDesktopBrowserTab,
  createProxyFetch,
  desktopOpenExternalUrl,
  desktopOpenIn,
  focusDesktopBrowserComment,
  getPendingBrowserHandoff,
  goDesktopBrowserHistory,
  isElectronDesktop,
  localPathFromFileUrl,
  navigateDesktopBrowserTab,
  reloadDesktopBrowserTab,
  setDesktopBrowserInspectMode,
  stopDesktopBrowserTab,
  subscribeDesktopBrowserEvents,
  syncBrowserTabBounds,
  syncDesktopBrowserComments,
  toggleDesktopBrowserDevTools,
  type BrowserAgentCursorEvent,
  type BrowserDevServer,
  type BrowserHandoffEvent,
  type BrowserInspectLabels,
  type BrowserTabSnapshot,
} from '@/lib/desktop';
import {
  type BrowserElementComment,
  draftKey,
  EMPTY_COMPOSER_DRAFT as EMPTY_DRAFT,
  getComposerDraftsActions,
  getComposerDraftsState,
  useComposerDraft,
} from '@/store/composer-drafts';
import {
  useBrowserNavRequest,
  useNativeBrowserOccludedCount,
  useOverlaysActions,
} from '@/store/overlays';
import { getWorkbenchActions } from '@/store/workbench';
import { cn } from '@/utils/cn';

const EMPTY_BROWSER_COMMENTS: readonly BrowserElementComment[] = [];

interface InternalSubTab {
  browser_tab_id: string;
  url: string;
  title: string;
}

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
  /** 可选覆盖目标 Composer 草稿存储键（如未物化草稿子会话 `draft:${tab.id}`），使网页批注与截图精准投递至配对聊天输入框。 */
  draftKeyOverride?: string | null;
  url: string;
  onUrlChange: (url: string) => void;
  /** 可选：页面标题变更时回调给外层 SpaceTabBar 显示友好标签标题。 */
  onTitleChange?: (title: string) => void;
  /** 统一标签页 ID（`btab_...`，遵循 A2 裁决）。 */
  browserTabId?: string;
  /** 可选本地工作区根路径（打开工作区内 `file://` HTML 时传入主进程做安全围栏校验）。 */
  allowedLocalRoot?: string | null;
  /** 可选多子 Tab 初始列表（严守 `browser_tab_id` 命名）。 */
  initialTabs?: readonly BrowserSubTabSeed[];
  /** 后端或宿主自动发现的本地监听开发服务端口（仅在空态引导页展示）。 */
  devServers?: readonly BrowserDevServer[];
  /** 显式覆盖渲染模式（Storybook / 单测使用）；缺省按 `window.elloDesktop` 自动探测。 */
  modeOverride?: BrowserRenderMode;
  /** 初始控制权归属（BE-Wave 1 `control_owner`）。 */
  initialControlOwner?: BrowserControlOwner;
  /** 初始控制权乐观锁纪元（BE-Wave 1 `control_epoch`）。 */
  initialControlEpoch?: number;
  /** Agent 是否正在操作当前页面（为 true 且 `control_owner === 'agent'` 时展示「接管控制」条）。 */
  agentActive?: boolean;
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
  initialDevToolsOpen?: boolean;
  /** 可选注入的局部人工接管 API 客户端（缺省基于当前 Connection 自动构建）。 */
  handoffApi?: BrowserHandoffApi;
  onTakeover?: (params: {
    browser_tab_id: string;
    expected_control_epoch: number;
  }) =>
    | Promise<BrowserHandoffTabState | undefined>
    | BrowserHandoffTabState
    | undefined;
  onHandoffContinue?: (handoff: BrowserHandoffEvent) => Promise<void> | void;
  onHandoffCancel?: (handoff: BrowserHandoffEvent) => Promise<void> | void;
  onOpenTerminal?: () => void;
  onHeadlessElementSelect?: (element: HeadlessSnapshotElement) => void;
}

export function BrowserTab({
  sessionId,
  draftKeyOverride = null,
  url,
  onUrlChange,
  onTitleChange,
  browserTabId: browserTabIdProp,
  allowedLocalRoot,
  initialTabs,
  devServers: devServersProp,
  modeOverride,
  initialControlOwner = 'agent',
  initialControlEpoch = 0,
  agentActive = false,
  handoff: handoffProp = null,
  agentCursor: agentCursorProp = null,
  headlessSnapshot = null,
  initialLoading = false,
  initialSlowLoading = false,
  initialError = null,
  initialInspectMode = false,
  initialDevToolsOpen = false,
  handoffApi: handoffApiProp,
  onTakeover,
  onHandoffContinue,
  onHandoffCancel,
  onOpenTerminal,
  onHeadlessElementSelect,
}: BrowserTabProps) {
  const { t } = useI18n();
  const paneActive = usePaneActive();
  const { boot, credentials } = useConnection();

  const defaultBrowserTabId =
    browserTabIdProp ?? (sessionId ? `btab_${sessionId}` : 'btab_default');

  const [subTabs, setSubTabs] = useState<InternalSubTab[]>(() => {
    if (initialTabs && initialTabs.length > 0) {
      return initialTabs.map((item) => ({
        browser_tab_id: item.browser_tab_id,
        url: item.url,
        title: item.title ?? '',
      }));
    }
    return [{ browser_tab_id: defaultBrowserTabId, url, title: '' }];
  });
  const [activeSubTabId, setActiveSubTabId] = useState<string>(
    () => initialTabs?.[0]?.browser_tab_id ?? defaultBrowserTabId,
  );

  const activeSubTab =
    subTabs.find((tab) => tab.browser_tab_id === activeSubTabId) ?? subTabs[0];
  const browserTabId = activeSubTab?.browser_tab_id ?? defaultBrowserTabId;
  const effectiveUrl = subTabs.length === 1 ? url : (activeSubTab?.url ?? url);

  const mode: BrowserRenderMode =
    modeOverride ?? (isElectronDesktop() ? 'desktop' : 'headless');

  const [urlInput, setUrlInput] = useState(effectiveUrl);
  const [urlError, setUrlError] = useState<string | null>(null);
  const [history, setHistory] = useState<string[]>(() =>
    effectiveUrl.trim() ? [effectiveUrl] : [],
  );
  const [historyIndex, setHistoryIndex] = useState(() =>
    effectiveUrl.trim() ? 0 : -1,
  );
  const [desktopCanGoBack, setDesktopCanGoBack] = useState(false);
  const [desktopCanGoForward, setDesktopCanGoForward] = useState(false);
  const [loading, setLoading] = useState(initialLoading);
  const [slowLoading, setSlowLoading] = useState(initialSlowLoading);
  const [loadError, setLoadError] = useState<BrowserLoadError | null>(
    initialError,
  );
  const [inspectMode, setInspectMode] = useState(initialInspectMode);
  const [devtoolsOpen, setDevtoolsOpen] = useState(initialDevToolsOpen);
  const [capturingScreenshot, setCapturingScreenshot] = useState(false);
  const initialPendingHandoff = useMemo(
    () => handoffProp ?? getPendingBrowserHandoff(defaultBrowserTabId),
    [defaultBrowserTabId, handoffProp],
  );
  const [controlOwner, setControlOwner] = useState<BrowserControlOwner>(
    initialPendingHandoff ? 'human' : initialControlOwner,
  );
  const [controlEpoch, setControlEpoch] = useState<number>(initialControlEpoch);
  const [liveHandoff, setLiveHandoff] = useState<BrowserHandoffEvent | null>(
    initialPendingHandoff,
  );
  const [handoffBusy, setHandoffBusy] = useState(false);
  const [liveCursor, setLiveCursor] = useState<BrowserAgentCursorEvent | null>(
    agentCursorProp,
  );
  const [overlayOpen, setOverlayOpen] = useState(false);
  const [tabReadySeq, setTabReadySeq] = useState(0);

  const effectiveHandoffApi = useMemo<BrowserHandoffApi | null>(() => {
    if (handoffApiProp) return handoffApiProp;
    if (boot.kind !== 'ready') return null;
    const { connection, session } = boot;
    const useDesktopProxy = isElectronDesktop();
    return createBrowserHandoffApi({
      baseUrl: session.api.baseUrl,
      getToken: () =>
        useDesktopProxy ? Promise.resolve(null) : credentials.load(connection),
      fetchImpl: useDesktopProxy
        ? createProxyFetch({
            source: connection.source,
            baseUrl: connection.baseUrl,
          })
        : undefined,
    });
  }, [boot, credentials, handoffApiProp]);

  const sessionDraftKey = draftKeyOverride ?? draftKey(sessionId);
  const nativeBrowserOccludedCount = useNativeBrowserOccludedCount();
  const browserNavRequest = useBrowserNavRequest();
  const clearBrowserNavRequest = useOverlaysActions().clearBrowserNavRequest;
  const sessionDraft = useComposerDraft(sessionDraftKey);
  const sessionComments =
    sessionDraft.browserComments ?? EMPTY_BROWSER_COMMENTS;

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
  const urlInputRef = useRef<HTMLInputElement>(null);
  const mountedRef = useRef(true);
  const latestUrlRef = useRef(effectiveUrl);
  const lastSyncedDesktopUrlRef = useRef('');
  const allowedLocalRootRef = useRef<string | undefined>(
    allowedLocalRoot?.trim() || undefined,
  );
  const onUrlChangeRef = useRef(onUrlChange);
  const onTitleChangeRef = useRef(onTitleChange);
  const tabCreatedRef = useRef(false);
  const occludedRef = useRef(nativeBrowserOccludedCount > 0);
  const paneActiveRef = useRef(paneActive);
  const handoffBusyRef = useRef(false);
  const slowTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    onUrlChangeRef.current = onUrlChange;
  }, [onUrlChange]);

  useEffect(() => {
    onTitleChangeRef.current = onTitleChange;
  }, [onTitleChange]);

  useEffect(() => {
    occludedRef.current = nativeBrowserOccludedCount > 0;
  }, [nativeBrowserOccludedCount]);

  useEffect(() => {
    paneActiveRef.current = paneActive;
  }, [paneActive]);

  useEffect(() => {
    latestUrlRef.current = effectiveUrl;
  }, [effectiveUrl]);

  useEffect(() => {
    allowedLocalRootRef.current = allowedLocalRoot?.trim() || undefined;
  }, [allowedLocalRoot]);

  const devServers = useMemo(
    () => deriveLocalDevServers(devServersProp, effectiveUrl),
    [devServersProp, effectiveUrl],
  );

  const clearSlowTimer = useCallback(() => {
    if (slowTimerRef.current !== null) {
      clearTimeout(slowTimerRef.current);
      slowTimerRef.current = null;
    }
  }, []);

  const updateActiveSubTabMeta = useCallback(
    (targetTabId: string, patch: { url?: string; title?: string }) => {
      setSubTabs((prev) =>
        prev.map((item) =>
          item.browser_tab_id === targetTabId
            ? {
                ...item,
                ...(patch.url !== undefined ? { url: patch.url } : {}),
                ...(patch.title !== undefined ? { title: patch.title } : {}),
              }
            : item,
        ),
      );
    },
    [],
  );

  const applyDesktopSnapshot = useCallback(
    (snapshot: BrowserTabSnapshot | null) => {
      if (!snapshot || !mountedRef.current) return;
      setDesktopCanGoBack(snapshot.can_go_back);
      setDesktopCanGoForward(snapshot.can_go_forward);
      if (typeof snapshot.inspect_mode === 'boolean') {
        setInspectMode(snapshot.inspect_mode);
      }
      if (typeof snapshot.devtools_open === 'boolean') {
        setDevtoolsOpen(snapshot.devtools_open);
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
      if (snapshot.title) {
        updateActiveSubTabMeta(snapshot.browser_tab_id, {
          title: snapshot.title,
        });
        onTitleChangeRef.current?.(snapshot.title);
      }
      if (snapshot.url && snapshot.url !== latestUrlRef.current) {
        latestUrlRef.current = snapshot.url;
        lastSyncedDesktopUrlRef.current = snapshot.url;
        setUrlInput(snapshot.url);
        updateActiveSubTabMeta(snapshot.browser_tab_id, { url: snapshot.url });
        onUrlChangeRef.current(snapshot.url);
      }
    },
    [clearSlowTimer, updateActiveSubTabMeta],
  );

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      clearSlowTimer();
    };
  }, [clearSlowTimer]);

  useEffect(() => {
    setUrlInput(effectiveUrl);
    setUrlError(null);
  }, [effectiveUrl]);

  useEffect(() => {
    const resolved = handoffProp ?? getPendingBrowserHandoff(browserTabId);
    setLiveHandoff(resolved);
    if (resolved) {
      setControlOwner('human');
    }
  }, [browserTabId, handoffProp]);

  useEffect(() => {
    setLiveCursor(agentCursorProp);
  }, [agentCursorProp]);

  const nativeViewVisible =
    mode === 'desktop' &&
    paneActive &&
    !overlayOpen &&
    nativeBrowserOccludedCount === 0 &&
    Boolean(effectiveUrl.trim()) &&
    !loadError;

  const nativeViewVisibleRef = useRef(nativeViewVisible);

  useEffect(() => {
    nativeViewVisibleRef.current = nativeViewVisible;
  }, [nativeViewVisible]);

  const recreatingRef = useRef(false);

  const pushCurrentBounds = useCallback(
    (visible: boolean) => {
      const hostEl = hostRef.current;
      if (!hostEl) return;
      if (!isElectronDesktop() || !tabCreatedRef.current) return;
      const rect = hostEl.getBoundingClientRect();
      const nextBounds = {
        x: Math.max(0, Math.round(rect.left)),
        y: Math.max(0, Math.round(rect.top)),
        width: Math.max(0, Math.round(rect.width)),
        height: Math.max(0, Math.round(rect.height)),
        visible,
      };
      void syncBrowserTabBounds(browserTabId, nextBounds).catch(
        (err: unknown) => {
          // 若后台隐藏保活池（6-LRU）回收了该视图，再次可见时按保留 URL 自动重建
          const msg = err instanceof Error ? err.message : String(err);
          if (
            !visible ||
            recreatingRef.current ||
            !mountedRef.current ||
            !latestUrlRef.current.trim() ||
            !/unknown browser_tab_id/i.test(msg)
          ) {
            return;
          }
          recreatingRef.current = true;
          const recreateUrl = latestUrlRef.current.trim();
          lastSyncedDesktopUrlRef.current = recreateUrl;
          void createDesktopBrowserTab({
            browserTabId,
            profileId: 'default',
            url: recreateUrl,
            bounds: nextBounds,
            allowedLocalRoot: allowedLocalRootRef.current,
          })
            .then((snap) => {
              applyDesktopSnapshot(snap);
              if (mountedRef.current) {
                setTabReadySeq((prev) => prev + 1);
              }
            })
            .catch(() => undefined)
            .finally(() => {
              recreatingRef.current = false;
            });
        },
      );
    },
    [applyDesktopSnapshot, browserTabId],
  );

  // Electron Desktop Mode: 仅依赖 [browserTabId, mode]，切换 URL 绝不拆卸重挂载原生视图；底层静默使用单一默认持久化分区。
  useEffect(() => {
    if (mode !== 'desktop') return;
    const hostEl = hostRef.current;
    if (!hostEl) return;

    tabCreatedRef.current = false;
    lastSyncedDesktopUrlRef.current = '';
    const initialUrl = latestUrlRef.current.trim();
    const initialVisible =
      Boolean(initialUrl) &&
      nativeViewVisibleRef.current &&
      !hasActiveDomOverlay() &&
      !occludedRef.current;

    if (isElectronDesktop() && initialUrl) {
      const rect = hostEl.getBoundingClientRect();
      tabCreatedRef.current = true;
      lastSyncedDesktopUrlRef.current = initialUrl;
      void createDesktopBrowserTab({
        browserTabId,
        profileId: 'default',
        url: initialUrl,
        allowedLocalRoot: allowedLocalRootRef.current,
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
    let resizeRaf: number | null = null;
    if (typeof ResizeObserver !== 'undefined') {
      resizeObserver = new ResizeObserver((entries) => {
        const rect = entries[0]?.contentRect;
        if (resizeRaf !== null) {
          cancelAnimationFrame(resizeRaf);
        }
        // 使用 rAF 合并分屏拖拽期间的高频矩形更新，避免主进程 IPC 抖动
        resizeRaf = requestAnimationFrame(() => {
          resizeRaf = null;
          if (!mountedRef.current) return;
          if (rect && (rect.width === 0 || rect.height === 0)) {
            pushCurrentBounds(false);
            return;
          }
          pushCurrentBounds(
            nativeViewVisibleRef.current &&
              !hasActiveDomOverlay() &&
              !occludedRef.current,
          );
        });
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
      if (resizeRaf !== null) {
        cancelAnimationFrame(resizeRaf);
      }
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

  // 当外部复用已有 BrowserTab 并更新 url prop 时，同步驱动原生 WebContentsView 创建或导航，避免地址栏变了但画面停留旧页。
  useEffect(() => {
    if (mode !== 'desktop' || !isElectronDesktop()) return;
    const nextUrl = effectiveUrl.trim();
    if (!nextUrl || nextUrl === lastSyncedDesktopUrlRef.current) return;
    lastSyncedDesktopUrlRef.current = nextUrl;

    const root = allowedLocalRoot?.trim() || allowedLocalRootRef.current;
    const navPromise = !tabCreatedRef.current
      ? (() => {
          tabCreatedRef.current = true;
          const rect = hostRef.current?.getBoundingClientRect();
          return createDesktopBrowserTab({
            browserTabId,
            profileId: 'default',
            url: nextUrl,
            allowedLocalRoot: root,
            bounds: rect
              ? {
                  x: Math.max(0, Math.round(rect.left)),
                  y: Math.max(0, Math.round(rect.top)),
                  width: Math.max(0, Math.round(rect.width)),
                  height: Math.max(0, Math.round(rect.height)),
                  visible:
                    nativeViewVisibleRef.current &&
                    !hasActiveDomOverlay() &&
                    !occludedRef.current,
                }
              : undefined,
          });
        })()
      : navigateDesktopBrowserTab(browserTabId, nextUrl, root);

    void navPromise
      .then((snap) => {
        applyDesktopSnapshot(snap);
        if (mountedRef.current) {
          setTabReadySeq((prev) => prev + 1);
        }
      })
      .catch((err: unknown) => {
        if (mountedRef.current) {
          setLoadError({
            code: 'ERR_NAVIGATION_FAILED',
            message: err instanceof Error ? err.message : String(err),
            url: nextUrl,
          });
        }
      });
  }, [
    allowedLocalRoot,
    applyDesktopSnapshot,
    browserTabId,
    effectiveUrl,
    mode,
  ]);

  // 当浮层状态、空状态、错误态或路由激活态（usePaneActive）切换时，实时同步原生视图可见性与最新坐标
  useEffect(() => {
    if (mode !== 'desktop') return;
    pushCurrentBounds(nativeViewVisible);
  }, [mode, nativeViewVisible, pushCurrentBounds]);

  const matchesHandoffTarget = useCallback(
    (payloadTabId: string, payloadOrigin: string): boolean => {
      if (payloadTabId === browserTabId) return true;
      if (!payloadOrigin || !latestUrlRef.current.trim()) return false;
      try {
        return new URL(latestUrlRef.current).origin === payloadOrigin;
      } catch {
        return false;
      }
    },
    [browserTabId],
  );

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
        if (matchesHandoffTarget(payload.browser_tab_id, payload.origin)) {
          setLiveHandoff(payload);
          setControlOwner('human');
        }
      },
      onTabUpdated: (snapshot) => {
        if (snapshot.browser_tab_id !== browserTabId) return;
        applyDesktopSnapshot(snapshot);
      },
      onElementCommentAdded: (payload) => {
        if (payload.browser_tab_id !== browserTabId) return;
        getComposerDraftsActions().addBrowserComment(sessionDraftKey, {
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
        getComposerDraftsActions().updateBrowserComment(
          sessionDraftKey,
          payload.id,
          payload.comment,
        );
      },
      onElementCommentDeleted: (payload) => {
        if (payload.browser_tab_id !== browserTabId) return;
        getComposerDraftsActions().removeBrowserComment(
          sessionDraftKey,
          payload.id,
        );
      },
    });
  }, [
    applyDesktopSnapshot,
    browserTabId,
    matchesHandoffTarget,
    sessionDraftKey,
    t,
  ]);

  // Subscribe to Session SSE browser.handoff_required & browser.agent_cursor events (Web + Desktop unified)
  useEffect(() => {
    if (typeof window === 'undefined') return;
    const handleSseHandoff = (rawEvent: Event) => {
      const detail = (rawEvent as CustomEvent<unknown>).detail;
      if (!detail || typeof detail !== 'object') return;
      const rec = detail as Record<string, unknown>;
      const eventTabId =
        typeof rec.browser_tab_id === 'string' ? rec.browser_tab_id : '';
      const eventOrigin = typeof rec.origin === 'string' ? rec.origin : '';
      if (!eventTabId || !matchesHandoffTarget(eventTabId, eventOrigin)) return;
      const rawReason = typeof rec.reason === 'string' ? rec.reason : 'other';
      const validReason: BrowserHandoffEvent['reason'] =
        rawReason === 'passkey' ||
        rawReason === 'captcha' ||
        rawReason === 'login' ||
        rawReason === 'payment' ||
        rawReason === 'permission'
          ? rawReason
          : 'other';
      setLiveHandoff({
        browser_tab_id: eventTabId,
        reason: validReason,
        origin: eventOrigin || 'unknown',
        inbox_item_id:
          typeof rec.inbox_item_id === 'string' ? rec.inbox_item_id : null,
        message: typeof rec.message === 'string' ? rec.message : null,
      });
      setControlOwner('human');
    };
    const handleSseCursor = (rawEvent: Event) => {
      const detail = (rawEvent as CustomEvent<unknown>).detail;
      if (!detail || typeof detail !== 'object') return;
      const rec = detail as Record<string, unknown>;
      if (rec.browser_tab_id !== browserTabId) return;
      setLiveCursor({
        browser_tab_id: browserTabId,
        x: typeof rec.x === 'number' ? rec.x : 0,
        y: typeof rec.y === 'number' ? rec.y : 0,
        action: typeof rec.action === 'string' ? rec.action : 'move',
        label: typeof rec.label === 'string' ? rec.label : null,
      });
    };
    window.addEventListener('ello:browser-handoff-required', handleSseHandoff);
    window.addEventListener('ello:browser-agent-cursor', handleSseCursor);
    return () => {
      window.removeEventListener(
        'ello:browser-handoff-required',
        handleSseHandoff,
      );
      window.removeEventListener('ello:browser-agent-cursor', handleSseCursor);
    };
  }, [browserTabId, matchesHandoffTarget]);

  // Hydrate initial handoff / control_epoch from backend when connected in desktop shell
  useEffect(() => {
    if (
      !isElectronDesktop() ||
      !effectiveHandoffApi?.listTabs ||
      handoffProp !== null ||
      handoffApiProp
    ) {
      return;
    }
    const controller = new AbortController();
    void effectiveHandoffApi
      .listTabs(controller.signal)
      .then((tabs) => {
        if (!mountedRef.current || controller.signal.aborted) return;
        const tabState = tabs.find(
          (item) => item.browser_tab_id === browserTabId,
        );
        if (!tabState) return;
        setControlOwner(tabState.control_owner);
        setControlEpoch(tabState.control_epoch);
        if (tabState.handoff_active) {
          let origin = 'unknown';
          if (tabState.url) {
            try {
              origin = new URL(tabState.url).origin;
            } catch {
              origin = tabState.url;
            }
          }
          setLiveHandoff(
            (prev) =>
              prev ?? {
                browser_tab_id: tabState.browser_tab_id,
                reason: 'login',
                origin,
                inbox_item_id: tabState.handoff_inbox_item_id,
              },
          );
        }
      })
      .catch(() => {
        // Ignore transient disconnect while Electron shell boots.
      });
    return () => {
      controller.abort();
    };
  }, [browserTabId, effectiveHandoffApi, handoffApiProp, handoffProp]);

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
      updateActiveSubTabMeta(browserTabId, { url: targetUrl });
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

        lastSyncedDesktopUrlRef.current = targetUrl;
        const root = allowedLocalRootRef.current;
        const navPromise = !tabCreatedRef.current
          ? (() => {
              tabCreatedRef.current = true;
              const rect = hostRef.current?.getBoundingClientRect();
              return createDesktopBrowserTab({
                browserTabId,
                profileId: 'default',
                url: targetUrl,
                allowedLocalRoot: root,
                bounds: rect
                  ? {
                      x: Math.max(0, Math.round(rect.left)),
                      y: Math.max(0, Math.round(rect.top)),
                      width: Math.max(0, Math.round(rect.width)),
                      height: Math.max(0, Math.round(rect.height)),
                      visible:
                        paneActiveRef.current &&
                        !hasActiveDomOverlay() &&
                        !occludedRef.current,
                    }
                  : undefined,
              });
            })()
          : navigateDesktopBrowserTab(browserTabId, targetUrl, root);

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
      updateActiveSubTabMeta,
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

  const handleSelectSubTab = (nextTabId: string) => {
    if (nextTabId === browserTabId) return;
    const target = subTabs.find((item) => item.browser_tab_id === nextTabId);
    if (!target) return;
    setActiveSubTabId(target.browser_tab_id);
    setUrlInput(target.url);
    setUrlError(null);
    setLoadError(null);
    setInspectMode(false);
    setHistory(target.url.trim() ? [target.url] : []);
    setHistoryIndex(target.url.trim() ? 0 : -1);
    latestUrlRef.current = target.url;
    onUrlChange(target.url);
  };

  const handleNewSubTab = () => {
    const newTabId = createBrowserSubTabId();
    const nextTab: InternalSubTab = {
      browser_tab_id: newTabId,
      url: '',
      title: '',
    };
    setSubTabs((prev) => [...prev, nextTab]);
    setActiveSubTabId(newTabId);
    setUrlInput('');
    setUrlError(null);
    setLoadError(null);
    setInspectMode(false);
    setHistory([]);
    setHistoryIndex(-1);
    latestUrlRef.current = '';
    onUrlChange('');
  };

  const handleCloseSubTab = (targetTabId: string) => {
    if (subTabs.length <= 1) return;
    const idx = subTabs.findIndex(
      (item) => item.browser_tab_id === targetTabId,
    );
    if (idx === -1) return;
    const remaining = subTabs.filter(
      (item) => item.browser_tab_id !== targetTabId,
    );
    if (isElectronDesktop()) {
      void closeDesktopBrowserTab(targetTabId).catch(() => undefined);
    }
    setSubTabs(remaining);
    if (targetTabId === browserTabId) {
      const fallback = remaining[Math.max(0, idx - 1)] ?? remaining[0];
      if (fallback) {
        setActiveSubTabId(fallback.browser_tab_id);
        setUrlInput(fallback.url);
        setLoadError(null);
        latestUrlRef.current = fallback.url;
        onUrlChange(fallback.url);
      }
    }
  };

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
      updateActiveSubTabMeta(browserTabId, { url: '' });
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
    if (!effectiveUrl.trim()) return;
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
      startNavigation(effectiveUrl, { pushHistory: false });
    }
  };

  const handleToggleInspect = async () => {
    if (!effectiveUrl.trim()) return;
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

  const handleToggleDevTools = async () => {
    if (!effectiveUrl.trim()) return;
    if (!isDesktopRuntime) {
      toast.info(t('browser.devToolsDesktopOnly'));
      return;
    }
    const nextOpen = !devtoolsOpen;
    setDevtoolsOpen(nextOpen);
    try {
      const snap = await toggleDesktopBrowserDevTools(browserTabId, nextOpen);
      if (snap) {
        applyDesktopSnapshot(snap);
      }
    } catch {
      if (mountedRef.current) {
        setDevtoolsOpen(!nextOpen);
      }
    }
  };

  const handleAddScreenshot = async () => {
    if (!effectiveUrl.trim() || capturingScreenshot) return;
    const key = sessionDraftKey;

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
          result.url || effectiveUrl,
        );
        if (!attachment) {
          toast.error(t('browser.screenshotFailed'));
          return;
        }
        const current = getComposerDraftsState().drafts[key] ?? EMPTY_DRAFT;
        getComposerDraftsActions().setDraft(key, {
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
        headlessSnapshot.url || effectiveUrl,
      );
      if (attachment) {
        const current = getComposerDraftsState().drafts[key] ?? EMPTY_DRAFT;
        getComposerDraftsActions().setDraft(key, {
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
    if (!effectiveUrl.trim()) return;
    try {
      await navigator.clipboard.writeText(effectiveUrl);
      toast.success(t('browser.urlCopied'));
    } catch {
      toast.error(t('desktop.openInFailed'));
    }
  };

  const handleOpenExternal = async () => {
    if (!effectiveUrl.trim()) return;
    const localPath = localPathFromFileUrl(effectiveUrl);
    if (localPath) {
      const res = await desktopOpenIn('finder', localPath);
      if (!res.ok) {
        toast.error(res.error || t('desktop.openInFailed'));
      }
      return;
    }
    const outcome = await desktopOpenExternalUrl(effectiveUrl);
    if (outcome === 'rejected') {
      toast.error(t('browser.urlInvalid'));
    }
  };

  const handleOpenTerminal = () => {
    if (onOpenTerminal) {
      onOpenTerminal();
      return;
    }
    getWorkbenchActions().openPanelTab({ id: 'terminal', kind: 'terminal' });
  };

  const handleFocusUrlInput = () => {
    urlInputRef.current?.focus();
    urlInputRef.current?.select();
  };

  const applyTabControlState = (tabState: BrowserHandoffTabState) => {
    setControlOwner(tabState.control_owner);
    setControlEpoch(tabState.control_epoch);
    if (tabState.control_owner === 'agent' && !tabState.handoff_active) {
      clearPendingBrowserHandoff(tabState.browser_tab_id);
      clearPendingBrowserHandoff(browserTabId);
      setLiveHandoff(null);
    }
  };

  const handleTakeover = async () => {
    if (handoffBusyRef.current) return;
    handoffBusyRef.current = true;
    setHandoffBusy(true);
    try {
      if (onTakeover) {
        const result = await onTakeover({
          browser_tab_id: browserTabId,
          expected_control_epoch: controlEpoch,
        });
        if (!mountedRef.current) return;
        if (result) {
          applyTabControlState(result);
        } else {
          setControlOwner('human');
          setControlEpoch((prev) => prev + 1);
        }
        toast.success(t('browser.takeoverSuccess'));
        return;
      }

      if (effectiveHandoffApi) {
        const result = await effectiveHandoffApi.takeover({
          browserTabId,
          expectedControlEpoch: controlEpoch,
        });
        if (!mountedRef.current) return;
        applyTabControlState(result.tab);
        if (result.conflicted) {
          toast.info(t('browser.handoffConflictSynced'));
        } else {
          toast.success(t('browser.takeoverSuccess'));
        }
        return;
      }

      if (mountedRef.current) {
        setControlOwner('human');
        setControlEpoch((prev) => prev + 1);
        toast.success(t('browser.takeoverSuccess'));
      }
    } catch (err) {
      if (mountedRef.current) {
        toast.error(err instanceof Error ? err.message : String(err));
      }
    } finally {
      handoffBusyRef.current = false;
      if (mountedRef.current) setHandoffBusy(false);
    }
  };

  const handleHandoffContinue = async () => {
    if (handoffBusyRef.current) return;
    if (!liveHandoff && controlOwner !== 'human') return;
    handoffBusyRef.current = true;
    setHandoffBusy(true);
    try {
      if (liveHandoff && onHandoffContinue) {
        await onHandoffContinue(liveHandoff);
        clearPendingBrowserHandoff(liveHandoff.browser_tab_id);
        clearPendingBrowserHandoff(browserTabId);
        if (mountedRef.current) {
          setLiveHandoff(null);
          setControlOwner('agent');
          setControlEpoch((prev) => prev + 1);
          toast.success(t('browser.handoffResumed'));
        }
        return;
      }

      if (effectiveHandoffApi) {
        const targetTabId = liveHandoff?.browser_tab_id || browserTabId;
        const result = await effectiveHandoffApi.resume({
          browserTabId: targetTabId,
          action: 'completed',
          expectedControlEpoch: controlEpoch,
        });
        if (!mountedRef.current) return;
        applyTabControlState(result.tab);
        if (result.conflicted) {
          toast.info(t('browser.handoffConflictSynced'));
        } else {
          clearPendingBrowserHandoff(targetTabId);
          clearPendingBrowserHandoff(browserTabId);
          setLiveHandoff(null);
          toast.success(t('browser.handoffResumed'));
        }
        return;
      }

      if (mountedRef.current) {
        clearPendingBrowserHandoff(browserTabId);
        setLiveHandoff(null);
        setControlOwner('agent');
        setControlEpoch((prev) => prev + 1);
        toast.success(t('browser.handoffResumed'));
      }
    } catch (err) {
      if (mountedRef.current) {
        toast.error(err instanceof Error ? err.message : String(err));
      }
    } finally {
      handoffBusyRef.current = false;
      if (mountedRef.current) setHandoffBusy(false);
    }
  };

  const handleHandoffCancel = async () => {
    if (handoffBusyRef.current) return;
    if (!liveHandoff && controlOwner !== 'human') return;
    handoffBusyRef.current = true;
    setHandoffBusy(true);
    try {
      if (liveHandoff && onHandoffCancel) {
        await onHandoffCancel(liveHandoff);
        clearPendingBrowserHandoff(liveHandoff.browser_tab_id);
        clearPendingBrowserHandoff(browserTabId);
        if (mountedRef.current) {
          setLiveHandoff(null);
          setControlOwner('agent');
          toast(t('browser.handoffCancelled'));
        }
        return;
      }

      if (effectiveHandoffApi) {
        const targetTabId = liveHandoff?.browser_tab_id || browserTabId;
        const result = await effectiveHandoffApi.resume({
          browserTabId: targetTabId,
          action: 'cancel',
          expectedControlEpoch: controlEpoch,
        });
        if (!mountedRef.current) return;
        applyTabControlState(result.tab);
        if (result.conflicted) {
          toast.info(t('browser.handoffConflictSynced'));
        } else {
          clearPendingBrowserHandoff(targetTabId);
          clearPendingBrowserHandoff(browserTabId);
          setLiveHandoff(null);
          toast(t('browser.handoffCancelled'));
        }
        return;
      }

      if (mountedRef.current) {
        clearPendingBrowserHandoff(browserTabId);
        setLiveHandoff(null);
        setControlOwner('agent');
        toast(t('browser.handoffCancelled'));
      }
    } catch (err) {
      if (mountedRef.current) {
        toast.error(err instanceof Error ? err.message : String(err));
      }
    } finally {
      handoffBusyRef.current = false;
      if (mountedRef.current) setHandoffBusy(false);
    }
  };

  const showControlBanner =
    liveHandoff !== null || controlOwner === 'human' || agentActive;

  return (
    <div
      data-testid="browser-tab"
      data-browser-mode={mode}
      data-browser-tab-id={browserTabId}
      className="flex h-full min-h-0 min-w-0 flex-col overflow-hidden bg-background"
    >
      {/* Compact 28px sub-tab strip (shown only when multiple browser sub-tabs exist) */}
      {subTabs.length > 1 ? (
        <nav
          aria-label={t('browser.subTabListLabel')}
          data-testid="browser-subtabs"
          className="flex h-7 min-w-0 items-center gap-0.5 border-b border-border bg-sidebar px-1.5"
        >
          <div className="flex min-w-0 flex-1 [scrollbar-width:none] items-center gap-0.5 overflow-x-auto">
            {subTabs.map((subTab) => {
              const isActive = subTab.browser_tab_id === browserTabId;
              const label =
                subTab.title.trim() ||
                (subTab.url.trim()
                  ? formatCompactHost(subTab.url)
                  : t('browser.blankTabTitle'));

              return (
                <div
                  key={subTab.browser_tab_id}
                  data-browser-tab-id={subTab.browser_tab_id}
                  className={cn(
                    'group flex h-6 max-w-[160px] min-w-[88px] shrink-0 items-center gap-1 rounded-[5px] px-2 text-[11px] transition-colors',
                    isActive
                      ? 'bg-accent/85 font-medium text-foreground'
                      : 'text-muted-foreground hover:bg-accent/45 hover:text-foreground',
                  )}
                >
                  <button
                    type="button"
                    aria-current={isActive ? 'page' : undefined}
                    data-testid={`browser-subtab-${subTab.browser_tab_id}`}
                    title={subTab.url || label}
                    onClick={() => {
                      handleSelectSubTab(subTab.browser_tab_id);
                    }}
                    className="min-w-0 flex-1 truncate text-left focus:outline-none"
                  >
                    {label}
                  </button>
                  <button
                    type="button"
                    aria-label={t('browser.closeSubTab', { title: label })}
                    data-testid={`browser-subtab-close-${subTab.browser_tab_id}`}
                    onClick={(event) => {
                      event.stopPropagation();
                      handleCloseSubTab(subTab.browser_tab_id);
                    }}
                    className={cn(
                      'inline-grid size-4 shrink-0 place-items-center rounded text-muted-foreground hover:bg-accent hover:text-foreground',
                      isActive
                        ? 'opacity-80 hover:opacity-100'
                        : 'opacity-0 group-hover:opacity-80 focus-visible:opacity-100',
                    )}
                  >
                    <X aria-hidden className="size-3" />
                  </button>
                </div>
              );
            })}
          </div>

          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t('browser.newSubTab')}
            data-testid="browser-subtab-add"
            onClick={handleNewSubTab}
            className="ml-0.5 shrink-0"
          >
            <Plus aria-hidden className="size-3" />
          </Button>
        </nav>
      ) : null}

      {/* Single-row 36px Antigravity browser toolbar */}
      <BrowserToolbar
        urlInput={urlInput}
        committedUrl={effectiveUrl}
        urlError={urlError}
        canGoBack={canGoBack}
        canGoForward={canGoForward}
        loading={loading}
        inspectMode={inspectMode}
        capturingScreenshot={capturingScreenshot}
        devtoolsOpen={devtoolsOpen}
        urlInputRef={urlInputRef}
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
        onToggleDevTools={() => {
          void handleToggleDevTools();
        }}
        onNewSubTab={handleNewSubTab}
      />

      {/* Agent control bar / Atomic human takeover & Needs You handoff banner */}
      {showControlBanner ? (
        <BrowserHandoffBanner
          browserTabId={browserTabId}
          controlOwner={controlOwner}
          controlEpoch={controlEpoch}
          agentActive={agentActive}
          handoff={liveHandoff}
          submitting={handoffBusy}
          onTakeover={() => {
            void handleTakeover();
          }}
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
          url={effectiveUrl}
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
          onOpenTerminal={handleOpenTerminal}
          onChangeUrl={handleFocusUrlInput}
          onHeadlessElementSelect={onHeadlessElementSelect}
        />
      </div>
    </div>
  );
}
