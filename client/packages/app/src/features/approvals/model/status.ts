import type { InboxItem } from '@/lib/api';
import { pickText, translate, type Locale, type MessageKey } from '@/lib/i18n';
import { channelName } from '@/utils/format';

export type ApprovalStatus =
  | 'pending'
  | 'resolved'
  | 'approved'
  | 'rejected'
  | 'cancelled'
  | 'superseded'
  | 'ignored'
  | 'expired';

const STATUS_KEYS: Record<ApprovalStatus, MessageKey> = {
  pending: 'approval.statusPending',
  resolved: 'approval.statusResolved',
  approved: 'approval.statusApproved',
  rejected: 'approval.statusRejected',
  cancelled: 'approval.statusCancelled',
  superseded: 'approval.statusSuperseded',
  ignored: 'approval.statusIgnored',
  expired: 'approval.statusExpired',
};

/** 审批状态 -> 共用双语词典 key。 */
export function approvalStatusKey(status: ApprovalStatus): MessageKey {
  return STATUS_KEYS[status];
}

/** 审批状态 -> 双语文案。 */
export function approvalStatusText(
  status: ApprovalStatus,
  locale: Locale = 'zh-CN',
): string {
  return translate(locale, STATUS_KEYS[status]);
}

/** 服务在执行中途重启导致结果不确定时的提示文案。 */
export function uncertainText(locale: Locale = 'zh-CN'): string {
  return pickText(locale, {
    zh: '执行到一半时 Ello 重启了，不确定做完没有，请自己检查。',
    en: 'Ello restarted mid-execution; check whether the action completed.',
  });
}

export function approvalStatusOf(
  item: Pick<InboxItem, 'state' | 'outcome'>,
): ApprovalStatus {
  const rawState =
    typeof item.state === 'string' ? item.state.trim().toLowerCase() : '';
  switch (rawState) {
    case 'pending':
      return item.outcome === 'denied' ? 'rejected' : 'pending';
    case 'approved':
      return 'approved';
    case 'resolved':
      return item.outcome === 'denied' ? 'rejected' : 'resolved';
    case 'rejected':
      return 'rejected';
    case 'cancelled':
    case 'canceled':
      return 'cancelled';
    case 'superseded':
      return 'superseded';
    case 'ignored':
      return 'ignored';
    case 'expired':
      return 'expired';
    default:
      // 未知终态绝不静默回退为 pending，统一收敛为只读不可操作态。
      return item.outcome === 'denied' ? 'rejected' : 'ignored';
  }
}

export function viaText(
  item: Pick<InboxItem, 'decided_via'>,
  locale: Locale = 'zh-CN',
): string | null {
  if (!item.decided_via) return null;
  const channel = channelName(item.decided_via, locale);
  if (locale === 'en') {
    return `Decided via ${channel}`;
  }
  if (item.decided_via === 'app') return '在 App 批复';
  if (item.decided_via === 'feishu') return '在飞书批复';
  return `经 ${channel} 批复`;
}

/** 对话里的 `function_call_output` 的 `metadata.approval_id` / `inbox_item_id`；支持 string 或 number。 */
export function approvalIdOf(metadata: unknown): string | null {
  if (typeof metadata !== 'object' || metadata === null) return null;
  if (
    'inbox_item_id' in metadata &&
    typeof metadata.inbox_item_id === 'string'
  ) {
    return metadata.inbox_item_id;
  }
  if ('approval_id' in metadata) {
    const id = metadata.approval_id;
    if (typeof id === 'string' && id.length > 0) return id;
    if (typeof id === 'number' && Number.isInteger(id)) return String(id);
  }
  return null;
}

export function approvalToolOf(item: InboxItem): string {
  const payload = item.payload as Record<string, unknown>;
  return typeof payload.tool === 'string' ? payload.tool : item.kind;
}

export function approvalArgumentsOf(item: InboxItem): string {
  const payload = item.payload as Record<string, unknown>;
  if (typeof payload.command_or_args === 'string') {
    return payload.command_or_args;
  }
  if (typeof payload.arguments === 'string') return payload.arguments;
  if (payload.arguments && typeof payload.arguments === 'object') {
    return JSON.stringify(payload.arguments);
  }
  if (typeof payload.command === 'string') {
    return JSON.stringify({ command: payload.command });
  }
  if (payload.command_or_args !== undefined) {
    return JSON.stringify(payload.command_or_args);
  }
  return '{}';
}
