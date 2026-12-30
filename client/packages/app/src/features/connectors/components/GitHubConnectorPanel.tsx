import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  GitBranch,
  RefreshCw,
  ShieldAlert,
} from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { toast } from 'sonner';

import { BotAvatar } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';
import { useBots, useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  isBotColorToken,
  isBotIconName,
  type Bot,
  type Connector,
  type ConnectorAuditLogItem,
  type ConnectorAuditOutcome,
  type GitHubBotPolicyMode,
  type GitHubConnectorPolicy,
  type GitHubConnectorStatusView,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { cn } from '@/utils/cn';

type AuditOutcomeFilter = 'all' | 'allowed' | 'denied';

const ALL_BOTS_FILTER_VALUE = '__all__';

function formatAuditTime(raw: string): string {
  const trimmed = raw.trim();
  if (/^\d{2}:\d{2}:\d{2}$/.test(trimmed)) return trimmed;
  const parsed = new Date(trimmed);
  if (Number.isNaN(parsed.getTime())) return trimmed.slice(0, 8) || '—';
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${pad(parsed.getHours())}:${pad(parsed.getMinutes())}:${pad(parsed.getSeconds())}`;
}

function stripAtPrefix(raw: string | null | undefined): string {
  if (!raw) return '';
  return raw.trim().replace(/^@+/, '');
}

export interface GitHubConnectorPanelProps {
  connector: Connector;
  /** 可选注入当前工作区 Bot 列表（缺省自动消费 `useBots`）。 */
  bots?: readonly Bot[];
  /** 可选注入静态状态（供 Storybook 与单测确定性渲染）。 */
  initialStatus?: GitHubConnectorStatusView;
  /** 可选注入静态 GitHub Bot 授权策略（供 Storybook 与单测确定性渲染）。 */
  initialPolicy?: GitHubConnectorPolicy;
  /** 可选注入静态审计日志列表（供 Storybook 与单测确定性渲染）。 */
  initialAuditLogs?: readonly ConnectorAuditLogItem[];
  /** 可选外部策略变更回调（供 Storybook 与单测断言）。 */
  onPolicyChange?: (policy: GitHubConnectorPolicy) => Promise<void> | void;
  /** 是否默认展开调用审计记录（默认折叠，按需展开）。 */
  defaultAuditExpanded?: boolean;
}

/**
 * GitHub 连接器专属自检、按 Bot 粒度授权与调用审计面板：
 * - 上半区：认证账号、Scope 校验、免配额 `GET /rate_limit` 水位条与 SSH Alias 仓库映射；
 * - 分区 A：`Bot 授权范围`（`全部 Bot | 指定 Bot` 分段器 + Bot 开关列表，零控件下灰色副文案，纯 Bot 名零 `@`）；
 * - 分区 B：`调用审计记录`（默认折叠，展开后展示状态胶囊筛选 + Bot 下拉筛选 + 刷新钮 + 5 列等宽对齐审计表）。
 */
export function GitHubConnectorPanel({
  connector,
  bots: botsProp,
  initialStatus,
  initialPolicy,
  initialAuditLogs,
  onPolicyChange,
  defaultAuditExpanded = false,
}: GitHubConnectorPanelProps) {
  const { pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();
  const { bots: fetchedBots } = useBots({ include_paused: true });
  const bots = botsProp ?? fetchedBots;

  const [accountsExpanded, setAccountsExpanded] = useState(false);
  const [auditExpanded, setAuditExpanded] = useState(defaultAuditExpanded);
  const [outcomeFilter, setOutcomeFilter] = useState<AuditOutcomeFilter>('all');
  const [botFilter, setBotFilter] = useState<string>(ALL_BOTS_FILTER_VALUE);
  const [optimisticPolicy, setOptimisticPolicy] =
    useState<GitHubConnectorPolicy | null>(null);
  const [savingPolicy, setSavingPolicy] = useState(false);

  const statusQuery = useQuery<GitHubConnectorStatusView>({
    queryKey: ['connectors', connector.id, 'github', 'status'],
    queryFn: ({ signal }) => {
      if (!shell) {
        throw new Error('Shell unavailable');
      }
      return shell.api.getGitHubConnectorStatus(connector.id, signal);
    },
    enabled: Boolean(shell) && initialStatus === undefined,
    initialData: initialStatus,
    staleTime: 30_000,
  });

  const policyQuery = useQuery<GitHubConnectorPolicy>({
    queryKey: ['connectors', 'github', 'policy'],
    queryFn: ({ signal }) => {
      if (!shell) {
        throw new Error('Shell unavailable');
      }
      return shell.api.getGitHubConnectorPolicy(signal);
    },
    enabled: Boolean(shell) && initialPolicy === undefined,
    initialData: initialPolicy,
    staleTime: 30_000,
  });

  const auditLogsQuery = useQuery<readonly ConnectorAuditLogItem[]>({
    queryKey: ['connectors', 'audit-logs', 'github', outcomeFilter, botFilter],
    queryFn: async ({ signal }) => {
      if (!shell) {
        throw new Error('Shell unavailable');
      }
      const res = await shell.api.listConnectorAuditLogs(
        {
          kind: 'github',
          ...(outcomeFilter !== 'all' ? { outcome: outcomeFilter } : {}),
          ...(botFilter !== ALL_BOTS_FILTER_VALUE ? { bot_id: botFilter } : {}),
          limit: 50,
        },
        signal,
      );
      return res.items;
    },
    enabled: Boolean(shell) && initialAuditLogs === undefined,
    initialData: initialAuditLogs,
    staleTime: 15_000,
  });

  useEffect(() => {
    if (policyQuery.data && !savingPolicy) {
      setOptimisticPolicy(null);
    }
  }, [policyQuery.data, savingPolicy]);

  const policy: GitHubConnectorPolicy = optimisticPolicy ??
    policyQuery.data ?? {
      mode: 'all',
      allowed_bot_ids: [...connector.allowed_bot_ids],
    };

  const botById = useMemo(() => {
    const map = new Map<string, Bot>();
    for (const bot of bots) {
      map.set(bot.id, bot);
    }
    return map;
  }, [bots]);

  const visibleAuditLogs = useMemo(() => {
    const rawItems = auditLogsQuery.data ?? [];
    if (initialAuditLogs === undefined) {
      return rawItems;
    }
    return rawItems.filter((item) => {
      if (outcomeFilter !== 'all' && item.outcome !== outcomeFilter) {
        return false;
      }
      if (botFilter !== ALL_BOTS_FILTER_VALUE) {
        const matchedId = item.bot_id ?? '';
        if (matchedId !== botFilter) return false;
      }
      return true;
    });
  }, [auditLogsQuery.data, botFilter, initialAuditLogs, outcomeFilter]);

  const commitPolicy = async (nextPolicy: GitHubConnectorPolicy) => {
    const previous = policy;
    setOptimisticPolicy(nextPolicy);
    setSavingPolicy(true);
    try {
      if (onPolicyChange) {
        await onPolicyChange(nextPolicy);
      } else if (shell) {
        const saved = await shell.api.putGitHubConnectorPolicy(nextPolicy);
        queryClient.setQueryData<GitHubConnectorPolicy>(
          ['connectors', 'github', 'policy'],
          saved,
        );
      }
    } catch (error: unknown) {
      setOptimisticPolicy(previous);
      toast.error(describeError(error).text);
    } finally {
      setSavingPolicy(false);
    }
  };

  const handlePolicyModeChange = (nextMode: GitHubBotPolicyMode) => {
    if (nextMode === policy.mode) return;
    // 最小权限原则（fail-closed）：切到「指定 Bot」时沿用当前策略白名单，空集合保持 `[]` 由用户显式开启
    void commitPolicy({
      mode: nextMode,
      allowed_bot_ids: [...policy.allowed_bot_ids],
    });
  };

  const handleToggleAllowedBot = (botId: string, nextChecked: boolean) => {
    const set = new Set(policy.allowed_bot_ids);
    if (nextChecked) {
      set.add(botId);
    } else {
      set.delete(botId);
    }
    void commitPolicy({
      mode: 'allowlist',
      allowed_bot_ids: [...set],
    });
  };

  const status = statusQuery.data;

  const handleCopyCommand = async (cmd: string) => {
    try {
      await navigator.clipboard.writeText(cmd);
      toast.success(
        pick({ zh: '已复制修复命令', en: 'Refresh command copied' }),
      );
    } catch {
      toast.error(pick({ zh: '复制失败', en: 'Copy failed' }));
    }
  };

  if (statusQuery.isLoading && !status) {
    return (
      <div
        data-testid="github-connector-panel"
        className="border-t border-border px-4 py-3 text-xs text-muted-foreground"
      >
        {pick({ zh: '正在探测本机 GitHub 状态…', en: 'Probing local GitHub…' })}
      </div>
    );
  }

  if (!status) {
    return null;
  }

  const authLabel =
    status.auth_mode === 'gh_cli'
      ? 'gh CLI'
      : status.auth_mode === 'pat'
        ? 'PAT'
        : 'GitHub App';

  const accountSummary = status.active_user
    ? `${authLabel} · @${status.active_user} (${status.host})`
    : `${authLabel} · ${status.host}`;

  const quota = status.rate_limit;
  const quotaRatio =
    quota && quota.limit > 0
      ? Math.max(
          0,
          Math.min(100, Math.round((quota.remaining / quota.limit) * 100)),
        )
      : 0;
  const quotaBarTone =
    quota?.degraded || quotaRatio < 10 ? 'bg-destructive' : 'bg-success';

  const refreshEntries = Object.entries(status.refresh_commands);
  const accounts = status.accounts;
  const scopeChecks = status.scope_checks;
  const repoMappings = status.repo_mappings;

  const outcomeDisplay = (outcome: ConnectorAuditOutcome) => {
    if (outcome === 'allowed') {
      return {
        dotClass: 'bg-success',
        textClass: 'text-success',
        label: pick({ zh: '已放行', en: 'Allowed' }),
      };
    }
    if (outcome === 'denied') {
      return {
        dotClass: 'bg-destructive',
        textClass: 'text-destructive',
        label: pick({ zh: '已拦截', en: 'Denied' }),
      };
    }
    return {
      dotClass: 'bg-muted-foreground/60',
      textClass: 'text-muted-foreground',
      label: pick({ zh: '失败', en: 'Error' }),
    };
  };

  return (
    <div
      data-testid="github-connector-panel"
      className="flex flex-col gap-3 border-t border-border px-4 py-3 text-xs"
    >
      {/* Row 1: Auth mode & active account(s) */}
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-[140px_1fr] sm:items-center">
        <span className="text-muted-foreground">
          {pick({ zh: '认证与账号', en: 'Account' })}
        </span>
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <span className="truncate font-mono text-foreground">
            {accountSummary}
          </span>
          {accounts.length > 1 && (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              aria-expanded={accountsExpanded}
              onClick={() => {
                setAccountsExpanded((prev) => !prev);
              }}
              className="h-6 gap-1 px-1.5 text-2xs"
            >
              <span>
                {pick({
                  zh: `${accounts.length} 个账号`,
                  en: `${accounts.length} accounts`,
                })}
              </span>
              <ChevronDown
                className={cn(
                  'size-3 transition-transform',
                  accountsExpanded && 'rotate-180',
                )}
              />
            </Button>
          )}
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={pick({
              zh: '刷新 GitHub 诊断',
              en: 'Refresh GitHub status',
            })}
            onClick={() => {
              void statusQuery.refetch().then(() => {
                void queryClient.invalidateQueries({
                  queryKey: ['connectors'],
                });
              });
            }}
            className="ml-auto text-muted-foreground hover:text-foreground"
          >
            <RefreshCw
              className={cn('size-3', statusQuery.isFetching && 'animate-spin')}
            />
          </Button>
        </div>
      </div>

      {accountsExpanded && accounts.length > 1 && (
        <ul className="flex flex-wrap gap-1.5 sm:pl-[148px]">
          {accounts.map((acc) => (
            <li
              key={`${acc.host}:${acc.user}`}
              className="inline-flex h-6 items-center gap-1.5 rounded-full border border-border bg-secondary px-2.5 font-mono text-2xs text-foreground"
            >
              <span>@{acc.user}</span>
              <span className="text-muted-foreground">{acc.host}</span>
              {acc.active && (
                <Check aria-hidden="true" className="size-3 text-success" />
              )}
              {!acc.token_valid && (
                <ShieldAlert
                  aria-hidden="true"
                  className="size-3 text-destructive"
                />
              )}
            </li>
          ))}
        </ul>
      )}

      {/* Row 2: Scope checklist + copy refresh command */}
      {scopeChecks.length > 0 && (
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-[140px_1fr] sm:items-start">
          <span className="pt-0.5 text-muted-foreground">
            {pick({ zh: '权限 Scope', en: 'Scopes' })}
          </span>
          <div className="flex flex-col gap-1.5">
            <div className="flex flex-wrap items-center gap-1.5">
              {scopeChecks.map((item) => (
                <span
                  key={item.scope}
                  data-scope={item.scope}
                  data-present={item.present ? 'true' : 'false'}
                  className={cn(
                    'inline-flex h-5 items-center gap-1 rounded-[var(--radius-sm)] border px-1.5 font-mono text-2xs',
                    item.present
                      ? 'border-border bg-diff-add-bg text-diff-add-fg'
                      : item.required
                        ? 'border-destructive/40 bg-destructive/10 text-destructive'
                        : 'border-border bg-secondary text-muted-foreground',
                  )}
                >
                  {item.present ? (
                    <Check aria-hidden="true" className="size-2.5 shrink-0" />
                  ) : (
                    <ShieldAlert
                      aria-hidden="true"
                      className="size-2.5 shrink-0"
                    />
                  )}
                  <span>{item.scope}</span>
                </span>
              ))}
            </div>
            {refreshEntries.map(([host, cmd]) => (
              <div
                key={host}
                className="flex items-center gap-2 rounded-md border border-border bg-secondary/60 px-2 py-1"
              >
                <code className="min-w-0 flex-1 truncate font-mono text-2xs text-foreground">
                  {cmd}
                </code>
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  onClick={() => {
                    void handleCopyCommand(cmd);
                  }}
                  className="h-5 shrink-0 gap-1 px-1.5 text-2xs"
                >
                  <Copy className="size-3" />
                  <span>{pick({ zh: '复制', en: 'Copy' })}</span>
                </Button>
              </div>
            ))}
          </div>
        </div>
      )}

      {/* Row 3: Zero-cost GET /rate_limit quota bar */}
      {quota && (
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-[140px_1fr] sm:items-center">
          <span className="text-muted-foreground">
            {pick({ zh: 'API 配额水位', en: 'Rate limit' })}
          </span>
          <div className="flex min-w-0 items-center gap-3">
            <div
              role="progressbar"
              aria-label={pick({
                zh: 'GitHub Core API 剩余配额',
                en: 'GitHub Core API remaining quota',
              })}
              aria-valuenow={quota.remaining}
              aria-valuemin={0}
              aria-valuemax={quota.limit}
              className="h-1.5 min-w-[96px] flex-1 overflow-hidden rounded-full bg-secondary"
            >
              <div
                className={cn(
                  'h-full rounded-full transition-[width] duration-150',
                  quotaBarTone,
                )}
                style={{ width: `${quotaRatio}%` }}
              />
            </div>
            <span className="shrink-0 font-mono text-2xs text-foreground tabular-nums">
              {quota.remaining.toLocaleString()} /{' '}
              {quota.limit.toLocaleString()}
            </span>
          </div>
        </div>
      )}

      {/* Row 4: SSH Alias resolved repository mappings */}
      {repoMappings.length > 0 && (
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-[140px_1fr] sm:items-start">
          <span className="pt-0.5 text-muted-foreground">
            {pick({ zh: '识别仓库', en: 'Repositories' })}
          </span>
          <ul className="flex flex-wrap gap-1.5">
            {repoMappings.map((mapping) => (
              <li
                key={`${mapping.project_id}:${mapping.full_name}`}
                className="inline-flex h-5 max-w-full items-center gap-1 rounded-[var(--radius-sm)] border border-border bg-secondary px-2 font-mono text-2xs text-foreground"
              >
                <GitBranch
                  aria-hidden="true"
                  className="size-2.5 shrink-0 text-muted-foreground"
                />
                <span className="truncate">{mapping.full_name}</span>
                {mapping.aliased && (
                  <span className="shrink-0 text-muted-foreground">
                    ({mapping.raw_host}→{mapping.resolved_host})
                  </span>
                )}
              </li>
            ))}
          </ul>
        </div>
      )}

      {/* Section A: Per-Bot access policy (ZERO gray explanatory sub-lines under controls) */}
      <section
        aria-label={pick({ zh: 'Bot 授权范围', en: 'Bot access scope' })}
        data-testid="github-bot-policy-section"
        className="border-t border-border pt-3"
      >
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-sm font-semibold text-foreground">
            {pick({ zh: 'Bot 授权范围', en: 'Bot access scope' })}
          </h2>
          <div
            role="group"
            aria-label={pick({ zh: 'Bot 授权范围', en: 'Bot access scope' })}
            data-testid="github-policy-mode-toggle"
            className="inline-flex h-7 items-center rounded-[var(--radius-sm)] border border-border bg-muted p-0.5"
          >
            <button
              type="button"
              aria-pressed={policy.mode === 'all'}
              data-testid="github-policy-mode-all"
              onClick={() => {
                handlePolicyModeChange('all');
              }}
              className={cn(
                'inline-flex h-6 items-center rounded-[var(--radius-sm)] px-2.5 text-xs transition-colors focus-visible:outline-2 focus-visible:outline-ring',
                policy.mode === 'all'
                  ? 'bg-popover font-medium text-foreground shadow-xs'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              {pick({ zh: '全部 Bot', en: 'All bots' })}
            </button>
            <button
              type="button"
              aria-pressed={policy.mode === 'allowlist'}
              data-testid="github-policy-mode-allowlist"
              onClick={() => {
                handlePolicyModeChange('allowlist');
              }}
              className={cn(
                'inline-flex h-6 items-center rounded-[var(--radius-sm)] px-2.5 text-xs transition-colors focus-visible:outline-2 focus-visible:outline-ring',
                policy.mode === 'allowlist'
                  ? 'bg-popover font-medium text-foreground shadow-xs'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              {pick({ zh: '指定 Bot', en: 'Selected bots' })}
            </button>
          </div>
        </div>

        {policy.mode === 'allowlist' && (
          <div
            data-testid="github-bot-allowlist"
            className="mt-2.5 divide-y divide-border/70 overflow-hidden rounded-[var(--radius-md)] border border-border bg-card"
          >
            {bots.length === 0 ? (
              <div className="px-3 py-4 text-center text-xs text-muted-foreground">
                {pick({ zh: '暂无可授权的 Bot', en: 'No bots available' })}
              </div>
            ) : (
              bots.map((bot) => {
                const pureName = stripAtPrefix(bot.name) || bot.id;
                const allowed = policy.allowed_bot_ids.includes(bot.id);
                const roleLabel = bot.role.trim();
                return (
                  <div
                    key={bot.id}
                    data-testid={`github-bot-acl-row-${bot.id}`}
                    className="flex h-10 items-center justify-between gap-3 px-3"
                  >
                    <div className="flex min-w-0 flex-1 items-center gap-2.5">
                      <BotAvatar
                        botId={bot.id}
                        icon={isBotIconName(bot.icon) ? bot.icon : undefined}
                        color={
                          isBotColorToken(bot.color) ? bot.color : 'indigo'
                        }
                        avatar={bot.avatar_ref}
                        name={pureName}
                        size="xs"
                        className="size-[22px] shrink-0"
                      />
                      <span className="max-w-[180px] shrink-0 truncate text-sm font-medium text-foreground">
                        {pureName}
                      </span>
                      {roleLabel && roleLabel !== pureName ? (
                        <span
                          title={roleLabel}
                          data-testid={`github-bot-acl-role-${bot.id}`}
                          className="inline-block h-[18px] max-w-[200px] min-w-0 truncate rounded-[var(--radius-sm)] bg-secondary px-1.5 align-middle text-2xs leading-[18px] text-muted-foreground"
                        >
                          {roleLabel}
                        </span>
                      ) : null}
                    </div>
                    <Switch
                      checked={allowed}
                      aria-label={pick({
                        zh: `授权 ${pureName} 访问 GitHub`,
                        en: `Allow ${pureName} to access GitHub`,
                      })}
                      data-testid={`github-bot-acl-switch-${bot.id}`}
                      onCheckedChange={(checked) => {
                        handleToggleAllowedBot(bot.id, checked);
                      }}
                    />
                  </div>
                );
              })
            )}
          </div>
        )}
      </section>

      {/* Section B: GitHub CLI proxy invocation audit logs (collapsed by default) */}
      <section
        aria-label={pick({ zh: '调用审计记录', en: 'Audit logs' })}
        data-testid="github-audit-logs-section"
        className="border-t border-border pt-3"
      >
        <div className="flex flex-wrap items-center justify-between gap-2">
          <button
            type="button"
            data-testid="github-audit-toggle"
            aria-expanded={auditExpanded}
            onClick={() => {
              setAuditExpanded((prev) => !prev);
            }}
            className="inline-flex items-center gap-1.5 rounded-[var(--radius-sm)] py-0.5 text-left text-sm font-semibold text-foreground transition-colors hover:text-foreground/80 focus-visible:outline-2 focus-visible:outline-ring"
          >
            <span>
              {pick({ zh: '调用审计记录', en: 'Audit logs' })} (
              {visibleAuditLogs.length})
            </span>
            <ChevronRight
              aria-hidden="true"
              className={cn(
                'size-3.5 text-muted-foreground transition-transform',
                auditExpanded && 'rotate-90',
              )}
            />
          </button>
          {auditExpanded && (
            <div className="flex flex-wrap items-center gap-1.5">
              <div
                role="group"
                aria-label={pick({
                  zh: '按结果筛选',
                  en: 'Filter by outcome',
                })}
                data-testid="github-audit-outcome-filter"
                className="inline-flex h-6 items-center rounded-[var(--radius-sm)] border border-border bg-muted p-0.5 text-2xs"
              >
                {(
                  [
                    { id: 'all', label: pick({ zh: '全部', en: 'All' }) },
                    {
                      id: 'allowed',
                      label: pick({ zh: '已放行', en: 'Allowed' }),
                    },
                    {
                      id: 'denied',
                      label: pick({ zh: '已拦截', en: 'Denied' }),
                    },
                  ] as const
                ).map((opt) => (
                  <button
                    key={opt.id}
                    type="button"
                    aria-pressed={outcomeFilter === opt.id}
                    data-testid={`github-audit-filter-${opt.id}`}
                    onClick={() => {
                      setOutcomeFilter(opt.id);
                    }}
                    className={cn(
                      'inline-flex h-5 items-center rounded-[var(--radius-sm)] px-2 transition-colors focus-visible:outline-2 focus-visible:outline-ring',
                      outcomeFilter === opt.id
                        ? 'bg-popover font-medium text-foreground shadow-2xs'
                        : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    {opt.label}
                  </button>
                ))}
              </div>

              <Select value={botFilter} onValueChange={setBotFilter}>
                <SelectTrigger
                  aria-label={pick({ zh: '按 Bot 筛选', en: 'Filter by bot' })}
                  data-testid="github-audit-bot-filter"
                  className="h-6 w-[112px] rounded-[var(--radius-sm)] px-2 text-2xs"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent align="end">
                  <SelectItem value={ALL_BOTS_FILTER_VALUE}>
                    {pick({ zh: '全部 Bot', en: 'All bots' })}
                  </SelectItem>
                  {bots.map((bot) => {
                    const pureName = stripAtPrefix(bot.name) || bot.id;
                    return (
                      <SelectItem key={bot.id} value={bot.id}>
                        {pureName}
                      </SelectItem>
                    );
                  })}
                </SelectContent>
              </Select>

              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                data-testid="github-audit-refresh-btn"
                aria-label={pick({
                  zh: '刷新调用审计记录',
                  en: 'Refresh audit logs',
                })}
                onClick={() => {
                  void auditLogsQuery.refetch();
                }}
                className="size-6 text-muted-foreground hover:text-foreground"
              >
                <RefreshCw
                  className={cn(
                    'size-3',
                    auditLogsQuery.isFetching && 'animate-spin',
                  )}
                />
              </Button>
            </div>
          )}
        </div>

        {auditExpanded && (
          <div
            data-testid="github-audit-table"
            className="mt-2.5 overflow-hidden rounded-[var(--radius-md)] border border-border bg-card"
          >
            <div className="flex h-8 items-center gap-2.5 border-b border-border bg-muted/45 px-3 text-2xs font-medium text-muted-foreground">
              <span className="w-[64px] shrink-0">
                {pick({ zh: '时间', en: 'Time' })}
              </span>
              <span className="w-[104px] shrink-0">Bot</span>
              <span className="w-[164px] shrink-0 whitespace-nowrap">
                {pick({ zh: '操作', en: 'Operation' })}
              </span>
              <span className="min-w-0 flex-1">
                {pick({ zh: '目标', en: 'Target' })}
              </span>
              <span className="w-[68px] shrink-0 text-right">
                {pick({ zh: '结果', en: 'Outcome' })}
              </span>
            </div>

            {visibleAuditLogs.length === 0 ? (
              <div
                data-testid="github-audit-empty"
                className="px-3 py-5 text-center text-xs text-muted-foreground"
              >
                {pick({ zh: '暂无调用记录', en: 'No audit records' })}
              </div>
            ) : (
              <div className="divide-y divide-border/60">
                {visibleAuditLogs.map((entry) => {
                  const matchedBot = entry.bot_id
                    ? botById.get(entry.bot_id)
                    : undefined;
                  const pureName =
                    stripAtPrefix(matchedBot?.name ?? entry.bot_name) ||
                    entry.bot_id ||
                    '—';
                  const badge = outcomeDisplay(entry.outcome);
                  const targetDisplay = entry.target_ref.trim() || '—';
                  const detailTrimmed = (entry.detail ?? '').trim();
                  const targetTitle =
                    entry.outcome === 'denied' && detailTrimmed
                      ? `${targetDisplay} · ${detailTrimmed}`
                      : targetDisplay;
                  return (
                    <div
                      key={entry.id}
                      data-testid="github-audit-row"
                      data-audit-outcome={entry.outcome}
                      className="flex min-h-9 items-center gap-2.5 px-3 py-1.5 text-xs hover:bg-accent/40"
                    >
                      <span className="w-[64px] shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
                        {formatAuditTime(entry.created_at)}
                      </span>
                      <div className="flex w-[104px] min-w-0 shrink-0 items-center gap-1.5">
                        <BotAvatar
                          botId={matchedBot?.id ?? entry.bot_id ?? pureName}
                          icon={
                            matchedBot && isBotIconName(matchedBot.icon)
                              ? matchedBot.icon
                              : undefined
                          }
                          color={
                            matchedBot && isBotColorToken(matchedBot.color)
                              ? matchedBot.color
                              : 'indigo'
                          }
                          avatar={matchedBot?.avatar_ref}
                          name={pureName}
                          size="xs"
                          className="size-[18px] shrink-0"
                        />
                        <span className="truncate font-medium text-foreground">
                          {pureName}
                        </span>
                      </div>
                      <div className="w-[164px] shrink-0 whitespace-nowrap">
                        <span
                          title={entry.operation}
                          data-testid="github-audit-operation"
                          className="inline-block h-5 max-w-full truncate rounded-[var(--radius-sm)] border border-border bg-secondary px-1.5 align-middle font-mono text-2xs leading-[18px] whitespace-nowrap text-foreground"
                        >
                          {entry.operation}
                        </span>
                      </div>
                      <span
                        data-testid="github-audit-target"
                        title={targetTitle}
                        className="min-w-0 flex-1 truncate font-mono text-xs text-foreground"
                      >
                        {targetDisplay}
                      </span>
                      <span
                        title={entry.detail || badge.label}
                        className={cn(
                          'inline-flex w-[68px] shrink-0 items-center justify-end gap-1.5 text-2xs font-medium whitespace-nowrap',
                          badge.textClass,
                        )}
                      >
                        <span
                          aria-hidden
                          className={cn(
                            'size-1.5 shrink-0 rounded-full',
                            badge.dotClass,
                          )}
                        />
                        <span>{badge.label}</span>
                      </span>
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        )}
      </section>
    </div>
  );
}
