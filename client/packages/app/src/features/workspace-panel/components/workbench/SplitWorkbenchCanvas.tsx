/**
 * 每会话 1–4 格二叉树分屏工作台画布（`SplitWorkbenchCanvas`）。
 *
 * 架构与交互不变量：
 * 1. 布局树写操作 100% 委派给 `@/store/workbench-layout` 纯函数（`openToolTab` / `openCompareSession` /
 *    `closeTab` / `moveTab` / `reorderTabInGroup` / `resizeSplit` / `canDropTab` / `isSingleSessionOnly` /
 *    `compactLayoutToMaxPanes`），并在调用几何校验时先扣除画布 `16px` 外边距，再按二叉树每个 `split`
 *    节点逐层扣减 `8px` 分割线占位；
 * 2. 单会话极简态：当布局仅含 1 格且仅含受保护的主会话标签时，完全不渲染标签头；
 * 3. 主会话保护铁律：受保护主会话标签（`protectedSessionTabId`）在任何分屏形态下永不渲染关闭按钮，
 *    但允许参与同栏拖拽重排与跨格换位；
 * 4. 零重建保活渲染：用 `useRef<Map<string, HTMLDivElement>>` 与 `useLayoutEffect` 管理每个有效 `tabId`
 *    的恒定 Portal 宿主节点（杜绝 `setState` updater 内 DOM 副作用、杜绝原型键碰撞、首帧直接挂载到目标槽位
 *    且在组件卸载时彻底清理）；点击格内 Portal 正文同样触发聚焦该格；
 * 5. Pointer Events 标签拖拽与三类落点：标签头通过 `onPointerDown` + 4px 移动阈值区分普通点击与拖拽
 *    （绝不拦截 `×` 关闭按钮）；拖拽激活后挂载透明护罩与跟随 Ghost 胶囊并对称推入原生浏览器遮挡计数
 *    （防止 `WebContentsView` 或 iframe 吞掉指针事件），支持同栏/跨栏 TabBar `2px` 竖线插入排序、
 *    面板主体四边 25% 热区拆格让位与中心合并，`Esc` / `pointercancel` / `blur` / 卸载均彻底清理；
 *    `previewDrop` 仅渲染无拦截视觉让位槽，绝不阻塞画布点击；
 * 6. 顶层描边覆盖层：聚焦态、拖入态与拒绝态边框通过 `z-20 pointer-events-none` 覆盖在子层之上，不被不透明背景遮挡；
 * 7. 调宽、放大与 `Esc` 守卫：拖拽分割线仅响应主键与匹配 `pointerId`，严格 `0ms` 贴手并在卸载/重入/失焦时彻底清理，
 *    双击复位 `50/50` 采用 `220ms var(--ease-drawer)` 平滑回弹；页头空白区双击或点击按钮放大单格，跨格打开内容自动
 *    退出放大态；全局 `Esc` 严格守卫前景浮层、`[inert]` 容器、输入/终端焦点、修饰键与 IME；
 * 8. `compact` 模式下切标签与调宽绝不覆写破坏外部 3–4 格原布局树，拉宽后完整还原；
 *    `narrow` 模式下旁栏以带 `PanelRightClose` 收起钮与状态微点的可关闭浮层覆盖会话。
 */

import {
  ArrowUpRight,
  Ban,
  Columns2,
  CornerDownRight,
  FileDiff,
  Globe,
  Layers,
  Maximize2,
  MessageCircleQuestion,
  MessageSquare,
  Minimize2,
  PanelRightClose,
  PanelRightOpen,
  Plus,
  Terminal as TerminalIcon,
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
  type ReactNode,
} from 'react';
import { createPortal } from 'react-dom';

import {
  COMPACT_MAX_PANES,
  FALLBACK_VIEWPORT,
  SPLIT_GUTTER_SIZE,
  SPLIT_WORKBENCH_COPY,
  TAB_DRAG_THRESHOLD_PX,
  applyCompactViewOverrides,
  collectStableLayoutTabIds,
  computeCanvasContentViewport,
  extractSideTabIds,
  getDropEdgeLabel,
  getDropRejectLabel,
  getOwnTab,
  resolveActiveSideTabId,
  resolveDropEdge,
  resolveLiveCanvasViewportMode,
  resolveTabBarInsertIndex,
  resolveWorkbenchViewportMode,
  shouldHandleWorkbenchEscape,
  type SplitWorkbenchDropPreview,
  type SplitWorkbenchTab,
  type SplitWorkbenchTabRenderContext,
  type WorkbenchTabKind,
  type WorkbenchViewportMode,
} from './split-workbench-types';

import { BotAvatar } from '@/components/bot-avatar';
import { Breathing } from '@/components/status';
import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import { isMac as detectIsMac } from '@/lib/platform';
import { useGlobalKeydown } from '@/lib/shortcuts/use-global-keydown';
import { getOverlaysActions } from '@/store/overlays';
import {
  DEFAULT_SPLIT_RATIO,
  MAX_PANES,
  canDropTab,
  closeTab,
  compactLayoutToMaxPanes,
  countPanes,
  findGroupByTab,
  isSingleSessionOnly,
  listGroups,
  moveTab,
  openCompareSession,
  openToolTab,
  reorderTabInGroup,
  resizeSplit,
  setActiveTabInGroup,
  type DropEdge,
  type DropRejectReason,
  type LayoutGroupNode,
  type LayoutNode,
  type LayoutSplitNode,
  type ViewportSize,
} from '@/store/workbench-layout';
import { cn } from '@/utils/cn';

const KEYBOARD_RESIZE_STEP = 0.05;
const KEYBOARD_RESIZE_SHIFT_STEP = 0.1;

const NARROW_MAIN_SLOT_ID = '__narrow_main__';
const NARROW_OVERLAY_SLOT_ID = '__narrow_overlay__';

interface ActiveDragState {
  tabId: string;
  sourceGroupId: string;
  clientX: number;
  clientY: number;
}

type HoverDropTarget =
  | {
      kind: 'tabbar';
      targetGroupId: string;
      insertIndex: number;
      indicatorX: number;
    }
  | {
      kind: 'pane';
      targetGroupId: string;
      edge: DropEdge;
    };

interface TabPlacement {
  slotId: string;
  groupId: string;
  isActive: boolean;
  isOverlay: boolean;
}

export interface SplitWorkbenchCanvasProps {
  /** 当前会话对应的二叉树分屏布局。 */
  layout: LayoutNode;
  /** 布局树变更回调（所有修改均由 `workbench-layout.ts` 纯函数产出）。 */
  onLayoutChange: (nextLayout: LayoutNode) => void;
  /** 可选同栏重排回调；未传入时自动调用 `reorderTabInGroup` 并经 `onLayoutChange` 提交。 */
  onReorderTab?: (
    groupId: string,
    fromTabId: string,
    targetIndex: number,
  ) => void;
  /** 标签元数据字典（键为 `tabId`）。 */
  tabs: Readonly<Record<string, SplitWorkbenchTab>>;
  /** 受保护的主会话标签 ID：永不显示关闭按钮、永不可被关闭。 */
  protectedSessionTabId: string;
  /** 标签内容渲染器（在顶层按 `tabId` 稳定保活并经 Portal 投射到对应分屏）。 */
  renderTabContent: (
    tab: SplitWorkbenchTab,
    context: SplitWorkbenchTabRenderContext,
  ) => ReactNode;
  /** 可选容器视口覆写（用于 Storybook 响应式帧展示与确定性单测）。 */
  viewportOverride?: ViewportSize;
  /** 可选受控拖拽预演态（仅渲染无拦截视觉反馈，绝不锁死点击）。 */
  previewDrop?: SplitWorkbenchDropPreview | null;
  /** 可选关闭前拦截钩子：返回 `false` 时由调用方接管关闭流程（例如活跃终端关窗确认）。 */
  onBeforeCloseTab?: (tabId: string) => boolean;
  /** 可选关闭标签附加通知（例如同步回收旁问或终端句柄）。 */
  onTabClosed?: (tabId: string) => void;
  /** 可选初始聚焦分组 ID（用于从持久化布局恢复焦点格）。 */
  initialFocusedGroupId?: string | null;
  /** 可选聚焦分组变更通知（用于同步持久化焦点格）。 */
  onFocusedGroupChange?: (groupId: string) => void;
  /** 可选外部聚焦/唤起脉冲信号（如重复点击顶栏 `+` 或按 `⌘T` 时递增），驱动窄屏/紧凑/放大态复位以显露目标页签。 */
  externalRevealSignal?: number;
  /** 可选点击某分屏标签栏末尾 `+` 按钮时在该分屏打开/激活新建标签页的回调。 */
  onOpenNewTab?: (groupId: string) => void;
  /** 可选覆盖快捷键提示平台（macOS 显示 `⌘T`，其他平台显示 `Ctrl+T`）。 */
  isMac?: boolean;
  /** 可选重复对照同一会话时的温和回调提示。 */
  onDuplicateCompareRejected?: (sessionTabId: string) => void;
  className?: string;
}

function renderTabKindIcon(kind: WorkbenchTabKind, className?: string) {
  switch (kind) {
    case 'session':
      return <MessageSquare aria-hidden="true" className={className} />;
    case 'launcher':
      return <Plus aria-hidden="true" className={className} />;
    case 'compare_session':
      return <Columns2 aria-hidden="true" className={className} />;
    case 'browser':
      return <Globe aria-hidden="true" className={className} />;
    case 'terminal':
      return <TerminalIcon aria-hidden="true" className={className} />;
    case 'file':
      return <FileDiff aria-hidden="true" className={className} />;
    case 'btw':
      return <MessageCircleQuestion aria-hidden="true" className={className} />;
    case 'context':
      return <Layers aria-hidden="true" className={className} />;
  }
}

function renderTabLeadingVisual(tab: SplitWorkbenchTab, fallbackTitle: string) {
  if (tab.kind === 'compare_session' && (tab.botId || tab.botAvatar)) {
    const cleanName = (tab.botName || fallbackTitle)
      .trim()
      .replace(/^[@＠]+/, '')
      .trim();
    return (
      <BotAvatar
        botId={tab.botId}
        avatar={tab.botAvatar}
        name={cleanName || fallbackTitle}
        size="2xs"
        className="size-4 shrink-0"
      />
    );
  }
  return renderTabKindIcon(tab.kind, 'size-3.5 shrink-0');
}

/** 根据允许拆格方向计算纸面让出空间时的内缩偏移类（`180ms var(--ease-out)`）。 */
function getPaperGiveInsetClass(edge: DropEdge | null): string {
  switch (edge) {
    case 'left':
      return 'top-0 right-0 bottom-0 left-[42%]';
    case 'right':
      return 'top-0 right-[42%] bottom-0 left-0';
    case 'top':
      return 'top-[42%] right-0 bottom-0 left-0';
    case 'bottom':
      return 'top-0 right-0 bottom-[42%] left-0';
    default:
      return 'inset-0';
  }
}

/** 计算让出空间后落点预览槽的定位类。 */
function getDropSlotPositionClass(edge: Exclude<DropEdge, 'center'>): string {
  switch (edge) {
    case 'left':
      return 'top-0 bottom-0 left-0 w-[calc(42%-1px)]';
    case 'right':
      return 'top-0 right-0 bottom-0 w-[calc(42%-1px)]';
    case 'top':
      return 'top-0 right-0 left-0 h-[calc(42%-1px)]';
    case 'bottom':
      return 'right-0 bottom-0 left-0 h-[calc(42%-1px)]';
  }
}

/** 在布局树中查找指定 split 节点当前比例（用于 compact 模式下读取原树或派生树比例）。 */
function findSplitRatio(node: LayoutNode, splitId: string): number | null {
  if (node.type === 'group') return null;
  if (node.id === splitId) return node.ratio;
  return findSplitRatio(node.a, splitId) ?? findSplitRatio(node.b, splitId);
}

/** 稳定挂载叶分屏内容槽 DOM，并同步向画布顶层 Map 表注册与反注册。 */
function PaneContentSlot({
  slotId,
  onRegisterSlot,
  className,
}: {
  slotId: string;
  onRegisterSlot: (slotId: string, element: HTMLDivElement | null) => void;
  className?: string;
}) {
  const hostRef = useRef<HTMLDivElement>(null);

  useLayoutEffect(() => {
    const element = hostRef.current;
    if (!element) return;
    onRegisterSlot(slotId, element);
    return () => {
      onRegisterSlot(slotId, null);
    };
  }, [slotId, onRegisterSlot]);

  return (
    <div
      ref={hostRef}
      data-slot-id={slotId}
      className={cn('relative min-h-0 flex-1 overflow-hidden', className)}
    />
  );
}

interface LeafPaneProps {
  group: LayoutGroupNode;
  tabs: Readonly<Record<string, SplitWorkbenchTab>>;
  protectedSessionTabId: string;
  hideHeader: boolean;
  canMaximize: boolean;
  isFocused: boolean;
  isMaximized: boolean;
  isObscuredByMax: boolean;
  isRealDragActive: boolean;
  visualDragTabId: string | null;
  draggedTabTitle: string;
  activeHoverEdge: DropEdge | null;
  tabBarInsertIndicator: { insertIndex: number; indicatorX: number } | null;
  dropAllowed: boolean;
  dropRejectReason?: DropRejectReason;
  maxPanes: number;
  onFocusGroup: (groupId: string) => void;
  onSelectTab: (groupId: string, tabId: string) => void;
  onCloseTab: (tabId: string) => void;
  onOpenNewTab?: (groupId: string) => void;
  newTabShortcut: string;
  onToggleMaximize: (groupId: string) => void;
  onPointerDownTab: (
    event: ReactPointerEvent<HTMLElement>,
    groupId: string,
    tabId: string,
  ) => void;
  onRegisterPaneElement: (
    groupId: string,
    kind: 'pane' | 'header' | 'tablist',
    element: HTMLElement | null,
  ) => void;
  onRegisterSlot: (slotId: string, element: HTMLDivElement | null) => void;
}

