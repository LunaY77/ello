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
  Monitor,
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
  type CSSProperties,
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
  SIDEBAR_HOVER_CLOSE_DELAY_MS,
  SIDEBAR_HOVER_OPEN_DELAY_MS,
  SIDEBAR_TRANSITION_MS,
  sortNeedsYouItems,
  type AppSidebarProps,
  type SidebarBot,
  type SidebarBotSession,
  type SidebarBotStatus,
  type SidebarNavItemId,
  type SidebarVisualState,
  type ThemeMode,
} from './chrome-types';
import { ToggleSidebarButton } from './ToggleSidebarButton';

import { BotAvatar, getAvatarHueSync } from '@/components/bot-avatar';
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

function resolveBotAccentHue(bot: SidebarBot): number {
  if (typeof bot.botHue === 'number' && Number.isFinite(bot.botHue)) {
    return ((Math.round(bot.botHue) % 360) + 360) % 360;
  }
  return getAvatarHueSync(bot.avatar, bot.id)?.hue ?? 260;
}

function isBotRunning(bot: SidebarBot): boolean {
  return (
    (typeof bot.activeRunCount === 'number' && bot.activeRunCount > 0) ||
    bot.status === 'running'
  );
}

function resolveBotPendingCount(bot: SidebarBot): number {
  if (typeof bot.pendingCount === 'number' && bot.pendingCount > 0) {
    return bot.pendingCount;
  }
  return bot.status === 'needs_you' ? 1 : 0;
}

function hasBotUnread(bot: SidebarBot): boolean {
  return (
    (bot.unread ?? false) ||
    (typeof bot.unreadCount === 'number' && bot.unreadCount > 0)
  );
}

function hasSessionUnread(session: SidebarBotSession): boolean {
  return (
    (session.unread ?? false) ||
    (typeof session.unreadCount === 'number' && session.unreadCount > 0)
  );
}

function resolveSessionSemanticDot(
  session: SidebarBotSession,
): 'amber' | 'blue' | null {
  if (session.status === 'needs_you') return 'amber';
  if (hasSessionUnread(session)) return 'blue';
  return null;
}

function ThemeModeIcon({
  mode,
  className,
}: {
  mode: ThemeMode;
  className?: string;
}) {
  if (mode === 'light') {
    return <Sun aria-hidden="true" className={className} />;
  }
  if (mode === 'dark') {
    return <Moon aria-hidden="true" className={className} />;
  }
  return <Monitor aria-hidden="true" className={className} />;
}

