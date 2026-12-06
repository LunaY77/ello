import { useMemo, useState } from 'react';
import { toast } from 'sonner';

import {
  matchesSettingsQuery,
  useSettingsSearch,
} from '../model/settings-search';

import {
  CollapsibleSettingsList,
  SettingsGroup,
  SettingsInlineError,
  SettingsRow,
  SettingsSectionHeader,
  SettingsStatusBadge,
  WhereToChange,
} from './SettingsParts';

import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Skeleton } from '@/components/ui/skeleton';
import {
  queryKeys,
  useHarnesses,
  useSettings,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { formatContextWindow, HARNESS_UI_META } from '@/lib/composer';
import { describeError } from '@/lib/errors';

const ALL_HARNESSES = '__all__';
const UNSET_FALLBACK = '__unset__';

/** C31 · 模型配置：统一迁入 SettingsGroup，支持 28px ui/select 筛选与超 5 行平滑截断。 */
export function ModelsSection() {
  const { pick } = useI18n();
  const shell = useShell();
  const { harnesses, isLoading, isError, refetch } = useHarnesses();
  const { data: settings } = useSettings();
  const { query, sectionMatched } = useSettingsSearch();
  const [harnessFilter, setHarnessFilter] = useState<string>(ALL_HARNESSES);
  const [retrying, setRetrying] = useState(false);
  const [savingFallback, setSavingFallback] = useState(false);
  const [fallbackError, setFallbackError] = useState<string | null>(null);

  const allModels = useMemo(
    () =>
      harnesses.flatMap((h) =>
        h.models.map((m) => ({ harness: h.harness_id, model: m })),
      ),
    [harnesses],
  );

  const filteredModels = useMemo(() => {
    const byHarness =
      harnessFilter === ALL_HARNESSES
        ? allModels
        : allModels.filter((item) => item.harness === harnessFilter);

    if (query.trim().length === 0 || sectionMatched) return byHarness;

    return byHarness.filter(({ harness, model }) =>
      matchesSettingsQuery(
        query,
        model.display_name,
        model.model_id,
        harness,
        HARNESS_UI_META[harness].label.zh,
        HARNESS_UI_META[harness].label.en,
        'models 模型',
      ),
    );
  }, [allModels, harnessFilter, query, sectionMatched]);

  const fallbackOptions = useMemo(() => {
    const seen = new Set<string>();
    const options: { id: string; label: string }[] = [];
    for (const { model } of allModels) {
      if (!model.available || seen.has(model.model_id)) continue;
      seen.add(model.model_id);
      options.push({
        id: model.model_id,
        label: model.display_name || model.model_id,
      });
    }
    return options;
  }, [allModels]);

  const handleRetry = async () => {
    if (retrying) return;
    setRetrying(true);
    try {
      await refetch();
    } finally {
      setRetrying(false);
    }
  };

  const handleFallbackChange = async (nextValue: string) => {
    if (!shell || savingFallback) return;
    const target = nextValue === UNSET_FALLBACK ? null : nextValue;
    setSavingFallback(true);
    setFallbackError(null);
    try {
      const rev =
        settings?.revision ?? (await shell.api.getSettings()).revision;
      const updated = await shell.api.patchSettings({
        fallback_model: target,
        expected_revision: rev,
      });
      shell.queryClient.setQueryData(queryKeys.settings(), updated);
    } catch (error) {
      const message = describeError(error).text;
      setFallbackError(message);
      toast.error(message);
    } finally {
      setSavingFallback(false);
    }
  };

  const currentFallback = settings?.fallback_model ?? null;
  const fallbackInvalid = Boolean(
    currentFallback &&
    allModels.length > 0 &&
    !allModels.some(
      ({ model }) => model.model_id === currentFallback && model.available,
    ),
  );

  return (
    <div className="flex flex-col gap-5">
      <SettingsSectionHeader
        title={pick({ zh: '模型配置', en: 'Model catalog' })}
        description={pick({
          zh: '由控制面按 Harness 动态探测的可用模型目录与能力矩阵。',
          en: 'Dynamically probed models and capability matrix reported by the control plane.',
        })}
      />

      {isError ? (
        <SettingsGroup title={pick({ zh: '读取失败', en: 'Load failed' })}>
          <SettingsInlineError
            message={pick({
              zh: '读取模型配置失败。',
              en: 'Failed to load model catalog.',
            })}
            retrying={retrying}
            retryLabel={pick({ zh: '重试', en: 'Retry' })}
            onRetry={() => {
              void handleRetry();
            }}
          />
        </SettingsGroup>
      ) : isLoading ? (
        <SettingsGroup title={pick({ zh: '正在加载', en: 'Loading' })}>
          <div className="flex flex-col gap-2.5 p-4" aria-busy="true">
            <Skeleton className="h-4 w-44" />
            <Skeleton className="h-4 w-64" />
            <Skeleton className="h-4 w-52" />
          </div>
        </SettingsGroup>
      ) : (
        <>
          <SettingsGroup title={pick({ zh: '目录概览', en: 'Overview' })}>
            <SettingsRow
              title={pick({ zh: '已探测引擎数', en: 'Probed engines' })}
              control={
                <span className="font-mono text-[13px] font-medium text-foreground tabular-nums">
                  {harnesses.length}
                </span>
              }
            />
            <SettingsRow
              title={pick({ zh: '可用模型总数', en: 'Available models' })}
              control={
                <span className="font-mono text-[13px] font-medium text-foreground tabular-nums">
                  {allModels.length}
                </span>
              }
            />
            <SettingsRow
              title={pick({ zh: '全局备选模型', en: 'Global fallback model' })}
              description={
                fallbackError ? (
                  <span
                    role="alert"
                    className="text-[11px] text-[var(--destructive)]"
                  >
                    {fallbackError}
                  </span>
                ) : fallbackInvalid ? (
                  <span
                    role="alert"
                    className="text-[11px] text-[var(--destructive)]"
                  >
                    {pick({
                      zh: '当前备选模型在已探测目录中不可用，请重新选择。',
                      en: 'Current fallback model is unavailable in probed catalog.',
                    })}
                  </span>
                ) : (
                  pick({
                    zh: '主模型不可用时自动降级使用的全局兜底模型',
                    en: 'Fallback model used when the primary model is unavailable',
                  })
                )
              }
              control={
                fallbackOptions.length > 0 && shell ? (
                  <Select
                    value={currentFallback ?? UNSET_FALLBACK}
                    disabled={savingFallback}
                    onValueChange={(value) => {
                      void handleFallbackChange(value);
                    }}
                  >
                    <SelectTrigger
                      size="sm"
                      aria-label={pick({
                        zh: '全局备选模型',
                        en: 'Global fallback model',
                      })}
                      aria-invalid={
                        fallbackInvalid || Boolean(fallbackError) || undefined
                      }
                      className="max-w-[220px]"
                    >
                      <SelectValue
                        placeholder={pick({ zh: '未设置', en: 'Not set' })}
                      />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value={UNSET_FALLBACK}>
                        {pick({ zh: '未设置', en: 'Not set' })}
                      </SelectItem>
                      {fallbackOptions.map((opt) => (
                        <SelectItem key={opt.id} value={opt.id}>
                          {opt.label}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                ) : (
                  <span className="font-mono text-[12px] text-muted-foreground">
                    {currentFallback ?? pick({ zh: '未设置', en: 'Not set' })}
                  </span>
                )
              }
            />
          </SettingsGroup>

          <SettingsGroup
            title={
              <span className="inline-flex items-center gap-1.5">
                <span>{pick({ zh: '可用模型', en: 'Available models' })}</span>
                <span className="font-mono text-[11px] font-normal text-muted-foreground tabular-nums">
                  {filteredModels.length}
                </span>
              </span>
            }
            actions={
              harnesses.length > 1 ? (
                <Select value={harnessFilter} onValueChange={setHarnessFilter}>
                  <SelectTrigger
                    size="sm"
                    aria-label={pick({
                      zh: '按引擎筛选',
                      en: 'Filter by engine',
                    })}
                    className="min-w-[120px]"
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value={ALL_HARNESSES}>
                      {pick({ zh: '全部引擎', en: 'All engines' })}
                    </SelectItem>
                    {harnesses.map((h) => (
                      <SelectItem key={h.harness_id} value={h.harness_id}>
                        {pick(HARNESS_UI_META[h.harness_id].label)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              ) : undefined
            }
          >
            {filteredModels.length > 0 ? (
              <CollapsibleSettingsList
                items={filteredModels}
                limit={5}
                ariaLabel={pick({ zh: '可用模型', en: 'Available models' })}
                testIdPrefix="models"
                getKey={({ harness, model }) => `${harness}:${model.model_id}`}
                expandLabel={(remaining) =>
                  pick({
                    zh: `展开其余 ${remaining} 项`,
                    en: `Show ${remaining} more`,
                  })
                }
                collapseLabel={pick({ zh: '收起', en: 'Show less' })}
                renderItem={({ harness, model }) => (
                  <div className="flex min-h-[52px] items-start justify-between gap-3 px-4 py-2.5">
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
                        <span className="text-[13px] font-medium [overflow-wrap:anywhere] text-foreground">
                          {model.display_name || model.model_id}
                        </span>
                        {model.display_name &&
                          model.display_name !== model.model_id && (
                            <span className="font-mono text-[11px] [overflow-wrap:anywhere] text-muted-foreground">
                              {model.model_id}
                            </span>
                          )}
                        <span className="rounded-[5px] bg-muted/60 px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">
                          {pick(HARNESS_UI_META[harness].label)}
                        </span>
                      </div>
                      <p className="mt-0.5 text-[11px] text-muted-foreground tabular-nums">
                        {pick({ zh: '上下文', en: 'Context' })}{' '}
                        {formatContextWindow(model.context_window)} ·{' '}
                        {model.supports_vision
                          ? pick({ zh: '支持图片', en: 'Vision' })
                          : pick({ zh: '纯文本', en: 'Text only' })}{' '}
                        · {pick({ zh: '推理档位', en: 'Effort' })}{' '}
                        {model.effort_levels.join(' / ') ||
                          pick({ zh: '默认', en: 'Default' })}
                      </p>
                    </div>
                    <SettingsStatusBadge
                      tone={model.available ? 'ready' : 'error'}
                    >
                      {model.available
                        ? pick({ zh: '已就绪', en: 'Ready' })
                        : pick({ zh: '不可用', en: 'Unavailable' })}
                    </SettingsStatusBadge>
                  </div>
                )}
              />
            ) : (
              <div className="px-4 py-4 text-[12px] text-muted-foreground">
                {pick({
                  zh: '暂无探测到的模型。',
                  en: 'No models detected yet.',
                })}
              </div>
            )}
          </SettingsGroup>

          <WhereToChange>
            {pick({
              zh: '本地模型目录位于 $ELLO_HOME/models.json，外部 CLI 引擎模型由 POST /v1/harnesses/probe 动态探测。',
              en: 'Local model definitions live in $ELLO_HOME/models.json; external CLI engine models are probed via POST /v1/harnesses/probe.',
            })}
          </WhereToChange>
        </>
      )}
    </div>
  );
}
