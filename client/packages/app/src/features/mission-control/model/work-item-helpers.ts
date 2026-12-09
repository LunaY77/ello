import type {
  WorkItemProgressSummary,
  WorkItemStatus,
  WorkItemView,
} from '@/lib/api';

export type MissionControlBucket =
  'needs_you' | 'in_progress' | 'waiting' | 'planned' | 'done';

export type MissionControlScope = 'active' | 'all';

export interface ProgressMetrics {
  total: number;
  done: number;
  cancelled: number;
  denom: number;
  ratio: number;
  hasNeedsYou: boolean;
}

export interface MissionControlRowEntry {
  /** 列表唯一渲染键（跨组置顶投影与原始子项可并存，不冲突）。 */
  rowKey: string;
  item: WorkItemView;
  bucket: MissionControlBucket;
  /** `parent` 根项、`child` 缩进 1px L 形委派子项、`projected` 跨组置顶审批投影、`orphan` 筛选结果孤儿项。 */
  variant: 'parent' | 'child' | 'projected' | 'orphan';
  /** `variant === 'child'` 时标识是否为该父节点下最后一个可见子项（末项竖干截断无悬尾）。 */
  isLastChild: boolean;
  /** 当为投影行或筛选孤儿项时展示 `↳ {parentTitle}` 面包屑。 */
  parentTitle?: string;
}

export interface MissionControlGroupSection {
  bucket: MissionControlBucket;
  rows: MissionControlRowEntry[];
  /** 分组内主项数量（供分组标题计数）。 */
  count: number;
}

/**
 * 按容器实时可用宽度贪心铺满活跃 Bot 微胶囊：
 * - 若全部活跃 Bot 放得下，返回全量且不渲染 `+{K} 活跃`；
 * - 仅当确实溢出时，为 `+{K} 活跃` 预留宽度并展示尽可能多的活跃 Bot；
 * - 若容器尚未测量（`availableWidth <= 0`，如 jsdom），温和展示全部活跃 Bot。
 */
export function computeVisibleActiveChipCount(
  chipWidths: readonly number[],
  availableWidth: number,
  moreButtonWidth = 64,
  gapPx = 6,
): number {
  const total = chipWidths.length;
  if (total === 0) return 0;
  if (availableWidth <= 0) return total;

  let fullWidth = 0;
  for (let i = 0; i < total; i += 1) {
    fullWidth += (chipWidths[i] ?? 0) + (i > 0 ? gapPx : 0);
  }
  if (fullWidth <= availableWidth) {
    return total;
  }

  const budget = Math.max(0, availableWidth - moreButtonWidth - gapPx);
  let used = 0;
  let count = 0;
  for (let i = 0; i < total; i += 1) {
    const w = chipWidths[i] ?? 0;
    const needed = count > 0 ? w + gapPx : w;
    if (used + needed <= budget) {
      used += needed;
      count += 1;
    } else {
      break;
    }
  }
  return count;
}

/** 终态判定（`done` / `cancelled`）。 */
export function isTerminalWorkItemStatus(status: WorkItemStatus): boolean {
  return status === 'done' || status === 'cancelled';
}

/**
 * 6 态后端枚举 + `pending_inbox_count > 0` 自动冒泡 → 分组映射：
 * `Needs you` → `In progress` → `Waiting` → `Planned` → `Done`。
 */
export function getWorkItemBucket(
  item: Pick<WorkItemView, 'status' | 'pending_inbox_count'>,
): MissionControlBucket {
  if (isTerminalWorkItemStatus(item.status)) {
    return 'done';
  }
  if (item.status === 'needs_you' || item.pending_inbox_count > 0) {
    return 'needs_you';
  }
  if (item.status === 'waiting') {
    return 'waiting';
  }
  if (item.status === 'planned') {
    return 'planned';
  }
  return 'in_progress';
}

/**
 * 计算微型聚合进度环口径：`cancelled` 不计入完成率分母，结果钳制于 `[0, 1]`。
 */
