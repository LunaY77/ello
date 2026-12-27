import type { MissionControlScope } from '../model/work-item-helpers';

import type {
  DeckItem,
  DeckOverflowAction,
  DeckSourceAnchor,
  DecisionAttachment,
  DecisionSubmitPayload,
  MemoryCandidateData,
} from '@/features/approvals';
import type { WorkItemView } from '@/lib/api';

/**
 * 全局任务页（Mission Control）中引用的 Bot 最小结构。
 * 与控制面 `Bot` (`BotView`) 100% 结构兼容，同时允许测试与 Storybook 传入轻量夹具。
 */
export interface MissionControlBot {
  id: string;
  name: string;
  avatar_ref?: string | null;
  icon?: string;
  color?: string;
  paused?: boolean;
  enabled?: boolean;
}

/**
 * 单个 Bot 在当前任务页中的活态计数汇总（用于顶部多选 Popover 与活态信号条）。
 */
export interface MissionControlBotLiveStat {
  bot: MissionControlBot;
  /** 清洗掉前导 `@` 的纯名称（全站铁律：零 `@` 前缀）。 */
  pureName: string;
  needsYouCount: number;
  runningCount: number;
  waitingCount: number;
  /** 是否存在待处理或进行中的任务；仅 `isActive === true` 的 Bot 会进入活态快捷条。 */
  isActive: boolean;
}

/**
 * 扩展工作项视图：允许携带 `kind` 以明确标识并隔离严禁进入一叠的 `command_approval`。
 */
export type MissionControlItem = WorkItemView & {
  kind?: 'work_item' | 'command_approval';
};

/**
 * `MissionControlPage` 主组件属性。
 * 设计为薄受控/半受控投影：
 * - 生产路由传入 TanStack Query 数据与全局 `onOpenDeckItem`（统一归口至 `Root.tsx` 全局唯一 `LiveDeckOverlay`）；
 * - Storybook 与单测省略 `onOpenDeckItem` 时内置驱动真实 `DeckDialog` 完成完整闭环。
 */
