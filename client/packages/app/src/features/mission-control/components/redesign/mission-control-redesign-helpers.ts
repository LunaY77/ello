import {
  formatShortItemId,
  isTerminalWorkItemStatus,
  type MissionControlRowEntry,
} from '../../model/work-item-helpers';

import type {
  MissionControlBotLiveStat,
  MissionControlRedesignBot,
  MissionControlRedesignItem,
} from './mission-control-redesign-types';

import {
  getDeckQueueProgress,
  getNextDeckItemId,
  isDeckOpenable,
  isDeckQueueActionable,
  isEditableKeyboardTarget,
  isImeComposingEvent,
  reconcileDeckQueue,
  stripLeadingAtPrefix,
  type DeckBotRef,
  type DeckItem,
  type DeckItemStatus,
  type DeckQueueState,
} from '@/features/approvals';
import { formatCompactAge, pureBotName } from '@/features/workspace-panel';
import type { Locale } from '@/lib/i18n';

const FOREGROUND_OVERLAY_SELECTOR =
  '[role="dialog"], [aria-modal="true"], [role="alertdialog"], [role="menu"], [role="listbox"]:not([data-mc-list])';

const INTERACTIVE_CONTROL_SELECTOR =
  'button, a[href], summary, [role="button"], [role="link"], [role="menuitem"], [role="menuitemcheckbox"], [role="menuitemradio"], [role="checkbox"], [role="radio"], [role="switch"], [role="tab"], [role="option"], [role="combobox"]';

/** 安全读取以 ID 为键的普通对象属性（免疫 `constructor` / `hasOwnProperty` / `__proto__` 原型链键碰撞）。 */
export function getOwnChildren(
  childrenByParent: Readonly<
    Record<string, readonly MissionControlRedesignItem[]>
  >,
  parentId: string,
): readonly MissionControlRedesignItem[] {
  if (!Object.hasOwn(childrenByParent, parentId)) {
    return [];
  }
  return childrenByParent[parentId] ?? [];
}

/**
 * 判断键盘事件目标是否处于原生或 ARIA 可交互控件（按钮、链接、折叠钮、菜单项、页签等）内部，
 * 防止全局 `Enter` 快捷键劫持用户对已聚焦按钮/链接的原生回车激活。
 */
export function isInteractiveControlTarget(
  target: EventTarget | null,
): boolean {
  const element =
    target instanceof Element
      ? target
      : target instanceof Node
        ? target.parentElement
        : null;
  if (!element) return false;
  return element.closest(INTERACTIVE_CONTROL_SELECTOR) !== null;
}

/**
 * 过滤可在任务页多选器中展示的 Bot：
 * - 保留全部未暂停常驻 Bot；
 * - 对已暂停 / 已禁用的 Bot，只要名下仍归属或发起了非终态工作项，或当前已被选中，仍须保留展示并标注 `(已暂停)`，
 *   避免已暂停 Bot 名下的待拍板项无法按 Bot 筛选。
 */
export function filterBotsForMissionControl(
  allBots: readonly MissionControlRedesignBot[],
  allItems: readonly MissionControlRedesignItem[],
  selectedBotIds: ReadonlySet<string>,
): MissionControlRedesignBot[] {
  const botsWithActiveItems = new Set<string>();
  for (const item of allItems) {
    if (isTerminalWorkItemStatus(item.status)) continue;
    botsWithActiveItems.add(item.owner_bot_id);
    if (item.origin_bot_id) {
      botsWithActiveItems.add(item.origin_bot_id);
    }
  }

  return allBots.filter((bot) => {
    const isPaused = Boolean(bot.paused) || bot.enabled === false;
    if (!isPaused) return true;
    return botsWithActiveItems.has(bot.id) || selectedBotIds.has(bot.id);
  });
}

