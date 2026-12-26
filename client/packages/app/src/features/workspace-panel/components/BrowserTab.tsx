import { useQueryClient } from '@tanstack/react-query';
import { Plus, X } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import {
  getBrowserSessionSnapshot,
  setBrowserSessionSnapshot,
} from '../model/browser-session-store';

import {
  HIDDEN_BROWSER_BOUNDS,
  collectObservedLayoutElements,
  computeNormalizedBounds,
  createBrowserBoundsSyncScheduler,
  isLayoutTransitionProperty,
  type BrowserBoundsSyncScheduler,
  type BrowserBoundsTuple,
} from './browser-bounds-sync';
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
  isDownloadHandoffEvent,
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
  captureBrowserFreezeFrame,
  captureDesktopBrowserScreenshot,
  closeDesktopBrowserTab,
  createDesktopBrowserTab,
  createProxyFetch,
  desktopOpenExternalUrl,
  desktopOpenIn,
  focusDesktopBrowserComment,
  goDesktopBrowserHistory,
  isElectronDesktop,
  localPathFromFileUrl,
  navigateDesktopBrowserTab,
  reloadDesktopBrowserTab,
  resolveDesktopBrowserDownload,
  setDesktopBrowserInspectMode,
  stopDesktopBrowserTab,
  subscribeDesktopBrowserEvents,
  syncBrowserTabBounds,
  syncDesktopBrowserComments,
  toggleDesktopBrowserDevTools,
  type AttributedBrowserHandoffEvent,
  type BrowserAgentCursorEvent,
  type BrowserDevServer,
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
import {
  useFontSize,
  useRightPanelPrefs,
  useSidebarPrefs,
} from '@/store/prefs';
import {
  getWorkbenchActions,
  useActiveSpaceKey,
  useSpaceLayout,
  useSpaceV3,
} from '@/store/workbench';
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

const OVERLAY_ROLE_SET = new Set(['dialog', 'alertdialog', 'menu', 'listbox']);
const PORTAL_OVERLAY_SELECTOR =
  '[role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"], [data-radix-popper-content-wrapper]';
const NON_PORTAL_BODY_TAGS = new Set([
  'SCRIPT',
  'STYLE',
  'LINK',
  'NOSCRIPT',
  'TEMPLATE',
]);

function resolveBodyRootAncestor(node: Node | null): Element | null {
  if (typeof document === 'undefined' || !node) return null;
  let current: Node | null = node;
  while (current && current.parentNode !== document.body) {
    current = current.parentNode;
  }
  return current instanceof Element ? current : null;
}

function isIgnoredBodyRootChild(
  el: Element,
  hostRootChild: Element | null,
): boolean {
  if (el === hostRootChild || el.id === 'root') return true;
  return NON_PORTAL_BODY_TAGS.has(el.tagName);
}

function isActiveOverlayNode(el: Element): boolean {
  if (el.hasAttribute('data-radix-popper-content-wrapper')) {
    if (el.querySelector('[data-slot="tooltip-content"]')) return false;
    if (el.querySelector('[data-ello-allow-native-browser="true"]')) {
      return false;
    }
    const closed = el.querySelector('[data-state="closed"]');
    const open = el.querySelector('[data-state="open"]');
    return Boolean(open || !closed);
  }
  const role = el.getAttribute('role');
  if (!role || !OVERLAY_ROLE_SET.has(role)) return false;
  if (el.getAttribute('aria-hidden') === 'true') return false;
  if (el.getAttribute('data-state') === 'closed') return false;
  if (el.closest('[data-ello-allow-native-browser="true"]')) return false;
  return true;
}

/**
 * 精准检测 `document.body` 直接子级 Portal/浮层节点中是否存在会遮挡原生浏览器的活跃 Radix 弹层
 * （下拉菜单 / 弹窗 / 选择框 / Popover）：
 * - 显式跳过主应用根容器（`#root` 及当前 `BrowserTab` 所属根容器），绝不对主对话树做全文档扫描；
 * - 显式排除纯悬停 Tooltip 及标注 `data-ello-allow-native-browser="true"` 的左侧批注详情浮窗，
 *   避免悬停图标或查看左侧批注 Popover 时误隐藏右侧 `WebContentsView`。
 */
