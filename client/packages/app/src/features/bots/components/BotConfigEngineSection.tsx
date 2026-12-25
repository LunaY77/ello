import { Check } from 'lucide-react';
import { useMemo, useState } from 'react';

import {
  getModelsForHarness,
  resolveEffectiveEffortStop,
} from './bot-config-helpers';
import type {
  BotConfigEffortStop,
  BotConfigHarnessOption,
  BotConfigModelOption,
  BotConfigProfile,
  BotConfigProfilePatch,
} from './bot-config-types';
import {
  HarnessCommandPicker,
  ModelCommandPicker,
} from './BotConfigCommandPickers';

import { useChromeI18n } from '@/components/layouts/chrome';
import { cn } from '@/utils/cn';

const DEFAULT_SUPPORTED_EFFORTS: readonly BotConfigEffortStop[] = [
  'none',
  'low',
  'medium',
  'high',
  'xhigh',
];

const EFFORT_STOPS: readonly {
  readonly id: BotConfigEffortStop;
  readonly label: { readonly zh: string; readonly en: string };
}[] = [
  { id: 'none', label: { zh: '关闭', en: 'Off' } },
  { id: 'low', label: { zh: '低', en: 'Low' } },
  { id: 'medium', label: { zh: '中', en: 'Medium' } },
  { id: 'high', label: { zh: '高', en: 'High' } },
  { id: 'xhigh', label: { zh: '极高', en: 'XHigh' } },
];

export interface BotConfigEngineSectionProps {
  readonly profile: BotConfigProfile;
  readonly harnesses: readonly BotConfigHarnessOption[];
  readonly models: readonly BotConfigModelOption[];
  readonly initialHarnessPickerOpen?: boolean;
  readonly initialModelPickerOpen?: boolean;
  readonly savedVisible?: boolean;
  readonly embedded?: boolean;
  readonly sectionId?: string;
  readonly onUpdateProfile: (patch: BotConfigProfilePatch) => void;
}

/**
 * 2. `引擎与模型`（Engine & Model）单栏表单（`max-w-[680px]`）：
 * - 品牌图标可扩展执行引擎弹层（`460px`）与 38+ 模型可搜索分组弹层（`460px`）互斥展开；
 * - 展开期间对下层表单施加柔和视觉景深聚焦；
 * - 真实对齐 `default_effort`、`default_fast`（仅支持 fast 的模型显示）与 `fallback_model`（支持搜索或留空）。
 */
