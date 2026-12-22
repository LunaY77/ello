/**
 * Redesign 组件组 7（`Redesign/07-AllBotsCanvas`）强类型数据模型与纯逻辑辅助函数。
 *
 * 工程不变量（与设计规格 `04-all-bots-and-static-thumbnails.md` 及 Owner 拍板裁决 1:1 对齐）：
 * 1. 顶部「等你处理」快捷区严格以 `itemId` 作为唯一键，允许同一 Bot 同时展示多条独立待办卡；
 * 2. 所有 Bot 永远完整保留在原分组（`未分组` + 各用户文件夹）中，绝不因产生 `Needs you` 而从原分组抽离；
 * 3. 每条 Bot 泳道最多横排 3 张静态 `SessionThumbnailCard`（`size="overview"`），严禁挂载真实 `Transcript`；
 * 4. 溢出计数严格遵循 `Math.max(0, totalSessionCount - visibleSessions.length)`，保证零负值与零口径漂移；
 * 5. 纯逻辑函数零 React / DOM 依赖，全部在极速 Node 测试环境完成确定性单测。
 */

import {
  formatPureBotName,
  SESSION_STATE_RANK,
  type SessionThumbnailItem,
} from '@/features/sessions';

/** 顶部「等你处理」快捷区最多直接展示的卡片数，超出部分通过「查看全部 N 项」跳往任务页。 */
export const MAX_ATTENTION_SHORTCUTS = 6;

/** 单条 Bot 泳道内最多横排展示的静态会话缩略图卡数量。 */
export const MAX_LANE_THUMBNAILS = 3;

/** 未分组默认分组 ID（排序永远位于全部用户文件夹之前）。 */
export const UNGROUPED_FOLDER_ID = '__ungrouped__';

/** 折叠文件夹头最多展示的紧凑头像数量，超出以 `+N` 收拢。 */
export const MAX_COLLAPSED_FOLDER_AVATARS = 4;

/** 默认视口懒渲染首屏直接挂载的泳道数（覆盖 1280–1600px 首屏 2 列 × 3 行）。 */
export const DEFAULT_INITIAL_EAGER_LANES = 6;

/** 默认 `IntersectionObserver` 预热边距（提前约 1.5 行挂载，避免快速滚动闪白）。 */
export const DEFAULT_VIRTUAL_ROOT_MARGIN = '320px 0px';

/** 顶部「等你处理」单条快捷卡 ViewModel（严格以 `itemId` 为唯一 React key）。 */
export interface AllBotsAttentionShortcut {
  /** 全局唯一工作项 / 审批项 ID（同一 Bot 有多条待办时各自独立，严禁拿 `botId` 当 key）。 */
  readonly itemId: string;
  /** 简短清晰的问题或拍板题干（单行截断展示）。 */
  readonly title: string;
  readonly botId: string;
  /** Bot 显示名（渲染前自动剥离任何前导 `@`）。 */
  readonly botName: string;
  readonly botAvatar?: string | null;
  readonly sessionId?: string | null;
  readonly sessionTitle?: string | null;
  /** 开始等待人类拍板的 ISO 时间戳（排序时等待最久的排在最前）。 */
  readonly waitingSince: string;
}

/** 单条 Bot 泳道的状态角标语义。 */
export type AllBotsBotStatus = 'needs_you' | 'running' | 'failed' | 'none';

/** 单个 Bot 泳道的静态总览 ViewModel（仅消费列表投影字段，零 `/records` 请求）。 */
export interface AllBotsLaneModel {
  readonly id: string;
  /** Bot 显示名（渲染前自动剥离任何前导 `@`）。 */
  readonly name: string;
  readonly avatar?: string | null;
  /** 所属文件夹 ID（`null` / `undefined` 表示未分组）。 */
  readonly folderId?: string | null;
  /** 可选泳道头单行状态摘要（如正在推进的事项或待拍板简述）。 */
  readonly summary?: string | null;
  /** 最近活跃时间戳，用于泳道头右侧时间展示。 */
  readonly updatedAt?: string | null;
  /** 是否处于已暂停态。 */
  readonly paused?: boolean;
  /** 是否处于单 Bot 所在节点离线态。 */
  readonly offline?: boolean;
  /** 可选显式状态覆盖；缺省时根据 `sessions` 与待处理数自动推导。 */
  readonly status?: AllBotsBotStatus;
  /** 可选显式待处理项数量；缺省时由顶部待处理列表与 `asking` 会话自动聚合。 */
  readonly attentionCount?: number;
  /** 该 Bot 的静态会话列表投影（已归档项在总览泳道内自动过滤）。 */
  readonly sessions: readonly SessionThumbnailItem[];
  /** 可选服务端返回的非归档会话总数，用于精确计算尾部「另外 N 个」溢出卡。 */
  readonly totalSessionCount?: number;
}

