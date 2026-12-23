import type { ReactNode } from 'react';

/**
 * 委派任务运行时状态枚举（与后端 `RunStatus` / `SwarmTaskView` 最小投影对齐）。
 */
export type DelegationStatus = 'needs_you' | 'running' | 'failed' | 'completed';

/**
 * 被委派队友在右侧分屏实时流中展示的单条工具步骤记录。
 */
export interface DelegationToolStep {
  id: string;
  label: string;
  fileName?: string | null;
  durationLabel?: string | null;
  status?: 'completed' | 'running' | 'failed';
}

/**
 * 实时终端 / 工具输出流中的单行日志。
 */
export interface DelegationLiveOutputLine {
  id: string;
  text: string;
  tone?: 'default' | 'muted' | 'success' | 'running' | 'error';
}

/**
 * 实时工具块底部展示的改动行数与文件数摘要。
 */
export interface DelegationDiffStats {
  /** 新增行数（传数字会自动补 `+` 前缀，传字符串则按原样展示如 `5/6`）。 */
  additions: number | string;
  /** 删除行数（传数字会自动补 `-` 前缀，为空时隐藏）。 */
  deletions?: number | string | null;
  /** 修改文件数量（配合内置双语文案输出 `N 个文件已修改` / `N files changed`）。 */
  filesChangedCount?: number | null;
  /** 可选自定义摘要文案（存在时优先于 `filesChangedCount`）。 */
  summaryLabel?: string | null;
}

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
 * 当某路委派进入 `needs_you` 状态时，可在右侧围观面板内直接处理的决策卡载荷。
 */
export interface DelegationPendingDecision {
  askId: string;
  question: string;
  options: readonly DelegationDecisionOption[];
}

/**
 * 用户在右侧围观面板独立输入框中发出的插队 / 纠偏消息。
 */
export interface DelegationSteerMessage {
  id: string;
  text: string;
  sentAtLabel?: string | null;
}

/**
 * 单路主会话委派投影实体：
 * - 对应 `GET /v1/sessions/{sid}/delegations`（归并 `delegation` 子会话与 `SwarmTaskView`）；
 * - 主会话仅依赖单条全局 `/v1/events/stream` 刷新摘要字段；仅点开右侧分屏围观时才按需订阅该单会话流。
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
  /** 实时执行动词短语（如 `运行 pnpm build-storybook` / `等待确认：是否默认随 SSE 摘要推送`）。 */
  currentActivity: string;
  /** 运行或总耗时秒数（运行时经 `formatDelegationElapsed` 兜底防御负数与 `NaN`）。 */
  elapsedSeconds: number;
  /** 可选隔离工作树分支名（如 `feat/session-workspace`）。 */
  branch?: string | null;
  /** 可选该队友名下挂接的子 worker 数量（如 `1` -> `1 worker`）。 */
  subWorkerCount?: number | null;
  /** 发起本次委派的源头 Bot 名称（仅渲染纯文本来源条，严禁绘制来源 Bot 头像）。 */
  originBotName?: string | null;
  /** 可选委派简报正文（在右侧围观面板顶部折叠展示）。 */
  brief?: string | null;
  /** 已完成或执行中的工具步骤摘要。 */
  steps?: readonly DelegationToolStep[];
  /** 助手当前阶段叙述文本。 */
  narration?: string | null;
  /** 正在运行或最近执行的终端/工具命令。 */
  liveCommand?: string | null;
  /** 实时命令输出行列表。 */
  liveOutputLines?: readonly DelegationLiveOutputLine[];
  /** 可选改动统计摘要。 */
  diffStats?: DelegationDiffStats | null;
  /** 待确认决策卡内容（仅在 `status === 'needs_you'` 时展示）。 */
  pendingDecision?: DelegationPendingDecision | null;
  /** 用户已在右侧围观流中发出的纠偏插队消息。 */
  steerMessages?: readonly DelegationSteerMessage[];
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
 * 上弹协作者清单面板属性（`LiveDelegationPopover`）。
 */