/**
 * 桌面左侧栏（固定展开 `260px` ↔ 收起 `56px` 紧凑窄轨 + `left: 64px` 独立悬浮卡片）：
 * - 彻底废除推挤式 `hoverPeek`：收起态窄轨 DOM 占位恒定 `56px`，悬停窄轨满 `90ms` 后在右侧 `8px` 呼吸缝外
 *   以 `position: fixed; left: 64px; z-index: var(--z-floating-rail)` 纯淡入淡出（`130ms opacity`）弹出 `260px` 独立圆角卡片，
 *   右侧主工作区横向位移严格为 `0px`，并在 `56px–68px` 铺设 `12px` 透明悬停桥接热区防止斜移断触；
 * - 展开态顶部「等你拍板」收敛为 `36px` 单行启动条（`● 等你拍板 N 项 · [一叠 ⌘⇧D]`），消除与首页聚光灯的逐字复读；
 * - 子会话行彻底移除未读数字气泡，统一改用 `6px` 语义圆点（待拍板琥珀点 / 普通未读静冷蓝点 / 已读无点）；
 * - 侧栏激活行配 `2px` Bot 专属色竖轨、运行中头像配 `1.5px` 专属色细环，底栏配一键 Light/Dark/System 主题切换。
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
  onViewAllNeedsYou,
  onOpenDeck,
  ungroupedBots = [],
  groups = [],
  activeBotId = null,
  onSelectBot,
  onCreateBotSession,
  onOpenBotProfile,
  onSelectSession,
  collapsedBotIds,
  onToggleBotCollapsed,
  onToggleGroup,
  onCreateBot,
  onCreateGroup,
  quotaSlot,
  host,
  onOpenHostSwitcher,
  hostMenuOpen = false,
  hostSlot,
  dndEnabled = false,
  onToggleDnd,
  themeMode = 'dark',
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
  const deckShortcut = mac ? '⌘⇧D' : 'Ctrl+Shift+D';
  const pinShortcut = mac ? '⌘B' : 'Ctrl+B';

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

  const allBotsOrdered = useMemo(() => {
    const list: SidebarBot[] = [...ungroupedBots];
    for (const group of groups) {
      for (const bot of group.bots) {
        list.push(bot);
      }
    }
    return list;
  }, [groups, ungroupedBots]);

  const [focusedFloatingBotId, setFocusedFloatingBotId] = useState<
    string | null
  >(() => activeBotId ?? allBotsOrdered[0]?.id ?? null);

  const resolvedFocusedFloatingBotId = useMemo(() => {
    if (
      focusedFloatingBotId &&
      allBotsOrdered.some((b) => b.id === focusedFloatingBotId)
    ) {
      return focusedFloatingBotId;
    }
    if (activeBotId && allBotsOrdered.some((b) => b.id === activeBotId)) {
      return activeBotId;
    }
    return allBotsOrdered[0]?.id ?? null;
  }, [activeBotId, allBotsOrdered, focusedFloatingBotId]);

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
  // 展开态仅在 pinned === true 时占 260px；收起态无论独立悬浮卡是否打开均严格保持 56px 窄轨占位。
  const isExpanded = pinned;
  const floatingOpen = !pinned && hoverPeek;

  const sidebarRef = useRef<HTMLElement | null>(null);
  const floatingCardRef = useRef<HTMLDivElement | null>(null);
  const floatingScrollRef = useRef<HTMLDivElement | null>(null);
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
  const prevVisualStateRef = useRef(visualState);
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

  const containsSurfaceNode = useCallback((node: Node | null): boolean => {
    if (!node) return false;
    return Boolean(
      sidebarRef.current?.contains(node) ||
      floatingCardRef.current?.contains(node),
    );
  }, []);

  /** 判断当前是否存在任何锁展守卫（外部锁定、主机菜单打开、键盘焦点/输入控件聚焦、子菜单展开或正在拖拽）。 */
  const hasActiveCollapseGuard = useCallback((): boolean => {
    if (lockExpanded || hostMenuOpen || draggingRef.current) {
      return true;
    }
    if (focusWithinRef.current) {
      return true;
    }
    const activeEl =
      typeof document !== 'undefined' ? document.activeElement : null;
    if (activeEl instanceof HTMLElement && containsSurfaceNode(activeEl)) {
      if (isEditableControl(activeEl)) {
        return true;
      }
    }
    const roots = [sidebarRef.current, floatingCardRef.current];
    for (const root of roots) {
      if (
        root?.querySelector(
          '[aria-expanded="true"][aria-haspopup], [data-state="open"][data-slot="popover-trigger"]',
        ) !== null &&
        root !== null
      ) {
        return true;
      }
    }
    return false;
  }, [containsSurfaceNode, hostMenuOpen, lockExpanded]);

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

  // 视觉状态切换（固定展开切换 / 独立悬浮卡淡入淡出）时成对通知外部冻结帧钩子。
  useEffect(() => {
    if (prevVisualStateRef.current === visualState) return;
    prevVisualStateRef.current = visualState;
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
    }, SIDEBAR_TRANSITION_MS + 60);
  }, [releaseAnimation, visualState]);

  // 外部守卫（lockExpanded / hostMenuOpen）释放时，若指针已离开且未固定则延时收回悬浮卡片。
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

  // 触屏点击侧栏与悬浮卡外部时收回独立悬浮卡片。
  useEffect(() => {
    if (!hoverPeek || pinned) return;
    const handleDocumentPointerDown = (event: PointerEvent) => {
      if (event.target instanceof Node && containsSurfaceNode(event.target)) {
        return;
      }
      if (hasActiveCollapseGuard()) return;
      pointerInsideRef.current = false;
      clearTimers();
      setHoverPeek(false);
    };
    document.addEventListener('pointerdown', handleDocumentPointerDown);
    return () => {
      document.removeEventListener('pointerdown', handleDocumentPointerDown);
    };
  }, [
    clearTimers,
    containsSurfaceNode,
    hasActiveCollapseGuard,
    hoverPeek,
    pinned,
    setHoverPeek,
  ]);

  // 组件卸载时彻底清理所有定时器并成对释放进行中的冻结帧，杜绝泄漏。
  useEffect(
    () => () => {
      clearTimers();
      releaseAnimation();
    },
    [clearTimers, releaseAnimation],
  );

  const handleSurfacePointerEnter = useCallback(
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

  const handleSurfacePointerLeave = useCallback(
    (event: ReactPointerEvent<HTMLElement>) => {
      if (event.pointerType === 'touch') return;
      const related = event.relatedTarget;
      if (related instanceof Node && containsSurfaceNode(related)) {
        return;
      }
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
    [containsSurfaceNode, hoverPeek, pinned, scheduleClose],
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
      if (nextFocused instanceof Node && containsSurfaceNode(nextFocused)) {
        return;
      }
      focusWithinRef.current = false;
      if (!pinned && hoverPeek && !pointerInsideRef.current) {
        scheduleClose();
      }
    },
    [containsSurfaceNode, hoverPeek, pinned, scheduleClose],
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
      const container = floatingCardRef.current?.contains(target)
        ? floatingScrollRef.current
        : scrollBodyRef.current;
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

  const handleFocusBotFromRail = useCallback((botId: string) => {
    setFocusedFloatingBotId(botId);
    const scroller = floatingScrollRef.current;
    if (!scroller) return;
    const candidates = scroller.querySelectorAll<HTMLElement>(
      '[data-floating-bot-id]',
    );
    for (const candidate of candidates) {
      if (candidate.dataset.floatingBotId === botId) {
        if (typeof candidate.scrollIntoView === 'function') {
          candidate.scrollIntoView({ block: 'nearest' });
        }
        break;
      }
    }
  }, []);

  const handleOpenDeckAction = useCallback(() => {
    if (!pinned && hoverPeek) {
      setHoverPeek(false);
    }
    if (onOpenDeck) {
      onOpenDeck();
      return;
    }
    onViewAllNeedsYou?.();
  }, [hoverPeek, onOpenDeck, onViewAllNeedsYou, pinned, setHoverPeek]);

  const sortedNeedsYou = useMemo(
    () => sortNeedsYouItems(needsYouItems),
    [needsYouItems],
  );
  const pendingCount = sortedNeedsYou.length;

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
        label: pick({ zh: '全局舞台', en: 'Stage' }),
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
          return pick({ zh: '等你拍板', en: 'Needs you' });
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

  const newTopicLabel = pick({ zh: '新建并行话题', en: 'New parallel topic' });
  const botProfileLabel = pick({
    zh: 'Bot 档案、记忆与技能',
    en: 'Bot profile, memory & skills',
  });
  const themeLabel =
    themeMode === 'light'
      ? pick({ zh: '切换主题（当前浅色）', en: 'Switch theme (Light)' })
      : themeMode === 'dark'
        ? pick({ zh: '切换主题（当前深色）', en: 'Switch theme (Dark)' })
        : pick({
            zh: '切换主题（跟随系统）',
            en: 'Switch theme (System)',
          });

  const renderExpandedBotRow = (bot: SidebarBot) => {
    const cleanName = formatBotDisplayName(bot.name);
    const status = bot.status ?? 'idle';
    const dotTone = statusDotClass(status);
    const isActiveBot = activeBotId === bot.id;
    const running = isBotRunning(bot);
    const botPendingCount = resolveBotPendingCount(bot);
    const botUnread = hasBotUnread(bot);
    const accentStyle = {
      '--bot-accent-hue': String(resolveBotAccentHue(bot)),
    } as CSSProperties;

    const activeSessions = bot.activeSessions ?? [];
    const overflowCount = Math.max(0, bot.overflowCount ?? 0);
    const hasLiveSessions = activeSessions.length > 0;
    const totalLiveCount = Math.max(
      activeSessions.length + overflowCount,
      bot.totalLiveSessionCount ?? 0,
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
    const isTreeExpanded = hasLiveSessions && !isBotCollapsed;
    const highlightParentRow =
      isActiveBot && !(isTreeExpanded && hasActiveChildSession);
    const showCollapsedIndicator = !isTreeExpanded;

    return (
      <div key={bot.id} className="flex flex-col gap-[1px]" style={accentStyle}>
        <div
          data-testid={`${testIdPrefix}-bot-shell-${bot.id}`}
          data-bot-collapsed={
            hasLiveSessions && isBotCollapsed ? 'true' : 'false'
          }
          className={cn(
            'group/bot relative flex h-[34px] items-center rounded-[var(--r-sm)] transition-colors duration-[120ms]',
            highlightParentRow
              ? 'bg-accent text-foreground'
              : 'text-foreground hover:bg-accent-subtle',
          )}
        >
          {/* 激活行左侧 2px Bot 专属色竖轨 */}
          {isActiveBot ? (
            <span
              aria-hidden="true"
              data-testid={`${testIdPrefix}-bot-accent-${bot.id}`}
              className="pointer-events-none absolute top-[7px] bottom-[7px] left-0 w-[2px] rounded-full bg-[var(--bot-accent)]"
            />
          ) : null}

          <button
            type="button"
            data-sidebar-focus-item="true"
            data-testid={`${testIdPrefix}-bot-row-${bot.id}`}
            data-bot-id={bot.id}
            data-unread={botUnread ? 'true' : 'false'}
            aria-current={highlightParentRow ? 'page' : undefined}
            onClick={() => onSelectBot?.(bot)}
            className="ello-press-subtle flex min-w-0 flex-1 items-center gap-[8px] overflow-hidden rounded-[var(--r-sm)] py-[4px] pr-[4px] pl-[8px] text-left"
          >
            <span
              data-slot={`${testIdPrefix}-bot-avatar-box`}
              data-running-ring={running ? 'true' : 'false'}
              className={cn(
                'relative inline-flex size-[22px] shrink-0 items-center justify-center rounded-full',
                running && 'ring-[1.5px] ring-[var(--bot-accent)]',
              )}
            >
              <BotAvatar
                botId={bot.id}
                avatar={bot.avatar}
                name={cleanName}
                size="sm"
                className="size-[22px] rounded-full"
              />
              {dotTone ? (
                <>
                  <span
                    aria-hidden="true"
                    className={cn(
                      'pointer-events-none absolute -right-[1px] -bottom-[1px] box-content size-[6px] rounded-full border border-sidebar',
                      dotTone,
                    )}
                  />
                  <span className="sr-only">{renderStatusText(status)}</span>
                </>
              ) : null}
            </span>

            <span
              className={cn(
                'min-w-0 flex-1 truncate text-sm leading-[18px]',
                isActiveBot || botPendingCount > 0 || botUnread
                  ? 'font-semibold text-foreground'
                  : 'font-medium text-foreground',
              )}
            >
              {cleanName}
            </span>

            {showCollapsedIndicator && botPendingCount > 0 ? (
              <span
                data-testid={`${testIdPrefix}-bot-pending-${bot.id}`}
                className="inline-flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-full bg-warning-pill-bg px-[5px] text-2xs leading-none font-semibold text-warning tabular-nums"
              >
                {botPendingCount}
              </span>
            ) : null}

            {showCollapsedIndicator && botPendingCount === 0 && botUnread ? (
              <span
                aria-hidden="true"
                data-testid={`${testIdPrefix}-bot-unread-dot-${bot.id}`}
                className="size-[6px] shrink-0 rounded-full bg-running"
              />
            ) : null}
          </button>

          {/* Hover / 激活右侧直觉微钮：+（新建并行话题）与 ⚙（Bot 档案与配置） */}
          <span
            className={cn(
              'mr-[4px] flex shrink-0 items-center gap-[2px] transition-opacity duration-[120ms]',
              highlightParentRow
                ? 'opacity-100'
                : 'opacity-0 group-focus-within/bot:opacity-100 group-hover/bot:opacity-100',
            )}
          >
            <Tooltip>
              <TooltipTrigger asChild>
                <button
                  type="button"
                  data-testid={`${testIdPrefix}-bot-new-session-${bot.id}`}
                  aria-label={`${newTopicLabel} · ${cleanName}`}
                  onClick={(event) => {
                    event.stopPropagation();
                    (onCreateBotSession ?? onSelectBot)?.(bot);
                  }}
                  className="ello-press inline-flex size-[22px] items-center justify-center rounded-[var(--r-sm)] text-muted-foreground transition-colors duration-[120ms] hover:bg-muted hover:text-foreground"
                >
                  <Plus aria-hidden="true" className="size-[12px]" />
                </button>
              </TooltipTrigger>
              <TooltipContent side="top">{newTopicLabel}</TooltipContent>
            </Tooltip>

            <Tooltip>
              <TooltipTrigger asChild>
                <button
                  type="button"
                  data-testid={`${testIdPrefix}-bot-profile-${bot.id}`}
                  aria-label={`${botProfileLabel} · ${cleanName}`}
                  onClick={(event) => {
                    event.stopPropagation();
                    onOpenBotProfile?.(bot);
                  }}
                  className="ello-press inline-flex size-[22px] items-center justify-center rounded-[var(--r-sm)] text-muted-foreground transition-colors duration-[120ms] hover:bg-muted hover:text-foreground"
                >
                  <Settings aria-hidden="true" className="size-[12px]" />
                </button>
              </TooltipTrigger>
              <TooltipContent side="top">{botProfileLabel}</TooltipContent>
            </Tooltip>

            {hasLiveSessions ? (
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
                onClick={(event) => {
                  event.stopPropagation();
                  handleToggleBotCollapsed(bot.id);
                }}
                className="ello-press inline-flex size-[22px] items-center justify-center rounded-[var(--r-sm)] text-muted-foreground transition-colors duration-[120ms] hover:bg-muted hover:text-foreground"
              >
                <ChevronRight
                  aria-hidden="true"
                  className={cn(
                    'size-[12px] transition-transform duration-[150ms] ease-[var(--ease-out)]',
                    !isBotCollapsed && 'rotate-90',
                  )}
                />
              </button>
            ) : null}
          </span>
        </div>

        {isTreeExpanded ? (
          <div
            data-testid={`${testIdPrefix}-bot-sessions-${bot.id}`}
            className="flex flex-col gap-[1px] pt-[1px] pb-[3px]"
          >
            {activeSessions.map((session) => {
              const sessionTitle = pick(session.title);
              const semanticDot = resolveSessionSemanticDot(session);
              const delegatedFrom = session.delegatedFromBotName
                ? formatBotDisplayName(session.delegatedFromBotName)
                : null;
              return (
                <button
                  key={session.id}
                  type="button"
                  data-sidebar-focus-item="true"
                  data-testid={`${testIdPrefix}-bot-session-${session.id}`}
                  aria-current={session.active ? 'page' : undefined}
                  onClick={() => onSelectSession?.(session, bot)}
                  className={cn(
                    'ello-press-subtle flex h-[28px] w-full items-center gap-[7px] overflow-hidden rounded-[var(--r-sm)] pr-[8px] pl-[32px] text-left text-xs transition-colors duration-[120ms]',
                    session.active
                      ? 'bg-accent font-medium text-foreground'
                      : 'text-muted-foreground hover:bg-accent-subtle hover:text-foreground',
                  )}
                >
                  {delegatedFrom ? (
                    <CornerDownRight
                      aria-hidden="true"
                      className="size-[11px] shrink-0 text-muted-foreground"
                    />
                  ) : null}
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
                  {semanticDot ? (
                    <span
                      aria-hidden="true"
                      data-testid={`${testIdPrefix}-bot-session-dot-${session.id}`}
                      data-dot-tone={semanticDot}
                      className={cn(
                        'size-[6px] shrink-0 rounded-full',
                        semanticDot === 'amber'
                          ? 'bg-warning-dot'
                          : 'bg-running',
                      )}
                    />
                  ) : null}
                </button>
              );
            })}
            {overflowCount > 0 ? (
              <button
                type="button"
                data-sidebar-focus-item="true"
                data-testid={`${testIdPrefix}-bot-sessions-more-${bot.id}`}
                onClick={() => onOpenBotProfile?.(bot)}
                className="ello-press-subtle flex h-[25px] w-full items-center justify-between gap-[6px] rounded-[var(--r-sm)] pr-[8px] pl-[32px] text-left text-2xs font-medium text-muted-foreground transition-colors duration-[120ms] hover:bg-accent-subtle hover:text-foreground"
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

  /** 独立悬浮卡片内的 Bot 与活跃子会话渲染（全员头像严格 opacity: 1，绝不洗白非悬停行）。 */
  const renderFloatingBotBlock = (bot: SidebarBot) => {
    const cleanName = formatBotDisplayName(bot.name);
    const status = bot.status ?? 'idle';
    const dotTone = statusDotClass(status);
    const isFocused = resolvedFocusedFloatingBotId === bot.id;
    const running = isBotRunning(bot);
    const botPendingCount = resolveBotPendingCount(bot);
    const botUnread = hasBotUnread(bot);
    const activeSessions = bot.activeSessions ?? [];
    const accentStyle = {
      '--bot-accent-hue': String(resolveBotAccentHue(bot)),
    } as CSSProperties;

    return (
      <div
        key={bot.id}
        data-floating-bot-id={bot.id}
        data-testid={`${testIdPrefix}-floating-bot-${bot.id}`}
        className="flex flex-col gap-[1px]"
        style={accentStyle}
      >
        <div
          onPointerEnter={() => {
            setFocusedFloatingBotId(bot.id);
          }}
          onFocus={() => {
            setFocusedFloatingBotId(bot.id);
          }}
          className={cn(
            'group/fbot relative flex h-[34px] items-center rounded-[var(--r-sm)] transition-colors duration-[120ms]',
            isFocused
              ? 'bg-accent text-foreground'
              : 'text-muted-foreground hover:bg-accent-subtle hover:text-foreground',
          )}
        >
          {isFocused ? (
            <span
              aria-hidden="true"
              className="pointer-events-none absolute top-[7px] bottom-[7px] left-0 w-[2px] rounded-full bg-[var(--bot-accent)]"
            />
          ) : null}

          <button
            type="button"
            data-sidebar-focus-item="true"
            data-testid={`${testIdPrefix}-floating-bot-btn-${bot.id}`}
            onClick={() => {
              setHoverPeek(false);
              onSelectBot?.(bot);
            }}
            className="ello-press-subtle flex min-w-0 flex-1 items-center gap-[8px] overflow-hidden rounded-[var(--r-sm)] py-[4px] pr-[4px] pl-[8px] text-left"
          >
            <span
              data-slot={`${testIdPrefix}-floating-avatar-box`}
              data-running-ring={running ? 'true' : 'false'}
              className={cn(
                'relative inline-flex size-[22px] shrink-0 items-center justify-center rounded-full',
                running && 'ring-[1.5px] ring-[var(--bot-accent)]',
              )}
            >
              <BotAvatar
                botId={bot.id}
                avatar={bot.avatar}
                name={cleanName}
                size="sm"
                className="size-[22px] rounded-full"
              />
              {dotTone ? (
                <span
                  aria-hidden="true"
                  className={cn(
                    'pointer-events-none absolute -right-[1px] -bottom-[1px] box-content size-[6px] rounded-full border border-popover',
                    dotTone,
                  )}
                />
              ) : null}
            </span>

            <span
              className={cn(
                'min-w-0 flex-1 truncate text-sm leading-[18px]',
                isFocused
                  ? 'font-semibold text-foreground'
                  : 'font-medium text-muted-foreground group-hover/fbot:font-semibold group-hover/fbot:text-foreground',
              )}
            >
              {cleanName}
            </span>

            {!isFocused &&
            activeSessions.length === 0 &&
            botPendingCount > 0 ? (
              <span className="inline-flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-full bg-warning-pill-bg px-[5px] text-2xs leading-none font-semibold text-warning tabular-nums">
                {botPendingCount}
              </span>
            ) : null}

            {!isFocused &&
            activeSessions.length === 0 &&
            botPendingCount === 0 &&
            botUnread ? (
              <span
                aria-hidden="true"
                className="size-[6px] shrink-0 rounded-full bg-running"
              />
            ) : null}
          </button>

          {isFocused ? (
            <span className="mr-[4px] flex shrink-0 items-center gap-[2px]">
              <button
                type="button"
                data-testid={`${testIdPrefix}-floating-bot-new-${bot.id}`}
                aria-label={`${newTopicLabel} · ${cleanName}`}
                title={newTopicLabel}
                onClick={(event) => {
                  event.stopPropagation();
                  setHoverPeek(false);
                  (onCreateBotSession ?? onSelectBot)?.(bot);
                }}
                className="ello-press inline-flex size-[22px] items-center justify-center rounded-[var(--r-sm)] text-muted-foreground transition-colors duration-[120ms] hover:bg-muted hover:text-foreground"
              >
                <Plus aria-hidden="true" className="size-[12px]" />
              </button>
              <button
                type="button"
                data-testid={`${testIdPrefix}-floating-bot-profile-${bot.id}`}
                aria-label={`${botProfileLabel} · ${cleanName}`}
                title={botProfileLabel}
                onClick={(event) => {
                  event.stopPropagation();
                  setHoverPeek(false);
                  onOpenBotProfile?.(bot);
                }}
                className="ello-press inline-flex size-[22px] items-center justify-center rounded-[var(--r-sm)] text-muted-foreground transition-colors duration-[120ms] hover:bg-muted hover:text-foreground"
              >
                <Settings aria-hidden="true" className="size-[12px]" />
              </button>
            </span>
          ) : null}
        </div>

        {activeSessions.length > 0 ? (
          <div className="flex flex-col gap-[1px] pb-[2px]">
            {activeSessions.map((session) => {
              const sessionTitle = pick(session.title);
              const semanticDot = resolveSessionSemanticDot(session);
              return (
                <button
                  key={session.id}
                  type="button"
                  data-sidebar-focus-item="true"
                  data-testid={`${testIdPrefix}-floating-session-${session.id}`}
                  onClick={() => {
                    setHoverPeek(false);
                    onSelectSession?.(session, bot);
                  }}
                  className={cn(
                    'ello-press-subtle flex h-[28px] w-full items-center gap-[7px] overflow-hidden rounded-[var(--r-sm)] pr-[8px] pl-[34px] text-left text-xs transition-colors duration-[120ms]',
                    session.active
                      ? 'bg-accent-subtle font-medium text-foreground'
                      : 'text-muted-foreground hover:bg-accent-subtle hover:text-foreground',
                  )}
                >
                  <span className="min-w-0 flex-1 truncate">
                    {sessionTitle}
                  </span>
                  {semanticDot ? (
                    <span
                      aria-hidden="true"
                      data-dot-tone={semanticDot}
                      className={cn(
                        'size-[6px] shrink-0 rounded-full',
                        semanticDot === 'amber'
                          ? 'bg-warning-dot'
                          : 'bg-running',
                      )}
                    />
                  ) : null}
                </button>
              );
            })}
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
    : pick({ zh: '本机服务', en: 'Local service' });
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
  const settingsLabel = pick({ zh: '设置', en: 'Settings' });
  const createBotLabel = pick({ zh: '新建 Bot', en: 'New Bot' });
  const needsYouTitle = pick({ zh: '等你拍板', en: 'Needs you' });
  const botsTitle = pick({ zh: 'Bots', en: 'Bots' });
  const sidebarAriaLabel =
    ariaLabel ?? pick({ zh: '工作区侧栏', en: 'Workspace sidebar' });

  const hasAnyBots = allBotsOrdered.length > 0;
  const floatingSummary =
    groups.length > 0
      ? pick({
          zh: `共 ${allBotsOrdered.length} 位专家 · ${groups.length} 分组`,
          en: `${allBotsOrdered.length} bots · ${groups.length} groups`,
        })
      : pick({
          zh: `共 ${allBotsOrdered.length} 位专家`,
          en: `${allBotsOrdered.length} bots`,
        });

  return (
    <>
      <aside
        ref={sidebarRef}
        data-landmark="sidebar"
        data-testid={`${testIdPrefix}-sidebar`}
        data-visual-state={visualState}
        data-mac-traffic-lights={hasMacTrafficLights ? 'true' : 'false'}
        aria-label={sidebarAriaLabel}
        onPointerEnter={handleSurfacePointerEnter}
        onPointerLeave={handleSurfacePointerLeave}
        onPointerDownCapture={handlePointerDownCapture}
        onPointerUpCapture={handlePointerUpCapture}
        onFocusCapture={handleFocusCapture}
        onBlurCapture={handleBlurCapture}
        onDragStartCapture={handleDragStartCapture}
        onDragEndCapture={handleDragEndCapture}
        onKeyDown={handleKeyDown}
        className={cn(
          'relative z-[var(--z-sidebar)] flex h-full shrink-0 flex-col overflow-hidden border-r border-border-subtle bg-sidebar select-none',
          isExpanded
            ? 'w-[260px] max-w-[260px] min-w-[260px]'
            : 'w-[56px] max-w-[56px] min-w-[56px] items-center',
          className,
        )}
      >
        {/* 顶部 44px 拖拽与红绿灯安全区：固定展开态最右放 Toggle Sidebar；收起态 56px 窄轨由 TopBar 承接唯一 Toggle 按钮 */}
        <div
          data-testid={`${testIdPrefix}-sidebar-top`}
          className={cn(
            'app-drag-region flex h-[44px] shrink-0 items-center',
            isExpanded
              ? 'w-full justify-end pr-[10px] pl-[72px]'
              : 'w-[56px] justify-center px-0',
          )}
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

        {isExpanded ? (
          /* ======================== 260px 展开态主导航 ======================== */
          <div
            ref={scrollBodyRef}
            className="flex min-h-0 flex-1 flex-col gap-[8px] overflow-x-hidden overflow-y-auto px-[8px] pt-[2px] pb-[10px]"
          >
            {/* 1. 全局快捷导航 */}
            <nav
              aria-label={pick({ zh: '全局导航', en: 'Global navigation' })}
              className="flex flex-col gap-[2px]"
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
                    aria-keyshortcuts={
                      item.id === 'search'
                        ? mac
                          ? 'Meta+K'
                          : 'Control+K'
                        : undefined
                    }
                    onClick={() => onSelectNav?.(item.id)}
                    className={cn(
                      'ello-press-subtle flex h-[32px] w-full items-center gap-[9px] overflow-hidden rounded-[var(--r-sm)] px-[8px] text-sm whitespace-nowrap transition-colors duration-[120ms]',
                      isActive
                        ? 'bg-accent font-medium text-foreground'
                        : 'text-muted-foreground hover:bg-accent-subtle hover:text-foreground',
                    )}
                  >
                    <Icon
                      aria-hidden="true"
                      className="size-[15px] shrink-0 stroke-[1.8]"
                    />
                    <span className="min-w-0 flex-1 truncate text-left">
                      {item.label}
                    </span>
                    {item.shortcut ? (
                      <Kbd aria-hidden="true" className="ml-auto shrink-0">
                        {item.shortcut}
                      </Kbd>
                    ) : null}
                    {item.id === 'tasks' && pendingCount > 0 ? (
                      <span
                        data-testid={`${testIdPrefix}-stage-pending-badge`}
                        className="inline-flex h-[20px] min-w-[20px] shrink-0 items-center justify-center rounded-full bg-warning-pill-bg px-[7px] text-xs leading-none font-semibold text-warning tabular-nums"
                      >
                        {pendingCount}
                      </span>
                    ) : null}
                  </button>
                );
              })}
            </nav>

            {/* 2. 单行「等你拍板」启动条（36px，点击直接打开全局一叠 LiveDeckOverlay，零多行复读） */}
            {pendingCount > 0 ? (
              <section
                data-testid={`${testIdPrefix}-needs-you-section`}
                aria-label={needsYouTitle}
              >
                <button
                  type="button"
                  data-sidebar-focus-item="true"
                  data-testid={`${testIdPrefix}-attn-launcher`}
                  onClick={handleOpenDeckAction}
                  className="ello-press-subtle flex h-[36px] w-full items-center justify-between gap-[8px] rounded-[var(--r-sm)] border border-border bg-card px-[10px] pr-[8px] text-left transition-colors duration-[120ms] hover:border-input hover:bg-accent-subtle"
                >
                  <span className="flex min-w-0 items-center gap-[7px] text-sm font-medium text-foreground">
                    <span
                      aria-hidden="true"
                      className="size-[7px] shrink-0 rounded-full bg-warning-dot"
                    />
                    <span className="truncate">{needsYouTitle}</span>
                    <span
                      data-testid={`${testIdPrefix}-needs-you-count`}
                      className="inline-flex h-[20px] min-w-[20px] shrink-0 items-center justify-center rounded-full bg-warning-pill-bg px-[7px] text-xs leading-none font-semibold text-warning tabular-nums"
                    >
                      {pick({
                        zh: `${pendingCount} 项`,
                        en: String(pendingCount),
                      })}
                    </span>
                  </span>
                  <span className="inline-flex h-[22px] shrink-0 items-center rounded-[var(--r-sm)] border border-border bg-paper px-[7px] font-mono text-2xs text-muted-foreground">
                    {pick({
                      zh: `一叠 ${deckShortcut}`,
                      en: `Deck ${deckShortcut}`,
                    })}
                  </span>
                </button>
              </section>
            ) : null}

            {/* 3. Bots 树（未分组 + 可折叠分组） */}
            <section
              data-testid={`${testIdPrefix}-bots-section`}
              aria-label={botsTitle}
              className="flex flex-col gap-[2px] pt-[4px]"
            >
              <div className="flex h-[24px] items-center justify-between pr-[4px] pl-[8px] text-xs font-medium text-muted-foreground">
                <span className="inline-flex items-center gap-[6px] truncate">
                  <span>{botsTitle}</span>
                  <span className="text-muted-faint tabular-nums">
                    {allBotsOrdered.length}
                  </span>
                </span>
                <div className="flex shrink-0 items-center gap-[2px]">
                  {onCreateGroup ? (
                    <Tooltip>
                      <TooltipTrigger asChild>
                        <button
                          type="button"
                          data-testid={`${testIdPrefix}-create-folder`}
                          aria-label={pick({
                            zh: '新建分组',
                            en: 'New folder',
                          })}
                          onClick={onCreateGroup}
                          className="ello-press inline-flex size-[22px] items-center justify-center rounded-[var(--r-sm)] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
                        >
                          <FolderPlus
                            aria-hidden="true"
                            className="size-[13px]"
                          />
                        </button>
                      </TooltipTrigger>
                      <TooltipContent side="bottom">
                        {pick({ zh: '新建分组', en: 'New folder' })}
                      </TooltipContent>
                    </Tooltip>
                  ) : null}
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <button
                        type="button"
                        data-testid={`${testIdPrefix}-create-bot`}
                        aria-label={createBotLabel}
                        onClick={onCreateBot}
                        className="ello-press inline-flex size-[22px] items-center justify-center rounded-[var(--r-sm)] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
                      >
                        <Plus aria-hidden="true" className="size-[13px]" />
                      </button>
                    </TooltipTrigger>
                    <TooltipContent side="bottom">
                      {createBotLabel}
                    </TooltipContent>
                  </Tooltip>
                </div>
              </div>

              {!hasAnyBots ? (
                <div
                  data-testid={`${testIdPrefix}-bots-empty`}
                  className="flex items-center justify-between gap-2 overflow-hidden rounded-[var(--r-sm)] px-[8px] py-[10px] text-xs whitespace-nowrap text-muted-foreground"
                >
                  <span className="truncate whitespace-nowrap">
                    {pick({ zh: '还没有 Bot', en: 'No bots yet' })}
                  </span>
                  {onCreateBot ? (
                    <button
                      type="button"
                      onClick={onCreateBot}
                      className="ello-press shrink-0 rounded-[var(--r-sm)] px-2 py-0.5 text-2xs font-medium whitespace-nowrap text-foreground hover:bg-accent"
                    >
                      {createBotLabel}
                    </button>
                  ) : null}
                </div>
              ) : null}

              {ungroupedBots.map(renderExpandedBotRow)}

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
                    className="flex flex-col gap-[1px] pt-[4px]"
                  >
                    <button
                      type="button"
                      data-sidebar-focus-item="true"
                      data-testid={`${testIdPrefix}-bot-group-toggle-${group.id}`}
                      aria-expanded={!isGroupCollapsed}
                      onClick={() => onToggleGroup?.(group.id)}
                      className="ello-press-subtle flex h-[28px] w-full items-center gap-[6px] overflow-hidden rounded-[var(--r-sm)] px-[8px] text-left text-xs font-medium text-muted-foreground transition-colors duration-[120ms] hover:bg-accent-subtle hover:text-foreground"
                    >
                      <FolderIcon
                        aria-hidden="true"
                        className="size-[13px] shrink-0 stroke-[1.8]"
                      />
                      <span className="truncate">{groupName}</span>
                      <ChevronRight
                        aria-hidden="true"
                        className={cn(
                          'size-[12px] shrink-0 opacity-70 transition-transform duration-[150ms]',
                          !isGroupCollapsed && 'rotate-90',
                        )}
                      />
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
                                  className="size-[16px] rounded-full ring-1 ring-sidebar"
                                />
                              ))}
                            </span>
                          ) : null}
                          {groupPending > 0 ? (
                            <span
                              data-testid={`${testIdPrefix}-group-pending-${group.id}`}
                              className="inline-flex h-[18px] min-w-[18px] items-center justify-center rounded-full bg-warning-pill-bg px-[5px] text-2xs font-semibold text-warning tabular-nums"
                            >
                              {groupPending}
                            </span>
                          ) : null}
                        </span>
                      ) : null}
                    </button>

                    {!isGroupCollapsed
                      ? group.bots.map(renderExpandedBotRow)
                      : null}
                  </div>
                );
              })}
            </section>
          </div>
        ) : (
          /* ======================== 56px 紧凑窄轨 ======================== */
          <div
            ref={scrollBodyRef}
            className="flex min-h-0 w-[56px] flex-1 flex-col items-center gap-[4px] overflow-x-hidden overflow-y-auto pt-[6px] pb-[10px]"
          >
            <nav
              aria-label={pick({ zh: '全局导航', en: 'Global navigation' })}
              className="flex flex-col items-center gap-[4px]"
            >
              {navItems.map((item) => {
                const Icon = item.icon;
                const isActive = activeNavId === item.id;
                const showPendingBadge =
                  item.id === 'tasks' && pendingCount > 0;
                return (
                  <button
                    key={item.id}
                    type="button"
                    data-sidebar-focus-item="true"
                    data-testid={`${testIdPrefix}-nav-${item.id}`}
                    aria-current={isActive ? 'page' : undefined}
                    aria-label={
                      showPendingBadge
                        ? `${item.label} ${pendingCount}`
                        : item.label
                    }
                    aria-keyshortcuts={
                      item.id === 'search'
                        ? mac
                          ? 'Meta+K'
                          : 'Control+K'
                        : undefined
                    }
                    onClick={() => onSelectNav?.(item.id)}
                    className={cn(
                      'ello-press-subtle relative flex size-[36px] shrink-0 items-center justify-center rounded-[var(--r-sm)] transition-colors duration-[120ms]',
                      isActive
                        ? 'bg-accent text-foreground'
                        : 'text-muted-foreground hover:bg-accent hover:text-foreground',
                    )}
                  >
                    <Icon
                      aria-hidden="true"
                      className="size-[16px] shrink-0 stroke-[1.8]"
                    />
                    {showPendingBadge ? (
                      <span
                        aria-hidden="true"
                        data-testid={`${testIdPrefix}-needs-you-count`}
                        className="absolute top-[2px] right-[2px] inline-flex h-[16px] min-w-[16px] items-center justify-center rounded-full border border-warning-dot/40 bg-warning-pill-bg px-[4px] text-2xs leading-none font-semibold text-warning tabular-nums"
                      >
                        {pendingCount}
                      </span>
                    ) : null}
                  </button>
                );
              })}
            </nav>

            <span
              aria-hidden="true"
              className="my-[4px] h-px w-[24px] shrink-0 bg-border"
            />

            <div className="flex w-full flex-col items-center gap-[2px]">
              {allBotsOrdered.map((bot) => {
                const cleanName = formatBotDisplayName(bot.name);
                const status = bot.status ?? 'idle';
                const dotTone = statusDotClass(status);
                const isActiveBot = activeBotId === bot.id;
                const running = isBotRunning(bot);
                const accentStyle = {
                  '--bot-accent-hue': String(resolveBotAccentHue(bot)),
                } as CSSProperties;

                return (
                  <button
                    key={bot.id}
                    type="button"
                    data-sidebar-focus-item="true"
                    data-testid={`${testIdPrefix}-bot-row-${bot.id}`}
                    data-bot-id={bot.id}
                    aria-current={isActiveBot ? 'page' : undefined}
                    aria-label={cleanName}
                    style={accentStyle}
                    onPointerEnter={() => {
                      handleFocusBotFromRail(bot.id);
                    }}
                    onClick={() => {
                      setHoverPeek(false);
                      onSelectBot?.(bot);
                    }}
                    className="group/rbot relative flex h-[38px] w-[56px] shrink-0 items-center justify-center"
                  >
                    {isActiveBot ? (
                      <span
                        aria-hidden="true"
                        data-testid={`${testIdPrefix}-bot-accent-${bot.id}`}
                        className="pointer-events-none absolute top-[8px] bottom-[8px] left-0 w-[2px] rounded-full bg-[var(--bot-accent)]"
                      />
                    ) : null}
                    <span
                      className={cn(
                        'inline-flex size-[36px] items-center justify-center rounded-[var(--r-sm)] transition-colors duration-[120ms]',
                        isActiveBot || resolvedFocusedFloatingBotId === bot.id
                          ? 'bg-accent'
                          : 'group-hover/rbot:bg-accent',
                      )}
                    >
                      <span
                        data-slot={`${testIdPrefix}-bot-avatar-box`}
                        data-running-ring={running ? 'true' : 'false'}
                        className={cn(
                          'relative inline-flex size-[28px] shrink-0 items-center justify-center rounded-full',
                          running && 'ring-[1.5px] ring-[var(--bot-accent)]',
                        )}
                      >
                        <BotAvatar
                          botId={bot.id}
                          avatar={bot.avatar}
                          name={cleanName}
                          size="md"
                          className="size-[28px] rounded-full"
                        />
                        {dotTone ? (
                          <>
                            <span
                              aria-hidden="true"
                              className={cn(
                                'pointer-events-none absolute -right-[1px] -bottom-[1px] box-content size-[7px] rounded-full border border-sidebar',
                                dotTone,
                              )}
                            />
                            <span className="sr-only">
                              {renderStatusText(status)}
                            </span>
                          </>
                        ) : null}
                      </span>
                    </span>
                  </button>
                );
              })}
            </div>
          </div>
        )}

        {/* ======================== 底部区域 ======================== */}
        <div
          data-testid={`${testIdPrefix}-sidebar-footer`}
          className={cn(
            'flex shrink-0 flex-col border-t border-border-subtle pt-[8px] pb-[10px]',
            isExpanded
              ? 'w-full gap-[6px] px-[8px]'
              : 'w-[56px] items-center gap-[4px] px-0',
          )}
        >
          {renderedQuota ? (
            <div
              data-testid={`${testIdPrefix}-sidebar-quota-slot`}
              className={isExpanded ? 'w-full' : undefined}
            >
              {renderedQuota}
            </div>
          ) : null}

          {isExpanded ? (
            <div className="flex h-[32px] items-center justify-between gap-[4px]">
              {renderedHost ?? (
                <Tooltip>
                  <TooltipTrigger asChild>
                    <button
                      type="button"
                      data-testid={`${testIdPrefix}-host-switcher`}
                      aria-haspopup="menu"
                      aria-expanded={hostMenuOpen}
                      onClick={onOpenHostSwitcher}
                      className="ello-press-subtle flex h-[30px] min-w-0 flex-1 items-center gap-[7px] rounded-[var(--r-sm)] px-[8px] text-xs font-medium text-foreground transition-colors duration-[120ms] hover:bg-accent-subtle"
                    >
                      <span
                        aria-hidden="true"
                        className={cn(
                          'size-[6px] shrink-0 rounded-full',
                          hostDotClass(hostStatus),
                        )}
                      />
                      <span className="min-w-0 flex-1 truncate text-left">
                        {hostLabel}
                        <span className="sr-only"> ({hostStatusText})</span>
                      </span>
                      <ChevronsUpDown
                        aria-hidden="true"
                        className="size-[12px] shrink-0 text-muted-foreground"
                      />
                    </button>
                  </TooltipTrigger>
                  <TooltipContent side="top">
                    {hostLabel} · {hostStatusText}
                  </TooltipContent>
                </Tooltip>
              )}

              <div className="flex shrink-0 items-center gap-[2px]">
                <Tooltip>
                  <TooltipTrigger asChild>
                    <button
                      type="button"
                      data-testid={`${testIdPrefix}-toggle-dnd`}
                      aria-label={dndLabel}
                      aria-pressed={dndEnabled}
                      onClick={onToggleDnd}
                      className={cn(
                        'ello-press inline-flex size-[28px] items-center justify-center rounded-[var(--r-sm)] transition-colors duration-[120ms]',
                        dndEnabled
                          ? 'bg-accent text-foreground'
                          : 'text-muted-foreground hover:bg-accent hover:text-foreground',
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

                {/* 一键明暗主题切换（严格位于免打扰铃铛与设置齿轮之间） */}
                <Tooltip>
                  <TooltipTrigger asChild>
                    <button
                      type="button"
                      data-testid={`${testIdPrefix}-toggle-theme`}
                      data-theme-mode={themeMode}
                      aria-label={themeLabel}
                      onClick={onToggleTheme}
                      className="ello-press inline-flex size-[28px] items-center justify-center rounded-[var(--r-sm)] text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground"
                    >
                      <ThemeModeIcon mode={themeMode} className="size-[14px]" />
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
                      className="ello-press inline-flex size-[28px] items-center justify-center rounded-[var(--r-sm)] text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground"
                    >
                      <Settings aria-hidden="true" className="size-[14px]" />
                    </button>
                  </TooltipTrigger>
                  <TooltipContent side="top">{settingsLabel}</TooltipContent>
                </Tooltip>
              </div>
            </div>
          ) : (
            <div className="flex flex-col items-center gap-[4px]">
              <Tooltip>
                <TooltipTrigger asChild>
                  <button
                    type="button"
                    data-testid={`${testIdPrefix}-toggle-theme`}
                    data-theme-mode={themeMode}
                    aria-label={themeLabel}
                    onClick={onToggleTheme}
                    className="ello-press inline-flex size-[36px] items-center justify-center rounded-[var(--r-sm)] text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground"
                  >
                    <ThemeModeIcon mode={themeMode} className="size-[15px]" />
                  </button>
                </TooltipTrigger>
                <TooltipContent side="right">{themeLabel}</TooltipContent>
              </Tooltip>

              <Tooltip>
                <TooltipTrigger asChild>
                  <button
                    type="button"
                    data-testid={`${testIdPrefix}-open-settings`}
                    aria-label={settingsLabel}
                    onClick={onOpenSettings}
                    className="ello-press inline-flex size-[36px] items-center justify-center rounded-[var(--r-sm)] text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground"
                  >
                    <Settings aria-hidden="true" className="size-[15px]" />
                  </button>
                </TooltipTrigger>
                <TooltipContent side="right">{settingsLabel}</TooltipContent>
              </Tooltip>
            </div>
          )}
        </div>
      </aside>

      {/* ======================== 56px + 8px 独立悬浮卡片（left: 64px） ======================== */}
      {!pinned ? (
        <>
          {/* 56px–68px 之间 12px 透明悬停桥接热区：仅在悬浮卡开启时接收指针事件，防斜移断触且不拦截主画布左缘点击 */}
          <div
            aria-hidden="true"
            data-testid={`${testIdPrefix}-floating-hover-bridge`}
            onPointerEnter={handleSurfacePointerEnter}
            onPointerLeave={handleSurfacePointerLeave}
            className={cn(
              'fixed top-[44px] bottom-[44px] left-[56px] z-[calc(var(--z-floating-rail)-1)] w-[12px]',
              floatingOpen ? 'pointer-events-auto' : 'pointer-events-none',
            )}
          />

          <div
            ref={floatingCardRef}
            data-testid="detached-floating-card"
            data-chrome-floating-card={`${testIdPrefix}-floating-card`}
            data-open={floatingOpen ? 'true' : 'false'}
            aria-hidden={!floatingOpen}
            inert={!floatingOpen}
            onPointerEnter={handleSurfacePointerEnter}
            onPointerLeave={handleSurfacePointerLeave}
            onPointerDownCapture={handlePointerDownCapture}
            onPointerUpCapture={handlePointerUpCapture}
            onFocusCapture={handleFocusCapture}
            onBlurCapture={handleBlurCapture}
            onDragStartCapture={handleDragStartCapture}
            onDragEndCapture={handleDragEndCapture}
            onKeyDown={handleKeyDown}
            onTransitionEnd={(event) => {
              if (
                event.target === floatingCardRef.current &&
                event.propertyName === 'opacity'
              ) {
                releaseAnimation();
              }
            }}
            onTransitionCancel={(event) => {
              if (
                event.target === floatingCardRef.current &&
                event.propertyName === 'opacity'
              ) {
                releaseAnimation();
              }
            }}
            className={cn(
              'fixed top-[52px] left-[64px] z-[var(--z-floating-rail)] flex max-h-[min(560px,calc(100vh-104px))] w-[260px] flex-col overflow-hidden rounded-[var(--r-md)] border border-border bg-popover text-popover-foreground shadow-[var(--shadow-float)] select-none',
              'transition-opacity duration-[130ms] ease-[var(--ease-out)] motion-reduce:transition-none',
              floatingOpen
                ? 'pointer-events-auto opacity-100'
                : 'pointer-events-none opacity-0',
            )}
          >
            {/* 顶部固定单行待办启动条 */}
            <div className="flex shrink-0 items-center justify-between gap-[8px] border-b border-border-subtle px-[12px] py-[10px]">
              {pendingCount > 0 ? (
                <>
                  <button
                    type="button"
                    data-sidebar-focus-item="true"
                    data-testid={`${testIdPrefix}-floating-attn-launcher`}
                    onClick={handleOpenDeckAction}
                    className="flex min-w-0 items-center gap-[7px] text-sm font-semibold text-foreground"
                  >
                    <span
                      aria-hidden="true"
                      className="size-[7px] shrink-0 rounded-full bg-warning-dot"
                    />
                    <span className="truncate">{needsYouTitle}</span>
                    <span className="inline-flex h-[20px] min-w-[20px] shrink-0 items-center justify-center rounded-full bg-warning-pill-bg px-[7px] text-xs leading-none font-semibold text-warning tabular-nums">
                      {pick({
                        zh: `${pendingCount} 项`,
                        en: String(pendingCount),
                      })}
                    </span>
                  </button>
                  <button
                    type="button"
                    data-testid={`${testIdPrefix}-floating-deck-btn`}
                    onClick={handleOpenDeckAction}
                    className="ello-press inline-flex h-[22px] shrink-0 items-center rounded-[var(--r-sm)] border border-border bg-paper px-[7px] font-mono text-2xs text-muted-foreground hover:text-foreground"
                  >
                    {pick({
                      zh: `一叠 ${deckShortcut}`,
                      en: `Deck ${deckShortcut}`,
                    })}
                  </button>
                </>
              ) : (
                <>
                  <span className="text-xs font-semibold text-foreground">
                    {botsTitle}
                  </span>
                  {onCreateBot ? (
                    <button
                      type="button"
                      onClick={() => {
                        setHoverPeek(false);
                        onCreateBot();
                      }}
                      className="ello-press inline-flex size-[22px] items-center justify-center rounded-[var(--r-sm)] text-muted-foreground hover:bg-accent hover:text-foreground"
                      aria-label={createBotLabel}
                    >
                      <Plus aria-hidden="true" className="size-[13px]" />
                    </button>
                  ) : null}
                </>
              )}
            </div>

            {/* 完整「分组文件夹 → 全部专家 Bot → 活跃子会话树」，上下边缘线性渐隐遮罩 */}
            <div
              ref={floatingScrollRef}
              data-testid={`${testIdPrefix}-floating-scroll`}
              className="ello-floating-rail-mask min-h-0 flex-1 overflow-y-auto px-[8px] py-[14px]"
            >
              {ungroupedBots.length > 0 ? (
                <div className="flex flex-col gap-[2px]">
                  {ungroupedBots.map(renderFloatingBotBlock)}
                </div>
              ) : null}

              {groups.map((group) => {
                const groupName = pick(group.name);
                return (
                  <div
                    key={group.id}
                    data-testid={`${testIdPrefix}-floating-folder-${group.id}`}
                    className="mt-[6px] flex flex-col gap-[2px]"
                  >
                    <div className="flex items-center gap-[6px] px-[8px] py-[4px] text-xs font-medium text-muted-foreground">
                      <Folder
                        aria-hidden="true"
                        className="size-[12px] shrink-0 stroke-[1.8]"
                      />
                      <span className="truncate">{groupName}</span>
                    </div>
                    {group.bots.map(renderFloatingBotBlock)}
                  </div>
                );
              })}
            </div>

            {/* 独立悬浮卡底栏：总览与一键固定展开 */}
            <div className="flex shrink-0 items-center justify-between gap-[8px] border-t border-border-subtle px-[12px] py-[8px] text-xs text-muted-foreground">
              <span className="truncate">{floatingSummary}</span>
              <button
                type="button"
                data-testid={`${testIdPrefix}-floating-pin-btn`}
                onClick={handleTogglePin}
                className="ello-press shrink-0 font-medium text-foreground hover:underline"
              >
                {pick({
                  zh: `固定展开 ${pinShortcut}`,
                  en: `Pin ${pinShortcut}`,
                })}
              </button>
            </div>
          </div>
        </>
      ) : null}
    </>
  );
}
