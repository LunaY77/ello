import {
  Bell,
  BellOff,
  Calendar,
  ChevronRight,
  ChevronsUpDown,
  CornerDownRight,
  Folder,
  FolderOpen,
  FolderPlus,
  ListChecks,
  Moon,
  Plug,
  Plus,
  Search,
  Settings,
  Sun,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type FocusEvent as ReactFocusEvent,
  type KeyboardEvent as ReactKeyboardEvent,
  type PointerEvent as ReactPointerEvent,
} from 'react';

import { useChromeI18n } from './chrome-i18n';
import {
  countGroupPending,
  deriveSidebarVisualState,
  formatBotDisplayName,
  isImeComposingEvent,
  NEEDS_YOU_MAX_VISIBLE,
  SIDEBAR_HOVER_CLOSE_DELAY_MS,
  SIDEBAR_HOVER_OPEN_DELAY_MS,
  SIDEBAR_TRANSITION_MS,
  sortNeedsYouItems,
  type AppSidebarProps,
  type SidebarBot,
  type SidebarBotStatus,
  type SidebarNavItemId,
  type SidebarVisualState,
} from './chrome-types';
import { ToggleSidebarButton } from './ToggleSidebarButton';

import { BotAvatar } from '@/components/bot-avatar';
import { useMacTrafficLightInset } from '@/components/layouts/use-mac-traffic-lights';
import { Kbd } from '@/components/ui/kbd';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { isMac as detectIsMac } from '@/lib/platform';
import { cn } from '@/utils/cn';

function statusDotClass(status: SidebarBotStatus): string | null {
  switch (status) {
    case 'needs_you':
      return 'bg-warning-dot';
    case 'running':
      return 'animate-breathe bg-running';
    case 'failed':
      return 'bg-destructive';
    case 'idle':
      return null;
  }
}

function hostDotClass(status: 'online' | 'reconnecting' | 'offline'): string {
  switch (status) {
    case 'online':
      return 'bg-success';
    case 'reconnecting':
      return 'bg-warning-dot';
    case 'offline':
      return 'bg-destructive';
  }
}

function isEditableControl(target: HTMLElement): boolean {
  return (
    target instanceof HTMLInputElement ||
    target instanceof HTMLTextAreaElement ||
    target instanceof HTMLSelectElement ||
    target.isContentEditable
  );
}

/**
 * 推开式桌面左侧栏（收起 `72px` ↔ 展开 `272px`）：
 * - 收起与展开共享 `x = 36px` 视觉中轴（30px 头像固定 `x: 21..51px`，22px 头像 `x: 25..47px`，
 *   16px 导航图标 `x: 28..44px`，14px 分组图标 `x: 29..43px`），展收水平位移严格 `0.0px`；
 * - 顶部始终保留 `44px` macOS 红绿灯安全区（`x: 12..64px` 留白 `8px` 零碰撞）；
 * - 悬停 `110ms` 临时展开、`220ms` 移出收回，焦点进入 / 菜单展开 / 输入框聚焦 / 拖拽期间锁住不收回；
 * - 固定态点击收起后置 `suppressHoverUntilLeave`，防止指针仍停留在侧栏内时即刻重弹；
 * - 展开态在侧栏顶栏最右（`right: 10px`）渲染 `Toggle Sidebar`，收起态由 `TopBar` 承接唯一开关。
 */