function hasActiveDomOverlay(ignoredSubtreeNode: Node | null = null): boolean {
  if (typeof document === 'undefined') return false;
  const hostRootChild = resolveBodyRootAncestor(ignoredSubtreeNode);
  for (const child of document.body.children) {
    if (isIgnoredBodyRootChild(child, hostRootChild)) continue;
    if (isActiveOverlayNode(child)) return true;
    const nested = child.querySelectorAll(PORTAL_OVERLAY_SELECTOR);
    for (const el of nested) {
      if (isActiveOverlayNode(el)) return true;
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
  /** 统一标签页 ID（`btab_...`）。 */
  browserTabId?: string;
  /** 可选本地工作区根路径（打开工作区内 `file://` HTML 时传入主进程做安全围栏校验）。 */
  allowedLocalRoot?: string | null;
  /** 可选多子 Tab 初始列表（严守 `browser_tab_id` 命名）。 */
  initialTabs?: readonly BrowserSubTabSeed[];
  /** 后端或宿主自动发现的本地监听开发服务端口（仅在空态引导页展示）。 */
  devServers?: readonly BrowserDevServer[];
  /** 显式覆盖渲染模式（Storybook / 单测使用）；缺省按 `window.elloDesktop` 自动探测。 */
  modeOverride?: BrowserRenderMode;
  /** 初始控制权归属（`control_owner`）。 */
  initialControlOwner?: BrowserControlOwner;
  /** 初始控制权乐观锁纪元（`control_epoch`）。 */
  initialControlEpoch?: number;
  /** Agent 是否正在操作当前页面（为 true 且 `control_owner === 'agent'` 时展示「接管控制」条）。 */
  agentActive?: boolean;
  /** 受控或初始 `browser.handoff_required` 人工接管状态（含来源归属与下载元数据）。 */
  handoff?: AttributedBrowserHandoffEvent | null;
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
  onHandoffContinue?: (
    handoff: AttributedBrowserHandoffEvent,
  ) => Promise<void> | void;
  onHandoffCancel?: (
    handoff: AttributedBrowserHandoffEvent,
  ) => Promise<void> | void;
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
  const { t, pick } = useI18n();
  const queryClient = useQueryClient();
  const paneActive = usePaneActive();
  const { boot, credentials } = useConnection();

  const defaultBrowserTabId =
    browserTabIdProp ?? (sessionId ? `btab_${sessionId}` : 'btab_default');

  const restoredSnapshot = useMemo(
    () =>
      initialTabs && initialTabs.length > 0
        ? undefined
        : getBrowserSessionSnapshot(defaultBrowserTabId),
    [defaultBrowserTabId, initialTabs],
  );

  const [subTabs, setSubTabs] = useState<InternalSubTab[]>(() => {
    if (initialTabs && initialTabs.length > 0) {
      return initialTabs.map((item) => ({
        browser_tab_id: item.browser_tab_id,
        url: item.url,
        title: item.title ?? '',
      }));
    }
    if (restoredSnapshot && restoredSnapshot.subTabs.length > 0) {
      return restoredSnapshot.subTabs;
    }
    return [{ browser_tab_id: defaultBrowserTabId, url, title: '' }];
  });
  const [activeSubTabId, setActiveSubTabId] = useState<string>(() => {
    if (initialTabs?.[0]?.browser_tab_id) return initialTabs[0].browser_tab_id;
    if (restoredSnapshot?.activeSubTabId) {
      return restoredSnapshot.activeSubTabId;
    }
    return defaultBrowserTabId;
  });

  const activeSubTab =
    subTabs.find((tab) => tab.browser_tab_id === activeSubTabId) ?? subTabs[0];
  const browserTabId = activeSubTab?.browser_tab_id ?? defaultBrowserTabId;
  const effectiveUrl = subTabs.length === 1 ? url : (activeSubTab?.url ?? url);

  const mode: BrowserRenderMode =
    modeOverride ?? (isElectronDesktop() ? 'desktop' : 'headless');

  const [urlInput, setUrlInput] = useState(effectiveUrl);
  const [urlError, setUrlError] = useState<string | null>(null);
  const [history, setHistory] = useState<string[]>(() => {
    if (restoredSnapshot && restoredSnapshot.history.length > 0) {
      return restoredSnapshot.history;
    }
    return effectiveUrl.trim() ? [effectiveUrl] : [];
  });
  const [historyIndex, setHistoryIndex] = useState(() => {
    if (restoredSnapshot && restoredSnapshot.history.length > 0) {
      return Math.min(
        restoredSnapshot.historyIndex,
        restoredSnapshot.history.length - 1,
      );
    }
    return effectiveUrl.trim() ? 0 : -1;
  });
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
  const [controlOwner, setControlOwner] = useState<BrowserControlOwner>(
    handoffProp
      ? 'human'
      : (restoredSnapshot?.controlOwner ?? initialControlOwner),
  );
  const [controlEpoch, setControlEpoch] = useState<number>(
    restoredSnapshot?.controlEpoch ?? initialControlEpoch,
  );
  const [liveHandoff, setLiveHandoff] =
    useState<AttributedBrowserHandoffEvent | null>(handoffProp);
  const [handoffBusy, setHandoffBusy] = useState(false);
  const [liveCursor, setLiveCursor] = useState<BrowserAgentCursorEvent | null>(
    agentCursorProp,
  );
  const [overlayOpen, setOverlayOpen] = useState(false);
  const [tabReadySeq, setTabReadySeq] = useState(0);
  const [freezeFrameDataUrl, setFreezeFrameDataUrl] = useState<string | null>(
    null,
  );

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

  // 订阅影响浏览器绝对坐标的布局状态（侧栏折叠/宽度、字号缩放、分屏比例与激活标签）
  const sidebarPrefs = useSidebarPrefs();
  const rightPanelPrefs = useRightPanelPrefs();
  const fontSize = useFontSize();
  const activeSpaceKey = useActiveSpaceKey();
  const activeSpaceLayout = useSpaceLayout(activeSpaceKey);
  const activeSpaceV3 = useSpaceV3(activeSpaceKey);
  const activeSplitRatio = activeSpaceLayout?.splitRatio ?? null;
  const activeHasSecondary = Boolean(activeSpaceLayout?.secondary);
  const activePrimaryTabId = activeSpaceLayout?.primary.activeTabId ?? '';
  const activeSecondaryTabId = activeSpaceLayout?.secondary?.activeTabId ?? '';
  const activeV3SessionLayout = activeSpaceV3?.activeSessionId
    ? activeSpaceV3.layoutsBySessionId[activeSpaceV3.activeSessionId]
    : null;

  useEffect(() => {
    if (initialTabs && initialTabs.length > 0) return;
    setBrowserSessionSnapshot(defaultBrowserTabId, {
      subTabs,
      activeSubTabId,
      history,
      historyIndex,
      controlOwner,
      controlEpoch,
    });
  }, [
    activeSubTabId,
    controlEpoch,
    controlOwner,
    defaultBrowserTabId,
    history,
    historyIndex,
    initialTabs,
    subTabs,
  ]);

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
    setLiveHandoff(handoffProp);
    if (handoffProp) {
      setControlOwner('human');
    }
  }, [handoffProp]);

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
  const boundsSchedulerRef = useRef<BrowserBoundsSyncScheduler | null>(null);
  const freezeSeqRef = useRef(0);
  const freezeCaptureInFlightRef = useRef(false);
  const freezeFrameDataUrlRef = useRef<string | null>(null);
  const wasNativeViewVisibleRef = useRef(false);
  const freezeTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const freezeRafRef = useRef<number | null>(null);

  useEffect(() => {
    freezeFrameDataUrlRef.current = freezeFrameDataUrl;
  }, [freezeFrameDataUrl]);

  const clearFreezeTimers = useCallback(() => {
    if (freezeTimerRef.current !== null) {
      clearTimeout(freezeTimerRef.current);
      freezeTimerRef.current = null;
    }
    if (freezeRafRef.current !== null) {
      if (typeof cancelAnimationFrame === 'function') {
        cancelAnimationFrame(freezeRafRef.current);
      } else {
        clearTimeout(freezeRafRef.current);
      }
      freezeRafRef.current = null;
    }
  }, []);

  const dispatchBoundsToDesktop = useCallback(
    (nextBounds: BrowserBoundsTuple) => {
      if (!isElectronDesktop() || !tabCreatedRef.current) return;
      if (freezeCaptureInFlightRef.current && !nextBounds.visible) {
        // 本次隐藏被在途冻结捕获拦截未真正下发，清空调度器去重缓存防止后续 hideNow 被吞掉
        boundsSchedulerRef.current?.resetLastSent();
        return;
      }
      void syncBrowserTabBounds(browserTabId, nextBounds).catch(
        (err: unknown) => {
          // 若后台隐藏保活池（6-LRU）回收了该视图，再次可见时按保留 URL 自动重建
          const msg = err instanceof Error ? err.message : String(err);
          if (
            !nextBounds.visible ||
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
    const isEffectivelyVisible = () =>
      mountedRef.current &&
      nativeViewVisibleRef.current &&
      !hasActiveDomOverlay() &&
      !occludedRef.current;

    const initialUrl = latestUrlRef.current.trim();
    const initialVisible = Boolean(initialUrl) && isEffectivelyVisible();
    const initialBounds = computeNormalizedBounds(
      hostEl.getBoundingClientRect(),
      initialVisible,
    );

    const scheduler = createBrowserBoundsSyncScheduler({
      measure: () => {
        const el = hostRef.current;
        if (!el || !el.isConnected) return null;
        return el.getBoundingClientRect();
      },
      isVisible: isEffectivelyVisible,
      onBoundsChange: dispatchBoundsToDesktop,
    });
    boundsSchedulerRef.current = scheduler;

    if (isElectronDesktop() && initialUrl) {
      tabCreatedRef.current = true;
      lastSyncedDesktopUrlRef.current = initialUrl;
      void createDesktopBrowserTab({
        browserTabId,
        profileId: 'default',
        url: initialUrl,
        allowedLocalRoot: allowedLocalRootRef.current,
        bounds: initialBounds,
      })
        .then((snap) => {
          applyDesktopSnapshot(snap);
          if (mountedRef.current) {
            setTabReadySeq((prev) => prev + 1);
          }
        })
        .catch(() => undefined);
    }

    scheduler.syncNow({ visibleOverride: initialVisible });

    // 同时监听 hostEl、关键祖先布局容器、左右伸缩侧栏与 documentElement，
    // 即使 hostEl 宽高不变仅发生水平/垂直平移（侧栏收起展开/分屏拖移）也能立即触发帧同步。
    let resizeObserver: ResizeObserver | null = null;
    if (typeof ResizeObserver !== 'undefined') {
      resizeObserver = new ResizeObserver((entries) => {
        if (!mountedRef.current) return;
        const currentHost = hostRef.current;
        for (const entry of entries) {
          if (
            entry.target === currentHost &&
            (entry.contentRect.width <= 0 || entry.contentRect.height <= 0)
          ) {
            scheduler.hideNow({ force: true });
            return;
          }
        }
        scheduler.scheduleSettle();
      });
      for (const observedEl of collectObservedLayoutElements(hostEl)) {
        resizeObserver.observe(observedEl);
      }
    }

    const onViewportLayoutShift = () => {
      if (!mountedRef.current) return;
      scheduler.scheduleSettle();
    };
    window.addEventListener('resize', onViewportLayoutShift, { passive: true });
    window.addEventListener('scroll', onViewportLayoutShift, {
      capture: true,
      passive: true,
    });
    const visualViewport = window.visualViewport;
    visualViewport?.addEventListener('resize', onViewportLayoutShift);
    visualViewport?.addEventListener('scroll', onViewportLayoutShift);

    // 捕获布局类 CSS 过渡（如侧栏 240ms width / 分屏 220ms flex-basis），逐帧跟随坐标直到过渡完成
    const onTransitionRun = (event: TransitionEvent) => {
      if (!mountedRef.current) return;
      if (!isLayoutTransitionProperty(event.propertyName)) return;
      scheduler.notifyTransitionStart();
    };
    const onTransitionEnd = (event: TransitionEvent) => {
      if (!mountedRef.current) return;
      if (!isLayoutTransitionProperty(event.propertyName)) return;
      scheduler.notifyTransitionEnd();
    };
    document.addEventListener('transitionrun', onTransitionRun, true);
    document.addEventListener('transitionend', onTransitionEnd, true);
    document.addEventListener('transitioncancel', onTransitionEnd, true);

    // 仅监听 `document.body` 直接子节点增删（绝不开 `subtree: true` 扫射主对话树），
    // 并仅为活跃 Portal 兄弟节点挂轻量局部属性监听，配合 rAF 合帧彻底消除左栏流式吐字引起的无效全站扫描。
    let bodyObserver: MutationObserver | null = null;
    const portalObservers = new Map<Element, MutationObserver>();
    let overlayCheckRafId: number | null = null;
    if (typeof MutationObserver !== 'undefined') {
      const hostRootChild = resolveBodyRootAncestor(hostEl);
      const runOverlaySync = () => {
        if (!mountedRef.current) return;
        const nextOverlay = hasActiveDomOverlay(hostRef.current);
        setOverlayOpen((prev) => (prev === nextOverlay ? prev : nextOverlay));
      };
      const scheduleOverlaySync = () => {
        if (typeof requestAnimationFrame !== 'function') {
          runOverlaySync();
          return;
        }
        if (overlayCheckRafId !== null) return;
        overlayCheckRafId = requestAnimationFrame(() => {
          overlayCheckRafId = null;
          runOverlaySync();
        });
      };
      const watchPortalSibling = (el: Element) => {
        if (
          portalObservers.has(el) ||
          isIgnoredBodyRootChild(el, hostRootChild)
        ) {
          return;
        }
        const childObserver = new MutationObserver(scheduleOverlaySync);
        childObserver.observe(el, {
          childList: true,
          subtree: true,
          attributes: true,
          attributeFilter: ['data-state', 'role', 'hidden', 'aria-hidden'],
        });
        portalObservers.set(el, childObserver);
      };
      const unwatchPortalSibling = (el: Element) => {
        const existing = portalObservers.get(el);
        if (!existing) return;
        existing.disconnect();
        portalObservers.delete(el);
      };

      for (const child of document.body.children) {
        watchPortalSibling(child);
      }
      runOverlaySync();

      bodyObserver = new MutationObserver((records) => {
        let relevantMutation = false;
        for (const rec of records) {
          for (const node of rec.addedNodes) {
            if (
              node instanceof Element &&
              !isIgnoredBodyRootChild(node, hostRootChild)
            ) {
              watchPortalSibling(node);
              relevantMutation = true;
            }
          }
          for (const node of rec.removedNodes) {
            if (node instanceof Element) {
              if (portalObservers.has(node)) {
                unwatchPortalSibling(node);
                relevantMutation = true;
              } else if (!isIgnoredBodyRootChild(node, hostRootChild)) {
                relevantMutation = true;
              }
            }
          }
        }
        if (relevantMutation) {
          scheduleOverlaySync();
        }
      });
      bodyObserver.observe(document.body, { childList: true });
    }

    return () => {
      window.removeEventListener('resize', onViewportLayoutShift);
      window.removeEventListener('scroll', onViewportLayoutShift, true);
      visualViewport?.removeEventListener('resize', onViewportLayoutShift);
      visualViewport?.removeEventListener('scroll', onViewportLayoutShift);
      document.removeEventListener('transitionrun', onTransitionRun, true);
      document.removeEventListener('transitionend', onTransitionEnd, true);
      document.removeEventListener('transitioncancel', onTransitionEnd, true);
      resizeObserver?.disconnect();
      bodyObserver?.disconnect();
      for (const observer of portalObservers.values()) {
        observer.disconnect();
      }
      portalObservers.clear();
      if (
        overlayCheckRafId !== null &&
        typeof cancelAnimationFrame === 'function'
      ) {
        cancelAnimationFrame(overlayCheckRafId);
        overlayCheckRafId = null;
      }
      scheduler.dispose();
      if (boundsSchedulerRef.current === scheduler) {
        boundsSchedulerRef.current = null;
      }
      if (isElectronDesktop() && tabCreatedRef.current) {
        void syncBrowserTabBounds(browserTabId, HIDDEN_BROWSER_BOUNDS).catch(
          () => undefined,
        );
      }
    };
  }, [applyDesktopSnapshot, browserTabId, dispatchBoundsToDesktop, mode]);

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
          const initialVisible =
            nativeViewVisibleRef.current &&
            !hasActiveDomOverlay(hostRef.current) &&
            !occludedRef.current;
          return createDesktopBrowserTab({
            browserTabId,
            profileId: 'default',
            url: nextUrl,
            allowedLocalRoot: root,
            bounds: rect
              ? computeNormalizedBounds(rect, initialVisible)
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

  // 切换子标签或退出桌面模式时清空旧冻结帧与在途捕获序号，杜绝跨页残影
  useEffect(() => {
    freezeSeqRef.current += 1;
    freezeCaptureInFlightRef.current = false;
    freezeFrameDataUrlRef.current = null;
    wasNativeViewVisibleRef.current = false;
    clearFreezeTimers();
    setFreezeFrameDataUrl(null);
    return () => {
      freezeSeqRef.current += 1;
      freezeCaptureInFlightRef.current = false;
      freezeFrameDataUrlRef.current = null;
      clearFreezeTimers();
    };
  }, [browserTabId, clearFreezeTimers, mode]);

  // 当浮层状态、空状态、错误态或路由激活态（usePaneActive）切换时，
  // 若原生视图因侧栏 hover-peek、全局一叠、弹窗或菜单被临时遮挡，先经 Electron 40 冻结帧 IPC
  // 捕获当前画面铺在宿主槽内再隐藏原生 WebContentsView，彻底杜绝穿模与黑屏闪烁。
  useEffect(() => {
    if (mode !== 'desktop') return;
    const scheduler = boundsSchedulerRef.current;
    if (!scheduler) return;

    if (nativeViewVisible) {
      wasNativeViewVisibleRef.current = true;
      freezeSeqRef.current += 1;
      freezeCaptureInFlightRef.current = false;
      freezeFrameDataUrlRef.current = null;
      clearFreezeTimers();
      scheduler.scheduleSettle({ minFrames: 4, stableFrames: 4 });
      setFreezeFrameDataUrl(null);
      return;
    }

    const occludedWhileStageShown =
      paneActive &&
      Boolean(effectiveUrl.trim()) &&
      !loadError &&
      (overlayOpen || nativeBrowserOccludedCount > 0);

    // 同一轮遮挡期间若 overlayOpen 与 nativeBrowserOccludedCount 相继变更（如弹窗/命令面板挂载），
    // 正在进行或已落帧的冻结捕获必须保持完整，绝不因二次副作用误取消或清空冻结帧。
    if (
      occludedWhileStageShown &&
      (freezeCaptureInFlightRef.current ||
        freezeFrameDataUrlRef.current !== null)
    ) {
      return;
    }

    const shouldCaptureFreeze =
      wasNativeViewVisibleRef.current &&
      occludedWhileStageShown &&
      isElectronDesktop() &&
      tabCreatedRef.current &&
      typeof window.elloDesktop?.captureBrowserFreezeFrame === 'function';

    wasNativeViewVisibleRef.current = false;
    freezeSeqRef.current += 1;
    const captureSeq = freezeSeqRef.current;
    clearFreezeTimers();

    if (!shouldCaptureFreeze) {
      freezeCaptureInFlightRef.current = false;
      if (!occludedWhileStageShown) {
        freezeFrameDataUrlRef.current = null;
        setFreezeFrameDataUrl(null);
      }
      scheduler.hideNow({ force: true });
      return;
    }

    freezeCaptureInFlightRef.current = true;
    const finalizeHide = () => {
      if (
        !mountedRef.current ||
        freezeSeqRef.current !== captureSeq ||
        nativeViewVisibleRef.current
      ) {
        return;
      }
      freezeCaptureInFlightRef.current = false;
      clearFreezeTimers();
      boundsSchedulerRef.current?.hideNow({ force: true });
    };

    // 渲染侧兜底超时（与主进程 250ms 冻结帧预算对齐），防止异常通道悬挂或 rAF 暂停导致原生视图未隐藏
    freezeTimerRef.current = setTimeout(finalizeHide, 280);

    void captureBrowserFreezeFrame(browserTabId).then((frame) => {
      if (
        !mountedRef.current ||
        freezeSeqRef.current !== captureSeq ||
        nativeViewVisibleRef.current
      ) {
        return;
      }
      if (frame?.dataUrl) {
        freezeFrameDataUrlRef.current = frame.dataUrl;
        setFreezeFrameDataUrl(frame.dataUrl);
        if (typeof requestAnimationFrame === 'function') {
          freezeRafRef.current = requestAnimationFrame(() => {
            freezeRafRef.current = null;
            finalizeHide();
          });
        } else {
          finalizeHide();
        }
        return;
      }
      finalizeHide();
    });
  }, [
    browserTabId,
    clearFreezeTimers,
    effectiveUrl,
    loadError,
    mode,
    nativeBrowserOccludedCount,
    nativeViewVisible,
    overlayOpen,
    paneActive,
  ]);

  // 原生视图建页/重建就绪后强制刷新一次最新坐标，消除建页异步窗口期内发生的布局偏移
  useEffect(() => {
    if (mode !== 'desktop' || tabReadySeq === 0) return;
    const scheduler = boundsSchedulerRef.current;
    if (!scheduler) return;
    scheduler.resetLastSent();
    if (!nativeViewVisibleRef.current) {
      scheduler.hideNow({ force: true });
    } else {
      scheduler.syncNow({ force: true });
      scheduler.scheduleSettle({ minFrames: 4, stableFrames: 4 });
    }
  }, [mode, tabReadySeq]);

  const showControlBanner =
    liveHandoff !== null || controlOwner === 'human' || agentActive;

  const lastSyncedFontSizeRef = useRef(fontSize);

  // 桌面字号缩放变更时强制清空去重缓存并立即重发边界，确保即使某轴 CSS 数值巧合不变也能触发主进程 DIP 重算
  useEffect(() => {
    if (lastSyncedFontSizeRef.current === fontSize) return;
    lastSyncedFontSizeRef.current = fontSize;
    if (mode !== 'desktop' || !nativeViewVisibleRef.current) return;
    const scheduler = boundsSchedulerRef.current;
    if (!scheduler) return;
    scheduler.resetLastSent();
    scheduler.syncNow({ force: true });
    scheduler.scheduleSettle({ minFrames: 6, stableFrames: 4 });
  }, [fontSize, mode]);

  // 布局 store 状态变化（左侧栏折叠/宽、右侧栏开关/宽、分屏比例、激活标签、子标签条或接管横幅显隐）时主动启动帧同步
  useEffect(() => {
    if (mode !== 'desktop' || !nativeViewVisibleRef.current) return;
    boundsSchedulerRef.current?.scheduleSettle({
      minFrames: 6,
      stableFrames: 4,
    });
  }, [
    mode,
    sidebarPrefs.collapsed,
    sidebarPrefs.width,
    rightPanelPrefs.open,
    rightPanelPrefs.width,
    activeSpaceKey,
    activeSplitRatio,
    activeHasSecondary,
    activePrimaryTabId,
    activeSecondaryTabId,
    activeV3SessionLayout,
    subTabs.length,
    showControlBanner,
  ]);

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
  }, [applyDesktopSnapshot, browserTabId, sessionDraftKey, t]);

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
                  ? computeNormalizedBounds(
                      rect,
                      paneActiveRef.current &&
                        !hasActiveDomOverlay() &&
                        !occludedRef.current,
                    )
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

  const clearLocalHandoffCache = useCallback(() => {
    queryClient.setQueryData<AttributedBrowserHandoffEvent | null>(
      ['browser-handoff-by-tab', browserTabId],
      null,
    );
  }, [browserTabId, queryClient]);

  const handleHandoffContinue = async () => {
    if (handoffBusyRef.current) return;
    if (!liveHandoff && controlOwner !== 'human') return;
    handoffBusyRef.current = true;
    setHandoffBusy(true);
    try {
      if (liveHandoff && onHandoffContinue) {
        await onHandoffContinue(liveHandoff);
        if (mountedRef.current) {
          setLiveHandoff(null);
          clearLocalHandoffCache();
          setControlOwner('agent');
          setControlEpoch((prev) => prev + 1);
          toast.success(t('browser.handoffResumed'));
        }
        return;
      }

      // 本地 Electron `will-download` 拦截无服务端接管记录，必须走受控桌面 IPC 续传，严禁误调服务端 /resume
      if (
        liveHandoff &&
        isDownloadHandoffEvent(liveHandoff) &&
        !liveHandoff.inbox_item_id
      ) {
        const result = liveHandoff.download_id
          ? await resolveDesktopBrowserDownload(
              browserTabId,
              liveHandoff.download_id,
              'allow',
            )
          : null;
        if (mountedRef.current) {
          setLiveHandoff(null);
          clearLocalHandoffCache();
          setControlOwner('agent');
          if (result && !result.ok) {
            toast.info(
              pick({
                zh: '该下载确认已过期，请重新触发下载',
                en: 'Download confirmation expired; trigger download again',
              }),
            );
          } else {
            toast.success(
              pick({ zh: '已允许继续下载', en: 'Download allowed' }),
            );
          }
        }
        return;
      }

      if (effectiveHandoffApi) {
        const result = await effectiveHandoffApi.resume({
          browserTabId,
          action: 'completed',
          expectedControlEpoch: controlEpoch,
        });
        if (!mountedRef.current) return;
        applyTabControlState(result.tab);
        if (result.conflicted) {
          toast.info(t('browser.handoffConflictSynced'));
        } else {
          setLiveHandoff(null);
          clearLocalHandoffCache();
          toast.success(t('browser.handoffResumed'));
        }
        return;
      }

      if (mountedRef.current) {
        setLiveHandoff(null);
        clearLocalHandoffCache();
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
        if (mountedRef.current) {
          setLiveHandoff(null);
          clearLocalHandoffCache();
          setControlOwner('agent');
          toast(t('browser.handoffCancelled'));
        }
        return;
      }

      // 本地 Electron `will-download` 拦截取消必须走受控桌面 IPC 清理，严禁误调服务端 /resume
      if (
        liveHandoff &&
        isDownloadHandoffEvent(liveHandoff) &&
        !liveHandoff.inbox_item_id
      ) {
        if (liveHandoff.download_id) {
          await resolveDesktopBrowserDownload(
            browserTabId,
            liveHandoff.download_id,
            'cancel',
          );
        }
        if (mountedRef.current) {
          setLiveHandoff(null);
          clearLocalHandoffCache();
          setControlOwner('agent');
          toast(pick({ zh: '已拦截该文件下载', en: 'Download blocked' }));
        }
        return;
      }

      if (effectiveHandoffApi) {
        const result = await effectiveHandoffApi.resume({
          browserTabId,
          action: 'cancel',
          expectedControlEpoch: controlEpoch,
        });
        if (!mountedRef.current) return;
        applyTabControlState(result.tab);
        if (result.conflicted) {
          toast.info(t('browser.handoffConflictSynced'));
        } else {
          setLiveHandoff(null);
          clearLocalHandoffCache();
          toast(t('browser.handoffCancelled'));
        }
        return;
      }

      if (mountedRef.current) {
        setLiveHandoff(null);
        clearLocalHandoffCache();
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
          freezeFrameDataUrl={freezeFrameDataUrl}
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
