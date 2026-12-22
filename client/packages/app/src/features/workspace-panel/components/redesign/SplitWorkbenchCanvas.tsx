/**
 * 每会话 1–4 格二叉树分屏工作台画布（`SplitWorkbenchCanvas`）。
 *
 * 架构与交互不变量：
 * 1. 布局树写操作 100% 委派给 `@/store/workbench-layout` 纯函数（`openToolTab` / `openCompareSession` /
 *    `closeTab` / `moveTab` / `resizeSplit` / `canDropTab` / `isSingleSessionOnly` / `compactLayoutToMaxPanes`），
 *    不在本组件重复实现任何树算法；
 * 2. 单会话极简态：当布局仅含 1 格且仅含受保护的主会话标签时，完全不渲染标签头；
 * 3. 主会话保护铁律：受保护主会话标签（`protectedSessionTabId`）在任何分屏形态下永不渲染关闭按钮；
 * 4. 零重建保活渲染：所有标签内容在画布顶层按稳定排序的 `tabId` 映射一次，通过 `createPortal` 投射到当前所属
 *    分屏叶节点的槽位 DOM 中；跨格拖拽换位、四向拆格或响应式收缩均不卸载重挂载标签组件实例；
 * 5. 拖拽真实让位：悬停目标叶节点四边时，若 `canDropTab` 允许，纸面以 `180ms var(--ease-out)` 真正缩让出
 *    落点空间（`give-left / right / top / bottom`）；若命中 `max_panes` 或 `min_size` 则保持纸面原位并清晰提示不可放；
 * 6. 调宽与放大：拖拽分割线期间严格 `0ms` 贴手跟手并按子树最小尺寸钳制，双击分割线复位 `50/50`；双击页头或
 *    点击放大按钮可将单格全屏放大，按 `Esc` 还原；
 * 7. 三档窗口宽度：`>=1280` 最多 4 格；`960–1279` 经 `compactLayoutToMaxPanes(..., 2)` 收缩至最多 2 格不丢标签；
 *    `<960`（如 `720px`）主会话全宽铺满，旁栏以可关闭浮层覆盖其上。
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
  PanelRightOpen,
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
  collectStableLayoutTabIds,
  extractSideTabIds,
  getDropEdgeLabel,
  getDropRejectLabel,
  resolveActiveSideTabId,
  resolveDropEdge,
  resolveWorkbenchViewportMode,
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
  /** 可选受控拖拽预演态（用于 Storybook 与单测确定性检验让位动效或不可放反馈）。 */
  previewDrop?: SplitWorkbenchDropPreview | null;
  /** 可选关闭标签附加通知（例如同步回收旁问或终端句柄）。 */
  onTabClosed?: (tabId: string) => void;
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

