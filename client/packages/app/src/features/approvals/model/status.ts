import type { InboxItem, InboxState } from '@/lib/api';

export type ApprovalStatus =
  'pending' | 'resolved' | 'rejected' | 'ignored' | 'expired';

export const STATUS_TEXT: Record<ApprovalStatus, string> = {
  pending: '待审批',
  resolved: '已处理',
  rejected: '已拒绝',
  ignored: '已忽略',
  expired: '已过期',
};

export const UNCERTAIN_TEXT =
  '执行到一半时 Ello 重启了，不确定做完没有，请自己检查。';

export function approvalStatusOf(
  item: Pick<InboxItem, 'state' | 'outcome'>,
): ApprovalStatus {
  if (item.outcome === 'denied') return 'rejected';
  return item.state;
}

export function viaText(item: Pick<InboxItem, 'decided_via'>): string | null {
  if (item.decided_via === 'app') return '在 App 批复';
  if (item.decided_via === 'feishu') return '在飞书批复';
  return item.decided_via ? `经 ${item.decided_via} 批复` : null;
}

export function isSettling(_status: InboxState): boolean {
  return false;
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
