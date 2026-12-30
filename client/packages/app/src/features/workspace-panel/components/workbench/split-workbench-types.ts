/**
 * 每会话 1–4 格二叉树分屏工作台、`/btw` 旁问面板与双会话对照的共享强类型与纯辅助函数。
 *
 * 架构不变量：
 * 1. 所有布局变更统一复用 `@/store/workbench-layout` 纯函数引擎，本模块仅补充展示元数据、
 *    三档窗口宽度映射（`>=1280` / `960–1279` / `<960`）、画布有效内容区扣除计算、
 *    全局 `Esc` 守卫、拖拽落点命中计算与稳定标签顺序提取。
 * 2. 所有用户可见默认文案均以 `LocalizedText`（`{ zh, en }`）表达，由组件经 `useI18n().pick()` 渲染，
 *    严禁在组件内硬编码单语字符串、技术状态码或修改全局 `messages.ts`。
 */

import type { ReactNode } from 'react';

import type { LocalizedText } from '@/lib/i18n';
import { getOverlaysState } from '@/store/overlays';
import {
  computePaneRects,
  listGroups,
  MIN_PANE_WIDTH,
  type DropEdge,
  type DropRejectReason,
  type LayoutNode,
  type PaneRect,
  type SplitDirection,
  type ViewportSize,
} from '@/store/workbench-layout';

/** 工作台叶节点支持的全部标签类型。 */
export type WorkbenchTabKind =
  | 'session'
  | 'launcher'
  | 'browser'
  | 'terminal'
  | 'file'
  | 'btw'
  | 'compare_session'
  | 'context';

/** 分屏 `36px` 对话格顶栏内嵌关联工作项芯片数据。 */
export interface SplitWorkbenchWorkItem {
  id: string;
  title: string;
  status: 'needs_you' | 'in_progress' | 'waiting' | 'done' | 'cancelled';
  onSelect: () => void;
}

/** 单个分屏标签的展示元数据（实际内容通过 `tabId` 稳定映射渲染）。 */
export interface SplitWorkbenchTab {
  /** 稳定标签唯一标识（渲染与保活的唯一键）。 */
  id: string;
  kind: WorkbenchTabKind;
  /** 标签标题；支持纯字符串或双语对象，由 `useI18n().pick()` 消费。 */
  title: string | LocalizedText;
  /** 可选紧凑附加标识（如域名或 Bot 纯名）。 */
  badge?: string | LocalizedText;
  /** 关联会话 ID（主会话、对照会话或旁问来源会话）。 */
  sessionId?: string;
  /** 关联 Bot ID（供一级分屏会话标签头渲染确定性归属头像）。 */
  botId?: string;
  /** 关联 Bot 纯名（零 `@` 前缀）。 */
  botName?: string;
  /** 关联 Bot 头像标识或地址。 */
  botAvatar?: string | null;
  /** 是否处于运行/流式输出态（仅渲染静冷蓝微点）。 */
  running?: boolean;
  /** 是否有待用户处理事项（仅渲染 6px 暖琥珀微点，严禁大面积铺底）。 */
  needsAttention?: boolean;
  /** 关联工作项芯片（并入对话格 `36px` 单行仪器顶栏，彻底消除消息流上方遮挡胶囊）。 */
  linkedWorkItems?: readonly SplitWorkbenchWorkItem[];
  /** 子会话委派回跳芯片（优雅并入对话格 `36px` 单行顶栏，消除叠加顶条）。 */
  delegationParent?: {
    label: string;
    onNavigate: () => void;
  };
  /** 常驻预览就绪微标（`StageReadyBanner` 8s 自动收起后仍常驻 `36px` 顶栏可点）。 */
  previewReady?: {
    label: string;
    url?: string;
    onOpen: () => void;
  };
  /** 标题悬停提示（如终端完整工作目录路径，单行头不额外占高）。 */
  headerTooltip?: string;
  /** 面板 `36px` 顶栏右侧内联紧凑操作区（如终端活跃端口一键预览胶囊）。 */
  headerActions?: ReactNode;
}

