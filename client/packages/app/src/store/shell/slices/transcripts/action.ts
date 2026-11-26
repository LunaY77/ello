import type { ShellStore } from '../../store';
import type { Outgoing } from '../outgoing/initial-state';

import { EMPTY_TRANSCRIPT, type Transcript } from './initial-state';

import type { RecordLine, RecordsPage } from '@/lib/api';
import type { ErrorView } from '@/lib/errors';
import type { StoreSetter } from '@/store/types';

export class ShellTranscriptsActionImpl {
  readonly #set: StoreSetter<ShellStore>;

  constructor(set: StoreSetter<ShellStore>) {
    this.#set = set;
  }

  #update(
    id: string,
    update: (transcript: Transcript) => Transcript,
    records?: readonly RecordLine[],
  ): void {
    this.#set((state) => {
      const transcript = update(state.transcripts[id] ?? EMPTY_TRANSCRIPT);
      const outgoing = records
        ? confirmDelivered(state.outgoing, records)
        : state.outgoing;
      return {
        transcripts: { ...state.transcripts, [id]: transcript },
        outgoing,
      };
    });
  }

  /** 记录尾部（不带 after/before 的读取）：替换已加载的记录。 */
  receiveTail = (id: string, page: RecordsPage): void => {
    this.#update(
      id,
      (transcript) => ({
        ...transcript,
        records: page.records,
        firstSeq: page.first_seq,
        lastSeq: page.last_seq,
        hasMoreBefore: page.has_more_before,
        status: 'ready',
        error: null,
      }),
      page.records,
    );
  };

  /** `after=lastSeq` 读到的新记录：接在末尾，已有的 seq 跳过。 */
  receiveNewer = (id: string, page: RecordsPage): void => {
    this.#update(
      id,
      (transcript) => {
        const last = transcript.lastSeq ?? -1;
        const fresh = page.records.filter((record) => record.seq > last);
        const first = fresh[0];
        const lastRecord = fresh[fresh.length - 1];
        if (!first || !lastRecord)
          return { ...transcript, status: 'ready', error: null };
        return {
          ...transcript,
          records: [...transcript.records, ...fresh],
          firstSeq: transcript.firstSeq ?? first.seq,
          lastSeq: lastRecord.seq,
          hasMoreBefore:
            transcript.firstSeq === null
              ? page.has_more_before
              : transcript.hasMoreBefore,
          status: 'ready',
          error: null,
        };
      },
      page.records,
    );
  };

  /** `before=firstSeq` 读到的更早记录：接在开头。 */
  receiveOlder = (id: string, page: RecordsPage): void => {
    this.#update(id, (transcript) => {
      const first = transcript.firstSeq ?? Number.POSITIVE_INFINITY;
      const older = page.records.filter((record) => record.seq < first);
      return {
        ...transcript,
        records: [...older, ...transcript.records],
        firstSeq: older[0]?.seq ?? transcript.firstSeq,
        hasMoreBefore: page.has_more_before,
        loadingOlder: false,
      };
    });
  };

  olderLoading = (id: string, loading: boolean): void => {
    this.#update(id, (transcript) => ({
      ...transcript,
      loadingOlder: loading,
    }));
  };

  /** 读取失败。已有数据时只记下错误，界面继续显示已有的记录。 */
  transcriptFailed = (id: string, error: ErrorView): void => {
    this.#update(id, (transcript) => ({
      ...transcript,
      status: transcript.status === 'ready' ? 'ready' : 'error',
      error,
      loadingOlder: false,
    }));
  };

  transcriptMissing = (id: string): void => {
    this.#update(id, (transcript) => ({ ...transcript, status: 'missing' }));
  };

  /** 不再显示的会话：丢掉它的记录，下次打开重新读尾部。 */
  dropTranscript = (id: string): void => {
    this.#set((state) => {
      const { [id]: _removed, ...transcripts } = state.transcripts;
      return { transcripts };
    });
  };
}

/** 记录里出现了 `input_id` 为 `event:<id>` 的输入：对应的待发消息已经交付，移除它。 */
export function confirmDelivered(
  outgoing: Record<string, Outgoing>,
  records: readonly RecordLine[],
): Record<string, Outgoing> {
  const delivered = new Set<number>();
  for (const record of records) {
    if (record.kind !== 'item') continue;
    const inputId = record.data.meta.input_id;
    if (inputId?.startsWith('event:'))
      delivered.add(Number(inputId.slice('event:'.length)));
  }
  if (!delivered.size) return outgoing;
  const entries = Object.entries(outgoing);
  const kept = entries.filter(
    ([, item]) => item.eventId === null || !delivered.has(item.eventId),
  );
  return kept.length === entries.length ? outgoing : Object.fromEntries(kept);
}

export type ShellTranscriptsAction = Pick<
  ShellTranscriptsActionImpl,
  keyof ShellTranscriptsActionImpl
>;

export const createTranscriptsSlice = (set: StoreSetter<ShellStore>) =>
  new ShellTranscriptsActionImpl(set);
