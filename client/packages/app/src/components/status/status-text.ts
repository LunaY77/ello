/** 会话的运行状态：空闲、待处理、运行中、上次运行失败、上次运行被打断。 */
export type RunStatus =
  'idle' | 'needs_you' | 'running' | 'failed' | 'interrupted';

/** 头像右下角同心状态角标（或 xs/sm 同行点）语义态。 */
export type AvatarBadgeStatus = 'none' | 'needs_you' | 'running' | 'failed';

/** Bot Item 六态（用于 C20 ItemChip / C26 Items & ItemDetail / C27 Mission Control）。 */
export type BotItemStatus =
  'planned' | 'needs_you' | 'in_progress' | 'waiting' | 'done' | 'canceled';

export const STATUS_TEXT: Record<RunStatus, string> = {
  idle: '',
  needs_you: '待处理',
  running: '运行中',
  failed: '上次运行失败',
  interrupted: '上次运行被打断',
};

export const AVATAR_BADGE_TEXT: Record<AvatarBadgeStatus, string> = {
  none: '',
  needs_you: '待处理',
  running: '运行中',
  failed: '执行失败',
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
