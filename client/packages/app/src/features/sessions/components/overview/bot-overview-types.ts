/**
 * Bot 概览页与静态会话缩略图强类型 ViewModel 契约。
 *
 * 设计约束：
 * - 静态会话缩略图仅消费服务端 `SessionView` 列表字段（`id`、`title`、`kind`、
 *   `lastMessagePreview`、`originBot*`、`originAutomationName`、`modelLabel`、状态与时间），
 *   严禁在卡片内挂载真实 `Transcript` 或为缩略图额外发起 `/records` 请求；
 * - Bot 资料切页只表达 Ello 真实具备的运行配置、记忆体系与启停/通知开关，
 *   严禁引入虚拟「工具」行或未接通后端的假开关。
 */

/** 会话在静态缩略图与列表中的四态语义（排序优先级：`asking > unread > running > quiet`）。 */
export type SessionThumbnailState = 'asking' | 'running' | 'unread' | 'quiet';

/** 会话分类，对应服务端 `SessionView.session_kind`。 */
export type SessionThumbnailKind =
  'home' | 'project' | 'delegation' | 'automation';

/**
 * 静态会话缩略图卡三档精确尺寸规格：
 * - `overview`：`184×116px` 纸面 + `28px` 底栏（「所有 Bot」画布每 Bot 最多横排 3 张）
 * - `active`：`220×136px` 纸面 + `30px` 底栏（「一个 Bot」页上半区活跃子会话）
 * - `home`：`292×150px` 纸面 + `30px` 底栏（「一个 Bot」页上半区固定首张主对话卡）
 */
export type SessionThumbnailSize = 'overview' | 'active' | 'home';

/**
 * 静态会话缩略图与 Bot 会话列表共享的最小强类型 ViewModel。
 * 所有字段均直接来源于服务端 `SessionView` 列表投影或内存缓存，零额外网络请求。
 */
export interface SessionThumbnailItem {
  readonly id: string;
  readonly title: string;
  readonly kind: SessionThumbnailKind;
  readonly lastMessagePreview?: string | null;
  /** 可选本地已缓存的最近一条用户输入摘要（仅作纯文本微气泡预览，不触发请求）。 */
  readonly lastUserPromptPreview?: string | null;
  readonly originBotId?: string | null;
  readonly originBotName?: string | null;
  readonly originBotAvatar?: string | null;
  readonly originAutomationName?: string | null;
  readonly modelLabel?: string | null;
  readonly state: SessionThumbnailState;
  readonly pendingQuestionTitle?: string | null;
  /** 可选关联的待处理工作项 ID，用于在会话卡片上直接拉起全局一叠（Deck）。 */
  readonly pendingWorkItemId?: string | null;
  readonly runningActivityLabel?: string | null;
  readonly updatedAt: string;
  readonly archived?: boolean;
}

/** Bot 页「任务」切页的五组状态分区（严格区分已完成与已取消）。 */
export type BotOverviewTaskStatus =
  'needs_you' | 'in_progress' | 'waiting' | 'done' | 'cancelled';

/** Bot 页「任务」切页的状态筛选选项。 */
export type BotOverviewItemStatusFilter = 'all' | BotOverviewTaskStatus;

/** Bot 页「任务」切页的轻量任务行 ViewModel（点击仅回调 `onOpenItem`，绝不直接改状态）。 */
export interface BotOverviewWorkItem {
  readonly id: string;
  readonly title: string;
  readonly status: BotOverviewTaskStatus;
  readonly sessionId?: string | null;
  readonly sessionTitle?: string | null;
  readonly pendingQuestionTitle?: string | null;
  /** 权威等待起点（`waiting_since ?? created_at`），用于一叠队列等最久排最前锁序。 */
  readonly waitingSince?: string | null;
  readonly ownerBotId?: string | null;
  readonly originBotId?: string | null;
  readonly updatedAt: string;
}

/** 单篇 Topic 记忆条目摘要（对应 `memory/<topic>.md`）。 */
export interface BotOverviewMemoryTopic {
  readonly name: string;
  readonly type: 'project' | 'feedback' | 'user' | 'reference';
  readonly description: string;
  readonly maintenance?: 'auto' | 'manual';
  readonly updatedAt?: string;
}

/** Bot 关联项目目录摘要。 */
export interface BotOverviewProjectRef {
  readonly id: string;
  readonly name: string;
  readonly path?: string;
}

/** Bot 可用连接器摘要。 */
export interface BotOverviewConnectorRef {
  readonly id: string;
  readonly name: string;
  readonly connected?: boolean;
}

/** Bot 绑定技能摘要。 */
export interface BotOverviewSkillRef {
  readonly id: string;
  readonly name: string;
}

/** 资料页中点击可钻取/编辑的运行配置区块标识。 */
export type BotOverviewRuntimeSection =
  | 'model'
  | 'reasoning'
  | 'permissions'
  | 'computer'
  | 'projects'
  | 'connectors'
  | 'skills'
  | 'who_can_ask';

/**
 * Bot 页「资料」切页数据模型，严格映射 Ello 真实 `BotView` + `SOUL.md` + `MEMORY.md` 能力面：
 * - `runtime`：模型、思考深度、权限档位、项目目录、连接器/技能、运行主机与谁能找它；
 * - `personalityAndMemory`：`SOUL.md` 入口、`MEMORY.md` 只读索引摘要、单篇记忆列表与手动整理状态；
 * - `controls`：真实 `paused`（启用/暂停）与 `muted`（通知静音）双开关。
 */
export interface BotOverviewAboutData {
  readonly runtime: {
    readonly modelLabel: string;
    readonly harnessLabel?: string | null;
    readonly reasoningEffortLabel?: string | null;
    readonly permissionModeLabel: string;
    readonly computerLabel?: string | null;
    readonly projectDirs: readonly BotOverviewProjectRef[];
    readonly connectors: readonly BotOverviewConnectorRef[];
    readonly skills: readonly BotOverviewSkillRef[];
    readonly whoCanAskLabel?: string | null;
  };
  readonly personalityAndMemory: {
    readonly soulSummary?: string | null;
    readonly soulUpdatedAt?: string | null;
    readonly memoryIndexSummary?: string | null;
    readonly memoryTopics: readonly BotOverviewMemoryTopic[];
    readonly tidyingMemory?: boolean;
    readonly lastTidyAt?: string | null;
  };
  readonly controls: {
    readonly paused: boolean;
    readonly notificationsMuted: boolean;
  };
}

/** Bot 页头部身份资料 ViewModel。 */
export interface BotOverviewProfile {
  readonly id: string;
  /** 界面展示名（组件内仍会自动剥离任何前导 `@`，确保全站零 `@` 前缀）。 */
  readonly name: string;
  readonly role?: string | null;
  readonly avatar?: string | null;
  readonly paused?: boolean;
}

/** Bot 页四切页标识（对应 `/b/:botId?tab=chats|items|memory|about`）。 */
export type BotOverviewTab = 'chats' | 'items' | 'memory' | 'about';

/** Bot 页页面加载状态。 */
export type BotOverviewLoadState = 'ready' | 'loading' | 'error';

/** 会话筛选栏提取出的来源芯片（Bot 委派或自动化来源）。 */
export interface SessionOriginFilterOption {
  readonly kind: 'bot' | 'automation';
  readonly key: string;
  readonly label: string;
  readonly botId?: string | null;
  readonly botAvatar?: string | null;
  readonly count: number;
}