/** 旁问 `/btw` 生命周期状态。 */
export type SideQuestionStatus = 'streaming' | 'ready' | 'merged' | 'promoted';

/** 旁问禁止「带回结论」时的结构化阻断原因（回复中或后端 409 冲突）。 */
export type SideQuestionMergeBlockReason = 'streaming' | 'conflict_409';

/** 旁问面板中的单条对话消息。 */
export interface SideQuestionMessage {
  id: string;
  role: 'user' | 'assistant';
  content: string | LocalizedText;
  /** 可选紧凑时间文本（如 `14:02`）。 */
  timestamp?: string;
}

/** 原会话对话流内的旁问折叠行数据模型（对应 `SessionView.side_chats` 投影）。 */
export interface SideQuestionFoldRowData {
  id: string;
  /** 关联工作台布局中的旁问标签 ID，点击复开时用于打开或聚焦。 */
  tabId: string;
  /** 旁问问题文本：未带回时单行展示，点击可复开旁问面板。 */
  question: string | LocalizedText;
  status: SideQuestionStatus;
  /** 带回结论后的摘要文案（`status === 'merged'` 时默认展开展示）。 */
  conclusionSummary?: string | LocalizedText;
  /** 转成独立会话后的目标会话 ID（`status === 'promoted'` 时可用）。 */
  promotedSessionId?: string;
  /** 转成独立会话后的展示标题。 */
  promotedSessionTitle?: string | LocalizedText;
  /** 旁问对话轮数（可选元信息）。 */
  turnCount?: number;
}

/** 对应设计定稿 §6 的三档窗口宽度模式。 */
export type WorkbenchViewportMode = 'wide' | 'compact' | 'narrow';

/** 拖拽预演目标（同时供 Storybook 与单测确定性展示使用，绝不拦截画布点击）。 */
export interface SplitWorkbenchDropPreview {
  tabId: string;
  targetGroupId: string;
  edge: DropEdge;
}

/** 传给 `renderTabContent` 的运行时上下文，允许内容区直接驱动布局纯函数。 */
export interface SplitWorkbenchTabRenderContext {
  groupId: string;
  isActive: boolean;
  isMaximized: boolean;
  isOverlay: boolean;
  viewportMode: WorkbenchViewportMode;
  viewport: ViewportSize;
  /** 使用 `openToolTab` 在当前会话布局中打开或聚焦指定工具标签。 */
  openTool: (tabId: string) => void;
  /** 使用 `openCompareSession` 将另一会话放到旁边对照（自动拒绝同会话重复）。 */
  openCompare: (otherSessionTabId: string) => void;
  /** 关闭当前标签（主会话标签受保护，调用无副作用）。 */
  closeSelf: () => void;
}

/** `960–1279px` 中等宽度下的最大并行分屏数（其余标签自动归并到第 2 格不丢失）。 */
export const COMPACT_MAX_PANES = 2;

/** `>= 1280px` 进入全量 1–4 格宽屏模式。 */
export const WIDE_BREAKPOINT = 1280;

/** `960–1279px` 进入最多 2 格收缩模式；`< 960px` 进入旁栏覆盖模式。 */
export const COMPACT_BREAKPOINT = 960;

/** 边缘四向拆格判定阈值（距容器四边 25% 范围内判定为拆格，中心 50% 为并入标签组）。 */
export const DROP_EDGE_THRESHOLD = 0.25;

/** Pointer 拖拽启动移动阈值（px），用于区分普通点击切标签与拖拽重排/拆格。 */
export const TAB_DRAG_THRESHOLD_PX = 4;

/** 无缝平铺多格画布四周外边距总占用（`0px`，彻底移除外圈桌垫沟壑）。 */
export const CANVAS_PADDING_TOTAL = 0;

/** 无缝 `1px` 分屏分割线占用像素宽度（视觉 `1px solid var(--border)`，中心保留 `6px` 透明拖拽热区）。 */
export const SPLIT_GUTTER_SIZE = 1;

