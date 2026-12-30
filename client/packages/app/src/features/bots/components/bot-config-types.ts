import type { MemoryCandidateData } from '@/features/approvals';
import type { LocalizedText } from '@/lib/i18n';

/** Bot 配置分区标识（配置页 4 个纵向分组与人设/记忆深链键）。 */
export type BotConfigSectionId =
  'general' | 'engine' | 'permissions' | 'connectors' | 'soul' | 'memory';

/** Bot 配置工作区顶层视图模式：`config`（配置视图）或 `memory`（记忆与技能视图）。 */
export type BotConfigWorkspaceView = 'config' | 'memory';

/** 单层 Bot 档案页分段导航标识（`概览与人设 | 记忆与技能 | 权限与绑定`）。 */
export type BotProfileTabId = 'overview' | 'memory' | 'permissions';

/** 顶栏分段标识（支持单层 3 分段与兼容旧路由参数）。 */
export type BotConfigHeaderTabId =
  BotProfileTabId | 'chats' | 'items' | 'config';

/** 人设与记忆统一文件清单中的选中条目键。 */
export type BotConfigMemoryItemKey =
  'soul' | 'index' | `topic:${string}` | `project:${string}`;

/**
 * 本 Bot 支持授权的连接器类型（Owner 拍板硬约束：仅实现 `github` 与 `feishu`，
 * 严禁出现 Slack / Telegram / QQ / Webhook 或未落库 MCP 占位项）。
 */
export type BotConfigConnectorKind = 'github' | 'feishu';

/** 连接器实时状态（对齐 OpenAPI `ConnectorView.connection_state`）。 */
export type BotConfigConnectionState =
  'connected' | 'connecting' | 'disconnected' | 'error';

/**
 * 权限模式（对齐 OpenAPI `BotPermissionMode`）：
 * UI 展示 3 档结构化单选块（`ask` / `accept_edits` / `full_access`），
 * 对扩展枚举值 `inherit` / `smart_auto` 做无损只读展示。
 */
export type BotConfigPermissionMode =
  'ask' | 'accept_edits' | 'full_access' | 'inherit' | 'smart_auto';

/** 主界面 3 档可选权限模式。 */
export type BotConfigPrimaryPermissionMode =
  'ask' | 'accept_edits' | 'full_access';

/** 谁能调用策略（对齐 OpenAPI `WhoCanAskMode`）。 */
export type BotConfigWhoCanAsk =
  'owner_only' | 'whitelist' | 'any_connector_peer';

/** 推理深度档位（对齐 OpenAPI `ReasoningEffortLevel`）。 */
export type BotConfigEffortLevel =
  'none' | 'minimal' | 'low' | 'medium' | 'high' | 'xhigh' | 'max' | 'ultra';

/** 推理深度分段条 5 档标准刻度。 */
export type BotConfigEffortStop = 'none' | 'low' | 'medium' | 'high' | 'xhigh';

/** 工作目录权限角色（对齐 OpenAPI `BotProjectGrant.access_role`）。 */
export type BotConfigProjectAccessRole = 'member' | 'readonly';

/** 技能来源枚举（对齐 OpenAPI `SkillSource`）。 */
export type BotConfigSkillSource =
  'builtin' | 'project' | 'personal' | 'bot' | 'plugin';

/** 技能库折叠分组来源标识（官方内建 / 工作区 / 个人 / 插件 / 专属）。 */
export type BotConfigSkillGroupId =
  'builtin' | 'workspace' | 'personal' | 'plugin' | 'bot';

/** 技能栏来源筛选选项。 */
export type BotConfigSkillSourceFilter =
  'all' | 'project' | 'personal' | 'builtin';

/** 最近一次记忆整理回执摘要（用于顶部可撤销提示条）。 */
export interface BotConfigTidyReceipt {
  readonly runId: string;
  readonly addedCount: number;
  readonly updatedCount: number;
  readonly deletedCount: number;
  readonly skippedCount: number;
  readonly sessionsScanned: number;
}

/** 记忆库顶部三视图切换标识。 */
export type BotConfigMemoryTab = 'index' | 'topics' | 'project';

/** `SOUL.md` 阅读/编辑模式。 */
export type BotConfigDocMode = 'preview' | 'source';

/** 主题笔记阅读/编辑模式。 */
export type BotConfigTopicMode = 'preview' | 'edit';

/** Bot 通知事件偏好（对齐 OpenAPI `BotNotifyPrefs`）。 */
export interface BotConfigNotifyPrefs {
  readonly ask: boolean;
  readonly done: boolean;
  readonly fail: boolean;
}

/** 品牌图标类型（覆盖内置 + 扩展 Harness、主流模型供应商与 GitHub/飞书连接器）。 */
export type BotConfigBrandIconKind =
  | 'claude'
  | 'agy'
  | 'codex'
  | 'opencode'
  | 'native'
  | 'gemini-cli'
  | 'cursor-cli'
  | 'cline'
  | 'aider'
  | 'kimi'
  | 'zhipu'
  | 'deepseek'
  | 'qwen'
  | 'minimax'
  | 'github'
  | 'feishu';