function LeafPane({
  group,
  tabs,
  protectedSessionTabId,
  hideHeader,
  canMaximize,
  isFocused,
  isMaximized,
  isObscuredByMax,
  isRealDragActive,
  visualDragTabId,
  draggedTabTitle,
  activeHoverEdge,
  tabBarInsertIndicator,
  dropAllowed,
  dropRejectReason,
  maxPanes,
  onFocusGroup,
  onSelectTab,
  onCloseTab,
  onOpenNewTab,
  newTabShortcut,
  onToggleMaximize,
  onPointerDownTab,
  onRegisterPaneElement,
  onRegisterSlot,
}: LeafPaneProps) {
  const { pick } = useI18n();
  const paneRef = useRef<HTMLElement>(null);
  const headerRef = useRef<HTMLElement>(null);
  const tabListRef = useRef<HTMLDivElement>(null);

  useLayoutEffect(() => {
    const paneEl = paneRef.current;
    onRegisterPaneElement(group.id, 'pane', paneEl);
    return () => {
      onRegisterPaneElement(group.id, 'pane', null);
    };
  }, [group.id, onRegisterPaneElement]);

  useLayoutEffect(() => {
    const headerEl = hideHeader ? null : headerRef.current;
    const tabListEl = hideHeader ? null : tabListRef.current;
    onRegisterPaneElement(group.id, 'header', headerEl);
    onRegisterPaneElement(group.id, 'tablist', tabListEl);
    return () => {
      onRegisterPaneElement(group.id, 'header', null);
      onRegisterPaneElement(group.id, 'tablist', null);
    };
  }, [group.id, hideHeader, onRegisterPaneElement]);

  const activeTab = getOwnTab(tabs, group.active);
  const isSideQuestionActive = activeTab?.kind === 'btw';

  const giveEdge: DropEdge | null =
    activeHoverEdge && dropAllowed && activeHoverEdge !== 'center'
      ? activeHoverEdge
      : null;

  const isRejected =
    activeHoverEdge !== null &&
    !dropAllowed &&
    (dropRejectReason === 'max_panes' || dropRejectReason === 'min_size');

  const isCenterAllowed = activeHoverEdge === 'center' && dropAllowed;

  const maximizeLabel = isMaximized
    ? pick(SPLIT_WORKBENCH_COPY.restorePane)
    : pick(SPLIT_WORKBENCH_COPY.maximizePane);

  const showBorderOverlay =
    isRejected || isCenterAllowed || (isFocused && !hideHeader);

  return (
    <section
      ref={paneRef}
      data-testid={`split-pane-${group.id}`}
      data-pane-id={group.id}
      data-focused={isFocused ? 'true' : 'false'}
      data-maximized={isMaximized ? 'true' : 'false'}
      data-give-edge={giveEdge ?? undefined}
      data-drop-rejected={isRejected ? dropRejectReason : undefined}
      aria-hidden={isObscuredByMax || undefined}
      inert={isObscuredByMax || undefined}
      onPointerDownCapture={() => {
        onFocusGroup(group.id);
      }}
      className={cn(
        'group/pane relative h-full min-h-0 w-full min-w-0',
        isMaximized && 'absolute inset-0 z-10',
        isObscuredByMax && 'pointer-events-none invisible',
      )}
    >
      {/* 无缝平铺面板容器（0px 圆角、无投影沟壑）：拖拽到四边且合法时以 180ms var(--ease-out) 真正让出空间 */}
      <div
        data-pane-surface="seamless"
        className={cn(
          '@container absolute flex flex-col overflow-hidden rounded-none shadow-none transition-[inset] duration-[180ms] ease-[var(--ease-out)]',
          isSideQuestionActive ? 'bg-paper-inset' : 'bg-paper',
          getPaperGiveInsetClass(giveEdge),
        )}
      >
        {/* 单会话极简模式隐藏标签头；多格或有工具标签时展示单行 36px 仪器顶栏（空白处双击可放大/还原） */}
        {!hideHeader ? (
          <header
            ref={headerRef}
            data-testid={`pane-header-${group.id}`}
            onDoubleClick={(event) => {
              if (
                canMaximize &&
                !(
                  event.target instanceof Element &&
                  event.target.closest('button')
                )
              ) {
                onToggleMaximize(group.id);
              }
            }}
            className={cn(
              'flex h-9 shrink-0 items-center gap-1.5 border-b px-2',
              isSideQuestionActive
                ? 'border-foreground/12 bg-paper-inset'
                : 'border-border bg-card',
            )}
          >
            <div
              ref={tabListRef}
              role="group"
              data-pane-tablist="true"
              aria-label={pick(SPLIT_WORKBENCH_COPY.paneTablistLabel)}
              className="relative flex min-w-0 flex-1 [scrollbar-width:none] items-center gap-1 overflow-x-auto [&::-webkit-scrollbar]:hidden"
            >
              {group.tabs.map((tabId) => {
                const tab = getOwnTab(tabs, tabId);
                if (!tab) return null;
                const isSelected = group.active === tabId;
                const isProtected = tabId === protectedSessionTabId;
                const titleText = pick(tab.title);
                const badgeText = tab.badge ? pick(tab.badge) : '';
                const isBeingDragged =
                  isRealDragActive && visualDragTabId === tabId;

                const tabTriggerButton = (
                  <button
                    type="button"
                    aria-current={isSelected ? 'page' : undefined}
                    onClick={() => {
                      onSelectTab(group.id, tabId);
                    }}
                    className={cn(
                      'flex h-full min-w-0 items-center gap-1.5 rounded-sm text-left focus-visible:outline-2 focus-visible:outline-ring',
                      isProtected ? 'px-2' : 'pr-1.5 pl-2',
                    )}
                  >
                    {renderTabLeadingVisual(tab, titleText)}
                    <span className="min-w-0 truncate font-medium">
                      {titleText}
                    </span>
                    {badgeText ? (
                      <span className="shrink-0 rounded-xs bg-secondary px-1 py-px text-xs text-muted-foreground">
                        {badgeText}
                      </span>
                    ) : null}
                    {tab.running ? <Breathing /> : null}
                    {tab.needsAttention ? (
                      <span
                        aria-hidden="true"
                        className="size-1.5 shrink-0 rounded-full bg-warning-dot"
                      />
                    ) : null}
                  </button>
                );

                return (
                  <div
                    key={tabId}
                    data-testid={`pane-tab-${tabId}`}
                    data-tab-id={tabId}
                    data-tab-kind={tab.kind}
                    data-full-path={tab.headerTooltip || undefined}
                    onPointerDown={(event) => {
                      onPointerDownTab(event, group.id, tabId);
                    }}
                    onDoubleClick={() => {
                      if (canMaximize) {
                        onToggleMaximize(group.id);
                      }
                    }}
                    className={cn(
                      'group/tab relative flex h-7 max-w-[220px] shrink-0 items-center rounded-sm text-xs transition-[background-color] duration-[120ms] ease-[var(--ease-out)] select-none',
                      isSelected
                        ? group.tabs.length > 1
                          ? 'bg-accent text-foreground'
                          : 'text-foreground'
                        : 'text-muted-foreground hover:bg-accent/60 hover:text-foreground',
                      isBeingDragged && 'opacity-50',
                    )}
                  >
                    {tab.headerTooltip ? (
                      <Tooltip>
                        <TooltipTrigger asChild>
                          {tabTriggerButton}
                        </TooltipTrigger>
                        <TooltipContent
                          side="bottom"
                          align="start"
                          className="max-w-md font-mono text-2xs break-all"
                        >
                          {tab.headerTooltip}
                        </TooltipContent>
                      </Tooltip>
                    ) : (
                      tabTriggerButton
                    )}

                    {/* 主会话标签永不渲染关闭按钮 */}
                    {!isProtected ? (
                      <button
                        type="button"
                        data-tab-close="true"
                        data-testid={`pane-tab-close-${tabId}`}
                        aria-label={`${pick(SPLIT_WORKBENCH_COPY.closeTab)}: ${titleText}`}
                        onClick={(event) => {
                          event.stopPropagation();
                          onCloseTab(tabId);
                        }}
                        className={cn(
                          'mr-1 grid size-5 shrink-0 place-items-center rounded-xs text-muted-foreground transition-opacity duration-[120ms] ease-[var(--ease-out)] hover:bg-background/80 hover:text-foreground focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-ring',
                          isSelected
                            ? 'opacity-70 hover:opacity-100'
                            : 'opacity-0 group-hover/tab:opacity-100',
                        )}
                      >
                        <X aria-hidden="true" className="size-3" />
                      </button>
                    ) : null}
                  </div>
                );
              })}

              {/* 分屏标签栏末尾 26×26px `+` 按钮（与顶栏 `+` 统一打开本分屏 NewTabLauncher） */}
              {onOpenNewTab ? (
                <Tooltip>
                  <TooltipTrigger asChild>
                    <button
                      type="button"
                      data-testid={`pane-add-tab-${group.id}`}
                      aria-label={pick(SPLIT_WORKBENCH_COPY.newTab)}
                      onClick={() => {
                        onFocusGroup(group.id);
                        onOpenNewTab(group.id);
                      }}
                      className="ello-press ml-[1px] inline-flex size-[26px] shrink-0 items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.06] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                    >
                      <Plus aria-hidden="true" className="size-[14px]" />
                    </button>
                  </TooltipTrigger>
                  <TooltipContent side="bottom">
                    {pick(SPLIT_WORKBENCH_COPY.newTab)} {newTabShortcut}
                  </TooltipContent>
                </Tooltip>
              ) : null}

              {/* 同栏重排与跨栏 TabBar 指定位置插入的 2px 竖向指示线 */}
              {tabBarInsertIndicator !== null ? (
                <span
                  aria-hidden="true"
                  data-testid={`pane-tab-insert-indicator-${group.id}`}
                  data-insert-index={tabBarInsertIndicator.insertIndex}
                  style={{
                    left: `${String(tabBarInsertIndicator.indicatorX)}px`,
                  }}
                  className="pointer-events-none absolute top-1 bottom-1 z-30 w-[2px] -translate-x-1/2 rounded-full bg-running"
                />
              ) : null}
            </div>

            {/* 单行 36px 面板头右侧按需扩展区：关联工作项芯片、委派来源回跳芯片、常驻预览就绪微标、终端活跃端口胶囊 */}
            {((activeTab?.linkedWorkItems &&
              activeTab.linkedWorkItems.length > 0) ||
              activeTab?.delegationParent ||
              activeTab?.previewReady ||
              activeTab?.headerActions) && (
              <div className="flex shrink-0 items-center gap-1.5">
                {activeTab.linkedWorkItems &&
                activeTab.linkedWorkItems.length > 0
                  ? (() => {
                      const primary = activeTab.linkedWorkItems[0];
                      if (!primary) return null;
                      const extraCount = activeTab.linkedWorkItems.length - 1;
                      const dotClass =
                        primary.status === 'needs_you'
                          ? 'bg-warning-dot'
                          : primary.status === 'in_progress'
                            ? 'bg-running'
                            : primary.status === 'done'
                              ? 'bg-success'
                              : 'bg-muted-foreground';
                      return (
                        <button
                          type="button"
                          data-testid="pane-header-work-item"
                          data-work-item-id={primary.id}
                          title={primary.title}
                          onClick={primary.onSelect}
                          className="ello-press inline-flex h-6 max-w-[168px] shrink-0 cursor-pointer items-center gap-1.5 rounded-sm border border-border-subtle bg-secondary/60 px-2 text-xs font-medium text-foreground transition-[background-color] duration-[120ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
                        >
                          <span
                            aria-hidden="true"
                            className={cn(
                              'size-[6px] shrink-0 rounded-full',
                              dotClass,
                            )}
                          />
                          <span className="min-w-0 truncate">
                            {primary.title}
                          </span>
                          {extraCount > 0 ? (
                            <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
                              +{String(extraCount)}
                            </span>
                          ) : null}
                        </button>
                      );
                    })()
                  : null}

                {activeTab.delegationParent ? (
                  <button
                    type="button"
                    data-testid="pane-header-delegation-origin"
                    onClick={activeTab.delegationParent.onNavigate}
                    className="ello-press inline-flex h-6 max-w-[160px] shrink-0 cursor-pointer items-center gap-1 rounded-sm border border-border-subtle bg-secondary/60 px-1.5 text-xs font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <CornerDownRight
                      aria-hidden="true"
                      className="size-3 shrink-0"
                    />
                    <span className="truncate">
                      {activeTab.delegationParent.label}
                    </span>
                    <ArrowUpRight
                      aria-hidden="true"
                      className="size-2.5 shrink-0"
                    />
                  </button>
                ) : null}

                {activeTab.previewReady ? (
                  <button
                    type="button"
                    data-testid="pane-header-preview-ready"
                    onClick={activeTab.previewReady.onOpen}
                    className="ello-press inline-flex h-6 shrink-0 cursor-pointer items-center gap-1.5 rounded-sm border border-success/30 bg-success/10 px-2 text-xs font-medium whitespace-nowrap text-success transition-colors hover:bg-success/15 focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <span
                      aria-hidden="true"
                      className="size-1.5 shrink-0 rounded-full bg-success"
                    />
                    <span className="font-mono tabular-nums">
                      {activeTab.previewReady.label}
                    </span>
                    <ArrowUpRight
                      aria-hidden="true"
                      className="size-3 shrink-0"
                    />
                  </button>
                ) : null}

                {activeTab.headerActions ? (
                  <div
                    data-testid="pane-header-actions"
                    className="flex shrink-0 items-center gap-1"
                  >
                    {activeTab.headerActions}
                  </div>
                ) : null}
              </div>
            )}

            {canMaximize ? (
              <Tooltip>
                <TooltipTrigger asChild>
                  <Button
                    type="button"
                    size="icon-xs"
                    variant="ghost"
                    data-testid={`pane-maximize-${group.id}`}
                    aria-label={maximizeLabel}
                    aria-pressed={isMaximized}
                    onClick={() => {
                      onToggleMaximize(group.id);
                    }}
                    className={cn(
                      'shrink-0 transition-opacity duration-[120ms] ease-[var(--ease-out)]',
                      isMaximized
                        ? 'opacity-100'
                        : 'opacity-70 group-hover/pane:opacity-100 focus-visible:opacity-100',
                    )}
                  >
                    {isMaximized ? (
                      <Minimize2 aria-hidden="true" className="size-3.5" />
                    ) : (
                      <Maximize2 aria-hidden="true" className="size-3.5" />
                    )}
                  </Button>
                </TooltipTrigger>
                <TooltipContent side="bottom">{maximizeLabel}</TooltipContent>
              </Tooltip>
            ) : null}
          </header>
        ) : null}

        {/* 标签内容 Portal 宿主槽 */}
        <PaneContentSlot slotId={group.id} onRegisterSlot={onRegisterSlot} />

        {/* 中心合并落点反馈 */}
        {isCenterAllowed ? (
          <div
            aria-hidden="true"
            className="pointer-events-none absolute inset-1 z-20 flex items-center justify-center rounded-none bg-[color-mix(in_srgb,var(--running)_8%,transparent)]"
          >
            <span className="mx-3 rounded-md border border-border bg-popover px-3 py-1 text-center text-xs font-medium text-foreground shadow-sm">
              {pick(SPLIT_WORKBENCH_COPY.dropMergeHere)}
            </span>
          </div>
        ) : null}

        {/* 不可放反馈（4 格上限或 <320×200 最小尺寸） */}
        {isRejected ? (
          <div
            role="status"
            data-testid={`pane-drop-reject-${group.id}`}
            className="pointer-events-none absolute inset-1 z-20 flex items-center justify-center rounded-none bg-[color-mix(in_srgb,var(--destructive)_7%,transparent)]"
          >
            <span className="mx-3 inline-flex max-w-full items-center gap-1.5 rounded-md border border-destructive/40 bg-popover px-2.5 py-1.5 text-center text-xs font-medium text-destructive shadow-sm">
              <Ban aria-hidden="true" className="size-3.5 shrink-0" />
              <span>
                {pick(getDropRejectLabel(dropRejectReason, maxPanes))}
              </span>
            </span>
          </div>
        ) : null}

        {/* 顶层描边覆盖层：位于不透明内容层之上，避免聚焦/拖入/拒绝边框被子背景遮挡 */}
        {showBorderOverlay ? (
          <span
            aria-hidden="true"
            data-testid={`pane-border-overlay-${group.id}`}
            className={cn(
              'pointer-events-none absolute inset-0 z-20 rounded-none ring-inset',
              isRejected
                ? 'ring-[1.5px] ring-destructive/70'
                : isCenterAllowed
                  ? 'ring-[1.5px] ring-running/70'
                  : 'ring-1 ring-foreground/15',
            )}
          />
        ) : null}
      </div>

      {/* 让出空间后的四向拆格落点预览槽 */}
      {giveEdge ? (
        <div
          aria-hidden="true"
          data-testid={`pane-drop-slot-${group.id}-${giveEdge}`}
          className={cn(
            'pointer-events-none absolute z-10 flex flex-col items-center justify-center gap-1 rounded-none bg-[color-mix(in_srgb,var(--running)_10%,transparent)] px-3 text-center ring-[1.5px] ring-running/55 ring-inset',
            getDropSlotPositionClass(giveEdge),
          )}
        >
          <span className="max-w-full truncate text-xs font-semibold text-foreground">
            {draggedTabTitle}
          </span>
          <span className="text-2xs font-medium text-running">
            {pick(getDropEdgeLabel(giveEdge))}
          </span>
        </div>
      ) : null}
    </section>
  );
}