/** 原分组文件夹模型（支持 `未分组` + 各用户自定义文件夹）。 */
export interface AllBotsFolderGroup {
  readonly id: string;
  /** 文件夹名称；若为未分组且为空串，界面自动使用中/英本地化「未分组 / Ungrouped」。 */
  readonly name: string;
  readonly isUngrouped?: boolean;
  /** 可选显式排序权重，升序排列；未分组始终置顶。 */
  readonly order?: number;
  readonly bots: readonly AllBotsLaneModel[];
}

/** 顶部连接状态横幅语义。 */
export type AllBotsConnectionState = 'connected' | 'reconnecting' | 'offline';

/** 20 Bot / 100+ 会话视口懒渲染与窗口切片参数。 */
export interface AllBotsVirtualizationConfig {
  /** 是否启用视口懒渲染（默认 `true`；在无 `IntersectionObserver` 环境自动优雅降级为直渲染）。 */
  readonly enabled?: boolean;
  /** 首屏直接挂载的泳道数（默认 `6`）。 */
  readonly initialEagerCount?: number;
  /** `IntersectionObserver` 预热缓冲边距（默认 `'320px 0px'`）。 */
  readonly rootMargin?: string;
  /** 窗口切片计算时的上下预热行/项数（默认 `2`）。 */
  readonly overscanCount?: number;
}

/** 「所有 Bot」总览画布主组件 Props。 */
export interface AllBotsCanvasProps {
  /** 按原分组组织的全部 Bot（`未分组` + 各用户文件夹），原分组永远完整保留。 */
  readonly groups: readonly AllBotsFolderGroup[];
  /** 顶部「等你处理」快捷区条目（为空或未传时整块不渲染）。 */
  readonly attentionItems?: readonly AllBotsAttentionShortcut[];
  /** 可选服务端返回的全部待处理总数（当只下发前 N 条时仍精确显示总数与「查看全部 N 项」）。 */
  readonly totalAttentionCount?: number;
  /** 服务端连接态；非 `'connected'` 时顶部展示克制断线横幅，已有缓存泳道保持可读。 */
  readonly connectionState?: AllBotsConnectionState;
  /** 可选自定义断线提示文案。 */
  readonly offlineMessage?: string | null;
  /** 点击顶部断线横幅「重新连接」回调。 */
  readonly onReconnect?: () => void;
  /** 点击顶部「等你处理」单张快捷卡，直接打开该工作项的一叠（Deck）。 */
  readonly onOpenItem?: (itemId: string) => void;
  /** 点击「查看全部 N 项 ↗」跳转到全局任务页回调。 */
  readonly onOpenAllTasks?: () => void;
  /** 点击 Bot 泳道头部或尾部「另外 N 个」卡片，进入该 Bot 概览页。 */
  readonly onOpenBot?: (botId: string) => void;
  /** 点击泳道内静态会话缩略图卡，进入对应会话。 */
  readonly onOpenSession?: (sessionId: string, botId: string) => void;
  /** 点击 0 会话 Bot 占位区的「开始新对话」按钮回调。 */
  readonly onStartNewChat?: (botId: string) => void;
  /** 点击 0-Bot 空态画布的「创建第一个 Bot」按钮回调。 */
  readonly onCreateFirstBot?: () => void;
  /** 可选受控折叠文件夹 ID 集合。 */
  readonly collapsedFolderIds?: ReadonlySet<string> | readonly string[];
  /** 可选非受控初始折叠文件夹 ID 列表。 */
  readonly defaultCollapsedFolderIds?: readonly string[];
  /** 切换文件夹折叠/展开状态回调。 */
  readonly onToggleFolderCollapse?: (
    folderId: string,
    collapsed: boolean,
  ) => void;
  /** 确定性基准时间（Storybook 与单测传入，避免相对时间漂移）。 */
  readonly now?: number;
  /** 20 Bot / 100+ 会话视口懒渲染配置。 */
  readonly virtualization?: AllBotsVirtualizationConfig;
  readonly className?: string;
}

