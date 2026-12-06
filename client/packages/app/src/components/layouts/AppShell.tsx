import { Menu, PanelLeftClose, PanelLeftOpen, PanelRight } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';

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
import { ariaShortcut, shortcutText } from '@/lib/keymap';
import { SIDEBAR_WIDTH, usePrefsStore } from '@/store/prefs';
import { useUiStore } from '@/store/ui';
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

  const prefSidebarCollapsed = usePrefsStore(
    (state) => state.sidebar.collapsed,
  );
  const prefSidebarWidth = usePrefsStore((state) => state.sidebar.width);
  const toggleSidebar = usePrefsStore((state) => state.toggleSidebar);
  const setSidebarCollapsed = usePrefsStore(
    (state) => state.setSidebarCollapsed,
  );
  const setSidebarWidth = usePrefsStore((state) => state.setSidebarWidth);

  const prefRightPanelOpen = usePrefsStore((state) => state.rightPanel.open);
  const prefRightPanelWidth = usePrefsStore((state) => state.rightPanel.width);
  const setRightPanelWidth = usePrefsStore((state) => state.setRightPanelWidth);
  const setRightPanelOpen = usePrefsStore((state) => state.setRightPanelOpen);

  const rpMax = useUiStore((state) => state.rpMax);
  const drawer = useUiStore((state) => state.drawer);
  const setDrawer = useUiStore((state) => state.setDrawer);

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

  useEffect(() => {
    const onFocusComposer = () => {
      if (!isBotsRoute) return;
      document.getElementById('composer')?.focus();
    };
    window.addEventListener('ello:focus-composer', onFocusComposer);
    return () => {
      window.removeEventListener('ello:focus-composer', onFocusComposer);
    };
  }, [isBotsRoute]);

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

  return (
    <ShellChromeContext.Provider value={chrome}>
      <TopChromeSlotsContext.Provider value={slots}>
        <a
          href="#composer"
          onClick={(event) => {
            event.preventDefault();
            window.dispatchEvent(new CustomEvent('ello:focus-composer'));
          }}
          className="sr-only z-50 rounded-md bg-primary px-3 py-2 text-primary-foreground focus:not-sr-only focus:fixed focus:top-2 focus:left-2"
        >
          跳到输入框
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
                  style={{
                    width: `calc(${APP_RAIL_WIDTH}px + ${layout.effectiveSidebarWidth}px + 1px)`,
                  }}
                  className={cn(
                    'app-drag-region flex h-full shrink-0 items-center justify-between border-r border-border bg-sidebar pr-1.5',
                    leftZonePadding,
                    !draggingLeft && 'transition-[width] duration-200 ease-out',
                  )}
                >
                  <span className="truncate text-[12px] font-semibold tracking-tight text-sidebar-foreground">
                    Ello
                  </span>
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <button
                        type="button"
                        data-testid="top-chrome-sidebar-toggle"
                        aria-label="收起侧栏"
                        aria-keyshortcuts={ariaShortcut('app.sidebar')}
                        onClick={handleToggleSidebarClick}
                        className="app-no-drag inline-flex size-7 shrink-0 items-center justify-center rounded-[6px] text-muted-foreground transition-[background-color,color,transform] duration-150 hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.97]"
                      >
                        <PanelLeftClose aria-hidden className="size-4" />
                      </button>
                    </TooltipTrigger>
                    <TooltipContent side="bottom">
                      收起侧栏 {shortcutText('app.sidebar')}
                    </TooltipContent>
                  </Tooltip>
                </div>
              ) : (
                <div
                  data-testid="top-chrome-left"
                  className={cn(
                    'app-drag-region flex h-full shrink-0 items-center bg-background',
                    leftZonePadding,
                  )}
                >
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <button
                        type="button"
                        data-testid="top-chrome-sidebar-toggle"
                        aria-label={layout.narrow ? '打开会话列表' : '展开侧栏'}
                        aria-keyshortcuts={ariaShortcut('app.sidebar')}
                        onClick={handleToggleSidebarClick}
                        className="app-no-drag inline-flex size-7 shrink-0 items-center justify-center rounded-[6px] text-muted-foreground transition-[background-color,color,transform] duration-150 hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.97]"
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
                        ? '打开会话列表'
                        : `展开侧栏 ${shortcutText('app.sidebar')}`}
                    </TooltipContent>
                  </Tooltip>
                  <span aria-hidden className="mx-1 h-3.5 w-px bg-border" />
                </div>
              )
            ) : showTrafficLightInset ? (
              <div
                data-testid="top-chrome-left"
                className="app-drag-region h-full w-[76px] shrink-0 bg-background"
              />
            ) : null}

            {/* Main Zone */}
            <div
              data-testid="top-chrome-main"
              className={cn(
                'flex h-full min-w-0 flex-1 items-center bg-background',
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
                            aria-label="打开右侧栏"
                            aria-pressed={rightSheetOpen}
                            onClick={handleToggleRightSheet}
                            className="app-no-drag inline-flex size-7 items-center justify-center rounded-[6px] text-muted-foreground transition-[background-color,color,transform] duration-150 hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.97]"
                          >
                            <PanelRight aria-hidden className="size-4" />
                          </button>
                        </TooltipTrigger>
                        <TooltipContent side="bottom" align="end">
                          右侧栏 {shortcutText('app.right-panel')}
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

            {/* Right Zone */}
            {showRightZone && (
              <div
                data-testid="top-chrome-right"
                style={
                  layout.effectiveRpMax
                    ? undefined
                    : {
                        width: `calc(${layout.effectiveRightPanelWidth}px + 1px)`,
                      }
                }
                className={cn(
                  'flex h-full items-center bg-card',
                  layout.effectiveRpMax
                    ? 'min-w-0 flex-1'
                    : 'shrink-0 border-l border-border',
                  !draggingRight &&
                    !layout.effectiveRpMax &&
                    'transition-[width] duration-200 ease-out',
                )}
              >
                <div
                  id="right-header-slot"
                  ref={setRightHeaderSlot}
                  className="flex h-full min-w-0 flex-1 items-center"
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
                        <SheetTitle className="sr-only">会话</SheetTitle>
                        <SheetDescription className="sr-only">
                          会话列表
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
                          <SheetTitle className="sr-only">右侧栏</SheetTitle>
                          <SheetDescription className="sr-only">
                            工作台辅助面板
                          </SheetDescription>
                          {rightPanel}
                        </SheetContent>
                      </Sheet>
                    )}
                  </>
                ) : (
                  <>
                    {!layout.effectiveSidebarCollapsed && (
                      <>
                        <aside
                          data-landmark="sidebar"
                          aria-label="侧栏"
                          style={{ width: `${layout.effectiveSidebarWidth}px` }}
                          className={cn(
                            'relative min-h-0 shrink-0 overflow-hidden bg-sidebar',
                            !draggingLeft &&
                              'transition-[width] duration-200 ease-out',
                          )}
                        >
                          {sidebar({ onCollapse: handleToggleSidebarClick })}
                        </aside>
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
                      </>
                    )}
                  </>
                )}

                <main
                  data-landmark="main"
                  className={cn(
                    'flex min-h-0 min-w-0 flex-1 flex-col bg-background',
                    layout.effectiveRpMax && 'hidden',
                  )}
                >
                  {children}
                </main>

                {!layout.narrow && layout.effectiveRightPanelOpen && (
                  <>
                    {!layout.effectiveRpMax && (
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
                    <aside
                      data-landmark="right-panel"
                      aria-label="右侧栏"
                      style={
                        layout.effectiveRpMax
                          ? undefined
                          : { width: `${layout.effectiveRightPanelWidth}px` }
                      }
                      className={cn(
                        'relative min-h-0 overflow-hidden bg-card',
                        layout.effectiveRpMax ? 'min-w-0 flex-1' : 'shrink-0',
                        !draggingRight &&
                          !layout.effectiveRpMax &&
                          'transition-[width] duration-200 ease-out',
                      )}
                    >
                      {rightPanel}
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
