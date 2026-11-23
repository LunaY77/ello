import type { ModelSource } from '@/lib/api';

/** `GET /v1/models`：当前的模型来源。有界面在看时读，健康信息每次更新后重读。 */
export interface ModelsView {
  status: 'idle' | 'loading' | 'ready' | 'error';
  /** 读到过的最近一份；还没读到为 null。 */
  source: ModelSource | null;
}

export interface ShellModelsState {
  models: ModelsView;
}

export const initialModelsState: ShellModelsState = {
  models: { status: 'idle', source: null },
};
