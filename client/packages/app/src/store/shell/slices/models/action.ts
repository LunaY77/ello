import type { ShellStore } from '../../store';

import type { ModelSource } from '@/lib/api';
import type { StoreSetter } from '@/store/types';

export class ShellModelsActionImpl {
  readonly #set: StoreSetter<ShellStore>;

  constructor(set: StoreSetter<ShellStore>) {
    this.#set = set;
  }

  modelsLoading = (): void => {
    this.#set((state) => ({
      models: {
        ...state.models,
        status: state.models.status === 'ready' ? 'ready' : 'loading',
      },
    }));
  };

  modelsReceive = (source: ModelSource): void => {
    this.#set({ models: { status: 'ready', source } });
  };

  /** 读失败：已经读到过就保留旧的，界面只显示读到的那份。 */
  modelsFailed = (): void => {
    this.#set((state) => ({
      models: {
        ...state.models,
        status: state.models.source ? 'ready' : 'error',
      },
    }));
  };
}

export type ShellModelsAction = Pick<
  ShellModelsActionImpl,
  keyof ShellModelsActionImpl
>;

export const createModelsSlice = (set: StoreSetter<ShellStore>) =>
  new ShellModelsActionImpl(set);
