import type { Step } from './step-types';

import { approvalIdOf } from '@/features/approvals';
import type { InboxItem, InboxKind } from '@/lib/api';

/**
 * 需要在对话流底部就地挂载决策卡片的实时 `/v1/inbox` 待审批类型。
 * 忽略 `fail` / `memory_candidate` / `browser_handoff` 等非内联决策卡项，
 * 以及已被 `ToolRound` / `ProcessTrace` / `DelegationCard` 渲染过的审批。
 */
const LIVE_DECISION_INBOX_KINDS: ReadonlySet<InboxKind> = new Set<InboxKind>([
  'cmd',
  'browser_write',
  'computer_foreground',
  'choice',
]);

/** 收集当前对话步骤中已由 `ToolRound` / `ProcessTrace` / `DelegationCard` 渲染过的审批 ID，防止重复挂载。 */
export function collectRenderedApprovalIds(
  steps: readonly Step[],
): Set<string> {
  const ids = new Set<string>();
  for (const step of steps) {
    if (step.kind === 'tools') {
      for (const call of step.calls) {
        const approvalId = approvalIdOf(call.metadata);
        if (approvalId) ids.add(approvalId);
      }
    } else if (step.kind === 'delegation') {
      for (const round of step.rounds) {
        if (round.approval?.id) ids.add(round.approval.id);
      }
    } else if (
      step.kind === 'delegation.more' ||
      step.kind === 'delegation.cancel'
    ) {
      if (step.approval?.id) ids.add(step.approval.id);
    }
  }
  return ids;
}

/** 选出属于当前会话且尚未在消息流中出现的实时 pending 审批项（按原顺序去重）。 */
export function selectUnrenderedSessionApprovals(
  pendingItems: readonly InboxItem[],
  sessionId: string,
  renderedIds: ReadonlySet<string>,
): InboxItem[] {
  if (!sessionId || pendingItems.length === 0) return [];
  const seen = new Set<string>();
  const result: InboxItem[] = [];
  for (const item of pendingItems) {
    if (item.state !== 'pending') continue;
    if (item.session_id !== sessionId) continue;
    if (!LIVE_DECISION_INBOX_KINDS.has(item.kind)) continue;
    if (renderedIds.has(item.id) || seen.has(item.id)) continue;
    seen.add(item.id);
    result.push(item);
  }
  return result;
}
