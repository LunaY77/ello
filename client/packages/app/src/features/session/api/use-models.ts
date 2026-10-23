import type { ElloClient } from '@ello/client';
import type { ModelList } from '@ello/protocol';
import { useEffect, useState } from 'react';

const cache = new WeakMap<ElloClient, Map<string, Promise<ModelList>>>();

/** 当前连接可用的模型（按执行目录合并项目层）；同一连接与目录只请求一次。 */
export function loadModels(
  client: ElloClient,
  cwd: string | null,
): Promise<ModelList> {
  let byCwd = cache.get(client);
  if (!byCwd) {
    byCwd = new Map();
    cache.set(client, byCwd);
  }
  const key = cwd ?? '';
  let promise = byCwd.get(key);
  if (!promise) {
    promise = client.request('model.list', cwd ? { cwd } : {});
    promise.catch(() => byCwd!.delete(key));
    byCwd.set(key, promise);
  }
  return promise;
}

export function useModels(
  client: ElloClient | undefined,
  cwd: string | null,
  connected: boolean,
): ModelList | null {
  const [models, setModels] = useState<ModelList | null>(null);
  useEffect(() => {
    if (!client || !connected) return;
    let alive = true;
    loadModels(client, cwd)
      .then((list) => alive && setModels(list))
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, [client, cwd, connected]);
  return models;
}

/** 角色名（primary）解析为档案名。 */
export function resolveModel(
  models: ModelList | null,
  ref: string | null,
): string | null {
  if (!ref) return models?.roles.primary ?? null;
  if (models && ref in models.roles) return models.roles[ref] ?? ref;
  return ref;
}