/** HTML5 Drag-and-Drop 私有 MIME 类型，避免误接外部文本拖入。 */
export const WORKBENCH_TAB_MIME = 'application/x-ello-workbench-tab';

/** 未测量前（例如 jsdom 无布局引擎时）的兜底视口尺寸。 */
export const FALLBACK_VIEWPORT: ViewportSize = {
  width: 1280,
  height: 760,
};

const FOREGROUND_OVERLAY_SELECTOR =
  '[role="dialog"], [role="alertdialog"], [aria-modal="true"], [role="menu"], [role="listbox"], [data-radix-popper-content-wrapper]';

const EDITABLE_OR_TERMINAL_SELECTOR =
  'input, textarea, select, [contenteditable=""], [contenteditable="true"], [role="textbox"], .xterm';

/** 以 `Object.hasOwn` 安全读取标签元数据，杜绝 `toString`/`__proto__` 等原型链属性命中。 */
export function getOwnTab(
  tabs: Readonly<Record<string, SplitWorkbenchTab>>,
  tabId: string,
): SplitWorkbenchTab | undefined {
  return Object.prototype.hasOwnProperty.call(tabs, tabId)
    ? tabs[tabId]
    : undefined;
}

/** 根据整窗/指定视口宽度映射三档排版模式。 */
export function resolveWorkbenchViewportMode(
  width: number,
): WorkbenchViewportMode {
  if (width >= WIDE_BREAKPOINT) return 'wide';
  if (width >= COMPACT_BREAKPOINT) return 'compact';
  return 'narrow';
}

/**
 * 根据宿主内容区画布真实可用宽度映射排版模式：
 * - 画布扣除左右边栏后，只要能容纳两格最小宽（`2 × 320 + 16 + 8 = 664px`）即进入 `wide` 多格模式（上限 4 格），
 *   不再在 `< 992px` 处强加 2 格伪上限；能否继续拆出第 3/4 格完全由二叉树叶节点逐层递归几何校验（`>= 320×200`）决定，
 *   确保默认 `1200×800` 桌面窗（扣除 `272px` 侧栏后画布 `918×756`）支持「左 1 + 右上下 2」乃至「2×2 四格」；
 * - 小于 `664px` 时退回旁栏覆盖层（`narrow`），避免挤压主会话纸面。
 */
export function resolveLiveCanvasViewportMode(
  canvasWidth: number,
): WorkbenchViewportMode {
  const splitCanvasMin =
    MIN_PANE_WIDTH * 2 + CANVAS_PADDING_TOTAL + SPLIT_GUTTER_SIZE;
  if (canvasWidth >= splitCanvasMin) return 'wide';
  return 'narrow';
}

/** 扣除画布四周外边距（`CANVAS_PADDING_TOTAL = 16px`），得到二叉树根容器真实内容区宽高。 */
export function computeCanvasContentViewport(
  viewport: ViewportSize,
): ViewportSize {
  return {
    width: Math.max(0, viewport.width - CANVAS_PADDING_TOTAL),
    height: Math.max(0, viewport.height - CANVAS_PADDING_TOTAL),
  };
}

/**
 * 基于真实二叉树结构计算每个叶分屏的内容矩形：先扣除画布 `16px` 外边距，
 * 再沿二叉树每个 `split` 节点逐层扣减 `SPLIT_GUTTER_SIZE (8px)`，与实际 Flex 布局严格一致。
 */
export function computeWorkbenchPaneRects(
  viewport: ViewportSize,
  layout: LayoutNode,
): Record<string, PaneRect> {
  return computePaneRects(
    layout,
    computeCanvasContentViewport(viewport),
    SPLIT_GUTTER_SIZE,
  );
}

/**
 * 递归统计布局树在指定轴向上的最大串联分割线数量；
 * 若指定 `pendingTargetGroupId` 与拆格方向 `pendingAxis`，仅在该目标叶分支叠加 1 条分割线，
 * 避免对并行分支（如左 1 + 右上下 2 拆左下角）重复叠加不存在的串联分割线。
 */