/**
 * 计算每个 Bot 的活态统计（待拍板数、运行中数、等待中数），并划分为：
 * - `activeBots`：仅含存在 `needs_you` 或 `in_progress` 任务的 Bot（驱动活态信号条，绝不渲染 idle Bot）；
 * - `otherBots`：其余常驻 Bot（用于 Popover 第二分节，按 `waitingCount` 降序再按纯名排序）。
 */
export function computeBotLiveStats(
  bots: readonly MissionControlRedesignBot[],
  allItems: readonly MissionControlRedesignItem[],
): {
  allStats: MissionControlBotLiveStat[];
  activeBots: MissionControlBotLiveStat[];
  otherBots: MissionControlBotLiveStat[];
} {
  const counts = new Map<
    string,
    { needsYou: number; running: number; waiting: number }
  >();

  for (const item of allItems) {
    if (isTerminalWorkItemStatus(item.status)) continue;
    const entry = counts.get(item.owner_bot_id) ?? {
      needsYou: 0,
      running: 0,
      waiting: 0,
    };
    if (item.status === 'needs_you' || item.pending_inbox_count > 0) {
      entry.needsYou += 1;
    } else if (item.status === 'in_progress') {
      entry.running += 1;
    } else if (item.status === 'waiting') {
      entry.waiting += 1;
    }
    counts.set(item.owner_bot_id, entry);
  }

  const allStats: MissionControlBotLiveStat[] = bots.map((bot) => {
    const name = pureBotName(bot.name || bot.id);
    const stat = counts.get(bot.id) ?? {
      needsYou: 0,
      running: 0,
      waiting: 0,
    };
    return {
      bot,
      pureName: name,
      needsYouCount: stat.needsYou,
      runningCount: stat.running,
      waitingCount: stat.waiting,
      isActive: stat.needsYou > 0 || stat.running > 0,
    };
  });

  const activeBots = allStats
    .filter((s) => s.isActive)
    .sort(
      (a, b) =>
        b.needsYouCount - a.needsYouCount ||
        b.runningCount - a.runningCount ||
        a.pureName.localeCompare(b.pureName),
    );

  const otherBots = allStats
    .filter((s) => !s.isActive)
    .sort(
      (a, b) =>
        b.waitingCount - a.waitingCount || a.pureName.localeCompare(b.pureName),
    );

  return { allStats, activeBots, otherBots };
}

/**
 * 判断单条工作项是否命中关键词搜索（支持标题、短编号、归属/来源 Bot 纯名、等待备注、PR 编号与完成标准）。
 */
export function matchesWorkItemSearchQuery(
  item: MissionControlRedesignItem,
  rawQuery: string,
): boolean {
  const normalized = rawQuery.trim().toLowerCase();
  if (!normalized) return true;

  const tokens = normalized.split(/\s+/).filter((token) => token.length > 0);
  if (tokens.length === 0) return true;

  const shortId = formatShortItemId(item.id).toLowerCase();
  const prNumber = item.github_pr_snapshot
    ? `#${item.github_pr_snapshot.number} ${item.github_pr_snapshot.title}`
    : '';

  const haystack = [
    item.title,
    item.id,
    `#${shortId}`,
    shortId,
    pureBotName(item.owner_bot_name || item.owner_bot_id),
    pureBotName(item.origin_bot_name),
    item.waiting_note ?? '',
    item.done_means,
    item.parent_title ?? '',
    prNumber,
  ]
    .join(' ')
    .toLowerCase();

  return tokens.every((token) => haystack.includes(token));
}

/**
 * 在关键词搜索态下过滤父子工作项集合：
 * - 命中根项或子项均返回（子项作为孤儿/搜索结果保留 `parent_title` 供 `↳` 面包屑显示）；
 * - 按 `item.id` 去重，确保同一子项不因既在 `childrenByParent` 又在 `needsYouChildren` 中而重复渲染。
 */
