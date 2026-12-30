import type { ReactNode } from 'react';

import type { LocalizedText } from '@/lib/i18n';

/** 全站顶部 Chrome 统一高度（px），侧栏顶带与主顶栏齐平（垂直中轴 y = 22px）。 */
export const CHROME_TOP_HEIGHT = 44;

/** 收起态紧凑窄轨宽度（px），悬停时不改变 DOM 布局占位。 */
export const SIDEBAR_COLLAPSED_WIDTH = 56;

/** 展开态左侧栏宽度（px），与独立悬浮卡片保持等宽。 */
export const SIDEBAR_EXPANDED_WIDTH = 260;

/** 侧栏窄轨（56px）与独立悬浮卡片（left: 64px）之间的水平呼吸缝（px）。 */
export const SIDEBAR_FLOATING_GAP = 8;

/** 独立悬浮卡片固定左偏移（px）：`56px + 8px = 64px`。 */
export const SIDEBAR_FLOATING_LEFT =
  SIDEBAR_COLLAPSED_WIDTH + SIDEBAR_FLOATING_GAP;

/** 独立悬浮卡片宽度（px）。 */
export const SIDEBAR_FLOATING_CARD_WIDTH = SIDEBAR_EXPANDED_WIDTH;

/** 侧栏窄轨悬停触发独立悬浮卡片延迟（ms）。 */
export const SIDEBAR_HOVER_OPEN_DELAY_MS = 90;

/** 指针离开窄轨、桥接热区与悬浮卡片后的收回延迟（ms）。 */
export const SIDEBAR_HOVER_CLOSE_DELAY_MS = 160;

/** 独立悬浮卡片纯淡入淡出过渡时长（ms）。 */
export const SIDEBAR_TRANSITION_MS = 130;

/** 窄视口自动收起侧栏断点（px）：`< 1180px` 自动收起为 `56px` 窄轨。 */
export const SIDEBAR_AUTO_COLLAPSE_WIDTH = 1180;

/** 中屏多分屏自动收起断点（px）：`< 1440px` 且工作台面板数 `>= 3` 自动收起为 `56px` 窄轨。 */
export const SIDEBAR_MULTI_PANE_COLLAPSE_WIDTH = 1440;

/** 触发中屏自动收起的工作台最小分屏面板数。 */
export const SIDEBAR_MULTI_PANE_THRESHOLD = 3;

/** 响应式自动收起断点区间标识。 */
export type SidebarBreakpointBand = 'narrow' | 'medium-crowded' | 'wide';

/** 根据视口宽度与当前工作台分屏面板数计算所处响应式断点区间。 */
export function classifySidebarBreakpoint(
  viewportWidth: number,
  paneCount: number,
): SidebarBreakpointBand {
  if (viewportWidth < SIDEBAR_AUTO_COLLAPSE_WIDTH) {
    return 'narrow';
  }
  if (
    viewportWidth < SIDEBAR_MULTI_PANE_COLLAPSE_WIDTH &&
    paneCount >= SIDEBAR_MULTI_PANE_THRESHOLD
  ) {
    return 'medium-crowded';
  }
  return 'wide';
}

/** 判断给定视口宽度与分屏面板数下左侧栏是否应自动收起为 `56px` 紧凑窄轨。 */
export function shouldAutoCollapseSidebar(
  viewportWidth: number,
  paneCount: number,
): boolean {
  return classifySidebarBreakpoint(viewportWidth, paneCount) !== 'wide';
}

/** 在 Light / Dark / System 三态间一键循环切换主题。 */
export function cycleThemeMode(current: ThemeMode): ThemeMode {
  if (current === 'light') return 'dark';
  if (current === 'dark') return 'system';
  return 'light';
}

/** 「等你处理」区默认最多展示条数，超出部分折叠为「还有 N 项」。 */
export const NEEDS_YOU_MAX_VISIBLE = 4;

/** 单个 Bot 在左侧栏自动露出的活态会话硬上限（超出部分折叠为溢出跳转行）。 */
export const MAX_VISIBLE_LIVE_SESSIONS = 3;

/** 侧栏顶部全局导航项标识。 */
export type SidebarNavItemId =
  'search' | 'tasks' | 'automations' | 'connectors';

