import type { ShellStore } from '../../store';

import { EMPTY_DRAFTS, type Draft, type DraftItem } from './initial-state';

import type { StreamEvent, StreamItem } from '@/lib/api';
import type { StoreSetter } from '@/store/types';

let nextDraftId = 1;

export class ShellDraftsActionImpl {
  readonly #set: StoreSetter<ShellStore>;

  constructor(set: StoreSetter<ShellStore>) {
    this.#set = set;
  }

  /**
   * 逐字流的一个事件作用到这个会话的草稿上：
   * - `full`：没有结束的那份草稿整体换成给出的全文；
   * - `delta`：接在同一个 `run_id` 没有结束的草稿后面；没有这样的草稿（包括刚 `end` 过）时开一份新的；
   * - `discard`：丢掉这个 `run_id` 没有结束的草稿；
   * - `end`：把它标成已结束，等记录重读回来再去掉。
   */
  applyStreamEvent = (sessionId: string, event: StreamEvent): void => {
    this.#set((state) => {
      const drafts = state.drafts[sessionId] ?? EMPTY_DRAFTS;
      const transcript = state.transcripts[sessionId];
      // 记录还没读到时不知道从哪里算起：null，界面不提前去掉这份草稿。
      const baseline =
        transcript?.status === 'ready' ? (transcript.lastSeq ?? -1) : null;
      const last = drafts.at(-1);
      const open = last?.ended === false ? last : null;
      const closed = open ? drafts.slice(0, -1) : drafts;
      const fresh = (items: readonly DraftItem[]): Draft => ({
        id: nextDraftId++,
        runId: event.run_id,
        items,
        ended: false,
        baseline,
      });
      let next: readonly Draft[];
      switch (event.event) {
        case 'full': {
          const items = event.items.map(draftItem).filter((item) => item.text);
          // 同一次请求的全文接着用原来的草稿（React key 不变，不重新挂载）。
          const same = open?.runId === event.run_id ? open : null;
          if (!items.length) next = closed;
          else if (same) next = [...closed, { ...same, items }];
          else next = [...closed, fresh(items)];
          break;
        }
        case 'delta': {
          if (!event.text) return {};
          const target = open?.runId === event.run_id ? open : fresh([]);
          next = [...closed, { ...target, items: append(target.items, event) }];
          break;
        }
        case 'discard':
          if (open?.runId !== event.run_id) return {};
          next = closed;
          break;
        case 'end':
          if (open?.runId !== event.run_id) return {};
          next = [...closed, { ...open, ended: true }];
          break;
      }
      return { drafts: { ...state.drafts, [sessionId]: next } };
    });
  };

  /** 逐字流重新连上：没有结束的草稿作废，接下来的 `full` 给出当前的全文。已结束的等记录。 */
  dropOpenDraft = (sessionId: string): void => {
    this.#set((state) => {
      const drafts = state.drafts[sessionId];
      const last = drafts?.at(-1);
      if (!drafts?.length || !last || last.ended) return {};
      return {
        drafts: { ...state.drafts, [sessionId]: drafts.slice(0, -1) },
      };
    });
  };

  /**
   * 记录重读成功：去掉这次重读开始前就已结束的那几份草稿（`ids`）。之前的模型请求的输出
   * 都已在记录里，留下的草稿把 `baseline` 推到当前的 `lastSeq`，不拿它们去比。
   */
  dropDrafts = (sessionId: string, ids: readonly number[]): void => {
    if (!ids.length) return;
    this.#set((state) => {
      const drafts = state.drafts[sessionId];
      if (!drafts) return {};
      const kept = drafts.filter((draft) => !ids.includes(draft.id));
      if (kept.length === drafts.length) return {};
      const last = state.transcripts[sessionId]?.lastSeq ?? -1;
      const next = kept.map((draft) =>
        draft.baseline !== null && draft.baseline >= last
          ? draft
          : { ...draft, baseline: last },
      );
      return { drafts: { ...state.drafts, [sessionId]: next } };
    });
  };

  /** 不再显示这个会话（或连接停了）：它的草稿全部去掉。 */
  clearDrafts = (sessionId?: string): void => {
    this.#set((state) => {
      if (sessionId === undefined) return { drafts: {} };
      if (!(sessionId in state.drafts)) return {};
      const { [sessionId]: _removed, ...drafts } = state.drafts;
      return { drafts };
    });
  };
}

function draftItem(item: StreamItem): DraftItem {
  return { kind: item.kind, itemIndex: item.item_index, text: item.text };
}

/** 增量接在同一个 `kind` 加 `item_index` 的那一段后面；新的一段排在最后。 */
function append(
  items: readonly DraftItem[],
  delta: Extract<StreamEvent, { event: 'delta' }>,
): DraftItem[] {
  const index = items.findIndex(
    (item) => item.kind === delta.kind && item.itemIndex === delta.item_index,
  );
  if (index < 0)
    return [
      ...items,
      { kind: delta.kind, itemIndex: delta.item_index, text: delta.text },
    ];
  return items.map((item, at) =>
    at === index ? { ...item, text: item.text + delta.text } : item,
  );
}

export type ShellDraftsAction = Pick<
  ShellDraftsActionImpl,
  keyof ShellDraftsActionImpl
>;

export const createDraftsSlice = (set: StoreSetter<ShellStore>) =>
  new ShellDraftsActionImpl(set);