interface SplitBranchProps {
  node: LayoutNode;
  tabs: Readonly<Record<string, SplitWorkbenchTab>>;
  protectedSessionTabId: string;
  hideSingleHeader: boolean;
  paneCount: number;
  focusedGroupId: string | null;
  maximizedGroupId: string | null;
  resizingSplitId: string | null;
  resettingSplitId: string | null;
  isRealDragActive: boolean;
  visualDragTabId: string | null;
  draggedTabTitle: string;
  effectiveHover: HoverDropTarget | null;
  evaluateDrop: (
    targetGroupId: string,
    edge: DropEdge,
  ) => { allowed: boolean; reason?: DropRejectReason };
  maxPanes: number;
  onFocusGroup: (groupId: string) => void;
  onSelectTab: (groupId: string, tabId: string) => void;
  onCloseTab: (tabId: string) => void;
  onOpenNewTab?: (groupId: string) => void;
  newTabShortcut: string;
  onToggleMaximize: (groupId: string) => void;
  onPointerDownTab: (
    event: ReactPointerEvent<HTMLElement>,
    groupId: string,
    tabId: string,
  ) => void;
  onRegisterPaneElement: (
    groupId: string,
    kind: 'pane' | 'header' | 'tablist',
    element: HTMLElement | null,
  ) => void;
  onStartSplitResize: (
    split: LayoutSplitNode,
    container: HTMLDivElement,
    event: ReactPointerEvent<HTMLDivElement>,
  ) => void;
  onResetSplitRatio: (splitId: string) => void;
  onResetTransitionEnd: (splitId: string) => void;
  onKeyboardResizeSplit: (
    split: LayoutSplitNode,
    event: ReactKeyboardEvent<HTMLDivElement>,
  ) => void;
  onRegisterSlot: (slotId: string, element: HTMLDivElement | null) => void;
}

function SplitBranch({
  node,
  tabs,
  protectedSessionTabId,
  hideSingleHeader,
  paneCount,
  focusedGroupId,
  maximizedGroupId,
  resizingSplitId,
  resettingSplitId,
  isRealDragActive,
  visualDragTabId,
  draggedTabTitle,
  effectiveHover,
  evaluateDrop,
  maxPanes,
  onFocusGroup,
  onSelectTab,
  onCloseTab,
  onOpenNewTab,
  newTabShortcut,
  onToggleMaximize,
  onPointerDownTab,
  onRegisterPaneElement,
  onStartSplitResize,
  onResetSplitRatio,
  onResetTransitionEnd,
  onKeyboardResizeSplit,
  onRegisterSlot,
}: SplitBranchProps) {
  const { pick } = useI18n();
  const splitContainerRef = useRef<HTMLDivElement>(null);

  if (node.type === 'group') {
    const isPaneTarget =
      effectiveHover?.kind === 'pane' &&
      effectiveHover.targetGroupId === node.id;
    const hoverEdge = isPaneTarget ? effectiveHover.edge : null;
    const tabBarInsertIndicator =
      effectiveHover?.kind === 'tabbar' &&
      effectiveHover.targetGroupId === node.id
        ? {
            insertIndex: effectiveHover.insertIndex,
            indicatorX: effectiveHover.indicatorX,
          }
        : null;
    const verdict =
      hoverEdge !== null
        ? evaluateDrop(node.id, hoverEdge)
        : { allowed: false, reason: undefined };
    const isMaximized = maximizedGroupId === node.id;
    const isObscuredByMax =
      maximizedGroupId !== null && maximizedGroupId !== node.id;

    return (
      <LeafPane
        group={node}
        tabs={tabs}
        protectedSessionTabId={protectedSessionTabId}
        hideHeader={hideSingleHeader}
        canMaximize={paneCount > 1}
        isFocused={focusedGroupId === node.id}
        isMaximized={isMaximized}
        isObscuredByMax={isObscuredByMax}
        isRealDragActive={isRealDragActive}
        visualDragTabId={visualDragTabId}
        draggedTabTitle={draggedTabTitle}
        activeHoverEdge={hoverEdge}
        tabBarInsertIndicator={tabBarInsertIndicator}
        dropAllowed={verdict.allowed}
        dropRejectReason={verdict.reason}
        maxPanes={maxPanes}
        onFocusGroup={onFocusGroup}
        onSelectTab={onSelectTab}
        onCloseTab={onCloseTab}
        onOpenNewTab={paneCount > 1 ? onOpenNewTab : undefined}
        newTabShortcut={newTabShortcut}
        onToggleMaximize={onToggleMaximize}
        onPointerDownTab={onPointerDownTab}
        onRegisterPaneElement={onRegisterPaneElement}
        onRegisterSlot={onRegisterSlot}
      />
    );
  }

  const isRow = node.dir === 'row';
  const isResizingThis = resizingSplitId === node.id;
  const isResettingThis = !isResizingThis && resettingSplitId === node.id;
  const percentA = Math.round(node.ratio * 100);
  const splitMotionClass = isResizingThis
    ? 'transition-none'
    : isResettingThis
      ? 'transition-[flex-grow] duration-[220ms] ease-[var(--ease-drawer)]'
      : undefined;

  return (
    <div
      ref={splitContainerRef}
      data-split-id={node.id}
      data-split-dir={node.dir}
      className={cn(
        'flex h-full min-h-0 w-full min-w-0',
        isRow ? 'flex-row' : 'flex-col',
      )}
    >
      <div
        style={{ flex: `${node.ratio} 1 0%` }}
        onTransitionEnd={(event) => {
          if (isResettingThis && event.propertyName === 'flex-grow') {
            onResetTransitionEnd(node.id);
          }
        }}
        className={cn('min-h-0 min-w-0', splitMotionClass)}
      >
        <SplitBranch
          node={node.a}
          tabs={tabs}
          protectedSessionTabId={protectedSessionTabId}
          hideSingleHeader={hideSingleHeader}
          paneCount={paneCount}
          focusedGroupId={focusedGroupId}
          maximizedGroupId={maximizedGroupId}
          resizingSplitId={resizingSplitId}
          resettingSplitId={resettingSplitId}
          isRealDragActive={isRealDragActive}
          visualDragTabId={visualDragTabId}
          draggedTabTitle={draggedTabTitle}
          effectiveHover={effectiveHover}
          evaluateDrop={evaluateDrop}
          maxPanes={maxPanes}
          onFocusGroup={onFocusGroup}
          onSelectTab={onSelectTab}
          onCloseTab={onCloseTab}
          onOpenNewTab={onOpenNewTab}
          newTabShortcut={newTabShortcut}
          onToggleMaximize={onToggleMaximize}
          onPointerDownTab={onPointerDownTab}
          onRegisterPaneElement={onRegisterPaneElement}
          onStartSplitResize={onStartSplitResize}
          onResetSplitRatio={onResetSplitRatio}
          onResetTransitionEnd={onResetTransitionEnd}
          onKeyboardResizeSplit={onKeyboardResizeSplit}
          onRegisterSlot={onRegisterSlot}
        />
      </div>

      {/* 无缝 1px 分割线（中心保留 6px 透明拖拽热区，0ms 贴手，双击平滑回弹 50/50） */}
      <div
        role="separator"
        tabIndex={maximizedGroupId ? -1 : 0}
        aria-hidden={Boolean(maximizedGroupId) || undefined}
        aria-orientation={isRow ? 'vertical' : 'horizontal'}
        aria-label={pick(SPLIT_WORKBENCH_COPY.resizeSplit)}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={percentA}
        title={pick(SPLIT_WORKBENCH_COPY.resetSplitHint)}
        data-testid={`split-resizer-${node.id}`}
        data-resizing={isResizingThis ? 'true' : 'false'}
        onPointerDown={(event) => {
          const container = splitContainerRef.current;
          if (!container) return;
          onStartSplitResize(node, container, event);
        }}
        onDoubleClick={() => {
          onResetSplitRatio(node.id);
        }}
        onKeyDown={(event) => {
          onKeyboardResizeSplit(node, event);
        }}
        className={cn(
          'group/sep relative z-10 shrink-0 bg-border outline-none select-none',
          isRow ? 'w-px cursor-col-resize' : 'h-px cursor-row-resize',
          isResizingThis && 'bg-ring',
          maximizedGroupId && 'pointer-events-none invisible',
        )}
      >
        <span
          aria-hidden="true"
          className={cn(
            'absolute',
            isRow
              ? 'inset-y-0 -left-[3px] w-[6px] cursor-col-resize'
              : 'inset-x-0 -top-[3px] h-[6px] cursor-row-resize',
          )}
        />
        <span
          aria-hidden="true"
          className={cn(
            'pointer-events-none absolute top-1/2 left-1/2 -translate-x-1/2 -translate-y-1/2 rounded-full transition-opacity duration-[120ms] ease-[var(--ease-out)]',
            isRow ? 'h-9 w-[3px]' : 'h-[3px] w-9',
            isResizingThis
              ? 'bg-ring opacity-90'
              : 'bg-ring opacity-0 group-hover/sep:opacity-60 group-focus-visible/sep:opacity-90',
          )}
        />
      </div>

      <div
        style={{ flex: `${1 - node.ratio} 1 0%` }}
        className={cn('min-h-0 min-w-0', splitMotionClass)}
      >
        <SplitBranch
          node={node.b}
          tabs={tabs}
          protectedSessionTabId={protectedSessionTabId}
          hideSingleHeader={hideSingleHeader}
          paneCount={paneCount}
          focusedGroupId={focusedGroupId}
          maximizedGroupId={maximizedGroupId}
          resizingSplitId={resizingSplitId}
          resettingSplitId={resettingSplitId}
          isRealDragActive={isRealDragActive}
          visualDragTabId={visualDragTabId}
          draggedTabTitle={draggedTabTitle}
          effectiveHover={effectiveHover}
          evaluateDrop={evaluateDrop}
          maxPanes={maxPanes}
          onFocusGroup={onFocusGroup}
          onSelectTab={onSelectTab}
          onCloseTab={onCloseTab}
          onOpenNewTab={onOpenNewTab}
          newTabShortcut={newTabShortcut}
          onToggleMaximize={onToggleMaximize}
          onPointerDownTab={onPointerDownTab}
          onRegisterPaneElement={onRegisterPaneElement}
          onStartSplitResize={onStartSplitResize}
          onResetSplitRatio={onResetSplitRatio}
          onResetTransitionEnd={onResetTransitionEnd}
          onKeyboardResizeSplit={onKeyboardResizeSplit}
          onRegisterSlot={onRegisterSlot}
        />
      </div>
    </div>
  );
}

interface SessionCanvasUiState {
  focusedGroupId: string | null;
  maximizedGroupId: string | null;
  compactActiveByGroup: ReadonlyMap<string, string>;
  compactRatioBySplit: ReadonlyMap<string, number>;
  narrowOverlayDismissed: boolean;
  narrowPreferredTabId: string | null;
}

const MAX_RETAINED_SESSION_UI_STATES = 32;
const EMPTY_STRING_MAP: ReadonlyMap<string, string> = new Map();
const EMPTY_NUMBER_MAP: ReadonlyMap<string, number> = new Map();

