import type {
  DecisionAttachment,
  DecisionConflictResolution,
  DecisionNoteEntry,
  DecisionOption,
  DecisionReplyMode,
  DecisionSubmitPhase,
} from '../decision/decision-types';

import type { BotItemStatus } from '@/components/status';
import type { Locale } from '@/lib/i18n';

/** 一叠（Deck）支持展示与操作的工作项五态语义。 */
export type DeckItemStatus =
  'needs_you' | 'in_progress' | 'waiting' | 'done' | 'cancelled';

/**
 * 右栏只读原话窗口的四态模型：
 * - `anchored`：服务端返回有效且仍在当前分支上的 `source` 锚点，精确定位并标框；
 * - `unanchored`：历史旧任务无 `source` 锚点，停在对话末尾并展示温和提示与「打开会话」；
 * - `retracted`：`source.reachable === false`（原话已被 Rewind 撤回），提示已撤回并给「打开会话」；
 * - `no_session`：无绑定会话的工作项，由 `DeckDialog` 隐藏右栏并居中单栏展示。
 */
export type DeckSourceState =
  'anchored' | 'unanchored' | 'retracted' | 'no_session';

/** 服务端返回的任务/评论原话锚点（对齐 C1 `WorkItemSourceView` 契约）。 */
export interface DeckSourceAnchor {
  sessionId: string;
  nodeId: string;
  seq: number;
  runId?: string | null;
  /** 为 `false` 表示该节点已被时光倒流（Rewind）移出当前分支。 */
  reachable: boolean;
}

/** 一叠内引用的 Bot 基础身份信息（全站严格展示纯名，零 `@` 前缀）。 */
export interface DeckBotRef {
  id: string;
  name: string;
  avatar?: string | null;
  /** 可选覆盖底板 OKLCH 色相角（0–360°）。 */
  hue?: number;
  /** 可选覆盖底板色度系数。 */
  chroma?: number;
}

/** 经过（Activity）时间线记录分类。 */
export type DeckActivityKind =
  | 'comment'
  | 'question'
  | 'answer'
  | 'status'
  | 'swarm'
  | 'watch_pr'
  | 'system';

/**
 * 经过（Activity）时间线单条记录。
 * - 带 `source` 时允许点击，点击后右栏平滑滚动并触发 1.6s `.ello-source-hit` 高亮；
 * - 无 `source` 的系统记录不可点击。
 */
export interface DeckActivityEntry {
  id: string;
  kind: DeckActivityKind;
  authorName: string;
  authorKind: 'user' | 'bot' | 'system';
  authorBotId?: string | null;
  authorAvatar?: string | null;
  text: string;
  timestampLabel: string;
  source?: DeckSourceAnchor | null;
  /** 可选紧凑标签（如 `watch-pr`、`Swarm`、`CI`）。 */
  metaBadge?: string | null;
}

/** 子工作项 / 清单条目（点击后无缝切换至该子任务卡）。 */
export interface DeckSubtask {
  id: string;
  title: string;
  status: DeckItemStatus;
  ownerBotName?: string | null;
  /** 若该子项对应另一张可打开的任务卡，则指向其 `itemId`；缺省回退至 `id`。 */
  targetItemId?: string | null;
}

/** 父级/祖先任务导航节点（按根任务 → 直接父任务顺序排列，用于 Deck 顶部面包屑返父）。 */
export interface DeckAncestorRef {
  id: string;
  title: string;
}

/** 前置或后置阻塞依赖条目（点击后无缝切换至目标任务卡）。 */
export interface DeckDependency {
  id: string;
  title: string;
  status: DeckItemStatus;
  relation: 'blocked_by' | 'blocks';
  ownerBotName?: string | null;
  targetItemId?: string | null;
}

/** 左栏紧凑相关资源芯片（文件 / PR / 链接 / Swarm / Honest Relay）。 */
export interface DeckAttachment {
  id: string;
  name: string;
  kind: 'file' | 'pr' | 'link' | 'swarm' | 'relay';
  meta?: string;
  statusLabel?: string;
  href?: string;
}

/** 与任务关联的 Swarm 子 Worker 追踪链接。 */
export interface DeckSwarmLink {
  id: string;
  label: string;
  workerName: string;
  state: 'running' | 'waiting' | 'done' | 'failed';
  summary?: string;
  targetItemId?: string | null;
  sessionId?: string | null;
}

