import {
  ChevronDown,
  ChevronRight,
  KeyRound,
  RefreshCw,
  RotateCcw,
  Sparkles,
} from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { toast } from 'sonner';

import {
  matchesSettingsQuery,
  useSettingsSearch,
} from '../model/settings-search';

import { AgySignInCard } from './AgySignInCard';
import {
  CollapsibleSettingsList,
  SettingsGroup,
  SettingsInlineError,
  SettingsSectionHeader,
  SettingsStatusBadge,
  type SettingsStatusTone,
} from './SettingsParts';

import { HarnessIcon } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import {
  queryKeys,
  useAgyAuthStatus,
  useHarnesses,
  useShell,
  useSkills,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  HARNESS_ORDER,
  type AgyAuthStatusResponse,
  type AgySignInIntent,
  type HarnessId,
  type SkillDescriptor,
} from '@/lib/api';
import { formatContextWindow, HARNESS_UI_META } from '@/lib/composer';
import { harnessText } from '@/lib/delegation';
import { describeError } from '@/lib/errors';

export interface EnginesSectionProps {
  /** 供 Storybook / 单测覆盖 Antigravity 登录态与进行中登录流。 */
  agyAuthOverride?: AgyAuthStatusResponse | null;
  /** 默认展开全局 Skills 目录（例如从技能目录链接跳转进入时）。 */
  defaultSkillsExpanded?: boolean;
  /** 默认展开指定引擎的模型列表（供 Storybook 或测试使用）。 */
  defaultExpandedEngineIds?: readonly HarnessId[];
}

function formatSkillSource(
  source: SkillDescriptor['source'],
  pick: (labels: { zh: string; en: string }) => string,
): string {
  switch (source) {
    case 'builtin':
      return pick({ zh: '内置', en: 'Built-in' });
    case 'project':
      return pick({ zh: '项目', en: 'Project' });
    case 'personal':
      return pick({ zh: '个人目录', en: 'Personal' });
    case 'bot':
      return pick({ zh: 'Bot 专属', en: 'Bot' });
    case 'plugin':
      return pick({ zh: '插件', en: 'Plugin' });
    default:
      return String(source);
  }
}

/**
 * 引擎与模型设置分区：
 * - 统一展示已注册执行引擎、CLI 运行时状态与 Antigravity 登录/熔断复位控制面；
 * - 每个引擎行下按需展开其探测到的模型列表（支持长列表 5 行截断与跨分区关键词搜索自动展开）；
 * - 底部折叠收纳全局只读 Skills 目录，避免空壳目录占用一级菜单。
 */
