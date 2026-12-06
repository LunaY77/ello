import type {
  WorkItemProgressSummary,
  WorkItemStatus,
  WorkItemView,
} from '@/lib/api';

export type MissionControlBucket =
  'needs_you' | 'in_progress' | 'waiting' | 'done';

export type MissionControlScope = 'active' | 'all';

export interface ProgressMetrics {
  total: number;
  done: number;
  cancelled: number;
  denom: number;
  ratio: number;
  hasNeedsYou: boolean;
}

export type QuickCompleteCheck =
  | { kind: 'ok' }
  | { kind: 'noop' }
  | {
      kind: 'blocked';
      reason: 'pending_inbox' | 'child_needs_you' | 'blocked_by';
    };

export interface MissionControlRowEntry {
  /** 列表唯一渲染键（跨组置顶投影与原始子项可并存，不冲突）。 */
  rowKey: string;
  item: WorkItemView;
  bucket: MissionControlBucket;
  /** `parent` 根项、`child` 缩进 1px L 形子项、`projected` 跨组置顶审批投影、`orphan` 筛选结果孤儿项。 */
  variant: 'parent' | 'child' | 'projected' | 'orphan';
  /** `variant === 'child'` 时标识是否为该父节点下最后一个可见子项（末项竖干截断至 17px）。 */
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

/** 终态判定（`done` / `cancelled`）。 */
export function isTerminalWorkItemStatus(status: WorkItemStatus): boolean {
  return status === 'done' || status === 'cancelled';
}

/**
 * 6 态后端枚举 + `pending_inbox_count > 0` 自动冒泡 → 4 分组映射。
 * 非终态且含待审批投影的工作项自动冒泡至 `needs_you`。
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
 * `e` 快捷键一键完成前置安全校验：
 * - 终态（`done`/`cancelled`）：no-op；
 * - 含 `pending_inbox_count > 0`、`progress.needs_you > 0` 或 `blocked_by_item_ids.length > 0`：阻断误结；
 * - 其余正常放行。
 */
export function canQuickComplete(item: WorkItemView): QuickCompleteCheck {
  if (isTerminalWorkItemStatus(item.status)) {
    return { kind: 'noop' };
  }
  if (item.pending_inbox_count > 0) {
    return { kind: 'blocked', reason: 'pending_inbox' };
  }
  if ((item.progress?.needs_you ?? 0) > 0) {
    return { kind: 'blocked', reason: 'child_needs_you' };
  }
  if (item.blocked_by_item_ids.length > 0) {
    return { kind: 'blocked', reason: 'blocked_by' };
  }
  return { kind: 'ok' };
}

/** 将长 ID 截短为紧凑阻塞签可读标识（例如 `witem_parent_mc` -> `parent_mc` 或末 6 位）。 */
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
 * 构建 4 分组列表结构与扁平可见行序列（供键盘 Triage `j`/`k` 使用）。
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
    done: [],
  };

  // 1. 收集 depth 2 待审批/需确认子项（父项在 in_progress 或 waiting），置顶投影到 Needs you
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
    // 父项位于 In progress / Waiting（或未在当前页但非 needs_you）时，在 Needs you 顶部投影直达行
    const parentBucket = parent ? getWorkItemBucket(parent) : null;
    if (
      parentBucket === 'in_progress' ||
      parentBucket === 'waiting' ||
      (!parent && !isSearchMode)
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
      // 筛选结果中的孤儿子项：父项不在当前根列表中 -> 平铺于所属分组并附 `↳ Parent`，不画悬空 L 线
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

  // 3. Done 分组：在 Active 模式下展开时合并懒加载的 done/cancelled 根项
  for (const item of doneRootItems) {
    if (item.parent_item_id) continue;
    if (seenRootIds.has(item.id)) continue;
    seenRootIds.add(item.id);
    appendParentAndChildren(item, 'done');
  }

  const order: MissionControlBucket[] = [
    'needs_you',
    'in_progress',
    'waiting',
    'done',
  ];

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
  '[role="dialog"], [role="alertdialog"], [role="listbox"], [role="menu"]';

function hasOpenOverlay(): boolean {
  if (document.querySelector(OPEN_MODAL_OR_MENU_SELECTOR)) {
    return true;
  }
  const poppers = document.querySelectorAll(
    '[data-radix-popper-content-wrapper]',
  );
  for (const popper of poppers) {
    // 放行纯悬停 Tooltip，拦截 Popover / Select / Menu 等交互浮层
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
 * 2. 跳过 IME 与组合键（`isComposing` / `metaKey` / `ctrlKey` / `altKey` / `shiftKey`）
 * 3. 拦截可编辑节点（除非焦点在 `ItemDetail` 内按 `Escape`）
 * 4. 拦截任意打开态浮层/弹窗/下拉（`dialog`/`alertdialog`/`listbox`/`menu`/`radix-popper`）
 * 5. 焦点在 `ItemDetail` 内时屏蔽 `j`/`k`/`ArrowUp`/`ArrowDown`/`Enter`/`e`，仅放行两步 `Escape`
 */
export function evaluateKeyboardGuard(
  event: KeyboardEvent,
  ctx: KeyboardGuardContext,
): KeyboardGuardResult {
  // 守卫 1：非激活工作区直接早退
  if (!ctx.paneActive) return { allowed: false };

  // 守卫 2：跳过 IME 组字与修饰键
  if (
    event.isComposing ||
    event.metaKey ||
    event.ctrlKey ||
    event.altKey ||
    event.shiftKey
  ) {
    return { allowed: false };
  }

  const activeEl =
    event.target instanceof Element ? event.target : document.activeElement;

  // 守卫 5：焦点位于 ItemDetail 内部时，屏蔽列表快捷键，仅放行两步 Escape
  const focusInDetail =
    ctx.detailOpen &&
    ctx.detailContainer !== null &&
    activeEl !== null &&
    ctx.detailContainer.contains(activeEl);

  if (focusInDetail) {
    if (event.key !== 'Escape') {
      return { allowed: false };
    }
    // 若 ItemDetail 内部打开了下拉/弹窗（如状态 ui/select listbox），交给 Radix 处理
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

  // 守卫 3：拦截可编辑节点（除非焦点在 detail 内由上方处理）
  if (isEditableElement(activeEl)) {
    return { allowed: false };
  }

  // 守卫 4：拦截任意打开态浮层/弹窗/Select/Popover
  if (hasOpenOverlay()) {
    return { allowed: false };
  }

  return { allowed: true, scope: 'list' };
}
