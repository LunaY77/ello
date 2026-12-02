import type { HarnessId, ReasoningEffort, WorkbenchBot } from '@/lib/api';
import type { LocalizedText } from '@/lib/i18n';
import type { Attachment } from '@/store/types';

/** 输入区行内原子块类别。 */
export type ComposerTokenKind =
  | 'bot_mention'
  | 'file_mention'
  | 'chat_mention'
  | 'slash_command'
  | 'skill_ref';

/** Skill 来源标识。 */
export type SkillSource = 'project' | 'personal' | 'bot' | 'plugin';

/** 斜杠命令来源。 */
export type SlashCommandSource = 'builtin' | 'provider' | 'skill_mirror';

/** 四档权限枚举（对齐冻结 D1 / A1 契约）。 */
export type ComposerPermissionMode =
  'ask' | 'accept_edits' | 'smart_auto' | 'full_access';

/** 运行中追问投递模式：插队转向或排队等候。 */
export type FollowUpDeliveryMode = 'steer' | 'queue';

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
    };

/** 序列化后的完整输入内容：结构化保序片段 + 纯文本回退表示。 */
export interface SerializedComposerMessage {
  segments: readonly ComposerSegment[];
  plainText: string;
  mentionedBotIds: readonly string[];
  hasContent: boolean;
}

/** 供 `$` 独立触发与 `/skill:` 镜像使用的技能条目。 */
export interface ComposerSkill {
  id: string;
  name: string;
  summary: LocalizedText;
  description: LocalizedText;
  source: SkillSource;
  sourcePath?: string;
}

/** 供 `/` 触发使用的命令条目（内置 + Harness 动态水合 + Skill 镜像）。 */
export interface ComposerSlashCommand {
  id: string;
  command: string;
  description: LocalizedText;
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

/** 三触发器种类。 */
export type ComposerTriggerKind = 'mention' | 'skill' | 'slash';

/** 光标前识别到的触发器区间（基于 ProseMirror 文档偏移）。 */
export interface ComposerTriggerMatch {
  kind: ComposerTriggerKind;
  from: number;
  to: number;
  query: string;
}

/** 补全弹窗候选项。 */
export type ComposerSuggestItem =
  | {
      kind: 'bot';
      id: string;
      bot: WorkbenchBot;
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

/** 提交消息时附带的结构化元信息。 */
export interface ComposerSubmitMeta {
  segments: readonly ComposerSegment[];
  mentionedBotIds: readonly string[];
  deliveryMode?: FollowUpDeliveryMode;
  permissionMode: ComposerPermissionMode;
}

/** 单模型能力声明（驱动三列模型选择器右栏）。 */
export interface ModelCapabilitySchema {
  id: string;
  name: string;
  harness: HarnessId;
  routingGroup?: string;
  contextWindow: number;
  effort_levels: readonly CapabilityEffortLevel[];
  /** 该模型未显式调整时的默认思考强度。 */
  defaultEffort?: ReasoningEffort;
  fast: boolean;
  ultracode: boolean;
  available: boolean;
  unavailableReason?: LocalizedText;
  fallback_model?: string;
}

/** Harness 能力与 CLI 状态声明。 */
export interface HarnessCapabilitySchema {
  id: HarnessId;
  label: LocalizedText;
  short: string;
  version: string;
  supportsSmartAuto: boolean;
  cli_upgrade_hint?: {
    latestVersion: string;
    command: string;
  };
  models: readonly ModelCapabilitySchema[];
}