export function computeProgressMetrics(
  progress?: WorkItemProgressSummary | null,
): ProgressMetrics {
  const total = Math.max(0, progress?.total ?? 0);
  const done = Math.max(0, progress?.done ?? 0);
  const cancelled = Math.max(0, progress?.cancelled ?? 0);
  const denom = Math.max(0, total - cancelled);
  const ratio = denom === 0 ? 0 : Math.min(1, Math.max(0, done / denom));
  return {
    total,
    done,
    cancelled,
    denom,
    ratio,
    hasNeedsYou: (progress?.needs_you ?? 0) > 0,
  };
}

/**
 * 多选 Bot 联合命中过滤（§2.3）：
 * 当 `selectedBotIds` 非空时，凡「根项 owner 命中」或「任一委派子项 owner/origin 命中」的父子树均完整保留，
 * 并返回应自动展开的父项 ID 集合。
 */
export function filterWorkItemTreeByBots(
  rootItems: readonly WorkItemView[],
  childrenByParent: Readonly<Record<string, WorkItemView[]>>,
  selectedBotIds: ReadonlySet<string>,
): {
  matchedRoots: WorkItemView[];
  autoExpandParentIds: Set<string>;
} {
  if (selectedBotIds.size === 0) {
    return {
      matchedRoots: [...rootItems],
      autoExpandParentIds: new Set(),
    };
  }

  const matchedRoots: WorkItemView[] = [];
  const autoExpandParentIds = new Set<string>();

  for (const item of rootItems) {
    const selfMatched =
      selectedBotIds.has(item.owner_bot_id) ||
      Boolean(item.origin_bot_id && selectedBotIds.has(item.origin_bot_id));
    const children = childrenByParent[item.id] ?? [];
    const childMatched = children.some(
      (child) =>
        selectedBotIds.has(child.owner_bot_id) ||
        Boolean(child.origin_bot_id && selectedBotIds.has(child.origin_bot_id)),
    );

    if (selfMatched || childMatched) {
      matchedRoots.push(item);
      if (children.length > 0 && childMatched) {
        autoExpandParentIds.add(item.id);
      }
    }
  }

  return { matchedRoots, autoExpandParentIds };
}

/** 将长 ID 截短为紧凑标识（例如 `witem_parent_mc` -> `parent_mc`）。 */
export function formatShortItemId(itemId: string): string {
  const stripped = itemId.startsWith('witem_') ? itemId.slice(6) : itemId;
  if (stripped.length <= 10) return stripped;
  return stripped.slice(-6);
}

export interface BuildBucketsInput {
  rootItems: WorkItemView[];
  /** 已展开父项 ID 集合。 */
  expandedParentIds: ReadonlySet<string>;
  /** 父项 ID -> 直接子项列表（不受 Active/All 隐藏已完成子项）。 */
  childrenByParent: Readonly<Record<string, WorkItemView[]>>;
  /** `Done` 分组是否展开。 */
  doneExpanded: boolean;
  /** 懒加载的终态根项（`done` / `cancelled`）。 */
  doneRootItems: WorkItemView[];
  scope: MissionControlScope;
  /** 是否处于关键词搜索态（搜索结果可能包含孤儿子项）。 */
  isSearchMode: boolean;
  /** 额外查询到的 `depth 2` 待审批/需确认子项（确保父项未展开时也能零漏报置顶投影）。 */
  needsYouChildren?: WorkItemView[];
  /** 已知父项标题索引（用于孤儿项与置顶投影面包屑）。 */
  parentTitleById?: Readonly<Record<string, string>>;
}

/**
 * 构建分组列表结构与扁平可见行序列（供键盘 Triage `j`/`k` 使用）。
 * 分组顺序严格遵循：`Needs you` → `In progress` → `Waiting` → `Planned` → `Done`。
 */
