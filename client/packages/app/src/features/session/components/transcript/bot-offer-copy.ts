import type { BotPermissionMode, HarnessId } from '@/lib/api';
import type { LocalizedText } from '@/lib/i18n';

export const OFFER_HARNESS_NAMES: Record<HarnessId, string> = {
  native: 'Ello Native',
  claude: 'Claude Code',
  codex: 'Codex',
  agy: 'Antigravity',
};

export const OFFER_PERM_LABELS: Record<BotPermissionMode, LocalizedText> = {
  inherit: { zh: '继承默认', en: 'Inherit' },
  ask: { zh: '每次询问', en: 'Ask' },
  accept_edits: { zh: '自动改文件', en: 'Accept edits' },
  smart_auto: { zh: '智能自动', en: 'Smart auto' },
  full_access: { zh: '完全权限', en: 'Full access' },
};

export const BOT_OFFER_COPY = {
  badge: { zh: '新 Bot 提议', en: 'New Bot' },
  pending: { zh: '待确认', en: 'Pending' },
  created: { zh: '已创建', en: 'Created' },
  deleted: { zh: '已删除', en: 'Deleted' },
  dismissed: { zh: '已忽略创建提议', en: 'Offer dismissed' },
  undo: { zh: '撤销', en: 'Undo' },
  soulToggle: { zh: '人设与指令', en: 'Instructions' },
  tools: { zh: '工具', en: 'Tools' },
  connectorsPending: { zh: '待授权连接器', en: 'Authorize connectors' },
  edit: { zh: '编辑…', en: 'Edit…' },
  dismiss: { zh: '忽略', en: 'Dismiss' },
  create: { zh: '创建 Bot', en: 'Create Bot' },
  creating: { zh: '正在创建…', en: 'Creating…' },
  renameAndCreate: { zh: '重命名并创建…', en: 'Rename & create…' },
  openChat: { zh: '打开会话', en: 'Open chat' },
  createdToastPrefix: { zh: '已创建', en: 'Created' },
} as const satisfies Record<string, LocalizedText>;