/** 侧栏当前模式：主工作台模式或设置目录模式。 */
export type SidebarMode = 'workspace' | 'settings';

/**
 * 侧栏三态：
 * - `collapsed`: 收起态（56px 紧凑窄轨），Toggle Sidebar 位于主顶栏最左；
 * - `hover-peek`: 收起态窄轨（56px DOM 占位严格不变）+ 右侧 `left: 64px` 独立悬浮卡片展开态；
 * - `pinned`: 固定展开态（260px），Toggle Sidebar 位于侧栏顶栏最右（实心左侧槽图标）。
 */
export type SidebarVisualState = 'collapsed' | 'hover-peek' | 'pinned';

/** Bot 头像右下角运行/待办状态点类型。 */
export type SidebarBotStatus = 'idle' | 'running' | 'needs_you' | 'failed';

/** 顶部面包屑导航当前所处层级。 */
export type ZoomLevel = 'all-bots' | 'bot-sessions' | 'session' | 'global-page';

/** 全局单页路由（任务 / 自动化 / 连接器）在顶栏面包屑中的标题摘要。 */
export interface TopBarGlobalPage {
  id: 'tasks' | 'automations' | 'connectors';
  title: string | LocalizedText;
}

/** 底部主机连接状态。 */
export type HostStatus = 'online' | 'reconnecting' | 'offline';

/** 底部明暗主题态。 */
export type ThemeMode = 'light' | 'dark' | 'system';

/** 设置目录分区标识（8 个一级分区与兼容路由别名）。 */
export type SettingsTabId =
  | 'general'
  | 'appearance'
  | 'terminal'
  | 'workspaces'
  | 'shortcuts'
  | 'search'
  | 'engines'
  | 'usage'
  | 'models'
  | 'agents'
  | 'notifications'
  | 'connections'
  | 'status';

/** 设置目录分组标识。 */
export type SettingsGroupId = 'workspace' | 'service-usage';

/** 单个设置分区元数据（含双语名称与跨 Tab 搜索关键词）。 */
export interface SettingsSectionItem {
  id: SettingsTabId;
  groupId: SettingsGroupId;
  label: LocalizedText;
  /** 供跨 Tab 搜索匹配的双语关键词（含分区名、子设置项标题与常用术语）。 */
  keywords: string;
}

/** 设置目录分组定义。 */
export interface SettingsGroup {
  id: SettingsGroupId;
  label: LocalizedText;
  items: readonly SettingsSectionItem[];
}

/** 左侧栏「等你处理」单条待办数据。 */
export interface NeedsYouItem {
  id: string;
  /** 待办/提问标题（支持纯文本或双语对象）。 */
  title: string | LocalizedText;
  botId: string;
  /** Bot 纯名（严禁含 `@` 前缀，渲染层会做防御性清洗）。 */
  botName: string;
  botAvatar?: string | null;
  /** 已等待时长展示文案（如 `40 分钟` / `40m`）。 */
  waitingDuration: string | LocalizedText;
  /** 已等待分钟数，用于按等待最久排前（降序）；省略时保持原序。 */
  waitingMinutes?: number;
  /** 关联的工作项 ID（点击时可直接打开全局 Deck 浮层）。 */
  workItemId?: string | null;
  /** 关联的 Inbox ID（独立审批项兜底定位）。 */
  inboxId?: string | null;
  /** 关联的会话 ID（直达对话上下文）。 */
  sessionId?: string | null;
  active?: boolean;
}

/** 单个 Bot 下方的活跃/未关闭或跨 Bot 投递子会话摘要。 */
export interface SidebarBotSession {
  id: string;
  title: string | LocalizedText;
  status?: SidebarBotStatus;
  /** 存在未读新回复时置为 `true`（渲染层仅以 6px 静冷蓝圆点表达，绝不渲染原始序列号差值气泡）。 */
  unread?: boolean;
  /** 可选数字输入：仅作为未读圆点真值回退，渲染层绝不输出未读数字气泡。 */
  unreadCount?: number;
  /** 若由其他 Bot 委派/交接投递，记录源 Bot 纯名（零 `@` 前缀）。 */
  delegatedFromBotName?: string | null;
  active?: boolean;
}

