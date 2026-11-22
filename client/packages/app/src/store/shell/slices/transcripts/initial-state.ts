import type { RecordLine } from '@/lib/api';
import type { ErrorView } from '@/lib/errors';

/**
 * 一个会话已加载的记录：`records` 按 seq 升序、连续，覆盖 `firstSeq` 到 `lastSeq`。
 * 往前翻用 `before=firstSeq`，追新内容用 `after=lastSeq`。
 */
export interface Transcript {
  records: readonly RecordLine[];
  /** 还没有记录文件时为 null。 */
  firstSeq: number | null;
  lastSeq: number | null;
  hasMoreBefore: boolean;
  /**
   * - `loading`：第一次读取还没回来；
   * - `ready`：有数据（可能为空：会话还没运行过）；
   * - `missing`：会话不存在（404）；
   * - `error`：读取失败，`error` 里是原因。已有数据时读取失败不改状态，只记 `error`。
   */
  status: 'loading' | 'ready' | 'missing' | 'error';
  error: ErrorView | null;
  loadingOlder: boolean;
}

export interface ShellTranscriptsState {
  /** key 是会话 ID。 */
  transcripts: Record<string, Transcript>;
}

export const EMPTY_TRANSCRIPT: Transcript = {
  records: [],
  firstSeq: null,
  lastSeq: null,
  hasMoreBefore: false,
  status: 'loading',
  error: null,
  loadingOlder: false,
};

export const initialTranscriptsState: ShellTranscriptsState = {
  transcripts: {},
};
