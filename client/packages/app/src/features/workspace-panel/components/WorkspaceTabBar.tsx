import {
  BookOpen,
  Code2,
  FileBox,
  GitFork,
  GitPullRequest,
  Globe,
  Home,
  Maximize2,
  Minimize2,
  MoreHorizontal,
  PanelRightClose,
  Plus,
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
  type KeyboardEvent as ReactKeyboardEvent,
  type PointerEvent as ReactPointerEvent,
} from 'react';

import { baseName, tabDomId } from '../model/panel-helpers';

import { announce } from '@/components/announcer';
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
import { shortcutText } from '@/lib/keymap';
import type { PanelTab } from '@/store/workbench';
import { cn } from '@/utils/cn';

const DRAG_THRESHOLD_PX = 5;
const TAB_GAP_PX = 2;
const OVERFLOW_BUTTON_WIDTH_PX = 46;

export interface WorkspaceTabBarProps {
  tabs: readonly PanelTab[];
  effectiveActiveTab: string;
  hasPinnedInfo: boolean;
  homeNeedsCount?: number;
  maximized: boolean;
  usePortalHeader: boolean;
  onSelectTab: (tabId: string) => void;
  onCloseTab: (tabId: string) => void;
  onReorderTabs: (fromIndex: number, toIndex: number) => void;
  onOpenLauncher: () => void;
  onToggleMaximized: () => void;
  onCollapse: () => void;
}

interface PointerDragSession {
  tabId: string;
  fromIndex: number;
  startX: number;
  startY: number;
  pointerId: number;
  active: boolean;
}

interface DropIndicator {
  tabId: string;
  side: 'left' | 'right';
  toIndex: number;
}

interface KeyboardGrabSession {
  tabId: string;
  initialIndex: number;
}

export function TabIcon({ kind }: { kind: PanelTab['kind'] }) {
  switch (kind) {
    case 'code':
      return <Code2 aria-hidden className="size-3.5 shrink-0" />;
    case 'browser':
      return <Globe aria-hidden className="size-3.5 shrink-0" />;
    case 'terminal':
      return <Terminal aria-hidden className="size-3.5 shrink-0" />;
    case 'pr':
      return <GitPullRequest aria-hidden className="size-3.5 shrink-0" />;
    case 'soul':
      return <BookOpen aria-hidden className="size-3.5 shrink-0" />;
    case 'fork':
      return <GitFork aria-hidden className="size-3.5 shrink-0" />;
    case 'artifacts':
      return <FileBox aria-hidden className="size-3.5 shrink-0" />;
  }
}

function estimateTabWidth(label: string, hasCountBadge: boolean): number {
  const approxText = Math.min(label.length, 16) * 7;
  const badgeExtra = hasCountBadge ? 22 : 0;
  return Math.min(164, Math.max(76, 54 + approxText + badgeExtra));
}

function computeTabOverflow(
  tabs: readonly PanelTab[],
  activeTabId: string,
  trackWidth: number,
  widthById: ReadonlyMap<string, number>,
  getEstimate: (tab: PanelTab) => number,
): { visibleTabs: PanelTab[]; overflowTabs: PanelTab[] } {
  if (tabs.length === 0 || trackWidth <= 0) {
    return { visibleTabs: [...tabs], overflowTabs: [] };
  }

  const widths = tabs.map((tab) => widthById.get(tab.id) ?? getEstimate(tab));
  const totalWidth =
    widths.reduce((sum, w) => sum + w, 0) +
    Math.max(0, tabs.length - 1) * TAB_GAP_PX;

  if (totalWidth <= trackWidth) {
    return { visibleTabs: [...tabs], overflowTabs: [] };
  }

  const budget = Math.max(0, trackWidth - OVERFLOW_BUTTON_WIDTH_PX);
  const included = new Set<string>();
  let used = 0;

  // Active dynamic tab always remains visible in the track.
  const activeIdx = tabs.findIndex((tab) => tab.id === activeTabId);
  if (activeIdx >= 0) {
    const activeTab = tabs[activeIdx];
    const activeWidth = widths[activeIdx] ?? 76;
    if (activeTab) {
      included.add(activeTab.id);
      used = activeWidth;
    }
  }

  for (let i = 0; i < tabs.length; i += 1) {
    const tab = tabs[i];
    if (!tab || included.has(tab.id)) continue;
    const width = widths[i] ?? 76;
    const nextUsed = used === 0 ? width : used + TAB_GAP_PX + width;
    if (nextUsed <= budget) {
      included.add(tab.id);
      used = nextUsed;
    }
  }

  const visibleTabs: PanelTab[] = [];
  const overflowTabs: PanelTab[] = [];
  for (const tab of tabs) {
    if (included.has(tab.id)) visibleTabs.push(tab);
    else overflowTabs.push(tab);
  }
  return { visibleTabs, overflowTabs };
}

