import { EMPTY_PAGED, type PagedList } from '../activity/initial-state';

import type { Approval } from '@/lib/api';

/**
 * 审批的两个列表：
 * - `pending`：等主人回答的，读到底；
 * - `history`：已经回答过的（`pending` 之外的五种状态），新的在前，分页。
 */
export interface ApprovalLists {
  pending: PagedList<Approval>;
  history: PagedList<Approval>;
}

export type ApprovalKey = keyof ApprovalLists;

export interface ShellApprovalsState {
  approvals: ApprovalLists;
}

export const initialApprovalsState: ShellApprovalsState = {
  approvals: { pending: EMPTY_PAGED, history: EMPTY_PAGED },
};

/** 按编号在已读到的两个列表里找一张审批；都没有（比已读的历史更早）时为 undefined。 */
export function findApproval(
  lists: ApprovalLists,
  id: number,
): Approval | undefined {
  return (
    lists.pending.items.find((item) => item.id === id) ??
    lists.history.items.find((item) => item.id === id)
  );
}
