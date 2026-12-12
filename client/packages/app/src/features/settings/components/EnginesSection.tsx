import { KeyRound, RefreshCw, RotateCcw } from 'lucide-react';
import { useState } from 'react';
import { toast } from 'sonner';

import {
  matchesSettingsQuery,
  useSettingsSearch,
} from '../model/settings-search';

import { AgySignInCard } from './AgySignInCard';
import {
  SettingsGroup,
  SettingsInlineError,
  SettingsSectionHeader,
  SettingsStatusBadge,
  type SettingsStatusTone,
} from './SettingsParts';

import { HarnessIcon } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import {
  queryKeys,
  useAgyAuthStatus,
  useHarnesses,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  HARNESS_ORDER,
  type AgyAuthStatusResponse,
  type AgySignInIntent,
} from '@/lib/api';
import { HARNESS_UI_META } from '@/lib/composer';
import { describeError } from '@/lib/errors';

export interface EnginesSectionProps {
  /** 供 Storybook / 单测覆盖 Antigravity 登录态与进行中登录流。 */
  agyAuthOverride?: AgyAuthStatusResponse | null;
}

/**
 * C31 · 引擎管理：统一迁入 SettingsGroup，动态消费 `GET /v1/harnesses`、
 * `POST /v1/harnesses/probe` 与 Antigravity 登录/熔断复位控制面（RFC-1C §2.3）。
 */