/** 顶部「等你处理」切片结果。 */
export interface AttentionShortcutSelection {
  readonly visibleItems: readonly AllBotsAttentionShortcut[];
  readonly totalCount: number;
  readonly overflowCount: number;
  readonly hasOverflow: boolean;
}

/** 单条 Bot 泳道的预览会话切片结果。 */
export interface LanePreviewSelection {
  readonly visibleSessions: readonly SessionThumbnailItem[];
  readonly totalSessionCount: number;
  readonly overflowCount: number;
}

/** 折叠文件夹头部摘要数据。 */
export interface FolderCollapsedSummary {
  readonly botCount: number;
  readonly attentionCount: number;
  readonly previewBots: readonly AllBotsLaneModel[];
  readonly extraBotCount: number;
}

/** 虚拟化窗口切片区间 `[startIndex, endIndex)`。 */
export interface VirtualLaneWindow {
  readonly startIndex: number;
  readonly endIndex: number;
  readonly renderedCount: number;
  readonly hiddenBeforeCount: number;
  readonly hiddenAfterCount: number;
}

function parseTimestampMs(iso: string | null | undefined): number {
  if (!iso) return 0;
  const parsed = Date.parse(iso);
  return Number.isFinite(parsed) ? parsed : 0;
}

/**
 * 校验并提取重复的 `itemId`（用于单测与防御性自检，确保快捷区零重复 React key）。
 */
export function findDuplicateAttentionItemIds(
  items: readonly AllBotsAttentionShortcut[],
): string[] {
  const seen = new Set<string>();
  const duplicates = new Set<string>();
  for (const item of items) {
    const key = item.itemId.trim();
    if (!key) continue;
    if (seen.has(key)) {
      duplicates.add(key);
    } else {
      seen.add(key);
    }
  }
  return [...duplicates];
}

/**
 * 顶部「等你处理」快捷区纯计算：
 * 1. 按 `itemId` 去重（保留首次出现），允许同一 `botId` 拥有多条不同 `itemId` 独立卡片；
 * 2. 按等待最久排前（`waitingSince` 升序；非法时间戳排后；同毫秒按 `itemId` 稳定排序）；
 * 3. 截取前 6 条，精确计算 `totalCount` 与 `overflowCount = Math.max(0, totalCount - visibleItems.length)`。
 */
export function selectAttentionShortcuts(
  items: readonly AllBotsAttentionShortcut[],
  totalAttentionCount?: number,
  maxVisible = MAX_ATTENTION_SHORTCUTS,
): AttentionShortcutSelection {
  const safeLimit = Math.max(0, Math.floor(maxVisible));
  const deduped: AllBotsAttentionShortcut[] = [];
  const seenIds = new Set<string>();

  for (const item of items) {
    const normalizedId = item.itemId.trim();
    if (!normalizedId || seenIds.has(normalizedId)) {
      continue;
    }
    seenIds.add(normalizedId);
    deduped.push({
      ...item,
      itemId: normalizedId,
      botName: formatPureBotName(item.botName, item.botId),
    });
  }

  deduped.sort((a, b) => {
    const tsA = parseTimestampMs(a.waitingSince);
    const tsB = parseTimestampMs(b.waitingSince);
    const validA = tsA > 0;
    const validB = tsB > 0;
    if (validA && validB && tsA !== tsB) {
      return tsA - tsB;
    }
    if (validA !== validB) {
      return validA ? -1 : 1;
    }
    return a.itemId.localeCompare(b.itemId);
  });

  const visibleItems = deduped.slice(0, safeLimit);
  const declaredTotal =
    totalAttentionCount !== undefined && Number.isFinite(totalAttentionCount)
      ? Math.max(0, Math.floor(totalAttentionCount))
      : 0;
  const totalCount = Math.max(declaredTotal, deduped.length);
  const overflowCount = Math.max(0, totalCount - visibleItems.length);

  return {
    visibleItems,
    totalCount,
    overflowCount,
    hasOverflow: overflowCount > 0,
  };
}