/** 右栏只读原话窗口渲染的单条会话记录片段。 */
export interface DeckTranscriptMessage {
  id: string;
  nodeId: string;
  seq: number;
  runId?: string | null;
  role: 'user' | 'assistant' | 'activity';
  authorName?: string;
  content: string;
  timestampLabel?: string;
  attachments?: readonly DecisionAttachment[];
}

/** 右栏只读原话窗口的受控切片数据（供 Phase 2 对接 `ReadonlyTranscriptWindow`）。 */
export interface DeckSourceExcerpt {
  sessionId?: string | null;
  sessionTitle?: string | null;
  state: DeckSourceState;
  anchor?: DeckSourceAnchor | null;
  messages: readonly DeckTranscriptMessage[];
  hasEarlier?: boolean;
  hasLater?: boolean;
  loadingEarlier?: boolean;
  loadingLater?: boolean;
  isBotTyping?: boolean;
}

/** 挂载于 `needs_you` 任务上的活跃提问数据（直接驱动共享 `DecisionInputBlock`）。 */
export interface DeckDecisionQuestion {
  askId: string;
  prompt: string;
  options?: readonly DecisionOption[];
  multiSelect?: boolean;
  shortcutsEnabled?: boolean;
  contextAttachments?: readonly DecisionAttachment[];
  notes?: readonly DecisionNoteEntry[];
  submitPhase?: DecisionSubmitPhase;
  errorMessage?: string | null;
  conflictResolution?: DecisionConflictResolution | null;
  /** 已回答后展示的最终结论摘要。 */
  resolvedAnswer?: string | null;
}

/** 一叠（Deck）审阅的单个完整工作项模型。 */
export interface DeckItem {
  id: string;
  /**
   * 实体类别：默认 `'work_item'`。
   * 安全与产品边界不变量：`'command_approval'`（命令授权审批）严禁进入一叠队列，始终留在原会话处理。
   */
  kind?: 'work_item' | 'command_approval';
  title: string;
  doneMeans?: string | null;
  status: DeckItemStatus;
  /** 进入 `needs_you` 等待状态的 Unix 毫秒时间戳，用于跨 Bot 队列按最久等待排序。 */
  waitStartedAt?: number | null;
  /** 相对等待时长短标签（如 `40 分钟` / `40m`），等宽数字展示。 */
  waitLabel?: string | null;
  bot: DeckBotRef;
  sessionId?: string | null;
  sessionTitle?: string | null;
  subtasks?: readonly DeckSubtask[];
  dependencies?: readonly DeckDependency[];
  attachments?: readonly DeckAttachment[];
  swarmLinks?: readonly DeckSwarmLink[];
  activities: readonly DeckActivityEntry[];
  question?: DeckDecisionQuestion | null;
  sourceExcerpt?: DeckSourceExcerpt | null;
}

/**
 * 一叠打开后的锁定队列状态：
 * - 打开时按最久等待锁定跨 Bot 顺序，审阅中途不因他人评论或排序抖动重排；
 * - 期间新进入 `needs_you` 的任务排入队尾；
 * - 已关闭或已取消的任务自动跳过。
 */
export interface DeckQueueState {
  lockedOrder: readonly string[];
  currentItemId: string | null;
  answeredIds: readonly string[];
  skippedIds: readonly string[];
}

/** 按 `item:<id>` 隔离缓存的单任务未提交草稿（涵盖决策表单与非等待态「接着说」）。 */
export interface DeckDraftRecord {
  mode: DecisionReplyMode;
  text: string;
  selectedOptionIds: readonly string[];
  attachments: readonly DecisionAttachment[];
  followUpText: string;
  followUpAttachments: readonly DecisionAttachment[];
}

/** 右上角 `⋯` 溢出菜单触发的强类型任务运维指令。 */
export type DeckOverflowAction =
  | {
      type: 'set_status';
      itemId: string;
      status: 'in_progress' | 'waiting' | 'done' | 'cancelled';
    }
  | {
      type: 'force_complete';
      itemId: string;
      reason: string;
    }
  | {
      type: 'force_cancel';
      itemId: string;
      reason: string;
    }
  | {
      type: 'transfer_owner';
      itemId: string;
      targetBotId: string;
    }
  | {
      type: 'delete';
      itemId: string;
    };