/** 左侧栏 Bots 列表中的单个 Bot 数据。 */
export interface SidebarBot {
  id: string;
  /** Bot 纯名（严禁含 `@` 前缀，渲染层会做防御性清洗）。 */
  name: string;
  avatar?: string | null;
  /** 最近一条消息或当前进展摘要。 */
  lastSummary?: string | LocalizedText;
  /** 最近活跃相对时间（如 `刚刚` / `2m` / `12m`）。 */
  lastActivityTime?: string | LocalizedText;
  status?: SidebarBotStatus;
  /** 当前活跃运行数（`> 0` 时头像外圈渲染 `1.5px` 专属色细环）。 */
  activeRunCount?: number;
  /** 该 Bot 下当前阻塞待拍板事项数（折叠态与顶导角标唯一计数口径）。 */
  pendingCount?: number;
  /** 该 Bot 下当前未静音未读会话数（仅用于派生无数字蓝圆点，不输出数字微丸）。 */
  unreadCount?: number;
  /** 所属分组 ID；为 `null` 或 `undefined` 时归入顶层未分组列表。 */
  groupId?: string | null;
  unread?: boolean;
  /** 点击侧栏 Bot 行一步直达的目标会话 ID（优先活跃会话，次选最近有消息会话，再回退主对话）。 */
  latestSessionId?: string | null;
  /** Bot 关联主对话 ID（兜底直达干净对话态）。 */
  homeSessionId?: string | null;
  /** 可选活态子会话列表（当前打开 / Needs you / 运行中，硬上限 3 条）。 */
  activeSessions?: readonly SidebarBotSession[];
  /** 超出单 Bot 露出硬上限的其余活态会话条数。 */
  overflowCount?: number;
  /** 该 Bot 全部活态会话总数（含已露出与被溢出折叠条目，用于折叠态紧凑摘要）。 */
  totalLiveSessionCount?: number;
  /** 该 Bot 处于运行中的会话数（用于折叠态区分「N 运行」与「N 活跃」）。 */
  runningSessionCount?: number;
  /** 该 Bot 非归档会话总数（用于溢出跳转行「全部 N」）。 */
  totalSessionCount?: number;
  /** 可选单个 Bot 初始或受控的活跃会话折叠态。 */
  collapsed?: boolean;
  /** 可选自定义底板 OKLCH 色相角（0–360°）。 */
  botHue?: number;
  /** 可选自定义底板色度系数（0 表示中性）。 */
  botChroma?: number;
}

/** 左侧栏可折叠 Bot 分组数据。 */
export interface BotGroup {
  id: string;
  name: string | LocalizedText;
  collapsed?: boolean;
  bots: readonly SidebarBot[];
}

/** 左侧栏底部主机切换器数据。 */
export interface HostInfo {
  id: string;
  label: string | LocalizedText;
  status: HostStatus;
}

/** 左下角通用额度插槽的上下文（便于多供应商额度组件自动适配收起 72px 与展开 272px）。 */
export interface QuotaSlotContext {
  collapsed: boolean;
  visualState: SidebarVisualState;
}

/** 顶部变焦面包屑中当前 Bot 摘要。 */
export interface TopBarBot {
  id: string;
  /** Bot 纯名（严禁 `@` 前缀）。 */
  name: string;
  avatar?: string | null;
  sessionCount: number;
}

/** 顶部变焦面包屑中当前会话摘要。 */
export interface TopBarSession {
  id: string;
  title: string | LocalizedText;
  /** 会话来源标签（如 `飞书` / `Feishu`、`定时任务` / `Schedule`），有值时显示「来自 <来源>」。 */
  source?: string | LocalizedText | null;
}