export function BotConfigEngineSection({
  profile,
  harnesses,
  models,
  initialHarnessPickerOpen = false,
  initialModelPickerOpen = false,
  savedVisible = false,
  embedded = false,
  sectionId,
  onUpdateProfile,
}: BotConfigEngineSectionProps) {
  const { pick } = useChromeI18n();

  const [harnessOpen, setHarnessOpen] = useState(initialHarnessPickerOpen);
  const [modelOpen, setModelOpen] = useState(
    !initialHarnessPickerOpen && initialModelPickerOpen,
  );
  const [fallbackOpen, setFallbackOpen] = useState(false);

  const visibleModels = useMemo(
    () => getModelsForHarness(models, profile.defaultHarnessId),
    [models, profile.defaultHarnessId],
  );

  const activeModel = useMemo(
    () =>
      visibleModels.find((m) => m.id === profile.defaultModel) ??
      models.find((m) => m.id === profile.defaultModel) ??
      visibleModels[0] ??
      models[0] ??
      null,
    [visibleModels, models, profile.defaultModel],
  );

  const supportedEfforts = useMemo(
    () => activeModel?.effortLevels ?? DEFAULT_SUPPORTED_EFFORTS,
    [activeModel],
  );

  const activeEffortStop = resolveEffectiveEffortStop(
    profile.defaultEffort,
    supportedEfforts,
  );

  const handleToggleHarnessOpen = (next: boolean) => {
    setHarnessOpen(next);
    if (next) {
      setModelOpen(false);
      setFallbackOpen(false);
    }
  };

  const handleToggleModelOpen = (next: boolean) => {
    setModelOpen(next);
    if (next) {
      setHarnessOpen(false);
      setFallbackOpen(false);
    }
  };

  const handleToggleFallbackOpen = (next: boolean) => {
    setFallbackOpen(next);
    if (next) {
      setHarnessOpen(false);
      setModelOpen(false);
    }
  };

  const handleSelectHarness = (nextHarnessId: string) => {
    const nextPool = getModelsForHarness(models, nextHarnessId);
    const keepModel = nextPool.some((m) => m.id === profile.defaultModel);
    const nextModel = keepModel
      ? profile.defaultModel
      : (nextPool[0]?.id ?? profile.defaultModel);
    const nextModelObj =
      nextPool.find((m) => m.id === nextModel) ?? nextPool[0];
    const nextEffort = nextModelObj
      ? resolveEffectiveEffortStop(
          profile.defaultEffort,
          nextModelObj.effortLevels,
        )
      : profile.defaultEffort;

    onUpdateProfile({
      defaultHarnessId: nextHarnessId,
      defaultModel: nextModel,
      defaultEffort: nextEffort,
    });
  };

  const handleSelectPrimaryModel = (nextModelId: string | null) => {
    if (!nextModelId) return;
    const nextModelObj = models.find((m) => m.id === nextModelId);
    const nextEffort = nextModelObj
      ? resolveEffectiveEffortStop(
          profile.defaultEffort,
          nextModelObj.effortLevels,
        )
      : profile.defaultEffort;
    onUpdateProfile({
      defaultModel: nextModelId,
      defaultEffort: nextEffort,
      ...(nextModelObj && !nextModelObj.fast ? { defaultFast: false } : {}),
    });
  };

  // 下层表单行轻微景深退让（保持 axe-core 对比度合规：仅在打开弹层时对下方行加轻度柔化）
  const dimAfterHarness = harnessOpen;
  const dimAfterModel = harnessOpen || modelOpen;

  return (
    <div
      id={sectionId}
      data-testid="bot-config-section-engine"
      className={
        embedded
          ? 'scroll-mt-14 border-b border-border-subtle py-8'
          : 'min-h-0 flex-1 overflow-y-auto px-5 pt-5 pb-10 @[840px]:px-9 @[840px]:pt-8 @[840px]:pb-14'
      }
    >
      <div className={embedded ? 'w-full' : 'mx-auto w-full max-w-[680px]'}>
        <div
          className={cn(
            'flex items-center justify-between gap-3 border-b border-border-subtle',
            embedded ? 'pb-3' : 'pb-[18px]',
          )}
        >
          {embedded ? (
            <h2 className="text-base font-semibold tracking-[-0.015em] text-foreground">
              {pick({ zh: '引擎与模型', en: 'Engine & Model' })}
            </h2>
          ) : (
            <h1 className="text-lg font-semibold tracking-[-0.02em] text-foreground">
              {pick({ zh: '引擎与模型', en: 'Engine & Model' })}
            </h1>
          )}
          {embedded ? null : (
            <span
              aria-live="polite"
              className={cn(
                'inline-flex items-center gap-1.5 text-2xs font-medium text-success transition-[opacity] duration-[160ms] ease-[var(--ease-out)]',
                savedVisible ? 'opacity-100' : 'opacity-0',
              )}
            >
              <Check aria-hidden="true" className="size-3.5 stroke-[2.2]" />
              <span>{pick({ zh: '已保存', en: 'Saved' })}</span>
            </span>
          )}
        </div>

        {/* Row 1: 执行引擎 */}
        <div className="flex flex-col gap-2.5 border-b border-border-subtle py-4 @[840px]:flex-row @[840px]:items-center @[840px]:justify-between @[840px]:gap-6 @[840px]:py-5">
          <span className="text-sm font-medium whitespace-nowrap text-foreground @[840px]:w-[156px] @[840px]:flex-none">
            {pick({ zh: '执行引擎', en: 'Execution Engine' })}
          </span>
          <div className="flex min-w-0 flex-1 items-center @[840px]:justify-end">
            <HarnessCommandPicker
              harnesses={harnesses}
              selectedHarnessId={profile.defaultHarnessId}
              open={harnessOpen}
              onOpenChange={handleToggleHarnessOpen}
              onSelect={handleSelectHarness}
              autoFocusOnOpen={!initialHarnessPickerOpen}
            />
          </div>
        </div>

        {/* Row 2: 默认模型 */}
        <div
          data-dimmed={dimAfterHarness ? 'true' : undefined}
          className={cn(
            'flex flex-col gap-2.5 border-b border-border-subtle py-4 transition-[opacity] duration-[160ms] ease-[var(--ease-out)] @[840px]:flex-row @[840px]:items-center @[840px]:justify-between @[840px]:gap-6 @[840px]:py-5',
            dimAfterHarness && 'opacity-70',
          )}
        >
          <span className="text-sm font-medium whitespace-nowrap text-foreground @[840px]:w-[156px] @[840px]:flex-none">
            {pick({ zh: '默认模型', en: 'Default Model' })}
          </span>
          <div className="flex min-w-0 flex-1 items-center @[840px]:justify-end">
            <ModelCommandPicker
              models={visibleModels}
              selectedModelId={profile.defaultModel}
              open={modelOpen}
              onOpenChange={handleToggleModelOpen}
              onSelect={handleSelectPrimaryModel}
              autoFocusOnOpen={!initialModelPickerOpen}
              testIdPrefix="model-picker"
            />
          </div>
        </div>

        {/* Row 3: 推理深度 */}
        <div
          data-dimmed={dimAfterModel ? 'true' : undefined}
          className={cn(
            'flex flex-col gap-2.5 border-b border-border-subtle py-4 transition-[opacity] duration-[160ms] ease-[var(--ease-out)] @[840px]:flex-row @[840px]:items-center @[840px]:justify-between @[840px]:gap-6 @[840px]:py-5',
            dimAfterModel && 'opacity-70',
          )}
        >
          <span className="text-sm font-medium whitespace-nowrap text-foreground @[840px]:w-[156px] @[840px]:flex-none">
            {pick({ zh: '推理深度', en: 'Reasoning Effort' })}
          </span>
          <div className="flex min-w-0 flex-1 items-center @[840px]:justify-end">
            <div
              role="radiogroup"
              aria-label={pick({ zh: '推理深度', en: 'Reasoning Effort' })}
              className="inline-flex max-w-full flex-wrap items-center gap-0.5 rounded-[var(--radius-md)] border border-foreground/[0.07] bg-paper-inset p-[3px]"
            >
              {EFFORT_STOPS.map((stop) => {
                const supported = supportedEfforts.includes(stop.id);
                const selected = activeEffortStop === stop.id;
                return (
                  <button
                    key={stop.id}
                    type="button"
                    role="radio"
                    aria-checked={selected}
                    disabled={!supported}
                    data-testid={`effort-stop-${stop.id}`}
                    onClick={() => {
                      if (!supported) return;
                      onUpdateProfile({ defaultEffort: stop.id });
                    }}
                    className={cn(
                      'ello-press inline-flex h-7 items-center justify-center rounded-[var(--radius-sm)] px-[11px] text-xs whitespace-nowrap transition-[background-color,color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                      !supported && 'cursor-not-allowed opacity-35',
                      supported && 'cursor-pointer',
                      selected
                        ? 'bg-paper font-semibold text-foreground shadow-[var(--shadow-sm)]'
                        : 'font-medium text-muted-foreground pointer-hover:hover:text-foreground',
                    )}
                  >
                    {pick(stop.label)}
                  </button>
                );
              })}
            </div>
          </div>
        </div>

        {/* Row 4: 快速模式（仅当前模型支持 fast 时展示） */}
        {activeModel?.fast ? (
          <div
            data-dimmed={dimAfterModel ? 'true' : undefined}
            data-testid="fast-mode-row"
            className={cn(
              'flex items-center justify-between gap-6 border-b border-border-subtle py-4 transition-[opacity] duration-[160ms] ease-[var(--ease-out)] @[840px]:py-5',
              dimAfterModel && 'opacity-70',
            )}
          >
            <span className="text-sm font-medium whitespace-nowrap text-foreground @[840px]:w-[156px] @[840px]:flex-none">
              {pick({ zh: '快速模式', en: 'Fast Mode' })}
            </span>
            <div className="flex min-w-0 flex-1 items-center justify-end">
              <button
                type="button"
                role="switch"
                data-testid="engine-fast-switch"
                aria-checked={profile.defaultFast}
                aria-label={pick({ zh: '快速模式', en: 'Fast Mode' })}
                onClick={() => {
                  onUpdateProfile({ defaultFast: !profile.defaultFast });
                }}
                className={cn(
                  'relative h-5 w-9 shrink-0 cursor-pointer rounded-full transition-[background-color] duration-[160ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                  profile.defaultFast
                    ? 'bg-foreground'
                    : 'bg-[color-mix(in_srgb,var(--foreground)_16%,var(--paper))]',
                )}
              >
                <span
                  className={cn(
                    'pointer-events-none absolute top-0.5 left-0.5 block size-4 rounded-full bg-paper shadow-[var(--shadow-sm)] transition-[transform] duration-[160ms] ease-[var(--ease-out)]',
                    profile.defaultFast && 'translate-x-4',
                  )}
                />
              </button>
            </div>
          </div>
        ) : null}

        {/* Row 5: 备用回退模型（支持搜索或留空） */}
        <div
          data-dimmed={dimAfterModel ? 'true' : undefined}
          className={cn(
            'flex flex-col gap-2.5 py-4 transition-[opacity] duration-[160ms] ease-[var(--ease-out)] @[840px]:flex-row @[840px]:items-center @[840px]:justify-between @[840px]:gap-6 @[840px]:py-5',
            dimAfterModel && 'opacity-70',
          )}
        >
          <span className="text-sm font-medium whitespace-nowrap text-foreground @[840px]:w-[156px] @[840px]:flex-none">
            {pick({ zh: '备用回退模型', en: 'Fallback Model' })}
          </span>
          <div className="flex min-w-0 flex-1 items-center @[840px]:justify-end">
            <ModelCommandPicker
              models={models}
              selectedModelId={profile.fallbackModel}
              open={fallbackOpen}
              onOpenChange={handleToggleFallbackOpen}
              onSelect={(nextFallback) => {
                onUpdateProfile({ fallbackModel: nextFallback });
              }}
              allowClear
              testIdPrefix="fallback-model-picker"
              emptyTriggerLabel={pick({
                zh: '未设置备用回退模型',
                en: 'No fallback model',
              })}
            />
          </div>
        </div>
      </div>
    </div>
  );
}
