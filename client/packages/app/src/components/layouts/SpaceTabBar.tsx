import {
  Check,
  ChevronDown,
  Columns2,
  Eye,
  FileCode2,
  Globe,
  MessageSquare,
  PanelRightOpen,
  Plus,
  Search,
  Terminal,
  Users,
  X,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type DragEvent,
  type MouseEvent,
  type WheelEvent,
} from 'react';

import { BotAvatar } from '@/components/bot-avatar';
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
import type {
  BotSpaceLayout,
  SpacePaneKey,
  SpacePaneState,
  SpaceTab,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

const TAB_DRAG_MIME = 'application/x-ello-space-tab';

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

export interface SpaceTabBarProps {
  spaceKind: 'bot' | 'group';
  layout: BotSpaceLayout;
  botMeta?: SpaceBotMeta | null;
  groupTitle?: string;
  /** 仅单聊 Bot Space 展示右侧栏展开钮（当右栏收起时）。 */
  showExpandRightPanel?: boolean;
  onExpandRightPanel?: () => void;
  onSelectTab: (pane: SpacePaneKey, tabId: string) => void;
  onCloseTab: (pane: SpacePaneKey, tabId: string) => void;
  onCreateTab: (action: NewSpaceTabAction, targetPane: SpacePaneKey) => void;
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

function renderTabKindIcon(tab: SpaceTab) {
  switch (tab.kind) {
    case 'terminal':
      return <Terminal aria-hidden className="size-3.5 shrink-0 opacity-80" />;
    case 'browser':
      return <Globe aria-hidden className="size-3.5 shrink-0 opacity-80" />;
    case 'file':
      return <FileCode2 aria-hidden className="size-3.5 shrink-0 opacity-80" />;
    case 'preview':
      return <Eye aria-hidden className="size-3.5 shrink-0 opacity-80" />;
    case 'group':
      return <Users aria-hidden className="size-3.5 shrink-0 opacity-80" />;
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
  onSelectTab: (pane: SpacePaneKey, tabId: string) => void;
  onCloseTab: (pane: SpacePaneKey, tabId: string) => void;
  onCreateTab: (action: NewSpaceTabAction, targetPane: SpacePaneKey) => void;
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
  onSelectTab,
  onCloseTab,
  onCreateTab,
  onReorderTab,
  onMoveTabAcrossPanes,
  onToggleSplit,
  onFocusPane,
  onExpandRightPanel,
  onTabDragStateChange,
}: PaneTabStripProps) {
  const { pick } = useI18n();
  const scrollRef = useRef<HTMLDivElement>(null);
  const tabElsRef = useRef<Map<string, HTMLDivElement>>(new Map());
  const searchInputRef = useRef<HTMLInputElement>(null);
  const suppressAddMenuAutoFocusRef = useRef(false);

  const [scrolledLeft, setScrolledLeft] = useState(false);
  const [isOverflowing, setIsOverflowing] = useState(false);
  const [allTabsOpen, setAllTabsOpen] = useState(false);
  const [allTabsQuery, setAllTabsQuery] = useState('');
  const [addMenuOpen, setAddMenuOpen] = useState(false);
  const [dragOverTabId, setDragOverTabId] = useState<string | null>(null);
  const [stripDragOver, setStripDragOver] = useState(false);

  // 弹出菜单打开期间对称隐藏 Electron 原生浏览器视图，避免遮挡
  useNativeBrowserOcclusion(allTabsOpen || addMenuOpen);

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

  const newTabActions: {
    id: NewSpaceTabAction;
    label: string;
    hint?: string;
    icon: React.ReactNode;
  }[] = [
    {
      id: 'draft',
      label: pick({ zh: '新建子会话', en: 'New sub-session' }),
      hint: `${modKey}T`,
      icon: <MessageSquare aria-hidden className="size-3.5" />,
    },
    {
      id: 'terminal',
      label: pick({ zh: '新建终端', en: 'New terminal' }),
      icon: <Terminal aria-hidden className="size-3.5" />,
    },
    {
      id: 'browser',
      label: pick({ zh: '打开内置浏览器', en: 'Open browser' }),
      icon: <Globe aria-hidden className="size-3.5" />,
    },
    {
      id: 'file',
      label: pick({ zh: '打开文件与代码', en: 'Open file' }),
      icon: <FileCode2 aria-hidden className="size-3.5" />,
    },
  ];

  const parseDragPayload = (event: DragEvent): SpaceTabDragPayload | null => {
    const raw = event.dataTransfer.getData(TAB_DRAG_MIME);
    if (!raw) return null;
    try {
      const parsed = JSON.parse(raw) as Partial<SpaceTabDragPayload>;
      if (
        typeof parsed.tabId === 'string' &&
        (parsed.fromPane === 'primary' || parsed.fromPane === 'secondary')
      ) {
        return { tabId: parsed.tabId, fromPane: parsed.fromPane };
      }
    } catch {
      // Ignore malformed payloads
    }
    return null;
  };

  const handleTabDragStart = (
    event: DragEvent<HTMLDivElement>,
    tab: SpaceTab,
  ) => {
    if (tab.pinned) {
      event.preventDefault();
      return;
    }
    const payload: SpaceTabDragPayload = { tabId: tab.id, fromPane: pane };
    event.dataTransfer.setData(TAB_DRAG_MIME, JSON.stringify(payload));
    event.dataTransfer.effectAllowed = 'move';
    onTabDragStateChange?.(payload);
  };

  const handleTabDragEnd = () => {
    setDragOverTabId(null);
    setStripDragOver(false);
    onTabDragStateChange?.(null);
  };

  const handleDropOnTab = (
    event: DragEvent<HTMLDivElement>,
    targetTab: SpaceTab,
  ) => {
    event.preventDefault();
    event.stopPropagation();
    setDragOverTabId(null);
    setStripDragOver(false);
    onTabDragStateChange?.(null);
    const payload = parseDragPayload(event);
    if (!payload || payload.tabId === targetTab.id || targetTab.pinned) return;

    const toIndex = paneState.tabs.findIndex((t) => t.id === targetTab.id);
    if (toIndex < 0) return;

    if (payload.fromPane === pane) {
      const fromIndex = paneState.tabs.findIndex((t) => t.id === payload.tabId);
      if (fromIndex >= 0 && fromIndex !== toIndex) {
        onReorderTab(pane, fromIndex, toIndex);
      }
    } else {
      onMoveTabAcrossPanes(payload.fromPane, payload.tabId, pane, toIndex);
    }
  };

  const handleDropOnStrip = (event: DragEvent<HTMLDivElement>) => {
    event.preventDefault();
    setDragOverTabId(null);
    setStripDragOver(false);
    onTabDragStateChange?.(null);
    const payload = parseDragPayload(event);
    if (!payload) return;
    if (payload.fromPane !== pane) {
      onMoveTabAcrossPanes(payload.fromPane, payload.tabId, pane);
    }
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

  return (
    <div
      data-testid={`space-tab-strip-${pane}`}
      data-pane-focused={isFocused ? 'true' : 'false'}
      style={widthStyle ? { width: widthStyle } : undefined}
      onMouseDown={() => {
        if (!isFocused) onFocusPane(pane);
      }}
      onDragOver={(event) => {
        if (event.dataTransfer.types.includes(TAB_DRAG_MIME)) {
          event.preventDefault();
          event.dataTransfer.dropEffect = 'move';
          setStripDragOver(true);
        }
      }}
      onDragLeave={() => {
        setStripDragOver(false);
      }}
      onDrop={handleDropOnStrip}
      onDoubleClick={handleTitlebarDoubleClick}
      className={cn(
        'app-drag-region flex h-full min-w-0 items-center bg-background transition-colors',
        widthStyle ? 'shrink-0 border-r border-border' : 'flex-1',
        stripDragOver && 'bg-accent/35',
      )}
    >
      {/* Zone 1: 最左钉死区（仅主分屏固定 Home，永不滚走、不可关闭、不可被越位） */}
      {pinnedTab ? (
        <div
          className={cn(
            'relative z-10 flex h-full shrink-0 items-center pr-1 pl-1.5',
            'border-r border-border/80 bg-background',
            scrolledLeft && 'shadow-[4px_0_10px_-4px_rgba(0,0,0,0.18)]',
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
              'app-no-drag flex h-7 max-w-[132px] items-center gap-1.5 rounded-[6px] px-2 text-[12px] transition-colors',
              'focus-visible:outline-2 focus-visible:outline-ring',
              paneState.activeTabId === pinnedTab.id
                ? isFocused
                  ? 'bg-card font-medium text-foreground shadow-xs ring-1 ring-border/75'
                  : 'bg-card/75 font-medium text-muted-foreground ring-1 ring-border/50'
                : 'text-muted-foreground hover:bg-accent/60 hover:text-foreground',
            )}
          >
            {botMeta ? (
              <BotAvatar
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
        {pinnedTab && scrolledLeft ? (
          <div
            aria-hidden
            data-testid="space-tab-left-fade"
            className="pointer-events-none absolute inset-y-0 left-0 z-10 w-4 bg-gradient-to-r from-background to-transparent"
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
            const active = paneState.activeTabId === tab.id;
            const isDraft = tab.kind === 'draft';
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
                draggable={!tab.pinned}
                onDragStart={(event) => {
                  handleTabDragStart(event, tab);
                }}
                onDragEnd={handleTabDragEnd}
                onDragOver={(event) => {
                  if (event.dataTransfer.types.includes(TAB_DRAG_MIME)) {
                    event.preventDefault();
                    event.stopPropagation();
                    setDragOverTabId(tab.id);
                  }
                }}
                onDragLeave={() => {
                  if (dragOverTabId === tab.id) setDragOverTabId(null);
                }}
                onDrop={(event) => {
                  handleDropOnTab(event, tab);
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
                  'app-no-drag group relative flex h-7 max-w-[188px] min-w-[108px] shrink-0 items-center rounded-[6px] pr-1 text-[12px] transition-colors select-none',
                  active
                    ? isFocused
                      ? 'bg-card font-medium text-foreground shadow-xs ring-1 ring-border/75'
                      : 'bg-card/70 font-medium text-muted-foreground ring-1 ring-border/50'
                    : 'text-muted-foreground hover:bg-accent/60 hover:text-foreground',
                  dragOverTabId === tab.id && 'ring-2 ring-primary/60',
                )}
              >
                <button
                  type="button"
                  aria-current={active ? 'page' : undefined}
                  onClick={() => {
                    onSelectTab(pane, tab.id);
                  }}
                  className="app-no-drag flex h-full min-w-0 flex-1 cursor-pointer items-center gap-1.5 rounded-l-[6px] pr-1 pl-2 text-left outline-none focus-visible:outline-2 focus-visible:outline-ring"
                >
                  {renderTabKindIcon(tab)}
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
                <button
                  type="button"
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
                    'inline-flex size-4 shrink-0 items-center justify-center rounded-[4px] text-muted-foreground transition-opacity hover:bg-accent hover:text-foreground',
                    active
                      ? 'opacity-70 hover:opacity-100'
                      : 'opacity-0 group-focus-within:opacity-100 group-hover:opacity-80 focus-visible:opacity-100',
                  )}
                >
                  <X aria-hidden className="size-3" />
                </button>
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

      {/* Zone 3: 最右钉死操作区（永不挤压：N ▾ 全量搜索 + 四项新建 + ⌘\ 分屏开关） */}
      <div className="flex h-full shrink-0 items-center gap-0.5 border-l border-border/60 bg-background px-1">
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
                className="app-no-drag inline-flex h-6 items-center gap-0.5 rounded-[5px] px-1.5 text-[11px] font-medium text-muted-foreground tabular-nums transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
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
                            renderTabKindIcon(tab)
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

        {/* `+` 四项新建菜单（每项带右侧“在右侧分屏打开”小图标） */}
        <Popover
          open={addMenuOpen}
          onOpenChange={(open) => {
            if (open) {
              suppressAddMenuAutoFocusRef.current = false;
            }
            setAddMenuOpen(open);
          }}
        >
          <PopoverTrigger asChild>
            <button
              type="button"
              data-testid={`space-tab-add-${pane}`}
              aria-label={pick({ zh: '新建标签页', en: 'New tab' })}
              className="app-no-drag inline-flex size-6 items-center justify-center rounded-[5px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <Plus aria-hidden className="size-3.5" />
            </button>
          </PopoverTrigger>
          <PopoverContent
            align="end"
            sideOffset={6}
            onCloseAutoFocus={(event) => {
              if (suppressAddMenuAutoFocusRef.current) {
                event.preventDefault();
                suppressAddMenuAutoFocusRef.current = false;
              }
            }}
            className="w-60 p-1"
          >
            {newTabActions.map((item) => (
              <div
                key={item.id}
                className="flex items-center gap-1 rounded-[6px] hover:bg-accent/70"
              >
                <button
                  type="button"
                  data-testid={`space-add-${item.id}-${pane}`}
                  onClick={() => {
                    suppressAddMenuAutoFocusRef.current = true;
                    onCreateTab(item.id, pane);
                    setAddMenuOpen(false);
                  }}
                  className="flex min-w-0 flex-1 items-center gap-2 px-2 py-1.5 text-left text-xs text-foreground"
                >
                  <span className="text-muted-foreground">{item.icon}</span>
                  <span className="min-w-0 flex-1 truncate">{item.label}</span>
                  {item.hint ? (
                    <span className="text-[10px] text-muted-foreground">
                      {item.hint}
                    </span>
                  ) : null}
                </button>
                <Tooltip>
                  <TooltipTrigger asChild>
                    <button
                      type="button"
                      data-testid={`space-add-split-${item.id}-${pane}`}
                      aria-label={pick({
                        zh: `在右侧分屏${item.label}`,
                        en: `${item.label} in right split`,
                      })}
                      onClick={(event) => {
                        event.stopPropagation();
                        suppressAddMenuAutoFocusRef.current = true;
                        onCreateTab(item.id, 'secondary');
                        setAddMenuOpen(false);
                      }}
                      className="mr-1 inline-flex size-6 shrink-0 items-center justify-center rounded-[5px] text-muted-foreground transition-colors hover:bg-background hover:text-foreground"
                    >
                      <Columns2 aria-hidden className="size-3" />
                    </button>
                  </TooltipTrigger>
                  <TooltipContent side="right">
                    {pick({ zh: '在右侧分屏打开', en: 'Open in right split' })}
                  </TooltipContent>
                </Tooltip>
              </div>
            ))}
          </PopoverContent>
        </Popover>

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
                  'app-no-drag inline-flex size-6 items-center justify-center rounded-[5px] transition-colors focus-visible:outline-2 focus-visible:outline-ring',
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
                className="app-no-drag inline-flex size-6 items-center justify-center rounded-[5px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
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
 * - 单聊 Bot Space：最左固定 Home + 中间横滚区 + 最右固定 `N ▾` / `+` / `⌘\`，支持单栏与 2-Pane Split 双头联动。
 * - 群聊 Space：仅展示单个固定群聊标签，隐藏 `+` 与分屏开关。
 */
export function SpaceTabBar({
  spaceKind,
  layout,
  botMeta,
  groupTitle,
  showExpandRightPanel = false,
  onExpandRightPanel,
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

  if (spaceKind === 'group') {
    const pinnedGroupTab = layout.primary.tabs[0];
    const label =
      groupTitle ?? pinnedGroupTab?.title ?? pick({ zh: '群聊', en: 'Group' });
    return (
      <div
        data-testid="space-tab-bar-group"
        onDoubleClick={handleTitlebarDoubleClick}
        className="app-drag-region flex h-full min-w-0 flex-1 items-center gap-1 bg-background px-1.5"
      >
        <div
          aria-current="page"
          data-testid="space-tab-pinned-group"
          className="app-no-drag flex h-7 max-w-[240px] items-center gap-1.5 rounded-[6px] bg-card px-2.5 text-[12px] font-medium text-foreground shadow-xs ring-1 ring-border/75"
        >
          <Users aria-hidden className="size-3.5 shrink-0 opacity-80" />
          <span className="truncate">{label}</span>
        </div>
        <div
          aria-hidden
          className="app-drag-region h-full min-w-[24px] flex-1"
        />
      </div>
    );
  }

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
        onSelectTab={onSelectTab}
        onCloseTab={onCloseTab}
        onCreateTab={onCreateTab}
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
          onSelectTab={onSelectTab}
          onCloseTab={onCloseTab}
          onCreateTab={onCreateTab}
          onReorderTab={onReorderTab}
          onMoveTabAcrossPanes={onMoveTabAcrossPanes}
          onToggleSplit={onToggleSplit}
          onFocusPane={onFocusPane}
          onExpandRightPanel={onExpandRightPanel}
          onTabDragStateChange={onTabDragStateChange}
        />
      ) : null}
    </div>
  );
}