/** `AppSidebar` 组件 Props。 */
export interface AppSidebarProps {
  /** 是否处于固定展开态（受控）。未传时使用 `defaultPinned` 非受控管理。 */
  pinned?: boolean;
  /** 非受控初始固定态（默认 `false` 收起）。 */
  defaultPinned?: boolean;
  onPinnedChange?: (pinned: boolean) => void;
  /** 可选受控悬停临时展开态（供 Storybook 精确截图或测试直控）。 */
  hoverPeek?: boolean;
  onHoverPeekChange?: (hoverPeek: boolean) => void;
  /** 视觉三态变化通知（供父壳层与 `TopBar` 同步，杜绝双开关）。 */
  onVisualStateChange?: (state: SidebarVisualState) => void;
  /** 外部锁展守卫：当 Popover（额度/主机/免打扰）、菜单或外部拖拽打开时设为 `true` 阻止自动收回。 */
  lockExpanded?: boolean;
  /** 侧栏宽动画起止回调（用于通知 Electron 冻结原生浏览器视口，防止宽动画闪烁）。 */
  onAnimationTransition?: (phase: 'start' | 'end') => void;
  /** 悬停展开延迟（默认 `110ms`）。 */
  hoverOpenDelayMs?: number;
  /** 悬停收回延迟（默认 `220ms`）。 */
  hoverCloseDelayMs?: number;
  /** 顶部全局导航当前激活项。 */
  activeNavId?: SidebarNavItemId | null;
  onSelectNav?: (id: SidebarNavItemId) => void;
  /** 「等你拍板」待办列表（空数组时整块不渲染；展开态与独立悬浮卡均收敛为单行启动条）。 */
  needsYouItems?: readonly NeedsYouItem[];
  onSelectNeedsYou?: (item: NeedsYouItem) => void;
  onViewAllNeedsYou?: () => void;
  /** 点击侧栏单行「等你拍板 · [一叠 ⌘⇧D]」启动条时的直达回调（缺省回退 `onViewAllNeedsYou`）。 */
  onOpenDeck?: () => void;
  /** 未分组 Bot 列表。 */
  ungroupedBots?: readonly SidebarBot[];
  /** 可折叠 Bot 分组列表（折叠态仍保留成员头像叠层与待处理计数）。 */
  groups?: readonly BotGroup[];
  activeBotId?: string | null;
  onSelectBot?: (bot: SidebarBot) => void;
  /** 点击 Bot 行 hover 右侧 `+` 按钮新建并行话题回调。 */
  onCreateBotSession?: (bot: SidebarBot) => void;
  /** 点击 Bot 行 hover 右侧 `⚙` 按钮进入 Bot 档案与配置页回调。 */
  onOpenBotProfile?: (bot: SidebarBot) => void;
  /** 点击 Bot 下方的活跃/跨 Bot 子会话行时的回调。 */
  onSelectSession?: (session: SidebarBotSession, bot: SidebarBot) => void;
  /** 受控已折叠活态会话列表的 Bot ID 集合（未传时组件内部非受控管理）。 */
  collapsedBotIds?: readonly string[];
  /** 点击 Bot 右侧折叠切换按钮时的回调。 */
  onToggleBotCollapsed?: (botId: string) => void;
  onToggleGroup?: (groupId: string) => void;
  onCreateBot?: () => void;
  onCreateGroup?: () => void;
  /** 可选自定义新建分组按钮/锚定弹层插槽（用于挂载受控 Popover）。 */
  createGroupSlot?: ReactNode;
  /** 左下角通用额度插槽，支持静态节点或按收起/展开态自适应渲染函数。 */
  quotaSlot?: ReactNode | ((ctx: QuotaSlotContext) => ReactNode);
  /** 底部主机信息与切换触发回调。 */
  host?: HostInfo;
  onOpenHostSwitcher?: () => void;
  hostMenuOpen?: boolean;
  /** 自定义渲染底部主机切换器（例如内置 Popover 的实时主机切换器）。 */
  hostSlot?: ReactNode | ((ctx: QuotaSlotContext) => ReactNode);
  /** 免打扰开关态与回调。 */
  dndEnabled?: boolean;
  onToggleDnd?: () => void;
  /** 明暗主题态与切换回调。 */
  themeMode?: ThemeMode;
  onToggleTheme?: () => void;
  /** 点击底部设置齿轮进入设置目录回调。 */
  onOpenSettings?: () => void;
  /** 显式覆盖 macOS 红绿灯安全区状态（Storybook/测试使用；未传时自动探测）。 */
  simulateMacTrafficLights?: boolean;
  /** 覆盖快捷键提示平台（macOS 显示 `⌘B`/`⌘K`，非 macOS 显示 `Ctrl+B`/`Ctrl+K`）。 */
  isMac?: boolean;
  /** 自定义侧栏无障碍名称（同一视口展示多个对比面板时区分 Landmark）。 */
  ariaLabel?: string;
  /** 可选 `data-testid` 前缀（默认 `'chrome'`）。 */
  testIdPrefix?: string;
  className?: string;
}