/**
 * C21 · 右栏 36px 可拖拽顶部标签栏：
 * - 左侧固定 Bot 概览 Tab（不可关闭、不可拖出）
 * - 中部动态 Tab 轨（原生 Pointer Events 拖拽重排 + Space/←/→/Enter/Esc 键盘重排与 announce() 播报 + 中键关闭）
 * - 窄宽 ResizeObserver 自动溢出折叠进 `⋯` Popover（激活 Tab 始终保留可见）
 * - 右侧常驻轻动作组（`+` / 最大化 / 收起）
 */
export function WorkspaceTabBar({
  tabs,
  effectiveActiveTab,
  hasPinnedInfo,
  homeNeedsCount = 0,
  maximized,
  usePortalHeader,
  onSelectTab,
  onCloseTab,
  onReorderTabs,
  onOpenLauncher,
  onToggleMaximized,
  onCollapse,
}: WorkspaceTabBarProps) {
  const { t, pick } = useI18n();
  const trackRef = useRef<HTMLDivElement>(null);
  const dragSessionRef = useRef<PointerDragSession | null>(null);
  const suppressClickRef = useRef(false);

  const [tabWidths, setTabWidths] = useState<ReadonlyMap<string, number>>(
    () => new Map(),
  );

  const [trackWidth, setTrackWidth] = useState(0);
  const [draggingId, setDraggingId] = useState<string | null>(null);
  const [dropIndicator, setDropIndicator] = useState<DropIndicator | null>(
    null,
  );
  const [kbGrab, setKbGrab] = useState<KeyboardGrabSession | null>(null);
  const [overflowOpen, setOverflowOpen] = useState(false);

  const getTabLabel = useCallback(
    (tab: PanelTab): { label: string; mono: boolean } => {
      switch (tab.kind) {
        case 'code':
          return {
            label: tab.file ? baseName(tab.file) : t('panel.tabFiles'),
            mono: Boolean(tab.file),
          };
        case 'browser':
          return { label: t('panel.tabBrowser'), mono: false };
        case 'terminal':
          return { label: tab.title || t('panel.tabTerminal'), mono: false };
        case 'pr':
          return { label: `PR #${tab.pr ?? ''}`, mono: true };
        case 'soul':
          return { label: 'SOUL.md', mono: true };
        case 'fork':
          return { label: tab.title || t('panel.tabFork'), mono: false };
        case 'artifacts':
          return { label: tab.title || 'Artifacts', mono: false };
      }
    },
    [t],
  );

  // Measure available track width via ResizeObserver (first-line zero-size guard).
  useEffect(() => {
    const el = trackRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver((entries) => {
      const rect = entries[0]?.contentRect;
      if (!rect || rect.width === 0 || rect.height === 0) return;
      setTrackWidth(Math.floor(rect.width));
    });
    ro.observe(el);
    return () => {
      ro.disconnect();
    };
  }, []);

  // Measure rendered dynamic tab widths to keep overflow math accurate.
  useLayoutEffect(() => {
    const el = trackRef.current;
    if (!el) return;
    const wraps = el.querySelectorAll<HTMLElement>('[data-dynamic-tab-id]');
    setTabWidths((prev) => {
      let changed = false;
      const next = new Map(prev);
      for (const wrap of wraps) {
        const id = wrap.dataset.dynamicTabId;
        if (id && wrap.offsetWidth > 0 && next.get(id) !== wrap.offsetWidth) {
          next.set(id, wrap.offsetWidth);
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [tabs, trackWidth, effectiveActiveTab]);

  // Clear keyboard grab if the grabbed tab was closed externally.
  useEffect(() => {
    if (!kbGrab) return;
    if (!tabs.some((tab) => tab.id === kbGrab.tabId)) {
      setKbGrab(null);
    }
  }, [kbGrab, tabs]);

  const cancelPointerDrag = useCallback(() => {
    dragSessionRef.current = null;
    setDraggingId(null);
    setDropIndicator(null);
  }, []);

  // Cancel pointer drag on Escape or window blur.
  useEffect(() => {
    if (!draggingId) return;
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        cancelPointerDrag();
      }
    };
    const handleBlur = () => {
      cancelPointerDrag();
    };
    window.addEventListener('keydown', handleKeyDown);
    window.addEventListener('blur', handleBlur);
    return () => {
      window.removeEventListener('keydown', handleKeyDown);
      window.removeEventListener('blur', handleBlur);
    };
  }, [cancelPointerDrag, draggingId]);

  const { visibleTabs, overflowTabs } = useMemo(
    () =>
      computeTabOverflow(
        tabs,
        effectiveActiveTab,
        trackWidth,
        tabWidths,
        (tab) => estimateTabWidth(getTabLabel(tab).label, false),
      ),
    [tabs, effectiveActiveTab, trackWidth, tabWidths, getTabLabel],
  );

  const computeDropIndicator = useCallback(
    (clientX: number, fromIndex: number): DropIndicator | null => {
      const track = trackRef.current;
      if (!track) return null;
      const nodes = Array.from(
        track.querySelectorAll<HTMLElement>('[data-dynamic-tab-id]'),
      );
      if (nodes.length === 0) return null;

      let best: DropIndicator | null = null;
      for (const node of nodes) {
        const id = node.dataset.dynamicTabId;
        const idxStr = node.dataset.dynamicTabIndex;
        if (!id || !idxStr) continue;
        const idx = Number(idxStr);
        const rect = node.getBoundingClientRect();
        const midX = rect.left + rect.width / 2;
        if (clientX < midX) {
          const toIndex = fromIndex < idx ? idx - 1 : idx;
          best = { tabId: id, side: 'left', toIndex };
          break;
        }
        const toIndex = fromIndex < idx ? idx : idx + 1;
        best = {
          tabId: id,
          side: 'right',
          toIndex: Math.min(toIndex, tabs.length - 1),
        };
      }
      return best;
    },
    [tabs.length],
  );

  const handleTabPointerDown = (
    event: ReactPointerEvent<HTMLButtonElement>,
    tab: PanelTab,
    tabIndex: number,
  ) => {
    if (event.button !== 0) return;
    suppressClickRef.current = false;
    dragSessionRef.current = {
      tabId: tab.id,
      fromIndex: tabIndex,
      startX: event.clientX,
      startY: event.clientY,
      pointerId: event.pointerId,
      active: false,
    };
  };

  const handleTabPointerMove = (
    event: ReactPointerEvent<HTMLButtonElement>,
  ) => {
    const session = dragSessionRef.current;
    if (!session || session.pointerId !== event.pointerId) return;

    if (!session.active) {
      const dist = Math.hypot(
        event.clientX - session.startX,
        event.clientY - session.startY,
      );
      if (dist <= DRAG_THRESHOLD_PX) return;
      session.active = true;
      suppressClickRef.current = true;
      setDraggingId(session.tabId);
      try {
        if (typeof event.currentTarget.setPointerCapture === 'function') {
          event.currentTarget.setPointerCapture(event.pointerId);
        }
      } catch {
        // Ignore pointer capture errors in synthetic test environments.
      }
    }

    const indicator = computeDropIndicator(event.clientX, session.fromIndex);
    setDropIndicator(indicator);
  };

  const handleTabPointerUp = (event: ReactPointerEvent<HTMLButtonElement>) => {
    const session = dragSessionRef.current;
    if (!session || session.pointerId !== event.pointerId) return;

    if (session.active) {
      const finalIndicator =
        computeDropIndicator(event.clientX, session.fromIndex) ?? dropIndicator;
      if (finalIndicator && finalIndicator.toIndex !== session.fromIndex) {
        onReorderTabs(session.fromIndex, finalIndicator.toIndex);
      }
      try {
        if (
          typeof event.currentTarget.hasPointerCapture === 'function' &&
          event.currentTarget.hasPointerCapture(event.pointerId)
        ) {
          event.currentTarget.releasePointerCapture(event.pointerId);
        }
      } catch {
        // Ignore pointer capture release errors.
      }
    }
    cancelPointerDrag();
  };

  const handleTabKeyDown = (
    event: ReactKeyboardEvent<HTMLButtonElement>,
    tab: PanelTab,
    tabIndex: number,
    label: string,
  ) => {
    const isGrabbed = kbGrab?.tabId === tab.id;

    if (!isGrabbed) {
      if (event.key === ' ') {
        event.preventDefault();
        setKbGrab({ tabId: tab.id, initialIndex: tabIndex });
        announce(
          pick({
            zh: `已抓取标签页 ${label}，用左右方向键移动，回车放下，Esc 取消`,
            en: `Grabbed tab ${label}. Use Left or Right arrow keys to move, Enter to drop, Escape to cancel.`,
          }),
        );
      }
      return;
    }

    if (event.key === 'ArrowLeft') {
      event.preventDefault();
      if (tabIndex > 0) {
        onReorderTabs(tabIndex, tabIndex - 1);
        announce(
          pick({
            zh: `已移至第 ${tabIndex} / ${tabs.length} 位`,
            en: `Moved to position ${tabIndex} of ${tabs.length}`,
          }),
        );
      }
      return;
    }

    if (event.key === 'ArrowRight') {
      event.preventDefault();
      if (tabIndex < tabs.length - 1) {
        onReorderTabs(tabIndex, tabIndex + 1);
        announce(
          pick({
            zh: `已移至第 ${tabIndex + 2} / ${tabs.length} 位`,
            en: `Moved to position ${tabIndex + 2} of ${tabs.length}`,
          }),
        );
      }
      return;
    }

    if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault();
      setKbGrab(null);
      announce(
        pick({
          zh: `已放下标签页 ${label}，位于第 ${tabIndex + 1} / ${tabs.length} 位`,
          en: `Dropped tab ${label} at position ${tabIndex + 1} of ${tabs.length}`,
        }),
      );
      return;
    }

    if (event.key === 'Escape') {
      event.preventDefault();
      if (kbGrab.initialIndex !== tabIndex) {
        onReorderTabs(tabIndex, kbGrab.initialIndex);
      }
      setKbGrab(null);
      announce(
        pick({
          zh: `已取消移动标签页 ${label}`,
          en: `Cancelled moving tab ${label}`,
        }),
      );
    }
  };

  const isSoleOverflowActive =
    visibleTabs.length === 1 && overflowTabs.length > 0;

  return (
    <div
      role="toolbar"
      aria-label={t('panel.open')}
      data-testid="workspace-tab-bar"
      className={cn(
        'flex h-full min-w-0 flex-1 items-center gap-0.5 pr-1 pl-1.5',
        !usePortalHeader && 'border-b border-border',
      )}
    >
      {/* 1. Left: Pinned Bot Info Tab (non-closable, non-draggable) */}
      {hasPinnedInfo ? (
        <>
          <div
            data-tab-id="info"
            data-selected={effectiveActiveTab === 'info'}
            className={cn(
              'tab-wrap app-no-drag inline-flex h-7 shrink-0 items-center rounded-[6px] text-[12px] transition-[background-color,color,transform] duration-[220ms] ease-[var(--ease-tab)]',
              effectiveActiveTab === 'info'
                ? '[transform:translateY(-1px)] bg-accent/85 font-medium text-foreground'
                : '[transform:translateY(0)] text-muted-foreground pointer-hover:hover:bg-accent/45 pointer-hover:hover:text-foreground',
            )}
          >
            <button
              type="button"
              id={tabDomId('info')}
              aria-current={effectiveActiveTab === 'info' ? 'page' : undefined}
              onClick={() => {
                onSelectTab('info');
              }}
              className="inline-flex h-7 max-w-[148px] shrink-0 items-center gap-1 rounded-[6px] px-1.5 text-[12px] whitespace-nowrap text-inherit outline-none focus-visible:outline-2 focus-visible:outline-ring"
            >
              <Home aria-hidden className="size-3.5 shrink-0" />
              <span className="min-w-0 truncate">{t('panel.tabHome')}</span>
              {homeNeedsCount > 0 ? (
                <span
                  data-testid="home-tab-badge"
                  className="inline-flex h-4 min-w-4 shrink-0 items-center justify-center rounded-full bg-foreground/[0.12] px-1 text-[10px] font-semibold text-foreground tabular-nums"
                >
                  {homeNeedsCount}
                </span>
              ) : null}
            </button>
          </div>
          <span aria-hidden className="mx-0.5 h-3.5 w-px shrink-0 bg-border" />
        </>
      ) : null}

      {/* 2. Middle: Draggable dynamic tab track + sibling overflow popover trigger */}
      <div
        ref={trackRef}
        data-testid="workspace-tab-track"
        className="flex h-full min-w-0 flex-1 items-center gap-0.5"
      >
        <div
          data-testid="workspace-tab-visible-list"
          className="flex h-full min-w-0 flex-initial items-center gap-0.5 overflow-hidden"
        >
          {visibleTabs.map((tab) => {
            const tabIndex = tabs.findIndex((item) => item.id === tab.id);
            const { label, mono } = getTabLabel(tab);
            const isSelected = effectiveActiveTab === tab.id;
            const isDragging = draggingId === tab.id;
            const isKbGrabbed = kbGrab?.tabId === tab.id;
            const showLeftDrop =
              dropIndicator?.tabId === tab.id && dropIndicator.side === 'left';
            const showRightDrop =
              dropIndicator?.tabId === tab.id && dropIndicator.side === 'right';

            return (
              <div
                key={tab.id}
                data-tab-id={tab.id}
                data-dynamic-tab-id={tab.id}
                data-dynamic-tab-index={tabIndex}
                data-selected={isSelected}
                data-dragging={isDragging ? 'true' : undefined}
                onAuxClick={(event) => {
                  if (event.button === 1) {
                    event.preventDefault();
                    onCloseTab(tab.id);
                  }
                }}
                className={cn(
                  'tab-wrap app-no-drag group relative inline-flex h-7 items-center rounded-[6px] text-[12px]',
                  isDragging
                    ? 'opacity-55 transition-none'
                    : 'transition-[background-color,color,transform] duration-[220ms] ease-[var(--ease-tab)]',
                  isSoleOverflowActive
                    ? 'max-w-full min-w-0 shrink'
                    : 'max-w-[164px] min-w-[76px] shrink-0',
                  isSelected
                    ? '[transform:translateY(-1px)] bg-accent/85 font-medium text-foreground'
                    : '[transform:translateY(0)] text-muted-foreground pointer-hover:hover:bg-accent/45 pointer-hover:hover:text-foreground',
                  isKbGrabbed &&
                    'outline-1 outline-foreground/50 outline-dashed',
                )}
              >
                {showLeftDrop ? (
                  <span
                    aria-hidden
                    data-testid="tab-drop-indicator"
                    className="pointer-events-none absolute top-1/2 -left-0.5 z-10 h-5 w-0.5 -translate-y-1/2 rounded-full bg-foreground/75"
                  />
                ) : null}

                <button
                  type="button"
                  id={tabDomId(tab.id)}
                  aria-current={isSelected ? 'page' : undefined}
                  aria-pressed={isKbGrabbed ? true : undefined}
                  onPointerDown={(event) => {
                    handleTabPointerDown(event, tab, tabIndex);
                  }}
                  onPointerMove={handleTabPointerMove}
                  onPointerUp={handleTabPointerUp}
                  onPointerCancel={cancelPointerDrag}
                  onKeyDown={(event) => {
                    handleTabKeyDown(event, tab, tabIndex, label);
                  }}
                  onClick={() => {
                    if (suppressClickRef.current) {
                      suppressClickRef.current = false;
                      return;
                    }
                    onSelectTab(tab.id);
                  }}
                  className="flex h-7 min-w-0 flex-1 cursor-pointer items-center gap-1 rounded-l-[6px] pr-0.5 pl-1.5 text-[12px] whitespace-nowrap text-inherit outline-none focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <TabIcon kind={tab.kind} />
                  <span
                    className={cn(
                      'min-w-0 flex-1 truncate text-left',
                      mono && 'font-mono text-[11px]',
                    )}
                  >
                    {label}
                  </span>
                </button>

                <button
                  type="button"
                  aria-label={`${t('panel.closeTab')} ${label}`}
                  onClick={() => {
                    onCloseTab(tab.id);
                  }}
                  className={cn(
                    'mr-1 inline-grid size-4 shrink-0 place-items-center rounded-[4px] text-muted-foreground transition-opacity hover:bg-background/70 hover:text-foreground',
                    isSelected
                      ? 'opacity-100'
                      : 'opacity-0 group-focus-within:opacity-100 group-hover:opacity-100',
                  )}
                >
                  <X aria-hidden className="size-3" />
                </button>

                {showRightDrop ? (
                  <span
                    aria-hidden
                    data-testid="tab-drop-indicator"
                    className="pointer-events-none absolute top-1/2 -right-0.5 z-10 h-5 w-0.5 -translate-y-1/2 rounded-full bg-foreground/75"
                  />
                ) : null}
              </div>
            );
          })}
        </div>

        {/* 3. Narrow-width overflow `⋯` popover button (sibling outside overflow-hidden) */}
        {overflowTabs.length > 0 ? (
          <Popover open={overflowOpen} onOpenChange={setOverflowOpen}>
            <PopoverTrigger asChild>
              <button
                type="button"
                data-testid="workspace-tab-overflow-trigger"
                className="app-no-drag inline-flex h-7 shrink-0 items-center gap-0.5 rounded-[6px] px-1 text-[11px] text-muted-foreground transition-[background-color] hover:bg-accent/60 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                <MoreHorizontal aria-hidden className="size-3.5 shrink-0" />
                <span className="sr-only">
                  {pick({ zh: '更多标签页', en: 'More tabs' })}{' '}
                </span>
                <span className="font-mono text-2xs tabular-nums">
                  +{overflowTabs.length}
                </span>
              </button>
            </PopoverTrigger>
            <PopoverContent
              align="end"
              side="bottom"
              className="w-56 p-1"
              data-testid="workspace-tab-overflow-menu"
            >
              <div className="flex max-h-64 flex-col gap-0.5 overflow-y-auto">
                {overflowTabs.map((tab) => {
                  const { label, mono } = getTabLabel(tab);
                  return (
                    <div
                      key={tab.id}
                      className="group flex h-7 items-center gap-1 rounded-[5px] pr-1 text-[12px] text-popover-foreground hover:bg-accent/70"
                    >
                      <button
                        type="button"
                        onClick={() => {
                          onSelectTab(tab.id);
                          setOverflowOpen(false);
                        }}
                        className="flex h-full min-w-0 flex-1 items-center gap-1.5 rounded-[5px] pl-2 text-left outline-none focus-visible:outline-2 focus-visible:outline-ring"
                      >
                        <TabIcon kind={tab.kind} />
                        <span
                          className={cn(
                            'min-w-0 flex-1 truncate',
                            mono && 'font-mono text-[11px]',
                          )}
                        >
                          {label}
                        </span>
                      </button>
                      <button
                        type="button"
                        aria-label={`${t('panel.closeTab')} ${label}`}
                        onClick={() => {
                          onCloseTab(tab.id);
                        }}
                        className="inline-grid size-5 shrink-0 place-items-center rounded-[4px] text-muted-foreground transition-colors hover:bg-background/70 hover:text-foreground"
                      >
                        <X aria-hidden className="size-3" />
                      </button>
                    </div>
                  );
                })}
              </div>
            </PopoverContent>
          </Popover>
        ) : null}
      </div>

      {/* 4. Right: Persistent light action group (+, Maximize/Restore, Collapse) */}
      <div className="app-no-drag flex shrink-0 items-center gap-0.5">
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              aria-label={t('panel.newTab')}
              aria-pressed={effectiveActiveTab === 'launcher'}
              onClick={onOpenLauncher}
              className={cn(
                'size-7 shrink-0',
                effectiveActiveTab === 'launcher' &&
                  'bg-accent text-foreground',
              )}
            >
              <Plus aria-hidden className="size-3.5" />
            </Button>
          </TooltipTrigger>
          <TooltipContent side="bottom">{t('panel.newTab')}</TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              aria-label={maximized ? t('panel.restore') : t('panel.maximize')}
              aria-pressed={maximized}
              onClick={onToggleMaximized}
              className={cn(
                'size-7 shrink-0',
                maximized && 'bg-accent text-foreground',
              )}
            >
              {maximized ? (
                <Minimize2 aria-hidden className="size-3.5" />
              ) : (
                <Maximize2 aria-hidden className="size-3.5" />
              )}
            </Button>
          </TooltipTrigger>
          <TooltipContent side="bottom" align="end">
            {maximized ? t('panel.restore') : t('panel.maximize')}{' '}
            {shortcutText('app.right-panel-max')}
          </TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              aria-label={t('panel.collapse')}
              onClick={onCollapse}
              className="size-7 shrink-0"
            >
              <PanelRightClose aria-hidden className="size-3.5" />
            </Button>
          </TooltipTrigger>
          <TooltipContent side="bottom" align="end">
            {t('panel.collapse')} {shortcutText('app.right-panel')}
          </TooltipContent>
        </Tooltip>
      </div>
    </div>
  );
}