function countMaxAxisSplits(
  node: LayoutNode,
  axis: SplitDirection,
  pendingTargetGroupId?: string,
  pendingAxis?: SplitDirection,
): number {
  if (node.type === 'group') {
    return pendingAxis === axis &&
      pendingTargetGroupId !== undefined &&
      node.id === pendingTargetGroupId
      ? 1
      : 0;
  }
  const aSplits = countMaxAxisSplits(
    node.a,
    axis,
    pendingTargetGroupId,
    pendingAxis,
  );
  const bSplits = countMaxAxisSplits(
    node.b,
    axis,
    pendingTargetGroupId,
    pendingAxis,
  );
  if (node.dir === axis) {
    return aSplits + bSplits + 1;
  }
  return Math.max(aSplits, bSplits);
}

/**
 * 扣除画布外边距（`16px`）与按树结构统计的分割线占用（每条 `8px`），得到净可用内容视口尺寸；
 * 当传入 `targetGroupId` 时仅对目标叶分支增量计算，避免并行分支重复扣减。
 */
export function computeInnerWorkbenchViewport(
  viewport: ViewportSize,
  layout: LayoutNode,
  pendingSplitEdge?: DropEdge,
  targetGroupId?: string,
): ViewportSize {
  const pendingAxis: SplitDirection | undefined =
    pendingSplitEdge === 'left' || pendingSplitEdge === 'right'
      ? 'row'
      : pendingSplitEdge === 'top' || pendingSplitEdge === 'bottom'
        ? 'col'
        : undefined;
  const rowSplits = targetGroupId
    ? countMaxAxisSplits(layout, 'row', targetGroupId, pendingAxis)
    : countMaxAxisSplits(layout, 'row') + (pendingAxis === 'row' ? 1 : 0);
  const colSplits = targetGroupId
    ? countMaxAxisSplits(layout, 'col', targetGroupId, pendingAxis)
    : countMaxAxisSplits(layout, 'col') + (pendingAxis === 'col' ? 1 : 0);
  return {
    width: Math.max(
      0,
      viewport.width - CANVAS_PADDING_TOTAL - rowSplits * SPLIT_GUTTER_SIZE,
    ),
    height: Math.max(
      0,
      viewport.height - CANVAS_PADDING_TOTAL - colSplits * SPLIT_GUTTER_SIZE,
    ),
  };
}

/**
 * 在不修改外部 3–4 格原始布局树的前提下，对 `compact` 模式派生的 2 格视图叠加本地活动标签与分割比例覆写。
 */
export function applyCompactViewOverrides(
  node: LayoutNode,
  activeByGroup: ReadonlyMap<string, string>,
  ratioBySplit: ReadonlyMap<string, number>,
): LayoutNode {
  if (node.type === 'group') {
    const preferred = activeByGroup.get(node.id);
    if (
      preferred &&
      preferred !== node.active &&
      node.tabs.includes(preferred)
    ) {
      return { ...node, active: preferred };
    }
    return node;
  }
  const nextA = applyCompactViewOverrides(node.a, activeByGroup, ratioBySplit);
  const nextB = applyCompactViewOverrides(node.b, activeByGroup, ratioBySplit);
  const preferredRatio = ratioBySplit.get(node.id);
  const nextRatio =
    preferredRatio !== undefined && Number.isFinite(preferredRatio)
      ? preferredRatio
      : node.ratio;
  if (nextA === node.a && nextB === node.b && nextRatio === node.ratio) {
    return node;
  }
  return { ...node, ratio: nextRatio, a: nextA, b: nextB };
}

/** 判断是否为 IME 组合输入态（同时覆盖标准 `isComposing` 与 WebKit `keyCode === 229`）。 */
function isImeComposingKeyEvent(event: {
  isComposing?: boolean;
  keyCode?: number;
}): boolean {
  return event.isComposing === true || event.keyCode === 229;
}

