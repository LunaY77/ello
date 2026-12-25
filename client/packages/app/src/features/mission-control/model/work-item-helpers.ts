import type {
  WorkItemProgressSummary,
  WorkItemStatus,
  WorkItemView,
} from '@/lib/api';
import { formatShortItemId } from '@/utils/format';

export { formatShortItemId };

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
 * 多选 Bot 联合命中过滤（单层扁平模型）：
 * 当 `selectedBotIds` 非空时，保留归属或来源命中选中 Bot 的工作项。
 */
export function filterWorkItemTreeByBots(
  rootItems: readonly WorkItemView[],
  _childrenByParent: Readonly<Record<string, WorkItemView[]>>,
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

  const matchedRoots = rootItems.filter(
    (item) =>
      selectedBotIds.has(item.owner_bot_id) ||
      Boolean(item.origin_bot_id && selectedBotIds.has(item.origin_bot_id)),
  );

  return { matchedRoots, autoExpandParentIds: new Set() };
}

export interface BuildBucketsInput {
  rootItems: WorkItemView[];
  /** 保留兼容签名；扁平模型不展开父子树。 */
  expandedParentIds?: ReadonlySet<string>;
  /** 保留兼容签名；扁平模型不展开父子树。 */
  childrenByParent?: Readonly<Record<string, WorkItemView[]>>;
  /** `Done` 分组是否展开。 */
  doneExpanded: boolean;
  /** 懒加载的终态任务（`done` / `cancelled`）。 */
  doneRootItems: WorkItemView[];
  scope: MissionControlScope;
  /** 是否处于关键词搜索态。 */
  isSearchMode: boolean;
  /** 保留兼容签名；扁平模型不做跨层双重投影。 */
  needsYouChildren?: WorkItemView[];
  /** 保留兼容签名。 */
  parentTitleById?: Readonly<Record<string, string>>;
}

/**
 * 构建单层扁平分组列表结构与可见行序列（供键盘 Triage `j`/`k` 使用）：
 * - 分组顺序严格遵循：`Needs you` → `In progress` → `Waiting` → `Planned` → `Done`；
 * - 每条工作项严格唯一归属其自身状态分桶（零跨层双重投影、零父子树展开），
 *   确保页头 `activeRootCount` 与可见活跃行数 1:1 严格一致。
 */
export function buildMissionControlSections(input: BuildBucketsInput): {
  sections: MissionControlGroupSection[];
  visibleRows: MissionControlRowEntry[];
  activeRootCount: number;
} {
  const { rootItems, doneExpanded, doneRootItems, scope, isSearchMode } = input;

  const buckets: Record<MissionControlBucket, MissionControlRowEntry[]> = {
    needs_you: [],
    in_progress: [],
    waiting: [],
    planned: [],
    done: [],
  };

  const seenIds = new Set<string>();
  let activeRootCount = 0;

  for (const item of rootItems) {
    if (seenIds.has(item.id)) continue;
    const bucket = getWorkItemBucket(item);
    if (bucket === 'done' && scope === 'active' && !isSearchMode) {
      continue;
    }
    seenIds.add(item.id);
    if (bucket !== 'done') {
      activeRootCount += 1;
    }
    buckets[bucket].push({
      rowKey: `item:${item.id}`,
      item,
      bucket,
      variant: 'parent',
      isLastChild: false,
    });
  }

  // Done 分组：在 All 模式下合并懒加载的 done/cancelled 任务
  if (scope === 'all') {
    for (const item of doneRootItems) {
      if (seenIds.has(item.id)) continue;
      seenIds.add(item.id);
      buckets.done.push({
        rowKey: `item:${item.id}`,
        item,
        bucket: 'done',
        variant: 'parent',
        isLastChild: false,
      });
    }
  }

  const order: MissionControlBucket[] =
    scope === 'all'
      ? ['needs_you', 'in_progress', 'waiting', 'planned', 'done']
      : ['needs_you', 'in_progress', 'waiting', 'planned'];

  const sections: MissionControlGroupSection[] = order.map((bucket) => {
    const rows = buckets[bucket];
    return { bucket, rows, count: rows.length };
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
  if (!ctx.paneActive || event.defaultPrevented) return { allowed: false };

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