/** `TopBar` 组件 Props。 */
/** 顶栏单屏会话面包屑内嵌的关联工作项芯片数据。 */
export interface TopBarSessionWorkItem {
  id: string;
  title: string;
  status: 'needs_you' | 'in_progress' | 'waiting' | 'done' | 'cancelled';
  extraCount?: number;
  onSelect: () => void;
}

export interface TopBarProps {
  /** 与侧栏同步的当前三态：仅在 `collapsed` 且非 `settings` 模式下于最左渲染 `Toggle Sidebar`。 */
  sidebarVisualState: SidebarVisualState;
  sidebarMode?: SidebarMode;
  onToggleSidebar?: () => void;
  /** 应用内历史栈是否可后退 / 前进。 */
  canGoBack: boolean;
  canGoForward: boolean;
  onGoBack?: () => void;
  onGoForward?: () => void;
  /** 当前导航层级：`all-bots` / `global-page` / `bot-sessions` / `session`。 */
  zoomLevel: ZoomLevel;
  activeBot?: TopBarBot | null;
  activeSession?: TopBarSession | null;
  /** 全局页面（任务 / 自动化 / 连接器）面包屑当前页摘要。 */
  globalPage?: TopBarGlobalPage | null;
  onSelectAllBots?: () => void;
  onSelectBotSessions?: () => void;
  /** 会话菜单「⋯」触发回调与展开态。 */
  onOpenSessionMenu?: () => void;
  sessionMenuOpen?: boolean;
  /** 可选自定义会话菜单触发区（用于挂载受控 Popover）。 */
  sessionMenuSlot?: ReactNode;
  /** 单屏无分屏面板头时并入顶栏面包屑的关联工作项芯片（超长标题 truncate，零遮挡消息流）。 */
  sessionWorkItemChip?: TopBarSessionWorkItem | null;
  /** 右侧当前页操作区插槽（如分屏打开代码/终端/浏览器与页面动作菜单）。 */
  actionsSlot?: ReactNode;
  /** 全局真实活跃运行数（严格统计各 Bot `runtime_summary.active_run_count` 之和，> 0 时展示统一运行态微丸）。 */
  activeRunCount?: number;
  /** 右侧运行中后台进程数（> 0 时展示计数胶囊）。 */
  backgroundProcessCount?: number;
  onOpenBackgroundProcesses?: () => void;
  /** 连接状态（仅 `reconnecting` / `offline` 时在右侧显示异常微提示；在线态由侧栏底部表达）。 */
  connectionStatus?: HostStatus;
  /** 仅在 `/s/:id` 或 `/new` 会话输入工作台显式开启右上角 `◫ 分屏` 按钮（其余非首页路由一律不渲染）。 */
  showSplitAction?: boolean;
  /** 全局指挥舞台（`/`）顶栏最右侧「+ 新建任务」回调；提供时替换歧义 `+` 图标钮。 */
  onNewTask?: () => void;
  /** 右侧唯一常驻「+」新建标签页/会话回调。 */
  onNewTab?: () => void;
  /** 右侧「+」兼容回调（未传 `onNewTab` 时回退调用）。 */
  onNewSession?: () => void;
  /**
   * 是否在顶栏最左启用 macOS 无框窗红绿灯安全留白：
   * - 仅在 Electron macOS 非全屏无框窗且该顶栏位于窗口最左边缘时启用（浏览器/Windows/全屏自动为 `false`）；
   * - 当左侧已有 `AppSidebar` 占领 `72px` 轨道时保持 `false`，避免双重留白。
   */
  leadingTrafficLightInset?: boolean;
  /** 显式覆盖 macOS 红绿灯探测状态（Storybook/测试使用；未传时自动探测）。 */
  simulateMacTrafficLights?: boolean;
  /** 覆盖快捷键提示平台（macOS 显示 `⌘B`/`⌘[`/`⌘]`/`⌘⇧H`/`⌘⇧L`，非 macOS 显示 `Ctrl+B`/`Alt+←`/`Alt+→`/`Ctrl+Shift+H`/`Ctrl+Shift+L`）。 */
  isMac?: boolean;
  /** 自定义导航 Landmark 名称（对比展示多组顶栏时保证唯一）。 */
  ariaLabel?: string;
  /** 可选 `data-testid` 前缀（默认 `'chrome'`）。 */
  testIdPrefix?: string;
  className?: string;
}

