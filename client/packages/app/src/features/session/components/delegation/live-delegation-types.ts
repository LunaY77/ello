import type { ReactNode } from 'react';

/**
 * 委派任务运行时状态枚举（与后端 `RunStatus` / `SwarmTaskView` 最小投影对齐）。
 */
export type DelegationStatus = 'needs_you' | 'running' | 'failed' | 'completed';

/**
 * 待用户拍板的决策候选项。
 */
export interface DelegationDecisionOption {
  id: string;
  shortcutKey?: string;
  label: string;
  recommended?: boolean;
}

/**
 * 当某路委派进入 `needs_you` 状态时附带的待确认决策摘要。
 */
export interface DelegationPendingDecision {
  askId: string;
  question: string;
  options: readonly DelegationDecisionOption[];
}

/**
 * 单路主会话委派投影实体：
 * - 对应 `GET /v1/sessions/{sid}/delegations`（归并 `delegation` 子会话与 `SwarmTaskView`）；
 * - 主会话仅依赖单条全局 `/v1/events/stream` 刷新摘要字段；点击条目直开一级工作台会话标签页。
 */
export interface LiveDelegationItem {
  id: string;
  sessionId: string;
  botId: string;
  /** 归属队友名称（组件内部会自动剥离前导 `@`，严格遵守全站纯名规范）。 */
  botName: string;
  /** 归属队友头像引用（如 `preset:frontend`，传给 `BotAvatar`）。 */
  botAvatar?: string | null;
  /** 委派任务标题。 */
  title: string;
  /** 委派当前状态（运行时经 `normalizeDelegationStatus` 兜底防御非法值）。 */
  status: DelegationStatus;
  /** 实时执行动词短语或结果摘要。 */
  currentActivity: string;
  /** 运行或总耗时秒数（运行时经 `formatDelegationElapsed` 兜底防御负数与 `NaN`）。 */
  elapsedSeconds: number;
  /** 委派任务开始时刻（ISO 8601），用于前端确定性派生完结时刻与防隐身指纹。 */
  startedAt?: string | null;
  /** 可选服务端透出的终态完结时刻（ISO 8601）；存在时优先参与翻篇水位线与指纹计算。 */
  completedAt?: string | null;
  /** 可选隔离工作树分支名（如 `feat/session-workspace`）。 */
  branch?: string | null;
  /** 可选该队友名下挂接的子 worker 数量（如 `1` -> `1 worker`）。 */
  subWorkerCount?: number | null;
  /** 发起本次委派的源头 Bot 名称（仅用于纯文本上下文提示）。 */
  originBotName?: string | null;
  /** 可选委派简报正文。 */
  brief?: string | null;
  /** 待确认决策卡摘要（仅在 `status === 'needs_you'` 时存在）。 */
  pendingDecision?: DelegationPendingDecision | null;
}

/**
 * 按状态归类后的委派统计汇总。
 */
export interface DelegationCounts {
  running: number;
  needsYou: number;
  failed: number;
  completed: number;
  /** 处于活跃或待处理状态的总数（`running + needsYou`）。 */
  active: number;
  total: number;
}

/**
 * 按展示分区拆分后的委派清单：
 * - `activeItems`：按 `needs_you > running > failed` 稳定排序；
 * - `completedItems`：按完结时刻倒序排列（最新完工在最上）。
 */
export interface PartitionedDelegations {
  activeItems: LiveDelegationItem[];
  completedItems: LiveDelegationItem[];
}

/**
 * 向上展开纵向委派清单面板属性（`LiveDelegationPopover`）。
 */
