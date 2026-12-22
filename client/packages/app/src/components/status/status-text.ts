import { pickText, type Locale, type LocalizedText } from '@/lib/i18n';

/** 会话的运行状态：空闲、待处理、运行中、上次运行失败、上次运行被打断。 */
export type RunStatus =
  'idle' | 'needs_you' | 'running' | 'failed' | 'interrupted';

/** 头像右下角同心状态角标（或 xs/sm 同行点）语义态。 */
export type AvatarBadgeStatus = 'none' | 'needs_you' | 'running' | 'failed';

/** Bot Item 六态（用于 C20 ItemChip / C26 Items & ItemDetail / C27 Mission Control）。 */
export type BotItemStatus =
  'planned' | 'needs_you' | 'in_progress' | 'waiting' | 'done' | 'canceled';

const RUN_STATUS_LABELS: Record<RunStatus, LocalizedText> = {
  idle: { zh: '', en: '' },
  needs_you: { zh: '待处理', en: 'Needs you' },
  running: { zh: '运行中', en: 'Running' },
  failed: { zh: '上次运行失败', en: 'Last run failed' },
  interrupted: { zh: '上次运行被打断', en: 'Last run interrupted' },
};

const AVATAR_BADGE_LABELS: Record<AvatarBadgeStatus, LocalizedText> = {
  none: { zh: '', en: '' },
  needs_you: { zh: '待处理', en: 'Needs you' },
  running: { zh: '运行中', en: 'Running' },
  failed: { zh: '执行失败', en: 'Failed' },
};

/** 按当前语言获取会话运行状态文案。 */
export function runStatusText(
  status: RunStatus,
  locale: Locale = 'zh-CN',
): string {
  return pickText(locale, RUN_STATUS_LABELS[status]);
}

/** 按当前语言获取头像状态角标文案。 */
export function avatarBadgeText(
  status: AvatarBadgeStatus,
  locale: Locale = 'zh-CN',
): string {
  return pickText(locale, AVATAR_BADGE_LABELS[status]);
}

export const STATUS_TEXT: Record<RunStatus, string> = {
  idle: RUN_STATUS_LABELS.idle.zh,
  needs_you: RUN_STATUS_LABELS.needs_you.zh,
  running: RUN_STATUS_LABELS.running.zh,
  failed: RUN_STATUS_LABELS.failed.zh,
  interrupted: RUN_STATUS_LABELS.interrupted.zh,
};

export const AVATAR_BADGE_TEXT: Record<AvatarBadgeStatus, string> = {
  none: AVATAR_BADGE_LABELS.none.zh,
  needs_you: AVATAR_BADGE_LABELS.needs_you.zh,
  running: AVATAR_BADGE_LABELS.running.zh,
  failed: AVATAR_BADGE_LABELS.failed.zh,
};

export const BOT_ITEM_STATUS_TEXT: Record<BotItemStatus, string> = {
  planned: 'Planned',
  needs_you: 'Needs you',
  in_progress: 'In progress',
  waiting: 'Waiting',
  done: 'Done',
  canceled: 'Canceled',
};

/** 超过 99 统一显示为 `99+`，防止角标与侧栏撑破。 */
export function formatUnreadCount(count: number): string {
  if (!Number.isFinite(count) || count <= 0) return '';
  if (count > 99) return '99+';
  return String(Math.floor(count));
}