/**
 * 清洗具体 Bot 展示名称：全站铁律严禁在具体 Bot 名之前自动拼接或残留 `@` 前缀。
 */
export function stripLeadingAtPrefix(name: string): string {
  return name.trim().replace(/^@+/, '');
}

/** 将 `DeckItemStatus` 映射至全站 `BotItemStatusIcon` 的六态枚举。 */
export function toBotItemIconStatus(status: DeckItemStatus): BotItemStatus {
  if (status === 'cancelled') {
    return 'canceled';
  }
  return status;
}

/** 返回双语状态语义文案。 */
export function formatDeckStatusLabel(
  status: DeckItemStatus,
  locale: Locale,
): string {
  switch (status) {
    case 'needs_you':
      return locale === 'en' ? 'Needs you' : '等你处理';
    case 'in_progress':
      return locale === 'en' ? 'In progress' : '进行中';
    case 'waiting':
      return locale === 'en' ? 'Waiting' : '等待中';
    case 'done':
      return locale === 'en' ? 'Done' : '已完成';
    case 'cancelled':
      return locale === 'en' ? 'Cancelled' : '已取消';
  }
}

/** 返回 `item:<id>` 隔离草稿缓存键，与生产 `composer-drafts` 约定一致。 */
export function makeDeckDraftKey(itemId: string): string {
  return `item:${itemId}`;
}

/** 创建一份空白的单任务草稿记录。 */
export function createEmptyDeckDraft(): DeckDraftRecord {
  return {
    mode: 'decide',
    text: '',
    selectedOptionIds: [],
    attachments: [],
    followUpText: '',
    followUpAttachments: [],
  };
}

/** 判断指定草稿是否包含未提交文本或附件（用于分级 `Esc` 防误丢守卫）。 */
export function hasUnsavedDeckDraft(
  draft: DeckDraftRecord | null | undefined,
): boolean {
  if (!draft) return false;
  return (
    draft.text.trim().length > 0 ||
    draft.attachments.length > 0 ||
    draft.followUpText.trim().length > 0 ||
    draft.followUpAttachments.length > 0
  );
}

/**
 * 判断键盘事件是否处于中文/日文等输入法组词态（兼容现代 `isComposing`、`key === 'Process'`
 * 及 macOS/Safari 传统 `keyCode === 229`），供 `Escape` 与 `Enter` 快捷键统一守卫。
 */
export function isImeComposingEvent(
  event: Pick<KeyboardEvent, 'isComposing' | 'key'>,
): boolean {
  const legacyKeyCode: unknown = Reflect.get(event, 'keyCode');
  return event.isComposing || event.key === 'Process' || legacyKeyCode === 229;
}

/** 从按 `item:<id>` 索引的草稿字典中安全读取单任务草稿（使用 `Object.hasOwn` 免疫原型链键名）。 */
export function readDeckDraft(
  drafts: Readonly<Record<string, DeckDraftRecord>>,
  itemId: string | null | undefined,
): DeckDraftRecord {
  if (!itemId) return createEmptyDeckDraft();
  const key = makeDeckDraftKey(itemId);
  if (!Object.hasOwn(drafts, key)) return createEmptyDeckDraft();
  return drafts[key] ?? createEmptyDeckDraft();
}

/** 以不可变方式更新指定 `item:<id>` 的局部草稿字段，绝不污染其他任务草稿或对象原型。 */
export function writeDeckDraft(
  drafts: Readonly<Record<string, DeckDraftRecord>>,
  itemId: string,
  patch: Partial<DeckDraftRecord>,
): Record<string, DeckDraftRecord> {
  const key = makeDeckDraftKey(itemId);
  const current = Object.hasOwn(drafts, key)
    ? (drafts[key] ?? createEmptyDeckDraft())
    : createEmptyDeckDraft();
  return Object.fromEntries([
    ...Object.entries(drafts),
    [
      key,
      {
        ...current,
        ...patch,
      },
    ],
  ]);
}