/** 稳定挂载叶分屏内容槽 DOM，并同步向画布顶层 Portal 表注册与反注册。 */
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
  dragTabId: string | null;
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
  dragTabId,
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

  const activeTab = tabs[group.active];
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

  return (
    <section
      data-testid={`split-pane-${group.id}`}
      data-pane-id={group.id}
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
          isFocused && !hideHeader && 'ring-1 ring-foreground/20 ring-inset',
          isCenterAllowed && 'ring-[1.5px] ring-running/65 ring-inset',
          isRejected && 'ring-[1.5px] ring-destructive/65 ring-inset',
        )}
      >
        {/* 单会话极简模式隐藏标签头；多格或有工具标签时展示纸面顶栏 */}
        {!hideHeader ? (
          <header
            data-testid={`pane-header-${group.id}`}
            onDoubleClick={(event) => {
              if (canMaximize && event.target === event.currentTarget) {
                onToggleMaximize(group.id);
              }
            }}
            className={cn(
              'flex h-10 shrink-0 items-center gap-1 border-b border-border/60 px-1.5',
              isSideQuestionActive ? 'bg-paper-inset' : 'bg-paper',
            )}
          >
            <div
              role="group"
              data-pane-tablist="true"
              aria-label={pick(SPLIT_WORKBENCH_COPY.paneTablistLabel)}
              className="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto"
            >
              {group.tabs.map((tabId) => {
                const tab = tabs[tabId];
                if (!tab) return null;
                const isSelected = group.active === tabId;
                const isProtected = tabId === protectedSessionTabId;
                const titleText = pick(tab.title);
                const badgeText = tab.badge ? pick(tab.badge) : '';
                const isBeingDragged = dragTabId === tabId;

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
                      'group/tab relative flex h-7 max-w-[220px] shrink-0 items-center rounded-[7px] text-xs transition-colors duration-[180ms] ease-[var(--ease-tab)]',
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
                        'flex h-full min-w-0 items-center gap-1.5 rounded-[7px] text-left focus-visible:outline-2 focus-visible:outline-ring',
                        isProtected ? 'px-2.5' : 'pr-1.5 pl-2.5',
                      )}
                    >
                      {renderTabKindIcon(tab.kind, 'size-3.5 shrink-0')}
                      <span className="min-w-0 truncate font-medium">
                        {titleText}
                      </span>
                      {badgeText ? (
                        <span className="shrink-0 rounded-[4px] bg-secondary px-1 py-px text-2xs text-muted-foreground">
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
                          'mr-1 grid size-5 shrink-0 place-items-center rounded-[5px] text-muted-foreground transition-opacity duration-[120ms] ease-[var(--ease-out)] hover:bg-background/80 hover:text-foreground focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-ring',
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
            <span className="rounded-full border border-border bg-popover px-3 py-1 text-xs font-medium text-foreground shadow-sm">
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
            <span className="inline-flex items-center gap-1.5 rounded-full border border-destructive/40 bg-popover px-3 py-1 text-xs font-medium text-destructive shadow-sm">
              <Ban aria-hidden="true" className="size-3.5 shrink-0" />
              <span>
                {pick(getDropRejectLabel(dropRejectReason, maxPanes))}
              </span>
            </span>
          </div>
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

      {/* 拖拽期间激活的覆盖接管层，保证四向落点连续不抖动 */}
      {dragTabId ? (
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
  dragTabId: string | null;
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
  dragTabId,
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
        dragTabId={dragTabId}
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
  const percentA = Math.round(node.ratio * 100);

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
        className={cn('min-h-0 min-w-0', isResizingThis && 'transition-none')}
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
          dragTabId={dragTabId}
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
          onKeyboardResizeSplit={onKeyboardResizeSplit}
          onRegisterSlot={onRegisterSlot}
        />
      </div>

      {/* 拖拽 0ms 贴手分割线；双击复位 50/50 */}
      <div
        role="separator"
        tabIndex={maximizedGroupId ? -1 : 0}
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
        className={cn('min-h-0 min-w-0', isResizingThis && 'transition-none')}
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
          dragTabId={dragTabId}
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
          onKeyboardResizeSplit={onKeyboardResizeSplit}
          onRegisterSlot={onRegisterSlot}
        />
      </div>
    </div>
  );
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
  onTabClosed,
  onDuplicateCompareRejected,
  className,
}: SplitWorkbenchCanvasProps) {
  const { pick } = useI18n();
  const canvasRef = useRef<HTMLDivElement>(null);

  const [measuredViewport, setMeasuredViewport] =
    useState<ViewportSize>(FALLBACK_VIEWPORT);
  const [focusedGroupId, setFocusedGroupId] = useState<string | null>(null);
  const [maximizedGroupId, setMaximizedGroupId] = useState<string | null>(null);
  const [dragState, setDragState] = useState<ActiveDragState | null>(null);
  const [hoverDrop, setHoverDrop] = useState<HoverDropState | null>(null);
  const [resizingSplitId, setResizingSplitId] = useState<string | null>(null);
  const [narrowOverlayDismissed, setNarrowOverlayDismissed] = useState(false);
  const [narrowPreferredTabId, setNarrowPreferredTabId] = useState<
    string | null
  >(null);
  const [slotNodes, setSlotNodes] = useState<Record<string, HTMLDivElement>>(
    {},
  );
  const [tabHosts, setTabHosts] = useState<Record<string, HTMLDivElement>>({});
  const parkingRef = useRef<HTMLDivElement>(null);
  const occlusionHeldRef = useRef(false);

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

  // 拖拽或分割线拖动期间对称推送原生浏览器视口避让计数，组件卸载时安全回收。
  const holdOcclusion = useCallback((active: boolean) => {
    if (active && !occlusionHeldRef.current) {
      occlusionHeldRef.current = true;
      getOverlaysActions().pushNativeBrowserOcclusion();
    } else if (!active && occlusionHeldRef.current) {
      occlusionHeldRef.current = false;
      getOverlaysActions().popNativeBrowserOcclusion();
    }
  }, []);

  useEffect(
    () => () => {
      if (occlusionHeldRef.current) {
        occlusionHeldRef.current = false;
        getOverlaysActions().popNativeBrowserOcclusion();
      }
    },
    [],
  );

  const effectiveViewport = viewportOverride ?? measuredViewport;
  const viewportMode: WorkbenchViewportMode = resolveWorkbenchViewportMode(
    effectiveViewport.width,
  );
  const maxPanes = viewportMode === 'compact' ? COMPACT_MAX_PANES : MAX_PANES;

  // `960–1279px` 下经 `compactLayoutToMaxPanes` 收缩到最多 2 格且零标签丢失。
  const effectiveLayout = useMemo(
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

  // `<960px` 窄屏覆盖态派生数据。
  const sideTabIds = useMemo(
    () => extractSideTabIds(layout, protectedSessionTabId),
    [layout, protectedSessionTabId],
  );
  const activeNarrowSideTabId = useMemo(
    () =>
      resolveActiveSideTabId(
        layout,
        protectedSessionTabId,
        narrowPreferredTabId,
      ),
    [layout, protectedSessionTabId, narrowPreferredTabId],
  );
  const showNarrowOverlay =
    viewportMode === 'narrow' &&
    activeNarrowSideTabId !== null &&
    !narrowOverlayDismissed;

  // `Esc` 还原放大单格或关闭窄屏旁栏覆盖。
  useEffect(() => {
    if (!effectiveMaximizedGroupId && !showNarrowOverlay) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.isComposing) return;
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
  }, [effectiveMaximizedGroupId, showNarrowOverlay]);

  const registerSlot = useCallback(
    (slotId: string, element: HTMLDivElement | null) => {
      setSlotNodes((prev) => {
        if (element === null) {
          if (!(slotId in prev)) return prev;
          return Object.fromEntries(
            Object.entries(prev).filter(([key]) => key !== slotId),
          );
        }
        if (prev[slotId] === element) return prev;
        return { ...prev, [slotId]: element };
      });
    },
    [],
  );

  // 布局纯函数写操作封装。
  const handleOpenTool = useCallback(
    (tabId: string) => {
      const next = openToolTab(
        effectiveLayout,
        protectedSessionTabId,
        tabId,
        effectiveViewport,
      );
      if (next !== effectiveLayout) {
        onLayoutChange(next);
      }
      if (viewportMode === 'narrow') {
        setNarrowPreferredTabId(tabId);
        setNarrowOverlayDismissed(false);
      }
    },
    [
      effectiveLayout,
      protectedSessionTabId,
      effectiveViewport,
      onLayoutChange,
      viewportMode,
    ],
  );

  const handleOpenCompare = useCallback(
    (otherSessionTabId: string) => {
      if (
        otherSessionTabId === protectedSessionTabId ||
        findGroupByTab(effectiveLayout, otherSessionTabId) !== null
      ) {
        onDuplicateCompareRejected?.(otherSessionTabId);
      }
      const next = openCompareSession(
        effectiveLayout,
        protectedSessionTabId,
        otherSessionTabId,
        effectiveViewport,
      );
      if (next !== effectiveLayout) {
        onLayoutChange(next);
      }
      if (
        viewportMode === 'narrow' &&
        otherSessionTabId !== protectedSessionTabId
      ) {
        setNarrowPreferredTabId(otherSessionTabId);
        setNarrowOverlayDismissed(false);
      }
    },
    [
      effectiveLayout,
      protectedSessionTabId,
      effectiveViewport,
      onLayoutChange,
      onDuplicateCompareRejected,
      viewportMode,
    ],
  );

  const handleCloseTab = useCallback(
    (tabId: string) => {
      if (tabId === protectedSessionTabId) return;
      const next = closeTab(layout, tabId, protectedSessionTabId);
      if (next !== layout) {
        onLayoutChange(next);
        onTabClosed?.(tabId);
      }
    },
    [layout, protectedSessionTabId, onLayoutChange, onTabClosed],
  );

  const handleSelectTab = useCallback(
    (groupId: string, tabId: string) => {
      const next = setActiveTabInGroup(effectiveLayout, groupId, tabId);
      if (next !== effectiveLayout) {
        onLayoutChange(next);
      }
      setFocusedGroupId(groupId);
    },
    [effectiveLayout, onLayoutChange],
  );

  const handleToggleMaximize = useCallback((groupId: string) => {
    setMaximizedGroupId((prev) => (prev === groupId ? null : groupId));
  }, []);

  // 合并真实拖拽态与可选 Storybook/测试预演态，共用同一条 `canDropTab` 判定流水线。
  const effectiveDragTabId = dragState?.tabId ?? previewDrop?.tabId ?? null;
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
      if (!effectiveDragTabId) {
        return { allowed: false, reason: 'invalid' };
      }
      return canDropTab(
        effectiveLayout,
        effectiveDragTabId,
        targetGroupId,
        edge,
        effectiveViewport,
        maxPanes,
      );
    },
    [effectiveDragTabId, effectiveLayout, effectiveViewport, maxPanes],
  );

  const handleDragStartTab = useCallback(
    (event: ReactDragEvent<HTMLElement>, groupId: string, tabId: string) => {
      event.dataTransfer.setData(WORKBENCH_TAB_MIME, tabId);
      event.dataTransfer.setData('text/plain', tabId);
      event.dataTransfer.effectAllowed = 'move';
      setDragState({ tabId, sourceGroupId: groupId });
      holdOcclusion(true);
    },
    [holdOcclusion],
  );

  const handleDragEndTab = useCallback(() => {
    setDragState(null);
    setHoverDrop(null);
    holdOcclusion(false);
  }, [holdOcclusion]);

  const handleDragOverPane = useCallback(
    (event: ReactDragEvent<HTMLDivElement>, groupId: string) => {
      if (!dragState) return;
      event.preventDefault();
      const edge = resolveDropEdge(
        event.clientX,
        event.clientY,
        event.currentTarget.getBoundingClientRect(),
      );
      const verdict = canDropTab(
        effectiveLayout,
        dragState.tabId,
        groupId,
        edge,
        effectiveViewport,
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
        dragState?.tabId ||
        event.dataTransfer.getData(WORKBENCH_TAB_MIME) ||
        event.dataTransfer.getData('text/plain');
      const edge = resolveDropEdge(
        event.clientX,
        event.clientY,
        event.currentTarget.getBoundingClientRect(),
      );
      setDragState(null);
      setHoverDrop(null);
      holdOcclusion(false);
      if (!tabId) return;
      const next = moveTab(
        effectiveLayout,
        tabId,
        groupId,
        edge,
        effectiveViewport,
        maxPanes,
      );
      if (next !== effectiveLayout) {
        onLayoutChange(next);
      }
    },
    [
      dragState,
      effectiveLayout,
      effectiveViewport,
      maxPanes,
      onLayoutChange,
      holdOcclusion,
    ],
  );

  // 分割线 0ms 贴手拖拽（通过 latestLayoutRef 保证高频 pointermove 下始终基于最新树计算）。
  const latestLayoutRef = useRef(effectiveLayout);
  const latestViewportRef = useRef(effectiveViewport);
  useLayoutEffect(() => {
    latestLayoutRef.current = effectiveLayout;
    latestViewportRef.current = effectiveViewport;
  });

  const handleStartSplitResize = useCallback(
    (
      split: LayoutSplitNode,
      container: HTMLDivElement,
      event: ReactPointerEvent<HTMLDivElement>,
    ) => {
      event.preventDefault();
      const target = event.currentTarget;
      const pointerId = event.pointerId;
      if (typeof target.setPointerCapture === 'function') {
        try {
          target.setPointerCapture(pointerId);
        } catch {
          // 合成事件或无真实指针时安全回退到 window 监听。
        }
      }
      setResizingSplitId(split.id);
      holdOcclusion(true);

      const handlePointerMove = (moveEvent: PointerEvent) => {
        const rect = container.getBoundingClientRect();
        const rawRatio =
          split.dir === 'row'
            ? rect.width > 0
              ? (moveEvent.clientX - rect.left) / rect.width
              : split.ratio
            : rect.height > 0
              ? (moveEvent.clientY - rect.top) / rect.height
              : split.ratio;
        const next = resizeSplit(
          latestLayoutRef.current,
          split.id,
          rawRatio,
          latestViewportRef.current,
        );
        if (next !== latestLayoutRef.current) {
          latestLayoutRef.current = next;
          onLayoutChange(next);
        }
      };

      const finish = () => {
        window.removeEventListener('pointermove', handlePointerMove);
        window.removeEventListener('pointerup', finish);
        window.removeEventListener('pointercancel', finish);
        setResizingSplitId(null);
        holdOcclusion(false);
      };

      window.addEventListener('pointermove', handlePointerMove);
      window.addEventListener('pointerup', finish, { once: true });
      window.addEventListener('pointercancel', finish, { once: true });
    },
    [onLayoutChange, holdOcclusion],
  );

  const handleResetSplitRatio = useCallback(
    (splitId: string) => {
      const next = resizeSplit(
        effectiveLayout,
        splitId,
        DEFAULT_SPLIT_RATIO,
        effectiveViewport,
      );
      if (next !== effectiveLayout) {
        onLayoutChange(next);
      }
    },
    [effectiveLayout, effectiveViewport, onLayoutChange],
  );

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
      }
      if (nextRatio === null) return;
      event.preventDefault();
      const next = resizeSplit(
        effectiveLayout,
        split.id,
        nextRatio,
        effectiveViewport,
      );
      if (next !== effectiveLayout) {
        onLayoutChange(next);
      }
    },
    [effectiveLayout, effectiveViewport, onLayoutChange],
  );

  // 顶层按稳定排序 `tabId` 映射全部已挂载标签，为每个标签分配唯一持久 Portal 容器并动态挂入当前槽位。
  const stableTabIds = useMemo(
    () => collectStableLayoutTabIds(effectiveLayout),
    [effectiveLayout],
  );

  // 维持每个 `tabId` 独占且恒定的宿主 DOM 节点，保证 React `createPortal` 的 `containerInfo` 永不变更。
  useLayoutEffect(() => {
    setTabHosts((prev) => {
      let changed = false;
      const next: Record<string, HTMLDivElement> = {};
      const wanted = new Set(stableTabIds);
      for (const tabId of stableTabIds) {
        const existing = prev[tabId];
        if (existing) {
          next[tabId] = existing;
        } else {
          const element = document.createElement('div');
          element.dataset.tabPanelId = tabId;
          element.className = 'hidden';
          next[tabId] = element;
          changed = true;
        }
      }
      for (const tabId of Object.keys(prev)) {
        if (!wanted.has(tabId)) {
          prev[tabId]?.remove();
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [stableTabIds]);

  const tabPlacementMap = useMemo(() => {
    const placements = new Map<
      string,
      {
        slotId: string;
        groupId: string;
        isActive: boolean;
        isOverlay: boolean;
      }
    >();

    if (viewportMode === 'narrow') {
      const primaryGroup =
        findGroupByTab(layout, protectedSessionTabId) ?? listGroups(layout)[0];
      placements.set(protectedSessionTabId, {
        slotId: NARROW_MAIN_SLOT_ID,
        groupId: primaryGroup?.id ?? 'g-1',
        isActive: true,
        isOverlay: false,
      });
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
    protectedSessionTabId,
    sideTabIds,
    showNarrowOverlay,
    activeNarrowSideTabId,
    groups,
  ]);

  // 将每个标签的持久宿主节点无缝移入其当前叶分屏槽位（槽位暂未挂载时停靠于隐藏容器），零卸载重挂载。
  useLayoutEffect(() => {
    const parking = parkingRef.current;
    for (const tabId of stableTabIds) {
      const hostElement = tabHosts[tabId];
      const placement = tabPlacementMap.get(tabId);
      if (!hostElement || !placement) continue;

      const slotElement = slotNodes[placement.slotId];
      if (slotElement) {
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
  }, [tabHosts, stableTabIds, slotNodes, tabPlacementMap]);

  const draggedTab = effectiveDragTabId ? tabs[effectiveDragTabId] : undefined;
  const draggedTabTitle = draggedTab ? pick(draggedTab.title) : '';

  const activeNarrowSideTab = activeNarrowSideTabId
    ? tabs[activeNarrowSideTabId]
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

          {/* 720px 窄屏：旁栏以遮罩 + 浮层覆盖会话，可随时关闭 */}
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
                <header className="flex h-10 shrink-0 items-center gap-1 border-b border-border/60 px-1.5">
                  <div
                    role="group"
                    data-pane-tablist="true"
                    aria-label={pick(SPLIT_WORKBENCH_COPY.sideOverlayRegion)}
                    className="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto"
                  >
                    {sideTabIds.map((tabId) => {
                      const tab = tabs[tabId];
                      if (!tab) return null;
                      const isSelected = activeNarrowSideTabId === tabId;
                      const titleText = pick(tab.title);
                      return (
                        <div
                          key={tabId}
                          data-testid={`narrow-overlay-tab-${tabId}`}
                          className={cn(
                            'flex h-7 max-w-[180px] shrink-0 items-center rounded-[7px] text-xs transition-colors duration-[150ms] ease-[var(--ease-out)]',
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
                          </button>
                          <button
                            type="button"
                            aria-label={`${pick(SPLIT_WORKBENCH_COPY.closeTab)}: ${titleText}`}
                            onClick={() => {
                              handleCloseTab(tabId);
                            }}
                            className="mr-1 grid size-5 shrink-0 place-items-center rounded-[5px] text-muted-foreground hover:bg-background/80 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                          >
                            <X aria-hidden="true" className="size-3" />
                          </button>
                        </div>
                      );
                    })}
                  </div>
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
                    <X aria-hidden="true" className="size-3.5" />
                  </Button>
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
            dragTabId={effectiveDragTabId}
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
            onKeyboardResizeSplit={handleKeyboardResizeSplit}
            onRegisterSlot={registerSlot}
          />
        </div>
      )}

      {/* 按 tabId 稳定映射的保活内容投射层：每个 tabId 绑定唯一恒定 Portal 宿主节点，跨格换位与拆格零卸载重建 */}
      <div ref={parkingRef} className="hidden" aria-hidden="true" />
      {stableTabIds.map((tabId) => {
        const tab = tabs[tabId];
        const placement = tabPlacementMap.get(tabId);
        const hostElement = tabHosts[tabId];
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

        return createPortal(renderTabContent(tab, ctx), hostElement, tabId);
      })}
    </div>
  );
}