export function EnginesSection({
  agyAuthOverride,
  defaultSkillsExpanded = false,
  defaultExpandedEngineIds = [],
}: EnginesSectionProps) {
  const { pick } = useI18n();
  const shell = useShell();
  const { byId, isError, refetch } = useHarnesses();
  const agyAuthQuery = useAgyAuthStatus(agyAuthOverride === undefined);
  const agyAuth =
    agyAuthOverride !== undefined
      ? agyAuthOverride
      : (agyAuthQuery.data ?? null);
  const { query, sectionMatched } = useSettingsSearch();
  const trimmedQuery = query.trim();

  const [checking, setChecking] = useState(false);
  const [checked, setChecked] = useState(false);
  const [probeError, setProbeError] = useState<string | null>(null);
  const [retryingLoad, setRetryingLoad] = useState(false);
  const [retryingSkills, setRetryingSkills] = useState(false);
  const [resettingBreaker, setResettingBreaker] = useState(false);
  const [expandedEngines, setExpandedEngines] = useState<
    Record<string, boolean>
  >(() => Object.fromEntries(defaultExpandedEngineIds.map((id) => [id, true])));
  const [skillsExpanded, setSkillsExpanded] = useState(defaultSkillsExpanded);
  const [signInPanel, setSignInPanel] = useState<{
    open: boolean;
    intent: AgySignInIntent;
    autoStart: boolean;
  }>({ open: false, intent: 'sign_in', autoStart: false });

  useEffect(() => {
    if (defaultSkillsExpanded) {
      setSkillsExpanded(true);
    }
  }, [defaultSkillsExpanded]);

  const searchMatchesSkills =
    trimmedQuery.length > 0 &&
    !sectionMatched &&
    matchesSettingsQuery(trimmedQuery, 'skills 技能 slash command');
  const effectiveSkillsExpanded = skillsExpanded || searchMatchesSkills;

  const {
    skills,
    isLoading: skillsLoading,
    isError: skillsError,
    refetch: refetchSkills,
  } = useSkills({}, effectiveSkillsExpanded || trimmedQuery.length > 0);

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

  const handleRetrySkills = async () => {
    if (retryingSkills) return;
    setRetryingSkills(true);
    try {
      await refetchSkills();
    } finally {
      setRetryingSkills(false);
    }
  };

  const visibleHarnesses = useMemo(() => {
    if (trimmedQuery.length === 0 || sectionMatched) {
      return HARNESS_ORDER;
    }
    return HARNESS_ORDER.filter((id) => {
      const info = byId.get(id);
      const meta = HARNESS_UI_META[id];
      const engineMatches = matchesSettingsQuery(
        trimmedQuery,
        id,
        meta.label.zh,
        meta.label.en,
        info?.cli_version,
        'engines harness cli google auth 引擎 模型 登录 熔断',
      );
      if (engineMatches) return true;
      return Boolean(
        info?.models.some((m) =>
          matchesSettingsQuery(
            trimmedQuery,
            m.display_name,
            m.model_id,
            'models 模型',
          ),
        ),
      );
    });
  }, [byId, sectionMatched, trimmedQuery]);

  const visibleSkills = useMemo(() => {
    if (trimmedQuery.length === 0 || sectionMatched || searchMatchesSkills) {
      return skills;
    }
    return skills.filter((skill) =>
      matchesSettingsQuery(
        trimmedQuery,
        skill.name,
        skill.slash_command,
        skill.summary,
        skill.description,
        skill.source,
        'skills 技能',
      ),
    );
  }, [searchMatchesSkills, sectionMatched, skills, trimmedQuery]);

  const showSkillsGroup =
    trimmedQuery.length === 0 ||
    sectionMatched ||
    searchMatchesSkills ||
    visibleSkills.length > 0;

  return (
    <div className="flex flex-col gap-5">
      <SettingsSectionHeader
        title={pick({ zh: '引擎与模型', en: 'Engines & Models' })}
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
              className="text-2xs font-medium text-muted-foreground"
            >
              {pick({ zh: '探测完成', en: 'Probe complete' })}
            </span>
          ) : undefined
        }
      >
        {visibleHarnesses.length > 0 ? (
          <ul
            aria-label={pick({ zh: '引擎与模型', en: 'Engines & Models' })}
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
              const models = info?.models ?? [];
              const modelCount = models.length;

              const matchedModels =
                trimmedQuery.length > 0 && !sectionMatched
                  ? models.filter((m) =>
                      matchesSettingsQuery(
                        trimmedQuery,
                        m.display_name,
                        m.model_id,
                      ),
                    )
                  : models;
              const autoExpandForModelSearch =
                trimmedQuery.length > 0 &&
                !sectionMatched &&
                matchedModels.length > 0 &&
                matchedModels.length < models.length;
              const modelsToDisplay = autoExpandForModelSearch
                ? matchedModels
                : models;
              const modelsExpanded =
                modelCount > 0 &&
                (Boolean(expandedEngines[id]) || autoExpandForModelSearch);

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
                  data-testid={`engine-row-${id}`}
                  className="flex flex-col"
                >
                  <div className="flex min-h-[52px] flex-wrap items-center justify-between gap-2.5 px-4 py-2.5">
                    <div className="flex min-w-0 flex-1 items-center gap-2.5">
                      {modelCount > 0 ? (
                        <button
                          type="button"
                          aria-expanded={modelsExpanded}
                          aria-label={pick({
                            zh: `展开 ${meta.label.zh} 模型列表`,
                            en: `Toggle ${meta.label.en} models`,
                          })}
                          data-testid={`engine-models-toggle-${id}`}
                          onClick={() => {
                            setExpandedEngines((prev) => ({
                              ...prev,
                              [id]: !prev[id],
                            }));
                          }}
                          className="inline-flex size-5 shrink-0 items-center justify-center rounded-[var(--radius-xs)] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                        >
                          {modelsExpanded ? (
                            <ChevronDown
                              aria-hidden="true"
                              className="size-3.5"
                            />
                          ) : (
                            <ChevronRight
                              aria-hidden="true"
                              className="size-3.5"
                            />
                          )}
                        </button>
                      ) : (
                        <span
                          aria-hidden="true"
                          className="inline-block size-5 shrink-0"
                        />
                      )}
                      <span
                        aria-hidden="true"
                        className="flex size-7 shrink-0 items-center justify-center rounded-[var(--radius-sm)] border border-border bg-muted/40 text-foreground"
                      >
                        <HarnessIcon engine={id} size={16} />
                      </span>
                      <div className="min-w-0 flex-1">
                        <div className="truncate text-sm font-medium text-foreground">
                          {pick(meta.label)}
                        </div>
                        <div className="mt-0.5 truncate font-mono text-2xs text-muted-foreground tabular-nums">
                          {info?.cli_version ??
                            (isBuiltin
                              ? pick({ zh: '内置内核', en: 'Built-in runtime' })
                              : pick({
                                  zh: '未检测到 CLI',
                                  en: 'CLI not detected',
                                }))}
                          {modelCount > 0
                            ? pick({
                                zh: ` · ${modelCount} 个模型`,
                                en: ` · ${modelCount} models`,
                              })
                            : ''}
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
                          className="h-7 gap-1 px-2 text-2xs"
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
                          className="h-7 gap-1 px-2.5 text-2xs"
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
                          className="h-7 px-2 text-2xs"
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
                    <div className="px-4 pb-3">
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

                  {modelsExpanded && (
                    <div
                      data-testid={`engine-models-panel-${id}`}
                      className="border-t border-border/60 bg-muted/25"
                    >
                      <CollapsibleSettingsList
                        items={modelsToDisplay}
                        limit={5}
                        ariaLabel={pick({
                          zh: `${meta.label.zh} 可用模型`,
                          en: `${meta.label.en} models`,
                        })}
                        testIdPrefix={`engine-models-${id}`}
                        getKey={(model) => `${id}:${model.model_id}`}
                        expandLabel={(remaining) =>
                          pick({
                            zh: `展开其余 ${remaining} 个模型`,
                            en: `Show ${remaining} more models`,
                          })
                        }
                        collapseLabel={pick({ zh: '收起', en: 'Show less' })}
                        renderItem={(model) => (
                          <div className="flex min-h-[44px] items-center justify-between gap-3 py-2 pr-4 pl-11">
                            <div className="min-w-0 flex-1">
                              <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
                                <span className="text-xs font-medium [overflow-wrap:anywhere] text-foreground">
                                  {model.display_name || model.model_id}
                                </span>
                                {model.display_name &&
                                  model.display_name !== model.model_id && (
                                    <span className="font-mono text-2xs [overflow-wrap:anywhere] text-muted-foreground">
                                      {model.model_id}
                                    </span>
                                  )}
                              </div>
                              <p className="mt-0.5 text-2xs text-muted-foreground tabular-nums">
                                {pick({ zh: '上下文', en: 'Context' })}{' '}
                                {formatContextWindow(model.context_window)} ·{' '}
                                {model.supports_vision
                                  ? pick({ zh: '支持图片', en: 'Vision' })
                                  : pick({ zh: '纯文本', en: 'Text only' })}
                                {model.effort_levels.length > 0
                                  ? ` · ${model.effort_levels.join(' / ')}`
                                  : ''}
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
                    </div>
                  )}
                </li>
              );
            })}
          </ul>
        ) : null}
      </SettingsGroup>

      {/* 全局只读 Skills 目录（默认折叠，按需展开） */}
      {showSkillsGroup && (
        <SettingsGroup
          title={pick({ zh: '全局 Skills 目录', en: 'Global Skills' })}
        >
          <div data-testid="engines-skills-section">
            <button
              type="button"
              aria-expanded={effectiveSkillsExpanded}
              data-testid="engines-skills-toggle"
              onClick={() => {
                setSkillsExpanded((prev) => !prev);
              }}
              className="flex min-h-[44px] w-full items-center justify-between gap-3 px-4 py-2.5 text-left transition-colors hover:bg-accent/40 focus-visible:outline-2 focus-visible:outline-ring"
            >
              <span className="flex min-w-0 items-center gap-2 text-sm font-medium text-foreground">
                {effectiveSkillsExpanded ? (
                  <ChevronDown
                    aria-hidden="true"
                    className="size-3.5 shrink-0 text-muted-foreground"
                  />
                ) : (
                  <ChevronRight
                    aria-hidden="true"
                    className="size-3.5 shrink-0 text-muted-foreground"
                  />
                )}
                <Sparkles
                  aria-hidden="true"
                  className="size-3.5 shrink-0 text-muted-foreground"
                />
                <span>
                  {pick({ zh: '可用 Skills', en: 'Available skills' })}
                </span>
              </span>
              <span className="font-mono text-2xs text-muted-foreground tabular-nums">
                {effectiveSkillsExpanded
                  ? visibleSkills.length
                  : pick({ zh: '展开查看', en: 'Expand' })}
              </span>
            </button>

            {effectiveSkillsExpanded && (
              <div className="border-t border-border/60">
                {skillsError ? (
                  <SettingsInlineError
                    message={pick({
                      zh: '读取 Skills 列表失败。',
                      en: 'Failed to load skills.',
                    })}
                    retrying={retryingSkills}
                    retryLabel={pick({ zh: '重试', en: 'Retry' })}
                    onRetry={() => {
                      void handleRetrySkills();
                    }}
                  />
                ) : skillsLoading ? (
                  <div className="flex flex-col gap-2.5 p-4" aria-busy="true">
                    <Skeleton className="h-4 w-48" />
                    <Skeleton className="h-4 w-64" />
                  </div>
                ) : visibleSkills.length > 0 ? (
                  <CollapsibleSettingsList
                    items={visibleSkills}
                    limit={8}
                    ariaLabel={pick({ zh: 'Skills 列表', en: 'Skills list' })}
                    testIdPrefix="skills"
                    getKey={(skill) => skill.id}
                    getItemAriaLabel={(skill) => skill.name}
                    expandLabel={(remaining) =>
                      pick({
                        zh: `展开其余 ${remaining} 项`,
                        en: `Show ${remaining} more`,
                      })
                    }
                    collapseLabel={pick({ zh: '收起', en: 'Show less' })}
                    renderItem={(skill) => <SkillOverviewRow skill={skill} />}
                  />
                ) : (
                  <div className="px-4 py-4 text-xs text-muted-foreground">
                    {pick({
                      zh: '当前尚未发现可用的 Skills 技能。',
                      en: 'No skills discovered yet.',
                    })}
                  </div>
                )}
              </div>
            )}
          </div>
        </SettingsGroup>
      )}
    </div>
  );
}

