import type { Approval, ApprovalStatus } from '@/lib/api';

/** 状态的人话。 */
export const STATUS_TEXT: Record<ApprovalStatus, string> = {
  pending: '待审批',
  denied: '已拒绝',
  allowed: '已同意，等待执行',
  executing: '执行中',
  executed: '已执行',
  failed: '执行失败',
  uncertain: '结果不确定',
};

/** `uncertain` 要说清楚的那句话。 */
export const UNCERTAIN_TEXT =
  '执行到一半时 Ello 重启了，不确定做完没有，请自己检查。';

/** 从哪里批复的；服务没记录（还没批复）时为 null。 */
export function viaText(
  approval: Pick<Approval, 'decided_via'>,
): string | null {
  if (approval.decided_via === 'app') return '在 App 批复';
  if (approval.decided_via === 'feishu') return '在飞书批复';
  if (approval.decided_via === 'qq') return '在 QQ 批复';
  return approval.decided_via ? `经 ${approval.decided_via} 批复` : null;
}

/** 还在往前走的状态：批复之后、终态之前。 */
export function isSettling(status: ApprovalStatus): boolean {
  return status === 'allowed' || status === 'executing';
}

/** 对话里的 `function_call_output` 的 `metadata.approval_id`；不是被询问的调用时为 null。 */
export function approvalIdOf(metadata: unknown): number | null {
  if (
    typeof metadata !== 'object' ||
    metadata === null ||
    !('approval_id' in metadata)
  )
    return null;
  const id = metadata.approval_id;
  return typeof id === 'number' && Number.isInteger(id) ? id : null;
}
