import type { BotTemplateKey } from '../model/bot-templates';

import type { BotPermissionMode, HarnessId, ReasoningEffort } from '@/lib/api';
import type { LocalizedText } from '@/lib/i18n';

/** `NewBotDialog` 内部可展开的浮层标识（同一时刻最多展开一个）。 */
export type NewBotPopoverId =
  | 'templates'
  | 'avatar'
  | 'engine'
  | 'perm'
  | 'folder'
  | 'projects'
  | 'connectors';

/** 4 档思考强度分段器选项（一键直点，零下拉框）。 */
export type SegmentedEffortId = 'low' | 'medium' | 'high' | 'max';

export const NEW_BOT_EFFORT_OPTIONS: readonly {
  id: SegmentedEffortId;
  label: LocalizedText;
}[] = [
  { id: 'low', label: { zh: '低', en: 'Low' } },
  { id: 'medium', label: { zh: '中', en: 'Med' } },
  { id: 'high', label: { zh: '高', en: 'High' } },
  { id: 'max', label: { zh: '极高', en: 'Max' } },
];

/** 5 级执行权限单行选项（零第二行灰色解释文字）。 */
export const NEW_BOT_PERM_OPTIONS: readonly {
  id: BotPermissionMode;
  label: LocalizedText;
}[] = [
  {
    id: 'inherit',
    label: { zh: '继承全局默认权限', en: 'Inherit global default' },
  },
  { id: 'ask', label: { zh: '每次询问', en: 'Ask' } },
  { id: 'accept_edits', label: { zh: '自动改文件', en: 'Accept edits' } },
  { id: 'smart_auto', label: { zh: '智能自动', en: 'Smart auto' } },
  { id: 'full_access', label: { zh: '完全权限', en: 'Full access' } },
];

export const NEW_BOT_HARNESS_NAMES: Record<HarnessId, string> = {
  native: 'Ello Native',
  claude: 'Claude Code',
  codex: 'Codex',
  agy: 'Antigravity',
};

export const NEW_BOT_HARNESS_SHORT: Record<HarnessId, string> = {
  native: 'Native',
  claude: 'Claude',
  codex: 'Codex',
  agy: 'AGY',
};

/** 模板默认头像预设。 */
export const NEW_BOT_TEMPLATE_AVATARS: Record<BotTemplateKey, string> = {
  blank: 'preset:robot',
  dev: 'preset:panda',
  brief: 'preset:owl',
  research: 'preset:fox',
  qa: 'preset:shiba',
};

/** 模板显示名（内聚中英文，避免修改全局 `messages.ts` 产生并行冲突）。 */
export const NEW_BOT_TEMPLATE_LABELS: Record<BotTemplateKey, LocalizedText> = {
  blank: { zh: '空白 Bot', en: 'Start blank' },
  dev: { zh: '代码开发', en: 'Code Dev' },
  brief: { zh: '每日简报', en: 'Daily Brief' },
  research: { zh: '深度调研', en: 'Deep Research' },
  qa: { zh: '质量巡检', en: 'QA Patrol' },
};

/** 将后端扩展思考档位归一化至 4 档分段器显示值。 */
export function normalizeSegmentedEffort(
  effort: ReasoningEffort | undefined,
): SegmentedEffortId {
  switch (effort) {
    case 'none':
    case 'minimal':
    case 'low':
      return 'low';
    case 'high':
      return 'high';
    case 'xhigh':
    case 'max':
    case 'ultra':
      return 'max';
    default:
      return 'medium';
  }
}

export const NEW_BOT_COPY = {
  title: { zh: '新建 Bot', en: 'New Bot' },
  close: { zh: '关闭', en: 'Close' },
  fromTemplate: { zh: '从模板开始', en: 'Templates' },
  changeAvatar: { zh: '更换头像', en: 'Change avatar' },
  avatarPresets: { zh: '预设头像', en: 'Presets' },
  shuffle: { zh: '随机', en: 'Shuffle' },
  uploadAvatar: { zh: '上传本地图片', en: 'Upload image' },
  avatarTooLarge: {
    zh: '头像文件不能超过 2 MB',
    en: 'Avatar image must be 2 MB or smaller',
  },
  avatarUnsupportedType: {
    zh: '仅支持 PNG、JPEG、WebP 或 GIF 位图头像',
    en: 'Only PNG, JPEG, WebP, or GIF avatar images are supported',
  },
  nameLabel: { zh: '名称', en: 'Name' },
  namePlaceholder: {
    zh: '输入 Bot 名称，例如 代码架构师',
    en: 'Bot name, e.g. Code Architect',
  },
  roleLabel: { zh: '一句话职责', en: 'Role' },
  rolePlaceholder: {
    zh: '一句话职责（可选），例如 代码开发与评审',
    en: 'Short role (optional), e.g. Codes and reviews PRs',
  },
  soulLabel: { zh: '人设与指令', en: 'Instructions' },
  soulPlaceholder: {
    zh: '告诉它你是谁、它擅长什么、做事原则与边界…',
    en: 'Describe who it is, what it does best, and how it should work with you…',
  },
  keyModel: { zh: '模型', en: 'Model' },
  keyEffort: { zh: '思考强度', en: 'Reasoning' },
  keyPerm: { zh: '执行权限', en: 'Permission' },
  keyFolder: { zh: '所属分组', en: 'Folder' },
  folderUngrouped: { zh: '未分组', en: 'Ungrouped' },
  noFolders: { zh: '暂无分组', en: 'No folders yet' },
  keyScope: { zh: '能力范围', en: 'Scope' },
  modelDefault: { zh: '默认模型', en: 'Default model' },
  modelSearchPlaceholder: { zh: '搜索模型…', en: 'Search models…' },
  modelEmpty: { zh: '无匹配模型', en: 'No matching models' },
  fastMode: { zh: '快速模式', en: 'Fast mode' },
  fastBadge: { zh: '快速', en: 'Fast' },
  projects: { zh: '关联项目', en: 'Projects' },
  noProjects: { zh: '暂无项目', en: 'No projects' },
  connectors: { zh: '连接器', en: 'Connectors' },
  cancel: { zh: '取消', en: 'Cancel' },
  create: { zh: '创建 Bot', en: 'Create Bot' },
  creating: { zh: '正在创建…', en: 'Creating…' },
  createdPrefix: { zh: '已创建', en: 'Created' },
  errEmpty: { zh: '请填写名称', en: 'Enter a bot name' },
  errTaken: { zh: '这个名称已被使用', en: 'This name is already taken' },
} as const satisfies Record<string, LocalizedText>;

/** 格式化「来自 {proposer} 的创建提议」底栏来源提示。 */
export function formatOfferOrigin(proposer: string): LocalizedText {
  return {
    zh: `来自 ${proposer} 的创建提议`,
    en: `Proposed by ${proposer}`,
  };
}
