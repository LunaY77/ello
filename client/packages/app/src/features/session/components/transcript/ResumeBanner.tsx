import {
  AlertTriangle,
  ArrowRightLeft,
  Check,
  CircleAlert,
  KeyRound,
  Play,
} from 'lucide-react';
import { useId, useState } from 'react';

import { HarnessIcon } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import { AgySignInCard } from '@/features/settings';
import { useI18n } from '@/hooks/use-i18n';
import type { AgyAuthFlowStatus } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface FallbackModelOption {
  model: string;
  harness: string;
}

export interface ResumeBannerProps {
  kind: 'interrupted' | 'model_unavailable' | 'auth_required' | 'resolved';
  /** 中断、不可用或未认证原因说明。 */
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
  /** `auth_required` 场景下供测试/Storybook 注入登录流初始状态。 */
  authFlowOverride?: AgyAuthFlowStatus | null;
  /** `auth_required` 场景下默认是否展开 `<AgySignInCard />`。 */
  authExpandedDefault?: boolean;
  /** `auth_required` 场景下是否已登录完成（供 Storybook 演示登录后一键重试态）。 */
  authSignedInDefault?: boolean;
  /** `auth_required` 场景下供 Storybook / 单测注入固定倒计时基准。 */
  authNowMsOverride?: number;
}

const DEFAULT_FALLBACKS: readonly FallbackModelOption[] = [
  { model: 'Claude Sonnet 5.5', harness: 'Claude Code' },
  { model: 'GPT-5.5 Codex', harness: 'Codex' },
  { model: 'Gemini 4 Flash', harness: 'Antigravity' },
];

/**
 * 中断 / `MODEL_UNAVAILABLE` / `HARNESS_AUTH_REQUIRED` 结构化恢复横幅（FE-P1-6 / D3 / D12 / RFC-1C §2.3）：
 * - 服务重启中断时一键 `▶ Resume`；
 * - 模型不可用时支持原地切换 `fallback_model` 并诚实标注跨引擎 `Context handoff pending`；
 * - Antigravity `-32000` 未登录拦截时就地展开 `<AgySignInCard />`，登录成功后一键重试上一条消息。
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
  authFlowOverride = null,
  authExpandedDefault = false,
  authSignedInDefault = false,
  authNowMsOverride,
}: ResumeBannerProps) {
  const { t, pick } = useI18n();
  const selectId = useId();
  const [selectedModel, setSelectedModel] = useState(
    fallbackModels[0]?.model ?? '',
  );
  const [authExpanded, setAuthExpanded] = useState(authExpandedDefault);
  const [authCompleted, setAuthCompleted] = useState(
    authSignedInDefault || authFlowOverride?.phase === 'signedIn',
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

  if (kind === 'auth_required') {
    const authTitle = authCompleted
      ? pick({
          zh: 'Google 账号已登录，可继续发送',
          en: 'Google account connected',
        })
      : pick({
          zh: 'Antigravity 需要登录 Google 账号',
          en: 'Antigravity requires Google sign-in',
        });

    return (
      <div
        role="region"
        aria-label={authTitle}
        data-testid="resume-banner"
        data-resume-kind="auth_required"
        className="mx-auto w-full max-w-[calc(720rem/14+48rem/14)] px-6 pb-2"
      >
        <div className="rounded-lg border border-border bg-card px-3.5 py-2.5 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
            <div className="flex min-w-[min(100%,220px)] flex-1 items-center gap-2.5">
              {authCompleted ? (
                <Check
                  aria-hidden
                  className="size-4 shrink-0 text-[var(--success)]"
                />
              ) : (
                <HarnessIcon engine="agy" size={16} />
              )}
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-medium text-foreground">
                    {authTitle}
                  </span>
                  {!authCompleted && (
                    <span className="font-mono text-2xs text-muted-foreground">
                      HARNESS_AUTH_REQUIRED
                    </span>
                  )}
                </div>
                {reason && !authCompleted && (
                  <p className="mt-0.5 leading-relaxed [overflow-wrap:anywhere] text-muted-foreground">
                    {reason}
                  </p>
                )}
              </div>
            </div>

            <div className="flex shrink-0 flex-wrap items-center gap-2">
              {authCompleted ? (
                <Button
                  type="button"
                  size="xs"
                  variant="default"
                  loading={resuming}
                  disabled={!onResume}
                  data-testid="resume-auth-retry-btn"
                  onClick={() => {
                    if (onResume) {
                      void onResume(undefined);
                    }
                  }}
                  className="h-7 gap-1.5 px-2.5 text-xs"
                >
                  <Play aria-hidden className="size-3 fill-current" />
                  <span>
                    {resuming
                      ? t('resume.resuming')
                      : pick({
                          zh: '重试上一条消息',
                          en: 'Retry last message',
                        })}
                  </span>
                </Button>
              ) : !authExpanded ? (
                <Button
                  type="button"
                  size="xs"
                  variant="default"
                  data-testid="resume-auth-signin-btn"
                  onClick={() => {
                    setAuthExpanded(true);
                  }}
                  className="h-7 gap-1.5 px-2.5 text-xs"
                >
                  <KeyRound aria-hidden className="size-3" />
                  <span>
                    {pick({
                      zh: '使用 Google 登录',
                      en: 'Sign in with Google',
                    })}
                  </span>
                </Button>
              ) : null}
            </div>
          </div>

          {authExpanded && !authCompleted && (
            <div className="mt-2.5 border-t border-border/70 pt-2.5">
              <AgySignInCard
                compact
                intent="sign_in"
                initialFlow={authFlowOverride}
                autoStart={authFlowOverride === null}
                nowMsOverride={authNowMsOverride}
                onSignedIn={() => {
                  setAuthCompleted(true);
                  setAuthExpanded(false);
                }}
                onCancel={() => {
                  setAuthExpanded(false);
                }}
                className="border-0 bg-transparent p-0"
              />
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
