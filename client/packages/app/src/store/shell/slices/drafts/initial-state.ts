import type { StreamKind } from '@/lib/api';

/** 草稿里的一段文字：一次模型请求输出的一项回答正文或推理摘要。 */
export interface DraftItem {
  kind: StreamKind;
  itemIndex: number;
  text: string;
}

/**
 * 一次模型请求正在输出的文字（流式输出的实时响应，契约 §10.10）。只用于显示，不落盘、不编号，
 * 不参与任何以记录为准的逻辑。
 * - `ended`：收到了 `end`，输出已经写进记录；等这之后开始的一次记录重读成功就去掉。
 * - `baseline`：草稿开始时已加载记录的 `lastSeq`（空记录是 -1，还没读到记录是 null）。之后读到
 *   同一个 `run_id`、`seq` 更大的输出记录，且文字接得上时，界面提前不显示这份草稿。
 */
export interface Draft {
  /** App 内递增的编号，用作 React key 与“去掉哪几份”的依据。 */
  id: number;
  runId: string;
  items: readonly DraftItem[];
  ended: boolean;
  baseline: number | null;
}

export interface ShellDraftsState {
  /** key 是会话 ID；按开始顺序，最多一份没有结束（在最后）。 */
  drafts: Record<string, readonly Draft[]>;
}

export const EMPTY_DRAFTS: readonly Draft[] = [];

export const initialDraftsState: ShellDraftsState = { drafts: {} };