/** `SettingsNav` 组件 Props。 */
export interface SettingsNavProps {
  activeTab: SettingsTabId;
  onSelectTab: (tab: SettingsTabId) => void;
  onBack: () => void;
  /** 受控跨 Tab 搜索词；未传时由组件内部管理。 */
  searchQuery?: string;
  defaultSearchQuery?: string;
  onSearchQueryChange?: (query: string) => void;
  /** 显式覆盖 macOS 红绿灯安全带：开启保留 `44px`，关闭/全屏收缩为 `12px`。 */
  simulateMacTrafficLights?: boolean;
  /** 自定义无障碍 Landmark 名称。 */
  ariaLabel?: string;
  /** 可选 `data-testid` 前缀（默认 `'chrome'`）。 */
  testIdPrefix?: string;
  className?: string;
}

/**
 * 8 项分组设置目录定义：
 * - 工作台（5 项）：通用 / 外观 / 终端 / 工作目录 / 引擎与模型
 * - 服务与用量（3 项）：通知 / 用量 / 连接与诊断
 */
export const SETTINGS_NAV_GROUPS: readonly SettingsGroup[] = [
  {
    id: 'workspace',
    label: { zh: '工作台', en: 'Workspace' },
    items: [
      {
        id: 'general',
        groupId: 'workspace',
        label: { zh: '通用', en: 'General' },
        keywords:
          'general 通用 send enter cmd-enter 发送 permission 权限 ask restart 重启 shortcuts 快捷键 keyboard keymap',
      },
      {
        id: 'appearance',
        groupId: 'workspace',
        label: { zh: '外观', en: 'Appearance' },
        keywords:
          'appearance 外观 theme 主题 light 浅色 dark 深色 system 跟随系统 language locale 语言 font zoom 字号 缩放 floor paper',
      },
      {
        id: 'terminal',
        groupId: 'workspace',
        label: { zh: '终端', en: 'Terminal' },
        keywords:
          'terminal 终端 shell zsh bash cursor 光标 font scrollback 回滚 webgl gpu ghostty',
      },
      {
        id: 'workspaces',
        groupId: 'workspace',
        label: { zh: '工作目录', en: 'Workspaces' },
        keywords:
          'workspaces 工作目录 repo repository 仓库 project 项目 git worktree 工作树 branch 分支',
      },
      {
        id: 'engines',
        groupId: 'workspace',
        label: { zh: '引擎与模型', en: 'Engines & Models' },
        keywords:
          'engines 引擎 models 模型 catalog 目录 skills 技能 context 上下文 vision effort reasoning 推理 claude codex antigravity harness probe 探测 runtime',
      },
    ],
  },
  {
    id: 'service-usage',
    label: { zh: '服务与用量', en: 'Service & Usage' },
    items: [
      {
        id: 'notifications',
        groupId: 'service-usage',
        label: { zh: '通知', en: 'Notifications' },
        keywords:
          'notifications 通知 focus 前台 静默 免打扰 mute 静音 alert 提醒 sound 提示音 permission 权限',
      },
      {
        id: 'usage',
        groupId: 'service-usage',
        label: { zh: '用量', en: 'Usage' },
        keywords:
          'usage 用量 quota 额度 token tokens cost 成本 billing 账单 provider claude codex antigravity limit 限额',
      },
      {
        id: 'connections',
        groupId: 'service-usage',
        label: { zh: '连接与诊断', en: 'Connection & Diagnostics' },
        keywords:
          'connections 连接 status 服务状态 health 健康 diagnostics 诊断 wal db sqlite logs 日志 observability server 服务 url token 令牌 host 主机 remote 远程',
      },
    ],
  },
] as const;