export function collectSearchMatchedItems(
  rootItems: readonly MissionControlRedesignItem[],
  childrenByParent: Readonly<
    Record<string, readonly MissionControlRedesignItem[]>
  >,
  doneRootItems: readonly MissionControlRedesignItem[],
  needsYouChildren: readonly MissionControlRedesignItem[],
  query: string,
): MissionControlRedesignItem[] {
  const seen = new Set<string>();
  const matched: MissionControlRedesignItem[] = [];

  const visit = (item: MissionControlRedesignItem) => {
    if (seen.has(item.id)) return;
    if (!matchesWorkItemSearchQuery(item, query)) return;
    seen.add(item.id);
    matched.push(item);
  };

  for (const item of rootItems) visit(item);
  for (const children of Object.values(childrenByParent)) {
    for (const child of children) visit(child);
  }
  for (const child of needsYouChildren) visit(child);
  for (const item of doneRootItems) visit(item);

  return matched;
}

/**
 * 将后端 6 态 `WorkItemView['status']` 映射为一叠 5 态 `DeckItemStatus`：
 * - 非终态且 `pending_inbox_count > 0` 统一视作 `needs_you`；
 * - `planned` 在一叠审阅视图中归为非阻塞等待态 `'waiting'`。
 */
export function toDeckItemStatus(
  item: Pick<MissionControlRedesignItem, 'status' | 'pending_inbox_count'>,
): DeckItemStatus {
  if (item.status === 'done') return 'done';
  if (item.status === 'cancelled') return 'cancelled';
  if (item.status === 'needs_you' || item.pending_inbox_count > 0) {
    return 'needs_you';
  }
  if (item.status === 'in_progress') return 'in_progress';
  return 'waiting';
}

/**
 * 将 `MissionControlRedesignItem` 无损转换为真实 `DeckDialog` 所需的 `DeckItem`：
 * 若外部已提供富 `DeckItem`（含完整只读原话、时间线、提问选项等），优先合并实时状态/标题，否则生成完备默认卡。
 */
export function resolveDeckItemForWorkItem(
  item: MissionControlRedesignItem,
  options: {
    deckItemsById?: Readonly<Record<string, DeckItem>>;
    botsById: ReadonlyMap<string, MissionControlRedesignBot>;
    childrenByParent: Readonly<
      Record<string, readonly MissionControlRedesignItem[]>
    >;
    locale: Locale;
  },
): DeckItem {
  const { deckItemsById, botsById, childrenByParent, locale } = options;
  const provided =
    deckItemsById && Object.hasOwn(deckItemsById, item.id)
      ? deckItemsById[item.id]
      : undefined;

  if (provided) {
    return {
      ...provided,
      kind: item.kind ?? provided.kind ?? 'work_item',
      status: toDeckItemStatus(item),
    };
  }

  const ownerBot = botsById.get(item.owner_bot_id);
  const botRef: DeckBotRef = {
    id: ownerBot?.id ?? item.owner_bot_id,
    name: stripLeadingAtPrefix(
      ownerBot?.name || item.owner_bot_name || item.owner_bot_id,
    ),
    avatar: ownerBot?.avatar_ref ?? null,
  };

  const waitStartedMs = item.waiting_since
    ? Date.parse(item.waiting_since)
    : Date.parse(item.updated_at);
  const status = toDeckItemStatus(item);
  const children = getOwnChildren(childrenByParent, item.id);
  const prSnapshot = item.github_pr_snapshot;

  const attachments = prSnapshot
    ? [
        {
          id: `pr-${prSnapshot.number}`,
          name: `PR #${prSnapshot.number}`,
          kind: 'pr' as const,
          statusLabel:
            prSnapshot.state === 'merged'
              ? locale === 'en'
                ? 'Merged'
                : '已合入'
              : prSnapshot.ci_status === 'passed'
                ? 'CI ✓'
                : prSnapshot.state.toUpperCase(),
        },
      ]
    : undefined;

  const askPrompt = item.active_ask?.question.trim();
  const question =
    status === 'needs_you'
      ? {
          askId: item.active_ask?.inbox_item_id ?? `ask-${item.id}`,
          prompt:
            askPrompt ||
            (locale === 'en'
              ? `Confirm next step for ${item.title}`
              : `请确认「${item.title}」的下一步处理方式`),
          options:
            item.active_ask?.options && item.active_ask.options.length > 0
              ? item.active_ask.options.map((opt) => ({
                  id: opt.id,
                  label: opt.label,
                  recommended: opt.recommended,
                }))
              : undefined,
          multiSelect: item.active_ask?.multi_select ?? false,
          shortcutsEnabled: true,
        }
      : null;

  return {
    id: item.id,
    kind: item.kind ?? 'work_item',
    title: item.title,
    doneMeans: item.done_means || null,
    status,
    waitStartedAt: Number.isFinite(waitStartedMs) ? waitStartedMs : null,
    waitLabel: formatCompactAge(item.waiting_since || item.updated_at),
    bot: botRef,
    sessionId: item.session_id ?? null,
    sessionTitle: locale === 'en' ? 'Main chat' : '主对话',
    subtasks:
      children.length > 0
        ? children.map((child) => ({
            id: child.id,
            title: child.title,
            status: toDeckItemStatus(child),
            ownerBotName: stripLeadingAtPrefix(
              child.owner_bot_name || child.owner_bot_id,
            ),
            targetItemId: child.id,
          }))
        : undefined,
    attachments,
    activities: [
      {
        id: `act-init-${item.id}`,
        kind: status === 'needs_you' ? 'question' : 'status',
        authorKind: 'bot',
        authorBotId: botRef.id,
        authorAvatar: botRef.avatar,
        authorName: botRef.name,
        text:
          item.waiting_note ||
          item.done_means ||
          (locale === 'en' ? 'Active work item' : '当前活跃工作项'),
        timestampLabel: formatCompactAge(item.updated_at),
        source: null,
      },
    ],
    question,
    sourceExcerpt: item.session_id
      ? {
          sessionId: item.session_id,
          sessionTitle: locale === 'en' ? 'Main chat' : '主对话',
          state: 'unanchored',
          messages: [],
        }
      : {
          state: 'no_session',
          messages: [],
        },
  };
}