/** 清除指定 `item:<id>` 的已提交草稿（使用 `Object.hasOwn` 免疫原型链键名）。 */
export function clearDeckDraft(
  drafts: Readonly<Record<string, DeckDraftRecord>>,
  itemId: string,
): Record<string, DeckDraftRecord> {
  const key = makeDeckDraftKey(itemId);
  if (!Object.hasOwn(drafts, key)) {
    return Object.fromEntries(Object.entries(drafts));
  }
  return Object.fromEntries(
    Object.entries(drafts).filter(([entryKey]) => entryKey !== key),
  );
}

/**
 * 判断工作项是否允许进入一叠待决策队列：
 * 1. 命令授权（`command_approval`）严禁进一叠；
 * 2. 已关闭（`done` / `cancelled`）或非 `needs_you` 不进入待决策队列。
 */
export function isDeckQueueActionable(item: DeckItem): boolean {
  if (item.kind === 'command_approval') return false;
  return item.status === 'needs_you';
}

/** 判断工作项是否允许在被显式点击时由一叠打开（排除命令授权，允许审阅进行中/等待中/已完成任务）。 */
export function isDeckOpenable(item: DeckItem): boolean {
  return item.kind !== 'command_approval';
}

/**
 * 按等待起点升序（等得最久的排最前）对跨 Bot `needs_you` 工作项执行稳定排序，
 * 并自动剔除命令授权审批与非 `needs_you` 任务。
 */
export function sortNeedsYouByWaitOrder(
  items: readonly DeckItem[],
): DeckItem[] {
  const indexed = items
    .map((item, index) => ({ item, index }))
    .filter(({ item }) => isDeckQueueActionable(item));

  indexed.sort((a, b) => {
    const aWait = a.item.waitStartedAt ?? Number.MAX_SAFE_INTEGER;
    const bWait = b.item.waitStartedAt ?? Number.MAX_SAFE_INTEGER;
    if (aWait !== bWait) return aWait - bWait;
    return a.index - b.index;
  });

  return indexed.map(({ item }) => item);
}

/**
 * 打开一叠时锁定初始队列顺序：
 * - 命令授权审批一律过滤；
 * - 若指定 `initialItemId` 且其属于可打开工作项：置为当前项；若它是 `needs_you` 则保持等待顺序，
 *   若它是非 `needs_you`（如审阅进行中任务）则排在队首，后接锁定顺序的跨 Bot `needs_you` 列表；
 * - 若未指定 `initialItemId`，默认取等得最久的 `needs_you` 任务。
 */
export function createLockedDeckQueue(
  items: readonly DeckItem[],
  initialItemId?: string | null,
): DeckQueueState {
  const sortedActionable = sortNeedsYouByWaitOrder(items);
  const lockedIds = sortedActionable.map((item) => item.id);

  if (initialItemId) {
    const requested = items.find(
      (item) => item.id === initialItemId && isDeckOpenable(item),
    );
    if (requested) {
      const orderWithRequested = lockedIds.includes(requested.id)
        ? lockedIds
        : [requested.id, ...lockedIds];
      return {
        lockedOrder: orderWithRequested,
        currentItemId: requested.id,
        answeredIds: [],
        skippedIds: [],
      };
    }
  }

  return {
    lockedOrder: lockedIds,
    currentItemId: lockedIds[0] ?? null,
    answeredIds: [],
    skippedIds: [],
  };
}

/**
 * 保持已锁定队列顺序的前提下对齐最新工作项列表：
 * 1. 已存在于 `lockedOrder` 的任务维持原位不重排；
 * 2. 审阅途中新到达的 `needs_you` 工作项按等待顺序追加至队尾（新来排尾）；
 * 3. 已关闭/已删除/已不再待处理的非当前项自动剔除（跳过已关闭）；
 * 4. 若当前正在查看的项刚被回答或仍在审阅中，只要该项尚未被删除就保留在当前位，
 *    确保「下一件：<标题>」/「都处理完了」收尾引导不突然消失。
 */
