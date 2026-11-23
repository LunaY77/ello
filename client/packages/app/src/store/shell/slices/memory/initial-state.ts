import type {
  Instructions,
  LastRunStatus,
  MemoryProblem,
  MemoryTopic,
  MemoryTopicSummary,
  Timestamp,
} from '@/lib/api';
import type { ErrorView } from '@/lib/errors';

type ReadStatus = 'loading' | 'ready' | 'error';

/** 记忆列表：有效的 topic 与格式坏掉的文件。 */
export interface MemoryListState {
  status: ReadStatus;
  topics: readonly MemoryTopicSummary[];
  problems: readonly MemoryProblem[];
  error: ErrorView | null;
}

/** 打开着的一条记忆；`missing` 是外壳说没有这条（没读到过、或者被删了）。 */
export interface TopicState {
  status: ReadStatus | 'missing';
  topic: MemoryTopic | null;
  error: ErrorView | null;
}

/** 两个手写指令文件。 */
export interface InstructionsState {
  status: ReadStatus;
  files: Instructions | null;
  error: ErrorView | null;
}

/** 一次整理在会话记录里写下的一条记忆。 */
export interface DreamWrite {
  name: string;
  /** 外壳在工具结果里给的 `created` 或 `updated`；读不到时为 null。 */
  operation: string | null;
}

/** 一次整理（dream 的一个会话）和它改了哪些记忆。 */
export interface DreamRun {
  sessionId: string;
  title: string | null;
  createdAt: Timestamp;
  updatedAt: Timestamp;
  running: boolean;
  lastRunStatus: LastRunStatus | null;
  writes: readonly DreamWrite[];
  deletes: readonly string[];
  /** 会话记录读到哪一步：读完前不显示“没有改动”。 */
  detail: ReadStatus;
  /** 记录太长，只读到了最近的一部分。 */
  truncated: boolean;
}

export interface DreamState {
  status: ReadStatus;
  /** 当前在看的 dream 定时器；没有在看时为 null。 */
  timerId: number | null;
  runs: readonly DreamRun[];
  error: ErrorView | null;
}

export interface ShellMemoryState {
  memory: {
    list: MemoryListState;
    /** key 是记忆的名字。 */
    topics: Record<string, TopicState>;
    instructions: InstructionsState;
    dream: DreamState;
  };
}

export const EMPTY_TOPIC: TopicState = {
  status: 'loading',
  topic: null,
  error: null,
};

export const initialMemoryState: ShellMemoryState = {
  memory: {
    list: { status: 'loading', topics: [], problems: [], error: null },
    topics: {},
    instructions: { status: 'loading', files: null, error: null },
    dream: { status: 'loading', timerId: null, runs: [], error: null },
  },
};