/**
 * 判断全局 `Escape` 按键事件是否应由当前分屏工作台消费：
 * 1. 拦截已消费、长按重复、带修饰键或 IME 组合输入（含 WebKit `keyCode === 229`）；
 * 2. 拦截画布未挂载、隐藏或处于 `[inert]` 后台保活容器内的情形；
 * 3. 拦截全局弹窗 Store 或 DOM 前景浮层（dialog/menu/listbox/radix popper）打开的情形；
 * 4. 拦截焦点或事件源位于输入框、编辑器或 `.xterm` 终端内的情形。
 */
export function shouldHandleWorkbenchEscape(
  event: KeyboardEvent,
  canvasRoot: HTMLElement | null,
): boolean {
  if (event.key !== 'Escape') return false;
  if (event.defaultPrevented || event.repeat) return false;
  if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) {
    return false;
  }
  if (isImeComposingKeyEvent(event)) return false;

  if (!canvasRoot || !canvasRoot.isConnected) return false;
  if (canvasRoot.closest('[inert], [hidden], [aria-hidden="true"]')) {
    return false;
  }
  if (
    typeof window !== 'undefined' &&
    typeof window.getComputedStyle === 'function'
  ) {
    const style = window.getComputedStyle(canvasRoot);
    if (style.display === 'none' || style.visibility === 'hidden') {
      return false;
    }
  }

  if (getOverlaysState().dialog !== null) return false;

  if (typeof document !== 'undefined') {
    const foregroundLayers = document.querySelectorAll(
      FOREGROUND_OVERLAY_SELECTOR,
    );
    for (const layer of foregroundLayers) {
      if (
        layer.closest('[hidden], [inert]') ||
        layer.getAttribute('data-state') === 'closed'
      ) {
        continue;
      }
      return false;
    }

    const activeElement = document.activeElement;
    if (
      activeElement instanceof Element &&
      activeElement.closest(EDITABLE_OR_TERMINAL_SELECTOR)
    ) {
      return false;
    }
  }

  if (
    event.target instanceof Element &&
    event.target.closest(EDITABLE_OR_TERMINAL_SELECTOR)
  ) {
    return false;
  }

  return true;
}

/**
 * 按指针相对目标叶分屏矩形的位置计算五向落点：
 * 四周各 25% 区域对应 `left / right / top / bottom` 拆格让位，中心区域对应 `center` 并入同格标签栏。
 */
export function resolveDropEdge(
  clientX: number,
  clientY: number,
  rect: Pick<DOMRectReadOnly, 'left' | 'top' | 'width' | 'height'>,
): DropEdge {
  if (
    rect.width <= 0 ||
    rect.height <= 0 ||
    !Number.isFinite(clientX) ||
    !Number.isFinite(clientY)
  ) {
    return 'center';
  }
  const rx = Math.min(1, Math.max(0, (clientX - rect.left) / rect.width));
  const ry = Math.min(1, Math.max(0, (clientY - rect.top) / rect.height));
  const candidates: Array<[Exclude<DropEdge, 'center'>, number]> = [
    ['left', rx],
    ['right', 1 - rx],
    ['top', ry],
    ['bottom', 1 - ry],
  ];
  candidates.sort((a, b) => a[1] - b[1]);
  const nearest = candidates[0];
  if (!nearest) return 'center';
  return nearest[1] < DROP_EDGE_THRESHOLD ? nearest[0] : 'center';
}

/**
 * 按水平指针坐标相对标签栏内各标签矩形的中点位置，计算插入槽位索引（`[0, tabRects.length]`）。
 * 用于同栏排序与跨栏插入指定位置时的实时落点与 `2px` 竖向指示线定位。
 */