export function reconcileDeckQueue(
  queue: DeckQueueState,
  latestItems: readonly DeckItem[],
): DeckQueueState {
  const itemById = new Map<string, DeckItem>();
  for (const item of latestItems) {
    if (isDeckOpenable(item)) {
      itemById.set(item.id, item);
    }
  }

  const nextLocked: string[] = [];
  const seen = new Set<string>();

  for (const id of queue.lockedOrder) {
    const item = itemById.get(id);
    if (!item) continue;
    const keepBecauseCurrent = id === queue.currentItemId;
    if (isDeckQueueActionable(item) || keepBecauseCurrent) {
      nextLocked.push(id);
      seen.add(id);
    }
  }

  // 新到达的 needs_you 严格追加到队尾，绝不打乱用户正在审阅的前序顺序
  const newcomers = sortNeedsYouByWaitOrder(latestItems);
  for (const item of newcomers) {
    if (!seen.has(item.id)) {
      nextLocked.push(item.id);
      seen.add(item.id);
    }
  }

  const nextCurrent =
    queue.currentItemId && itemById.has(queue.currentItemId)
      ? queue.currentItemId
      : (nextLocked.find((id) => {
          const item = itemById.get(id);
          return item ? isDeckQueueActionable(item) : false;
        }) ?? null);

  return {
    lockedOrder: nextLocked,
    currentItemId: nextCurrent,
    answeredIds: queue.answeredIds.filter((id) => itemById.has(id)),
    skippedIds: queue.skippedIds.filter((id) => nextLocked.includes(id)),
  };
}

/**
 * 计算队列中的「下一件」待处理工作项 ID：
 * - 优先从当前项之后按锁定顺序寻找下一件仍处于 `needs_you` 且尚未在本次回答的任务；
 * - 若当前项后方已无待处理项，则回绕至队首（排除当前项），支持用户「先看下一件」后回头再定；
 * - 跳过已关闭、已取消、命令授权及已回答项。
 */
export function getNextDeckItemId(
  queue: DeckQueueState,
  latestItems: readonly DeckItem[],
): string | null {
  const reconciled = reconcileDeckQueue(queue, latestItems);
  const itemById = new Map(latestItems.map((item) => [item.id, item]));
  const answeredSet = new Set(reconciled.answeredIds);

  const isEligibleNext = (id: string): boolean => {
    if (id === reconciled.currentItemId) return false;
    if (answeredSet.has(id)) return false;
    const item = itemById.get(id);
    return Boolean(item && isDeckQueueActionable(item));
  };

  const currentIdx = reconciled.currentItemId
    ? reconciled.lockedOrder.indexOf(reconciled.currentItemId)
    : -1;

  if (currentIdx >= 0) {
    for (let i = currentIdx + 1; i < reconciled.lockedOrder.length; i += 1) {
      const candidate = reconciled.lockedOrder[i];
      if (candidate && isEligibleNext(candidate)) {
        return candidate;
      }
    }
    for (let i = 0; i < currentIdx; i += 1) {
      const candidate = reconciled.lockedOrder[i];
      if (candidate && isEligibleNext(candidate)) {
        return candidate;
      }
    }
    return null;
  }

  return reconciled.lockedOrder.find(isEligibleNext) ?? null;
}

/**
 * 统计除当前项外剩余未处理的 `needs_you` 任务数与含当前项的总队列进度。
 */
export function getDeckQueueProgress(
  queue: DeckQueueState,
  latestItems: readonly DeckItem[],
): {
  currentPosition: number;
  totalInQueue: number;
  remainingOthersCount: number;
  remainingTotalCount: number;
} {
  const reconciled = reconcileDeckQueue(queue, latestItems);
  const itemById = new Map(latestItems.map((item) => [item.id, item]));
  const answeredSet = new Set(reconciled.answeredIds);

  const actionableIds = reconciled.lockedOrder.filter((id) => {
    if (answeredSet.has(id)) return false;
    const item = itemById.get(id);
    return Boolean(item && isDeckQueueActionable(item));
  });

  const remainingOthersCount = actionableIds.filter(
    (id) => id !== reconciled.currentItemId,
  ).length;
  const currentIdx = reconciled.currentItemId
    ? reconciled.lockedOrder.indexOf(reconciled.currentItemId)
    : -1;

  return {
    currentPosition: currentIdx >= 0 ? currentIdx + 1 : 0,
    totalInQueue: reconciled.lockedOrder.length,
    remainingOthersCount,
    remainingTotalCount: actionableIds.length,
  };
}

/**
 * 根据队列剩余待处理总数计算纸片叠影层数：
 * - `<= 1` 件：返回 `0`（无多余叠层）；
 * - `2` 件：返回 `1`（下方 1 层纸片叠影）；
 * - `>= 3` 件：返回 `2`（下方 2 层克制纸片叠影）。
 */
