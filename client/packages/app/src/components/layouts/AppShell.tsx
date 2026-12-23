import {
  ArrowLeft,
  ArrowRight,
  Menu,
  PanelLeftClose,
  PanelLeftOpen,
  PanelRight,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from 'react';
import {
  NavigationType,
  useInRouterContext,
  useLocation,
  useNavigate,
  useNavigationType,
} from 'react-router';

import { APP_RAIL_WIDTH, computeShellLayout } from './layout-math';
import { ResizeHandle } from './ResizeHandle';
import {
  PaneActiveContext,
  ShellChromeContext,
  TopChromeSlotsContext,
  type ShellChrome,
  type TopChromeSlots,
} from './shell-context';
import { useMacTrafficLightInset } from './use-mac-traffic-lights';

import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetTitle,
} from '@/components/ui/sheet';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { handleTitlebarDoubleClick } from '@/lib/desktop';
import { ariaShortcut, shortcutText } from '@/lib/keymap';
import { isMac } from '@/lib/platform';
import {
  formatNavLocation,
  getNavHistoryActions,
  getNavHistoryState,
  isLiveNavPath,
  matchNavHistoryShortcut,
  matchNavMouseButton,
  resetNavHistoryState,
  useNavCanGoBack,
  useNavCanGoForward,
  type NavTraversalPlan,
} from '@/store/nav-history';
import {
  getOverlaysActions,
  getOverlaysState,
  useDrawerOpen,
  useFocusComposerRequestSeq,
  useOverlaysActions,
} from '@/store/overlays';
import {
  SIDEBAR_WIDTH,
  usePrefsActions,
  useRightPanelInstant,
  useRightPanelPrefs,
  useSidebarPrefs,
} from '@/store/prefs';
import { useRpMax } from '@/store/workbench';
import { cn } from '@/utils/cn';

const NARROW_MEDIA = '(max-width: 767px)';

function readEffectiveViewportWidth(): number {
  const w = typeof window !== 'undefined' ? window.innerWidth : 1280;
  if (
    w >= 768 &&
    typeof matchMedia === 'function' &&
    matchMedia(NARROW_MEDIA).matches
  ) {
    return 720;
  }
  return w;
}

function useViewportWidth(override?: number): number {
  const [width, setWidth] = useState(() =>
    typeof override === 'number' ? override : readEffectiveViewportWidth(),
  );
  useEffect(() => {
    if (typeof override === 'number') {
      setWidth(override);
      return;
    }
    const update = () => {
      setWidth(readEffectiveViewportWidth());
    };
    window.addEventListener('resize', update);
    const mq =
      typeof matchMedia === 'function' ? matchMedia(NARROW_MEDIA) : null;
    mq?.addEventListener('change', update);
    return () => {
      window.removeEventListener('resize', update);
      mq?.removeEventListener('change', update);
    };
  }, [override]);
  return typeof override === 'number' ? override : width;
}

function readBrowserHistoryIndex(): number | null {
  if (typeof window === 'undefined') return null;
  const idx = (window.history.state as { idx?: unknown } | null)?.idx;
  return typeof idx === 'number' && Number.isFinite(idx) ? idx : null;
}

/**
 * Router 上下文桥接器：仅在存在 React Router 时挂载，将路由变化同步至 `nav-history` 历史栈，
 * 绑定 `⌘[` / `⌘]`（非 macOS 为 `Alt+Left` / `Alt+Right`）与鼠标前进/后退侧键，
 * 并优先使用原生 `history.go(delta)` / `replace` 步进杜绝与鼠标侧键产生历史栈倒置。
 */