export function EnginesSection({ agyAuthOverride }: EnginesSectionProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const { byId, isError, refetch } = useHarnesses();
  const agyAuthQuery = useAgyAuthStatus(agyAuthOverride === undefined);
  const agyAuth =
    agyAuthOverride !== undefined
      ? agyAuthOverride
      : (agyAuthQuery.data ?? null);
  const { query, sectionMatched } = useSettingsSearch();
  const [checking, setChecking] = useState(false);
  const [checked, setChecked] = useState(false);
  const [probeError, setProbeError] = useState<string | null>(null);
  const [retryingLoad, setRetryingLoad] = useState(false);
  const [resettingBreaker, setResettingBreaker] = useState(false);
  const [signInPanel, setSignInPanel] = useState<{
    open: boolean;
    intent: AgySignInIntent;
    autoStart: boolean;
  }>({ open: false, intent: 'sign_in', autoStart: false });

  const activeServerFlow = agyAuth?.flow ?? null;
  const hasActiveServerFlow =
    activeServerFlow !== null &&
    (activeServerFlow.phase === 'starting' ||
      activeServerFlow.phase === 'waiting' ||
      activeServerFlow.phase === 'verifying');
  const showAgySignInCard = signInPanel.open || hasActiveServerFlow;

  const handleCheckUpdates = async () => {
    if (!shell || checking) return;
    setChecking(true);
    setChecked(false);
    setProbeError(null);
    try {
      const probed = await shell.api.probeHarnesses();
      shell.queryClient.setQueryData(queryKeys.harnesses(), probed);
      await refetch();
      void shell.queryClient.invalidateQueries({
        queryKey: queryKeys.agyAuth(),
      });
      setChecked(true);
    } catch (error) {
      const message = describeError(error).text;
      setProbeError(message);
      toast.error(message);
    } finally {
      setChecking(false);
    }
  };

  const handleResetBreaker = async () => {
    if (!shell || resettingBreaker) return;
    setResettingBreaker(true);
    setProbeError(null);
    try {
      await shell.api.resetAgyCircuitBreaker();
      await Promise.all([
        shell.queryClient.invalidateQueries({
          queryKey: queryKeys.harnesses(),
        }),
        shell.queryClient.invalidateQueries({ queryKey: queryKeys.agyAuth() }),
        shell.queryClient.invalidateQueries({ queryKey: queryKeys.agyQuota() }),
      ]);
      toast.success(
        pick({
          zh: 'Antigravity 熔断器已复位',
          en: 'Antigravity circuit breaker reset',
        }),
      );
    } catch (error) {
      const message = describeError(error).text;
      setProbeError(message);
      toast.error(message);
    } finally {
      setResettingBreaker(false);
    }
  };

  const handleRetryLoad = async () => {
    if (retryingLoad) return;
    setRetryingLoad(true);
    try {
      await refetch();
    } finally {
      setRetryingLoad(false);
    }
  };

  const visibleHarnesses =
    query.trim().length > 0 && !sectionMatched
      ? HARNESS_ORDER.filter((id) => {
          const info = byId.get(id);
          const meta = HARNESS_UI_META[id];
          return matchesSettingsQuery(
            query,
            id,
            meta.label.zh,
            meta.label.en,
            info?.cli_version,
            'engines harness cli google auth 引擎 登录 熔断',
          );
        })
      : HARNESS_ORDER;

  return (
    <div className="flex flex-col gap-5">
      <SettingsSectionHeader
        title={t('settings.engines')}
        description={pick({
          zh: '查看本机可用的推理引擎与 CLI 运行时状态，按需重新探测可用模型。',
          en: 'Inspect available execution harnesses and local CLI runtimes, or re-probe installed models.',
        })}
        actions={
          <Button
            type="button"
            variant="outline"
            size="sm"
            loading={checking}
            onClick={() => {
              void handleCheckUpdates();
            }}
          >
            <RefreshCw aria-hidden="true" className="size-3.5" />
            <span>{pick({ zh: '重新探测引擎', en: 'Probe engines' })}</span>
          </Button>
        }
      />

      {isError && (
        <SettingsGroup title={pick({ zh: '读取失败', en: 'Load failed' })}>
          <SettingsInlineError
            message={pick({
              zh: '读取引擎列表失败。',
              en: 'Failed to load engine list.',
            })}
            retrying={retryingLoad}
            retryLabel={pick({ zh: '重试', en: 'Retry' })}
            onRetry={() => {
              void handleRetryLoad();
            }}
          />
        </SettingsGroup>
      )}

      {probeError && (
        <SettingsGroup title={pick({ zh: '探测异常', en: 'Probe error' })}>
          <SettingsInlineError
            message={pick({
              zh: '重新探测引擎失败',
              en: 'Engine probe failed',
            })}
            detail={probeError}
            retrying={checking}
            retryLabel={pick({ zh: '重试', en: 'Retry' })}
            onRetry={() => {
              void handleCheckUpdates();
            }}
          />
        </SettingsGroup>
      )}

      <SettingsGroup
        title={pick({ zh: '已注册引擎', en: 'Registered engines' })}
        actions={
          checked ? (
            <span
              role="status"
              className="text-[11px] font-medium text-muted-foreground"
            >
              {pick({ zh: '探测完成', en: 'Probe complete' })}
            </span>
          ) : undefined
        }
      >
        {visibleHarnesses.length > 0 ? (
          <ul
            aria-label={t('settings.engines')}
            className="divide-y divide-border/70"
          >
            {visibleHarnesses.map((id) => {
              const info = byId.get(id);
              const meta = HARNESS_UI_META[id];
              const isBuiltin = id === 'native';
              const isAgy = id === 'agy';
              const circuitBreakerOpen =
                isAgy && info?.circuit_breaker?.state === 'open';
              const agyAuthenticated = isAgy
                ? (agyAuth?.authenticated ?? info?.authenticated ?? null)
                : null;
              const unhealthy = Boolean(
                info && info.installed && !info.healthy,
              );
              const ready = isBuiltin
                ? !unhealthy
                : Boolean(info && info.installed && info.healthy);
              const modelCount = info ? info.models.length : 0;

              let badgeTone: SettingsStatusTone = unhealthy
                ? 'error'
                : ready
                  ? 'ready'
                  : 'neutral';
              let badgeLabel = unhealthy
                ? pick({ zh: '异常', en: 'Unhealthy' })
                : isBuiltin
                  ? pick({ zh: '已就绪 · 内置', en: 'Ready · Built-in' })
                  : ready
                    ? pick({ zh: '已就绪', en: 'Ready' })
                    : pick({ zh: '未配置', en: 'Not installed' });

              if (isAgy) {
                if (circuitBreakerOpen) {
                  badgeTone = 'error';
                  badgeLabel = pick({ zh: 'ToS 熔断', en: 'ToS tripped' });
                } else if (info && !info.installed) {
                  badgeTone = 'neutral';
                  badgeLabel = pick({ zh: '未配置', en: 'Not installed' });
                } else if (agyAuthenticated === false) {
                  badgeTone = 'neutral';
                  badgeLabel = pick({ zh: '未登录', en: 'Signed out' });
                } else if (unhealthy) {
                  badgeTone = 'error';
                  badgeLabel = pick({ zh: '异常', en: 'Unhealthy' });
                } else if (agyAuthenticated === true) {
                  badgeTone = 'ready';
                  badgeLabel = pick({ zh: '已登录', en: 'Signed in' });
                }
              }

              const canOperateAgy = isAgy && Boolean(info?.installed);

              return (
                <li
                  key={id}
                  data-testid={isAgy ? 'engine-row-agy' : undefined}
                  className="flex flex-col px-4 py-2.5"
                >
                  <div className="flex min-h-[36px] flex-wrap items-center justify-between gap-2.5">
                    <div className="flex min-w-0 flex-1 items-center gap-3">
                      <span
                        aria-hidden="true"
                        className="flex size-7 shrink-0 items-center justify-center rounded-[6px] border border-border bg-muted/40 text-foreground"
                      >
                        <HarnessIcon engine={id} size={16} />
                      </span>
                      <div className="min-w-0 flex-1">
                        <div className="truncate text-[13px] font-medium text-foreground">
                          {pick(meta.label)}
                        </div>
                        <div className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground tabular-nums">
                          {info?.cli_version ??
                            (isBuiltin
                              ? pick({ zh: '内置内核', en: 'Built-in runtime' })
                              : pick({
                                  zh: '未检测到 CLI',
                                  en: 'CLI not detected',
                                }))}
                          {modelCount > 0 ? ` · ${modelCount} models` : ''}
                          {info?.upgrade_available && info.latest_version
                            ? ` · ↑ ${info.latest_version}`
                            : ''}
                        </div>
                      </div>
                    </div>

                    <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                      {canOperateAgy && circuitBreakerOpen && (
                        <Button
                          type="button"
                          variant="outline"
                          size="xs"
                          loading={resettingBreaker}
                          data-testid="agy-reset-breaker-btn"
                          onClick={() => {
                            void handleResetBreaker();
                          }}
                          className="h-7 gap-1 px-2 text-[11px]"
                        >
                          <RotateCcw aria-hidden="true" className="size-3" />
                          <span>
                            {pick({ zh: '复位熔断器', en: 'Reset breaker' })}
                          </span>
                        </Button>
                      )}

                      {canOperateAgy && agyAuthenticated !== true && (
                        <Button
                          type="button"
                          variant={
                            agyAuthenticated === false ? 'default' : 'outline'
                          }
                          size="xs"
                          data-testid="agy-engines-signin-btn"
                          onClick={() => {
                            setSignInPanel({
                              open: true,
                              intent: 'sign_in',
                              autoStart: true,
                            });
                          }}
                          className="h-7 gap-1 px-2.5 text-[11px]"
                        >
                          <KeyRound aria-hidden="true" className="size-3" />
                          <span>
                            {pick({
                              zh: '使用 Google 登录',
                              en: 'Sign in with Google',
                            })}
                          </span>
                        </Button>
                      )}

                      {canOperateAgy && agyAuthenticated === true && (
                        <Button
                          type="button"
                          variant="outline"
                          size="xs"
                          data-testid="agy-engines-switch-btn"
                          onClick={() => {
                            setSignInPanel({
                              open: true,
                              intent: 'change_account',
                              autoStart: true,
                            });
                          }}
                          className="h-7 px-2 text-[11px]"
                        >
                          {pick({ zh: '切换账号', en: 'Switch account' })}
                        </Button>
                      )}

                      <SettingsStatusBadge tone={badgeTone}>
                        {badgeLabel}
                      </SettingsStatusBadge>
                    </div>
                  </div>

                  {isAgy && showAgySignInCard && (
                    <div className="mt-2.5">
                      <AgySignInCard
                        intent={activeServerFlow?.intent ?? signInPanel.intent}
                        initialFlow={
                          agyAuthOverride !== undefined
                            ? activeServerFlow
                            : null
                        }
                        autoStart={
                          signInPanel.autoStart && !hasActiveServerFlow
                        }
                        onSignedIn={() => {
                          setSignInPanel((prev) => ({
                            ...prev,
                            open: false,
                            autoStart: false,
                          }));
                          toast.success(
                            pick({
                              zh: 'Google 账号登录成功',
                              en: 'Google account signed in',
                            }),
                          );
                        }}
                        onCancel={() => {
                          setSignInPanel((prev) => ({
                            ...prev,
                            open: false,
                            autoStart: false,
                          }));
                        }}
                      />
                    </div>
                  )}
                </li>
              );
            })}
          </ul>
        ) : null}
      </SettingsGroup>
    </div>
  );
}