export function getDeckStackDepth(remainingTotalCount: number): 0 | 1 | 2 {
  if (remainingTotalCount >= 3) return 2;
  if (remainingTotalCount === 2) return 1;
  return 0;
}

/** 左栏「经过（Activity）」时间线默认折叠时保留的最新动态条数。 */
export const DEFAULT_VISIBLE_ACTIVITY_COUNT = 4;

/** 左栏动态折叠切片计算结果。 */
export interface DeckActivitySlice<T = DeckActivityEntry> {
  visibleActivities: readonly T[];
  hiddenCount: number;
  isCollapsible: boolean;
}

/**
 * 计算左栏「经过（Activity）」时间线的默认折叠切片：
 * - 总数不超过 `maxVisible`（默认 `DEFAULT_VISIBLE_ACTIVITY_COUNT = 4`）时不可折叠，完整返回全部记录；
 * - 总数超过 `maxVisible` 且未展开时，仅保留最新的 `maxVisible` 条（`activities.slice(-maxVisible)`），
 *   返回被折起的更早记录条数 `hiddenCount`；
 * - 展开后完整返回全部记录，当前隐藏条数归零。
 */
export function sliceDeckActivities<T = DeckActivityEntry>(
  activities: readonly T[],
  expanded: boolean,
  maxVisible = DEFAULT_VISIBLE_ACTIVITY_COUNT,
): DeckActivitySlice<T> {
  const safeMax = Number.isFinite(maxVisible)
    ? Math.max(1, Math.floor(maxVisible))
    : DEFAULT_VISIBLE_ACTIVITY_COUNT;
  const total = activities.length;
  const isCollapsible = total > safeMax;
  if (!isCollapsible || expanded) {
    return {
      visibleActivities: activities,
      hiddenCount: 0,
      isCollapsible,
    };
  }
  return {
    visibleActivities: activities.slice(-safeMax),
    hiddenCount: total - safeMax,
    isCollapsible: true,
  };
}

/**
 * 计算右栏只读原话窗口中应当用细框标出并参与 `.ello-source-hit` 高亮的消息 ID 集合：
 * 1. 若锚点不可达（`reachable === false`）或为空，不标任何框；
 * 2. 精确命中 `nodeId === anchor.nodeId` 或 `seq === anchor.seq` 的记录；
 * 3. 若命中的是 `activity` 记录且携带 `runId`，同时标出同 `runId` 中位于该记录之前最近的一段 `assistant` 回复
 *    （对齐设计规范 C1：「标出这条记录之前、同一个 `run_id` 里最近的一段 Bot 回复；用户说的话就标那句本身」）；
 * 4. 若该 `activity` 记录本身未出现在精简片段中，则直接标出同 `runId` 且 `seq <= anchor.seq` 的最近一条 `assistant` 回复。
 */
export function resolveAnchoredTranscriptMessageIds(
  messages: readonly DeckTranscriptMessage[],
  anchor: DeckSourceAnchor | null | undefined,
): string[] {
  if (!anchor || !anchor.reachable || messages.length === 0) {
    return [];
  }

  const matched = messages.find(
    (msg) => msg.nodeId === anchor.nodeId || msg.seq === anchor.seq,
  );
  const anchoredIds = new Set<string>();

  if (matched) {
    anchoredIds.add(matched.id);
  }

  // 仅当目标为 activity 或目标节点未直接渲染为对话正文时，关联同 run_id 中最近的一条 assistant 回复
  const anchorRunId = anchor.runId ?? matched?.runId ?? null;
  if (anchorRunId && (!matched || matched.role === 'activity')) {
    const cutoffSeq = matched ? matched.seq : anchor.seq;
    let nearestAssistant: DeckTranscriptMessage | null = null;
    for (const msg of messages) {
      if (
        msg.role === 'assistant' &&
        msg.runId === anchorRunId &&
        msg.seq <= cutoffSeq
      ) {
        if (!nearestAssistant || msg.seq >= nearestAssistant.seq) {
          nearestAssistant = msg;
        }
      }
    }
    if (nearestAssistant) {
      anchoredIds.add(nearestAssistant.id);
    }
  }

  return [...anchoredIds];
}