/**
 * 按 Mission Control 当前筛选可见列表构造一叠锁定队列（§2.3）：
 * 1. 按当前可见行顺序收集并按 `item.id` 去重（防止置顶投影行与展开子行重复入队）；
 * 2. 严格过滤 `command_approval`（命令授权审批永不进一叠）；
 * 3. 若被点击项本身为 `needs_you`，将当前可见列表中的全部 `needs_you` 项按列表现序锁入 `lockedOrder`，
 *    `currentItemId` 指向被点击项；
 * 4. 若被点击项为非 `needs_you`（如 `in_progress` / `waiting` / `done`），将该项置于 `lockedOrder[0]`，
 *    其后衔接当前可见列表中的 `needs_you` 项（支持审阅后顺手切「先看下一件」）。
 */
export function buildMissionControlDeckQueue(
  visibleRows: readonly MissionControlRowEntry[],
  deckItemsById: ReadonlyMap<string, DeckItem>,
  clickedItemId: string,
): DeckQueueState {
  const clicked = deckItemsById.get(clickedItemId);
  if (!clicked || !isDeckOpenable(clicked)) {
    return {
      lockedOrder: [],
      currentItemId: null,
      answeredIds: [],
      skippedIds: [],
    };
  }

  const seenIds = new Set<string>();
  const visibleActionableIds: string[] = [];

  for (const row of visibleRows) {
    const id = row.item.id;
    if (seenIds.has(id)) continue;
    seenIds.add(id);

    const deckItem = deckItemsById.get(id);
    if (!deckItem || !isDeckQueueActionable(deckItem)) continue;
    visibleActionableIds.push(id);
  }

  if (isDeckQueueActionable(clicked)) {
    const lockedOrder = visibleActionableIds.includes(clicked.id)
      ? visibleActionableIds
      : [clicked.id, ...visibleActionableIds];
    return {
      lockedOrder,
      currentItemId: clicked.id,
      answeredIds: [],
      skippedIds: [],
    };
  }

  return {
    lockedOrder: [clicked.id, ...visibleActionableIds],
    currentItemId: clicked.id,
    answeredIds: [],
    skippedIds: [],
  };
}