export function buildMissionControlSections(input: BuildBucketsInput): {
  sections: MissionControlGroupSection[];
  visibleRows: MissionControlRowEntry[];
  activeRootCount: number;
} {
  const {
    rootItems,
    expandedParentIds,
    childrenByParent,
    doneExpanded,
    doneRootItems,
    scope,
    isSearchMode,
    needsYouChildren = [],
    parentTitleById = {},
  } = input;

  const rootById = new Map<string, WorkItemView>();
  for (const item of rootItems) {
    if (!item.parent_item_id) {
      rootById.set(item.id, item);
    }
  }
  for (const item of doneRootItems) {
    if (!item.parent_item_id && !rootById.has(item.id)) {
      rootById.set(item.id, item);
    }
  }

  const titleLookup = (parentId: string | null | undefined): string => {
    if (!parentId) return '';
    return (
      rootById.get(parentId)?.title ??
      parentTitleById[parentId] ??
      `#${formatShortItemId(parentId)}`
    );
  };

  const buckets: Record<MissionControlBucket, MissionControlRowEntry[]> = {
    needs_you: [],
    in_progress: [],
    waiting: [],
    planned: [],
    done: [],
  };

  // 1. 收集 depth 2 待审批/需确认子项（父项在 in_progress / waiting / planned），置顶投影到 Needs you
  const projectedChildIds = new Set<string>();
  const candidateChildren: WorkItemView[] = [...needsYouChildren];
  for (const children of Object.values(childrenByParent)) {
    for (const child of children) {
      candidateChildren.push(child);
    }
  }

  for (const child of candidateChildren) {
    if (child.depth !== 2 || !child.parent_item_id) continue;
    if (isTerminalWorkItemStatus(child.status)) continue;
    const childNeedsAttention =
      child.status === 'needs_you' || child.pending_inbox_count > 0;
    if (!childNeedsAttention) continue;
    if (projectedChildIds.has(child.id)) continue;

    const parent = rootById.get(child.parent_item_id);
    const parentBucket = parent ? getWorkItemBucket(parent) : null;
    if (
      parentBucket === 'in_progress' ||
      parentBucket === 'waiting' ||
      parentBucket === 'planned'
    ) {
      projectedChildIds.add(child.id);
      buckets.needs_you.push({
        rowKey: `projected:${child.id}`,
        item: child,
        bucket: 'needs_you',
        variant: 'projected',
        isLastChild: false,
        parentTitle: titleLookup(child.parent_item_id),
      });
    }
  }

  // 2. 分桶主列表根项（以及搜索态的孤儿子项）
  const seenRootIds = new Set<string>();
  let activeRootCount = 0;

  const appendParentAndChildren = (
    item: WorkItemView,
    bucket: MissionControlBucket,
  ) => {
    buckets[bucket].push({
      rowKey: `item:${item.id}`,
      item,
      bucket,
      variant: 'parent',
      isLastChild: false,
    });
    if (expandedParentIds.has(item.id)) {
      const children = childrenByParent[item.id] ?? [];
      children.forEach((child, idx) => {
        buckets[bucket].push({
          rowKey: `child:${item.id}:${child.id}`,
          item: child,
          bucket,
          variant: 'child',
          isLastChild: idx === children.length - 1,
          parentTitle: item.title,
        });
      });
    }
  };

  for (const item of rootItems) {
    const bucket = getWorkItemBucket(item);
    if (bucket === 'done' && scope === 'active' && !isSearchMode) {
      continue;
    }
    if (bucket !== 'done' && !item.parent_item_id) {
      activeRootCount += 1;
    }

    if (item.parent_item_id) {
      if (!rootById.has(item.parent_item_id)) {
        buckets[bucket].push({
          rowKey: `orphan:${item.id}`,
          item,
          bucket,
          variant: 'orphan',
          isLastChild: false,
          parentTitle: titleLookup(item.parent_item_id),
        });
      }
      continue;
    }

    if (seenRootIds.has(item.id)) continue;
    seenRootIds.add(item.id);
    appendParentAndChildren(item, bucket);
  }

  // 3. Done 分组：在 All 模式下合并懒加载的 done/cancelled 根项
  if (scope === 'all') {
    for (const item of doneRootItems) {
      if (item.parent_item_id) continue;
      if (seenRootIds.has(item.id)) continue;
      seenRootIds.add(item.id);
      appendParentAndChildren(item, 'done');
    }
  }

  const order: MissionControlBucket[] =
    scope === 'all'
      ? ['needs_you', 'in_progress', 'waiting', 'planned', 'done']
      : ['needs_you', 'in_progress', 'waiting', 'planned'];

  const sections: MissionControlGroupSection[] = order.map((bucket) => {
    const rows = buckets[bucket];
    const count = rows.filter((r) => r.variant !== 'child').length;
    return { bucket, rows, count };
  });

  const visibleRows: MissionControlRowEntry[] = [];
  for (const section of sections) {
    if (section.bucket === 'done' && !doneExpanded) {
      continue;
    }
    visibleRows.push(...section.rows);
  }

  return { sections, visibleRows, activeRootCount };
}