export function resolveTabBarInsertIndex(
  clientX: number,
  tabRects: readonly Pick<DOMRectReadOnly, 'left' | 'width'>[],
): number {
  if (!Number.isFinite(clientX) || tabRects.length === 0) {
    return 0;
  }
  for (let i = 0; i < tabRects.length; i += 1) {
    const rect = tabRects[i];
    if (!rect) continue;
    const midpoint = rect.left + rect.width / 2;
    if (clientX < midpoint) {
      return i;
    }
  }
  return tabRects.length;
}

/**
 * 提取布局树中全部有效唯一 `tabId`（过滤不在 `tabs` 字典内的孤立 ID），并按字母序稳定排列供顶层 Portal 挂载。
 * 保证无论标签在二叉树内如何换位、拆格或折叠，React 子树 Key 与挂载次序完全不变，零重建。
 */
export function collectStableLayoutTabIds(
  layout: LayoutNode,
  tabs?: Readonly<Record<string, SplitWorkbenchTab>>,
): string[] {
  const seen = new Set<string>();
  for (const group of listGroups(layout)) {
    for (const tabId of group.tabs) {
      if (tabs && !getOwnTab(tabs, tabId)) continue;
      seen.add(tabId);
    }
  }
  return Array.from(seen).sort((a, b) => a.localeCompare(b));
}

/**
 * 按视觉顺序提取除主会话之外的全部有效旁栏标签 ID（用于 `<960px` 窄屏覆盖层标签切换）。
 */
export function extractSideTabIds(
  layout: LayoutNode,
  protectedSessionTabId: string,
  tabs?: Readonly<Record<string, SplitWorkbenchTab>>,
): string[] {
  const seen = new Set<string>();
  const ordered: string[] = [];
  for (const group of listGroups(layout)) {
    for (const tabId of group.tabs) {
      if (tabId === protectedSessionTabId || seen.has(tabId)) continue;
      if (tabs && !getOwnTab(tabs, tabId)) continue;
      seen.add(tabId);
      ordered.push(tabId);
    }
  }
  return ordered;
}

/**
 * 为 `<960px` 窄屏覆盖层解析当前应显示的旁栏标签：
 * 优先保留用户手动选中的 `preferredTabId`，其次取非主会话分组当前的 `active`，最后回退到首个旁栏标签。
 */
export function resolveActiveSideTabId(
  layout: LayoutNode,
  protectedSessionTabId: string,
  preferredTabId: string | null,
  tabs?: Readonly<Record<string, SplitWorkbenchTab>>,
): string | null {
  const sideTabIds = extractSideTabIds(layout, protectedSessionTabId, tabs);
  if (sideTabIds.length === 0) return null;
  if (preferredTabId && sideTabIds.includes(preferredTabId)) {
    return preferredTabId;
  }
  for (const group of listGroups(layout)) {
    if (
      group.active !== protectedSessionTabId &&
      sideTabIds.includes(group.active)
    ) {
      return group.active;
    }
  }
  return sideTabIds[0] ?? null;
}

