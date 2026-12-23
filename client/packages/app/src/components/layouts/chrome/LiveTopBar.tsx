import { Copy, Layers, MoreHorizontal, Plus } from 'lucide-react';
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

import { useChromeI18n } from './chrome-i18n';
import { projectTopBarRoute } from './chrome-live-mappers';
import {
  useChromeBotDetail,
  useChromeBots,
  useChromeLiveApi,
  useChromeSessionDetail,
  useChromeSessions,
  type ChromeLiveApi,
} from './chrome-live-queries';
import { setChromeHoverPeek, useChromeHoverPeek } from './chrome-shell-state';
import {
  deriveSidebarVisualState,
  type SidebarMode,
  type SidebarVisualState,
  type TopBarBot,
  type ZoomLevel,
} from './chrome-types';
import { TopBar } from './TopBar';

import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { paths, type Route } from '@/config/paths';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import type { Bot, BotDetail, Session } from '@/lib/api';
import { copyText } from '@/lib/clipboard';
import { navigateTo, useRoute } from '@/lib/navigation';
import { isMac as detectIsMac } from '@/lib/platform';
import {
  formatNavLocation,
  getNavHistoryActions,
  getNavHistoryState,
  isLiveNavPath,
  matchNavHistoryShortcut,
  matchNavMouseButton,
  useNavCanGoBack,
  useNavCanGoForward,
  type NavTraversalPlan,
} from '@/store/nav-history';
import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { usePrefsActions, useSidebarPrefs } from '@/store/prefs';
import { cn } from '@/utils/cn';

export interface LiveTopBarProps {
  /** 可选控制面 API 客户端（默认读取 `ChromeLiveApiContext`）。 */
  api?: ChromeLiveApi | null;
  /** 可选由外层注入的实时 Bots 列表（传入时跳过重复查询）。 */
  bots?: readonly Bot[];
  /** Bots 列表是否已全量分页加载完毕（影响历史栈存活 Bot 裁剪门控）。 */
  allBotsLoaded?: boolean;
  /** 可选由外层注入的实时会话列表（传入时跳过重复查询）。 */
  sessions?: readonly Session[];
  /** 会话列表是否已全量分页加载完毕（仅全量就绪后发布 `validSessionIds`，杜绝分页未完误删存活历史）。 */
  allSessionsLoaded?: boolean;
  /** 可选由外层注入的当前路由会话详情。 */
  routeSession?: Session | null;
  /** 可选由外层注入的当前路由 Bot 详情。 */
  routeBot?: BotDetail | null;
  /** 可选覆盖当前变焦层级（例如在 `/b/:botId` 中显式展示 Bot 会话总览或主对话）。 */
  zoomLevel?: ZoomLevel;
  /** 与左侧栏同步的三态；未传时自动读取 `prefs.sidebar.collapsed` 与共享 `hoverPeek` 状态。 */
  sidebarVisualState?: SidebarVisualState;
  sidebarMode?: SidebarMode;
  onToggleSidebar?: () => void;
  onSelectAllBots?: () => void;
  onSelectBotSessions?: (bot: TopBarBot) => void;
  /** 覆盖内置会话「⋯」菜单触发逻辑（若传入则由调用方管理菜单与遮罩）。 */
  onOpenSessionMenu?: () => void;
  sessionMenuOpen?: boolean;
  /** 可选扩展会话菜单项（追加至内置会话「⋯」弹层顶部，支持传入关闭弹层回调的渲染函数）。 */
  sessionMenuItems?: ReactNode | ((ctx: { close: () => void }) => ReactNode);
  /** 可选右侧当前页操作区插槽（如分屏打开代码/终端/浏览器与动作按钮）。 */
  actionsSlot?: ReactNode;
  backgroundProcessCount?: number;
  onOpenBackgroundProcesses?: () => void;
  onNewSession?: () => void;
  /**
   * 左侧是否紧贴桌面侧栏（`AppSidebar`）：
   * - `false`（默认，独立顶栏或窄窗无侧栏时）：Electron macOS 非全屏无框窗自动启用左侧 `76px` 红绿灯安全区，浏览器/Windows 不留空；
   * - `true`（与 `LiveAppSidebar` 并列排版时）：红绿灯安全区已由左侧 `72px` 侧栏承接，顶栏不再重复留白。
   */
  hasLeadingSidebar?: boolean;
  /** 外部弹出层需要由顶栏代管原生浏览器避让时设为 `true`。 */
  occludeNativeBrowser?: boolean;
  /** 是否注册全局 `⌘[`/`⌘]`（非 macOS `Alt+←`/`Alt+→`）与鼠标侧键历史导航监听（默认 `true`）。 */
  enableHistoryShortcuts?: boolean;
  simulateMacTrafficLights?: boolean;
  isMac?: boolean;
  ariaLabel?: string;
  testIdPrefix?: string;
  className?: string;
}

