/**
 * 每会话 1–4 格二叉树分屏工作台画布（`SplitWorkbenchCanvas`）。
 *
 * 架构与交互不变量：
 * 1. 布局树写操作 100% 委派给 `@/store/workbench-layout` 纯函数（`openToolTab` / `openCompareSession` /
 *    `closeTab` / `moveTab` / `resizeSplit` / `canDropTab` / `isSingleSessionOnly` / `compactLayoutToMaxPanes`），
 *    并在调用 `canDropTab` / `resizeSplit` 时扣除画布 `16px` 外边距与 `8px` 分割线占用；
 * 2. 单会话极简态：当布局仅含 1 格且仅含受保护的主会话标签时，完全不渲染标签头；
 * 3. 主会话保护铁律：受保护主会话标签（`protectedSessionTabId`）在任何分屏形态下永不渲染关闭按钮；
 * 4. 零重建保活渲染：用 `useRef<Map<string, HTMLDivElement>>` 与 `useLayoutEffect` 管理每个有效 `tabId`
 *    的恒定 Portal 宿主节点（杜绝 `setState` updater 内 DOM 副作用、杜绝原型键碰撞、首帧直接挂载到目标槽位
 *    且在组件卸载时彻底清理）；点击格内 Portal 正文同样触发聚焦该格；
 * 5. 拖拽真实让位与点击隔离：`previewDrop` 仅渲染无拦截视觉让位槽，仅真实拖拽（`dragState !== null`）时挂载
 *    `z-30` 落点捕获层并配合 `window` 级 `dragend / drop / blur` 与窄屏切换兜底复位；仅读取私有 MIME；
 * 6. 顶层描边覆盖层：聚焦态、拖入态与拒绝态边框通过 `z-20 pointer-events-none` 覆盖在子层之上，不被不透明背景遮挡；
 * 7. 调宽、放大与 `Esc` 守卫：拖拽分割线仅响应主键与匹配 `pointerId`，严格 `0ms` 贴手并在卸载/重入/失焦时彻底清理，
 *    双击复位 `50/50` 采用 `220ms var(--ease-drawer)` 平滑回弹；页头空白区双击或点击按钮放大单格，跨格打开内容自动
 *    退出放大态；全局 `Esc` 严格守卫前景浮层、`[inert]` 容器、输入/终端焦点、修饰键与 IME；
 * 8. `960px`（`compact`）模式下切标签与调宽绝不覆写破坏外部 3–4 格原布局树，拉宽回 `1280px` 完整还原；
 *    `720px`（`narrow`）模式下旁栏以带 `PanelRightClose` 收起钮与状态微点的可关闭浮层覆盖会话。
 */

import {
  Ban,
  Columns2,
  FileDiff,
  Globe,
  Layers,
  Maximize2,
  MessageCircleQuestion,
  MessageSquare,
  Minimize2,
  PanelRightClose,
  PanelRightOpen,
  Terminal as TerminalIcon,
  Users,
  X,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type DragEvent as ReactDragEvent,
  type KeyboardEvent as ReactKeyboardEvent,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from 'react';
import { createPortal } from 'react-dom';

import {
  COMPACT_MAX_PANES,
  FALLBACK_VIEWPORT,
  SPLIT_WORKBENCH_COPY,
  WORKBENCH_TAB_MIME,
  applyCompactViewOverrides,
  collectStableLayoutTabIds,
  computeInnerWorkbenchViewport,
  extractSideTabIds,
  getDropEdgeLabel,
  getDropRejectLabel,
  getOwnTab,
  resolveActiveSideTabId,
  resolveDropEdge,
  resolveLiveCanvasViewportMode,
  resolveWorkbenchViewportMode,
  shouldHandleWorkbenchEscape,
  type SplitWorkbenchDropPreview,
  type SplitWorkbenchTab,
  type SplitWorkbenchTabRenderContext,
  type WorkbenchTabKind,
  type WorkbenchViewportMode,
} from './split-workbench-types';

import { Breathing } from '@/components/status';
import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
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
}