/** 执行引擎候选项（对齐 OpenAPI `HarnessProbeResultView`，支持扩展至 10–15+ Harness）。 */
export interface BotConfigHarnessOption {
  readonly id: string;
  readonly name: string;
  readonly installed: boolean;
  readonly healthy: boolean;
  readonly cliVersion?: string | null;
  readonly builtIn?: boolean;
  readonly modelCount?: number;
  readonly iconKind?: BotConfigBrandIconKind;
}

/** 模型候选项（对齐 OpenAPI `ModelCapabilitySchemaView`，支撑 38+ 多供应商长 ID）。 */
export interface BotConfigModelOption {
  readonly id: string;
  readonly displayName?: string;
  readonly provider: string;
  readonly providerShort: string;
  readonly iconKind: BotConfigBrandIconKind;
  readonly contextWindowLabel: string;
  readonly recent?: boolean;
  readonly fast?: boolean;
  readonly effortLevels: readonly BotConfigEffortStop[];
  /** 限定可用执行引擎 ID 列表；省略或为空表示全局可见。 */
  readonly harnessIds?: readonly string[];
}

/** Bot 分组选项（对齐 OpenAPI `BotFolderView`）。 */
export interface BotConfigFolderOption {
  readonly id: string;
  readonly name: string | LocalizedText;
}

/** 工作目录授权条目（对齐 OpenAPI `BotProjectGrant` + `ProjectView.root_path`）。 */
export interface BotConfigProjectItem {
  readonly id: string;
  readonly name: string;
  readonly rootPath: string;
  readonly linked: boolean;
  readonly accessRole: BotConfigProjectAccessRole;
}

/** 本 Bot 连接器授权条目（对齐 OpenAPI `ConnectorView`，严格仅限 GitHub / 飞书）。 */
export interface BotConfigConnectorItem {
  readonly id: string;
  readonly kind: BotConfigConnectorKind;
  readonly name: string | LocalizedText;
  readonly connectionState: BotConfigConnectionState;
  readonly transportSummary: string | LocalizedText;
  readonly allowed: boolean;
}

/** 装配技能条目（对齐 OpenAPI `SkillDescriptorView` + `BotView.allowed_skills`）。 */
export interface BotConfigSkillItem {
  readonly id: string;
  readonly name: string;
  readonly slashCommand: string;
  readonly source: BotConfigSkillSource;
  readonly enabled: boolean;
}

/** `MEMORY.md` 单行只读派生索引条目。 */
export interface BotConfigMemoryFact {
  readonly id: string;
  readonly date: string;
  readonly text: string | LocalizedText;
  readonly source: string | LocalizedText;
  /** 若该行源自真实专题链接 `[slug](slug.md)`，记录专题名以触发真实归档/恢复。 */
  readonly topicSlug?: string;
}

/** 记忆专题状态（对齐后端 `status` 字段）。 */
export type BotConfigTopicStatus = 'active' | 'archived' | 'superseded';

/** `memory/<slug>` 主题笔记条目。 */
export interface BotConfigTopicNote {
  readonly slug: string;
  readonly category: string | LocalizedText;
  readonly lines?: number;
  readonly updatedAt: string | LocalizedText;
  readonly locked: boolean;
  readonly status?: BotConfigTopicStatus;
  readonly supersededBy?: string | null;
  readonly source?: string;
  readonly codeRefs?: readonly string[];
  readonly content: string | LocalizedText;
}

/** 项目共享记忆条目（`member` 授权可新建/编辑/归档，`readonly` 授权只读）。 */
export interface BotConfigProjectMemory {
  readonly projectId?: string;
  readonly project: string;
  readonly slug: string;
  readonly updatedAt: string | LocalizedText;
  readonly lines?: number;
  readonly writable?: boolean;
  readonly status?: BotConfigTopicStatus;
  readonly source?: string;
  readonly content: string | LocalizedText;
}

/** 删除 Bot 时未完成任务的移交目标选项。 */
export interface BotConfigTransferOption {
  readonly id: string;
  readonly label: string | LocalizedText;
}

/** Bot 核心配置快照（100% 映射 OpenAPI `BotView` 真实字段）。 */
export interface BotConfigProfile {
  readonly id: string;
  readonly name: string;
  readonly role: string;
  readonly avatarRef?: string | null;
  readonly folderId: string | null;
  readonly paused: boolean;
  readonly muted: boolean;
  readonly notifyPrefs: BotConfigNotifyPrefs;
  readonly defaultHarnessId: string;
  readonly defaultModel: string;
  readonly defaultEffort: BotConfigEffortLevel;
  readonly defaultFast: boolean;
  readonly fallbackModel: string | null;
  readonly defaultPermissionMode: BotConfigPermissionMode;
  readonly whoCanAsk: BotConfigWhoCanAsk;
  readonly chatsCount?: number;
  readonly itemsCount?: number;
}

