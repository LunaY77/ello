import type { ShellStore } from '../../store';
import { confirmDelivered } from '../transcripts/action';

import type { Outgoing } from './initial-state';

import type { ErrorView } from '@/lib/errors';
import type { StoreSetter } from '@/store/types';

export class ShellOutgoingActionImpl {
  readonly #set: StoreSetter<ShellStore>;

  constructor(set: StoreSetter<ShellStore>) {
    this.#set = set;
  }

  #patch(clientId: string, patch: Partial<Outgoing>): void {
    this.#set((state) => {
      const item = state.outgoing[clientId];
      if (!item) return {};
      return {
        outgoing: { ...state.outgoing, [clientId]: { ...item, ...patch } },
      };
    });
  }

  /** 放进一条待发消息；同一个 client_id 已在时（重发）只改回 `sending`。 */
  putOutgoing = (item: Outgoing): void => {
    this.#set((state) => {
      const existing = state.outgoing[item.clientId];
      return {
        outgoing: {
          ...state.outgoing,
          [item.clientId]: existing
            ? {
                ...existing,
                status: 'sending',
                error: null,
              }
            : item,
        },
      };
    });
  };

  /**
   * 外壳收下了（202）。`sessionId` 用于“新会话里直接发第一句”拿到的新会话。
   * 响应回来之前记录可能已经读到了这条输入：那时直接移除。
   */
  outgoingAccepted = (
    clientId: string,
    eventId: number,
    sessionId?: string,
  ): void => {
    this.#set((state) => {
      const item = state.outgoing[clientId];
      if (!item) return {};
      const target = sessionId ?? item.sessionId;
      const records = target ? state.transcripts[target]?.records : undefined;
      const accepted: Outgoing = {
        ...item,
        status: 'queued',
        eventId,
        error: null,
        sessionId: target,
      };
      const outgoing = { ...state.outgoing, [clientId]: accepted };
      return {
        outgoing: records ? confirmDelivered(outgoing, records) : outgoing,
      };
    });
  };

  outgoingFailed = (
    clientId: string,
    error: ErrorView,
    rejected: boolean,
  ): void => {
    this.#patch(clientId, { status: rejected ? 'rejected' : 'failed', error });
  };

  /** 外壳收下了，但没交付就结束了（事件 `failed`，记录里没有它）。 */
  outgoingDropped = (clientId: string, error: ErrorView): void => {
    this.#patch(clientId, { status: 'dropped', error });
  };

  /** 主人放弃一条没发出去的消息。 */
  discardOutgoing = (clientId: string): void => {
    this.#set((state) => {
      const { [clientId]: _removed, ...outgoing } = state.outgoing;
      return { outgoing };
    });
  };
}

export type ShellOutgoingAction = Pick<
  ShellOutgoingActionImpl,
  keyof ShellOutgoingActionImpl
>;

export const createOutgoingSlice = (set: StoreSetter<ShellStore>) =>
  new ShellOutgoingActionImpl(set);