function AppShellNavHistoryBridge({
  traverseRef,
}: {
  traverseRef: RefObject<((plan: NavTraversalPlan) => void) | null>;
}) {
  const location = useLocation();
  const navigationType = useNavigationType();
  const routerNavigate = useNavigate();

  const executeTraversal = useCallback(
    (plan: NavTraversalPlan) => {
      if (!plan.target) return;
      const currentIdx = readBrowserHistoryIndex();
      if (currentIdx !== null && plan.targetHistoryIdx !== null) {
        const delta = plan.targetHistoryIdx - currentIdx;
        if (delta !== 0) {
          void routerNavigate(delta);
          return;
        }
      }
      // MemoryRouter 或无 history.state.idx 环境：使用 replace 跳转，绝不压入多余 PUSH 条目造成侧键倒置
      void routerNavigate(plan.target, { replace: true });
    },
    [routerNavigate],
  );

  useEffect(() => {
    traverseRef.current = executeTraversal;
    return () => {
      traverseRef.current = null;
    };
  }, [executeTraversal, traverseRef]);

  // 卸载整壳时清空会话级历史栈，保证单测与 Storybook 切换零残留
  useEffect(() => {
    return () => {
      resetNavHistoryState();
    };
  }, []);

  const currentPath = formatNavLocation(location);
  useEffect(() => {
    const prevIndex = getNavHistoryState().index;
    getNavHistoryActions().record(
      currentPath,
      navigationType,
      readBrowserHistoryIndex(),
    );
    // 若浏览器原生 POP 落在了已删除的 Bot / Session 上，自动顺着同一方向跳过失效条目
    if (navigationType === NavigationType.Pop) {
      const snap = getNavHistoryState();
      if (!isLiveNavPath(currentPath, snap.liveCatalog)) {
        const movedForward = snap.index > prevIndex;
        const skipPlan = movedForward
          ? getNavHistoryActions().stepForwardPlan()
          : getNavHistoryActions().stepBackPlan();
        if (skipPlan.target) {
          executeTraversal(skipPlan);
        }
      }
    }
  }, [currentPath, executeTraversal, navigationType]);

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      const overlays = getOverlaysState();
      if (overlays.dialog !== null) return;
      const direction = matchNavHistoryShortcut(event, { mac: isMac() });
      if (!direction) return;
      if (overlays.deck !== null) {
        if (direction === 'back') {
          event.preventDefault();
          getOverlaysActions().closeDeck();
        }
        return;
      }
      event.preventDefault();
      const plan =
        direction === 'back'
          ? getNavHistoryActions().stepBackPlan()
          : getNavHistoryActions().stepForwardPlan();
      executeTraversal(plan);
    };

    const onMouseSideButton = (event: MouseEvent) => {
      const overlays = getOverlaysState();
      if (overlays.dialog !== null) return;
      const direction = matchNavMouseButton(event);
      if (!direction) return;
      if (overlays.deck !== null) {
        if (direction === 'back') {
          event.preventDefault();
          getOverlaysActions().closeDeck();
        }
        return;
      }
      event.preventDefault();
      const plan =
        direction === 'back'
          ? getNavHistoryActions().stepBackPlan()
          : getNavHistoryActions().stepForwardPlan();
      executeTraversal(plan);
    };

    window.addEventListener('keydown', onKeyDown);
    window.addEventListener('mouseup', onMouseSideButton);
    return () => {
      window.removeEventListener('keydown', onKeyDown);
      window.removeEventListener('mouseup', onMouseSideButton);
    };
  }, [executeTraversal]);

  return null;
}

export interface AppShellProps {
  /** 左侧 40px AppRail。 */
  appRail?: ReactNode;
  /** Bots 路由顶栏 TabBar。 */
  tabBar?: ReactNode;
  /** 左侧栏内容；窄屏抽屉中选择会话后调用 onNavigate 关闭抽屉。 */
  sidebar: (props: {
    onNavigate?: () => void;
    onCollapse?: () => void;
  }) => ReactNode;
  /** 可选右侧辅助栏内容（仅在有上下文面板的页面传入）。 */
  rightPanel?: ReactNode;
  /** 底部 24px 全宽 StatusBar。 */
  statusBar?: ReactNode;
  /** 当前是否处于 Bots 对话工作区路由（非 Bots 路由走 w-0 inert 保活 + 单层 36px PageHeader）。 */
  isBotsRoute?: boolean;
  /** 非 Bots 路由渲染的内容（与 children 分离以保持 Bots 子树 w-0 inert 保活）。 */
  nonBotsContent?: ReactNode;
  /** 供 Storybook 覆盖 macOS 红绿灯安全区门控。 */
  simulateMacTrafficLights?: boolean;
  /** 供 Storybook/单测模拟视口宽度（720/768/1024/1280）。 */
  viewportWidthOverride?: number;
  children: ReactNode;
}

/**
 * 四象限安静壳层：
 * - Top Chrome（36px 固定，唯一顶栏，Left/Main/Right 三区与下方列宽 0.0px 对齐）
 * - Middle（40px AppRail + Bots 工作区 w-0 inert 保活子树 / 非对话路由主区）
 * - Bottom（24px 全宽 StatusBar）
 * - 四档视口断点无损实时钳制，绝不覆写 prefs 持久化宽度
 */
