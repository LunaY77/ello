import type { Session } from '@/lib/api';

/**
 * 右栏 `Chats` 多层嵌套树几何规范常量（严格 1:1 对齐 R5 设计规范）：
 * - 全行（含主会话与所有叶子行）统一预留 `16px` 折叠箭头槽，彻底根治子行左偏倒挂；
 * - `depth = 0..3` 分别按 `6 / 20 / 34 / 48px` 左内边距递进，图标严格落于 `26 / 40 / 54 / 68px`；
 * - `1px` 竖向引导线对准上级折叠箭头中轴（`14 / 28 / 42px`）；
 * - `depth >= 4` 视觉缩进封顶在 `48px`，叶子行于 `56px` 承接 `depth = 3` 箭头中轴绘制 `1px` 虚线引导轨。
 */
export const CHAT_TREE_BASE_PAD_LEFT = 6;
export const CHAT_TREE_INDENT_STEP = 14;
export const CHAT_TREE_MAX_VISUAL_DEPTH = 3;
export const CHAT_TREE_CHEVRON_SLOT = 16;
export const CHAT_TREE_CHEVRON_TO_ICON = 4;
export const CHAT_TREE_ICON_SIZE = 14;
export const CHAT_TREE_ICON_TO_TEXT = 6;
export const CHAT_TREE_MAX_DEPTH = 20;

export interface ChatRowGeometry {
  depth: number;
  visualDepth: number;
  paddingLeft: number;
  iconLeft: number;
  solidGuideXs: number[];
  isCappedDeep: boolean;
  /** `depth >= 4` 且无子折叠箭头时在 `56px` 处绘制虚线引导轨，否则为 `null`。 */
  cappedDashedGuideX: number | null;
}

export interface ChatTreeNode {
  session: Session;
  depth: number;
  parentTitle: string | null;
  ancestorTitles: readonly string[];
  children: ChatTreeNode[];
}

/** 根据层级与是否有子节点计算单行严格几何坐标与引导线横坐标。 */
export function computeChatRowGeometry(
  depth: number,
  hasChildren: boolean,
): ChatRowGeometry {
  const safeDepth = Math.max(0, depth);
  const visualDepth = Math.min(safeDepth, CHAT_TREE_MAX_VISUAL_DEPTH);
  const paddingLeft =
    CHAT_TREE_BASE_PAD_LEFT + visualDepth * CHAT_TREE_INDENT_STEP;
  const iconLeft =
    paddingLeft + CHAT_TREE_CHEVRON_SLOT + CHAT_TREE_CHEVRON_TO_ICON;

  const solidGuideXs: number[] = [];
  for (let level = 0; level < visualDepth; level += 1) {
    solidGuideXs.push(
      CHAT_TREE_BASE_PAD_LEFT + level * CHAT_TREE_INDENT_STEP + 8,
    );
  }

  const isCappedDeep = safeDepth > CHAT_TREE_MAX_VISUAL_DEPTH;
  const cappedDashedGuideX =
    isCappedDeep && !hasChildren
      ? CHAT_TREE_BASE_PAD_LEFT +
        CHAT_TREE_MAX_VISUAL_DEPTH * CHAT_TREE_INDENT_STEP +
        8
      : null;

  return {
    depth: safeDepth,
    visualDepth,
    paddingLeft,
    iconLeft,
    solidGuideXs,
    isCappedDeep,
    cappedDashedGuideX,
  };
}

/** 构造祖先链悬浮提示文本（如 `新对话 › Swarm AGY Dogfood › 检索策略对比与排序实验`）。 */
export function formatAncestorChainTitle(
  ancestorTitles: readonly string[],
): string | undefined {
  if (ancestorTitles.length === 0) return undefined;
  return ancestorTitles.join(' › ');
}

function sessionActivityRank(
  session: Session,
  hasActiveDescendant: boolean,
): number {
  const status = session.active_run?.status;
  if (status === 'waiting_for_user') return 3;
  if (
    status === 'running' ||
    status === 'queued' ||
    status === 'waiting_for_peer' ||
    hasActiveDescendant
  ) {
    return 2;
  }
  if (session.unread_count > 0 && !session.muted) return 1;
  return 0;
}

function isDirectActiveRun(session: Session): boolean {
  const status = session.active_run?.status;
  return (
    status === 'running' ||
    status === 'queued' ||
    status === 'waiting_for_peer' ||
    status === 'waiting_for_user'
  );
}

/**
 * 将某个 Bot 下的非主会话构建为防环、递归有序的任意深度会话树：
 * - 自环（`parent_session_id === id`）与孤立环（如 `A <-> B`）自动提根并由 `visited` 集合阻断，绝不丢失节点或死循环；
 * - 深度超过 `CHAT_TREE_MAX_DEPTH`（20）时熔断递归；
 * - 活跃度排序递归感知任意深度的运行中 / 待确认后代，再按 `updated_at` 倒序排列。
 */
