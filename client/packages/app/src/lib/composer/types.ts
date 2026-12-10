import type {
  Bot,
  HarnessId,
  MessageSegment,
  ReasoningEffort,
  SessionPermissionMode,
} from '@/lib/api';
import type { LocalizedText } from '@/lib/i18n';
import type { Attachment } from '@/store/composer-drafts';

/** 输入区行内原子块类别。 */
export type ComposerTokenKind =
  | 'bot_mention'
  | 'file_mention'
  | 'chat_mention'
  | 'slash_command'
  | 'skill_ref'
  | 'image_ref';

/** Skill 来源标识（对齐 OpenAPI `SkillSourceKind`）。 */
export type SkillSource = 'project' | 'personal' | 'bot' | 'plugin' | 'builtin';

/** 斜杠命令来源。 */
export type SlashCommandSource = 'builtin' | 'provider' | 'skill_mirror';

/** 四档权限枚举（直接对齐 `SessionPermissionMode`）。 */
export type ComposerPermissionMode = SessionPermissionMode;

/** 运行中追问投递模式：插队转向或排队等候。 */
export type FollowUpDeliveryMode = 'steer' | 'queue';

/** 群聊消息默认回复路由策略（预留 BE-Wave 3 真后端群聊路由契约）。 */
export type GroupReplyPolicy =
  { kind: 'bot'; botId: string } | { kind: 'all' } | { kind: 'mentioned_only' };

/** 群聊模式 Composer Replies 选择器配置。 */
export interface ComposerGroupRepliesConfig {
  members: readonly Bot[];
  value: GroupReplyPolicy;
  onChange: (next: GroupReplyPolicy) => void;
  /** 仅用于 Storybook/测试默认展开选单。 */
  defaultOpen?: boolean;
}

/** 能力驱动思考强度枚举（含 Claude Ultracode）。 */
export type CapabilityEffortLevel = ReasoningEffort | 'ultracode';

/** ProseMirror 行内原子节点属性。 */
export interface ComposerTokenAttrs {
  kind: ComposerTokenKind;
  id: string;
  label: string;
  handle?: string;
  botId?: string;
  path?: string;
  sessionId?: string;
  title?: string;
  command?: string;
  commandSource?: 'builtin' | 'provider';
  skillId?: string;
  skillName?: string;
  skillSource?: SkillSource;
  /** 图片引用原子块绑定的稳定附件 ID（序号由活图列表实时派生，不落盘进文档事务）。 */
  attachmentId?: string;
}

/** 提交至后端的有序结构化消息片段。 */
export type ComposerSegment =
  | { type: 'text'; text: string }
  | {
      type: 'bot_mention';
      bot_id: string;
      handle: string;
      /** 可选精确路由目标会话 ID（仅用户通过 `Chats ▸` 显式选定某具体会话时填充）。 */
      session_id?: string;
      /** 可选目标会话展示名（用于芯片内克制的次级标签与 tooltip）。 */
      session_title?: string;
    }
  | { type: 'file_mention'; path: string; label: string }
  | {
      type: 'chat_mention';
      session_id: string;
      bot_id: string;
      title: string;
    }
  | {
      type: 'slash_command';
      command: string;
      source: 'builtin' | 'provider';
    }
  | {
      type: 'skill_ref';
      skill_id: string;
      name: string;
      source: SkillSource;
    }
  | {
      type: 'image_ref';
      index: number;
      attachment_id: string;
    };

/** 序列化后的完整输入内容：结构化保序片段 + 纯文本回退表示。 */
export interface SerializedComposerMessage {
  segments: readonly ComposerSegment[];
  plainText: string;
  mentionedBotIds: readonly string[];
  hasContent: boolean;
}

/** 供 `$` 独立触发与 `/skill:` 镜像使用的技能条目（后端实体纯 `string`，零 `LocalizedText`）。 */
export interface ComposerSkill {
  id: string;
  name: string;
  summary: string;
  description: string;
  source: SkillSource;
  sourcePath?: string;
}

/** 供 `/` 触发使用的命令条目（内置 + Harness 动态水合 + Skill 镜像）。 */
export interface ComposerSlashCommand {
  id: string;
  command: string;
  description: string;
  source: SlashCommandSource;
  skill?: ComposerSkill;
}

/** 供 `@bot > Chats` 二级钻取使用的会话引用项。 */
export interface ComposerChatRef {
  sessionId: string;
  botId: string;
  title: string;
  branch?: string;
  updatedLabel?: string;
}

/** 双触发器种类（C15 彻底移除 `$`，仅保留 `@` 与 `/`）。 */
export type ComposerTriggerKind = 'mention' | 'slash';

/** 光标前识别到的触发器区间（基于 ProseMirror 文档偏移）。 */
export interface ComposerTriggerMatch {
  kind: ComposerTriggerKind;
  from: number;
  to: number;
  query: string;
  /** 仅 `kind === 'slash'` 时有意义：整篇文档 `/` 之前无任何非空白文本或原子块时为 `true`。 */
  isDocumentStart?: boolean;
}

/** 补全弹窗候选项。 */
export type ComposerSuggestItem =
  | {
      kind: 'bot';
      id: string;
      bot: Bot;
      chats: readonly ComposerChatRef[];
    }
  | { kind: 'file'; id: string; path: string }
  | { kind: 'chat'; id: string; chat: ComposerChatRef }
  | { kind: 'skill'; id: string; skill: ComposerSkill }
  | { kind: 'command'; id: string; command: ComposerSlashCommand };

/** 运行中排队待发送的追问条目。 */
export interface QueuedComposerItem {
  id: string;
  segments: readonly ComposerSegment[];
  plainText: string;
  attachments: readonly Attachment[];
  deliveryMode: FollowUpDeliveryMode;
  createdAt: number;
}

/** 模型与思考强度选择结果（供新会话首条消息透传与 ModelPickerPopover 共享）。 */
export interface ComposerModelSelection {
  model: string;
  effort: ReasoningEffort;
  fast: boolean;
  ultracode?: boolean;
  engine?: HarnessId;
}

/** 提交消息时附带的结构化元信息。 */
export interface ComposerSubmitMeta {
  segments: readonly ComposerSegment[];
  apiSegments?: MessageSegment[];
  mentionedBotIds: readonly string[];
  deliveryMode?: FollowUpDeliveryMode;
  permissionMode: ComposerPermissionMode;
  modelOverride?: ComposerModelSelection;
  projectId?: string | null;
  worktreeId?: string | null;
}

/** 单模型能力声明（驱动三列模型选择器右栏，数据全部来自 `GET /v1/harnesses`）。 */
export interface ModelCapabilitySchema {
  id: string;
  name: string;
  harness: HarnessId;
  routingGroup?: string;
  contextWindow: number;
  effort_levels: readonly CapabilityEffortLevel[];
  defaultEffort?: ReasoningEffort;
  fast: boolean;
  ultracode: boolean;
  available: boolean;
  unavailableReason?: string;
  fallback_model?: string;
}

/** Harness 能力与 CLI 状态声明（数据全部来自 `GET /v1/harnesses`）。 */
export interface HarnessCapabilitySchema {
  id: HarnessId;
  label: LocalizedText;
  short: string;
  version: string;
  installed: boolean;
  healthy: boolean;
  supportsSmartAuto: boolean;
  cli_upgrade_hint?: {
    latestVersion: string;
    command: string;
  };
  models: readonly ModelCapabilitySchema[];
}