/**
 * 构造限定于当前 Mission Control 筛选范围的 `DeckItem` 集合，供 `reconcileDeckQueue` 与 `getNextDeckItemId` 使用：
 * - 严格只包含当前筛选可见行（`visibleRows`）对应的工作项，以及已锁入 `deckQueue.lockedOrder` / `deckQueue.currentItemId`
 *   的当前审阅项（保证作答迁态、子任务切卡或标记终态时当前卡不突然丢失）；
 * - 彻底阻断未命中当前 Bot/搜索筛选的其他 Bot `needs_you` 工作项被 `reconcileDeckQueue` 泄漏补回队尾。
 */
export function collectScopedDeckItems(
  visibleRows: readonly MissionControlRowEntry[],
  deckItemsMap: ReadonlyMap<string, DeckItem>,
  deckQueue: Pick<DeckQueueState, 'lockedOrder' | 'currentItemId'>,
): DeckItem[] {
  const seen = new Set<string>();
  const scoped: DeckItem[] = [];

  const appendById = (id: string | null | undefined) => {
    if (!id || seen.has(id)) return;
    const item = deckItemsMap.get(id);
    if (!item) return;
    seen.add(id);
    scoped.push(item);
  };

  for (const row of visibleRows) {
    appendById(row.item.id);
  }
  for (const lockedId of deckQueue.lockedOrder) {
    appendById(lockedId);
  }
  appendById(deckQueue.currentItemId);

  return scoped;
}

/**
 * 计算传递给真实 `DeckDialog` 的队列计数、剩余待处理件数与下一件预览：
 * - 若当前项为非 `needs_you` 且队列中已无其他待拍板项，隐藏顶栏队列计数（`queueIndex = undefined`）
 *   并将 `remainingNeedsYouCount` 置为 `0`，使纸片叠影层数严格为 `0`。
 */
export function getMissionControlDeckDisplayProgress(
  queue: DeckQueueState,
  latestDeckItems: readonly DeckItem[],
): {
  reconciled: DeckQueueState;
  currentItem: DeckItem | null;
  queueIndex: number | undefined;
  queueTotal: number | undefined;
  remainingNeedsYouCount: number;
  nextItemPreview: { id: string; title: string } | null;
  answered: boolean;
} {
  const reconciled = reconcileDeckQueue(queue, latestDeckItems);
  const itemById = new Map(latestDeckItems.map((item) => [item.id, item]));
  const currentItem = reconciled.currentItemId
    ? (itemById.get(reconciled.currentItemId) ?? null)
    : null;
  const answered = Boolean(
    reconciled.currentItemId &&
    reconciled.answeredIds.includes(reconciled.currentItemId),
  );

  const progress = getDeckQueueProgress(reconciled, latestDeckItems);
  const nextId = getNextDeckItemId(reconciled, latestDeckItems);
  const nextItem = nextId ? (itemById.get(nextId) ?? null) : null;

  const isReviewingNonNeedsYouAlone =
    currentItem !== null &&
    !isDeckQueueActionable(currentItem) &&
    progress.remainingOthersCount === 0;

  return {
    reconciled,
    currentItem,
    queueIndex: isReviewingNonNeedsYouAlone
      ? undefined
      : progress.currentPosition > 0
        ? progress.currentPosition
        : undefined,
    queueTotal: isReviewingNonNeedsYouAlone
      ? undefined
      : progress.totalInQueue > 0
        ? progress.totalInQueue
        : undefined,
    remainingNeedsYouCount: progress.remainingOthersCount,
    nextItemPreview: nextItem
      ? { id: nextItem.id, title: nextItem.title }
      : null,
    answered,
  };
}

