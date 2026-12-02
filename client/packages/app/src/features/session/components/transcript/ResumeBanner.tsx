import {
  AlertTriangle,
  ArrowRightLeft,
  Check,
  CircleAlert,
  Play,
} from 'lucide-react';
import { useId, useState } from 'react';

import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface FallbackModelOption {
  model: string;
  harness: string;
}

export interface ResumeBannerProps {
  kind: 'interrupted' | 'model_unavailable' | 'resolved';
  /** 中断或不可用原因说明。 */
  reason?: string | null;
  /** `model_unavailable` 时当前不可用的模型名称。 */
  unavailableModel?: string | null;
  /** 当前会话使用的 Harness 名称（用于检测跨引擎原地交接提示）。 */
  currentHarness?: string | null;
  /** 可选备选模型清单。 */
  fallbackModels?: readonly FallbackModelOption[];
  /** 正在恢复执行中。 */
  resuming?: boolean;
  /** 恢复失败错误提示。 */
  error?: string | null;
  /** 一键恢复回调：若为 `model_unavailable`，同时传入选定的 `fallbackModel`。 */
  onResume?: (fallbackModel?: FallbackModelOption) => void | Promise<void>;
}

const DEFAULT_FALLBACKS: readonly FallbackModelOption[] = [
  { model: 'Claude Sonnet 5.5', harness: 'Claude Code' },
  { model: 'GPT-5.5 Codex', harness: 'Codex' },
  { model: 'Gemini 4 Flash', harness: 'Antigravity' },
];

/**
 * 中断 / `MODEL_UNAVAILABLE` 结构化恢复横幅（FE-P1-6 / D3 / D12）：
 * - 服务重启中断时一键 `▶ Resume`；
 * - 模型不可用时支持原地切换 `fallback_model` 并诚实标注跨引擎 `Context handoff pending`。
 */
export function ResumeBanner({
  kind,
  reason,
  unavailableModel,
  currentHarness,
  fallbackModels = DEFAULT_FALLBACKS,
  resuming = false,
  error = null,
  onResume,
}: ResumeBannerProps) {
  const { t } = useI18n();
  const selectId = useId();
  const [selectedModel, setSelectedModel] = useState(
    fallbackModels[0]?.model ?? '',
  );

  if (kind === 'resolved') {
    return (
      <div
        data-testid="resume-banner-resolved"
        className="mx-auto w-full max-w-[calc(720rem/14+48rem/14)] px-6 pb-2"
      >
        <div className="flex items-center gap-2 rounded-lg border border-border bg-secondary/40 px-3 py-2 text-xs text-muted-foreground">
          <Check aria-hidden className="size-3.5 shrink-0 text-success" />
          <span>{t('resume.resolved')}</span>
        </div>
      </div>
    );
  }

  const isUnavailable = kind === 'model_unavailable';
  const activeOption =
    fallbackModels.find((item) => item.model === selectedModel) ??
    fallbackModels[0];
  const isCrossHarness =
    isUnavailable &&
    Boolean(currentHarness) &&
    Boolean(activeOption?.harness) &&
    activeOption?.harness !== currentHarness;

  const title = isUnavailable
    ? t('resume.unavailableTitle')
    : t('resume.interruptedTitle');
  const description =
    reason ||
    (isUnavailable
      ? t('resume.unavailableDesc', {
          model: unavailableModel || 'default',
        })
      : t('resume.interruptedDesc'));

  return (
    <div
      role="region"
      aria-label={title}
      data-testid="resume-banner"
      data-resume-kind={kind}
      className="mx-auto w-full max-w-[calc(720rem/14+48rem/14)] px-6 pb-2"
    >
      <div
        className={cn(
          'rounded-lg border px-3.5 py-2.5 text-xs',
          isUnavailable
            ? 'border-destructive/35 bg-destructive/5'
            : 'border-border bg-card',
        )}
      >
        <div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-2.5">
          <div className="flex min-w-[min(100%,240px)] flex-1 items-start gap-2.5">
            {isUnavailable ? (
              <AlertTriangle
                aria-hidden
                className="mt-0.5 size-4 shrink-0 text-destructive"
              />
            ) : (
              <CircleAlert
                aria-hidden
                className="mt-0.5 size-4 shrink-0 text-warning"
              />
            )}
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-2">
                <span className="font-medium text-foreground">{title}</span>
                {isUnavailable && (
                  <span className="font-mono text-2xs text-destructive">
                    MODEL_UNAVAILABLE
                  </span>
                )}
              </div>
              <p className="mt-0.5 leading-relaxed break-words text-muted-foreground">
                {description}
              </p>
            </div>
          </div>

          <div className="flex min-w-0 shrink-0 flex-wrap items-center gap-2">
            {isUnavailable && fallbackModels.length > 0 && (
              <div className="flex min-w-0 items-center gap-1.5">
                <label
                  htmlFor={selectId}
                  className="shrink-0 text-2xs text-muted-foreground"
                >
                  {t('resume.fallbackLabel')}
                </label>
                <select
                  id={selectId}
                  value={activeOption?.model ?? ''}
                  disabled={resuming}
                  onChange={(event) => {
                    setSelectedModel(event.target.value);
                  }}
                  className="h-7 max-w-[200px] min-w-0 rounded-md border border-input bg-background px-2 text-xs text-foreground outline-none focus-visible:border-ring focus-visible:ring-2 focus-visible:ring-ring/30"
                >
                  {fallbackModels.map((option) => (
                    <option key={option.model} value={option.model}>
                      {option.model} ({option.harness})
                    </option>
                  ))}
                </select>
              </div>
            )}

            <Button
              type="button"
              size="xs"
              variant="default"
              disabled={resuming || !onResume}
              onClick={() => {
                if (onResume) {
                  void onResume(isUnavailable ? activeOption : undefined);
                }
              }}
              className="h-7 gap-1.5 px-2.5 text-xs"
            >
              <Play aria-hidden className="size-3 fill-current" />
              <span>
                {resuming
                  ? t('resume.resuming')
                  : isUnavailable && activeOption
                    ? t('resume.actionWithModel', { model: activeOption.model })
                    : t('resume.action')}
              </span>
            </Button>
          </div>
        </div>

        {isCrossHarness && activeOption && currentHarness && (
          <div className="mt-2 flex items-center gap-1.5 border-t border-border/70 pt-2 text-2xs text-muted-foreground">
            <ArrowRightLeft aria-hidden className="size-3 shrink-0" />
            <span>
              {t('resume.handoffPending', {
                from: currentHarness,
                to: activeOption.harness,
              })}
            </span>
          </div>
        )}

        {error && (
          <p role="alert" className="mt-2 text-2xs text-destructive">
            {error}
          </p>
        )}
      </div>
    </div>
  );
}