export function AppShell({
  appRail,
  tabBar,
  sidebar,
  rightPanel,
  statusBar,
  isBotsRoute = true,
  nonBotsContent,
  simulateMacTrafficLights,
  viewportWidthOverride,
  children,
}: AppShellProps) {
  const viewportWidth = useViewportWidth(viewportWidthOverride);
  const showTrafficLightInset = useMacTrafficLightInset(
    simulateMacTrafficLights,
  );

  const prefSidebarCollapsed = useSidebarPrefs().collapsed;
  const prefSidebarWidth = useSidebarPrefs().width;
  const toggleSidebar = usePrefsActions().toggleSidebar;
  const setSidebarCollapsed = usePrefsActions().setSidebarCollapsed;
  const setSidebarWidth = usePrefsActions().setSidebarWidth;

  const prefRightPanelOpen = useRightPanelPrefs().open;
  const prefRightPanelWidth = useRightPanelPrefs().width;
  const rightPanelInstant = useRightPanelInstant();
  const setRightPanelWidth = usePrefsActions().setRightPanelWidth;
  const setRightPanelOpen = usePrefsActions().setRightPanelOpen;

  const { t, pick } = useI18n();
  const rpMax = useRpMax();
  const drawer = useDrawerOpen();
  const focusComposerRequestSeq = useFocusComposerRequestSeq();
  const setDrawer = useOverlaysActions().setDrawer;
  const requestFocusComposer = useOverlaysActions().requestFocusComposer;
  const inRouter = useInRouterContext();
  const navCanGoBack = useNavCanGoBack();
  const navCanGoForward = useNavCanGoForward();
  const routerTraverseRef = useRef<((plan: NavTraversalPlan) => void) | null>(
    null,
  );
  const mac = isMac();

  const handleNavBack = useCallback(() => {
    if (getOverlaysState().deck !== null) {
      getOverlaysActions().closeDeck();
      return;
    }
    const plan = getNavHistoryActions().stepBackPlan();
    if (plan.target) {
      routerTraverseRef.current?.(plan);
    }
  }, []);

  const handleNavForward = useCallback(() => {
    const plan = getNavHistoryActions().stepForwardPlan();
    if (plan.target) {
      routerTraverseRef.current?.(plan);
    }
  }, []);

  const [rightSheetOpen, setRightSheetOpen] = useState(false);
  const [lastActiveSide, setLastActiveSide] = useState<'left' | 'right'>(
    'left',
  );
  const [draggingLeft, setDraggingLeft] = useState(false);
  const [draggingRight, setDraggingRight] = useState(false);

  const [pageHeaderSlot, setPageHeaderSlot] = useState<HTMLDivElement | null>(
    null,
  );
  const [rightHeaderSlot, setRightHeaderSlot] = useState<HTMLDivElement | null>(
    null,
  );

  const botsPaneRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const el = botsPaneRef.current;
    if (!el) return;
    el.inert = !isBotsRoute;
  }, [isBotsRoute]);

  const lastHandledFocusComposerSeqRef = useRef(focusComposerRequestSeq);
  useEffect(() => {
    if (focusComposerRequestSeq === lastHandledFocusComposerSeqRef.current) {
      return;
    }
    lastHandledFocusComposerSeqRef.current = focusComposerRequestSeq;
    if (focusComposerRequestSeq <= 0 || !isBotsRoute) return;
    document.getElementById('composer')?.focus();
  }, [focusComposerRequestSeq, isBotsRoute]);

  // 768-1023px 互斥追踪：记录用户最近主动展开的一侧
  const prevSidebarCollapsedRef = useRef(prefSidebarCollapsed);
  const prevRightOpenRef = useRef(prefRightPanelOpen);
  useEffect(() => {
    if (prevSidebarCollapsedRef.current && !prefSidebarCollapsed) {
      setLastActiveSide('left');
    }
    prevSidebarCollapsedRef.current = prefSidebarCollapsed;
  }, [prefSidebarCollapsed]);
  useEffect(() => {
    if (!prevRightOpenRef.current && prefRightPanelOpen) {
      setLastActiveSide('right');
    }
    prevRightOpenRef.current = prefRightPanelOpen;
  }, [prefRightPanelOpen]);

  const hasRightPanel = Boolean(rightPanel);
  const layout = useMemo(
    () =>
      computeShellLayout({
        viewportWidth,
        prefSidebarWidth,
        prefSidebarCollapsed,
        prefRightPanelWidth,
        prefRightPanelOpen,
        hasRightPanel,
        rpMax,
        lastActiveSide,
      }),
    [
      viewportWidth,
      prefSidebarWidth,
      prefSidebarCollapsed,
      prefRightPanelWidth,
      prefRightPanelOpen,
      hasRightPanel,
      rpMax,
      lastActiveSide,
    ],
  );

  // 拖拽左右分隔条或窄屏打开抽屉期间对称避让 Electron 原生 WebContentsView，杜绝拖拽指针被原生层吞掉
  useNativeBrowserOcclusion(
    draggingLeft ||
      draggingRight ||
      (layout.narrow && (drawer || rightSheetOpen)),
  );

  // <768px 左右 Sheet 严格互斥
  const handleLeftDrawerChange = useCallback(
    (open: boolean) => {
      setDrawer(open);
      if (open) setRightSheetOpen(false);
    },
    [setDrawer],
  );

  const handleRightSheetChange = useCallback(
    (open: boolean) => {
      setRightSheetOpen(open);
      if (open) setDrawer(false);
    },
    [setDrawer],
  );

  const handleToggleSidebarClick = useCallback(() => {
    if (layout.narrow) {
      handleLeftDrawerChange(!drawer);
      return;
    }
    if (layout.effectiveSidebarCollapsed) {
      setLastActiveSide('left');
      setSidebarCollapsed(false);
    } else {
      toggleSidebar();
    }
  }, [
    drawer,
    handleLeftDrawerChange,
    layout.effectiveSidebarCollapsed,
    layout.narrow,
    setSidebarCollapsed,
    toggleSidebar,
  ]);

  const handleToggleRightSheet = useCallback(() => {
    if (layout.narrow) {
      handleRightSheetChange(!rightSheetOpen);
    } else {
      setLastActiveSide('right');
      setRightPanelOpen(!layout.effectiveRightPanelOpen);
    }
  }, [
    handleRightSheetChange,
    layout.effectiveRightPanelOpen,
    layout.narrow,
    rightSheetOpen,
    setRightPanelOpen,
  ]);

  const chrome = useMemo<ShellChrome>(
    () => ({
      onOpenDrawer: layout.narrow
        ? () => {
            handleLeftDrawerChange(true);
          }
        : undefined,
      onExpandSidebar:
        !layout.narrow && layout.effectiveSidebarCollapsed
          ? () => {
              setLastActiveSide('left');
              setSidebarCollapsed(false);
            }
          : undefined,
      onToggleRightSheet: hasRightPanel ? handleToggleRightSheet : undefined,
      rightSheetOpen: layout.narrow
        ? rightSheetOpen
        : layout.effectiveRightPanelOpen,
    }),
    [
      handleLeftDrawerChange,
      handleToggleRightSheet,
      hasRightPanel,
      layout.effectiveRightPanelOpen,
      layout.effectiveSidebarCollapsed,
      layout.narrow,
      rightSheetOpen,
      setSidebarCollapsed,
    ],
  );

  const slots = useMemo<TopChromeSlots>(
    () => ({
      pageHeaderSlot,
      rightHeaderSlot,
      isBotsRoute,
      narrow: layout.narrow,
    }),
    [isBotsRoute, layout.narrow, pageHeaderSlot, rightHeaderSlot],
  );

  const showExpandedLeftZone =
    isBotsRoute && !layout.effectiveSidebarCollapsed && !layout.narrow;
  const showRightZone =
    isBotsRoute && layout.effectiveRightPanelOpen && !layout.narrow;

  const leftZonePadding = showTrafficLightInset ? 'pl-[76px]' : 'pl-2.5';
  const sidebarInnerWidth =
    layout.effectiveSidebarWidth > 0
      ? layout.effectiveSidebarWidth
      : Math.min(
          layout.maxSidebarWidth,
          Math.max(SIDEBAR_WIDTH.min, prefSidebarWidth),
        );
  const rightPanelInnerWidth =
    layout.effectiveRightPanelWidth > 0
      ? layout.effectiveRightPanelWidth
      : Math.min(layout.maxRightPanelWidth, Math.max(320, prefRightPanelWidth));

  // 无障碍名使用「上一页/下一页」（Previous/Next view），避免与内嵌浏览器工具栏「后退/前进」在 Playwright 子串匹配中冲突
  const backAriaLabel = pick({ zh: '上一页', en: 'Previous view' });
  const forwardAriaLabel = pick({ zh: '下一页', en: 'Next view' });
  const backTooltipLabel = pick({ zh: '后退', en: 'Back' });
  const forwardTooltipLabel = pick({ zh: '前进', en: 'Forward' });
  const backShortcutLabel = mac ? '⌘[' : 'Alt+←';
  const forwardShortcutLabel = mac ? '⌘]' : 'Alt+→';

  const navHistoryButtons = (
    <div
      data-testid="top-chrome-nav-history"
      className="flex shrink-0 items-center gap-0.5"
    >
      <Tooltip>
        <TooltipTrigger asChild>
          <button
            type="button"
            data-testid="top-chrome-nav-back"
            disabled={!navCanGoBack}
            aria-label={backAriaLabel}
            aria-keyshortcuts={mac ? 'Meta+BracketLeft' : 'Alt+ArrowLeft'}
            onClick={handleNavBack}
            className="ello-press app-no-drag inline-flex size-7 shrink-0 items-center justify-center rounded-[6px] text-muted-foreground focus-visible:outline-2 focus-visible:outline-ring enabled:hover:bg-accent enabled:hover:text-foreground disabled:cursor-default disabled:opacity-35"
          >
            <ArrowLeft aria-hidden className="size-3.5" />
          </button>
        </TooltipTrigger>
        <TooltipContent side="bottom">
          {backTooltipLabel} {backShortcutLabel}
        </TooltipContent>
      </Tooltip>
      <Tooltip>
        <TooltipTrigger asChild>
          <button
            type="button"
            data-testid="top-chrome-nav-forward"
            disabled={!navCanGoForward}
            aria-label={forwardAriaLabel}
            aria-keyshortcuts={mac ? 'Meta+BracketRight' : 'Alt+ArrowRight'}
            onClick={handleNavForward}
            className="ello-press app-no-drag inline-flex size-7 shrink-0 items-center justify-center rounded-[6px] text-muted-foreground focus-visible:outline-2 focus-visible:outline-ring enabled:hover:bg-accent enabled:hover:text-foreground disabled:cursor-default disabled:opacity-35"
          >
            <ArrowRight aria-hidden className="size-3.5" />
          </button>
        </TooltipTrigger>
        <TooltipContent side="bottom">
          {forwardTooltipLabel} {forwardShortcutLabel}
        </TooltipContent>
      </Tooltip>
    </div>
  );

  return (
    <ShellChromeContext.Provider value={chrome}>
      <TopChromeSlotsContext.Provider value={slots}>
        {inRouter ? (
          <AppShellNavHistoryBridge traverseRef={routerTraverseRef} />
        ) : null}
        <a
          href="#composer"
          onClick={(event) => {
            event.preventDefault();
            requestFocusComposer();
          }}
          className="sr-only z-50 rounded-md bg-primary px-3 py-2 text-primary-foreground focus:not-sr-only focus:fixed focus:top-2 focus:left-2"
        >
          {pick({ zh: '跳到输入框', en: 'Skip to composer' })}
        </a>

        <div className="flex h-full min-h-0 w-full flex-col overflow-hidden bg-background">
          {/* C06 · 36px 固定全窗唯一顶栏 */}
          <header
            data-testid="top-chrome"
            data-traffic-light-inset={showTrafficLightInset ? 'true' : 'false'}
            className="flex h-9 shrink-0 items-center border-b border-border bg-background select-none"
          >
            {/* Left Zone */}
            {isBotsRoute ? (
              showExpandedLeftZone ? (
                <div
                  data-testid="top-chrome-left"
                  onDoubleClick={handleTitlebarDoubleClick}
                  style={{
                    width: `calc(${APP_RAIL_WIDTH}px + ${layout.effectiveSidebarWidth}px + 1px)`,
                  }}
                  className={cn(
                    'app-drag-region flex h-full shrink-0 items-center justify-between border-r border-border bg-sidebar pr-1.5',
                    leftZonePadding,
                    /* Owner 覆盖裁决 ①：侧栏展开/收起保留 500ms ease-in-out，拖拽调宽严格 0ms */
                    draggingLeft
                      ? 'transition-none'
                      : 'transition-[width] duration-500 ease-[var(--ease-drawer-smooth)]',
                  )}
                >
                  <span className="truncate text-[12px] font-semibold tracking-tight text-sidebar-foreground">
                    Ello
                  </span>
                  <div className="flex shrink-0 items-center gap-0.5">
                    {navHistoryButtons}
                    <Tooltip>
                      <TooltipTrigger asChild>
                        <button
                          type="button"
                          data-testid="top-chrome-sidebar-toggle"
                          aria-label={t('nav.collapseSidebar')}
                          aria-keyshortcuts={ariaShortcut('app.sidebar')}
                          onClick={handleToggleSidebarClick}
                          className="ello-press app-no-drag inline-flex size-7 shrink-0 items-center justify-center rounded-[6px] text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                        >
                          <PanelLeftClose aria-hidden className="size-4" />
                        </button>
                      </TooltipTrigger>
                      <TooltipContent side="bottom">
                        {t('nav.collapseSidebar')} {shortcutText('app.sidebar')}
                      </TooltipContent>
                    </Tooltip>
                  </div>
                </div>
              ) : (
                <div
                  data-testid="top-chrome-left"
                  onDoubleClick={handleTitlebarDoubleClick}
                  className={cn(
                    'app-drag-region flex h-full shrink-0 items-center gap-0.5 bg-background',
                    leftZonePadding,
                  )}
                >
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <button
                        type="button"
                        data-testid="top-chrome-sidebar-toggle"
                        aria-label={
                          layout.narrow
                            ? pick({
                                zh: '打开会话列表',
                                en: 'Open conversations',
                              })
                            : t('nav.expandSidebar')
                        }
                        aria-keyshortcuts={ariaShortcut('app.sidebar')}
                        onClick={handleToggleSidebarClick}
                        className="ello-press app-no-drag inline-flex size-7 shrink-0 items-center justify-center rounded-[6px] text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                      >
                        {layout.narrow ? (
                          <Menu aria-hidden className="size-4" />
                        ) : (
                          <PanelLeftOpen aria-hidden className="size-4" />
                        )}
                      </button>
                    </TooltipTrigger>
                    <TooltipContent side="bottom">
                      {layout.narrow
                        ? pick({
                            zh: '打开会话列表',
                            en: 'Open conversations',
                          })
                        : `${t('nav.expandSidebar')} ${shortcutText('app.sidebar')}`}
                    </TooltipContent>
                  </Tooltip>
                  {navHistoryButtons}
                  <span aria-hidden className="mx-1 h-3.5 w-px bg-border" />
                </div>
              )
            ) : (
              <div
                data-testid="top-chrome-left"
                onDoubleClick={handleTitlebarDoubleClick}
                className={cn(
                  'app-drag-region flex h-full shrink-0 items-center gap-0.5 bg-background',
                  leftZonePadding,
                )}
              >
                {navHistoryButtons}
                <span aria-hidden className="mx-1 h-3.5 w-px bg-border" />
              </div>
            )}

            {/* Main Zone */}
            <div
              data-testid="top-chrome-main"
              onDoubleClick={handleTitlebarDoubleClick}
              className={cn(
                'app-drag-region flex h-full min-w-0 flex-1 items-center bg-background',
                isBotsRoute && layout.effectiveRpMax && 'hidden',
              )}
            >
              {isBotsRoute ? (
                <>
                  {tabBar ?? (
                    <div
                      aria-hidden
                      className="app-drag-region h-full min-w-[24px] flex-1"
                    />
                  )}
                  {layout.narrow && hasRightPanel && (
                    <div className="flex shrink-0 items-center pr-1.5">
                      <Tooltip>
                        <TooltipTrigger asChild>
                          <button
                            type="button"
                            data-testid="top-chrome-right-sheet-toggle"
                            aria-label={t('panel.open')}
                            aria-pressed={rightSheetOpen}
                            onClick={handleToggleRightSheet}
                            className="ello-press app-no-drag inline-flex size-7 items-center justify-center rounded-[6px] text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                          >
                            <PanelRight aria-hidden className="size-4" />
                          </button>
                        </TooltipTrigger>
                        <TooltipContent side="bottom" align="end">
                          {pick({ zh: '右侧栏', en: 'Side panel' })}{' '}
                          {shortcutText('app.right-panel')}
                        </TooltipContent>
                      </Tooltip>
                    </div>
                  )}
                </>
              ) : (
                <div
                  ref={setPageHeaderSlot}
                  data-testid="top-chrome-page-header-slot"
                  className="app-drag-region flex h-full min-w-0 flex-1 items-center px-3"
                />
              )}
            </div>

            {/* Right Zone：与下方右侧栏同步常驻挂载（w-0 overflow-hidden + 500ms ease-in-out），避免展开/收起时顶栏与内容区错位 */}
            {isBotsRoute && !layout.narrow && hasRightPanel && (
              <div
                data-testid="top-chrome-right"
                data-open={showRightZone ? 'true' : 'false'}
                aria-hidden={!showRightZone || undefined}
                inert={!showRightZone}
                onDoubleClick={handleTitlebarDoubleClick}
                style={
                  layout.effectiveRpMax
                    ? undefined
                    : {
                        width: showRightZone
                          ? `calc(${layout.effectiveRightPanelWidth}px + 1px)`
                          : '0px',
                      }
                }
                className={cn(
                  'app-drag-region flex h-full items-center overflow-hidden bg-card',
                  layout.effectiveRpMax ? 'min-w-0 flex-1' : 'shrink-0',
                  showRightZone &&
                    !layout.effectiveRpMax &&
                    'border-l border-border',
                  !showRightZone && 'pointer-events-none',
                  /* Owner 覆盖裁决 ①：右侧栏展开/收起保留 500ms ease-in-out，拖拽调宽与窄屏开分屏自动让位严格 0ms */
                  draggingRight || rightPanelInstant
                    ? 'transition-none'
                    : !layout.effectiveRpMax &&
                        'transition-[width] duration-500 ease-[var(--ease-drawer-smooth)]',
                )}
              >
                <div
                  id="right-header-slot"
                  ref={setRightHeaderSlot}
                  style={
                    layout.effectiveRpMax
                      ? undefined
                      : { width: `${rightPanelInnerWidth}px` }
                  }
                  className={cn(
                    'app-drag-region flex h-full items-center',
                    layout.effectiveRpMax ? 'min-w-0 flex-1' : 'shrink-0',
                  )}
                />
              </div>
            )}
          </header>

          {/* Middle Body: 40px AppRail + Bots Keep-Alive Subtree / Non-Bots View */}
          <div className="flex min-h-0 flex-1 overflow-hidden">
            {appRail}

            {/* Bots 对话工作区（非 Bots 路由时整块走 w-0 inert 保活） */}
            <PaneActiveContext.Provider value={isBotsRoute}>
              <div
                ref={botsPaneRef}
                data-testid="bots-workspace-pane"
                data-pane-active={isBotsRoute ? 'true' : 'false'}
                className={cn(
                  'flex min-h-0 overflow-hidden',
                  isBotsRoute
                    ? 'min-w-0 flex-1'
                    : 'pointer-events-none w-0 min-w-0 flex-none opacity-0',
                )}
              >
                {layout.narrow ? (
                  <>
                    <Sheet open={drawer} onOpenChange={handleLeftDrawerChange}>
                      <SheetContent side="left" className="w-[280px] p-0">
                        <SheetTitle className="sr-only">
                          {pick({ zh: '会话', en: 'Conversations' })}
                        </SheetTitle>
                        <SheetDescription className="sr-only">
                          {pick({ zh: '会话列表', en: 'Conversation list' })}
                        </SheetDescription>
                        {sidebar({
                          onNavigate: () => {
                            handleLeftDrawerChange(false);
                          },
                        })}
                      </SheetContent>
                    </Sheet>
                    {hasRightPanel && (
                      <Sheet
                        open={rightSheetOpen}
                        onOpenChange={handleRightSheetChange}
                      >
                        <SheetContent
                          side="right"
                          className="w-[min(calc(100vw-40px),420px)] max-w-none p-0 sm:max-w-none"
                        >
                          <SheetTitle className="sr-only">
                            {pick({ zh: '右侧栏', en: 'Side panel' })}
                          </SheetTitle>
                          <SheetDescription className="sr-only">
                            {pick({
                              zh: '工作台辅助面板',
                              en: 'Workspace side panel',
                            })}
                          </SheetDescription>
                          {rightPanel}
                        </SheetContent>
                      </Sheet>
                    )}
                  </>
                ) : (
                  <>
                    {/* Owner 覆盖裁决 ①：左侧栏常驻挂载，通过 w-0 overflow-hidden + inert + 内层定宽防重排壳实现 500ms ease-in-out 平滑展开/收起；拖拽调宽严格 0ms */}
                    <aside
                      data-landmark="sidebar"
                      data-collapsed={
                        layout.effectiveSidebarCollapsed ? 'true' : 'false'
                      }
                      aria-label={pick({ zh: '侧栏', en: 'Sidebar' })}
                      aria-hidden={
                        layout.effectiveSidebarCollapsed || undefined
                      }
                      inert={layout.effectiveSidebarCollapsed}
                      style={{
                        width: layout.effectiveSidebarCollapsed
                          ? '0px'
                          : `${layout.effectiveSidebarWidth}px`,
                      }}
                      className={cn(
                        'relative min-h-0 shrink-0 overflow-hidden bg-sidebar',
                        draggingLeft
                          ? 'transition-none'
                          : 'transition-[width] duration-500 ease-[var(--ease-drawer-smooth)]',
                        layout.effectiveSidebarCollapsed &&
                          'pointer-events-none',
                      )}
                    >
                      <div
                        data-slot="sidebar-fixed-inner"
                        className="h-full shrink-0"
                        style={{
                          width: `${sidebarInnerWidth}px`,
                        }}
                      >
                        {sidebar({ onCollapse: handleToggleSidebarClick })}
                      </div>
                    </aside>
                    {!layout.effectiveSidebarCollapsed && (
                      <ResizeHandle
                        side="left"
                        effectiveWidth={layout.effectiveSidebarWidth}
                        minWidth={SIDEBAR_WIDTH.min}
                        maxWidth={layout.maxSidebarWidth}
                        onResetDefault={() => {
                          setSidebarWidth(SIDEBAR_WIDTH.default);
                        }}
                        onDraggingChange={setDraggingLeft}
                      />
                    )}
                  </>
                )}

                {isBotsRoute ? (
                  <main
                    data-landmark="main"
                    className={cn(
                      'flex min-h-0 min-w-0 flex-1 flex-col bg-background',
                      layout.effectiveRpMax && 'hidden',
                    )}
                  >
                    {children}
                  </main>
                ) : (
                  <div
                    data-landmark="main-inactive"
                    aria-hidden="true"
                    className={cn(
                      'flex min-h-0 min-w-0 flex-1 flex-col bg-background',
                      layout.effectiveRpMax && 'hidden',
                    )}
                  >
                    {children}
                  </div>
                )}

                {!layout.narrow && hasRightPanel && (
                  <>
                    {layout.effectiveRightPanelOpen &&
                      !layout.effectiveRpMax && (
                        <ResizeHandle
                          side="right"
                          effectiveWidth={layout.effectiveRightPanelWidth}
                          minWidth={320}
                          maxWidth={layout.maxRightPanelWidth}
                          onResetDefault={() => {
                            setRightPanelWidth(layout.halfSplitRightWidth);
                          }}
                          onDraggingChange={setDraggingRight}
                        />
                      )}
                    {/* Owner 覆盖裁决 ①：右侧栏常驻挂载，通过 w-0 overflow-hidden + inert + 内层定宽防重排壳实现 500ms ease-in-out 平滑展开/收起；拖拽调宽与窄屏分屏自动让位严格 0ms */}
                    <aside
                      data-landmark="right-panel"
                      data-collapsed={
                        layout.effectiveRightPanelOpen ? 'false' : 'true'
                      }
                      aria-label={pick({ zh: '右侧栏', en: 'Side panel' })}
                      aria-hidden={!layout.effectiveRightPanelOpen || undefined}
                      inert={!layout.effectiveRightPanelOpen}
                      style={
                        layout.effectiveRpMax
                          ? undefined
                          : {
                              width: layout.effectiveRightPanelOpen
                                ? `${layout.effectiveRightPanelWidth}px`
                                : '0px',
                            }
                      }
                      className={cn(
                        'relative min-h-0 overflow-hidden bg-card',
                        layout.effectiveRpMax ? 'min-w-0 flex-1' : 'shrink-0',
                        draggingRight || rightPanelInstant
                          ? 'transition-none'
                          : !layout.effectiveRpMax &&
                              'transition-[width] duration-500 ease-[var(--ease-drawer-smooth)]',
                        !layout.effectiveRightPanelOpen &&
                          'pointer-events-none',
                      )}
                    >
                      <div
                        data-slot="right-panel-fixed-inner"
                        className="h-full"
                        style={
                          layout.effectiveRpMax
                            ? undefined
                            : {
                                width: `${rightPanelInnerWidth}px`,
                              }
                        }
                      >
                        {rightPanel}
                      </div>
                    </aside>
                  </>
                )}
              </div>
            </PaneActiveContext.Provider>

            {/* 非 Bots 路由可见主区 */}
            {!isBotsRoute && (
              <main
                data-landmark="main"
                className="flex min-h-0 min-w-0 flex-1 flex-col bg-background"
              >
                {nonBotsContent}
              </main>
            )}
          </div>

          {/* C07 · 24px 全宽底部 StatusBar */}
          {statusBar}
        </div>
      </TopChromeSlotsContext.Provider>
    </ShellChromeContext.Provider>
  );
}
