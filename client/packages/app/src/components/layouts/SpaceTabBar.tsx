import {
  Check,
  ChevronDown,
  Columns2,
  ExternalLink,
  FileCode2,
  Globe,
  Layers,
  MessageSquare,
  PanelRightOpen,
  Plus,
  Search,
  Square,
  Terminal,
  X,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent,
  type PointerEvent as ReactPointerEvent,
  type WheelEvent,
} from 'react';
import { createPortal } from 'react-dom';

import {
  computeTerminalClosePopoverPlacement,
  TERMINAL_CLOSE_POPOVER_EDGE_PADDING,
  type TerminalClosePopoverPlacement,
} from './space-tab-popover';

import { BotAvatar } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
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
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { isBotColorToken, isBotIconName } from '@/lib/api';
import { handleTitlebarDoubleClick } from '@/lib/desktop';
import { isMac } from '@/lib/platform';
import {
  cancelActiveTabPointerDrag,
  startTabPointerDrag,
  useActiveTabDrag,
  type TabDropTarget,
} from '@/lib/workbench/tab-drag-sensor';
import {
  extractBotIdFromSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  type BotSpaceLayout,
  type SpacePaneKey,
  type SpacePaneState,
  type SpaceTab,
  type SpaceTabKind,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

export type NewSpaceTabAction = 'draft' | 'terminal' | 'browser' | 'file';

export interface SpaceTabDragPayload {
  tabId: string;
  fromPane: SpacePaneKey;
}

export interface SpaceBotMeta {
  id: string;
  name: string;
  icon?: string | null;
  color?: string | null;
  avatarRef?: string | null;
}

/** 关闭含活进程/租约的终端标签时，在标签 `×` 原点锚定的轻量确认气泡上下文。 */
export interface PendingCloseTerminalTarget {
  pane: SpacePaneKey;
  tabId: string;
  commandLabel: string;
  pid?: number | null;
  ports?: readonly number[];
}

/** 顶栏「N 后台进程」胶囊展示的活跃后台进程条目（包含已隐藏标签但保活的终端进程）。 */
export interface BackgroundProcessItem {
  id: string;
  terminalId: string;
  tabId?: string;
  pane?: SpacePaneKey;
  label: string;
  pid?: number | null;
  ports?: readonly number[];
  hasOpenTab: boolean;
}

function formatProcessMetaSummary(
  commandLabel: string,
  pid?: number | null,
  ports?: readonly number[],
): string {
  const parts: string[] = [];
  if (commandLabel.trim()) parts.push(commandLabel.trim());
  if (typeof pid === 'number' && Number.isFinite(pid) && pid > 0) {
    parts.push(`PID ${String(pid)}`);
  }
  if (ports && ports.length > 0) {
    for (const port of ports) {
      if (Number.isFinite(port) && port > 0) {
        parts.push(`:${String(port)}`);
      }
    }
  }
  return parts.join(' · ');
}

function formatProcessMetaTail(
  pid?: number | null,
  ports?: readonly number[],
): string {
  const parts: string[] = [];
  if (typeof pid === 'number' && Number.isFinite(pid) && pid > 0) {
    parts.push(`PID ${String(pid)}`);
  }
  if (ports && ports.length > 0) {
    for (const port of ports) {
      if (Number.isFinite(port) && port > 0) {
        parts.push(`:${String(port)}`);
      }
    }
  }
  return parts.join(' · ');
}

export interface SpaceTabBarProps {
  spaceKind: 'bot';
  layout: BotSpaceLayout;
  botMeta?: SpaceBotMeta | null;
  /** 单聊 Bot Space 展示右侧栏展开钮（当右栏收起时）。 */
  showExpandRightPanel?: boolean;
  onExpandRightPanel?: () => void;
  /** 当前锚定在终端标签 `×` 原点的活进程关窗确认气泡。 */
  pendingCloseTerminal?: PendingCloseTerminalTarget | null;
  onDismissCloseTerminal?: () => void;
  onCloseTerminalViewOnly?: (target: PendingCloseTerminalTarget) => void;
  onTerminateAndCloseTerminal?: (target: PendingCloseTerminalTarget) => void;
  /** 当前工作区存在的后台活跃进程列表（含仅关标签后保活的进程），驱动顶栏胶囊与列表浮层。 */
  backgroundProcesses?: readonly BackgroundProcessItem[];
  onFocusBackgroundProcess?: (item: BackgroundProcessItem) => void;
  onStopBackgroundProcess?: (item: BackgroundProcessItem) => void;
  onStopAllBackgroundProcesses?: () => void;
  onSelectTab: (pane: SpacePaneKey, tabId: string) => void;
  onCloseTab: (pane: SpacePaneKey, tabId: string) => void;
  /** Retained for backward compatibility with Root/Storybook; `+` now opens full-page NewTabLauncher directly. */
  onCreateTab?: (action: NewSpaceTabAction, targetPane: SpacePaneKey) => void;
  onReorderTab: (
    pane: SpacePaneKey,
    fromIndex: number,
    toIndex: number,
  ) => void;
  onMoveTabAcrossPanes: (
    fromPane: SpacePaneKey,
    tabId: string,
    toPane: SpacePaneKey,
    toIndex?: number,
  ) => void;
  onToggleSplit: () => void;
  onFocusPane: (pane: SpacePaneKey) => void;
  onTabDragStateChange?: (payload: SpaceTabDragPayload | null) => void;
}

function renderTabKindIcon(kind: SpaceTabKind) {
  switch (kind) {
    case 'launcher':
      return (
        <Plus aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
      );
    case 'terminal':
      return <Terminal aria-hidden className="size-3.5 shrink-0 opacity-80" />;
    case 'browser':
      return <Globe aria-hidden className="size-3.5 shrink-0 opacity-80" />;
    case 'file':
      return <FileCode2 aria-hidden className="size-3.5 shrink-0 opacity-80" />;
    case 'context':
      return <Layers aria-hidden className="size-3.5 shrink-0 opacity-80" />;
    case 'session':
    case 'draft':
    default:
      return (
        <MessageSquare aria-hidden className="size-3.5 shrink-0 opacity-75" />
      );
  }
}

interface PaneTabStripProps {
  pane: SpacePaneKey;
  paneState: SpacePaneState;
  isFocused: boolean;
  isSplit: boolean;
  showSplitToggle: boolean;
  showExpandRightPanel: boolean;
  botMeta?: SpaceBotMeta | null;
  widthStyle?: string;
  pendingCloseTerminal?: PendingCloseTerminalTarget | null;
  onDismissCloseTerminal?: () => void;
  onCloseTerminalViewOnly?: (target: PendingCloseTerminalTarget) => void;
  onTerminateAndCloseTerminal?: (target: PendingCloseTerminalTarget) => void;
  backgroundProcesses?: readonly BackgroundProcessItem[];
  onFocusBackgroundProcess?: (item: BackgroundProcessItem) => void;
  onStopBackgroundProcess?: (item: BackgroundProcessItem) => void;
  onStopAllBackgroundProcesses?: () => void;
  onSelectTab: (pane: SpacePaneKey, tabId: string) => void;
  onCloseTab: (pane: SpacePaneKey, tabId: string) => void;
  onOpenLauncher: (targetPane: SpacePaneKey) => void;
  onReorderTab: (
    pane: SpacePaneKey,
    fromIndex: number,
    toIndex: number,
  ) => void;
  onMoveTabAcrossPanes: (
    fromPane: SpacePaneKey,
    tabId: string,
    toPane: SpacePaneKey,
    toIndex?: number,
  ) => void;
  onToggleSplit: () => void;
  onFocusPane: (pane: SpacePaneKey) => void;
  onExpandRightPanel?: () => void;
  onTabDragStateChange?: (payload: SpaceTabDragPayload | null) => void;
}

function PaneTabStrip({
  pane,
  paneState,
  isFocused,
  isSplit,
  showSplitToggle,
  showExpandRightPanel,
  botMeta,
  widthStyle,
  pendingCloseTerminal = null,
  onDismissCloseTerminal,
  onCloseTerminalViewOnly,
  onTerminateAndCloseTerminal,
  backgroundProcesses = [],
  onFocusBackgroundProcess,
  onStopBackgroundProcess,
  onStopAllBackgroundProcesses,
  onSelectTab,
  onCloseTab,
  onOpenLauncher,
  onReorderTab,
  onMoveTabAcrossPanes,
  onToggleSplit,
  onFocusPane,
  onExpandRightPanel,
  onTabDragStateChange,
}: PaneTabStripProps) {
  const { pick } = useI18n();
  const stripRef = useRef<HTMLDivElement>(null);
  const scrollRef = useRef<HTMLDivElement>(null);
  const tabElsRef = useRef<Map<string, HTMLDivElement>>(new Map());
  const pendingCloseTriggerRef = useRef<HTMLButtonElement>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const suppressClickTabIdRef = useRef<string | null>(null);

  const [scrolledLeft, setScrolledLeft] = useState(false);
  const [isOverflowing, setIsOverflowing] = useState(false);
  const [allTabsOpen, setAllTabsOpen] = useState(false);
  const [allTabsQuery, setAllTabsQuery] = useState('');
  const [bgProcessesOpen, setBgProcessesOpen] = useState(false);
  const [closePopoverPlacement, setClosePopoverPlacement] =
    useState<TerminalClosePopoverPlacement>({
      align: 'start',
      alignOffset: 0,
    });
  const viewOnlyCloseBtnRef = useRef<HTMLButtonElement>(null);

  const activeDrag = useActiveTabDrag();
  const hasAnchoredClosePopover =
    pendingCloseTerminal !== null && pendingCloseTerminal.pane === pane;

  // 弹出菜单、活进程确认气泡、后台进程浮层或标签拖拽期间对称隐藏 Electron 原生浏览器视图，避免遮挡或吞事件
  useNativeBrowserOcclusion(
    allTabsOpen ||
      bgProcessesOpen ||
      hasAnchoredClosePopover ||
      activeDrag !== null,
  );

  useEffect(() => {
    if (!hasAnchoredClosePopover) return;
    requestAnimationFrame(() => {
      viewOnlyCloseBtnRef.current?.focus();
    });
  }, [hasAnchoredClosePopover, pendingCloseTerminal?.tabId]);

  useEffect(() => {
    if (backgroundProcesses.length === 0 && bgProcessesOpen) {
      setBgProcessesOpen(false);
    }
  }, [backgroundProcesses.length, bgProcessesOpen]);

  const pinnedTab = useMemo(
    () =>
      pane === 'primary'
        ? (paneState.tabs.find((tab) => tab.pinned) ?? null)
        : null,
    [pane, paneState.tabs],
  );
  const scrollableTabs = useMemo(
    () =>
      pinnedTab
        ? paneState.tabs.filter((tab) => tab.id !== pinnedTab.id)
        : paneState.tabs,
    [paneState.tabs, pinnedTab],
  );

  const syncClosePopoverPlacement = useCallback(() => {
    if (!pendingCloseTerminal || pendingCloseTerminal.pane !== pane) return;
    const targetTabId = pendingCloseTerminal.tabId;
    const scrollableIdx = scrollableTabs.findIndex(
      (tab) => tab.id === targetTabId,
    );
    const next = computeTerminalClosePopoverPlacement({
      stripRect: stripRef.current?.getBoundingClientRect() ?? null,
      tabRect:
        tabElsRef.current.get(targetTabId)?.getBoundingClientRect() ?? null,
      triggerRect:
        pendingCloseTriggerRef.current?.getBoundingClientRect() ?? null,
      scrollableIndex: scrollableIdx >= 0 ? scrollableIdx : 0,
    });
    setClosePopoverPlacement((prev) =>
      prev.align === next.align && prev.alignOffset === next.alignOffset
        ? prev
        : next,
    );
  }, [pane, pendingCloseTerminal, scrollableTabs]);

  useLayoutEffect(() => {
    if (!hasAnchoredClosePopover) return;
    syncClosePopoverPlacement();
    const stripEl = stripRef.current;
    const scrollEl = scrollRef.current;
    const onGeometryChange = () => {
      syncClosePopoverPlacement();
    };
    window.addEventListener('resize', onGeometryChange);
    scrollEl?.addEventListener('scroll', onGeometryChange, { passive: true });
    let ro: ResizeObserver | null = null;
    if (stripEl && typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver(onGeometryChange);
      ro.observe(stripEl);
    }
    return () => {
      window.removeEventListener('resize', onGeometryChange);
      scrollEl?.removeEventListener('scroll', onGeometryChange);
      ro?.disconnect();
    };
  }, [hasAnchoredClosePopover, syncClosePopoverPlacement]);

  const syncScrollMetrics = useCallback(() => {
    const el = scrollRef.current;
    if (!el) return;
    setScrolledLeft(el.scrollLeft > 2);
    setIsOverflowing(el.scrollWidth - el.clientWidth > 2);
  }, []);

  useEffect(() => {
    syncScrollMetrics();
    const el = scrollRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(syncScrollMetrics);
    ro.observe(el);
    return () => {
      ro.disconnect();
    };
  }, [paneState.tabs.length, syncScrollMetrics]);

  // 切换激活标签时自动平滑滚入可视区域
  useEffect(() => {
    const activeId = paneState.activeTabId;
    if (!activeId || activeId === pinnedTab?.id) return;
    const target = tabElsRef.current.get(activeId);
    if (target && typeof target.scrollIntoView === 'function') {
      target.scrollIntoView({
        behavior: 'smooth',
        inline: 'nearest',
        block: 'nearest',
      });
    }
  }, [paneState.activeTabId, pinnedTab?.id]);

  useEffect(() => {
    if (!allTabsOpen) {
      setAllTabsQuery('');
      return;
    }
    requestAnimationFrame(() => {
      searchInputRef.current?.focus();
    });
  }, [allTabsOpen]);

  const handleWheel = (event: WheelEvent<HTMLDivElement>) => {
    const el = scrollRef.current;
    if (!el) return;
    if (
      event.deltaY !== 0 &&
      Math.abs(event.deltaY) >= Math.abs(event.deltaX) &&
      el.scrollWidth > el.clientWidth
    ) {
      el.scrollLeft += event.deltaY;
      event.preventDefault();
      syncScrollMetrics();
    }
  };

  const filteredAllTabs = useMemo(() => {
    const q = allTabsQuery.trim().toLowerCase();
    if (!q) return paneState.tabs;
    return paneState.tabs.filter(
      (tab) =>
        tab.title.toLowerCase().includes(q) ||
        (tab.filePath?.toLowerCase().includes(q) ?? false) ||
        (tab.url?.toLowerCase().includes(q) ?? false),
    );
  }, [allTabsQuery, paneState.tabs]);

  const showAllTabsTrigger = paneState.tabs.length > 5 || isOverflowing;
  const modKey = isMac() ? '⌘' : 'Ctrl+';

  const handleTabPointerDown = (
    event: ReactPointerEvent<HTMLDivElement>,
    tab: SpaceTab,
    fullIndex: number,
  ) => {
    if (tab.pinned || event.button !== 0) return;
    // Ignore pointerdown originating from the close button
    if (
      event.target instanceof HTMLElement &&
      event.target.closest('[data-tab-close-btn="true"]')
    ) {
      return;
    }

    const session = startTabPointerDrag({
      pointerId: event.pointerId,
      startX: event.clientX,
      startY: event.clientY,
      tabId: tab.id,
      tabTitle: tab.title,
      tabKind: tab.kind,
      fromPane: pane,
      fromIndex: fullIndex,
      onDragActiveChange: onTabDragStateChange,
      onCommitDrop: (target: TabDropTarget, fromIdx: number) => {
        if (session.wasDragged()) {
          suppressClickTabIdRef.current = tab.id;
          window.setTimeout(() => {
            if (suppressClickTabIdRef.current === tab.id) {
              suppressClickTabIdRef.current = null;
            }
          }, 0);
        }
        if (target.kind === 'strip') {
          if (target.pane === pane) {
            const adjustedToIndex =
              target.insertIndex > fromIdx
                ? target.insertIndex - 1
                : target.insertIndex;
            const minIdx = pane === 'primary' ? 1 : 0;
            const boundedToIndex = Math.max(
              minIdx,
              Math.min(paneState.tabs.length - 1, adjustedToIndex),
            );
            if (boundedToIndex !== fromIdx) {
              onReorderTab(pane, fromIdx, boundedToIndex);
            }
          } else {
            onMoveTabAcrossPanes(pane, tab.id, target.pane, target.insertIndex);
          }
          return;
        }
        if (target.kind === 'split-right') {
          onMoveTabAcrossPanes('primary', tab.id, 'secondary');
          return;
        }
        if (target.pane !== pane) {
          onMoveTabAcrossPanes(pane, tab.id, target.pane);
        }
      },
    });
  };

  const handleMiddleClick = (
    event: MouseEvent<HTMLDivElement>,
    tab: SpaceTab,
  ) => {
    if (event.button !== 1) return;
    event.preventDefault();
    if (!tab.pinned) {
      onCloseTab(pane, tab.id);
    }
  };

  const stripDropIndicatorX =
    activeDrag?.dropTarget?.kind === 'strip' &&
    activeDrag.dropTarget.pane === pane
      ? activeDrag.dropTarget.indicatorX
      : null;

  return (
    <div
      ref={stripRef}
      data-testid={`space-tab-strip-${pane}`}
      data-pane-focused={isFocused ? 'true' : 'false'}
      style={widthStyle ? { width: widthStyle } : undefined}
      onMouseDown={() => {
        if (!isFocused) onFocusPane(pane);
      }}
      onDoubleClick={handleTitlebarDoubleClick}
      className={cn(
        'app-drag-region relative flex h-full min-w-0 items-center bg-background transition-none',
        widthStyle ? 'shrink-0 border-r border-border' : 'flex-1',
        stripDropIndicatorX !== null && 'bg-accent/25',
      )}
    >
      {/* 2px 实心垂直插入线（0ms 切槽位，无过渡抖动） */}
      {stripDropIndicatorX !== null ? (
        <div
          aria-hidden
          data-testid={`space-tab-insert-indicator-${pane}`}
          style={{ left: `${String(Math.round(stripDropIndicatorX))}px` }}
          className="pointer-events-none absolute top-1.5 bottom-1.5 z-30 w-0.5 rounded-full bg-foreground"
        />
      ) : null}

      {/* Zone 1: 最左钉死区（仅主分屏固定 Home，永不滚走、不可关闭、不可被越位） */}
      {pinnedTab ? (
        <div
          className={cn(
            'relative z-10 flex h-full shrink-0 items-center pr-1 pl-1.5',
            'border-r border-border/80 bg-background',
            scrolledLeft && 'shadow-xs',
          )}
        >
          <button
            type="button"
            aria-current={
              paneState.activeTabId === pinnedTab.id ? 'page' : undefined
            }
            data-testid="space-tab-pinned-home"
            onClick={() => {
              onSelectTab(pane, pinnedTab.id);
            }}
            onAuxClick={(event) => {
              if (event.button === 1) {
                event.preventDefault();
              }
            }}
            className={cn(
              /* Owner 覆盖裁决 ②：Bot Spaces 顶栏标签切换采用 220ms ease-in-out + 激活态轻盈上浮 translateY(-1px) */
              'app-no-drag flex h-7 max-w-[132px] items-center gap-1.5 rounded-[6px] px-2 text-[12px] transition-[background-color,color,transform] duration-[220ms] ease-[var(--ease-tab)]',
              'focus-visible:outline-2 focus-visible:outline-ring',
              paneState.activeTabId === pinnedTab.id
                ? isFocused
                  ? '[transform:translateY(-1px)] bg-card font-medium text-foreground shadow-xs ring-1 ring-border/75'
                  : '[transform:translateY(-1px)] bg-card/75 font-medium text-muted-foreground ring-1 ring-border/50'
                : '[transform:translateY(0)] text-muted-foreground pointer-hover:hover:bg-accent/60 pointer-hover:hover:text-foreground',
            )}
          >
            {botMeta ? (
              <BotAvatar
                botId={botMeta.id}
                icon={
                  botMeta.icon && isBotIconName(botMeta.icon)
                    ? botMeta.icon
                    : undefined
                }
                color={
                  botMeta.color && isBotColorToken(botMeta.color)
                    ? botMeta.color
                    : 'indigo'
                }
                avatar={botMeta.avatarRef ?? undefined}
                name={botMeta.name}
                size="xs"
              />
            ) : null}
            <span className="truncate">Home</span>
            {pinnedTab.hasUnread ? (
              <span
                aria-hidden
                className="size-1.5 shrink-0 rounded-full bg-warning-dot"
              />
            ) : null}
          </button>
        </div>
      ) : null}

      {/* Zone 2: 中间横向滚动区 */}
      <div className="relative flex h-full min-w-0 flex-1 items-center overflow-hidden">
        {pinnedTab ? (
          <div
            aria-hidden
            data-testid="space-tab-left-fade"
            className={cn(
              'pointer-events-none absolute inset-y-0 left-0 z-10 w-4 bg-gradient-to-r from-background to-transparent transition-opacity duration-[140ms] ease-[var(--ease-out)]',
              scrolledLeft ? 'opacity-100' : 'opacity-0',
            )}
          />
        ) : null}
        <div
          ref={scrollRef}
          aria-label={
            pane === 'primary'
              ? pick({ zh: '主工作区标签页', en: 'Primary workspace tabs' })
              : pick({ zh: '右侧分屏标签页', en: 'Secondary split tabs' })
          }
          onScroll={syncScrollMetrics}
          onWheel={handleWheel}
          className="flex h-full min-w-0 flex-1 [scrollbar-width:none] items-center gap-1 overflow-x-auto px-1.5 [&::-webkit-scrollbar]:hidden"
        >
          {scrollableTabs.map((tab) => {
            const fullIndex = paneState.tabs.findIndex((t) => t.id === tab.id);
            const active = paneState.activeTabId === tab.id;
            const isDraft = tab.kind === 'draft';
            const isDraggingSelf =
              activeDrag?.tabId === tab.id && activeDrag.fromPane === pane;
            const showDot = Boolean(tab.hasActiveProcess || tab.hasUnread);
            return (
              <div
                key={tab.id}
                ref={(node) => {
                  if (node) {
                    tabElsRef.current.set(tab.id, node);
                  } else {
                    tabElsRef.current.delete(tab.id);
                  }
                }}
                data-testid={`space-tab-${tab.id}`}
                data-tab-kind={tab.kind}
                data-tab-slot-pane={pane}
                data-tab-slot-index={String(fullIndex)}
                onPointerDown={(event) => {
                  handleTabPointerDown(event, tab, fullIndex);
                }}
                onMouseDown={(event) => {
                  if (event.button === 1) {
                    event.preventDefault();
                  }
                }}
                onAuxClick={(event) => {
                  handleMiddleClick(event, tab);
                }}
                title={tab.title}
                className={cn(
                  /* Owner 覆盖裁决 ②：Bot Spaces 顶栏标签切换 220ms ease-in-out + 激活态 translateY(-1px)；拖拽中严格 0ms */
                  'app-no-drag group relative flex h-7 max-w-[188px] min-w-[108px] shrink-0 items-center rounded-[6px] pr-1 text-[12px] select-none',
                  isDraggingSelf
                    ? 'bg-muted/40 opacity-45 ring-1 ring-border/50 transition-none'
                    : cn(
                        'transition-[background-color,color,transform] duration-[220ms] ease-[var(--ease-tab)]',
                        active
                          ? isFocused
                            ? '[transform:translateY(-1px)] bg-card font-medium text-foreground shadow-xs ring-1 ring-border/75'
                            : '[transform:translateY(-1px)] bg-card/70 font-medium text-muted-foreground ring-1 ring-border/50'
                          : '[transform:translateY(0)] text-muted-foreground pointer-hover:hover:bg-accent/60 pointer-hover:hover:text-foreground',
                      ),
                )}
              >
                <button
                  type="button"
                  aria-current={active ? 'page' : undefined}
                  onClick={() => {
                    if (suppressClickTabIdRef.current === tab.id) {
                      suppressClickTabIdRef.current = null;
                      return;
                    }
                    onSelectTab(pane, tab.id);
                  }}
                  className="app-no-drag flex h-full min-w-0 flex-1 cursor-pointer items-center gap-1.5 rounded-l-[6px] pr-1 pl-2 text-left outline-none focus-visible:outline-2 focus-visible:outline-ring"
                >
                  {renderTabKindIcon(tab.kind)}
                  <span
                    className={cn(
                      'min-w-0 flex-1 truncate',
                      isDraft && 'italic opacity-85',
                    )}
                  >
                    {tab.title}
                  </span>
                  {showDot ? (
                    <span
                      aria-hidden
                      data-testid={`space-tab-dot-${tab.id}`}
                      className={cn(
                        'size-1.5 shrink-0 rounded-full',
                        tab.hasActiveProcess ? 'bg-running' : 'bg-warning-dot',
                      )}
                    />
                  ) : null}
                </button>
                {pendingCloseTerminal !== null &&
                pendingCloseTerminal.pane === pane &&
                pendingCloseTerminal.tabId === tab.id ? (
                  <Popover
                    open
                    onOpenChange={(nextOpen) => {
                      if (!nextOpen) onDismissCloseTerminal?.();
                    }}
                  >
                    <PopoverTrigger asChild>
                      <button
                        ref={pendingCloseTriggerRef}
                        type="button"
                        data-tab-close-btn="true"
                        aria-label={pick({
                          zh: `关闭 ${tab.title}`,
                          en: `Close ${tab.title}`,
                        })}
                        data-testid={`space-tab-close-${tab.id}`}
                        onClick={(event) => {
                          event.stopPropagation();
                          onDismissCloseTerminal?.();
                        }}
                        className="inline-flex size-4 shrink-0 items-center justify-center rounded-[4px] bg-accent text-foreground opacity-100"
                      >
                        <X aria-hidden className="size-3" />
                      </button>
                    </PopoverTrigger>
                    <PopoverContent
                      side="bottom"
                      align={closePopoverPlacement.align}
                      alignOffset={closePopoverPlacement.alignOffset}
                      sideOffset={6}
                      collisionPadding={TERMINAL_CLOSE_POPOVER_EDGE_PADDING}
                      data-testid="terminal-close-confirm-popover"
                      data-popover-align={closePopoverPlacement.align}
                      data-popover-align-offset={String(
                        closePopoverPlacement.alignOffset,
                      )}
                      className="w-[272px] rounded-[10px] border border-border bg-popover p-3 text-popover-foreground shadow-md"
                    >
                      <div className="flex items-center gap-2">
                        <span
                          aria-hidden
                          className="size-1.5 shrink-0 animate-pulse rounded-full bg-running"
                        />
                        <span className="truncate text-[13px] font-semibold text-foreground">
                          {pick({
                            zh: '终端有运行中进程',
                            en: 'Running process in terminal',
                          })}
                        </span>
                      </div>
                      <p
                        data-testid="terminal-close-confirm-summary"
                        title={formatProcessMetaSummary(
                          pendingCloseTerminal.commandLabel,
                          pendingCloseTerminal.pid,
                          pendingCloseTerminal.ports,
                        )}
                        className="mt-1 truncate font-mono text-[11.5px] text-muted-foreground tabular-nums"
                      >
                        {formatProcessMetaSummary(
                          pendingCloseTerminal.commandLabel,
                          pendingCloseTerminal.pid,
                          pendingCloseTerminal.ports,
                        )}
                      </p>
                      <div className="flex items-center justify-end gap-1.5 pt-2.5">
                        <Button
                          ref={viewOnlyCloseBtnRef}
                          type="button"
                          variant="outline"
                          size="xs"
                          data-testid="terminal-close-view-only-btn"
                          title={pick({
                            zh: '保留后台运行',
                            en: 'Keep running in background',
                          })}
                          onClick={() => {
                            onCloseTerminalViewOnly?.(pendingCloseTerminal);
                          }}
                        >
                          {pick({ zh: '仅关标签', en: 'Close tab only' })}
                        </Button>
                        <Button
                          type="button"
                          variant="destructive"
                          size="xs"
                          data-testid="terminal-close-terminate-btn"
                          onClick={() => {
                            onTerminateAndCloseTerminal?.(pendingCloseTerminal);
                          }}
                        >
                          {pick({ zh: '终止并关闭', en: 'Stop & close' })}
                        </Button>
                      </div>
                    </PopoverContent>
                  </Popover>
                ) : (
                  <button
                    type="button"
                    data-tab-close-btn="true"
                    aria-label={pick({
                      zh: `关闭 ${tab.title}`,
                      en: `Close ${tab.title}`,
                    })}
                    data-testid={`space-tab-close-${tab.id}`}
                    onClick={(event) => {
                      event.stopPropagation();
                      onCloseTab(pane, tab.id);
                    }}
                    className={cn(
                      'inline-flex size-4 shrink-0 items-center justify-center rounded-[4px] text-muted-foreground hover:bg-accent hover:text-foreground',
                      active
                        ? 'opacity-70 hover:opacity-100'
                        : 'opacity-0 group-focus-within:opacity-100 group-hover:opacity-80 focus-visible:opacity-100',
                    )}
                  >
                    <X aria-hidden className="size-3" />
                  </button>
                )}
              </div>
            );
          })}
          {/* 空白拖拽窗口拖动区 */}
          <div
            aria-hidden
            className="app-drag-region h-full min-w-[16px] flex-1"
          />
        </div>
      </div>

      {/* Zone 3: 最右钉死操作区（永不挤压：后台进程胶囊 + N ▾ 全量搜索 + `+` 全页新标签启动器 + ⌘\ 分屏开关） */}
      <div className="flex h-full shrink-0 items-center gap-0.5 border-l border-border/60 bg-background px-1">
        {showSplitToggle && backgroundProcesses.length > 0 ? (
          <Popover open={bgProcessesOpen} onOpenChange={setBgProcessesOpen}>
            <PopoverTrigger asChild>
              <button
                type="button"
                data-testid="space-bg-processes-pill"
                className="ello-press app-no-drag mr-0.5 inline-flex h-6 shrink-0 items-center gap-1.5 rounded-full border border-border bg-secondary/75 px-2 text-[11px] font-medium text-foreground tabular-nums hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
              >
                <span
                  aria-hidden
                  className="size-1.5 shrink-0 rounded-full bg-running"
                />
                <span>
                  {backgroundProcesses.length === 1 &&
                  backgroundProcesses[0]?.ports?.[0]
                    ? pick({
                        zh: `1 后台进程 · :${String(backgroundProcesses[0].ports[0])}`,
                        en: `1 background · :${String(backgroundProcesses[0].ports[0])}`,
                      })
                    : pick({
                        zh: `${String(backgroundProcesses.length)} 后台进程`,
                        en: `${String(backgroundProcesses.length)} background`,
                      })}
                </span>
              </button>
            </PopoverTrigger>
            <PopoverContent
              side="bottom"
              align="end"
              sideOffset={6}
              collisionPadding={8}
              data-testid="space-bg-processes-popover"
              className="w-[300px] overflow-hidden rounded-[10px] border border-border bg-popover p-0 text-popover-foreground shadow-md"
            >
              <div className="flex items-center justify-between border-b border-border px-3 py-2">
                <span className="text-xs font-semibold text-foreground tabular-nums">
                  {pick({
                    zh: `后台进程 (${String(backgroundProcesses.length)})`,
                    en: `Background processes (${String(backgroundProcesses.length)})`,
                  })}
                </span>
                {backgroundProcesses.length >= 2 &&
                onStopAllBackgroundProcesses ? (
                  <button
                    type="button"
                    data-testid="space-bg-processes-stop-all"
                    onClick={() => {
                      onStopAllBackgroundProcesses();
                      setBgProcessesOpen(false);
                    }}
                    className="rounded-sm px-1.5 py-0.5 text-[11px] font-medium text-destructive hover:bg-destructive/10 focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    {pick({ zh: '全部停止', en: 'Stop all' })}
                  </button>
                ) : null}
              </div>
              <div className="max-h-64 divide-y divide-border/70 overflow-y-auto">
                {backgroundProcesses.map((proc) => {
                  const metaTail = formatProcessMetaTail(proc.pid, proc.ports);
                  return (
                    <div
                      key={proc.id}
                      data-testid={`space-bg-process-row-${proc.id}`}
                      className="flex items-center justify-between gap-2 px-3 py-2"
                    >
                      <div className="flex min-w-0 flex-1 items-start gap-2">
                        <span
                          aria-hidden
                          className="mt-1.5 size-1.5 shrink-0 rounded-full bg-running"
                        />
                        <div className="min-w-0 flex-1">
                          <div className="truncate text-[12.5px] font-medium text-foreground">
                            {proc.label}
                          </div>
                          {metaTail ? (
                            <div className="truncate font-mono text-[11px] text-muted-foreground tabular-nums">
                              {metaTail}
                            </div>
                          ) : null}
                        </div>
                      </div>
                      <div className="flex shrink-0 items-center gap-1">
                        {onFocusBackgroundProcess ? (
                          <button
                            type="button"
                            data-testid={`space-bg-process-open-${proc.id}`}
                            aria-label={
                              proc.hasOpenTab
                                ? pick({ zh: '聚焦终端', en: 'Focus terminal' })
                                : pick({ zh: '打开终端', en: 'Open terminal' })
                            }
                            onClick={() => {
                              onFocusBackgroundProcess(proc);
                              setBgProcessesOpen(false);
                            }}
                            className="inline-flex h-6 items-center gap-1 rounded-[5px] px-1.5 text-[11px] font-medium text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                          >
                            <ExternalLink aria-hidden className="size-3" />
                            <span>
                              {proc.hasOpenTab
                                ? pick({ zh: '聚焦', en: 'Focus' })
                                : pick({ zh: '打开终端', en: 'Open' })}
                            </span>
                          </button>
                        ) : null}
                        {onStopBackgroundProcess ? (
                          <button
                            type="button"
                            data-testid={`space-bg-process-stop-${proc.id}`}
                            aria-label={pick({
                              zh: `停止 ${proc.label}`,
                              en: `Stop ${proc.label}`,
                            })}
                            onClick={() => {
                              onStopBackgroundProcess(proc);
                            }}
                            className="inline-flex h-6 items-center gap-1 rounded-[5px] px-1.5 text-[11px] font-medium text-destructive hover:bg-destructive/10 focus-visible:outline-2 focus-visible:outline-ring"
                          >
                            <Square
                              aria-hidden
                              className="size-2.5 fill-current"
                            />
                            <span>{pick({ zh: '停止', en: 'Stop' })}</span>
                          </button>
                        ) : null}
                      </div>
                    </div>
                  );
                })}
              </div>
            </PopoverContent>
          </Popover>
        ) : null}

        {showAllTabsTrigger ? (
          <Popover open={allTabsOpen} onOpenChange={setAllTabsOpen}>
            <PopoverTrigger asChild>
              <button
                type="button"
                data-testid={`space-tabs-overflow-${pane}`}
                aria-label={pick({
                  zh: `全部 ${String(paneState.tabs.length)} 个标签`,
                  en: `All ${String(paneState.tabs.length)} tabs`,
                })}
                className="ello-press app-no-drag inline-flex h-6 items-center gap-0.5 rounded-[5px] px-1.5 text-[11px] font-medium text-muted-foreground tabular-nums hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                <span>{paneState.tabs.length}</span>
                <ChevronDown aria-hidden className="size-3" />
              </button>
            </PopoverTrigger>
            <PopoverContent
              align="end"
              sideOffset={6}
              className="w-72 overflow-hidden p-0"
            >
              <div className="flex items-center gap-2 border-b border-border px-2.5 py-2">
                <Search
                  aria-hidden
                  className="size-3.5 shrink-0 text-muted-foreground"
                />
                <input
                  ref={searchInputRef}
                  type="text"
                  value={allTabsQuery}
                  onChange={(event) => {
                    setAllTabsQuery(event.target.value);
                  }}
                  placeholder={pick({
                    zh: '搜索当前分屏标签…',
                    en: 'Search tabs in pane…',
                  })}
                  className="min-w-0 flex-1 bg-transparent text-xs text-foreground outline-none placeholder:text-muted-foreground"
                />
              </div>
              <div className="max-h-72 overflow-y-auto p-1">
                {filteredAllTabs.length === 0 ? (
                  <div className="px-3 py-4 text-center text-xs text-muted-foreground">
                    {pick({ zh: '无匹配标签', en: 'No matching tabs' })}
                  </div>
                ) : (
                  filteredAllTabs.map((tab) => {
                    const isActive = tab.id === paneState.activeTabId;
                    return (
                      <div
                        key={tab.id}
                        className={cn(
                          'group flex items-center gap-2 rounded-[6px] px-2 py-1.5 text-xs',
                          isActive
                            ? 'bg-accent font-medium text-foreground'
                            : 'text-foreground/85 hover:bg-accent/60',
                        )}
                      >
                        <button
                          type="button"
                          onClick={() => {
                            onSelectTab(pane, tab.id);
                            setAllTabsOpen(false);
                          }}
                          className="flex min-w-0 flex-1 items-center gap-2 text-left"
                        >
                          {tab.pinned && botMeta ? (
                            <BotAvatar
                              botId={botMeta.id}
                              icon={
                                botMeta.icon && isBotIconName(botMeta.icon)
                                  ? botMeta.icon
                                  : undefined
                              }
                              color={
                                botMeta.color && isBotColorToken(botMeta.color)
                                  ? botMeta.color
                                  : 'indigo'
                              }
                              avatar={botMeta.avatarRef ?? undefined}
                              name={botMeta.name}
                              size="xs"
                            />
                          ) : (
                            renderTabKindIcon(tab.kind)
                          )}
                          <span className="min-w-0 flex-1 truncate">
                            {tab.title}
                          </span>
                          {isActive ? (
                            <Check
                              aria-hidden
                              className="size-3.5 shrink-0 text-muted-foreground"
                            />
                          ) : null}
                        </button>
                        {!tab.pinned ? (
                          <button
                            type="button"
                            aria-label={pick({
                              zh: `关闭 ${tab.title}`,
                              en: `Close ${tab.title}`,
                            })}
                            onClick={(event) => {
                              event.stopPropagation();
                              onCloseTab(pane, tab.id);
                            }}
                            className="inline-flex size-5 shrink-0 items-center justify-center rounded-[4px] text-muted-foreground hover:bg-background hover:text-foreground"
                          >
                            <X aria-hidden className="size-3" />
                          </button>
                        ) : null}
                      </div>
                    );
                  })
                )}
              </div>
            </PopoverContent>
          </Popover>
        ) : null}

        {/* `+` 按钮：直开/聚焦当前分屏全页新标签启动器（零小下拉菜单） */}
        <Tooltip>
          <TooltipTrigger asChild>
            <button
              type="button"
              data-testid={`space-tab-add-${pane}`}
              aria-label={pick({ zh: '新建标签页', en: 'New tab' })}
              onClick={() => {
                onOpenLauncher(pane);
              }}
              className="ello-press app-no-drag inline-flex size-6 cursor-pointer items-center justify-center rounded-[5px] text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <Plus aria-hidden className="size-3.5" />
            </button>
          </TooltipTrigger>
          <TooltipContent side="bottom">
            {pick({ zh: '新建标签页', en: 'New tab' })}
          </TooltipContent>
        </Tooltip>

        {showSplitToggle ? (
          <Tooltip>
            <TooltipTrigger asChild>
              <button
                type="button"
                data-testid="space-split-toggle"
                aria-label={pick({ zh: '分屏视图', en: 'Toggle split view' })}
                aria-pressed={isSplit}
                onClick={onToggleSplit}
                className={cn(
                  'ello-press app-no-drag inline-flex size-6 items-center justify-center rounded-[5px] focus-visible:outline-2 focus-visible:outline-ring',
                  isSplit
                    ? 'bg-accent text-foreground'
                    : 'text-muted-foreground hover:bg-accent hover:text-foreground',
                )}
              >
                <Columns2 aria-hidden className="size-3.5" />
              </button>
            </TooltipTrigger>
            <TooltipContent side="bottom" align="end">
              {pick({ zh: '分屏', en: 'Split' })} {modKey}\
            </TooltipContent>
          </Tooltip>
        ) : null}

        {showExpandRightPanel && onExpandRightPanel ? (
          <Tooltip>
            <TooltipTrigger asChild>
              <button
                type="button"
                data-testid="space-expand-right-panel"
                aria-label={pick({ zh: '展开右侧栏', en: 'Show right panel' })}
                onClick={onExpandRightPanel}
                className="ello-press app-no-drag inline-flex size-6 items-center justify-center rounded-[5px] text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                <PanelRightOpen aria-hidden className="size-3.5" />
              </button>
            </TooltipTrigger>
            <TooltipContent side="bottom" align="end">
              {pick({ zh: '展开右侧栏', en: 'Show right panel' })} {modKey}.
            </TooltipContent>
          </Tooltip>
        ) : null}
      </div>
    </div>
  );
}

/**
 * Bot Spaces v2 三段式物理隔离顶栏标签栏：
 * - 单聊 Bot Space：最左固定 Home + 中间横滚区 + 最右固定 `N ▾` / `+`（直开全页启动器）/ `⌘\`，支持单栏与 2-Pane Split 双头联动；
 * - 全面使用 Pointer Events 跟手分屏拖拽（0ms 浮动胶囊 + 2px 垂直插入线，零 HTML5 DnD 残影）。
 */
export function SpaceTabBar({
  spaceKind: _spaceKind,
  layout,
  botMeta,
  showExpandRightPanel = false,
  onExpandRightPanel,
  pendingCloseTerminal = null,
  onDismissCloseTerminal,
  onCloseTerminalViewOnly,
  onTerminateAndCloseTerminal,
  backgroundProcesses = [],
  onFocusBackgroundProcess,
  onStopBackgroundProcess,
  onStopAllBackgroundProcesses,
  onSelectTab,
  onCloseTab,
  onCreateTab,
  onReorderTab,
  onMoveTabAcrossPanes,
  onToggleSplit,
  onFocusPane,
  onTabDragStateChange,
}: SpaceTabBarProps) {
  const { pick } = useI18n();
  const activeDrag = useActiveTabDrag();

  useEffect(() => {
    return () => {
      cancelActiveTabPointerDrag();
    };
  }, []);

  const handleOpenLauncher = useCallback(
    (targetPane: SpacePaneKey) => {
      const wbState = getWorkbenchState();
      const targetBotId =
        botMeta?.id ??
        extractBotIdFromSpaceKey(wbState.activeSpaceKey) ??
        extractBotIdFromSpaceKey(wbState.lastBotSpaceKey);
      if (targetBotId) {
        getWorkbenchActions().openLauncherTab(
          targetBotId,
          targetPane,
          pick({ zh: '新标签页', en: 'New Tab' }),
        );
        return;
      }
      onCreateTab?.('draft', targetPane);
    },
    [botMeta?.id, onCreateTab, pick],
  );

  const isSplit = layout.secondary !== null;

  return (
    <div
      data-testid="space-tab-bar"
      data-split={isSplit ? 'true' : 'false'}
      onDoubleClick={handleTitlebarDoubleClick}
      className="app-drag-region flex h-full min-w-0 flex-1 items-center bg-background"
    >
      <PaneTabStrip
        pane="primary"
        paneState={layout.primary}
        isFocused={!isSplit || layout.focusedPane === 'primary'}
        isSplit={isSplit}
        showSplitToggle={!isSplit}
        showExpandRightPanel={!isSplit && showExpandRightPanel}
        botMeta={botMeta}
        widthStyle={isSplit ? `${String(layout.splitRatio * 100)}%` : undefined}
        pendingCloseTerminal={pendingCloseTerminal}
        onDismissCloseTerminal={onDismissCloseTerminal}
        onCloseTerminalViewOnly={onCloseTerminalViewOnly}
        onTerminateAndCloseTerminal={onTerminateAndCloseTerminal}
        backgroundProcesses={backgroundProcesses}
        onFocusBackgroundProcess={onFocusBackgroundProcess}
        onStopBackgroundProcess={onStopBackgroundProcess}
        onStopAllBackgroundProcesses={onStopAllBackgroundProcesses}
        onSelectTab={onSelectTab}
        onCloseTab={onCloseTab}
        onOpenLauncher={handleOpenLauncher}
        onReorderTab={onReorderTab}
        onMoveTabAcrossPanes={onMoveTabAcrossPanes}
        onToggleSplit={onToggleSplit}
        onFocusPane={onFocusPane}
        onExpandRightPanel={onExpandRightPanel}
        onTabDragStateChange={onTabDragStateChange}
      />

      {layout.secondary ? (
        <PaneTabStrip
          pane="secondary"
          paneState={layout.secondary}
          isFocused={layout.focusedPane === 'secondary'}
          isSplit={isSplit}
          showSplitToggle
          showExpandRightPanel={showExpandRightPanel}
          botMeta={botMeta}
          pendingCloseTerminal={pendingCloseTerminal}
          onDismissCloseTerminal={onDismissCloseTerminal}
          onCloseTerminalViewOnly={onCloseTerminalViewOnly}
          onTerminateAndCloseTerminal={onTerminateAndCloseTerminal}
          backgroundProcesses={backgroundProcesses}
          onFocusBackgroundProcess={onFocusBackgroundProcess}
          onStopBackgroundProcess={onStopBackgroundProcess}
          onStopAllBackgroundProcesses={onStopAllBackgroundProcesses}
          onSelectTab={onSelectTab}
          onCloseTab={onCloseTab}
          onOpenLauncher={handleOpenLauncher}
          onReorderTab={onReorderTab}
          onMoveTabAcrossPanes={onMoveTabAcrossPanes}
          onToggleSplit={onToggleSplit}
          onFocusPane={onFocusPane}
          onExpandRightPanel={onExpandRightPanel}
          onTabDragStateChange={onTabDragStateChange}
        />
      ) : null}

      {/* 0ms 跟手浮动拖拽胶囊（Portal 至 document.body 顶层，零 transition 延迟） */}
      {activeDrag && typeof document !== 'undefined'
        ? createPortal(
            <div
              aria-hidden
              data-testid="space-tab-drag-ghost"
              style={{
                transform: `translate3d(${String(Math.round(activeDrag.pointerX + 12))}px, ${String(Math.round(activeDrag.pointerY - 14))}px, 0)`,
              }}
              className="pointer-events-none fixed top-0 left-0 z-50 flex h-7 max-w-[188px] items-center gap-1.5 rounded-[6px] border border-border bg-popover px-2.5 text-xs font-medium text-foreground opacity-95 shadow-md will-change-transform"
            >
              {renderTabKindIcon(activeDrag.tabKind)}
              <span className="truncate">{activeDrag.tabTitle}</span>
            </div>,
            document.body,
          )
        : null}
    </div>
  );
}