export interface LiveDelegationPopoverProps {
  /** 已经过排序或原始顺序的委派列表（组件内部会使用 `sortDelegations` 规范排序）。 */
  delegations: readonly LiveDelegationItem[];
  /** 清单唯一 DOM ID，供触发胶囊 `aria-controls` 关联。 */
  id?: string;
  /** 当前已在右侧分屏围观中的委派 ID，用于在清单行标出围观态。 */
  activePeekId?: string | null;
  /** 当前键盘高亮行索引（受控于 `LiveDelegationPill`，范围 `0..N-1` 或 `-1`）。 */
  highlightedIndex?: number;
  /** 仅在键盘 `↑`/`↓` 导航时递增的序号，用于避免鼠标悬停或初始打开误触发 `scrollIntoView`。 */
  scrollHighlightSeq?: number;
  /** 鼠标悬停某行时同步高亮索引。 */
  onHighlightIndexChange?: (index: number) => void;
  /** 点击行体或「分屏围观」按钮拉起右侧分屏实时流。 */
  onPeekDelegation?: (item: LiveDelegationItem) => void;
  /** 点击 `↗` 按钮跳转该 Bot 完整独立会话。 */
  onOpenFullSession?: (item: LiveDelegationItem) => void;
  /** 点击 `needs_you` 行右侧「处理 >」按钮（未提供时回退调用 `onPeekDelegation`）。 */
  onReviewDecision?: (item: LiveDelegationItem) => void;
  /** 可选附加样式类。 */
  className?: string;
}

/**
 * 底部活态脉搏胶囊属性（`LiveDelegationPill`）。
 */
export interface LiveDelegationPillProps {
  /** 当前主会话名下的委派清单；为空数组时整颗胶囊完全隐藏不占空间。 */
  delegations: readonly LiveDelegationItem[];
  /** 受控展开状态；省略时由组件内部管理非受控开关。 */
  open?: boolean;
  /** 非受控模式下的默认展开态（默认 `false`）。 */
  defaultOpen?: boolean;
  /** 展开态变更回调。 */
  onOpenChange?: (open: boolean) => void;
  /** 展开时默认高亮的委派 ID（主要用于 Storybook 静态展示与初始定位）。 */
  initialHighlightedId?: string | null;
  /** 当前正在右侧分屏围观中的委派 ID。 */
  activePeekId?: string | null;
  /** 与胶囊水平并排居中共存的左侧同级胶囊插槽（例如 `ScrolledAwayDecisionPill`）。 */
  leadingSlot?: ReactNode;
  /** 是否启用 `Alt+Shift+D` 快捷键展开/收起委派清单（默认 `true`）。 */
  enableToggleShortcut?: boolean;
  /** 拉起右侧分屏围观回调（触发后自动收起上弹清单以释放主会话阅读视野）。 */
  onPeekDelegation?: (item: LiveDelegationItem) => void;
  /** 跳转该 Bot 完整独立会话回调。 */
  onOpenFullSession?: (item: LiveDelegationItem) => void;
  /** 处理待确认决策回调（未提供时回退至 `onPeekDelegation`）。 */
  onReviewDecision?: (item: LiveDelegationItem) => void;
  /** 外层锚定容器附加样式类。 */
  className?: string;
}

/**
 * 右侧分屏实时围观面板属性（`DelegatedSessionPeekPane`）。
 */
export interface DelegatedSessionPeekPaneProps {
  /** 当前围观中的委派条目。 */
  delegation: LiveDelegationItem;
  /** 可选全部委派列表；传入多于 1 路时可在顶栏快速切换围观队友而无需退回主栏。 */
  peers?: readonly LiveDelegationItem[];
  /** 在右侧分屏顶栏切换围观另一路队友。 */
  onSelectPeer?: (item: LiveDelegationItem) => void;
  /** 点击「完整会话 ↗」跳转至该 Bot 独立完整会话。 */
  onOpenFullSession?: (item: LiveDelegationItem) => void;
  /** 点击 `×` 关闭右侧围观分屏，返回主会话单栏。 */
  onClose?: () => void;
  /** 在底部独立输入框发送补充或纠偏消息（插队）。 */
  onSendSteer?: (item: LiveDelegationItem, text: string) => void;
  /** 点击停止按钮请求中止该队友当前运行。 */
  onStopDelegation?: (item: LiveDelegationItem) => void;
  /** 在右侧围观流内直接点击待确认决策卡的某个选项。 */
  onResolveDecision?: (
    item: LiveDelegationItem,
    option: DelegationDecisionOption,
  ) => void;
  /** 当 `needs_you` 委派未附带内联选项时，点击跳转处理决策。 */
  onReviewDecision?: (item: LiveDelegationItem) => void;
  /** 内联决策正在提交中（禁用选项按钮防连击）。 */
  resolvingDecision?: boolean;
  /** 插队/补充消息正在发送中（禁用发送按钮防连击）。 */
  sendingSteer?: boolean;
  /** 停止请求正在提交中（禁用停止按钮防连击）。 */
  stopping?: boolean;
  /** 可选附加样式类。 */
  className?: string;
}