export function AppSidebar({
  pinned: controlledPinned,
  defaultPinned = false,
  onPinnedChange,
  hoverPeek: controlledHoverPeek,
  onHoverPeekChange,
  onVisualStateChange,
  lockExpanded = false,
  onAnimationTransition,
  hoverOpenDelayMs = SIDEBAR_HOVER_OPEN_DELAY_MS,
  hoverCloseDelayMs = SIDEBAR_HOVER_CLOSE_DELAY_MS,
  activeNavId = null,
  onSelectNav,
  needsYouItems = [],
  onSelectNeedsYou,
  onViewAllNeedsYou,
  ungroupedBots = [],
  groups = [],
  activeBotId = null,
  onSelectBot,
  onSelectSession,
  collapsedBotIds,
  onToggleBotCollapsed,
  onToggleGroup,
  onCreateBot,
  onCreateGroup,
  createGroupSlot,
  quotaSlot,
  host,
  onOpenHostSwitcher,
  hostMenuOpen = false,
  hostSlot,
  dndEnabled = false,
  onToggleDnd,
  themeMode = 'light',
  onToggleTheme,
  onOpenSettings,
  simulateMacTrafficLights,
  isMac,
  ariaLabel,
  testIdPrefix = 'chrome',
  className,
}: AppSidebarProps) {
  const { pick, t } = useChromeI18n();
  const hasMacTrafficLights = useMacTrafficLightInset(simulateMacTrafficLights);
  const mac = isMac ?? detectIsMac();
  const searchShortcut = mac ? '⌘K' : 'Ctrl+K';

  const [uncontrolledPinned, setUncontrolledPinned] = useState(defaultPinned);
  const [uncontrolledHoverPeek, setUncontrolledHoverPeek] = useState(false);
  const [uncontrolledCollapsedBots, setUncontrolledCollapsedBots] = useState<
    ReadonlySet<string>
  >(() => {
    const initial = new Set<string>();
    for (const bot of ungroupedBots) {
      if (bot.collapsed) initial.add(bot.id);
    }
    for (const group of groups) {
      for (const bot of group.bots) {
        if (bot.collapsed) initial.add(bot.id);
      }
    }
    return initial;
  });

  const collapsedBotIdSet = useMemo(
    () =>
      collapsedBotIds !== undefined
        ? new Set(collapsedBotIds)
        : uncontrolledCollapsedBots,
    [collapsedBotIds, uncontrolledCollapsedBots],
  );

  const handleToggleBotCollapsed = useCallback(
    (botId: string) => {
      if (collapsedBotIds === undefined) {
        setUncontrolledCollapsedBots((prev) => {
          const next = new Set(prev);
          if (next.has(botId)) {
            next.delete(botId);
          } else {
            next.add(botId);
          }
          return next;
        });
      }
      onToggleBotCollapsed?.(botId);
    },
    [collapsedBotIds, onToggleBotCollapsed],
  );

  const pinned = controlledPinned ?? uncontrolledPinned;
  // 外部切换 `pinned` 时在同一次渲染内清除非受控 `hoverPeek`，防止切回非固定态时残留一帧悬停展开。
  const [prevPinnedState, setPrevPinnedState] = useState(pinned);
  if (prevPinnedState !== pinned) {
    setPrevPinnedState(pinned);
    if (uncontrolledHoverPeek) {
      setUncontrolledHoverPeek(false);
    }
  }

  const hoverPeek = controlledHoverPeek ?? uncontrolledHoverPeek;

  const visualState: SidebarVisualState = deriveSidebarVisualState(
    pinned,
    hoverPeek,
  );
  const isExpanded = visualState !== 'collapsed';

  const sidebarRef = useRef<HTMLElement | null>(null);
  const scrollBodyRef = useRef<HTMLDivElement | null>(null);
  const openTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const closeTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const animationFallbackTimerRef = useRef<ReturnType<
    typeof setTimeout
  > | null>(null);
  const pointerInsideRef = useRef(false);
  const pointerInitiatedFocusRef = useRef(false);
  const keyboardModalityRef = useRef(false);
  const suppressHoverUntilLeaveRef = useRef(false);
  const focusWithinRef = useRef(false);
  const draggingRef = useRef(false);
  const prevPinnedEffectRef = useRef(pinned);
  const prevExpandedRef = useRef(isExpanded);
  const animationActiveRef = useRef(false);
  const lastReportedVisualStateRef = useRef<SidebarVisualState>(visualState);
  const onAnimationTransitionRef = useRef(onAnimationTransition);

  useEffect(() => {
    onAnimationTransitionRef.current = onAnimationTransition;
  }, [onAnimationTransition]);

  const notifyVisualState = useCallback(
    (next: SidebarVisualState) => {
      if (lastReportedVisualStateRef.current !== next) {
        lastReportedVisualStateRef.current = next;
        onVisualStateChange?.(next);
      }
    },
    [onVisualStateChange],
  );

  const setPinned = useCallback(
    (next: boolean) => {
      if (controlledPinned === undefined) {
        setUncontrolledPinned(next);
      }
      onPinnedChange?.(next);
      notifyVisualState(deriveSidebarVisualState(next, false));
    },
    [controlledPinned, notifyVisualState, onPinnedChange],
  );

  const setHoverPeek = useCallback(
    (next: boolean) => {
      if (controlledHoverPeek === undefined) {
        setUncontrolledHoverPeek(next);
      }
      onHoverPeekChange?.(next);
      notifyVisualState(deriveSidebarVisualState(pinned, next));
    },
    [controlledHoverPeek, notifyVisualState, onHoverPeekChange, pinned],
  );

  const clearTimers = useCallback(() => {
    if (openTimerRef.current !== null) {
      clearTimeout(openTimerRef.current);
      openTimerRef.current = null;
    }
    if (closeTimerRef.current !== null) {
      clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
  }, []);

  const releaseAnimation = useCallback(() => {
    if (animationFallbackTimerRef.current !== null) {
      clearTimeout(animationFallbackTimerRef.current);
      animationFallbackTimerRef.current = null;
    }
    if (animationActiveRef.current) {
      animationActiveRef.current = false;
      onAnimationTransitionRef.current?.('end');
    }
  }, []);

  /** 判断当前是否存在任何锁展守卫（外部锁定、主机菜单打开、键盘焦点/输入控件聚焦、子菜单展开或正在拖拽）。 */
  const hasActiveCollapseGuard = useCallback((): boolean => {
    if (lockExpanded || hostMenuOpen || draggingRef.current) {
      return true;
    }
    if (focusWithinRef.current) {
      return true;
    }
    const root = sidebarRef.current;
    if (!root) return false;
    const activeEl =
      typeof document !== 'undefined' ? document.activeElement : null;
    if (activeEl instanceof HTMLElement && root.contains(activeEl)) {
      if (isEditableControl(activeEl)) {
        return true;
      }
    }
    if (
      root.querySelector(
        '[aria-expanded="true"][aria-haspopup], [data-state="open"][data-slot="popover-trigger"]',
      ) !== null
    ) {
      return true;
    }
    return false;
  }, [hostMenuOpen, lockExpanded]);

  const scheduleClose = useCallback(() => {
    if (closeTimerRef.current !== null) {
      clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
    if (pinned || hasActiveCollapseGuard()) return;
    closeTimerRef.current = setTimeout(() => {
      closeTimerRef.current = null;
      if (!pointerInsideRef.current && !hasActiveCollapseGuard()) {
        setHoverPeek(false);
      }
    }, hoverCloseDelayMs);
  }, [hasActiveCollapseGuard, hoverCloseDelayMs, pinned, setHoverPeek]);

  // 追踪全局输入模态（键盘 vs 指针），区分键盘 Tab 聚焦与普通鼠标点击按钮。
  useEffect(() => {
    const handleGlobalKeyDown = (event: KeyboardEvent) => {
      if (
        event.key === 'Shift' ||
        event.key === 'Control' ||
        event.key === 'Alt' ||
        event.key === 'Meta'
      ) {
        return;
      }
      keyboardModalityRef.current = true;
      pointerInitiatedFocusRef.current = false;
    };
    const handleGlobalPointerDown = () => {
      keyboardModalityRef.current = false;
    };
    document.addEventListener('keydown', handleGlobalKeyDown, true);
    document.addEventListener('pointerdown', handleGlobalPointerDown, true);
    return () => {
      document.removeEventListener('keydown', handleGlobalKeyDown, true);
      document.removeEventListener(
        'pointerdown',
        handleGlobalPointerDown,
        true,
      );
    };
  }, []);

  // 外部修改 `pinned` 时立即清理悬停定时器与残留受控 hoverPeek，并按当前指针位置更新重弹抑制。
  useEffect(() => {
    if (prevPinnedEffectRef.current === pinned) return;
    prevPinnedEffectRef.current = pinned;
    clearTimers();
    if (controlledHoverPeek) {
      onHoverPeekChange?.(false);
    }
    if (!pinned) {
      suppressHoverUntilLeaveRef.current = pointerInsideRef.current;
      focusWithinRef.current = false;
    } else {
      suppressHoverUntilLeaveRef.current = false;
    }
    notifyVisualState(deriveSidebarVisualState(pinned, false));
  }, [
    clearTimers,
    controlledHoverPeek,
    notifyVisualState,
    onHoverPeekChange,
    pinned,
  ]);

  // 宽变化触发原生浏览器冻结帧钩子，确保 start/end 在减动效、cancel 与卸载下严格成对释放。
  useEffect(() => {
    if (prevExpandedRef.current === isExpanded) return;
    prevExpandedRef.current = isExpanded;
    if (!animationActiveRef.current) {
      animationActiveRef.current = true;
      onAnimationTransitionRef.current?.('start');
    }
    const reducedMotion =
      typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    if (reducedMotion) {
      releaseAnimation();
      return;
    }
    if (animationFallbackTimerRef.current !== null) {
      clearTimeout(animationFallbackTimerRef.current);
    }
    animationFallbackTimerRef.current = setTimeout(() => {
      releaseAnimation();
    }, SIDEBAR_TRANSITION_MS + 80);
  }, [isExpanded, releaseAnimation]);

  // 外部守卫（lockExpanded / hostMenuOpen）释放时，若指针已离开且未固定则延时收回。
  useEffect(() => {
    if (
      !lockExpanded &&
      !hostMenuOpen &&
      hoverPeek &&
      !pinned &&
      !pointerInsideRef.current &&
      !hasActiveCollapseGuard()
    ) {
      scheduleClose();
    }
  }, [
    hasActiveCollapseGuard,
    hostMenuOpen,
    hoverPeek,
    lockExpanded,
    pinned,
    scheduleClose,
  ]);

  // 触屏点击侧栏外部时收回临时展开态。
  useEffect(() => {
    if (!hoverPeek || pinned) return;
    const handleDocumentPointerDown = (event: PointerEvent) => {
      const root = sidebarRef.current;
      if (!root) return;
      if (event.target instanceof Node && root.contains(event.target)) return;
      if (hasActiveCollapseGuard()) return;
      pointerInsideRef.current = false;
      clearTimers();
      setHoverPeek(false);
    };
    document.addEventListener('pointerdown', handleDocumentPointerDown);
    return () => {
      document.removeEventListener('pointerdown', handleDocumentPointerDown);
    };
  }, [clearTimers, hasActiveCollapseGuard, hoverPeek, pinned, setHoverPeek]);

  // 组件卸载时彻底清理所有定时器并成对释放进行中的冻结帧，杜绝泄漏。
  useEffect(
    () => () => {
      clearTimers();
      releaseAnimation();
    },
    [clearTimers, releaseAnimation],
  );

  const handlePointerEnter = useCallback(
    (event: ReactPointerEvent<HTMLElement>) => {
      if (event.pointerType === 'touch') return;
      pointerInsideRef.current = true;
      if (closeTimerRef.current !== null) {
        clearTimeout(closeTimerRef.current);
        closeTimerRef.current = null;
      }
      if (pinned || hoverPeek || suppressHoverUntilLeaveRef.current) return;
      if (openTimerRef.current !== null) {
        clearTimeout(openTimerRef.current);
      }
      openTimerRef.current = setTimeout(() => {
        openTimerRef.current = null;
        if (pointerInsideRef.current && !suppressHoverUntilLeaveRef.current) {
          setHoverPeek(true);
        }
      }, hoverOpenDelayMs);
    },
    [hoverOpenDelayMs, hoverPeek, pinned, setHoverPeek],
  );

  const handlePointerLeave = useCallback(
    (event: ReactPointerEvent<HTMLElement>) => {
      if (event.pointerType === 'touch') return;
      pointerInsideRef.current = false;
      suppressHoverUntilLeaveRef.current = false;
      if (openTimerRef.current !== null) {
        clearTimeout(openTimerRef.current);
        openTimerRef.current = null;
      }
      if (!pinned && hoverPeek) {
        scheduleClose();
      }
    },
    [hoverPeek, pinned, scheduleClose],
  );

  const handlePointerDownCapture = useCallback(
    (event: ReactPointerEvent<HTMLElement>) => {
      keyboardModalityRef.current = false;
      pointerInitiatedFocusRef.current = true;
      if (event.pointerType === 'touch') {
        if (!pinned && !hoverPeek) {
          clearTimers();
          setHoverPeek(true);
        }
        return;
      }
      pointerInsideRef.current = true;
    },
    [clearTimers, hoverPeek, pinned, setHoverPeek],
  );

  const handlePointerUpCapture = useCallback(() => {
    queueMicrotask(() => {
      pointerInitiatedFocusRef.current = false;
    });
  }, []);

  const handleFocusCapture = useCallback(
    (event: ReactFocusEvent<HTMLElement>) => {
      const target = event.target;
      if (!(target instanceof HTMLElement)) return;
      const editable = isEditableControl(target);
      let keyboardVisible = false;
      if (!editable && !pointerInitiatedFocusRef.current) {
        try {
          keyboardVisible =
            target.matches(':focus-visible') || keyboardModalityRef.current;
        } catch {
          keyboardVisible = keyboardModalityRef.current;
        }
      }
      if (editable || keyboardVisible) {
        focusWithinRef.current = true;
        if (closeTimerRef.current !== null) {
          clearTimeout(closeTimerRef.current);
          closeTimerRef.current = null;
        }
      } else {
        focusWithinRef.current = false;
      }
    },
    [],
  );

  const handleBlurCapture = useCallback(
    (event: ReactFocusEvent<HTMLElement>) => {
      const nextFocused = event.relatedTarget;
      if (
        nextFocused instanceof Node &&
        sidebarRef.current?.contains(nextFocused)
      ) {
        return;
      }
      focusWithinRef.current = false;
      if (!pinned && hoverPeek && !pointerInsideRef.current) {
        scheduleClose();
      }
    },
    [hoverPeek, pinned, scheduleClose],
  );

  const handleDragStartCapture = useCallback(() => {
    draggingRef.current = true;
    if (closeTimerRef.current !== null) {
      clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
  }, []);

  const handleDragEndCapture = useCallback(() => {
    draggingRef.current = false;
    if (!pinned && hoverPeek && !pointerInsideRef.current) {
      scheduleClose();
    }
  }, [hoverPeek, pinned, scheduleClose]);

  const handleKeyDown = useCallback(
    (event: ReactKeyboardEvent<HTMLElement>) => {
      if (isImeComposingEvent(event)) return;
      const target = event.target;
      if (!(target instanceof HTMLElement)) return;
      if (isEditableControl(target)) return;

      if (event.key === 'Escape' && !pinned && hoverPeek && !lockExpanded) {
        event.preventDefault();
        clearTimers();
        focusWithinRef.current = false;
        setHoverPeek(false);
        target.blur();
        return;
      }

      if (
        event.key !== 'ArrowDown' &&
        event.key !== 'ArrowUp' &&
        event.key !== 'Home' &&
        event.key !== 'End'
      ) {
        return;
      }
      const container = scrollBodyRef.current;
      if (!container || !container.contains(target)) return;

      const items = Array.from(
        container.querySelectorAll<HTMLButtonElement>(
          'button[data-sidebar-focus-item="true"]:not([disabled])',
        ),
      );
      if (items.length === 0) return;

      const currentIdx = items.indexOf(target as HTMLButtonElement);
      if (currentIdx === -1) return;

      event.preventDefault();
      let nextIdx: number;
      if (event.key === 'ArrowDown') {
        nextIdx = (currentIdx + 1) % items.length;
      } else if (event.key === 'ArrowUp') {
        nextIdx = (currentIdx - 1 + items.length) % items.length;
      } else if (event.key === 'Home') {
        nextIdx = 0;
      } else {
        nextIdx = items.length - 1;
      }
      items[nextIdx]?.focus();
    },
    [clearTimers, hoverPeek, lockExpanded, pinned, setHoverPeek],
  );

  const handleTogglePin = useCallback(() => {
    clearTimers();
    if (pinned) {
      // 仅当指针当前位于侧栏内时抑制即刻重弹；键盘触发且指针在侧栏外时不误锁下次悬停。
      suppressHoverUntilLeaveRef.current = pointerInsideRef.current;
      focusWithinRef.current = false;
      setHoverPeek(false);
      setPinned(false);
    } else {
      suppressHoverUntilLeaveRef.current = false;
      setHoverPeek(false);
      setPinned(true);
    }
  }, [clearTimers, pinned, setHoverPeek, setPinned]);

  const sortedNeedsYou = useMemo(
    () => sortNeedsYouItems(needsYouItems),
    [needsYouItems],
  );
  const visibleNeedsYou = useMemo(
    () => sortedNeedsYou.slice(0, NEEDS_YOU_MAX_VISIBLE),
    [sortedNeedsYou],
  );
  const hiddenNeedsYouCount = Math.max(
    0,
    sortedNeedsYou.length - NEEDS_YOU_MAX_VISIBLE,
  );

  const navItems: readonly {
    id: SidebarNavItemId;
    label: string;
    icon: typeof Search;
    shortcut?: string;
  }[] = useMemo(
    () => [
      {
        id: 'search',
        label: pick({ zh: '搜索', en: 'Search' }),
        icon: Search,
        shortcut: searchShortcut,
      },
      {
        id: 'tasks',
        label: pick({ zh: '任务', en: 'Tasks' }),
        icon: ListChecks,
      },
      {
        id: 'automations',
        label: pick({ zh: '自动化', en: 'Automations' }),
        icon: Calendar,
      },
      {
        id: 'connectors',
        label: pick({ zh: '连接器', en: 'Connectors' }),
        icon: Plug,
      },
    ],
    [pick, searchShortcut],
  );

  const renderStatusText = useCallback(
    (status: SidebarBotStatus): string => {
      switch (status) {
        case 'needs_you':
          return pick({ zh: '等你处理', en: 'Needs you' });
        case 'running':
          return pick({ zh: '运行中', en: 'Running' });
        case 'failed':
          return pick({ zh: '执行失败', en: 'Failed' });
        case 'idle':
          return '';
      }
    },
    [pick],
  );

  const renderBotRow = (bot: SidebarBot) => {
    const cleanName = formatBotDisplayName(bot.name);
    const timeLabel = pick(bot.lastActivityTime);
    const status = bot.status ?? 'idle';
    const dotTone = statusDotClass(status);
    const isActiveBot = activeBotId === bot.id;
    const unreadCount =
      typeof bot.unreadCount === 'number' && bot.unreadCount > 0
        ? bot.unreadCount
        : 0;
    const activeSessions = bot.activeSessions ?? [];
    const overflowCount = Math.max(0, bot.overflowCount ?? 0);
    const hasLiveSessions = activeSessions.length > 0;
    const totalLiveCount = Math.max(
      activeSessions.length + overflowCount,
      bot.totalLiveSessionCount ?? 0,
    );
    const runningSessionCount = Math.max(
      0,
      bot.runningSessionCount ??
        activeSessions.filter((s) => s.status === 'running').length,
    );
    const totalSessionCount = Math.max(
      totalLiveCount,
      bot.totalSessionCount ?? totalLiveCount,
    );
    const isBotCollapsed =
      hasLiveSessions &&
      (collapsedBotIds !== undefined
        ? collapsedBotIdSet.has(bot.id)
        : uncontrolledCollapsedBots.has(bot.id));
    const hasActiveChildSession = activeSessions.some((s) => s.active);
    const isTreeExpanded = isExpanded && hasLiveSessions && !isBotCollapsed;
    // 单高亮原则：仅在 /b/:botId 或 Bot 处于折叠/侧栏收起态时高亮父行；展开且子会话激活时仅高亮子行。
    const highlightParentRow =
      isActiveBot && !(isTreeExpanded && hasActiveChildSession);
    const hasNeedsYou =
      status === 'needs_you' ||
      (typeof bot.pendingCount === 'number' && bot.pendingCount > 0) ||
      activeSessions.some((s) => s.status === 'needs_you');
    const showCollapsedLiveSummary =
      isExpanded && hasLiveSessions && isBotCollapsed;
    const allLiveAreRunning =
      !hasNeedsYou &&
      runningSessionCount > 0 &&
      runningSessionCount === totalLiveCount;
    const liveSummaryLabel = allLiveAreRunning
      ? t('sidebar.liveRunningCount', { count: runningSessionCount })
      : t('sidebar.liveActiveCount', { count: totalLiveCount });

    return (
      <div key={bot.id} className="flex flex-col gap-[1px]">
        <div
          data-testid={`${testIdPrefix}-bot-shell-${bot.id}`}
          data-bot-collapsed={
            hasLiveSessions && isBotCollapsed ? 'true' : 'false'
          }
          className={cn(
            'group/bot flex min-h-[38px] items-center rounded-[var(--radius-md)] transition-colors duration-[120ms]',
            highlightParentRow
              ? 'bg-foreground/[0.075] text-foreground'
              : 'text-foreground hover:bg-foreground/[0.05]',
          )}
        >
          <button
            type="button"
            data-sidebar-focus-item="true"
            data-testid={`${testIdPrefix}-bot-row-${bot.id}`}
            data-bot-id={bot.id}
            data-unread={bot.unread || unreadCount > 0 ? 'true' : 'false'}
            aria-current={highlightParentRow ? 'page' : undefined}
            aria-label={!isExpanded ? cleanName : undefined}
            onClick={() => onSelectBot?.(bot)}
            className={cn(
              'ello-press-subtle flex min-w-0 flex-1 items-center gap-[10px] overflow-hidden rounded-[var(--radius-md)] py-[4px] pl-[13px] text-left',
              isExpanded && hasLiveSessions ? 'pr-[6px]' : 'pr-[10px]',
            )}
          >
            <span
              data-slot={`${testIdPrefix}-bot-avatar-box`}
              className="relative inline-flex size-[30px] shrink-0 items-center justify-center"
            >
              <BotAvatar
                botId={bot.id}
                avatar={bot.avatar}
                name={cleanName}
                size="md"
                className="size-[30px] rounded-[var(--radius-md)]"
              />
              {dotTone ? (
                <>
                  <span
                    aria-hidden="true"
                    className={cn(
                      'pointer-events-none absolute -right-[2px] -bottom-[2px] box-content size-[8px] rounded-full border-2 border-floor',
                      dotTone,
                    )}
                  />
                  <span className="sr-only">{renderStatusText(status)}</span>
                </>
              ) : null}
            </span>

            <span
              aria-hidden={!isExpanded}
              className={cn(
                'flex min-w-0 flex-1 items-center justify-between gap-[6px] overflow-hidden transition-opacity duration-[160ms] ease-[var(--ease-out)]',
                isExpanded ? 'opacity-100' : 'pointer-events-none opacity-0',
              )}
            >
              <span
                className={cn(
                  'truncate text-sm leading-[18px]',
                  isActiveBot ||
                    hasLiveSessions ||
                    bot.unread ||
                    unreadCount > 0
                    ? 'font-semibold'
                    : 'font-medium',
                )}
              >
                {cleanName}
              </span>
              <span className="flex shrink-0 items-center gap-[5px]">
                {showCollapsedLiveSummary ? (
                  <>
                    <span
                      data-testid={`${testIdPrefix}-bot-live-summary-${bot.id}`}
                      className={cn(
                        'inline-flex h-[16px] items-center rounded-full px-[6px] text-2xs leading-none whitespace-nowrap tabular-nums',
                        hasNeedsYou && unreadCount === 0
                          ? 'bg-warning-surface font-semibold text-warning'
                          : 'bg-foreground/[0.06] font-medium text-muted-foreground',
                      )}
                    >
                      {liveSummaryLabel}
                    </span>
                    {unreadCount > 0 ? (
                      <span
                        data-testid={`${testIdPrefix}-bot-unread-${bot.id}`}
                        className={cn(
                          'inline-flex h-[16px] min-w-[16px] items-center justify-center rounded-full px-[5px] text-2xs leading-none font-semibold tabular-nums',
                          hasNeedsYou
                            ? 'bg-warning-surface text-warning'
                            : 'bg-foreground/[0.09] text-foreground',
                        )}
                      >
                        {unreadCount}
                      </span>
                    ) : null}
                  </>
                ) : (
                  <>
                    {!hasLiveSessions && unreadCount > 0 ? (
                      <span
                        data-testid={`${testIdPrefix}-bot-unread-${bot.id}`}
                        className={cn(
                          'inline-flex h-[16px] min-w-[16px] items-center justify-center rounded-full px-[5px] text-2xs leading-none font-semibold tabular-nums',
                          hasNeedsYou
                            ? 'bg-warning-surface text-warning'
                            : 'bg-foreground/[0.09] text-foreground',
                        )}
                      >
                        {unreadCount}
                      </span>
                    ) : null}
                    {timeLabel ? (
                      <span className="shrink-0 text-2xs leading-[16px] text-muted-foreground tabular-nums">
                        {timeLabel}
                      </span>
                    ) : null}
                  </>
                )}
              </span>
            </span>
          </button>

          {isExpanded && hasLiveSessions ? (
            <button
              type="button"
              data-sidebar-focus-item="true"
              data-testid={`${testIdPrefix}-bot-collapse-${bot.id}`}
              aria-expanded={!isBotCollapsed}
              aria-label={
                isBotCollapsed
                  ? t('sidebar.expandBotLiveChats', { bot: cleanName })
                  : t('sidebar.collapseBotLiveChats', { bot: cleanName })
              }
              onClick={() => {
                handleToggleBotCollapsed(bot.id);
              }}
              className="ello-press mr-[4px] inline-flex size-[24px] shrink-0 items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.08] hover:text-foreground"
            >
              <ChevronRight
                aria-hidden="true"
                className={cn(
                  'size-[13px] transition-transform duration-[150ms] ease-[var(--ease-out)]',
                  !isBotCollapsed && 'rotate-90',
                )}
              />
            </button>
          ) : null}
        </div>

        {isTreeExpanded ? (
          <div
            data-testid={`${testIdPrefix}-bot-sessions-${bot.id}`}
            className="relative flex flex-col gap-[1px] pt-[1px] pb-[4px]"
          >
            {/* 1px 竖向导轨正对 x = 36px 头像中轴（8px 滚动区边距 + 28px = 36px） */}
            <span
              aria-hidden="true"
              data-slot={`${testIdPrefix}-session-guide-rail`}
              className="pointer-events-none absolute top-[2px] bottom-[6px] left-[28px] w-px rounded-full bg-foreground/[0.10]"
            />
            {activeSessions.map((session) => {
              const sessionTitle = pick(session.title);
              const sessionStatus = session.status ?? 'idle';
              const sessionTone = statusDotClass(sessionStatus);
              const delegatedFrom = session.delegatedFromBotName
                ? formatBotDisplayName(session.delegatedFromBotName)
                : null;
              const sessionUnread =
                typeof session.unreadCount === 'number' &&
                session.unreadCount > 0
                  ? session.unreadCount
                  : 0;
              return (
                <button
                  key={session.id}
                  type="button"
                  data-sidebar-focus-item="true"
                  data-testid={`${testIdPrefix}-bot-session-${session.id}`}
                  aria-current={session.active ? 'page' : undefined}
                  onClick={() => onSelectSession?.(session, bot)}
                  className={cn(
                    'ello-press-subtle mr-[2px] ml-[36px] flex h-[27px] items-center gap-[7px] overflow-hidden rounded-[var(--radius-sm)] px-[8px] text-left text-xs transition-colors duration-[120ms]',
                    session.active
                      ? 'bg-foreground/[0.085] font-medium text-foreground'
                      : 'text-muted-foreground hover:bg-foreground/[0.05] hover:text-foreground',
                  )}
                >
                  <span
                    aria-hidden="true"
                    className="inline-flex size-[12px] shrink-0 items-center justify-center"
                  >
                    {sessionTone ? (
                      <span
                        className={cn('size-[6px] rounded-full', sessionTone)}
                      />
                    ) : delegatedFrom ? (
                      <CornerDownRight className="size-[11px] text-muted-foreground" />
                    ) : (
                      <span className="size-[4px] rounded-full bg-foreground/[0.24]" />
                    )}
                  </span>
                  <span className="min-w-0 flex-1 truncate">
                    {sessionTitle}
                  </span>
                  {delegatedFrom ? (
                    <span
                      data-testid={`${testIdPrefix}-bot-session-origin-${session.id}`}
                      className="max-w-[72px] shrink-0 truncate text-2xs text-muted-foreground"
                    >
                      {pick({
                        zh: `来自 ${delegatedFrom}`,
                        en: `from ${delegatedFrom}`,
                      })}
                    </span>
                  ) : null}
                  {sessionUnread > 0 ? (
                    <span
                      data-testid={`${testIdPrefix}-bot-session-unread-${session.id}`}
                      className="shrink-0 text-2xs font-medium text-muted-foreground tabular-nums"
                    >
                      {sessionUnread}
                    </span>
                  ) : null}
                </button>
              );
            })}
            {overflowCount > 0 ? (
              <button
                type="button"
                data-sidebar-focus-item="true"
                data-testid={`${testIdPrefix}-bot-sessions-more-${bot.id}`}
                onClick={() => onSelectBot?.(bot)}
                className="ello-press-subtle mr-[2px] ml-[36px] flex h-[25px] items-center justify-between gap-[6px] rounded-[var(--radius-sm)] px-[8px] text-left text-2xs font-medium text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.045] hover:text-foreground"
              >
                <span className="truncate">
                  {t('sidebar.overflowLive', {
                    more: overflowCount,
                    total: totalSessionCount,
                  })}
                </span>
                <ChevronRight
                  aria-hidden="true"
                  className="size-[11px] shrink-0"
                />
              </button>
            ) : null}
          </div>
        ) : null}
      </div>
    );
  };

  const slotContext = { collapsed: !isExpanded, visualState };
  const renderedQuota =
    typeof quotaSlot === 'function' ? quotaSlot(slotContext) : quotaSlot;
  const renderedHost =
    typeof hostSlot === 'function' ? hostSlot(slotContext) : hostSlot;

  const hostLabel = host
    ? pick(host.label)
    : pick({ zh: '本机', en: 'This Mac' });
  const hostStatus = host?.status ?? 'online';
  const hostStatusText =
    hostStatus === 'online'
      ? pick({ zh: '在线', en: 'Online' })
      : hostStatus === 'reconnecting'
        ? pick({ zh: '重连中', en: 'Reconnecting' })
        : pick({ zh: '离线', en: 'Offline' });

  const dndLabel = dndEnabled
    ? pick({ zh: '关闭免打扰', en: 'Turn off Do Not Disturb' })
    : pick({ zh: '开启免打扰', en: 'Do Not Disturb' });
  const themeLabel =
    themeMode === 'dark'
      ? pick({ zh: '切换到浅色模式', en: 'Switch to light theme' })
      : pick({ zh: '切换到深色模式', en: 'Switch to dark theme' });
  const settingsLabel = pick({ zh: '设置', en: 'Settings' });
  const createBotLabel = pick({ zh: '新建 Bot', en: 'New Bot' });
  const createGroupLabel = pick({ zh: '新建分组', en: 'New group' });
  const needsYouTitle = pick({ zh: '等你处理', en: 'Needs you' });
  const botsTitle = pick({ zh: 'Bots', en: 'Bots' });
  const sidebarAriaLabel =
    ariaLabel ?? pick({ zh: '工作区侧栏', en: 'Workspace sidebar' });

  const hasAnyBots = ungroupedBots.length > 0 || groups.length > 0;

  return (
    <aside
      ref={sidebarRef}
      data-landmark="sidebar"
      data-testid={`${testIdPrefix}-sidebar`}
      data-visual-state={visualState}
      data-mac-traffic-lights={hasMacTrafficLights ? 'true' : 'false'}
      aria-label={sidebarAriaLabel}
      onPointerEnter={handlePointerEnter}
      onPointerLeave={handlePointerLeave}
      onPointerDownCapture={handlePointerDownCapture}
      onPointerUpCapture={handlePointerUpCapture}
      onFocusCapture={handleFocusCapture}
      onBlurCapture={handleBlurCapture}
      onDragStartCapture={handleDragStartCapture}
      onDragEndCapture={handleDragEndCapture}
      onKeyDown={handleKeyDown}
      onTransitionEnd={(event) => {
        if (
          event.target === sidebarRef.current &&
          event.propertyName === 'width'
        ) {
          releaseAnimation();
        }
      }}
      onTransitionCancel={(event) => {
        if (
          event.target === sidebarRef.current &&
          event.propertyName === 'width'
        ) {
          releaseAnimation();
        }
      }}
      className={cn(
        'relative z-[var(--z-sidebar)] flex h-full shrink-0 flex-col overflow-hidden bg-transparent select-none',
        'transition-[width] duration-[240ms] ease-[var(--ease-drawer)] motion-reduce:transition-none',
        isExpanded ? 'w-[272px]' : 'w-[72px]',
        visualState === 'hover-peek' &&
          'shadow-[inset_-1px_0_0_color-mix(in_srgb,var(--foreground)_10%,transparent)]',
        className,
      )}
    >
      {/* 顶部 44px 拖拽与红绿灯安全区：收起态纯留白（x: 12..64px 红绿灯 + 8px 净间隙），展开态最右放 Toggle Sidebar */}
      <div
        data-testid={`${testIdPrefix}-sidebar-top`}
        className="app-drag-region flex h-[44px] shrink-0 items-center justify-end pr-[10px] pl-[72px]"
      >
        {isExpanded ? (
          <ToggleSidebarButton
            visualState={visualState}
            onClick={handleTogglePin}
            isMac={mac}
            testIdPrefix={testIdPrefix}
          />
        ) : null}
      </div>

      {/* 主滚动体：外侧固定 8px 水平边距，内部所有行共享 x = 36px 严格锁轴 */}
      <div
        ref={scrollBodyRef}
        className="flex min-h-0 flex-1 flex-col gap-[10px] overflow-x-hidden overflow-y-auto px-[8px] pt-[2px] pb-[8px]"
      >
        {/* 1. 全局快捷导航（搜索 / 任务 / 自动化 / 连接器） */}
        <nav
          aria-label={pick({ zh: '全局导航', en: 'Global navigation' })}
          className="flex flex-col gap-[1px]"
        >
          {navItems.map((item) => {
            const Icon = item.icon;
            const isActive = activeNavId === item.id;
            return (
              <button
                key={item.id}
                type="button"
                data-sidebar-focus-item="true"
                data-testid={`${testIdPrefix}-nav-${item.id}`}
                aria-current={isActive ? 'page' : undefined}
                aria-label={!isExpanded ? item.label : undefined}
                aria-keyshortcuts={
                  item.id === 'search'
                    ? mac
                      ? 'Meta+K'
                      : 'Control+K'
                    : undefined
                }
                onClick={() => onSelectNav?.(item.id)}
                className={cn(
                  'ello-press-subtle flex h-[31px] w-full items-center gap-[10px] overflow-hidden rounded-[var(--radius-md)] pr-[10px] pl-[20px] text-sm whitespace-nowrap transition-colors duration-[120ms]',
                  isActive
                    ? 'bg-foreground/[0.085] font-medium text-foreground'
                    : 'text-muted-foreground hover:bg-foreground/[0.05] hover:text-foreground',
                )}
              >
                <Icon
                  aria-hidden="true"
                  className="size-[16px] shrink-0 stroke-[1.8]"
                />
                <span
                  aria-hidden={!isExpanded}
                  className={cn(
                    'flex min-w-0 flex-1 items-center gap-2 transition-opacity duration-[160ms] ease-[var(--ease-out)]',
                    isExpanded
                      ? 'opacity-100'
                      : 'pointer-events-none opacity-0',
                  )}
                >
                  <span className="truncate">{item.label}</span>
                  {item.shortcut ? (
                    <Kbd aria-hidden="true" className="ml-auto shrink-0">
                      {item.shortcut}
                    </Kbd>
                  ) : null}
                </span>
              </button>
            );
          })}
        </nav>

        {/* 2. 等你处理区（0 条时整块不渲染；最多 4 条，等待最久排前，多出显「还有 N 项」） */}
        {sortedNeedsYou.length > 0 ? (
          <section
            data-testid={`${testIdPrefix}-needs-you-section`}
            aria-label={needsYouTitle}
            className="flex flex-col gap-[2px]"
          >
            <div
              className={cn(
                'flex h-[24px] items-center gap-[6px] text-2xs font-medium text-muted-foreground',
                isExpanded ? 'pr-[10px] pl-[13px]' : 'justify-center px-0',
              )}
            >
              {isExpanded ? (
                <>
                  <span className="truncate">{needsYouTitle}</span>
                  <span
                    data-testid={`${testIdPrefix}-needs-you-count`}
                    className="font-semibold text-warning tabular-nums"
                  >
                    {sortedNeedsYou.length}
                  </span>
                </>
              ) : (
                <span
                  data-testid={`${testIdPrefix}-needs-you-count`}
                  className="inline-flex h-[20px] min-w-[20px] items-center justify-center rounded-full bg-warning-surface px-[6px] text-2xs font-semibold text-warning tabular-nums"
                >
                  {sortedNeedsYou.length}
                </span>
              )}
            </div>

            {visibleNeedsYou.map((item) => {
              const titleText = pick(item.title);
              const durationText = pick(item.waitingDuration);
              const botName = formatBotDisplayName(item.botName);
              return (
                <button
                  key={item.id}
                  type="button"
                  data-sidebar-focus-item="true"
                  data-testid={`${testIdPrefix}-needs-you-row-${item.id}`}
                  aria-label={
                    !isExpanded
                      ? `${titleText} ${botName} ${durationText}`
                      : undefined
                  }
                  onClick={() => onSelectNeedsYou?.(item)}
                  className={cn(
                    'ello-press-subtle flex w-full items-center gap-[10px] overflow-hidden rounded-[var(--radius-md)] py-[6px] pr-[10px] pl-[17px] text-left transition-colors duration-[120ms]',
                    item.active
                      ? 'bg-foreground/[0.085] text-foreground'
                      : 'text-foreground hover:bg-foreground/[0.05]',
                  )}
                >
                  <BotAvatar
                    botId={item.botId}
                    avatar={item.botAvatar}
                    name={botName}
                    size="sm"
                    className="size-[22px] shrink-0 rounded-[var(--radius-sm)]"
                  />
                  <span
                    aria-hidden={!isExpanded}
                    className={cn(
                      'min-w-0 flex-1 overflow-hidden transition-opacity duration-[160ms] ease-[var(--ease-out)]',
                      isExpanded
                        ? 'opacity-100'
                        : 'pointer-events-none opacity-0',
                    )}
                  >
                    <span className="block truncate text-xs leading-[17px] font-medium text-foreground">
                      {titleText}
                    </span>
                    <span className="flex items-center gap-[6px] text-2xs leading-[16px]">
                      <span className="truncate text-muted-foreground">
                        {botName}
                      </span>
                      <span className="shrink-0 font-medium text-warning tabular-nums">
                        {durationText}
                      </span>
                    </span>
                  </span>
                </button>
              );
            })}

            {hiddenNeedsYouCount > 0 ? (
              <button
                type="button"
                data-sidebar-focus-item="true"
                data-testid={`${testIdPrefix}-needs-you-more`}
                aria-label={
                  !isExpanded
                    ? pick({
                        zh: `还有 ${hiddenNeedsYouCount} 项待处理`,
                        en: `${hiddenNeedsYouCount} more items need you`,
                      })
                    : undefined
                }
                onClick={onViewAllNeedsYou}
                className={cn(
                  'ello-press-subtle flex h-[26px] w-full items-center rounded-[var(--radius-sm)] text-2xs font-medium text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.05] hover:text-foreground',
                  isExpanded ? 'pr-[10px] pl-[49px]' : 'justify-center px-0',
                )}
              >
                {isExpanded ? (
                  <span className="truncate">
                    {pick({
                      zh: `还有 ${hiddenNeedsYouCount} 项`,
                      en: `${hiddenNeedsYouCount} more`,
                    })}
                  </span>
                ) : (
                  <span className="text-2xs text-warning tabular-nums">
                    +{hiddenNeedsYouCount}
                  </span>
                )}
              </button>
            ) : null}
          </section>
        ) : null}

        {/* 3. Bots 区（标题右侧新建 Bot / 新建分组；支持未分组 + 可折叠分组） */}
        <section
          data-testid={`${testIdPrefix}-bots-section`}
          aria-label={botsTitle}
          className="flex flex-col gap-[2px]"
        >
          <div
            className={cn(
              'flex h-[24px] items-center text-2xs font-medium text-muted-foreground',
              isExpanded
                ? 'justify-between pr-[4px] pl-[13px]'
                : 'justify-center px-0',
            )}
          >
            {isExpanded ? (
              <>
                <span className="truncate">{botsTitle}</span>
                <span className="flex items-center gap-[2px]">
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <button
                        type="button"
                        data-testid={`${testIdPrefix}-create-bot`}
                        aria-label={createBotLabel}
                        onClick={onCreateBot}
                        className="ello-press inline-flex size-[22px] items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground transition-colors hover:bg-foreground/[0.05] hover:text-foreground"
                      >
                        <Plus aria-hidden="true" className="size-[13px]" />
                      </button>
                    </TooltipTrigger>
                    <TooltipContent side="bottom">
                      {createBotLabel}
                    </TooltipContent>
                  </Tooltip>
                  {createGroupSlot ?? (
                    <Tooltip>
                      <TooltipTrigger asChild>
                        <button
                          type="button"
                          data-testid={`${testIdPrefix}-create-group`}
                          aria-label={createGroupLabel}
                          onClick={onCreateGroup}
                          className="ello-press inline-flex size-[22px] items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground transition-colors hover:bg-foreground/[0.05] hover:text-foreground"
                        >
                          <FolderPlus
                            aria-hidden="true"
                            className="size-[13px]"
                          />
                        </button>
                      </TooltipTrigger>
                      <TooltipContent side="bottom">
                        {createGroupLabel}
                      </TooltipContent>
                    </Tooltip>
                  )}
                </span>
              </>
            ) : (
              <span
                aria-hidden="true"
                className="h-px w-[20px] rounded-full bg-foreground/[0.12]"
              />
            )}
          </div>

          {!hasAnyBots && isExpanded ? (
            <div
              data-testid={`${testIdPrefix}-bots-empty`}
              className="flex items-center justify-between gap-2 overflow-hidden rounded-[var(--radius-md)] px-[13px] py-[10px] text-xs whitespace-nowrap text-muted-foreground"
            >
              <span className="truncate whitespace-nowrap">
                {pick({ zh: '还没有 Bot', en: 'No bots yet' })}
              </span>
              {onCreateBot ? (
                <button
                  type="button"
                  onClick={onCreateBot}
                  className="ello-press shrink-0 rounded-[var(--radius-sm)] px-2 py-0.5 text-2xs font-medium whitespace-nowrap text-foreground hover:bg-foreground/[0.05]"
                >
                  {createBotLabel}
                </button>
              ) : null}
            </div>
          ) : null}

          {ungroupedBots.map(renderBotRow)}

          {groups.map((group) => {
            const groupName = pick(group.name);
            const isGroupCollapsed = Boolean(group.collapsed);
            const groupPending = countGroupPending(group);
            const previewBots = group.bots.slice(0, 3);
            const FolderIcon = isGroupCollapsed ? Folder : FolderOpen;

            return (
              <div
                key={group.id}
                data-testid={`${testIdPrefix}-bot-group-${group.id}`}
                data-collapsed={isGroupCollapsed ? 'true' : 'false'}
                className="flex flex-col gap-[1px]"
              >
                <button
                  type="button"
                  data-sidebar-focus-item="true"
                  data-testid={`${testIdPrefix}-bot-group-toggle-${group.id}`}
                  aria-expanded={!isGroupCollapsed}
                  aria-label={
                    !isExpanded
                      ? groupPending > 0
                        ? pick({
                            zh: `${groupName}，${groupPending} 项待处理`,
                            en: `${groupName}, ${groupPending} pending`,
                          })
                        : groupName
                      : undefined
                  }
                  onClick={() => onToggleGroup?.(group.id)}
                  className="ello-press-subtle group/folder relative flex h-[28px] w-full items-center gap-[8px] overflow-hidden rounded-[var(--radius-md)] pr-[8px] pl-[21px] text-left text-xs font-medium text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.05] hover:text-foreground"
                >
                  <span className="relative inline-flex size-[14px] shrink-0 items-center justify-center">
                    <FolderIcon
                      aria-hidden="true"
                      className="size-[14px] stroke-[1.8]"
                    />
                    {!isExpanded && isGroupCollapsed && groupPending > 0 ? (
                      <span
                        aria-hidden="true"
                        className="absolute -top-[2px] -right-[3px] size-[6px] rounded-full bg-warning-dot ring-2 ring-floor"
                      />
                    ) : null}
                  </span>

                  <span
                    aria-hidden={!isExpanded}
                    className={cn(
                      'flex min-w-0 flex-1 items-center gap-[6px] transition-opacity duration-[160ms] ease-[var(--ease-out)]',
                      isExpanded
                        ? 'opacity-100'
                        : 'pointer-events-none opacity-0',
                    )}
                  >
                    <span className="truncate">{groupName}</span>
                    <ChevronRight
                      aria-hidden="true"
                      className={cn(
                        'size-[12px] shrink-0 opacity-70 transition-transform duration-[150ms]',
                        !isGroupCollapsed && 'rotate-90',
                      )}
                    />
                    {/* 分组折叠态仍显成员缩略头像栈与待处理数 */}
                    {isGroupCollapsed ? (
                      <span
                        data-testid={`${testIdPrefix}-group-collapsed-meta-${group.id}`}
                        className="ml-auto flex shrink-0 items-center gap-[6px]"
                      >
                        {previewBots.length > 0 ? (
                          <span className="flex items-center -space-x-[4px]">
                            {previewBots.map((member) => (
                              <BotAvatar
                                key={member.id}
                                botId={member.id}
                                avatar={member.avatar}
                                name={formatBotDisplayName(member.name)}
                                size="2xs"
                                className="size-[16px] rounded-[var(--radius-xs)] ring-1 ring-floor"
                              />
                            ))}
                          </span>
                        ) : null}
                        {groupPending > 0 ? (
                          <span
                            data-testid={`${testIdPrefix}-group-pending-${group.id}`}
                            className="inline-flex h-[18px] min-w-[18px] items-center justify-center rounded-full bg-warning-surface px-[5px] text-2xs font-semibold text-warning tabular-nums"
                          >
                            {groupPending}
                          </span>
                        ) : null}
                      </span>
                    ) : null}
                  </span>
                </button>

                {!isGroupCollapsed ? group.bots.map(renderBotRow) : null}
              </div>
            );
          })}
        </section>
      </div>

      {/* 底部两行区：通用额度插槽 `quotaSlot` + 主机切换/免打扰/明暗/设置 */}
      <div
        data-testid={`${testIdPrefix}-sidebar-footer`}
        className="flex shrink-0 flex-col gap-[4px] border-t border-foreground/[0.08] px-[8px] pt-[8px] pb-[10px]"
      >
        {renderedQuota ? (
          <div data-testid={`${testIdPrefix}-sidebar-quota-slot`}>
            {renderedQuota}
          </div>
        ) : null}

        <div
          className={cn(
            'flex h-[32px] items-center gap-[4px]',
            !isExpanded && 'justify-center',
          )}
        >
          {renderedHost ?? (
            <Tooltip>
              <TooltipTrigger asChild>
                <button
                  type="button"
                  data-testid={`${testIdPrefix}-host-switcher`}
                  aria-label={
                    !isExpanded ? `${hostLabel} (${hostStatusText})` : undefined
                  }
                  aria-haspopup="menu"
                  aria-expanded={hostMenuOpen}
                  onClick={onOpenHostSwitcher}
                  className={cn(
                    'ello-press-subtle flex items-center rounded-[var(--radius-sm)] text-xs font-medium text-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.05]',
                    isExpanded
                      ? 'h-[30px] min-w-0 flex-1 gap-[7px] px-[8px]'
                      : 'size-[32px] shrink-0 justify-center p-0',
                  )}
                >
                  <span
                    aria-hidden="true"
                    className={cn(
                      'size-[7px] shrink-0 rounded-full',
                      hostDotClass(hostStatus),
                    )}
                  />
                  {isExpanded ? (
                    <>
                      <span className="min-w-0 flex-1 truncate text-left">
                        {hostLabel}
                        <span className="sr-only"> ({hostStatusText})</span>
                      </span>
                      <ChevronsUpDown
                        aria-hidden="true"
                        className="size-[12px] shrink-0 text-muted-foreground"
                      />
                    </>
                  ) : null}
                </button>
              </TooltipTrigger>
              <TooltipContent side="top">
                {hostLabel} · {hostStatusText}
              </TooltipContent>
            </Tooltip>
          )}

          {isExpanded ? (
            <div className="flex shrink-0 items-center gap-[1px]">
              <Tooltip>
                <TooltipTrigger asChild>
                  <button
                    type="button"
                    data-testid={`${testIdPrefix}-toggle-dnd`}
                    aria-label={dndLabel}
                    aria-pressed={dndEnabled}
                    onClick={onToggleDnd}
                    className={cn(
                      'ello-press inline-flex size-[28px] items-center justify-center rounded-[var(--radius-sm)] transition-colors duration-[120ms]',
                      dndEnabled
                        ? 'bg-foreground/[0.085] text-foreground'
                        : 'text-muted-foreground hover:bg-foreground/[0.05] hover:text-foreground',
                    )}
                  >
                    {dndEnabled ? (
                      <BellOff aria-hidden="true" className="size-[14px]" />
                    ) : (
                      <Bell aria-hidden="true" className="size-[14px]" />
                    )}
                  </button>
                </TooltipTrigger>
                <TooltipContent side="top">{dndLabel}</TooltipContent>
              </Tooltip>

              <Tooltip>
                <TooltipTrigger asChild>
                  <button
                    type="button"
                    data-testid={`${testIdPrefix}-toggle-theme`}
                    aria-label={themeLabel}
                    onClick={onToggleTheme}
                    className="ello-press inline-flex size-[28px] items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.05] hover:text-foreground"
                  >
                    {themeMode === 'dark' ? (
                      <Moon aria-hidden="true" className="size-[14px]" />
                    ) : (
                      <Sun aria-hidden="true" className="size-[14px]" />
                    )}
                  </button>
                </TooltipTrigger>
                <TooltipContent side="top">{themeLabel}</TooltipContent>
              </Tooltip>

              <Tooltip>
                <TooltipTrigger asChild>
                  <button
                    type="button"
                    data-testid={`${testIdPrefix}-open-settings`}
                    aria-label={settingsLabel}
                    onClick={onOpenSettings}
                    className="ello-press inline-flex size-[28px] items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.05] hover:text-foreground"
                  >
                    <Settings aria-hidden="true" className="size-[14px]" />
                  </button>
                </TooltipTrigger>
                <TooltipContent side="top">{settingsLabel}</TooltipContent>
              </Tooltip>
            </div>
          ) : null}
        </div>
      </div>
    </aside>
  );
}