/** `UpdateBotRequest` 对应局部更新补丁。 */
export type BotConfigProfilePatch = Partial<Omit<BotConfigProfile, 'id'>>;

/** 主组件属性契约。 */
export interface BotConfigViewProps {
  readonly profile: BotConfigProfile;
  readonly folders: readonly BotConfigFolderOption[];
  readonly harnesses: readonly BotConfigHarnessOption[];
  readonly models: readonly BotConfigModelOption[];
  readonly projects: readonly BotConfigProjectItem[];
  readonly connectors: readonly BotConfigConnectorItem[];
  readonly skills: readonly BotConfigSkillItem[];
  readonly soulContent: string;
  readonly memoryFacts: readonly BotConfigMemoryFact[];
  readonly memoryLastTidiedLabel?: string | LocalizedText;
  readonly memoryTidyReceipt?: BotConfigTidyReceipt | null;
  readonly memoryCandidates?: readonly MemoryCandidateData[];
  readonly topicNotes: readonly BotConfigTopicNote[];
  readonly projectMemories: readonly BotConfigProjectMemory[];
  readonly transferTargets?: readonly BotConfigTransferOption[];

  /** 当前工作区模式：`config`（单栏 4 组配置）或 `memory`（2 栏人设与记忆）；未传时按 `section` 自动推导。 */
  readonly view?: BotConfigWorkspaceView;
  /** 可选锚点/深链分区标识（用于配置页锚点定位或兼容按分区指定视图）。 */
  readonly section?: BotConfigSectionId;
  readonly defaultSection?: BotConfigSectionId;
  readonly onSectionChange?: (section: BotConfigSectionId) => void;
  /** 人设与记忆视图下的初始选中文件键（`soul` / `index` / `topic:<slug>` / `project:<project>/<slug>`）。 */
  readonly initialMemoryItem?: BotConfigMemoryItemKey;

  /** 顶栏 4 Tab（默认高亮 `'config'`）。 */
  readonly activeHeaderTab?: BotConfigHeaderTabId;
  readonly onHeaderTabChange?: (tab: BotConfigHeaderTabId) => void;
  /** 当外层路由已绘制 Bot 页头时可隐藏内置页头。 */
  readonly hideHeader?: boolean;

  /** Storybook/测试初始展开态控制。 */
  readonly initialHarnessPickerOpen?: boolean;
  readonly initialModelPickerOpen?: boolean;
  readonly initialDeleteConfirmOpen?: boolean;
  readonly initialSoulMode?: BotConfigDocMode;
  readonly initialMemoryTab?: BotConfigMemoryTab;

  /** 业务写入与交互回调（支持同步控制态与异步 Promise 回执，异步失败时不误闪已保存）。 */
  readonly onUpdateProfile?: (
    patch: BotConfigProfilePatch,
  ) => void | Promise<void>;
  readonly onUploadAvatar?: (file?: File) => void;
  readonly onDeleteBot?: (transferTargetId: string) => void | Promise<void>;
  readonly onToggleProjectGrant?: (
    projectId: string,
    linked: boolean,
  ) => void | Promise<void>;
  readonly onChangeProjectAccessRole?: (
    projectId: string,
    role: BotConfigProjectAccessRole,
  ) => void | Promise<void>;
  readonly onToggleConnectorAcl?: (
    connectorId: string,
    allowed: boolean,
  ) => void | Promise<void>;
  readonly onOpenGlobalConnectors?: () => void;
  readonly onToggleSkill?: (
    skillId: string,
    enabled: boolean,
  ) => void | Promise<void>;
  readonly onSaveSoul?: (nextContent: string) => void | Promise<void>;
  readonly onForgetMemoryFact?: (factId: string) => void | Promise<void>;
  readonly onRestoreMemoryFact?: (
    fact: BotConfigMemoryFact,
    index: number,
  ) => void | Promise<void>;
  readonly onTidyMemory?: () => void | Promise<void>;
  readonly onUndoTidyMemory?: (runId: string) => void | Promise<void>;
  readonly onRebuildMemory?: () => void | Promise<void>;
  readonly onCreateTopicNote?: () => void;
  readonly onSaveTopicNote?: (
    slug: string,
    nextContent: string,
  ) => void | Promise<void>;
  readonly onArchiveTopicNote?: (slug: string) => void | Promise<void>;
  readonly onRestoreTopicNote?: (slug: string) => void | Promise<void>;
  readonly onDeleteTopicNote?: (slug: string) => void | Promise<void>;
  readonly onToggleTopicLock?: (
    slug: string,
    locked: boolean,
  ) => void | Promise<void>;
  readonly onSaveProjectMemory?: (
    projectId: string,
    slug: string,
    nextContent: string,
  ) => void | Promise<void>;
  readonly onArchiveProjectMemory?: (
    projectId: string,
    slug: string,
  ) => void | Promise<void>;

  readonly className?: string;
}