function readBrowserHistoryIndex(): number | null {
  if (typeof window === 'undefined') return null;
  const idx = (window.history.state as { idx?: unknown } | null)?.idx;
  return typeof idx === 'number' && Number.isFinite(idx) ? idx : null;
}

/**
 * 路由历史栈同步桥接器：
 * 将 React Router 的 `PUSH`/`REPLACE`/`POP` 落地同步至 `nav-history` Store，
 * 支持 `←`/`→` 按钮、键盘快捷键与鼠标侧键精确回退/前进，并在实体被删除后自动跳过失效条目。
 */
function LiveTopBarNavHistoryBridge({
  traverseRef,
  enableShortcuts,
  mac,
}: {
  traverseRef: RefObject<((plan: NavTraversalPlan) => void) | null>;
  enableShortcuts: boolean;
  mac: boolean;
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

  const currentPath = formatNavLocation(location);
  useEffect(() => {
    const prevIndex = getNavHistoryState().index;
    getNavHistoryActions().record(
      currentPath,
      navigationType,
      readBrowserHistoryIndex(),
    );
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
    if (!enableShortcuts) return;

    const handleKeyDown = (event: KeyboardEvent) => {
      const overlays = getOverlaysState();
      if (overlays.dialog !== null) return;
      const direction = matchNavHistoryShortcut(event, { mac });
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

    const handleMouseSideButton = (event: MouseEvent) => {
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

    window.addEventListener('keydown', handleKeyDown);
    window.addEventListener('mouseup', handleMouseSideButton);
    return () => {
      window.removeEventListener('keydown', handleKeyDown);
      window.removeEventListener('mouseup', handleMouseSideButton);
    };
  }, [enableShortcuts, executeTraversal, mac]);

  return null;
}

function LiveTopBarInner({
  route,
  navigateHref,
  inRouter,
  api: apiOverride,
  bots: botsOverride,
  allBotsLoaded: allBotsLoadedOverride,
  sessions: sessionsOverride,
  allSessionsLoaded: allSessionsLoadedOverride,
  routeSession: routeSessionOverride,
  routeBot: routeBotOverride,
  zoomLevel: zoomLevelOverride,
  sidebarVisualState: controlledVisualState,
  sidebarMode: controlledSidebarMode,
  onToggleSidebar,
  onSelectAllBots,
  onSelectBotSessions,
  onOpenSessionMenu,
  sessionMenuOpen: controlledSessionMenuOpen,
  sessionMenuItems,
  actionsSlot,
  backgroundProcessCount = 0,
  onOpenBackgroundProcesses,
  onNewSession,
  hasLeadingSidebar = false,
  occludeNativeBrowser = false,
  enableHistoryShortcuts = true,
  simulateMacTrafficLights,
  isMac,
  ariaLabel,
  testIdPrefix = 'chrome',
  className,
}: LiveTopBarProps & {
  route: Route | null;
  navigateHref: (href: string) => void;
  inRouter: boolean;
}) {
  const { locale, pick } = useChromeI18n();
  const api = useChromeLiveApi(apiOverride);
  const mac = isMac ?? detectIsMac();

  const sidebarPrefs = useSidebarPrefs();
  const prefsActions = usePrefsActions();
  const sharedHoverPeek = useChromeHoverPeek();
  const canGoBack = useNavCanGoBack();
  const canGoForward = useNavCanGoForward();

  const traverseRef = useRef<((plan: NavTraversalPlan) => void) | null>(null);
  const [internalSessionMenuOpen, setInternalSessionMenuOpen] = useState(false);

  const hasExternalSessionMenu = onOpenSessionMenu !== undefined;
  const sessionMenuOpen = hasExternalSessionMenu
    ? Boolean(controlledSessionMenuOpen)
    : internalSessionMenuOpen;

  // 内置会话菜单弹层或外部请求的原生浏览器避让严格成对推入/归零。
  useNativeBrowserOcclusion(
    (!hasExternalSessionMenu && internalSessionMenuOpen) ||
      occludeNativeBrowser,
  );

  // 路由切换时自动关闭内置会话菜单弹层，避免跨页残留。
  const routeKey = route
    ? `${route.kind}:${route.botId ?? ''}:${route.sessionId ?? ''}`
    : '';
  const [prevRouteKey, setPrevRouteKey] = useState(routeKey);
  if (prevRouteKey !== routeKey) {
    setPrevRouteKey(routeKey);
    if (internalSessionMenuOpen) {
      setInternalSessionMenuOpen(false);
    }
  }

  const botsData = useChromeBots(api, botsOverride);
  const sessionsData = useChromeSessions(api, sessionsOverride);

  const needsSessionLookup =
    route?.kind === 'session' &&
    Boolean(route.sessionId) &&
    routeSessionOverride === undefined &&
    !sessionsData.sessions.some((s) => s.id === route.sessionId);
  const fetchedRouteSession = useChromeSessionDetail(
    api,
    route?.kind === 'session' ? route.sessionId : null,
    needsSessionLookup,
  );

  const needsBotLookup =
    route?.kind === 'bot' &&
    Boolean(route.botId) &&
    routeBotOverride === undefined &&
    !botsData.bots.some((b) => b.id === route.botId);
  const fetchedRouteBot = useChromeBotDetail(
    api,
    route?.kind === 'bot' ? route.botId : null,
    needsBotLookup,
  );

  const allBotsLoaded = allBotsLoadedOverride ?? botsData.allBotsLoaded;
  const allSessionsLoaded =
    allSessionsLoadedOverride ?? sessionsData.allSessionsLoaded;

  // 严格按全量加载门控同步存活实体目录至历史栈：
  // - 仅当 `allBotsLoaded` 为真时发布 `validBotIds`（允许空 Set 以正确跳过已删除 Bot）；
  // - 仅当 `allSessionsLoaded` 为真时发布 `validSessionIds`，未就绪或仍有未拉取分页时保持 `null`，
  //   杜绝 `bots` 先于 `sessions` 返回时凭 `home_session_id` 误将存活子会话判定为已删除。
  useEffect(() => {
    if (!allBotsLoaded && !allSessionsLoaded) return;

    let validBotIds: ReadonlySet<string> | null = null;
    if (allBotsLoaded) {
      const botSet = new Set<string>();
      for (const bot of botsData.bots) {
        if (!bot.archived_at) botSet.add(bot.id);
      }
      validBotIds = botSet;
    }

    let validSessionIds: ReadonlySet<string> | null = null;
    if (allSessionsLoaded) {
      const sessionSet = new Set<string>();
      for (const bot of botsData.bots) {
        if (bot.home_session_id) sessionSet.add(bot.home_session_id);
      }
      for (const session of sessionsData.sessions) {
        sessionSet.add(session.id);
      }
      if (routeSessionOverride) sessionSet.add(routeSessionOverride.id);
      if (fetchedRouteSession) sessionSet.add(fetchedRouteSession.id);
      validSessionIds = sessionSet;
    }

    getNavHistoryActions().setLiveCatalog({
      validBotIds,
      validSessionIds,
    });
  }, [
    allBotsLoaded,
    allSessionsLoaded,
    botsData.bots,
    fetchedRouteSession,
    routeSessionOverride,
    sessionsData.sessions,
  ]);

  const projected = useMemo(
    () =>
      projectTopBarRoute({
        route,
        bots: botsData.bots,
        sessions: sessionsData.sessions,
        routeSession: routeSessionOverride ?? fetchedRouteSession,
        routeBot: routeBotOverride ?? fetchedRouteBot,
        zoomLevelOverride,
        locale,
      }),
    [
      botsData.bots,
      fetchedRouteBot,
      fetchedRouteSession,
      locale,
      route,
      routeBotOverride,
      routeSessionOverride,
      sessionsData.sessions,
      zoomLevelOverride,
    ],
  );

  const sidebarVisualState: SidebarVisualState =
    controlledVisualState ??
    deriveSidebarVisualState(!sidebarPrefs.collapsed, sharedHoverPeek);
  const sidebarMode: SidebarMode =
    controlledSidebarMode ??
    (route?.kind === 'settings' ? 'settings' : 'workspace');

  const handleToggleSidebar = useCallback(() => {
    if (onToggleSidebar) {
      onToggleSidebar();
      return;
    }
    setChromeHoverPeek(false);
    prefsActions.setSidebarCollapsed(false);
  }, [onToggleSidebar, prefsActions]);

  const handleGoBack = useCallback(() => {
    if (getOverlaysState().deck !== null) {
      getOverlaysActions().closeDeck();
      return;
    }
    const plan = getNavHistoryActions().stepBackPlan();
    if (plan.target) {
      if (traverseRef.current) {
        traverseRef.current(plan);
      } else {
        navigateHref(plan.target);
      }
    }
  }, [navigateHref]);

  const handleGoForward = useCallback(() => {
    const plan = getNavHistoryActions().stepForwardPlan();
    if (plan.target) {
      if (traverseRef.current) {
        traverseRef.current(plan);
      } else {
        navigateHref(plan.target);
      }
    }
  }, [navigateHref]);

  const handleSelectAllBots = useCallback(() => {
    if (onSelectAllBots) {
      onSelectAllBots();
      return;
    }
    navigateHref(paths.root.getHref());
  }, [navigateHref, onSelectAllBots]);

  const handleSelectBotSessions = useCallback(() => {
    if (!projected.activeBot) return;
    if (onSelectBotSessions) {
      onSelectBotSessions(projected.activeBot);
      return;
    }
    navigateHref(paths.bot.getHref(projected.activeBot.id));
  }, [navigateHref, onSelectBotSessions, projected.activeBot]);

  const handleNewSession = useCallback(() => {
    if (onNewSession) {
      onNewSession();
      return;
    }
    navigateHref(paths.newChat.getHref());
  }, [navigateHref, onNewSession]);

  const sessionMenuLabel = pick({ zh: '会话操作', en: 'Session actions' });

  const copySessionHref = useMemo(() => {
    const sid = projected.activeSession?.id;
    if (!sid) return null;
    if (sid.startsWith('home:')) {
      return projected.activeBot
        ? paths.bot.getHref(projected.activeBot.id)
        : null;
    }
    return paths.session.getHref(sid);
  }, [projected.activeBot, projected.activeSession?.id]);

  const builtInSessionMenuSlot = !hasExternalSessionMenu ? (
    <Popover
      open={internalSessionMenuOpen}
      onOpenChange={setInternalSessionMenuOpen}
    >
      <Tooltip>
        <TooltipTrigger asChild>
          <PopoverTrigger asChild>
            <button
              type="button"
              data-testid={`${testIdPrefix}-session-menu-trigger`}
              aria-label={sessionMenuLabel}
              aria-haspopup="menu"
              aria-expanded={internalSessionMenuOpen}
              className={cn(
                'ello-press inline-flex size-[28px] shrink-0 items-center justify-center rounded-[var(--radius-sm)] transition-colors duration-[120ms]',
                internalSessionMenuOpen
                  ? 'bg-foreground/[0.085] text-foreground'
                  : 'text-muted-foreground hover:bg-foreground/[0.05] hover:text-foreground',
              )}
            >
              <MoreHorizontal aria-hidden="true" className="size-[15px]" />
            </button>
          </PopoverTrigger>
        </TooltipTrigger>
        <TooltipContent side="bottom">{sessionMenuLabel}</TooltipContent>
      </Tooltip>
      <PopoverContent
        side="bottom"
        align="start"
        sideOffset={6}
        data-testid={`${testIdPrefix}-session-menu-popover`}
        className="w-[212px] rounded-[var(--radius-lg)] border border-border bg-popover p-1 shadow-md"
      >
        <div
          role="menu"
          aria-label={sessionMenuLabel}
          className="flex flex-col gap-0.5"
        >
          {typeof sessionMenuItems === 'function'
            ? sessionMenuItems({
                close: () => {
                  setInternalSessionMenuOpen(false);
                },
              })
            : sessionMenuItems}
          {projected.activeBot ? (
            <button
              type="button"
              role="menuitem"
              data-testid={`${testIdPrefix}-session-menu-bot-overview`}
              onClick={() => {
                setInternalSessionMenuOpen(false);
                handleSelectBotSessions();
              }}
              className="flex h-8 w-full items-center gap-2 rounded-[var(--radius-sm)] px-2 text-left text-xs text-foreground transition-colors hover:bg-accent"
            >
              <Layers
                aria-hidden="true"
                className="size-3.5 shrink-0 text-muted-foreground"
              />
              <span className="truncate">
                {pick({ zh: '查看全部会话', en: 'View all chats' })}
              </span>
            </button>
          ) : null}
          <button
            type="button"
            role="menuitem"
            data-testid={`${testIdPrefix}-session-menu-new-session`}
            onClick={() => {
              setInternalSessionMenuOpen(false);
              handleNewSession();
            }}
            className="flex h-8 w-full items-center gap-2 rounded-[var(--radius-sm)] px-2 text-left text-xs text-foreground transition-colors hover:bg-accent"
          >
            <Plus
              aria-hidden="true"
              className="size-3.5 shrink-0 text-muted-foreground"
            />
            <span className="truncate">
              {pick({ zh: '新建会话', en: 'New session' })}
            </span>
          </button>
          {copySessionHref ? (
            <button
              type="button"
              role="menuitem"
              data-testid={`${testIdPrefix}-session-menu-copy-link`}
              onClick={() => {
                setInternalSessionMenuOpen(false);
                void copyText(copySessionHref, locale);
              }}
              className="flex h-8 w-full items-center gap-2 rounded-[var(--radius-sm)] px-2 text-left text-xs text-foreground transition-colors hover:bg-accent"
            >
              <Copy
                aria-hidden="true"
                className="size-3.5 shrink-0 text-muted-foreground"
              />
              <span className="truncate">
                {pick({ zh: '复制会话路径', en: 'Copy session path' })}
              </span>
            </button>
          ) : null}
        </div>
      </PopoverContent>
    </Popover>
  ) : undefined;

  return (
    <>
      {inRouter ? (
        <LiveTopBarNavHistoryBridge
          traverseRef={traverseRef}
          enableShortcuts={enableHistoryShortcuts}
          mac={mac}
        />
      ) : null}
      <TopBar
        sidebarVisualState={sidebarVisualState}
        sidebarMode={sidebarMode}
        onToggleSidebar={handleToggleSidebar}
        canGoBack={canGoBack}
        canGoForward={canGoForward}
        onGoBack={handleGoBack}
        onGoForward={handleGoForward}
        zoomLevel={projected.zoomLevel}
        activeBot={projected.activeBot}
        activeSession={projected.activeSession}
        onSelectAllBots={handleSelectAllBots}
        onSelectBotSessions={handleSelectBotSessions}
        onOpenSessionMenu={onOpenSessionMenu}
        sessionMenuOpen={sessionMenuOpen}
        sessionMenuSlot={builtInSessionMenuSlot}
        actionsSlot={actionsSlot}
        backgroundProcessCount={backgroundProcessCount}
        onOpenBackgroundProcesses={onOpenBackgroundProcesses}
        onNewSession={handleNewSession}
        leadingTrafficLightInset={!hasLeadingSidebar}
        simulateMacTrafficLights={simulateMacTrafficLights}
        isMac={mac}
        ariaLabel={ariaLabel}
        testIdPrefix={testIdPrefix}
        className={className}
      />
    </>
  );
}

function LiveTopBarWithRouter(props: LiveTopBarProps) {
  const route = useRoute();
  const routerNavigate = useNavigate();
  const navigateHref = useCallback(
    (href: string) => {
      void routerNavigate(href);
    },
    [routerNavigate],
  );
  return (
    <LiveTopBarInner
      {...props}
      route={route}
      navigateHref={navigateHref}
      inRouter
    />
  );
}

/**
 * 真实路由与历史栈接入的桌面主顶栏容器：
 * - 自动从当前路由与控制面数据派生 3 级面包屑（`所有 Bot › [Avatar] <Bot>的会话 N › <Session>`）；
 * - 接入真实 `nav-history` 前进/后退历史栈与键盘/鼠标侧键导航；
 * - Electron macOS 非全屏无框窗下自动按需启用左侧红绿灯安全留白，浏览器/Windows/全屏不留空；
 * - 暴露 `actionsSlot` 承接当前页右侧扩展操作按钮，并对内置会话菜单对称执行 `useNativeBrowserOcclusion`。
 */
export function LiveTopBar(props: LiveTopBarProps) {
  const inRouter = useInRouterContext();
  if (inRouter) {
    return <LiveTopBarWithRouter {...props} />;
  }
  return (
    <LiveTopBarInner
      {...props}
      route={null}
      navigateHref={(href) => {
        navigateTo(href);
      }}
      inRouter={false}
    />
  );
}