function createDefaultSessionCanvasUiState(
  initialFocusedGroupId: string | null,
): SessionCanvasUiState {
  return {
    focusedGroupId: initialFocusedGroupId,
    maximizedGroupId: null,
    compactActiveByGroup: EMPTY_STRING_MAP,
    compactRatioBySplit: EMPTY_NUMBER_MAP,
    narrowOverlayDismissed: false,
    narrowPreferredTabId: null,
  };
}

/**
 * 每会话 1–4 格二叉树分屏工作台画布组件。
 */
export function SplitWorkbenchCanvas({
  layout,
  onLayoutChange,
  onReorderTab,
  tabs,
  protectedSessionTabId,
  renderTabContent,
  viewportOverride,
  previewDrop = null,
  onBeforeCloseTab,
  onTabClosed,
  initialFocusedGroupId = null,
  onFocusedGroupChange,
  externalRevealSignal = 0,
  onOpenNewTab,
  isMac,
  onDuplicateCompareRejected,
  className,
}: SplitWorkbenchCanvasProps) {
  const { pick } = useI18n();
  const mac = isMac ?? detectIsMac();
  const newTabShortcut = mac ? '⌘T' : 'Ctrl+T';
  const canvasRef = useRef<HTMLDivElement>(null);
  const parkingRef = useRef<HTMLDivElement>(null);
  const lastInternalLayoutRef = useRef<LayoutNode | null>(null);
  const commitLayoutChange = useCallback(
    (next: LayoutNode) => {
      lastInternalLayoutRef.current = next;
      onLayoutChange(next);
    },
    [onLayoutChange],
  );

  const [measuredViewport, setMeasuredViewport] =
    useState<ViewportSize>(FALLBACK_VIEWPORT);

  // 所有与单会话绑定的局部 UI 态按 `protectedSessionTabId` 隔离存储，
  // 确保同 Bot Space 内切换会话首帧即读取干净状态、绝不串台，且不重建外层保活宿主。
  const [sessionUiByTab, setSessionUiByTab] = useState<
    ReadonlyMap<string, SessionCanvasUiState>
  >(() => new Map());

  const currentSessionUi = sessionUiByTab.get(protectedSessionTabId);
  const focusedGroupId = currentSessionUi
    ? currentSessionUi.focusedGroupId
    : initialFocusedGroupId;
  const maximizedGroupId = currentSessionUi?.maximizedGroupId ?? null;
  const narrowOverlayDismissed =
    currentSessionUi?.narrowOverlayDismissed ?? false;
  const narrowPreferredTabId = currentSessionUi?.narrowPreferredTabId ?? null;
  const compactActiveByGroup =
    currentSessionUi?.compactActiveByGroup ?? EMPTY_STRING_MAP;
  const compactRatioBySplit =
    currentSessionUi?.compactRatioBySplit ?? EMPTY_NUMBER_MAP;

  const updateCurrentSessionUi = useCallback(
    (updater: (prev: SessionCanvasUiState) => SessionCanvasUiState) => {
      setSessionUiByTab((prevMap) => {
        const base =
          prevMap.get(protectedSessionTabId) ??
          createDefaultSessionCanvasUiState(initialFocusedGroupId);
        const nextEntry = updater(base);
        if (nextEntry === base) return prevMap;
        const copy = new Map(prevMap);
        copy.delete(protectedSessionTabId);
        copy.set(protectedSessionTabId, nextEntry);
        while (copy.size > MAX_RETAINED_SESSION_UI_STATES) {
          const oldestKey = copy.keys().next().value;
          if (oldestKey === undefined) break;
          copy.delete(oldestKey);
        }
        return copy;
      });
    },
    [initialFocusedGroupId, protectedSessionTabId],
  );

  // 当外部 Store 主动更新当前会话聚焦分组（如 ⌘J 切换）时同步到当前会话局部态
  const lastSyncedInitialFocusRef = useRef<{
    sessionTabId: string;
    groupId: string | null;
  }>({ sessionTabId: protectedSessionTabId, groupId: initialFocusedGroupId });
  useEffect(() => {
    const prev = lastSyncedInitialFocusRef.current;
    lastSyncedInitialFocusRef.current = {
      sessionTabId: protectedSessionTabId,
      groupId: initialFocusedGroupId,
    };
    if (
      prev.sessionTabId === protectedSessionTabId &&
      prev.groupId === initialFocusedGroupId
    ) {
      return;
    }
    if (initialFocusedGroupId === null) return;
    updateCurrentSessionUi((entry) =>
      entry.focusedGroupId === initialFocusedGroupId
        ? entry
        : { ...entry, focusedGroupId: initialFocusedGroupId },
    );
  }, [initialFocusedGroupId, protectedSessionTabId, updateCurrentSessionUi]);

  const setFocusedGroupId = useCallback(
    (groupId: string) => {
      updateCurrentSessionUi((entry) =>
        entry.focusedGroupId === groupId
          ? entry
          : { ...entry, focusedGroupId: groupId },
      );
      onFocusedGroupChange?.(groupId);
    },
    [onFocusedGroupChange, updateCurrentSessionUi],
  );

  const setMaximizedGroupId = useCallback(
    (next: string | null | ((prev: string | null) => string | null)) => {
      updateCurrentSessionUi((entry) => {
        const resolved =
          typeof next === 'function' ? next(entry.maximizedGroupId) : next;
        return entry.maximizedGroupId === resolved
          ? entry
          : { ...entry, maximizedGroupId: resolved };
      });
    },
    [updateCurrentSessionUi],
  );

  const setNarrowOverlayDismissed = useCallback(
    (next: boolean | ((prev: boolean) => boolean)) => {
      updateCurrentSessionUi((entry) => {
        const resolved =
          typeof next === 'function'
            ? next(entry.narrowOverlayDismissed)
            : next;
        return entry.narrowOverlayDismissed === resolved
          ? entry
          : { ...entry, narrowOverlayDismissed: resolved };
      });
    },
    [updateCurrentSessionUi],
  );

  const setNarrowPreferredTabId = useCallback(
    (next: string | null | ((prev: string | null) => string | null)) => {
      updateCurrentSessionUi((entry) => {
        const resolved =
          typeof next === 'function' ? next(entry.narrowPreferredTabId) : next;
        return entry.narrowPreferredTabId === resolved
          ? entry
          : { ...entry, narrowPreferredTabId: resolved };
      });
    },
    [updateCurrentSessionUi],
  );

  const setCompactActiveByGroup = useCallback(
    (
      next:
        | ReadonlyMap<string, string>
        | ((prev: ReadonlyMap<string, string>) => ReadonlyMap<string, string>),
    ) => {
      updateCurrentSessionUi((entry) => {
        const resolved =
          typeof next === 'function' ? next(entry.compactActiveByGroup) : next;
        return entry.compactActiveByGroup === resolved
          ? entry
          : { ...entry, compactActiveByGroup: resolved };
      });
    },
    [updateCurrentSessionUi],
  );

  const setCompactRatioBySplit = useCallback(
    (
      next:
        | ReadonlyMap<string, number>
        | ((prev: ReadonlyMap<string, number>) => ReadonlyMap<string, number>),
    ) => {
      updateCurrentSessionUi((entry) => {
        const resolved =
          typeof next === 'function' ? next(entry.compactRatioBySplit) : next;
        return entry.compactRatioBySplit === resolved
          ? entry
          : { ...entry, compactRatioBySplit: resolved };
      });
    },
    [updateCurrentSessionUi],
  );

  const [dragState, setDragState] = useState<ActiveDragState | null>(null);
  const [hoverDrop, setHoverDrop] = useState<HoverDropTarget | null>(null);
  const [resizingSplitId, setResizingSplitId] = useState<string | null>(null);
  const [resettingSplitId, setResettingSplitId] = useState<string | null>(null);

  // 全部 DOM 槽位、叶格命中元素与恒定 Portal 宿主节点以 Map + ref 托管，严禁在 setState updater 内做 DOM 增删。
  const slotNodesRef = useRef<Map<string, HTMLDivElement>>(new Map());
  const tabHostsRef = useRef<Map<string, HTMLDivElement>>(new Map());
  const paneElementsRef = useRef<Map<string, HTMLElement>>(new Map());
  const headerElementsRef = useRef<Map<string, HTMLElement>>(new Map());
  const tabListElementsRef = useRef<Map<string, HTMLElement>>(new Map());
  const [portalHostSnapshot, setPortalHostSnapshot] = useState<
    ReadonlyMap<string, HTMLDivElement>
  >(() => new Map());
  const [slotSyncTick, setSlotSyncTick] = useState(0);

  const mountedRef = useRef(true);
  const resizeActiveRef = useRef(false);
  const dragActiveRef = useRef(false);
  const occlusionHeldRef = useRef(false);
  const activeSplitResizeCleanupRef = useRef<(() => void) | null>(null);
  const activeTabDragCleanupRef = useRef<(() => void) | null>(null);
  const activeTabDragKeyDownRef = useRef<
    ((event: KeyboardEvent) => void) | null
  >(null);
  const suppressClickAfterDragRef = useRef(false);
  const suppressClickTimerRef = useRef<number | null>(null);
  const pendingPostEscSuppressCleanupRef = useRef<(() => void) | null>(null);

  const clearSuppressClickReset = useCallback(() => {
    if (suppressClickTimerRef.current !== null) {
      window.clearTimeout(suppressClickTimerRef.current);
      suppressClickTimerRef.current = null;
    }
    pendingPostEscSuppressCleanupRef.current?.();
    pendingPostEscSuppressCleanupRef.current = null;
  }, []);

  const armSuppressClickAfterDrag = useCallback(() => {
    clearSuppressClickReset();
    suppressClickAfterDragRef.current = true;
    suppressClickTimerRef.current = window.setTimeout(() => {
      suppressClickTimerRef.current = null;
      suppressClickAfterDragRef.current = false;
    }, 0);
  }, [clearSuppressClickReset]);

  const holdSuppressClickUntilRelease = useCallback(
    (expectedPointerId: number) => {
      clearSuppressClickReset();
      suppressClickAfterDragRef.current = true;
      const matchesPointer = (incomingId: number): boolean =>
        typeof expectedPointerId !== 'number' ||
        expectedPointerId === 0 ||
        typeof incomingId !== 'number' ||
        incomingId === 0 ||
        incomingId === expectedPointerId;
      const detach = () => {
        if (pendingPostEscSuppressCleanupRef.current === detach) {
          pendingPostEscSuppressCleanupRef.current = null;
        }
        window.removeEventListener('pointerup', onRelease, true);
        window.removeEventListener('pointercancel', onRelease, true);
        window.removeEventListener('blur', onBlur);
      };
      const onRelease = (releaseEvent: PointerEvent) => {
        if (!matchesPointer(releaseEvent.pointerId)) return;
        detach();
        armSuppressClickAfterDrag();
      };
      const onBlur = () => {
        detach();
        armSuppressClickAfterDrag();
      };
      pendingPostEscSuppressCleanupRef.current = detach;
      window.addEventListener('pointerup', onRelease, true);
      window.addEventListener('pointercancel', onRelease, true);
      window.addEventListener('blur', onBlur);
    },
    [armSuppressClickAfterDrag, clearSuppressClickReset],
  );

  const syncNativeOcclusion = useCallback(() => {
    const shouldHold = resizeActiveRef.current || dragActiveRef.current;
    if (shouldHold && !occlusionHeldRef.current) {
      occlusionHeldRef.current = true;
      getOverlaysActions().pushNativeBrowserOcclusion();
    } else if (!shouldHold && occlusionHeldRef.current) {
      occlusionHeldRef.current = false;
      getOverlaysActions().popNativeBrowserOcclusion();
    }
  }, []);

  const clearActiveDrag = useCallback(() => {
    const cleanup = activeTabDragCleanupRef.current;
    activeTabDragCleanupRef.current = null;
    activeTabDragKeyDownRef.current = null;
    cleanup?.();
    dragActiveRef.current = false;
    syncNativeOcclusion();
    if (mountedRef.current) {
      setDragState(null);
      setHoverDrop(null);
    }
  }, [syncNativeOcclusion]);

  const registerPaneElement = useCallback(
    (
      groupId: string,
      kind: 'pane' | 'header' | 'tablist',
      element: HTMLElement | null,
    ) => {
      const targetMap =
        kind === 'pane'
          ? paneElementsRef.current
          : kind === 'header'
            ? headerElementsRef.current
            : tabListElementsRef.current;
      if (element === null) {
        targetMap.delete(groupId);
      } else {
        targetMap.set(groupId, element);
      }
    },
    [],
  );

  // 组件挂载/卸载生命周期守卫：兼容 StrictMode 重入，卸载时彻底释放拖拽、监听、遮挡计数与 Portal 宿主节点。
  useLayoutEffect(() => {
    mountedRef.current = true;
    const hosts = tabHostsRef.current;
    return () => {
      mountedRef.current = false;
      activeSplitResizeCleanupRef.current?.();
      activeSplitResizeCleanupRef.current = null;
      activeTabDragCleanupRef.current?.();
      activeTabDragCleanupRef.current = null;
      clearSuppressClickReset();
      suppressClickAfterDragRef.current = false;
      resizeActiveRef.current = false;
      dragActiveRef.current = false;
      if (occlusionHeldRef.current) {
        occlusionHeldRef.current = false;
        getOverlaysActions().popNativeBrowserOcclusion();
      }
      for (const hostElement of hosts.values()) {
        hostElement.remove();
      }
      hosts.clear();
    };
  }, [clearSuppressClickReset]);

  // 监测真实容器尺寸（传入 `viewportOverride` 时跳过 ResizeObserver）。
  useLayoutEffect(() => {
    if (viewportOverride) return;
    const element = canvasRef.current;
    if (!element) return;

    const measure = () => {
      const rect = element.getBoundingClientRect();
      if (rect.width > 0 && rect.height > 0) {
        setMeasuredViewport((prev) =>
          prev.width === Math.round(rect.width) &&
          prev.height === Math.round(rect.height)
            ? prev
            : {
                width: Math.round(rect.width),
                height: Math.round(rect.height),
              },
        );
      }
    };

    measure();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => {
      observer.disconnect();
    };
  }, [viewportOverride]);

  const effectiveViewport = viewportOverride ?? measuredViewport;
  const viewportMode: WorkbenchViewportMode = viewportOverride
    ? resolveWorkbenchViewportMode(viewportOverride.width)
    : resolveLiveCanvasViewportMode(measuredViewport.width);
  const maxPanes = viewportMode === 'compact' ? COMPACT_MAX_PANES : MAX_PANES;

  // `960–1279px` 下经 `compactLayoutToMaxPanes` 派生最多 2 格视图并叠加局部覆写，绝不回写压扁原树。
  const baseCompactLayout = useMemo(
    () =>
      viewportMode === 'compact'
        ? compactLayoutToMaxPanes(
            layout,
            protectedSessionTabId,
            COMPACT_MAX_PANES,
          )
        : layout,
    [layout, protectedSessionTabId, viewportMode],
  );

  const effectiveLayout = useMemo(
    () =>
      viewportMode === 'compact'
        ? applyCompactViewOverrides(
            baseCompactLayout,
            compactActiveByGroup,
            compactRatioBySplit,
          )
        : layout,
    [
      viewportMode,
      baseCompactLayout,
      compactActiveByGroup,
      compactRatioBySplit,
      layout,
    ],
  );

  const groups = useMemo(() => listGroups(effectiveLayout), [effectiveLayout]);
  const paneCount = countPanes(effectiveLayout);

  const hideSingleHeader =
    viewportMode !== 'narrow' &&
    isSingleSessionOnly(effectiveLayout) &&
    effectiveLayout.type === 'group' &&
    effectiveLayout.tabs[0] === protectedSessionTabId;

  const effectiveMaximizedGroupId =
    viewportMode !== 'narrow' &&
    paneCount > 1 &&
    maximizedGroupId &&
    groups.some((group) => group.id === maximizedGroupId)
      ? maximizedGroupId
      : null;

  // `<960px` 窄屏覆盖态派生数据（过滤无效孤立标签）。
  const sideTabIds = useMemo(
    () => extractSideTabIds(layout, protectedSessionTabId, tabs),
    [layout, protectedSessionTabId, tabs],
  );
  const activeNarrowSideTabId = useMemo(
    () =>
      resolveActiveSideTabId(
        layout,
        protectedSessionTabId,
        narrowPreferredTabId,
        tabs,
      ),
    [layout, protectedSessionTabId, narrowPreferredTabId, tabs],
  );
  // 外部 Store 变更布局（如顶栏 `+` / `⌘T` / 启动器原地或右侧拆屏提升 / `⌘J`）或递增外部唤起信号时，
  // 同步复位窄屏浮层关闭态与首选页签、紧凑态 `compactActiveByGroup` 覆写与单格放大态 `maximizedGroupId`，
  // 确保新开或被聚焦的页签（含右侧拆屏新格）立即可见而不被旧局部态遮挡。
  const prevExternalSyncRef = useRef<{
    sessionTabId: string;
    layout: LayoutNode;
    externalRevealSignal: number;
  }>({
    sessionTabId: protectedSessionTabId,
    layout,
    externalRevealSignal,
  });
  useEffect(() => {
    const prev = prevExternalSyncRef.current;
    prevExternalSyncRef.current = {
      sessionTabId: protectedSessionTabId,
      layout,
      externalRevealSignal,
    };

    if (prev.sessionTabId !== protectedSessionTabId) {
      return;
    }

    const layoutChangedExternally =
      prev.layout !== layout && layout !== lastInternalLayoutRef.current;
    const revealSignalChanged =
      prev.externalRevealSignal !== externalRevealSignal &&
      externalRevealSignal > 0;
    if (!layoutChangedExternally && !revealSignalChanged) {
      return;
    }

    const prevGroups = listGroups(prev.layout);
    const nextGroups = listGroups(layout);
    const prevTabIds = new Set<string>();
    const prevActiveByGroup = new Map<string, string>();
    for (const group of prevGroups) {
      prevActiveByGroup.set(group.id, group.active);
      for (const tabId of group.tabs) {
        prevTabIds.add(tabId);
      }
    }

    const nextTabIds = new Set<string>();
    const addedTabs: string[] = [];
    for (const group of nextGroups) {
      for (const tabId of group.tabs) {
        nextTabIds.add(tabId);
        if (!prevTabIds.has(tabId)) {
          addedTabs.push(tabId);
        }
      }
    }

    const preferredGroup = initialFocusedGroupId
      ? (nextGroups.find((g) => g.id === initialFocusedGroupId) ?? null)
      : null;

    let targetTabId: string | null = null;
    if (addedTabs.length > 0) {
      if (preferredGroup) {
        if (addedTabs.includes(preferredGroup.active)) {
          targetTabId = preferredGroup.active;
        } else {
          targetTabId =
            preferredGroup.tabs.find((id) => addedTabs.includes(id)) ?? null;
        }
      }
      if (!targetTabId) {
        targetTabId =
          addedTabs.find((id) => id !== protectedSessionTabId) ??
          addedTabs[0] ??
          null;
      }
    } else if (layoutChangedExternally) {
      if (
        preferredGroup &&
        prevActiveByGroup.get(preferredGroup.id) !== preferredGroup.active
      ) {
        targetTabId = preferredGroup.active;
      } else {
        const changedGroup = nextGroups.find(
          (g) => prevActiveByGroup.get(g.id) !== g.active,
        );
        targetTabId = changedGroup?.active ?? null;
      }
    }

    if (!targetTabId && revealSignalChanged) {
      const isLauncherId = (tabId: string): boolean =>
        getOwnTab(tabs, tabId)?.kind === 'launcher' ||
        tabId.startsWith('launcher:');
      if (preferredGroup) {
        if (isLauncherId(preferredGroup.active)) {
          targetTabId = preferredGroup.active;
        } else {
          targetTabId =
            preferredGroup.tabs.find(isLauncherId) ?? preferredGroup.active;
        }
      } else {
        const launcherGroup = nextGroups.find((g) => g.tabs.some(isLauncherId));
        targetTabId =
          launcherGroup?.tabs.find(isLauncherId) ??
          nextGroups[0]?.active ??
          null;
      }
    }

    const compactedPrev = compactLayoutToMaxPanes(
      prev.layout,
      protectedSessionTabId,
      COMPACT_MAX_PANES,
    );
    const compactedNext = compactLayoutToMaxPanes(
      layout,
      protectedSessionTabId,
      COMPACT_MAX_PANES,
    );
    const compactedNextGroups = listGroups(compactedNext);
    const compactedTabsByGroup = new Map<string, ReadonlySet<string>>(
      compactedNextGroups.map((g) => [g.id, new Set(g.tabs)]),
    );

    const prevVisibleView =
      viewportMode === 'compact' ? compactedPrev : prev.layout;
    const nextVisibleView = viewportMode === 'compact' ? compactedNext : layout;
    const paneCountGrew =
      countPanes(nextVisibleView) > countPanes(prevVisibleView);

    updateCurrentSessionUi((entry) => {
      // 1. 清理紧凑态过期的 compactActiveByGroup 覆写，并确保目标页签在紧凑视图中立即可见
      let nextCompactActive: ReadonlyMap<string, string> =
        entry.compactActiveByGroup;
      let mutableCompactActive: Map<string, string> | null = null;
      const getMutableCompactActive = (): Map<string, string> => {
        if (mutableCompactActive === null) {
          mutableCompactActive = new Map(entry.compactActiveByGroup);
          nextCompactActive = mutableCompactActive;
        }
        return mutableCompactActive;
      };

      for (const [gid, tid] of entry.compactActiveByGroup) {
        const validTabs = compactedTabsByGroup.get(gid);
        if (!validTabs || !validTabs.has(tid)) {
          getMutableCompactActive().delete(gid);
        }
      }

      if (targetTabId) {
        const compactTargetGroup = findGroupByTab(compactedNext, targetTabId);
        if (compactTargetGroup) {
          if (compactTargetGroup.active === targetTabId) {
            if (nextCompactActive.has(compactTargetGroup.id)) {
              getMutableCompactActive().delete(compactTargetGroup.id);
            }
          } else if (
            nextCompactActive.get(compactTargetGroup.id) !== targetTabId
          ) {
            getMutableCompactActive().set(compactTargetGroup.id, targetTabId);
          }
        }
      }

      // 2. 复位窄屏浮层关闭态与首选页签
      let nextNarrowPreferred = entry.narrowPreferredTabId;
      let nextNarrowDismissed = entry.narrowOverlayDismissed;
      if (targetTabId && targetTabId !== protectedSessionTabId) {
        nextNarrowPreferred = targetTabId;
        nextNarrowDismissed = false;
      } else if (nextNarrowPreferred && !nextTabIds.has(nextNarrowPreferred)) {
        nextNarrowPreferred = null;
      }

      // 3. 复位单格放大态（当新开/提升页签落入其他分屏或外部新增分屏格时退出放大态）
      let nextMaximizedGroupId = entry.maximizedGroupId;
      if (nextMaximizedGroupId !== null) {
        const visibleTargetGroup = targetTabId
          ? findGroupByTab(nextVisibleView, targetTabId)
          : preferredGroup
            ? (listGroups(nextVisibleView).find(
                (g) => g.id === preferredGroup.id,
              ) ?? null)
            : null;
        if (
          paneCountGrew ||
          (visibleTargetGroup &&
            visibleTargetGroup.id !== nextMaximizedGroupId) ||
          (!visibleTargetGroup && (addedTabs.length > 0 || revealSignalChanged))
        ) {
          nextMaximizedGroupId = null;
        }
      }

      // 4. 同步聚焦分屏 ID
      let nextFocusedGroupId = entry.focusedGroupId;
      const visibleFocusGroupId = targetTabId
        ? (findGroupByTab(nextVisibleView, targetTabId)?.id ?? null)
        : preferredGroup &&
            listGroups(nextVisibleView).some((g) => g.id === preferredGroup.id)
          ? preferredGroup.id
          : null;
      if (visibleFocusGroupId) {
        nextFocusedGroupId = visibleFocusGroupId;
      }

      if (
        nextCompactActive === entry.compactActiveByGroup &&
        nextNarrowPreferred === entry.narrowPreferredTabId &&
        nextNarrowDismissed === entry.narrowOverlayDismissed &&
        nextMaximizedGroupId === entry.maximizedGroupId &&
        nextFocusedGroupId === entry.focusedGroupId
      ) {
        return entry;
      }

      return {
        ...entry,
        compactActiveByGroup: nextCompactActive,
        narrowPreferredTabId: nextNarrowPreferred,
        narrowOverlayDismissed: nextNarrowDismissed,
        maximizedGroupId: nextMaximizedGroupId,
        focusedGroupId: nextFocusedGroupId,
      };
    });
  }, [
    externalRevealSignal,
    initialFocusedGroupId,
    layout,
    protectedSessionTabId,
    tabs,
    updateCurrentSessionUi,
    viewportMode,
  ]);

  const showNarrowOverlay =
    viewportMode === 'narrow' &&
    activeNarrowSideTabId !== null &&
    !narrowOverlayDismissed;

  // 切入窄屏态或切换当前主会话时中止任何进行中的分割线拖拽或标签拖拽，防止蒙层或监听泄漏。
  useEffect(() => {
    if (viewportMode !== 'narrow') return;
    activeSplitResizeCleanupRef.current?.();
    clearActiveDrag();
  }, [viewportMode, clearActiveDrag]);

  useEffect(() => {
    activeSplitResizeCleanupRef.current?.();
    clearActiveDrag();
    setResettingSplitId(null);
  }, [protectedSessionTabId, clearActiveDrag]);

  // 源标签在拖拽期间被外部关闭或移除时立即安全中止，防止残留幽灵遮罩。
  useEffect(() => {
    if (!dragState) return;
    if (!findGroupByTab(effectiveLayout, dragState.tabId)) {
      clearActiveDrag();
    }
  }, [dragState, effectiveLayout, clearActiveDrag]);

  // 全局 `Esc` 还原放大单格或关闭窄屏旁栏覆盖（完整守卫浮层 / inert / 输入控件 / 终端 / IME / 修饰键）。
  useGlobalKeydown(
    (event) => {
      if (!shouldHandleWorkbenchEscape(event, canvasRef.current)) return;
      if (effectiveMaximizedGroupId) {
        event.preventDefault();
        setMaximizedGroupId(null);
      } else if (showNarrowOverlay) {
        event.preventDefault();
        setNarrowOverlayDismissed(true);
      }
    },
    {
      enabled: Boolean(effectiveMaximizedGroupId || showNarrowOverlay),
      scopeRef: canvasRef,
    },
  );

  // 指针拖拽分屏标签期间捕获 `Esc` 即刻中止拖拽。
  useGlobalKeydown(
    (event) => {
      activeTabDragKeyDownRef.current?.(event);
    },
    {
      capture: true,
      scopeRef: canvasRef,
      allowInEditable: true,
      allowWhenModalOpen: true,
    },
  );

  const registerSlot = useCallback(
    (slotId: string, element: HTMLDivElement | null) => {
      const map = slotNodesRef.current;
      if (element === null) {
        if (!map.has(slotId)) return;
        map.delete(slotId);
      } else {
        if (map.get(slotId) === element) return;
        map.set(slotId, element);
      }
      setSlotSyncTick((tick) => tick + 1);
    },
    [],
  );

  // 布局纯函数写操作封装：compact 模式下始终保护外部原 3–4 格布局树不被压扁。
  const handleOpenTool = useCallback(
    (tabId: string) => {
      const contentViewport = computeCanvasContentViewport(effectiveViewport);
      const next = openToolTab(
        layout,
        protectedSessionTabId,
        tabId,
        viewportMode === 'wide' ? contentViewport : undefined,
        SPLIT_GUTTER_SIZE,
      );
      if (next !== layout) {
        commitLayoutChange(next);
      }
      if (viewportMode === 'compact') {
        const compactedNext = compactLayoutToMaxPanes(
          next,
          protectedSessionTabId,
          COMPACT_MAX_PANES,
        );
        const targetGroup = findGroupByTab(compactedNext, tabId);
        if (targetGroup) {
          setCompactActiveByGroup((prev) => {
            const copy = new Map(prev);
            copy.set(targetGroup.id, tabId);
            return copy;
          });
          setFocusedGroupId(targetGroup.id);
        }
      }
      if (viewportMode === 'narrow') {
        setNarrowPreferredTabId(tabId);
        setNarrowOverlayDismissed(false);
      }
      // 放大态下若目标落入非当前放大格，立即退出放大态确保新开内容立即可见。
      if (effectiveMaximizedGroupId) {
        const nextView =
          viewportMode === 'compact'
            ? compactLayoutToMaxPanes(
                next,
                protectedSessionTabId,
                COMPACT_MAX_PANES,
              )
            : next;
        const targetGroup = findGroupByTab(nextView, tabId);
        if (!targetGroup || targetGroup.id !== effectiveMaximizedGroupId) {
          setMaximizedGroupId(null);
        }
      }
    },
    [
      effectiveViewport,
      layout,
      protectedSessionTabId,
      viewportMode,
      commitLayoutChange,
      effectiveMaximizedGroupId,
      setCompactActiveByGroup,
      setFocusedGroupId,
      setMaximizedGroupId,
      setNarrowOverlayDismissed,
      setNarrowPreferredTabId,
    ],
  );

  const handleOpenCompare = useCallback(
    (otherSessionTabId: string) => {
      if (
        otherSessionTabId === protectedSessionTabId ||
        findGroupByTab(layout, otherSessionTabId) !== null
      ) {
        onDuplicateCompareRejected?.(otherSessionTabId);
      }
      const contentViewport = computeCanvasContentViewport(effectiveViewport);
      const next = openCompareSession(
        layout,
        protectedSessionTabId,
        otherSessionTabId,
        viewportMode === 'wide' ? contentViewport : undefined,
        SPLIT_GUTTER_SIZE,
      );
      if (next !== layout) {
        commitLayoutChange(next);
      }
      if (
        viewportMode === 'compact' &&
        otherSessionTabId !== protectedSessionTabId
      ) {
        const compactedNext = compactLayoutToMaxPanes(
          next,
          protectedSessionTabId,
          COMPACT_MAX_PANES,
        );
        const targetGroup = findGroupByTab(compactedNext, otherSessionTabId);
        if (targetGroup) {
          setCompactActiveByGroup((prev) => {
            const copy = new Map(prev);
            copy.set(targetGroup.id, otherSessionTabId);
            return copy;
          });
          setFocusedGroupId(targetGroup.id);
        }
      }
      if (
        viewportMode === 'narrow' &&
        otherSessionTabId !== protectedSessionTabId
      ) {
        setNarrowPreferredTabId(otherSessionTabId);
        setNarrowOverlayDismissed(false);
      }
      if (effectiveMaximizedGroupId) {
        const nextView =
          viewportMode === 'compact'
            ? compactLayoutToMaxPanes(
                next,
                protectedSessionTabId,
                COMPACT_MAX_PANES,
              )
            : next;
        const targetGroup = findGroupByTab(nextView, otherSessionTabId);
        if (!targetGroup || targetGroup.id !== effectiveMaximizedGroupId) {
          setMaximizedGroupId(null);
        }
      }
    },
    [
      layout,
      protectedSessionTabId,
      effectiveViewport,
      viewportMode,
      commitLayoutChange,
      onDuplicateCompareRejected,
      effectiveMaximizedGroupId,
      setCompactActiveByGroup,
      setFocusedGroupId,
      setMaximizedGroupId,
      setNarrowOverlayDismissed,
      setNarrowPreferredTabId,
    ],
  );

  const handleCloseTab = useCallback(
    (tabId: string) => {
      if (tabId === protectedSessionTabId) return;
      if (onBeforeCloseTab && !onBeforeCloseTab(tabId)) {
        return;
      }
      const next = closeTab(layout, tabId, protectedSessionTabId);
      if (next !== layout) {
        commitLayoutChange(next);
        onTabClosed?.(tabId);
      }
    },
    [
      layout,
      protectedSessionTabId,
      onBeforeCloseTab,
      commitLayoutChange,
      onTabClosed,
    ],
  );

  const handleSelectTab = useCallback(
    (groupId: string, tabId: string) => {
      if (suppressClickAfterDragRef.current) {
        suppressClickAfterDragRef.current = false;
        clearSuppressClickReset();
        return;
      }
      setFocusedGroupId(groupId);
      if (viewportMode === 'compact') {
        setCompactActiveByGroup((prev) => {
          if (prev.get(groupId) === tabId) return prev;
          const copy = new Map(prev);
          copy.set(groupId, tabId);
          return copy;
        });
        // 同步更新原布局树对应叶分组的 active，但绝不把压扁的 2 格树写回 onLayoutChange。
        const originalGroup = findGroupByTab(layout, tabId);
        if (originalGroup && originalGroup.active !== tabId) {
          const nextOriginal = setActiveTabInGroup(
            layout,
            originalGroup.id,
            tabId,
          );
          if (nextOriginal !== layout) {
            commitLayoutChange(nextOriginal);
          }
        }
        return;
      }

      const next = setActiveTabInGroup(layout, groupId, tabId);
      if (next !== layout) {
        commitLayoutChange(next);
      }
    },
    [
      clearSuppressClickReset,
      viewportMode,
      layout,
      commitLayoutChange,
      setCompactActiveByGroup,
      setFocusedGroupId,
    ],
  );

  const handleToggleMaximize = useCallback(
    (groupId: string) => {
      setMaximizedGroupId((prev) => (prev === groupId ? null : groupId));
    },
    [setMaximizedGroupId],
  );

  // 同步最新引用供 Pointer 拖拽与分割线缩放回调使用，避免闭包陈旧。
  const latestLayoutRef = useRef(layout);
  const latestEffectiveLayoutRef = useRef(effectiveLayout);
  const latestViewportRef = useRef(effectiveViewport);
  const latestModeRef = useRef(viewportMode);
  const latestMaxPanesRef = useRef(maxPanes);
  const latestMaximizedGroupIdRef = useRef(effectiveMaximizedGroupId);
  const latestOnLayoutChangeRef = useRef(commitLayoutChange);
  const latestOnReorderTabRef = useRef(onReorderTab);
  useLayoutEffect(() => {
    latestLayoutRef.current = layout;
    latestEffectiveLayoutRef.current = effectiveLayout;
    latestViewportRef.current = effectiveViewport;
    latestModeRef.current = viewportMode;
    latestMaxPanesRef.current = maxPanes;
    latestMaximizedGroupIdRef.current = effectiveMaximizedGroupId;
    latestOnLayoutChangeRef.current = commitLayoutChange;
    latestOnReorderTabRef.current = onReorderTab;
  });

  // 分离真实 Pointer 拖拽态与受控预演态：视觉让位共用 `canDropTab`，护罩仅真实拖拽挂载。
  const isRealDragActive = dragState !== null;
  const visualDragTabId = dragState?.tabId ?? previewDrop?.tabId ?? null;
  const effectiveHover: HoverDropTarget | null =
    dragState && hoverDrop
      ? hoverDrop
      : previewDrop
        ? {
            kind: 'pane',
            targetGroupId: previewDrop.targetGroupId,
            edge: previewDrop.edge,
          }
        : null;

  const evaluateDrop = useCallback(
    (
      targetGroupId: string,
      edge: DropEdge,
    ): { allowed: boolean; reason?: DropRejectReason } => {
      if (!visualDragTabId) {
        return { allowed: false, reason: 'invalid' };
      }
      const contentViewport = computeCanvasContentViewport(effectiveViewport);
      return canDropTab(
        effectiveLayout,
        visualDragTabId,
        targetGroupId,
        edge,
        contentViewport,
        maxPanes,
        SPLIT_GUTTER_SIZE,
      );
    },
    [visualDragTabId, effectiveLayout, effectiveViewport, maxPanes],
  );

  /**
   * 按当前指针坐标依次命中可见分屏的 TabBar 排序区或面板主体四边 25% / 中心区。
   * 直接基于已注册 DOM 矩形计算，摆脱 `elementsFromPoint` 限制，透明护罩覆盖时仍可精准命中。
   */
  const resolvePointerDropTarget = useCallback(
    (
      clientX: number,
      clientY: number,
      tabId: string,
      sourceGroupId: string,
    ): HoverDropTarget | null => {
      const activeLayout = latestEffectiveLayoutRef.current;
      const maxGroupId = latestMaximizedGroupIdRef.current;
      const visibleGroups = listGroups(activeLayout);

      // 1. 优先命中任意可见分屏的 TabBar 区域（支持同栏重排与跨栏插入指定位置）
      for (const group of visibleGroups) {
        if (maxGroupId && group.id !== maxGroupId) continue;
        const headerEl = headerElementsRef.current.get(group.id);
        const tabListEl = tabListElementsRef.current.get(group.id);
        if (!headerEl || !tabListEl) continue;

        const headerRect = headerEl.getBoundingClientRect();
        const tabListRect = tabListEl.getBoundingClientRect();
        const hitLeft =
          tabListRect.width > 0 ? tabListRect.left : headerRect.left;
        const hitRight =
          tabListRect.width > 0 ? tabListRect.right : headerRect.right;
        const hitTop = headerRect.height > 0 ? headerRect.top : tabListRect.top;
        const hitBottom =
          headerRect.height > 0 ? headerRect.bottom : tabListRect.bottom;

        if (
          hitRight <= hitLeft ||
          hitBottom <= hitTop ||
          clientX < hitLeft ||
          clientX > hitRight ||
          clientY < hitTop ||
          clientY > hitBottom
        ) {
          continue;
        }

        const tabEls = Array.from(
          tabListEl.querySelectorAll<HTMLElement>('[data-tab-id]'),
        );
        const tabRects = tabEls.map((el) => el.getBoundingClientRect());
        const insertIndex = resolveTabBarInsertIndex(clientX, tabRects);

        // 同栏落回原位（自身前或自身紧邻后）视为无变更，不渲染多余指示线
        if (group.id === sourceGroupId) {
          const fromIndex = group.tabs.indexOf(tabId);
          if (
            fromIndex >= 0 &&
            (insertIndex === fromIndex || insertIndex === fromIndex + 1)
          ) {
            return null;
          }
        }

        const baseLeft =
          tabListRect.width > 0 ? tabListRect.left : headerRect.left;
        const scrollLeft = tabListEl.scrollLeft || 0;
        let indicatorX = 2;
        if (tabRects.length > 0) {
          if (insertIndex <= 0) {
            indicatorX = Math.max(
              1,
              (tabRects[0]?.left ?? baseLeft) - baseLeft + scrollLeft,
            );
          } else if (insertIndex >= tabRects.length) {
            const last = tabRects[tabRects.length - 1];
            indicatorX = Math.max(
              1,
              (last ? last.right : baseLeft) - baseLeft + scrollLeft + 2,
            );
          } else {
            const prev = tabRects[insertIndex - 1];
            const next = tabRects[insertIndex];
            const gapMid =
              prev && next
                ? (prev.right + next.left) / 2
                : (next?.left ?? baseLeft);
            indicatorX = Math.max(1, gapMid - baseLeft + scrollLeft);
          }
        }

        return {
          kind: 'tabbar',
          targetGroupId: group.id,
          insertIndex,
          indicatorX,
        };
      }

      // 2. 命中可见分屏主体区域：四边 25% 热区触发拆格，中心 50% 触发并入
      for (const group of visibleGroups) {
        if (maxGroupId && group.id !== maxGroupId) continue;
        const paneEl = paneElementsRef.current.get(group.id);
        if (!paneEl) continue;
        const paneRect = paneEl.getBoundingClientRect();
        if (
          paneRect.width <= 0 ||
          paneRect.height <= 0 ||
          clientX < paneRect.left ||
          clientX > paneRect.right ||
          clientY < paneRect.top ||
          clientY > paneRect.bottom
        ) {
          continue;
        }
        const headerRect = headerElementsRef.current
          .get(group.id)
          ?.getBoundingClientRect();
        const bodyTop =
          headerRect &&
          headerRect.height > 0 &&
          headerRect.bottom >= paneRect.top &&
          headerRect.bottom < paneRect.bottom
            ? headerRect.bottom
            : paneRect.top;
        const bodyRect = {
          left: paneRect.left,
          top: bodyTop,
          width: paneRect.width,
          height: Math.max(1, paneRect.bottom - bodyTop),
        };
        const edge = resolveDropEdge(clientX, clientY, bodyRect);
        return {
          kind: 'pane',
          targetGroupId: group.id,
          edge,
        };
      }

      return null;
    },
    [],
  );

  /** 提交一次 Pointer 标签拖拽落点（同栏重排、跨栏 TabBar 指定位置插入、四向拆格或中心合并）。 */
  const commitPointerDrop = useCallback(
    (tabId: string, sourceGroupId: string, target: HoverDropTarget | null) => {
      if (!target) return;

      const currentEffective = latestEffectiveLayoutRef.current;
      const currentOriginal = latestLayoutRef.current;
      const currentMode = latestModeRef.current;
      const currentMaxPanes = latestMaxPanesRef.current;
      const contentViewport = computeCanvasContentViewport(
        latestViewportRef.current,
      );

      if (target.kind === 'tabbar') {
        if (target.targetGroupId === sourceGroupId) {
          const group = listGroups(currentEffective).find(
            (g) => g.id === sourceGroupId,
          );
          if (!group) return;
          const fromIndex = group.tabs.indexOf(tabId);
          if (fromIndex < 0) return;
          const finalIndex =
            target.insertIndex > fromIndex
              ? target.insertIndex - 1
              : target.insertIndex;
          if (finalIndex === fromIndex) return;

          if (currentMode !== 'compact') {
            if (latestOnReorderTabRef.current) {
              latestOnReorderTabRef.current(sourceGroupId, tabId, finalIndex);
            } else {
              const reordered = reorderTabInGroup(
                currentOriginal,
                sourceGroupId,
                tabId,
                finalIndex,
              );
              if (reordered !== currentOriginal) {
                latestOnLayoutChangeRef.current(reordered);
              }
            }
            return;
          }

          // compact 视图下按重排后序列映射原树同组内标签的相对索引，避免其它被折入分组偏移导致错位或空操作
          const originalGroup = findGroupByTab(currentOriginal, tabId);
          if (originalGroup && originalGroup.tabs.length > 1) {
            const compactReordered = [...group.tabs];
            compactReordered.splice(fromIndex, 1);
            compactReordered.splice(finalIndex, 0, tabId);
            const originalTabSet = new Set(originalGroup.tabs);
            const alignedOriginalTabs = compactReordered.filter((id) =>
              originalTabSet.has(id),
            );
            const alignedTargetIndex = alignedOriginalTabs.indexOf(tabId);
            if (alignedTargetIndex >= 0) {
              const reordered = reorderTabInGroup(
                currentOriginal,
                originalGroup.id,
                tabId,
                alignedTargetIndex,
              );
              if (reordered !== currentOriginal) {
                latestOnLayoutChangeRef.current(reordered);
              }
            }
          }
          return;
        }

        // 跨栏插入到目标分屏 TabBar 的指定索引位置
        const baseTree =
          currentMode === 'compact' ? currentOriginal : currentEffective;
        const effectiveCap =
          currentMode === 'compact' ? MAX_PANES : currentMaxPanes;
        const next = moveTab(
          baseTree,
          tabId,
          target.targetGroupId,
          'center',
          contentViewport,
          effectiveCap,
          SPLIT_GUTTER_SIZE,
          target.insertIndex,
        );
        if (next !== baseTree) {
          latestOnLayoutChangeRef.current(next);
          setFocusedGroupId(target.targetGroupId);
          setMaximizedGroupId(null);
        }
        return;
      }

      // 面板四边拆格或中心合并
      const verdict = canDropTab(
        currentEffective,
        tabId,
        target.targetGroupId,
        target.edge,
        contentViewport,
        currentMaxPanes,
        SPLIT_GUTTER_SIZE,
      );
      if (!verdict.allowed) return;

      const baseTree =
        currentMode === 'compact' ? currentOriginal : currentEffective;
      const effectiveCap =
        currentMode === 'compact' ? MAX_PANES : currentMaxPanes;
      const next = moveTab(
        baseTree,
        tabId,
        target.targetGroupId,
        target.edge,
        contentViewport,
        effectiveCap,
        SPLIT_GUTTER_SIZE,
      );
      if (next !== baseTree) {
        latestOnLayoutChangeRef.current(next);
        const destGroup = findGroupByTab(next, tabId);
        if (destGroup) {
          setFocusedGroupId(destGroup.id);
        }
        setMaximizedGroupId(null);
      }
    },
    [setFocusedGroupId, setMaximizedGroupId],
  );

  const handlePointerDownTab = useCallback(
    (event: ReactPointerEvent<HTMLElement>, groupId: string, tabId: string) => {
      // 仅响应主键，且绝不干扰标签关闭按钮（×）点击
      if (event.button !== 0) return;
      if (
        event.target instanceof Element &&
        event.target.closest('[data-tab-close="true"]')
      ) {
        return;
      }

      // 清理上一次拖拽监听与遗留的 click 抑制状态（确保新一轮点击绝不受前次拖拽残影影响）
      activeTabDragCleanupRef.current?.();
      activeTabDragCleanupRef.current = null;
      clearSuppressClickReset();
      suppressClickAfterDragRef.current = false;

      const pointerId = event.pointerId;
      const startX = event.clientX;
      const startY = event.clientY;
      let dragStarted = false;
      let finished = false;
      let lastHover: HoverDropTarget | null = null;

      const matchesPointer = (incomingId: number): boolean =>
        typeof pointerId !== 'number' ||
        pointerId === 0 ||
        typeof incomingId !== 'number' ||
        incomingId === 0 ||
        incomingId === pointerId;

      const updateHover = (next: HoverDropTarget | null) => {
        const same =
          lastHover === next ||
          (lastHover !== null &&
            next !== null &&
            lastHover.kind === next.kind &&
            lastHover.targetGroupId === next.targetGroupId &&
            (lastHover.kind === 'pane' && next.kind === 'pane'
              ? lastHover.edge === next.edge
              : lastHover.kind === 'tabbar' && next.kind === 'tabbar'
                ? lastHover.insertIndex === next.insertIndex &&
                  Math.abs(lastHover.indicatorX - next.indicatorX) < 0.5
                : false));
        if (same) return;
        lastHover = next;
        if (mountedRef.current) {
          setHoverDrop(next);
        }
      };

      const cleanupListeners = (
        reason: 'release' | 'escape' | 'cancel' = 'cancel',
      ) => {
        if (finished) return;
        finished = true;
        if (activeTabDragCleanupRef.current === cleanupListeners) {
          activeTabDragCleanupRef.current = null;
        }
        window.removeEventListener('pointermove', handlePointerMove);
        window.removeEventListener('pointerup', handlePointerUp);
        window.removeEventListener('pointercancel', handlePointerCancel);
        window.removeEventListener('blur', handleCancelDrag);
        window.removeEventListener('contextmenu', handleCancelDrag, true);
        if (activeTabDragKeyDownRef.current === handleDragKeyDown) {
          activeTabDragKeyDownRef.current = null;
        }
        if (dragStarted) {
          // 拖拽结束时再置位 click 抑制：普通松手在下一宏任务复位，按 Esc 取消时持续守卫至按键松开后再复位，
          // 避免耗时超过 4ms 的拖拽或按 Esc 后在原标签松手误触发 handleSelectTab。
          if (reason === 'escape') {
            holdSuppressClickUntilRelease(pointerId);
          } else {
            armSuppressClickAfterDrag();
          }
          dragActiveRef.current = false;
          syncNativeOcclusion();
          if (mountedRef.current) {
            setDragState(null);
            setHoverDrop(null);
          }
        }
      };

      const handleCancelDrag = () => {
        cleanupListeners('cancel');
      };

      const handleDragKeyDown = (keyEvent: KeyboardEvent) => {
        if (keyEvent.key !== 'Escape') return;
        if (dragStarted) {
          keyEvent.preventDefault();
          keyEvent.stopImmediatePropagation();
        }
        cleanupListeners('escape');
      };

      const handlePointerMove = (moveEvent: PointerEvent) => {
        if (!matchesPointer(moveEvent.pointerId)) return;

        if (!dragStarted) {
          const distance = Math.hypot(
            moveEvent.clientX - startX,
            moveEvent.clientY - startY,
          );
          if (distance < TAB_DRAG_THRESHOLD_PX) {
            return;
          }
          dragStarted = true;
          dragActiveRef.current = true;
          syncNativeOcclusion();
        }

        moveEvent.preventDefault();
        if (mountedRef.current) {
          setDragState({
            tabId,
            sourceGroupId: groupId,
            clientX: moveEvent.clientX,
            clientY: moveEvent.clientY,
          });
        }
        const hit = resolvePointerDropTarget(
          moveEvent.clientX,
          moveEvent.clientY,
          tabId,
          groupId,
        );
        updateHover(hit);
      };

      const handlePointerUp = (upEvent: PointerEvent) => {
        if (!matchesPointer(upEvent.pointerId)) return;
        const wasDragging = dragStarted;
        // 松手坐标为有限数值时严格以当前指针命中的真实落点（含 null）为准，绝不复活陈旧 lastHover
        const finalTarget =
          wasDragging &&
          Number.isFinite(upEvent.clientX) &&
          Number.isFinite(upEvent.clientY)
            ? resolvePointerDropTarget(
                upEvent.clientX,
                upEvent.clientY,
                tabId,
                groupId,
              )
            : null;
        cleanupListeners('release');
        if (wasDragging && finalTarget) {
          commitPointerDrop(tabId, groupId, finalTarget);
        }
      };

      const handlePointerCancel = (cancelEvent: PointerEvent) => {
        if (!matchesPointer(cancelEvent.pointerId)) return;
        cleanupListeners('cancel');
      };

      activeTabDragCleanupRef.current = cleanupListeners;
      activeTabDragKeyDownRef.current = handleDragKeyDown;
      window.addEventListener('pointermove', handlePointerMove);
      window.addEventListener('pointerup', handlePointerUp);
      window.addEventListener('pointercancel', handlePointerCancel);
      window.addEventListener('blur', handleCancelDrag);
      window.addEventListener('contextmenu', handleCancelDrag, true);
    },
    [
      armSuppressClickAfterDrag,
      clearSuppressClickReset,
      commitPointerDrop,
      holdSuppressClickUntilRelease,
      resolvePointerDropTarget,
      syncNativeOcclusion,
    ],
  );

  const applySplitResizeRatio = useCallback(
    (splitId: string, rawRatio: number) => {
      const currentEffective = latestEffectiveLayoutRef.current;
      const contentViewport = computeCanvasContentViewport(
        latestViewportRef.current,
      );
      if (latestModeRef.current === 'compact') {
        const resizedView = resizeSplit(
          currentEffective,
          splitId,
          rawRatio,
          contentViewport,
          SPLIT_GUTTER_SIZE,
        );
        const clampedRatio = findSplitRatio(resizedView, splitId);
        if (clampedRatio !== null) {
          setCompactRatioBySplit((prev) => {
            if (prev.get(splitId) === clampedRatio) return prev;
            const copy = new Map(prev);
            copy.set(splitId, clampedRatio);
            return copy;
          });
        }
        return;
      }

      const currentOriginal = latestLayoutRef.current;
      const next = resizeSplit(
        currentOriginal,
        splitId,
        rawRatio,
        contentViewport,
        SPLIT_GUTTER_SIZE,
      );
      if (next !== currentOriginal) {
        latestLayoutRef.current = next;
        latestEffectiveLayoutRef.current = next;
        commitLayoutChange(next);
      }
    },
    [commitLayoutChange, setCompactRatioBySplit],
  );

  const handleStartSplitResize = useCallback(
    (
      split: LayoutSplitNode,
      container: HTMLDivElement,
      event: ReactPointerEvent<HTMLDivElement>,
    ) => {
      // 仅响应鼠标主按键（拦截右键/中键避免菜单吞掉 pointerup 导致监听与遮挡泄漏）。
      if (event.button !== 0) return;
      event.preventDefault();

      // 重入前先清理前一次未结束的拖拽句柄。
      activeSplitResizeCleanupRef.current?.();

      const target = event.currentTarget;
      const pointerId = event.pointerId;
      if (typeof target.setPointerCapture === 'function') {
        try {
          target.setPointerCapture(pointerId);
        } catch {
          // 合成事件或无真实指针时安全回退到 window 监听。
        }
      }

      resizeActiveRef.current = true;
      syncNativeOcclusion();
      setResettingSplitId(null);
      setResizingSplitId(split.id);

      let finished = false;

      const handlePointerMove = (moveEvent: PointerEvent) => {
        if (
          pointerId !== 0 &&
          moveEvent.pointerId !== 0 &&
          moveEvent.pointerId !== pointerId
        ) {
          return;
        }
        const rect = container.getBoundingClientRect();
        const rawRatio =
          split.dir === 'row'
            ? rect.width > SPLIT_GUTTER_SIZE
              ? (moveEvent.clientX - rect.left - SPLIT_GUTTER_SIZE / 2) /
                (rect.width - SPLIT_GUTTER_SIZE)
              : split.ratio
            : rect.height > SPLIT_GUTTER_SIZE
              ? (moveEvent.clientY - rect.top - SPLIT_GUTTER_SIZE / 2) /
                (rect.height - SPLIT_GUTTER_SIZE)
              : split.ratio;
        applySplitResizeRatio(split.id, rawRatio);
      };

      const finish = () => {
        if (finished) return;
        finished = true;
        if (activeSplitResizeCleanupRef.current === finish) {
          activeSplitResizeCleanupRef.current = null;
        }
        window.removeEventListener('pointermove', handlePointerMove);
        window.removeEventListener('pointerup', handlePointerUp);
        window.removeEventListener('pointercancel', handlePointerCancel);
        window.removeEventListener('blur', finish);
        target.removeEventListener('lostpointercapture', finish);
        if (typeof target.releasePointerCapture === 'function') {
          try {
            if (
              typeof target.hasPointerCapture !== 'function' ||
              target.hasPointerCapture(pointerId)
            ) {
              target.releasePointerCapture(pointerId);
            }
          } catch {
            // 指针已释放时忽略。
          }
        }
        resizeActiveRef.current = false;
        syncNativeOcclusion();
        if (mountedRef.current) {
          setResizingSplitId(null);
        }
      };

      const handlePointerUp = (upEvent: PointerEvent) => {
        if (
          pointerId !== 0 &&
          upEvent.pointerId !== 0 &&
          upEvent.pointerId !== pointerId
        ) {
          return;
        }
        finish();
      };

      const handlePointerCancel = (cancelEvent: PointerEvent) => {
        if (
          pointerId !== 0 &&
          cancelEvent.pointerId !== 0 &&
          cancelEvent.pointerId !== pointerId
        ) {
          return;
        }
        finish();
      };

      activeSplitResizeCleanupRef.current = finish;
      window.addEventListener('pointermove', handlePointerMove);
      window.addEventListener('pointerup', handlePointerUp);
      window.addEventListener('pointercancel', handlePointerCancel);
      window.addEventListener('blur', finish);
      target.addEventListener('lostpointercapture', finish);
    },
    [applySplitResizeRatio, syncNativeOcclusion],
  );

  const handleResetSplitRatio = useCallback(
    (splitId: string) => {
      setResettingSplitId(splitId);
      applySplitResizeRatio(splitId, DEFAULT_SPLIT_RATIO);
    },
    [applySplitResizeRatio],
  );

  const handleResetTransitionEnd = useCallback((splitId: string) => {
    setResettingSplitId((prev) => (prev === splitId ? null : prev));
  }, []);

  const handleKeyboardResizeSplit = useCallback(
    (split: LayoutSplitNode, event: ReactKeyboardEvent<HTMLDivElement>) => {
      const step = event.shiftKey
        ? KEYBOARD_RESIZE_SHIFT_STEP
        : KEYBOARD_RESIZE_STEP;
      let nextRatio: number | null = null;
      if (split.dir === 'row') {
        if (event.key === 'ArrowLeft') nextRatio = split.ratio - step;
        else if (event.key === 'ArrowRight') nextRatio = split.ratio + step;
      } else {
        if (event.key === 'ArrowUp') nextRatio = split.ratio - step;
        else if (event.key === 'ArrowDown') nextRatio = split.ratio + step;
      }
      if (event.key === 'Enter') {
        nextRatio = DEFAULT_SPLIT_RATIO;
        setResettingSplitId(split.id);
      } else {
        setResettingSplitId(null);
      }
      if (nextRatio === null) return;
      event.preventDefault();
      applySplitResizeRatio(split.id, nextRatio);
    },
    [applySplitResizeRatio],
  );

  // 顶层按稳定排序 `tabId` 映射全部有效已挂载标签（过滤不在 `tabs` 字典内的孤立 ID）。
  const stableTabIds = useMemo(
    () => collectStableLayoutTabIds(effectiveLayout, tabs),
    [effectiveLayout, tabs],
  );

  const tabPlacementMap = useMemo(() => {
    const placements = new Map<string, TabPlacement>();

    if (viewportMode === 'narrow') {
      const primaryGroup =
        findGroupByTab(layout, protectedSessionTabId) ?? listGroups(layout)[0];
      if (getOwnTab(tabs, protectedSessionTabId)) {
        placements.set(protectedSessionTabId, {
          slotId: NARROW_MAIN_SLOT_ID,
          groupId: primaryGroup?.id ?? 'g-1',
          isActive: true,
          isOverlay: false,
        });
      }
      for (const tabId of sideTabIds) {
        const ownerGroup = findGroupByTab(layout, tabId);
        placements.set(tabId, {
          slotId: NARROW_OVERLAY_SLOT_ID,
          groupId: ownerGroup?.id ?? 'g-side',
          isActive: showNarrowOverlay && activeNarrowSideTabId === tabId,
          isOverlay: true,
        });
      }
      return placements;
    }

    for (const group of groups) {
      for (const tabId of group.tabs) {
        if (!getOwnTab(tabs, tabId)) continue;
        placements.set(tabId, {
          slotId: group.id,
          groupId: group.id,
          isActive: group.active === tabId,
          isOverlay: false,
        });
      }
    }
    return placements;
  }, [
    viewportMode,
    layout,
    tabs,
    protectedSessionTabId,
    sideTabIds,
    showNarrowOverlay,
    activeNarrowSideTabId,
    groups,
  ]);

  // 在 useLayoutEffect 中同步创建、挂入目标槽位并设置可见性，再发布只读快照：
  // 1. 严禁在 setState updater 内执行 DOM 副作用；
  // 2. 新开标签在子组件挂载与首个 useLayoutEffect 前即已挂入在树可见槽位（isConnected === true 且非 hidden）。
  useLayoutEffect(() => {
    const hosts = tabHostsRef.current;
    const slots = slotNodesRef.current;
    const parking = parkingRef.current;
    const wanted = new Set(stableTabIds);
    let membershipChanged = false;

    for (const tabId of stableTabIds) {
      let hostElement = hosts.get(tabId);
      if (!hostElement) {
        hostElement = document.createElement('div');
        hostElement.dataset.tabPanelId = tabId;
        hosts.set(tabId, hostElement);
        membershipChanged = true;
      }

      const placement = tabPlacementMap.get(tabId);
      const slotElement = placement ? slots.get(placement.slotId) : undefined;
      if (slotElement && placement) {
        if (hostElement.parentNode !== slotElement) {
          slotElement.appendChild(hostElement);
        }
        hostElement.className = placement.isActive
          ? 'h-full min-h-0 w-full min-w-0'
          : 'hidden';
      } else if (parking) {
        if (hostElement.parentNode !== parking) {
          parking.appendChild(hostElement);
        }
        hostElement.className = 'hidden';
      }
    }

    for (const [tabId, hostElement] of hosts.entries()) {
      if (!wanted.has(tabId)) {
        hostElement.remove();
        hosts.delete(tabId);
        membershipChanged = true;
      }
    }

    if (membershipChanged || portalHostSnapshot.size !== hosts.size) {
      setPortalHostSnapshot(new Map(hosts));
    }
  }, [stableTabIds, tabPlacementMap, slotSyncTick, portalHostSnapshot.size]);

  const draggedTab = visualDragTabId
    ? getOwnTab(tabs, visualDragTabId)
    : undefined;
  const draggedTabTitle = draggedTab ? pick(draggedTab.title) : '';

  const activeNarrowSideTab = activeNarrowSideTabId
    ? getOwnTab(tabs, activeNarrowSideTabId)
    : undefined;
  const isNarrowSideBtw = activeNarrowSideTab?.kind === 'btw';

  return (
    <div
      ref={canvasRef}
      data-testid="split-workbench-canvas"
      data-viewport-mode={viewportMode}
      data-pane-count={viewportMode === 'narrow' ? 1 : paneCount}
      data-single-session-only={hideSingleHeader ? 'true' : 'false'}
      className={cn(
        'relative h-full min-h-0 w-full min-w-0 overflow-hidden bg-background p-0',
        className,
      )}
    >
      {viewportMode === 'narrow' ? (
        <div className="relative h-full min-h-0 w-full min-w-0">
          {/* 720px 窄屏：主会话纯纸面全宽铺满 */}
          <section
            data-testid="narrow-main-session-pane"
            aria-hidden={showNarrowOverlay || undefined}
            inert={showNarrowOverlay || undefined}
            className="flex h-full w-full flex-col overflow-hidden rounded-none bg-paper shadow-none"
          >
            {sideTabIds.length > 0 && !showNarrowOverlay ? (
              <div className="flex h-9 shrink-0 items-center justify-end border-b border-border bg-card px-3">
                <Button
                  type="button"
                  size="xs"
                  variant="outline"
                  data-testid="narrow-reopen-side-btn"
                  onClick={() => {
                    setNarrowOverlayDismissed(false);
                  }}
                >
                  <PanelRightOpen aria-hidden="true" className="size-3.5" />
                  <span>
                    {pick(SPLIT_WORKBENCH_COPY.reopenSideOverlay)} (
                    {sideTabIds.length})
                  </span>
                </Button>
              </div>
            ) : null}
            <PaneContentSlot
              slotId={NARROW_MAIN_SLOT_ID}
              onRegisterSlot={registerSlot}
            />
          </section>

          {/* 720px 窄屏：旁栏以遮罩 + 浮层覆盖会话，带独立 PanelRightClose 收起钮与状态微点 */}
          {showNarrowOverlay ? (
            <>
              <div
                aria-hidden="true"
                data-testid="narrow-side-scrim"
                onClick={() => {
                  setNarrowOverlayDismissed(true);
                }}
                className="absolute inset-0 z-[var(--z-deck)] rounded-none bg-overlay"
              />
              <aside
                role="region"
                aria-label={pick(SPLIT_WORKBENCH_COPY.sideOverlayRegion)}
                data-testid="narrow-side-overlay"
                className={cn(
                  'absolute inset-y-0 right-0 z-[var(--z-overlay)] flex w-[min(460px,calc(100%-24px))] flex-col overflow-hidden rounded-none border-l border-border shadow-lg',
                  isNarrowSideBtw ? 'bg-paper-inset' : 'bg-paper',
                )}
              >
                <header
                  className={cn(
                    'flex h-9 shrink-0 items-center gap-1 border-b px-1.5',
                    isNarrowSideBtw
                      ? 'border-foreground/12 bg-paper-inset'
                      : 'border-border bg-card',
                  )}
                >
                  <div
                    role="group"
                    data-pane-tablist="true"
                    aria-label={pick(SPLIT_WORKBENCH_COPY.sideOverlayRegion)}
                    className="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto"
                  >
                    {sideTabIds.map((tabId) => {
                      const tab = getOwnTab(tabs, tabId);
                      if (!tab) return null;
                      const isSelected = activeNarrowSideTabId === tabId;
                      const titleText = pick(tab.title);
                      const badgeText = tab.badge ? pick(tab.badge) : '';
                      return (
                        <div
                          key={tabId}
                          data-testid={`narrow-overlay-tab-${tabId}`}
                          className={cn(
                            'flex h-7 max-w-[200px] shrink-0 items-center rounded-md text-xs transition-[background-color] duration-[120ms] ease-[var(--ease-out)]',
                            isSelected
                              ? 'bg-accent text-foreground'
                              : 'text-muted-foreground hover:bg-accent/60 hover:text-foreground',
                          )}
                        >
                          <button
                            type="button"
                            aria-current={isSelected ? 'page' : undefined}
                            onClick={() => {
                              setNarrowPreferredTabId(tabId);
                            }}
                            className="flex h-full min-w-0 items-center gap-1.5 pr-1.5 pl-2.5 text-left focus-visible:outline-2 focus-visible:outline-ring"
                          >
                            {renderTabLeadingVisual(tab, titleText)}
                            <span className="min-w-0 truncate font-medium">
                              {titleText}
                            </span>
                            {badgeText ? (
                              <span className="shrink-0 rounded-xs bg-secondary px-1 py-px text-xs text-muted-foreground">
                                {badgeText}
                              </span>
                            ) : null}
                            {tab.running ? <Breathing /> : null}
                            {tab.needsAttention ? (
                              <span
                                aria-hidden="true"
                                className="size-1.5 shrink-0 rounded-full bg-warning-dot"
                              />
                            ) : null}
                          </button>
                          <button
                            type="button"
                            aria-label={`${pick(SPLIT_WORKBENCH_COPY.closeTab)}: ${titleText}`}
                            onClick={() => {
                              handleCloseTab(tabId);
                            }}
                            className="mr-1 grid size-5 shrink-0 place-items-center rounded-xs text-muted-foreground hover:bg-background/80 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                          >
                            <X aria-hidden="true" className="size-3" />
                          </button>
                        </div>
                      );
                    })}
                  </div>
                  <span
                    aria-hidden="true"
                    className="mx-0.5 h-4 w-px shrink-0 bg-border"
                  />
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <Button
                        type="button"
                        size="icon-xs"
                        variant="ghost"
                        data-testid="narrow-close-overlay-btn"
                        aria-label={pick(SPLIT_WORKBENCH_COPY.closeSideOverlay)}
                        onClick={() => {
                          setNarrowOverlayDismissed(true);
                        }}
                      >
                        <PanelRightClose
                          aria-hidden="true"
                          className="size-3.5"
                        />
                      </Button>
                    </TooltipTrigger>
                    <TooltipContent side="bottom">
                      {pick(SPLIT_WORKBENCH_COPY.closeSideOverlay)}
                    </TooltipContent>
                  </Tooltip>
                </header>
                <PaneContentSlot
                  slotId={NARROW_OVERLAY_SLOT_ID}
                  onRegisterSlot={registerSlot}
                />
              </aside>
            </>
          ) : null}
        </div>
      ) : (
        <div className="relative h-full min-h-0 w-full min-w-0">
          <SplitBranch
            node={effectiveLayout}
            tabs={tabs}
            protectedSessionTabId={protectedSessionTabId}
            hideSingleHeader={hideSingleHeader}
            paneCount={paneCount}
            focusedGroupId={focusedGroupId}
            maximizedGroupId={effectiveMaximizedGroupId}
            resizingSplitId={resizingSplitId}
            resettingSplitId={resettingSplitId}
            isRealDragActive={isRealDragActive}
            visualDragTabId={visualDragTabId}
            draggedTabTitle={draggedTabTitle}
            effectiveHover={effectiveHover}
            evaluateDrop={evaluateDrop}
            maxPanes={maxPanes}
            onFocusGroup={setFocusedGroupId}
            onSelectTab={handleSelectTab}
            onCloseTab={handleCloseTab}
            onOpenNewTab={onOpenNewTab}
            newTabShortcut={newTabShortcut}
            onToggleMaximize={handleToggleMaximize}
            onPointerDownTab={handlePointerDownTab}
            onRegisterPaneElement={registerPaneElement}
            onStartSplitResize={handleStartSplitResize}
            onResetSplitRatio={handleResetSplitRatio}
            onResetTransitionEnd={handleResetTransitionEnd}
            onKeyboardResizeSplit={handleKeyboardResizeSplit}
            onRegisterSlot={registerSlot}
          />
        </div>
      )}

      {/* Pointer 拖拽激活期间挂载全局透明护罩与跟随 Ghost 胶囊，防止 iframe 或原生浏览器吞掉指针事件 */}
      {dragState && draggedTab ? (
        <>
          <div
            aria-hidden="true"
            data-testid="workbench-drag-shield"
            className="fixed inset-0 z-50 cursor-grabbing select-none"
          />
          <div
            aria-hidden="true"
            data-testid="workbench-drag-ghost"
            style={{
              left: `${String(dragState.clientX + 12)}px`,
              top: `${String(dragState.clientY + 12)}px`,
            }}
            className="pointer-events-none fixed z-50 inline-flex max-w-[240px] items-center gap-1.5 rounded-md border border-border bg-popover/95 px-2.5 py-1 text-xs font-medium text-foreground shadow-md backdrop-blur-xs"
          >
            {renderTabLeadingVisual(draggedTab, draggedTabTitle)}
            <span className="min-w-0 truncate">{draggedTabTitle}</span>
          </div>
        </>
      ) : null}

      {/* 按 tabId 稳定映射的保活内容投射层：每个 tabId 绑定恒定 Portal 宿主，点正文同步聚焦该格 */}
      <div ref={parkingRef} className="hidden" aria-hidden="true" />
      {stableTabIds.map((tabId) => {
        const tab = getOwnTab(tabs, tabId);
        const placement = tabPlacementMap.get(tabId);
        const hostElement = portalHostSnapshot.get(tabId);
        if (!tab || !placement || !hostElement) return null;

        const ctx: SplitWorkbenchTabRenderContext = {
          groupId: placement.groupId,
          isActive: placement.isActive,
          isMaximized: effectiveMaximizedGroupId === placement.groupId,
          isOverlay: placement.isOverlay,
          viewportMode,
          viewport: effectiveViewport,
          openTool: handleOpenTool,
          openCompare: handleOpenCompare,
          closeSelf: () => {
            handleCloseTab(tabId);
          },
        };

        return createPortal(
          <div
            className="h-full min-h-0 w-full min-w-0"
            onPointerDownCapture={() => {
              if (!placement.isOverlay) {
                setFocusedGroupId(placement.groupId);
              }
            }}
          >
            {renderTabContent(tab, ctx)}
          </div>,
          hostElement,
          tabId,
        );
      })}
    </div>
  );
}