/** 集中管理分屏工作台的双语静态文案（全部经 `useI18n().pick()` 消费，零技术状态码外泄）。 */
export const SPLIT_WORKBENCH_COPY = {
  newTab: { zh: '新标签页', en: 'New Tab' },
  maximizePane: { zh: '放大此格', en: 'Maximize pane' },
  restorePane: { zh: '还原分屏（Esc）', en: 'Restore split (Esc)' },
  closeTab: { zh: '关闭标签', en: 'Close tab' },
  resizeSplit: { zh: '调整分屏大小', en: 'Resize split pane' },
  resetSplitHint: { zh: '双击复位 50/50', en: 'Double-click to reset 50/50' },
  dropMergeHere: { zh: '并入此格标签栏', en: 'Add to this pane' },
  dropSplitLeft: { zh: '放到左侧', en: 'Place on left' },
  dropSplitRight: { zh: '放到右侧', en: 'Place on right' },
  dropSplitTop: { zh: '放到上方', en: 'Place on top' },
  dropSplitBottom: { zh: '放到下方', en: 'Place on bottom' },
  dropRejectMinSize: {
    zh: '空间不足：最小 320×200',
    en: 'Min pane size: 320×200',
  },
  dropRejectInvalid: {
    zh: '当前位置无法放置',
    en: 'Cannot place tab here',
  },
  sideOverlayRegion: { zh: '旁边的一栏', en: 'Side pane overlay' },
  paneTablistLabel: { zh: '分屏标签栏', en: 'Pane tabs' },
  closeSideOverlay: { zh: '收起旁栏', en: 'Hide side pane' },
  reopenSideOverlay: { zh: '展开旁栏', en: 'Show side pane' },
  compareBadge: { zh: '对照', en: 'Compare' },
  sideQuestionBadge: { zh: '旁问', en: 'Side question' },
  sideQuestionRegion: { zh: '旁问面板', en: 'Side question pane' },
  sideQuestionPromote: { zh: '转成会话', en: 'Turn into chat' },
  sideQuestionMerge: { zh: '带回结论', en: 'Bring conclusion back' },
  sideQuestionClose: { zh: '关闭旁问', en: 'Close side question' },
  sideQuestionPlaceholder: {
    zh: '顺便问一句',
    en: 'Ask a quick side question',
  },
  sideQuestionInputLabel: { zh: '旁问输入', en: 'Side question input' },
  sideQuestionSend: { zh: '发送旁问', en: 'Send side question' },
  sideQuestionStreamingHint: {
    zh: '正在回复，完成后可带回',
    en: 'Replying — bring back once done',
  },
  sideQuestionConflict409Hint: {
    zh: '仍在回复，完成后可带回',
    en: 'Still replying — bring back once done',
  },
  sideQuestionMergedNotice: {
    zh: '结论已带回原会话',
    en: 'Conclusion brought back to session',
  },
  sideQuestionPromotedNotice: {
    zh: '已转成独立会话',
    en: 'Turned into standalone chat',
  },
  sideQuestionOpenPromoted: {
    zh: '打开会话',
    en: 'Open chat',
  },
  sideQuestionReplying: { zh: '正在回复', en: 'Replying' },
  sideQuestionEmpty: {
    zh: '临时问一句，不打断原会话',
    en: 'Ask a quick question without interrupting the main chat',
  },
  sideQuestionFoldReopen: { zh: '打开旁问', en: 'Open side question' },
  sideQuestionFoldToggle: {
    zh: '展开或收起旁问结论',
    en: 'Toggle side question conclusion',
  },
  sideQuestionFoldPromotedTag: { zh: '已转会话', en: 'Promoted' },
  sideQuestionFoldStreamingTag: { zh: '回复中', en: 'Replying' },
  sideQuestionFoldMergedTag: { zh: '已带回结论', en: 'Conclusion added' },
} as const satisfies Record<string, LocalizedText>;

/** 根据 `canDropTab` 拒绝原因生成双语提示（支持按当前最大格数动态插值）。 */
export function getDropRejectLabel(
  reason: DropRejectReason | undefined,
  maxPanes: number,
): LocalizedText {
  if (reason === 'max_panes') {
    return {
      zh: `已达上限：最多 ${maxPanes} 格`,
      en: `Max ${maxPanes} panes reached`,
    };
  }
  if (reason === 'min_size') {
    return SPLIT_WORKBENCH_COPY.dropRejectMinSize;
  }
  return SPLIT_WORKBENCH_COPY.dropRejectInvalid;
}

/** 获取指定落点方向的双语提示文案。 */
export function getDropEdgeLabel(edge: DropEdge): LocalizedText {
  switch (edge) {
    case 'left':
      return SPLIT_WORKBENCH_COPY.dropSplitLeft;
    case 'right':
      return SPLIT_WORKBENCH_COPY.dropSplitRight;
    case 'top':
      return SPLIT_WORKBENCH_COPY.dropSplitTop;
    case 'bottom':
      return SPLIT_WORKBENCH_COPY.dropSplitBottom;
    case 'center':
      return SPLIT_WORKBENCH_COPY.dropMergeHere;
  }
}
