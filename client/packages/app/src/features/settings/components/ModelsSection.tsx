import { Fact, Facts, Page, ReadGate, WhereToChange } from './SettingsParts';

import { useHarnesses, useSettings } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { formatContextWindow, HARNESS_UI_META } from '@/lib/composer';

/** 设置里的“模型配置”：动态展示 `GET /v1/harnesses` 探测到的各引擎模型与全局备选模型。 */
export function ModelsSection() {
  const { pick } = useI18n();
  const { harnesses, isLoading, isError, refetch } = useHarnesses();
  const { data: settings } = useSettings();

  const allModels = harnesses.flatMap((h) =>
    h.models.map((m) => ({ harness: h.harness_id, model: m })),
  );
  const status = isError ? 'error' : isLoading ? 'loading' : 'ready';

  return (
    <Page
      title="模型配置"
      intro="由控制面按 Harness 动态探测的可用模型目录与能力矩阵。"
    >
      <ReadGate status={status} what="模型配置" onRetry={() => void refetch()}>
        <Facts>
          <Fact label="已探测引擎数">{harnesses.length}</Fact>
          <Fact label="可用模型总数">{allModels.length}</Fact>
          <Fact label="全局备选模型">
            {settings?.fallback_model ?? '未设置'}
          </Fact>
        </Facts>
        <section className="flex flex-col gap-2">
          <h3 className="font-medium">
            可用模型{' '}
            <span className="font-normal text-muted-foreground tabular-nums">
              {allModels.length}
            </span>
          </h3>
          {allModels.length > 0 ? (
            <ul className="flex flex-col gap-2" aria-label="可用模型">
              {allModels.map(({ harness, model }) => (
                <li
                  key={`${harness}:${model.model_id}`}
                  className="flex flex-col gap-1 rounded-lg border border-border px-4 py-2.5"
                >
                  <p className="flex flex-wrap items-baseline gap-2">
                    <span className="font-medium">
                      {model.display_name || model.model_id}
                    </span>
                    <span className="font-mono text-xs text-muted-foreground">
                      {model.model_id}
                    </span>
                    <span className="rounded bg-muted px-1.5 py-0.5 text-2xs text-muted-foreground">
                      {pick(HARNESS_UI_META[harness].label)}
                    </span>
                    {!model.available && (
                      <span className="text-2xs text-warning">不可用</span>
                    )}
                  </p>
                  <p className="text-xs text-muted-foreground">
                    上下文 {formatContextWindow(model.context_window)} ·{' '}
                    {model.supports_vision ? '支持图片' : '纯文本'} · 推理档位{' '}
                    {model.effort_levels.join(' / ') || '默认'}
                  </p>
                </li>
              ))}
            </ul>
          ) : (
            <p className="text-muted-foreground">暂无探测到的模型。</p>
          )}
        </section>
        <WhereToChange>
          本地模型目录位于 $ELLO_HOME/models.json，外部 CLI 引擎模型由 `POST
          /v1/harnesses/probe` 动态探测。
        </WhereToChange>
      </ReadGate>
    </Page>
  );
}
