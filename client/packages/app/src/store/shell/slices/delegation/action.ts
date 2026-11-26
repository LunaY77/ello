import type { ShellStore } from '../../store';

import { EMPTY_RAW, type RawRecords } from './initial-state';

import type { Agent, RawPage } from '@/lib/api';
import type { ErrorView } from '@/lib/errors';
import type { StoreSetter } from '@/store/types';

export class ShellDelegationActionImpl {
  readonly #set: StoreSetter<ShellStore>;

  constructor(set: StoreSetter<ShellStore>) {
    this.#set = set;
  }

  #patchRaw(id: string, patch: (raw: RawRecords) => RawRecords): void {
    this.#set((state) => ({
      raw: { ...state.raw, [id]: patch(state.raw[id] ?? EMPTY_RAW) },
    }));
  }

  /**
   * 收到一页原始记录：只接 `seq` 比已有的最后一行大的，按 `seq` 排好；重复的、更早的丢掉，
   * 所以同一页读两次、两次读取的范围有重叠都不会重复。
   */
  rawReceive = (id: string, page: RawPage): void => {
    this.#patchRaw(id, (raw) => {
      const fresh = page.lines
        .filter((line) => line.seq > raw.lastSeq)
        .sort((a, b) => a.seq - b.seq)
        .filter((line, index, all) => {
          const prev = all[index - 1];
          return prev === undefined || prev.seq !== line.seq;
        });
      const lastSeq = Math.max(raw.lastSeq, fresh.at(-1)?.seq ?? -1);
      return {
        lines: fresh.length ? [...raw.lines, ...fresh] : raw.lines,
        lastSeq,
        status: 'ready',
        error: null,
      };
    });
  };

  rawMissing = (id: string): void => {
    this.#patchRaw(id, (raw) => ({
      ...raw,
      status: raw.lines.length ? raw.status : 'missing',
      error: null,
    }));
  };

  /** 读失败：已经读到的行留着，只标出错。 */
  rawFailed = (id: string, error: ErrorView): void => {
    this.#patchRaw(id, (raw) => ({ ...raw, status: 'error', error }));
  };

  /** 子会话不再显示：读到的原始记录不留（再打开时从头读）。 */
  clearRaw = (id: string): void => {
    this.#set((state) => {
      if (!(id in state.raw)) return {};
      const { [id]: _gone, ...raw } = state.raw;
      return { raw };
    });
  };

  receiptReceive = (childId: string, status: string): void => {
    this.#set((state) =>
      state.receipts[childId] === status
        ? {}
        : { receipts: { ...state.receipts, [childId]: status } },
    );
  };

  agentsLoading = (): void => {
    this.#set((state) => ({
      agents: {
        ...state.agents,
        status: state.agents.status === 'ready' ? 'ready' : 'loading',
      },
    }));
  };

  agentsReceive = (items: readonly Agent[]): void => {
    this.#set({
      agents: {
        byName: Object.fromEntries(items.map((agent) => [agent.name, agent])),
        status: 'ready',
      },
    });
  };

  agentsFailed = (): void => {
    this.#set((state) => ({
      agents: {
        ...state.agents,
        status: state.agents.status === 'ready' ? 'ready' : 'error',
      },
    }));
  };
}

export type ShellDelegationAction = Pick<
  ShellDelegationActionImpl,
  keyof ShellDelegationActionImpl
>;

export const createDelegationSlice = (set: StoreSetter<ShellStore>) =>
  new ShellDelegationActionImpl(set);