function SkillOverviewRow({ skill }: { skill: SkillDescriptor }) {
  const { pick } = useI18n();
  return (
    <div
      data-testid={`skill-row-${skill.id}`}
      className="flex flex-col gap-1.5 px-4 py-3"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <Sparkles
            aria-hidden="true"
            className="size-3.5 shrink-0 text-muted-foreground"
          />
          <span className="truncate text-sm font-medium text-foreground">
            {skill.name}
          </span>
          {skill.slash_command && (
            <span className="rounded-[var(--radius-xs)] bg-muted px-1.5 py-0.5 font-mono text-2xs text-muted-foreground">
              {skill.slash_command}
            </span>
          )}
        </div>
        <SettingsStatusBadge tone="neutral">
          {formatSkillSource(skill.source, pick)}
        </SettingsStatusBadge>
      </div>
      {(skill.summary || skill.description) && (
        <p className="text-xs [overflow-wrap:anywhere] text-muted-foreground">
          {skill.summary || skill.description}
        </p>
      )}
      {skill.harness_ids.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5 pt-0.5 text-2xs text-muted-foreground">
          <span>{pick({ zh: '支持引擎：', en: 'Engines:' })}</span>
          {skill.harness_ids.map((hid) => (
            <span
              key={hid}
              className="inline-flex items-center gap-1 rounded-[var(--radius-xs)] border border-border bg-muted/40 px-1.5 py-0.5 text-2xs text-foreground"
            >
              <HarnessIcon engine={hid} size={11} />
              <span>{harnessText(hid)}</span>
            </span>
          ))}
        </div>
      )}
    </div>
  );
}