export interface LiveDelegationPopoverProps {
  /** 当前可见的委派列表（已完成外部可见性过滤；内部自动分层与排序）。 */
  delegations: readonly LiveDelegationItem[];
  /** 清单唯一 DOM ID，供触发胶囊 `aria-controls` 关联。 */
  id?: string;
  /** 当前已在 `SplitWorkbenchCanvas` 中打开的会话 ID 集合，用于为对应行附极轻「已打开」静默标。 */
  openSessionIds?: ReadonlySet<string>;
  /** 当前键盘高亮行索引（受控于 `LiveDelegationPill`，对应当前可见展开行序列 `0..N-1` 或 `-1`）。 */
  highlightedIndex?: number;
  /** 仅在键盘 `↑`/`↓` 导航时递增的序号，用于避免鼠标悬停或初始打开误触发 `scrollIntoView`。 */
  scrollHighlightSeq?: number;
  /** 当已完成项超过 5 条时，是否已展开更早的已完成条目。 */
  showEarlierCompleted?: boolean;
  /** 切换展开更早已完成条目回调。 */
  onToggleShowEarlierCompleted?: () => void;
  /** 鼠标悬停或聚焦某行时同步高亮索引。 */
  onHighlightIndexChange?: (index: number) => void;
  /** 点击行主区打开或聚焦一级工作台会话标签页。 */
  onSelectDelegation?: (item: LiveDelegationItem) => void;
  /** 点击 `↗` 按钮切换至该 Bot 独立完整会话视图。 */
  onOpenFullSession?: (item: LiveDelegationItem) => void;
  /** 点击 `needs_you` 行右侧「处理 ›」按钮（未提供时回退调用 `onSelectDelegation`）。 */
  onReviewDecision?: (item: LiveDelegationItem) => void;
  /** 点击 `completed` 或 `failed` 行右侧 `×`（或按 `Backspace`/`Delete`）仅从列表收起该条目（保留会话）。 */
  onDismissDelegation?: (item: LiveDelegationItem) => void;
  /** 点击「清除已完成」一键收起全部已完成条目。 */
  onClearCompleted?: () => void;
  /** 可选附加样式类。 */
  className?: string;
}

/**
 * 底部委派触发胶囊与上弹纵向清单容器属性（`LiveDelegationPill`）。
 */
export interface LiveDelegationPillProps {
  /** 当前可见的委派清单；为空数组时整颗挂件完全卸载（0px 占位，零 DOM）。 */
  delegations: readonly LiveDelegationItem[];
  /**
   * 视觉停靠形态：
   * - `'docked'`：嵌入 `SessionComposer` 顶部 Docked Rim 的 `32px` 紧凑连接条（绝不悬浮遮挡聊天末行）；
   * - `'floating'`：独立紧凑胶囊形态（供独立测试与外置槽位兼容）。
   */
  variant?: 'floating' | 'docked';
  /** 受控展开状态；省略时由组件内部管理非受控开关。 */
  open?: boolean;
  /** 非受控模式下的默认展开态（默认 `false`）。 */
  defaultOpen?: boolean;
  /** 展开态变更回调。 */
  onOpenChange?: (open: boolean) => void;
  /** 展开时默认高亮的委派 ID（用于 Storybook 静态展示与初始定位）。 */
  initialHighlightedId?: string | null;
  /** 当前已在工作台分屏中打开的会话 ID 集合。 */
  openSessionIds?: ReadonlySet<string>;
  /** 与胶囊水平并排居中共存的左侧同级胶囊插槽（例如 `ScrolledAwayDecisionPill`）。 */
  leadingSlot?: ReactNode;
  /** 是否启用 `Alt+Shift+D` 快捷键展开/收起委派清单（默认 `true`）。 */
  enableToggleShortcut?: boolean;
  /** 点击列表行直开或聚焦一级工作台会话标签页（触发后自动收起弹层）。 */
  onSelectDelegation?: (item: LiveDelegationItem) => void;
  /** 点击 `↗` 切换至该 Bot 独立完整会话回调。 */
  onOpenFullSession?: (item: LiveDelegationItem) => void;
  /** 点击 `needs_you` 行右侧「处理 ›」回调（未提供时回退至 `onSelectDelegation`）。 */
  onReviewDecision?: (item: LiveDelegationItem) => void;
  /** 单条收起终态（`completed` / `failed`）条目回调。 */
  onDismissDelegation?: (item: LiveDelegationItem) => void;
  /** 一键收起全部已完成条目回调（用于弹层「清除已完成」与全完成胶囊快捷 `×`）。 */
  onClearCompleted?: () => void;
  /** 外层锚定容器附加样式类。 */
  className?: string;
}