export interface MissionControlPageProps {
  /** 主列表扁平工作项。 */
  items: readonly MissionControlItem[];
  /** 保留兼容属性；扁平任务页不渲染父子树。 */
  childrenByParent?: Readonly<Record<string, readonly MissionControlItem[]>>;
  /** 保留兼容属性；扁平任务页不执行跨层双重投影。 */
  needsYouChildren?: readonly MissionControlItem[];
  /** 终态任务（`done` / `cancelled`），用于 `全部` 视图下底部默认折叠的「已完成」区。 */
  doneRootItems?: readonly MissionControlItem[];
  /** 全部常驻 Bot（可包含已暂停 Bot，组件会自动保留名下仍有活跃任务或已选中的已暂停 Bot）。 */
  bots: readonly MissionControlBot[];
  /**
   * 按工作项 ID 索引的完整 `DeckItem` 详情字典（供无外部 `LiveDeckOverlay` 的独立单测/Storybook 使用）。
   */
  deckItemsById?: Readonly<Record<string, DeckItem>>;
  /** 生产接入：将打开一叠的请求交给全局唯一 `LiveDeckOverlay`（传值时不再挂载本地 `DeckDialog`）。 */
  onOpenDeckItem?: (
    itemId: string,
    queueOrder: string[],
    options?: { scopedQueue?: boolean },
  ) => void;
  /** 生产接入：全局一叠当前是否开启（用于后台列表施加 `inert` 与拦截列表快捷键）。 */
  externalDeckOpen?: boolean;
  /** 生产接入：全局一叠关闭递增序号（用于关闭后精准还原选中行与键盘焦点）。 */
  externalDeckCloseSeq?: number;
  /** 生产接入：全局一叠最后停留的工作项 ID。 */
  externalLastClosedDeckItemId?: string | null;
  /** 范围切换同步回调（供生产路由在切至 `all` 时懒加载终态工作项）。 */
  onScopeChange?: (scope: MissionControlScope) => void;
  /** 防抖搜索词变化回调（供生产路由透传服务端 `q` 检索）。 */
  onDebouncedQueryChange?: (query: string) => void;
  /** 展开父节点集合变化回调（供生产路由按需懒拉委派子项）。 */
  onExpandedParentIdsChange?: (parentIds: readonly string[]) => void;
  /** 是否处于首屏加载骨架态。 */
  loading?: boolean;
  /** 失败态错误信息（非空或 `error === true` 时展示中性错误重试卡）。 */
  error?: string | boolean | null;
  /** 点击错误恢复卡「重试」按钮回调。 */
  onRetry?: () => void;
  /** 是否存在更多分页数据。 */
  hasMore?: boolean;
  /** 是否正在加载下一页。 */
  loadingMore?: boolean;
  /** 点击「加载更多」回调。 */
  onLoadMore?: () => void;
  /** 当前面板是否处于活跃可见态（用于键盘 Triage 守卫，默认 `true`）。 */
  paneActive?: boolean;
  /** 免打扰且关闭 P0 绕过时，将 `needs_you` 视觉强调降噪至中性灰。 */
  dndSuppressed?: boolean;
  /** 初始多选 Bot ID 列表。 */
  initialSelectedBotIds?: readonly string[];
  /** 初始搜索关键词。 */
  initialSearchText?: string;
  /** 初始范围（默认 `'active'`）。 */
  initialScope?: MissionControlScope;
  /** 初始默认展开的父项 ID 列表（缺省时自动展开包含 `needs_you` 子项的父行）。 */
  initialExpandedParentIds?: readonly string[];
  /** 初始是否展开「已完成」折叠分组（规范要求 `all` 模式下默认折叠 `false`）。 */
  initialDoneExpanded?: boolean;
  /** 初始是否默认打开 Bot 多选 Popover（供 Storybook / 测试使用）。 */
  initialBotPickerOpen?: boolean;
  /** 初始是否直接打开指定工作项的真实 `DeckDialog`（供 `DeckOpenOverlayState` Story 使用）。 */
  initialOpenDeckItemId?: string | null;
  /** 外部递增序号触发全局 `⌘⇧U` 急跳最紧急待处理项并原地打开一叠。 */
  urgentJumpSeq?: number;
  /** 外部持久化的已消费急跳序号（防跨路由首帧吞号或普通重访重复弹出）。 */
  consumedUrgentJumpSeq?: number;
  /** 消费完 `urgentJumpSeq` 后的持久化回调。 */
  onConsumeUrgentJump?: (seq: number) => void;
  /** 待处理紧急列表仍在加载时暂缓消费 `urgentJumpSeq`，待数据就绪再自动打开一叠。 */
  urgentJumpLoading?: boolean;
  /**
   * 一叠展示模式：
   * - `'modal'`（默认）：全视口 `fixed inset-0` 浮层；
   * - `'contained'`：限定在当前任务页舞台容器内覆盖（供 Storybook 框定尺寸/720px 演示）。
   */
  deckPresentation?: 'modal' | 'contained';
  /** 一叠打开时是否自动接管焦点（Storybook 静态展示默认展开态可设为 `false` 避免抢焦）。 */
  deckAutoFocusOnOpen?: boolean;
  /** 标题标签层级（同页多实例对比展示时可降为 `'h2'` 避免多 `<h1>` 无障碍冲突）。 */
  headingLevel?: 'h1' | 'h2';
  /** 列表容器无障碍名称（多实例展示时可区分 Landmark）。 */
  ariaLabel?: string;
  /** 空闲单 Bot 空态中点击「去和 <Bot> 对话 ↗」回调。 */
  onChatWithBot?: (botId: string) => void;
  /** 在一叠内提交决策回调。 */
  onDecisionSubmit?: (
    itemId: string,
    payload: DecisionSubmitPayload,
  ) => void | Promise<void>;
  /** 在一叠内提交非等待态「接着说」回调。 */
  onFollowUpSubmit?: (
    itemId: string,
    payload: {
      text: string;
      attachments: DecisionAttachment[];
      wakeBot: boolean;
    },
  ) => void | Promise<void>;
  /** 在一叠右上角 `⋯` 菜单触发任务运维动作回调。 */
  onOverflowAction?: (action: DeckOverflowAction) => void;
  /** 待审批记忆候选列表（来自 `inbox_items(kind='memory_candidate')`）。 */
  memoryCandidates?: readonly MemoryCandidateData[];
  /** 在一叠右栏点击「回到原话 / 打开会话」回调（组件会先关闭一叠再回调）。 */
  onJumpToSource?: (
    sessionId: string,
    anchor: DeckSourceAnchor | null,
    itemId: string,
  ) => void;
  className?: string;
}