export function buildBotChatTree(
  botSessions: readonly Session[],
  homeSessionId: string | null | undefined,
  fallbackTitle: string,
): ChatTreeNode[] {
  const subs = botSessions.filter(
    (s) => s.id !== homeSessionId && s.session_kind !== 'home',
  );
  if (subs.length === 0) return [];

  const subById = new Map<string, Session>();
  for (const s of subs) {
    subById.set(s.id, s);
  }

  const rawChildren = new Map<string, Session[]>();
  const roots: Session[] = [];

  for (const session of subs) {
    const pid = session.parent_session_id;
    if (pid && pid !== session.id && subById.has(pid)) {
      const list = rawChildren.get(pid) ?? [];
      list.push(session);
      rawChildren.set(pid, list);
    } else {
      roots.push(session);
    }
  }

  // 检查孤立环（如 A <-> B 互为父节点），确保每个会话均从某个根可达
  const reachable = new Set<string>();
  const markReachable = (startId: string) => {
    const stack = [startId];
    while (stack.length > 0) {
      const cur = stack.pop();
      if (!cur || reachable.has(cur)) continue;
      reachable.add(cur);
      const kids = rawChildren.get(cur) ?? [];
      for (const kid of kids) {
        if (!reachable.has(kid.id)) {
          stack.push(kid.id);
        }
      }
    }
  };
  for (const root of roots) {
    markReachable(root.id);
  }
  if (reachable.size < subs.length) {
    const remaining = subs
      .filter((s) => !reachable.has(s.id))
      .sort(
        (a, b) =>
          new Date(b.updated_at).getTime() - new Date(a.updated_at).getTime() ||
          a.id.localeCompare(b.id),
      );
    for (const orphan of remaining) {
      if (reachable.has(orphan.id)) continue;
      roots.push(orphan);
      markReachable(orphan.id);
    }
  }

  const activeDescendantMemo = new Map<string, boolean>();
  const hasActiveDescendant = (
    sessionId: string,
    visiting: Set<string>,
  ): boolean => {
    const cached = activeDescendantMemo.get(sessionId);
    if (cached !== undefined) return cached;
    if (visiting.has(sessionId)) return false;
    visiting.add(sessionId);
    let found = false;
    for (const child of rawChildren.get(sessionId) ?? []) {
      if (isDirectActiveRun(child) || hasActiveDescendant(child.id, visiting)) {
        found = true;
        break;
      }
    }
    visiting.delete(sessionId);
    activeDescendantMemo.set(sessionId, found);
    return found;
  };

  const sortByActivityAndTime = (a: Session, b: Session): number => {
    const rankDiff =
      sessionActivityRank(b, hasActiveDescendant(b.id, new Set())) -
      sessionActivityRank(a, hasActiveDescendant(a.id, new Set()));
    if (rankDiff !== 0) return rankDiff;
    const timeDiff =
      new Date(b.updated_at).getTime() - new Date(a.updated_at).getTime();
    if (timeDiff !== 0) return timeDiff;
    return a.id.localeCompare(b.id);
  };

  roots.sort(sortByActivityAndTime);
  for (const list of rawChildren.values()) {
    list.sort(sortByActivityAndTime);
  }

  const buildNode = (
    session: Session,
    depth: number,
    ancestorTitles: readonly string[],
    visited: ReadonlySet<string>,
  ): ChatTreeNode => {
    const nextVisited = new Set(visited);
    nextVisited.add(session.id);

    const selfTitle = session.title.trim() || fallbackTitle;
    const childAncestors = [...ancestorTitles, selfTitle];
    const children: ChatTreeNode[] = [];

    if (depth < CHAT_TREE_MAX_DEPTH) {
      for (const child of rawChildren.get(session.id) ?? []) {
        if (nextVisited.has(child.id)) continue;
        children.push(buildNode(child, depth + 1, childAncestors, nextVisited));
      }
    }

    return {
      session,
      depth,
      parentTitle:
        ancestorTitles.length > 0
          ? (ancestorTitles[ancestorTitles.length - 1] ?? null)
          : null,
      ancestorTitles,
      children,
    };
  };

  const tree: ChatTreeNode[] = [];
  const emittedRoots = new Set<string>();
  for (const root of roots) {
    if (emittedRoots.has(root.id)) continue;
    emittedRoots.add(root.id);
    tree.push(buildNode(root, 0, [], new Set()));
  }
  return tree;
}

/**
 * 递归过滤会话树：
 * - 若某深层子节点（`depth >= 2`）命中搜索，自动保留从根节点到该子节点的完整祖先路径；
 * - 若父节点自身命中且无特定子节点命中，保留父节点及其原有子树以方便展开查阅。
 */
export function filterChatTree(
  nodes: readonly ChatTreeNode[],
  predicate: (session: Session) => boolean,
): ChatTreeNode[] {
  const result: ChatTreeNode[] = [];
  for (const node of nodes) {
    const filteredChildren = filterChatTree(node.children, predicate);
    const selfMatched = predicate(node.session);
    if (selfMatched || filteredChildren.length > 0) {
      result.push({
        ...node,
        children:
          filteredChildren.length > 0
            ? filteredChildren
            : selfMatched
              ? node.children
              : [],
      });
    }
  }
  return result;
}