/**
 * 清洗 Bot 显示名：严格禁止自动添加或透传前导 `@` 符号。
 */
export function formatBotDisplayName(rawName: string): string {
  return rawName.trim().replace(/^@+/, '');
}

/**
 * 按等待时长降序排列「等你处理」条目（等待最久排在最前；未提供分钟数时保持原序）。
 */
export function sortNeedsYouItems(
  items: readonly NeedsYouItem[],
): NeedsYouItem[] {
  return [...items].sort((a, b) => {
    const aMin = a.waitingMinutes;
    const bMin = b.waitingMinutes;
    if (aMin === undefined && bMin === undefined) return 0;
    if (aMin === undefined) return 1;
    if (bMin === undefined) return -1;
    return bMin - aMin;
  });
}

/** 计算单个 Bot 分组内待处理总数（汇总各成员 `pendingCount`）。 */
export function countGroupPending(group: BotGroup): number {
  let total = 0;
  for (const bot of group.bots) {
    if (typeof bot.pendingCount === 'number' && bot.pendingCount > 0) {
      total += bot.pendingCount;
    } else if (bot.status === 'needs_you') {
      total += 1;
    }
  }
  return total;
}

/**
 * 跨浏览器判定键盘事件是否处于中文/日文 IME 组字态（含 Safari/WebKit `keyCode === 229` 兜底）。
 */
export function isImeComposingEvent(event: {
  isComposing?: boolean;
  keyCode?: number;
  nativeEvent?: { isComposing?: boolean; keyCode?: number };
}): boolean {
  return (
    event.nativeEvent?.isComposing === true ||
    event.isComposing === true ||
    event.nativeEvent?.keyCode === 229 ||
    event.keyCode === 229
  );
}

/**
 * 根据 `pinned` 与 `hoverPeek` 同步派生侧栏唯一视觉三态：
 * 供父壳层在同一渲染帧同步驱动 `AppSidebar` 与 `TopBar`，杜绝 `useEffect` 延迟导致的单帧双 Toggle 按钮闪烁。
 */
export function deriveSidebarVisualState(
  pinned: boolean,
  hoverPeek: boolean,
): SidebarVisualState {
  if (pinned) return 'pinned';
  return hoverPeek ? 'hover-peek' : 'collapsed';
}

/**
 * 跨 Tab 多词分词过滤设置分组：
 * 1. 优先返回命中具体分区名称/关键词的结果（避免搜「用量」误展开整个「服务与用量」分组）；
 * 2. 仅无具体分区命中时，才按分组标题展开整组；
 * 3. 支持「分组名 + 分区关键词」跨词组合过滤，空分组自动隐藏。
 */
export function filterSettingsGroups(
  groups: readonly SettingsGroup[],
  query: string,
): SettingsGroup[] {
  const tokens = query
    .trim()
    .toLowerCase()
    .split(/\s+/)
    .filter((token) => token.length > 0);
  if (tokens.length === 0) {
    return [...groups];
  }

  const matchedGroups: SettingsGroup[] = [];
  for (const group of groups) {
    const groupHaystack = `${group.label.zh} ${group.label.en}`.toLowerCase();
    const directItemMatches = group.items.filter((item) => {
      const itemHaystack =
        `${item.label.zh} ${item.label.en} ${item.keywords}`.toLowerCase();
      return tokens.every((token) => itemHaystack.includes(token));
    });
    if (directItemMatches.length > 0) {
      matchedGroups.push({
        ...group,
        items: directItemMatches,
      });
      continue;
    }

    if (tokens.every((token) => groupHaystack.includes(token))) {
      matchedGroups.push(group);
      continue;
    }

    const combinedMatches = group.items.filter((item) => {
      const combinedHaystack =
        `${groupHaystack} ${item.label.zh} ${item.label.en} ${item.keywords}`.toLowerCase();
      return tokens.every((token) => combinedHaystack.includes(token));
    });
    if (combinedMatches.length > 0) {
      matchedGroups.push({
        ...group,
        items: combinedMatches,
      });
    }
  }
  return matchedGroups;
}