/**
 * 全局 `⌘⇧U` 急跳目标解析：
 * 从全量已加载工作项中挑选等待最久的可入一叠 `needs_you` 工作项，
 * 并同时返回它在未筛选活跃列表中的规范 `rowKey` 与全量可入队待拍板项 ID 列表。
 */
export function findMostUrgentNeedsYouTarget(
  allItems: readonly MissionControlRedesignItem[],
  deckItemsById: ReadonlyMap<string, DeckItem>,
): {
  urgentItem: MissionControlRedesignItem;
  rowKey: string;
  orderedActionableIds: string[];
} | null {
  const seen = new Set<string>();
  const candidates: Array<{
    item: MissionControlRedesignItem;
    waitMs: number;
    index: number;
  }> = [];

  allItems.forEach((item, index) => {
    if (seen.has(item.id)) return;
    seen.add(item.id);

    const deckItem = deckItemsById.get(item.id);
    if (deckItem && !isDeckOpenable(deckItem)) return;
    if (item.kind === 'command_approval') return;
    if (isTerminalWorkItemStatus(item.status)) return;
    if (item.status !== 'needs_you' && item.pending_inbox_count <= 0) return;

    const rawWait =
      deckItem?.waitStartedAt ??
      (item.waiting_since ? Date.parse(item.waiting_since) : NaN);
    const fallbackMs = Date.parse(item.updated_at);
    const waitMs = Number.isFinite(rawWait)
      ? rawWait
      : Number.isFinite(fallbackMs)
        ? fallbackMs
        : Number.MAX_SAFE_INTEGER;

    candidates.push({ item, waitMs, index });
  });

  if (candidates.length === 0) return null;

  candidates.sort((a, b) => {
    if (a.waitMs !== b.waitMs) return a.waitMs - b.waitMs;
    return a.index - b.index;
  });

  const first = candidates[0];
  if (!first) return null;

  return {
    urgentItem: first.item,
    rowKey: first.item.parent_item_id
      ? `projected:${first.item.id}`
      : `item:${first.item.id}`,
    orderedActionableIds: candidates.map((c) => c.item.id),
  };
}

/**
 * 计算关闭一叠后应当精准恢复焦点与选中的 `rowKey`（§2.3）：
 * 1. 若原 `preferredRowKey` 仍在可见列表中且对应 `lastViewedItemId`，原样保留；
 * 2. 否则在最新 `visibleRows` 中查找 `item.id === lastViewedItemId`（例如刚作答从 `needs_you` 迁入 `in_progress`）；
 * 3. 若该工作项因当前筛选不再可见，则平滑回退至列表原下标邻近行。
 */
export function resolveRestoreRowKey(
  visibleRows: readonly MissionControlRowEntry[],
  lastViewedItemId: string | null,
  preferredRowKey: string | null,
  fallbackIndex: number,
): string | null {
  if (visibleRows.length === 0) return null;

  if (lastViewedItemId) {
    if (
      preferredRowKey &&
      visibleRows.some(
        (row) =>
          row.rowKey === preferredRowKey && row.item.id === lastViewedItemId,
      )
    ) {
      return preferredRowKey;
    }
    const matched = visibleRows.find((row) => row.item.id === lastViewedItemId);
    if (matched) {
      return matched.rowKey;
    }
  }

  const clampedIdx = Math.min(
    Math.max(0, fallbackIndex),
    visibleRows.length - 1,
  );
  return visibleRows[clampedIdx]?.rowKey ?? null;
}

/** 判断元素或其任一祖先是否处于 `[inert]` / `[hidden]` / `aria-hidden="true"` / 隐藏样式子树内。 */
export function isElementInertOrHidden(element: HTMLElement | null): boolean {
  if (!element || !element.isConnected) return true;
  if (element.closest('[inert], [hidden], [aria-hidden="true"]') !== null) {
    return true;
  }
  let current: HTMLElement | null = element;
  while (current) {
    if (current.inert) {
      return true;
    }
    if (typeof window !== 'undefined') {
      const style = window.getComputedStyle(current);
      if (
        style.display === 'none' ||
        style.visibility === 'hidden' ||
        style.visibility === 'collapse'
      ) {
        return true;
      }
    }
    current = current.parentElement;
  }
  return false;
}

