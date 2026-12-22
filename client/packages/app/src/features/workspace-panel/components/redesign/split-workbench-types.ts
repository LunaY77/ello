/**
 * 每会话 1–4 格二叉树分屏工作台、`/btw` 旁问面板与双会话对照的共享强类型与纯辅助函数。
 *
 * 架构不变量：
 * 1. 所有布局变更统一复用 `@/store/workbench-layout` 纯函数引擎，本模块仅补充展示元数据、
 *    三档窗口宽度映射（`>=1280` / `960–1279` / `<960`）、拖拽落点命中计算与稳定标签顺序提取。
 * 2. 所有用户可见默认文案均以 `LocalizedText`（`{ zh, en }`）表达，由组件经 `useI18n().pick()` 渲染，
 *    严禁在组件内硬编码单语字符串或修改全局 `messages.ts`。
 */

import type { LocalizedText } from '@/lib/i18n';
import {
  listGroups,
  type DropEdge,
  type DropRejectReason,
  type LayoutNode,
  type ViewportSize,
} from '@/store/workbench-layout';

/** 工作台叶节点支持的全部标签类型。 */
export type WorkbenchTabKind =
  | 'session'
  | 'browser'
  | 'terminal'
  | 'file'
  | 'btw'
  | 'compare_session'
  | 'context';

/** 单个分屏标签的展示元数据（实际内容通过 `tabId` 稳定映射渲染）。 */
export interface SplitWorkbenchTab {
  /** 稳定标签唯一标识（渲染与保活的唯一键）。 */
  id: string;
  kind: WorkbenchTabKind;
  /** 标签标题；支持纯字符串或双语对象，由 `useI18n().pick()` 消费。 */
  title: string | LocalizedText;
  /** 可选紧凑附加标识（如域名或状态徽章）。 */
  badge?: string | LocalizedText;
  /** 关联会话 ID（主会话、对照会话或旁问来源会话）。 */
  sessionId?: string;
  /** 关联 Bot 纯名（零 `@` 前缀）。 */
  botName?: string;
  /** 关联 Bot 头像标识或地址。 */
  botAvatar?: string | null;
  /** 是否处于运行/流式输出态（仅渲染静冷蓝微点）。 */
  running?: boolean;
  /** 是否有待用户处理事项（仅渲染 6px 暖琥珀微点，严禁大面积铺底）。 */
  needsAttention?: boolean;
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

/** 拖拽预演目标（同时供真实 HTML5 拖拽与 Storybook/单测确定性展示使用）。 */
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

/** 边缘四向拆格判定阈值（距容器四边 30% 范围内判定为拆格，中心 40% 为并入标签组）。 */
export const DROP_EDGE_THRESHOLD = 0.3;

/** HTML5 Drag-and-Drop 私有 MIME 类型，避免误接外部文本拖入。 */
export const WORKBENCH_TAB_MIME = 'application/x-ello-workbench-tab';

/** 未测量前（例如 jsdom 无布局引擎时）的兜底视口尺寸。 */
export const FALLBACK_VIEWPORT: ViewportSize = {
  width: 1280,
  height: 760,
};

/** 根据当前容器宽度映射三档排版模式。 */
export function resolveWorkbenchViewportMode(
  width: number,
): WorkbenchViewportMode {
  if (width >= WIDE_BREAKPOINT) return 'wide';
  if (width >= COMPACT_BREAKPOINT) return 'compact';
  return 'narrow';
}

/**
 * 按指针相对目标叶分屏矩形的位置计算五向落点：
 * 四周各 30% 区域对应 `left / right / top / bottom` 拆格让位，中心区域对应 `center` 并入同格标签栏。
 */
export function resolveDropEdge(
  clientX: number,
  clientY: number,
  rect: Pick<DOMRectReadOnly, 'left' | 'top' | 'width' | 'height'>,
): DropEdge {
  if (rect.width <= 0 || rect.height <= 0) return 'center';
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
 * 提取布局树中全部唯一 `tabId`，并按字母序稳定排列供顶层 Portal 列表挂载。
 * 保证无论标签在二叉树内如何换位、拆格或折叠，React 子树 Key 与挂载次序完全不变，零重建。
 */
export function collectStableLayoutTabIds(layout: LayoutNode): string[] {
  const seen = new Set<string>();
  for (const group of listGroups(layout)) {
    for (const tabId of group.tabs) {
      seen.add(tabId);
    }
  }
  return Array.from(seen).sort((a, b) => a.localeCompare(b));
}

/**
 * 按视觉顺序提取除主会话之外的全部旁栏标签 ID（用于 `<960px` 窄屏覆盖层标签切换）。
 */
export function extractSideTabIds(
  layout: LayoutNode,
  protectedSessionTabId: string,
): string[] {
  const seen = new Set<string>();
  const ordered: string[] = [];
  for (const group of listGroups(layout)) {
    for (const tabId of group.tabs) {
      if (tabId === protectedSessionTabId || seen.has(tabId)) continue;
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
): string | null {
  const sideTabIds = extractSideTabIds(layout, protectedSessionTabId);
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

/** 集中管理重构工作台的双语静态文案（全部经 `useI18n().pick()` 消费）。 */
export const SPLIT_WORKBENCH_COPY = {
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
    zh: '空间不足：每格不能小于 320×200',
    en: 'Not enough space: minimum pane size is 320×200',
  },
  dropRejectInvalid: {
    zh: '当前位置无法放置',
    en: 'Cannot place tab here',
  },
  sideOverlayRegion: { zh: '旁边的一栏', en: 'Side pane overlay' },
  paneTablistLabel: { zh: '分屏标签栏', en: 'Pane tabs' },
  closeSideOverlay: { zh: '关闭旁栏覆盖', en: 'Close side overlay' },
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
    zh: '回复中，完成后可带回结论',
    en: 'Replying — bring back when finished',
  },
  sideQuestionConflict409Hint: {
    zh: '旁问仍在运行（409），请稍后再带回结论',
    en: 'Side question still running (409) — wait to merge',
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
      zh: `已达上限：最多同时分出 ${maxPanes} 格`,
      en: `Limit reached: maximum ${maxPanes} panes`,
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