/**
 * 计算单个 Bot 泳道展示的最多 3 张静态预览会话与精确溢出计数：
 * - 自动过滤已归档会话；
 * - 按状态优先级 `asking > unread > running > quiet` 排序，同态按最近更新时间降序（同时间优先主对话）；
 * - `overflowCount = Math.max(0, effectiveTotal - visibleSessions.length)`，严格零负值。
 */
export function selectLanePreviewSessions(
  sessions: readonly SessionThumbnailItem[],
  totalSessionCount?: number,
  maxVisible = MAX_LANE_THUMBNAILS,
): LanePreviewSelection {
  const safeLimit = Math.max(0, Math.floor(maxVisible));
  const seenIds = new Set<string>();
  const activePool: SessionThumbnailItem[] = [];

  for (const session of sessions) {
    if (session.archived) continue;
    if (seenIds.has(session.id)) continue;
    seenIds.add(session.id);
    activePool.push(session);
  }

  activePool.sort((a, b) => {
    const rankDiff = SESSION_STATE_RANK[a.state] - SESSION_STATE_RANK[b.state];
    if (rankDiff !== 0) return rankDiff;
    const tsDiff =
      parseTimestampMs(b.updatedAt) - parseTimestampMs(a.updatedAt);
    if (tsDiff !== 0) return tsDiff;
    if (a.kind !== b.kind) {
      if (a.kind === 'home') return -1;
      if (b.kind === 'home') return 1;
    }
    return a.id.localeCompare(b.id);
  });

  const visibleSessions = activePool.slice(0, safeLimit);
  const declaredTotal =
    totalSessionCount !== undefined && Number.isFinite(totalSessionCount)
      ? Math.max(0, Math.floor(totalSessionCount))
      : 0;
  const effectiveTotal = Math.max(declaredTotal, activePool.length);
  const overflowCount = Math.max(0, effectiveTotal - visibleSessions.length);

  return {
    visibleSessions,
    totalSessionCount: effectiveTotal,
    overflowCount,
  };
}

/**
 * 原分组排序与规范化：
 * - 永远保持全部 Bot 留在原分组内，绝不因 `Needs you` 抽离；
 * - 未分组（`isUngrouped === true` 或 `id === UNGROUPED_FOLDER_ID`）置顶，随后按用户文件夹 `order` 与原始顺序稳定排列；
 * - 过滤空分组（`bots.length === 0`），确保 0-Bot 空态零多余分组标题；
 * - 对单分组内重复 `bot.id` 做防御性去重。
 */
export function sortFolderGroups(
  groups: readonly AllBotsFolderGroup[],
): AllBotsFolderGroup[] {
  const normalized: {
    readonly group: AllBotsFolderGroup;
    readonly originalIndex: number;
    readonly isUngrouped: boolean;
  }[] = [];

  groups.forEach((group, originalIndex) => {
    const seenBotIds = new Set<string>();
    const uniqueBots: AllBotsLaneModel[] = [];
    for (const bot of group.bots) {
      if (!bot.id || seenBotIds.has(bot.id)) continue;
      seenBotIds.add(bot.id);
      uniqueBots.push(bot);
    }
    if (uniqueBots.length === 0) {
      return;
    }
    const isUngrouped =
      Boolean(group.isUngrouped) || group.id === UNGROUPED_FOLDER_ID;
    normalized.push({
      group: {
        ...group,
        isUngrouped,
        bots: uniqueBots,
      },
      originalIndex,
      isUngrouped,
    });
  });

  normalized.sort((a, b) => {
    if (a.isUngrouped !== b.isUngrouped) {
      return a.isUngrouped ? -1 : 1;
    }
    const orderA = a.group.order ?? Number.MAX_SAFE_INTEGER;
    const orderB = b.group.order ?? Number.MAX_SAFE_INTEGER;
    if (orderA !== orderB) {
      return orderA - orderB;
    }
    return a.originalIndex - b.originalIndex;
  });

  return normalized.map((entry) => entry.group);
}