interface HoverDropState {
  targetGroupId: string;
  edge: DropEdge;
}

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
  /** 可选重复对照同一会话时的温和回调提示。 */
  onDuplicateCompareRejected?: (sessionTabId: string) => void;
  className?: string;
}

function renderTabKindIcon(kind: WorkbenchTabKind, className?: string) {
  switch (kind) {
    case 'session':
      return <MessageSquare aria-hidden="true" className={className} />;
    case 'compare_session':
      return <Columns2 aria-hidden="true" className={className} />;
    case 'delegation_peek':
      return <Users aria-hidden="true" className={className} />;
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
      return 'top-0 bottom-0 left-0 w-[calc(42%-8px)]';
    case 'right':
      return 'top-0 right-0 bottom-0 w-[calc(42%-8px)]';
    case 'top':
      return 'top-0 right-0 left-0 h-[calc(42%-8px)]';
    case 'bottom':
      return 'right-0 bottom-0 left-0 h-[calc(42%-8px)]';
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
  dropAllowed: boolean;
  dropRejectReason?: DropRejectReason;
  maxPanes: number;
  onFocusGroup: (groupId: string) => void;
  onSelectTab: (groupId: string, tabId: string) => void;
  onCloseTab: (tabId: string) => void;
  onToggleMaximize: (groupId: string) => void;
  onDragStartTab: (
    event: ReactDragEvent<HTMLElement>,
    groupId: string,
    tabId: string,
  ) => void;
  onDragEndTab: () => void;
  onDragOverPane: (
    event: ReactDragEvent<HTMLDivElement>,
    groupId: string,
  ) => void;
  onDragLeavePane: (groupId: string) => void;
  onDropOnPane: (
    event: ReactDragEvent<HTMLDivElement>,
    groupId: string,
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
  dropAllowed,
  dropRejectReason,
  maxPanes,
  onFocusGroup,
  onSelectTab,
  onCloseTab,
  onToggleMaximize,
  onDragStartTab,
  onDragEndTab,
  onDragOverPane,
  onDragLeavePane,
  onDropOnPane,
  onRegisterSlot,
}: LeafPaneProps) {
  const { pick } = useI18n();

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
      {/* 独立纸面容器：拖拽到四边且合法时以 180ms var(--ease-out) 真正让出空间 */}
      <div
        className={cn(
          'absolute flex flex-col overflow-hidden rounded-[var(--radius-paper)] shadow-[var(--paper-lift)] transition-[inset,box-shadow] duration-[180ms] ease-[var(--ease-out)]',
          isSideQuestionActive ? 'bg-paper-inset' : 'bg-paper',
          getPaperGiveInsetClass(giveEdge),
        )}
      >
        {/* 单会话极简模式隐藏标签头；多格或有工具标签时展示纸面顶栏（空白处双击可放大/还原） */}
        {!hideHeader ? (
          <header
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
              'flex h-10 shrink-0 items-center gap-1 border-b px-1.5',
              isSideQuestionActive
                ? 'border-foreground/12 bg-paper-inset'
                : 'border-border/60 bg-paper',
            )}
          >
            <div
              role="group"
              data-pane-tablist="true"
              aria-label={pick(SPLIT_WORKBENCH_COPY.paneTablistLabel)}
              className="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto"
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

                return (
                  <div
                    key={tabId}
                    draggable
                    data-testid={`pane-tab-${tabId}`}
                    data-tab-id={tabId}
                    data-tab-kind={tab.kind}
                    onDragStart={(event) => {
                      onDragStartTab(event, group.id, tabId);
                    }}
                    onDragEnd={onDragEndTab}
                    onDoubleClick={() => {
                      if (canMaximize) {
                        onToggleMaximize(group.id);
                      }
                    }}
                    className={cn(
                      'group/tab relative flex h-7 max-w-[220px] shrink-0 items-center rounded-md text-xs transition-colors duration-[180ms] ease-[var(--ease-tab)]',
                      isSelected
                        ? group.tabs.length > 1
                          ? 'bg-accent text-foreground'
                          : 'text-foreground'
                        : 'text-muted-foreground hover:bg-accent/60 hover:text-foreground',
                      isBeingDragged && 'opacity-50',
                    )}
                  >
                    <button
                      type="button"
                      aria-current={isSelected ? 'page' : undefined}
                      onClick={() => {
                        onSelectTab(group.id, tabId);
                      }}
                      className={cn(
                        'flex h-full min-w-0 items-center gap-1.5 rounded-md text-left focus-visible:outline-2 focus-visible:outline-ring',
                        isProtected ? 'px-2.5' : 'pr-1.5 pl-2.5',
                      )}
                    >
                      {renderTabKindIcon(tab.kind, 'size-3.5 shrink-0')}
                      <span className="min-w-0 truncate font-medium">
                        {titleText}
                      </span>
                      {badgeText ? (
                        <span className="shrink-0 rounded-xs bg-secondary px-1 py-px text-2xs text-muted-foreground">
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

                    {/* 主会话标签永不渲染关闭按钮 */}
                    {!isProtected ? (
                      <button
                        type="button"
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
            </div>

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
            className="pointer-events-none absolute inset-1.5 z-20 flex items-center justify-center rounded-[calc(var(--radius-paper)-4px)] bg-[color-mix(in_srgb,var(--running)_8%,transparent)]"
          >
            <span className="mx-3 rounded-lg border border-border bg-popover px-3 py-1 text-center text-xs font-medium text-foreground shadow-sm">
              {pick(SPLIT_WORKBENCH_COPY.dropMergeHere)}
            </span>
          </div>
        ) : null}

        {/* 不可放反馈（4 格上限或 <320×200 最小尺寸） */}
        {isRejected ? (
          <div
            role="status"
            data-testid={`pane-drop-reject-${group.id}`}
            className="pointer-events-none absolute inset-1.5 z-20 flex items-center justify-center rounded-[calc(var(--radius-paper)-4px)] bg-[color-mix(in_srgb,var(--destructive)_7%,transparent)]"
          >
            <span className="mx-3 inline-flex max-w-full items-center gap-1.5 rounded-lg border border-destructive/40 bg-popover px-2.5 py-1.5 text-center text-xs font-medium text-destructive shadow-sm">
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
              'pointer-events-none absolute inset-0 z-20 rounded-[var(--radius-paper)] ring-inset',
              isRejected
                ? 'ring-[1.5px] ring-destructive/70'
                : isCenterAllowed
                  ? 'ring-[1.5px] ring-running/70'
                  : 'ring-1 ring-foreground/18',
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
            'pointer-events-none absolute z-10 flex flex-col items-center justify-center gap-1 rounded-[var(--radius-paper)] bg-[color-mix(in_srgb,var(--running)_10%,transparent)] px-3 text-center ring-[1.5px] ring-running/55 ring-inset',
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

      {/* 仅在真实 HTML5 拖拽期间激活覆盖接管层；previewDrop 静态预演绝不拦截画布点击 */}
      {isRealDragActive ? (
        <div
          data-testid={`pane-drop-target-${group.id}`}
          onDragOver={(event) => {
            onDragOverPane(event, group.id);
          }}
          onDragLeave={(event) => {
            if (
              event.relatedTarget instanceof Node &&
              event.currentTarget.contains(event.relatedTarget)
            ) {
              return;
            }
            onDragLeavePane(group.id);
          }}
          onDrop={(event) => {
            onDropOnPane(event, group.id);
          }}
          className="absolute inset-0 z-30 rounded-[var(--radius-paper)]"
        />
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
  effectiveHover: HoverDropState | null;
  evaluateDrop: (
    targetGroupId: string,
    edge: DropEdge,
  ) => { allowed: boolean; reason?: DropRejectReason };
  maxPanes: number;
  onFocusGroup: (groupId: string) => void;
  onSelectTab: (groupId: string, tabId: string) => void;
  onCloseTab: (tabId: string) => void;
  onToggleMaximize: (groupId: string) => void;
  onDragStartTab: (
    event: ReactDragEvent<HTMLElement>,
    groupId: string,
    tabId: string,
  ) => void;
  onDragEndTab: () => void;
  onDragOverPane: (
    event: ReactDragEvent<HTMLDivElement>,
    groupId: string,
  ) => void;
  onDragLeavePane: (groupId: string) => void;
  onDropOnPane: (
    event: ReactDragEvent<HTMLDivElement>,
    groupId: string,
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
  onToggleMaximize,
  onDragStartTab,
  onDragEndTab,
  onDragOverPane,
  onDragLeavePane,
  onDropOnPane,
  onStartSplitResize,
  onResetSplitRatio,
  onResetTransitionEnd,
  onKeyboardResizeSplit,
  onRegisterSlot,
}: SplitBranchProps) {
  const { pick } = useI18n();
  const splitContainerRef = useRef<HTMLDivElement>(null);

  if (node.type === 'group') {
    const isTarget = effectiveHover?.targetGroupId === node.id;
    const hoverEdge = isTarget ? effectiveHover.edge : null;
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
        dropAllowed={verdict.allowed}
        dropRejectReason={verdict.reason}
        maxPanes={maxPanes}
        onFocusGroup={onFocusGroup}
        onSelectTab={onSelectTab}
        onCloseTab={onCloseTab}
        onToggleMaximize={onToggleMaximize}
        onDragStartTab={onDragStartTab}
        onDragEndTab={onDragEndTab}
        onDragOverPane={onDragOverPane}
        onDragLeavePane={onDragLeavePane}
        onDropOnPane={onDropOnPane}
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
          onToggleMaximize={onToggleMaximize}
          onDragStartTab={onDragStartTab}
          onDragEndTab={onDragEndTab}
          onDragOverPane={onDragOverPane}
          onDragLeavePane={onDragLeavePane}
          onDropOnPane={onDropOnPane}
          onStartSplitResize={onStartSplitResize}
          onResetSplitRatio={onResetSplitRatio}
          onResetTransitionEnd={onResetTransitionEnd}
          onKeyboardResizeSplit={onKeyboardResizeSplit}
          onRegisterSlot={onRegisterSlot}
        />
      </div>

      {/* 拖拽 0ms 贴手分割线；双击平滑回弹 50/50（220ms var(--ease-drawer)） */}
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
          'group/sep relative shrink-0 outline-none select-none',
          isRow ? 'w-2 cursor-col-resize' : 'h-2 cursor-row-resize',
          maximizedGroupId && 'pointer-events-none invisible',
        )}
      >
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
          onToggleMaximize={onToggleMaximize}
          onDragStartTab={onDragStartTab}
          onDragEndTab={onDragEndTab}
          onDragOverPane={onDragOverPane}
          onDragLeavePane={onDragLeavePane}
          onDropOnPane={onDropOnPane}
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
  tabs,
  protectedSessionTabId,
  renderTabContent,
  viewportOverride,
  previewDrop = null,
  onBeforeCloseTab,
  onTabClosed,
  initialFocusedGroupId = null,
  onFocusedGroupChange,
  onDuplicateCompareRejected,
  className,
}: SplitWorkbenchCanvasProps) {
  const { pick } = useI18n();
  const canvasRef = useRef<HTMLDivElement>(null);
  const parkingRef = useRef<HTMLDivElement>(null);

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
  const [hoverDrop, setHoverDrop] = useState<HoverDropState | null>(null);
  const [resizingSplitId, setResizingSplitId] = useState<string | null>(null);
  const [resettingSplitId, setResettingSplitId] = useState<string | null>(null);

  // 全部 DOM 槽位与恒定 Portal 宿主节点以 Map + ref 托管，严禁在 setState updater 内做 DOM 增删。
  const slotNodesRef = useRef<Map<string, HTMLDivElement>>(new Map());
  const tabHostsRef = useRef<Map<string, HTMLDivElement>>(new Map());
  const [portalHostSnapshot, setPortalHostSnapshot] = useState<
    ReadonlyMap<string, HTMLDivElement>
  >(() => new Map());
  const [slotSyncTick, setSlotSyncTick] = useState(0);

  const mountedRef = useRef(true);
  const resizeActiveRef = useRef(false);
  const dragActiveRef = useRef(false);
  const occlusionHeldRef = useRef(false);
  const activeSplitResizeCleanupRef = useRef<(() => void) | null>(null);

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
    dragActiveRef.current = false;
    syncNativeOcclusion();
    if (mountedRef.current) {
      setDragState(null);
      setHoverDrop(null);
    }
  }, [syncNativeOcclusion]);

  // 组件挂载/卸载生命周期守卫：兼容 StrictMode 重入，卸载时彻底释放拖拽、监听、遮挡计数与 Portal 宿主节点。
  useLayoutEffect(() => {
    mountedRef.current = true;
    const hosts = tabHostsRef.current;
    return () => {
      mountedRef.current = false;
      activeSplitResizeCleanupRef.current?.();
      activeSplitResizeCleanupRef.current = null;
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
  }, []);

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

  // 真实标签拖拽期间绑定 window 级 dragend / drop / blur 兜底清理；源标签消失时同步中止。
  useEffect(() => {
    if (!dragState) return;
    if (!findGroupByTab(effectiveLayout, dragState.tabId)) {
      clearActiveDrag();
      return;
    }
    const onGlobalDragEnd = () => {
      clearActiveDrag();
    };
    const onGlobalDrop = () => {
      clearActiveDrag();
    };
    const onGlobalBlur = () => {
      clearActiveDrag();
    };
    window.addEventListener('dragend', onGlobalDragEnd, true);
    window.addEventListener('drop', onGlobalDrop, false);
    window.addEventListener('blur', onGlobalBlur, true);
    return () => {
      window.removeEventListener('dragend', onGlobalDragEnd, true);
      window.removeEventListener('drop', onGlobalDrop, false);
      window.removeEventListener('blur', onGlobalBlur, true);
    };
  }, [dragState, effectiveLayout, clearActiveDrag]);

  // 全局 `Esc` 还原放大单格或关闭窄屏旁栏覆盖（完整守卫浮层 / inert / 输入控件 / 终端 / IME / 修饰键）。
  useEffect(() => {
    if (!effectiveMaximizedGroupId && !showNarrowOverlay) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (!shouldHandleWorkbenchEscape(event, canvasRef.current)) return;
      if (effectiveMaximizedGroupId) {
        event.preventDefault();
        setMaximizedGroupId(null);
      } else if (showNarrowOverlay) {
        event.preventDefault();
        setNarrowOverlayDismissed(true);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => {
      window.removeEventListener('keydown', onKeyDown);
    };
  }, [
    effectiveMaximizedGroupId,
    setMaximizedGroupId,
    setNarrowOverlayDismissed,
    showNarrowOverlay,
  ]);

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
      const innerViewport = computeInnerWorkbenchViewport(
        effectiveViewport,
        layout,
        'right',
      );
      const next = openToolTab(
        layout,
        protectedSessionTabId,
        tabId,
        viewportMode === 'wide' ? innerViewport : undefined,
      );
      if (next !== layout) {
        onLayoutChange(next);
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
      onLayoutChange,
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
      const innerViewport = computeInnerWorkbenchViewport(
        effectiveViewport,
        layout,
        'right',
      );
      const next = openCompareSession(
        layout,
        protectedSessionTabId,
        otherSessionTabId,
        viewportMode === 'wide' ? innerViewport : undefined,
      );
      if (next !== layout) {
        onLayoutChange(next);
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
      onLayoutChange,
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
        onLayoutChange(next);
        onTabClosed?.(tabId);
      }
    },
    [
      layout,
      protectedSessionTabId,
      onBeforeCloseTab,
      onLayoutChange,
      onTabClosed,
    ],
  );

  const handleSelectTab = useCallback(
    (groupId: string, tabId: string) => {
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
            onLayoutChange(nextOriginal);
          }
        }
        return;
      }

      const next = setActiveTabInGroup(layout, groupId, tabId);
      if (next !== layout) {
        onLayoutChange(next);
      }
    },
    [
      viewportMode,
      layout,
      onLayoutChange,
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

  // 分离真实拖拽态与受控预演态：视觉让位共用 `canDropTab`，z-30 接管层仅真实拖拽挂载。
  const isRealDragActive = dragState !== null;
  const visualDragTabId = dragState?.tabId ?? previewDrop?.tabId ?? null;
  const effectiveHover: HoverDropState | null =
    dragState && hoverDrop
      ? hoverDrop
      : previewDrop
        ? {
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
      const innerViewport = computeInnerWorkbenchViewport(
        effectiveViewport,
        effectiveLayout,
        edge,
      );
      return canDropTab(
        effectiveLayout,
        visualDragTabId,
        targetGroupId,
        edge,
        innerViewport,
        maxPanes,
      );
    },
    [visualDragTabId, effectiveLayout, effectiveViewport, maxPanes],
  );

  const handleDragStartTab = useCallback(
    (event: ReactDragEvent<HTMLElement>, groupId: string, tabId: string) => {
      event.dataTransfer.setData(WORKBENCH_TAB_MIME, tabId);
      event.dataTransfer.effectAllowed = 'move';
      dragActiveRef.current = true;
      syncNativeOcclusion();
      setDragState({ tabId, sourceGroupId: groupId });
    },
    [syncNativeOcclusion],
  );

  const handleDragEndTab = useCallback(() => {
    clearActiveDrag();
  }, [clearActiveDrag]);

  const handleDragOverPane = useCallback(
    (event: ReactDragEvent<HTMLDivElement>, groupId: string) => {
      if (!dragState) return;
      event.preventDefault();
      const edge = resolveDropEdge(
        event.clientX,
        event.clientY,
        event.currentTarget.getBoundingClientRect(),
      );
      const innerViewport = computeInnerWorkbenchViewport(
        effectiveViewport,
        effectiveLayout,
        edge,
      );
      const verdict = canDropTab(
        effectiveLayout,
        dragState.tabId,
        groupId,
        edge,
        innerViewport,
        maxPanes,
      );
      event.dataTransfer.dropEffect = verdict.allowed ? 'move' : 'none';
      setHoverDrop((prev) =>
        prev?.targetGroupId === groupId && prev.edge === edge
          ? prev
          : { targetGroupId: groupId, edge },
      );
    },
    [dragState, effectiveLayout, effectiveViewport, maxPanes],
  );

  const handleDragLeavePane = useCallback((groupId: string) => {
    setHoverDrop((prev) => (prev?.targetGroupId === groupId ? null : prev));
  }, []);

  const handleDropOnPane = useCallback(
    (event: ReactDragEvent<HTMLDivElement>, groupId: string) => {
      event.preventDefault();
      const tabId =
        dragState?.tabId || event.dataTransfer.getData(WORKBENCH_TAB_MIME);
      const edge = resolveDropEdge(
        event.clientX,
        event.clientY,
        event.currentTarget.getBoundingClientRect(),
      );
      clearActiveDrag();
      if (!tabId) return;

      const innerViewport = computeInnerWorkbenchViewport(
        effectiveViewport,
        effectiveLayout,
        edge,
      );
      const verdict = canDropTab(
        effectiveLayout,
        tabId,
        groupId,
        edge,
        innerViewport,
        maxPanes,
      );
      if (!verdict.allowed) return;

      // 在 compact 模式下优先对原布局树搬移（不压扁其余分组）；若目标不存在于原树则不覆写。
      const next =
        viewportMode === 'compact'
          ? moveTab(layout, tabId, groupId, edge, innerViewport, MAX_PANES)
          : moveTab(
              effectiveLayout,
              tabId,
              groupId,
              edge,
              innerViewport,
              maxPanes,
            );
      if (next !== (viewportMode === 'compact' ? layout : effectiveLayout)) {
        onLayoutChange(next);
        setMaximizedGroupId(null);
      }
    },
    [
      dragState,
      clearActiveDrag,
      effectiveViewport,
      effectiveLayout,
      maxPanes,
      viewportMode,
      layout,
      onLayoutChange,
      setMaximizedGroupId,
    ],
  );

  // 分割线 0ms 贴手拖拽：同步最新树引用，拦截非主键、按 pointerId 过滤、监听 blur/lostpointercapture 且卸载必清。
  const latestLayoutRef = useRef(layout);
  const latestEffectiveLayoutRef = useRef(effectiveLayout);
  const latestViewportRef = useRef(effectiveViewport);
  const latestModeRef = useRef(viewportMode);
  useLayoutEffect(() => {
    latestLayoutRef.current = layout;
    latestEffectiveLayoutRef.current = effectiveLayout;
    latestViewportRef.current = effectiveViewport;
    latestModeRef.current = viewportMode;
  });

  const applySplitResizeRatio = useCallback(
    (splitId: string, rawRatio: number) => {
      const currentEffective = latestEffectiveLayoutRef.current;
      const innerViewport = computeInnerWorkbenchViewport(
        latestViewportRef.current,
        currentEffective,
      );
      if (latestModeRef.current === 'compact') {
        const resizedView = resizeSplit(
          currentEffective,
          splitId,
          rawRatio,
          innerViewport,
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
        innerViewport,
      );
      if (next !== currentOriginal) {
        latestLayoutRef.current = next;
        latestEffectiveLayoutRef.current = next;
        onLayoutChange(next);
      }
    },
    [onLayoutChange, setCompactRatioBySplit],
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
            ? rect.width > 0
              ? (moveEvent.clientX - rect.left) / rect.width
              : split.ratio
            : rect.height > 0
              ? (moveEvent.clientY - rect.top) / rect.height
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
        'relative h-full min-h-0 w-full min-w-0 overflow-hidden bg-floor p-2',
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
            className="flex h-full w-full flex-col overflow-hidden rounded-[var(--radius-paper)] bg-paper shadow-[var(--paper-lift)]"
          >
            {sideTabIds.length > 0 && !showNarrowOverlay ? (
              <div className="flex shrink-0 items-center justify-end border-b border-border/60 px-3 py-1.5">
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
                className="absolute inset-0 z-[var(--z-deck)] rounded-[var(--radius-paper)] bg-overlay"
              />
              <aside
                role="region"
                aria-label={pick(SPLIT_WORKBENCH_COPY.sideOverlayRegion)}
                data-testid="narrow-side-overlay"
                className={cn(
                  'absolute inset-y-0 right-0 z-[var(--z-overlay)] flex w-[min(460px,calc(100%-24px))] flex-col overflow-hidden rounded-[var(--radius-paper)] border border-border shadow-lg',
                  isNarrowSideBtw ? 'bg-paper-inset' : 'bg-paper',
                )}
              >
                <header
                  className={cn(
                    'flex h-10 shrink-0 items-center gap-1 border-b px-1.5',
                    isNarrowSideBtw
                      ? 'border-foreground/12'
                      : 'border-border/60',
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
                            'flex h-7 max-w-[200px] shrink-0 items-center rounded-md text-xs transition-colors duration-[150ms] ease-[var(--ease-out)]',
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
                            {renderTabKindIcon(tab.kind, 'size-3.5 shrink-0')}
                            <span className="min-w-0 truncate font-medium">
                              {titleText}
                            </span>
                            {badgeText ? (
                              <span className="shrink-0 rounded-xs bg-secondary px-1 py-px text-2xs text-muted-foreground">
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
            onToggleMaximize={handleToggleMaximize}
            onDragStartTab={handleDragStartTab}
            onDragEndTab={handleDragEndTab}
            onDragOverPane={handleDragOverPane}
            onDragLeavePane={handleDragLeavePane}
            onDropOnPane={handleDropOnPane}
            onStartSplitResize={handleStartSplitResize}
            onResetSplitRatio={handleResetSplitRatio}
            onResetTransitionEnd={handleResetTransitionEnd}
            onKeyboardResizeSplit={handleKeyboardResizeSplit}
            onRegisterSlot={registerSlot}
          />
        </div>
      )}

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
