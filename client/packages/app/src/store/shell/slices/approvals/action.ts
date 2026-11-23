import type { ShellStore } from '../../store';
import { EMPTY_PAGED, type PagedList } from '../activity/initial-state';

import type { ApprovalKey } from './initial-state';

import type { Approval } from '@/lib/api';
import type { ErrorView } from '@/lib/errors';
import type { StoreSetter } from '@/store/types';

export class ShellApprovalsActionImpl {
  readonly #set: StoreSetter<ShellStore>;

  constructor(set: StoreSetter<ShellStore>) {
    this.#set = set;
  }

  #patch(key: ApprovalKey, patch: Partial<PagedList<Approval>>): void {
    this.#set((state) => ({
      approvals: {
        ...state.approvals,
        [key]: { ...state.approvals[key], ...patch },
      },
    }));
  }

  /** 开始读：已有数据时保留，只在什么都没有时显示“加载中”；翻页时只标记 `loadingMore`。 */
  approvalsLoading = (key: ApprovalKey, more = false): void => {
    this.#set((state) => {
      const list = state.approvals[key];
      const next = more
        ? { ...list, loadingMore: true }
        : list.items.length
          ? list
          : { ...EMPTY_PAGED };
      return { approvals: { ...state.approvals, [key]: next } };
    });
  };

  approvalsFailed = (key: ApprovalKey, error: ErrorView): void => {
    this.#patch(key, { status: 'error', error, loadingMore: false });
  };

  /** 翻页的请求结束（成功、失败或被取消）：清掉“正在加载”，之后还能再翻。 */
  approvalsMoreDone = (key: ApprovalKey): void => {
    this.#set((state) =>
      state.approvals[key].loadingMore
        ? {
            approvals: {
              ...state.approvals,
              [key]: { ...state.approvals[key], loadingMore: false },
            },
          }
        : {},
    );
  };

  /** 收到一页。第一页替换列表；后续页接在末尾，重复的去掉。 */
  approvalsReceive = (
    key: ApprovalKey,
    items: readonly Approval[],
    nextCursor: string | null,
    append: boolean,
  ): void => {
    this.#set((state) => {
      const previous = state.approvals[key].items;
      const merged = append
        ? [
            ...previous,
            ...items.filter(
              (item) => !previous.some((known) => known.id === item.id),
            ),
          ]
        : items;
      return {
        approvals: {
          ...state.approvals,
          [key]: {
            items: merged,
            nextCursor,
            status: 'ready',
            error: null,
            loadingMore: false,
          },
        },
      };
    });
  };

  /**
   * 回答之后：用外壳返回的审批替换已知的那一张。回答过的从 `pending` 移到 `history`
   * （历史还没读过时只移出，展开时整页读到）。
   */
  upsertApproval = (approval: Approval): void => {
    this.#set((state) => {
      const { pending, history } = state.approvals;
      const without = (list: PagedList<Approval>) =>
        list.items.filter((item) => item.id !== approval.id);
      const place = (items: readonly Approval[]) =>
        [...items, approval].sort((a, b) => b.id - a.id);
      const waiting = approval.status === 'pending';
      return {
        approvals: {
          pending: {
            ...pending,
            items: waiting ? place(without(pending)) : without(pending),
          },
          history: {
            ...history,
            items:
              !waiting && history.status === 'ready'
                ? place(without(history))
                : without(history),
          },
        },
      };
    });
  };
}

export type ShellApprovalsAction = Pick<
  ShellApprovalsActionImpl,
  keyof ShellApprovalsActionImpl
>;

export const createApprovalsSlice = (set: StoreSetter<ShellStore>) =>
  new ShellApprovalsActionImpl(set);