/** 统计每个 Bot 当前待处理工作项数（以去重后的 `itemId` 为准）。 */
export function countAttentionItemsByBot(
  items: readonly AllBotsAttentionShortcut[],
): ReadonlyMap<string, number> {
  const seenItemIds = new Set<string>();
  const counts = new Map<string, number>();

  for (const item of items) {
    const key = item.itemId.trim();
    if (!key || seenItemIds.has(key)) continue;
    seenItemIds.add(key);
    counts.set(item.botId, (counts.get(item.botId) ?? 0) + 1);
  }
  return counts;
}

/** 推导单个 Bot 泳道头头像的状态角标（`needs_you > failed > running > none`）。 */
export function deriveBotLaneStatus(
  bot: AllBotsLaneModel,
  attentionCountForBot = 0,
): AllBotsBotStatus {
  if (bot.status === 'failed') return 'failed';

  const askingSessionCount = bot.sessions.filter(
    (session) => !session.archived && session.state === 'asking',
  ).length;
  const effectiveAttention = Math.max(
    attentionCountForBot,
    bot.attentionCount ?? 0,
    askingSessionCount,
  );
  if (bot.status === 'needs_you' || effectiveAttention > 0) {
    return 'needs_you';
  }
  if (bot.paused) {
    return 'none';
  }
  if (
    bot.status === 'running' ||
    bot.sessions.some(
      (session) => !session.archived && session.state === 'running',
    )
  ) {
    return 'running';
  }
  return 'none';
}

/** 聚合折叠文件夹头部所需的 Bot 数量、待处理总数与紧凑头像预览（最多 4 枚）。 */
export function summarizeCollapsedFolder(
  group: AllBotsFolderGroup,
  attentionByBot: ReadonlyMap<string, number>,
): FolderCollapsedSummary {
  let attentionCount = 0;
  for (const bot of group.bots) {
    const fromShortcuts = attentionByBot.get(bot.id) ?? 0;
    const fromAsking = bot.sessions.filter(
      (session) => !session.archived && session.state === 'asking',
    ).length;
    attentionCount += Math.max(
      fromShortcuts,
      bot.attentionCount ?? 0,
      fromAsking,
    );
  }

  const previewBots = group.bots.slice(0, MAX_COLLAPSED_FOLDER_AVATARS);
  const extraBotCount = Math.max(0, group.bots.length - previewBots.length);

  return {
    botCount: group.bots.length,
    attentionCount,
    previewBots,
    extraBotCount,
  };
}

/**
 * 计算 20 Bot / 100+ 会话的虚拟化渲染窗口切片 `[startIndex, endIndex)`：
 * - 支持任意可视区起点与条数 + `overscanCount` 上下预热；
 * - 保证区间合法且单调夹逼在 `[0, totalLanes]` 内。
 */
export function computeVirtualLaneWindow(
  totalLanes: number,
  viewportStartIndex: number,
  viewportVisibleCount: number,
  overscanCount = 2,
): VirtualLaneWindow {
  const safeTotal = Math.max(0, Math.floor(totalLanes));
  if (safeTotal === 0) {
    return {
      startIndex: 0,
      endIndex: 0,
      renderedCount: 0,
      hiddenBeforeCount: 0,
      hiddenAfterCount: 0,
    };
  }

  const safeStart = Math.max(
    0,
    Math.min(safeTotal, Math.floor(viewportStartIndex)),
  );
  const safeVisible = Math.max(1, Math.floor(viewportVisibleCount));
  const safeOverscan = Math.max(0, Math.floor(overscanCount));

  const startIndex = Math.max(0, safeStart - safeOverscan);
  const endIndex = Math.min(safeTotal, safeStart + safeVisible + safeOverscan);

  return {
    startIndex,
    endIndex,
    renderedCount: Math.max(0, endIndex - startIndex),
    hiddenBeforeCount: startIndex,
    hiddenAfterCount: Math.max(0, safeTotal - endIndex),
  };
}

/** 判定某条泳道是否应在首屏立即挂载（不满足时先以等高占位等待 `IntersectionObserver` 触发）。 */
export function shouldEagerlyMountLane(
  laneIndex: number,
  virtualization?: AllBotsVirtualizationConfig,
): boolean {
  if (virtualization?.enabled === false) return true;
  const eagerLimit = Math.max(
    1,
    Math.floor(
      virtualization?.initialEagerCount ?? DEFAULT_INITIAL_EAGER_LANES,
    ),
  );
  return laneIndex < eagerLimit;
}