export interface KeyboardGuardContext {
  paneActive: boolean;
  detailContainer: HTMLElement | null;
  detailOpen: boolean;
}

export type KeyboardGuardResult =
  | { allowed: false }
  | { allowed: true; scope: 'list' }
  | { allowed: true; scope: 'detail_escape'; blurTarget: HTMLElement | null };

const OPEN_MODAL_OR_MENU_SELECTOR =
  '[role="dialog"], [role="alertdialog"], [role="listbox"]:not([data-mc-list]), [role="menu"]';

function hasOpenOverlay(): boolean {
  if (document.querySelector(OPEN_MODAL_OR_MENU_SELECTOR)) {
    return true;
  }
  const poppers = document.querySelectorAll(
    '[data-radix-popper-content-wrapper]',
  );
  for (const popper of poppers) {
    if (!popper.querySelector('[data-slot="tooltip-content"]')) {
      return true;
    }
  }
  return false;
}

function isEditableElement(el: Element | null): el is HTMLElement {
  if (!(el instanceof HTMLElement)) return false;
  if (el.isContentEditable) return true;
  return Boolean(
    el.closest('input, textarea, select, [contenteditable="true"]'),
  );
}

/**
 * 五重纯键盘 Triage 硬守卫：
 * 1. `usePaneActive() === true`
 * 2. 跳过 IME 与组合键（允许无 Ctrl/Meta/Alt 修饰的 `B` 键）
 * 3. 拦截可编辑节点（除非焦点在 `ItemDetail` 内按 `Escape`）
 * 4. 拦截任意打开态浮层/弹窗/下拉（`dialog`/`alertdialog`/`listbox`/`menu`/`radix-popper`）
 * 5. 焦点在 `ItemDetail` 内时屏蔽列表导航，仅放行两步 `Escape`
 */
export function evaluateKeyboardGuard(
  event: KeyboardEvent,
  ctx: KeyboardGuardContext,
): KeyboardGuardResult {
  if (!ctx.paneActive) return { allowed: false };

  const isBareBKey =
    (event.key === 'b' || event.key === 'B') &&
    !event.metaKey &&
    !event.ctrlKey &&
    !event.altKey;

  if (
    event.isComposing ||
    event.metaKey ||
    event.ctrlKey ||
    event.altKey ||
    (event.shiftKey && !isBareBKey)
  ) {
    return { allowed: false };
  }

  const activeEl =
    event.target instanceof Element ? event.target : document.activeElement;

  const focusInDetail =
    ctx.detailOpen &&
    ctx.detailContainer !== null &&
    activeEl !== null &&
    ctx.detailContainer.contains(activeEl);

  if (focusInDetail) {
    if (event.key !== 'Escape') {
      return { allowed: false };
    }
    if (
      document.querySelector(
        '[role="listbox"], [role="menu"], [data-radix-popper-content-wrapper]',
      )
    ) {
      return { allowed: false };
    }
    return {
      allowed: true,
      scope: 'detail_escape',
      blurTarget: isEditableElement(activeEl) ? activeEl : null,
    };
  }

  if (isEditableElement(activeEl)) {
    return { allowed: false };
  }

  if (hasOpenOverlay()) {
    return { allowed: false };
  }

  return { allowed: true, scope: 'list' };
}