/** 判断当前文档是否存在阻塞背景列表按键的可见前景浮层或弹出菜单。 */
export function hasVisibleForegroundOverlay(): boolean {
  if (typeof document === 'undefined') return false;

  const modals = document.querySelectorAll<HTMLElement>(
    FOREGROUND_OVERLAY_SELECTOR,
  );
  for (const modal of modals) {
    if (modal.getAttribute('data-state') === 'closed') continue;
    if (!isElementInertOrHidden(modal)) {
      return true;
    }
  }

  const poppers = document.querySelectorAll<HTMLElement>(
    '[data-radix-popper-content-wrapper]',
  );
  for (const popper of poppers) {
    if (popper.querySelector('[data-slot="tooltip-content"]')) continue;
    if (popper.getAttribute('data-state') === 'closed') continue;
    if (!isElementInertOrHidden(popper)) {
      return true;
    }
  }

  return false;
}

export interface RedesignKeyboardGuardContext {
  paneActive: boolean;
  deckOpen: boolean;
  listContainer: HTMLElement | null;
}

export type RedesignKeyboardGuardResult =
  | { allowed: false }
  | { allowed: true; action: 'urgent_jump' }
  | { allowed: true; action: 'list' };

/**
 * 改版全局任务页键盘守卫：
 * 1. `paneActive === true` 且未 `defaultPrevented`；
 * 2. 跳过 IME 组词（`isComposing` / `key === 'Process'` / `keyCode === 229`）与 `event.repeat`；
 * 3. 当 `deckOpen === true`、列表容器处于 `[inert]` / 隐藏态、或存在其他前景模态/浮层时一律拦截；
 * 4. 放行 `⌘⇧U` / `Ctrl+Shift+U` 全局急跳最紧急待处理项；
 * 5. 常规列表快捷键（`j`/`k`/`ArrowDown`/`ArrowUp`/`Enter`/`B`/`/`/`Escape`）在可编辑控件内一律拦截。
 */
export function evaluateRedesignKeyboardGuard(
  event: KeyboardEvent,
  ctx: RedesignKeyboardGuardContext,
): RedesignKeyboardGuardResult {
  if (!ctx.paneActive || event.defaultPrevented) {
    return { allowed: false };
  }

  if (isImeComposingEvent(event) || event.repeat) {
    return { allowed: false };
  }

  if (ctx.deckOpen) {
    return { allowed: false };
  }

  if (isElementInertOrHidden(ctx.listContainer)) {
    return { allowed: false };
  }

  if (
    event.target instanceof HTMLElement &&
    event.target.closest('[inert], [aria-hidden="true"]') !== null
  ) {
    return { allowed: false };
  }

  if (hasVisibleForegroundOverlay()) {
    return { allowed: false };
  }

  // 全局急跳最紧急待拍板项：⌘⇧U / Ctrl+Shift+U
  const isUrgentJump =
    (event.metaKey || event.ctrlKey) &&
    event.shiftKey &&
    !event.altKey &&
    event.key.toLowerCase() === 'u';
  if (isUrgentJump) {
    return { allowed: true, action: 'urgent_jump' };
  }

  const isBareBKey =
    (event.key === 'b' || event.key === 'B') &&
    !event.metaKey &&
    !event.ctrlKey &&
    !event.altKey;

  if (
    event.metaKey ||
    event.ctrlKey ||
    event.altKey ||
    (event.shiftKey && !isBareBKey)
  ) {
    return { allowed: false };
  }

  if (
    isEditableKeyboardTarget(event.target) ||
    isEditableKeyboardTarget(document.activeElement)
  ) {
    return { allowed: false };
  }

  return { allowed: true, action: 'list' };
}
