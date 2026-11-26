import { useQuery } from '@tanstack/react-query';

import {
  contextText,
  effortsText,
  imagesText,
  MODEL_ERROR_BEHAVIOR,
  modelErrorText,
  modelWhere,
  sourceText,
} from '../model/model-text';

import {
  Callout,
  Fact,
  Facts,
  Page,
  ReadGate,
  WhereToChange,
} from './SettingsParts';

import { queryKeys, useShell } from '@/features/connection';
import type { ModelSource } from '@/lib/api';

/** 设置里的“模型配置”：现在用哪种配置来源、主模型和辅助模型、可用的模型。接口不返回 key，这里也没有任何 key 的输入。 */
export function ModelsSection() {
  const shell = useShell();
  const query = useQuery({
    queryKey: queryKeys.models(),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.getModels(signal);
    },
    enabled: shell !== null,
  });
  const source = query.data ?? null;
  const status = query.isError ? 'error' : source ? 'ready' : 'loading';
  return (
    <Page
      title="模型配置"
      intro="Ello 当前的模型配置来源。同一时刻只有一处生效。"
    >
      <ReadGate
        status={status}
        what="模型配置"
        onRetry={() => void query.refetch()}
      >
        {source && <Source source={source} />}
      </ReadGate>
    </Page>
  );
}

function Source({ source }: { source: ModelSource }) {
  return (
    <>
      {!source.ok && (
        <Callout tone="error" title="模型配置出错">
          <p>{modelErrorText(source)}</p>
          <p className="mt-1 text-muted-foreground">{MODEL_ERROR_BEHAVIOR}</p>
        </Callout>
      )}
      <Facts>
        <Fact label="配置来源">{sourceText(source.source)}</Fact>
        <Fact label={source.source === 'file' ? '文件路径' : '配置'} mono>
          {source.path}
        </Fact>
        <Fact label="主模型">{source.primary ?? '没有'}</Fact>
        <Fact label="辅助模型">{source.auxiliary ?? '没有'}</Fact>
      </Facts>
      <section className="flex flex-col gap-2">
        <h3 className="font-medium">
          可用模型{' '}
          <span className="font-normal text-muted-foreground tabular-nums">
            {source.models.length}
          </span>
        </h3>
        {source.models.length ? (
          <ul className="flex flex-col gap-2" aria-label="可用模型">
            {source.models.map((model) => (
              <li
                key={model.id}
                className="flex flex-col gap-1 rounded-lg border border-border px-4 py-2.5"
              >
                <p className="flex flex-wrap items-baseline gap-2">
                  <span className="font-medium">{model.name}</span>
                  {model.name !== model.id && (
                    <span className="font-mono text-xs text-muted-foreground">
                      {model.id}
                    </span>
                  )}
                </p>
                {source.source === 'config' ? (
                  <p className="text-xs text-muted-foreground">
                    发给上游的模型名：
                    <span className="font-mono">
                      {model.api_model ?? '未提供'}
                    </span>
                  </p>
                ) : (
                  <p className="text-xs text-muted-foreground">
                    上下文 {contextText(model.context)} · {imagesText(model)} ·
                    推理档位 {effortsText(model)}
                  </p>
                )}
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-muted-foreground">
            {source.ok ? '来源里没有列出模型。' : '出错时读不到模型列表。'}
          </p>
        )}
      </section>
      <WhereToChange>{modelWhere(source)}</WhereToChange>
    </>
  );
}
