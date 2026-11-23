import type { ShellStore } from '../../store';

import type {
  DreamRun,
  MemoryListState,
  ShellMemoryState,
} from './initial-state';

import type {
  InstructionFile,
  InstructionKey,
  MemoryListing,
  MemoryTopic,
} from '@/lib/api';
import type { ErrorView } from '@/lib/errors';
import type { StoreSetter } from '@/store/types';

type Memory = ShellMemoryState['memory'];

export class ShellMemoryActionImpl {
  readonly #set: StoreSetter<ShellStore>;

  constructor(set: StoreSetter<ShellStore>) {
    this.#set = set;
  }

  #patch(patch: (memory: Memory) => Partial<Memory>): void {
    this.#set((state) => ({
      memory: { ...state.memory, ...patch(state.memory) },
    }));
  }

  // ---- 列表 ----

  /** 开始读：已有数据时保留，只在什么都没有时显示“加载中”。 */
  memoryListLoading = (): void => {
    this.#patch(({ list }) =>
      list.status === 'ready' ? {} : { list: { ...list, status: 'loading' } },
    );
  };

  memoryListLoaded = (listing: MemoryListing): void => {
    this.#patch(() => ({
      list: {
        status: 'ready',
        topics: listing.topics,
        problems: listing.problems,
        error: null,
      },
    }));
  };

  /** 读失败：已有内容时保留，不遮住已经读到的。 */
  memoryListFailed = (error: ErrorView): void => {
    this.#patch(({ list }) => ({ list: { ...list, status: 'error', error } }));
  };

  // ---- 一条记忆 ----

  topicLoading = (name: string): void => {
    this.#patch(({ topics }) => {
      const known = topics[name];
      if (known?.status === 'ready') return {};
      return {
        topics: {
          ...topics,
          [name]: { status: 'loading', topic: null, error: null },
        },
      };
    });
  };

  topicLoaded = (topic: MemoryTopic): void => {
    this.#patch(({ topics }) => ({
      topics: {
        ...topics,
        [topic.name]: { status: 'ready', topic, error: null },
      },
    }));
  };

  topicMissing = (name: string): void => {
    this.#patch(({ topics }) => ({
      topics: {
        ...topics,
        [name]: { status: 'missing', topic: null, error: null },
      },
    }));
  };

  topicFailed = (name: string, error: ErrorView): void => {
    this.#patch(({ topics }) => ({
      topics: {
        ...topics,
        [name]: { status: 'error', topic: topics[name]?.topic ?? null, error },
      },
    }));
  };

  /** 不再显示这条记忆：丢掉它的正文。 */
  topicDropped = (name: string): void => {
    this.#patch(({ topics }) => {
      if (!(name in topics)) return {};
      const { [name]: _removed, ...rest } = topics;
      return { topics: rest };
    });
  };

  /** 保存成功：用外壳返回的内容替换这条，并更新列表里的摘要。 */
  topicSaved = (topic: MemoryTopic): void => {
    this.topicLoaded(topic);
    this.#patch(({ list }) => {
      if (list.status !== 'ready') return {};
      const { body: _body, ...summary } = topic;
      const known = list.topics.some((item) => item.name === topic.name);
      const topics = known
        ? list.topics.map((item) => (item.name === topic.name ? summary : item))
        : [...list.topics, summary];
      return { list: { ...list, topics } as MemoryListState };
    });
  };

  /** 删除成功：这条变成“没有了”，也从列表里去掉。 */
  topicRemoved = (name: string): void => {
    this.topicMissing(name);
    this.#patch(({ list }) => ({
      list: {
        ...list,
        topics: list.topics.filter((item) => item.name !== name),
      },
    }));
  };

  // ---- 指令 ----

  instructionsLoading = (): void => {
    this.#patch(({ instructions }) =>
      instructions.status === 'ready'
        ? {}
        : { instructions: { ...instructions, status: 'loading' } },
    );
  };

  instructionsLoaded = (
    files: ShellMemoryState['memory']['instructions']['files'],
  ): void => {
    this.#patch(() => ({
      instructions: { status: 'ready', files, error: null },
    }));
  };

  instructionsFailed = (error: ErrorView): void => {
    this.#patch(({ instructions }) => ({
      instructions: { ...instructions, status: 'error', error },
    }));
  };

  /** 保存成功：用外壳返回的那份替换对应的文件。 */
  instructionSaved = (key: InstructionKey, file: InstructionFile): void => {
    this.#patch(({ instructions }) => {
      if (!instructions.files) return {};
      return {
        instructions: {
          ...instructions,
          files: { ...instructions.files, [key]: file },
        },
      };
    });
  };

  // ---- 整理记录 ----

  /** 开始看一个 dream 定时器；换了定时器时清掉旧的记录。 */
  dreamLoading = (timerId: number): void => {
    this.#patch(({ dream }) =>
      dream.timerId === timerId
        ? dream.status === 'ready'
          ? {}
          : { dream: { ...dream, status: 'loading' } }
        : {
            dream: {
              status: 'loading',
              timerId,
              runs: [],
              error: null,
            },
          },
    );
  };

  dreamRuns = (timerId: number, runs: readonly DreamRun[]): void => {
    this.#patch(({ dream }) =>
      dream.timerId === timerId
        ? { dream: { ...dream, status: 'ready', runs, error: null } }
        : {},
    );
  };

  dreamFailed = (timerId: number, error: ErrorView): void => {
    this.#patch(({ dream }) =>
      dream.timerId === timerId
        ? { dream: { ...dream, status: 'error', error } }
        : {},
    );
  };

  dreamRunPatch = (sessionId: string, patch: Partial<DreamRun>): void => {
    this.#patch(({ dream }) => ({
      dream: {
        ...dream,
        runs: dream.runs.map((run) =>
          run.sessionId === sessionId ? { ...run, ...patch } : run,
        ),
      },
    }));
  };

  /** 不再看整理记录。 */
  dreamCleared = (): void => {
    this.#patch(({ dream }) =>
      dream.timerId === null
        ? {}
        : {
            dream: { status: 'loading', timerId: null, runs: [], error: null },
          },
    );
  };
}

export type ShellMemoryAction = Pick<
  ShellMemoryActionImpl,
  keyof ShellMemoryActionImpl
>;

export const createMemorySlice = (set: StoreSetter<ShellStore>) =>
  new ShellMemoryActionImpl(set);
