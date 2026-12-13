import { useQuery } from '@tanstack/react-query';
import {
  Check,
  ChevronDown,
  Copy,
  GitBranch,
  RefreshCw,
  ShieldAlert,
} from 'lucide-react';
import { useState } from 'react';
import { toast } from 'sonner';

import { Button } from '@/components/ui/button';
import { useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { Connector, GitHubConnectorStatusView } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface GitHubConnectorPanelProps {
  connector: Connector;
  /** 可选注入静态状态（供 Storybook 与单测确定性渲染）。 */
  initialStatus?: GitHubConnectorStatusView;
}

/**
 * GitHub 连接器专属自检面板：
 * 展示认证方式与本机账号、Scope 检查清单与刷新命令复制、免配额 `GET /rate_limit` 水位条及 SSH Alias 仓库映射。
 */
export function GitHubConnectorPanel({
  connector,
  initialStatus,
}: GitHubConnectorPanelProps) {
  const { pick } = useI18n();
  const shell = useShell();
  const [accountsExpanded, setAccountsExpanded] = useState(false);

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

  const refreshEntries = Object.entries(status.refresh_commands ?? {});
  const accounts = status.accounts;
  const scopeChecks = status.scope_checks;
  const repoMappings = status.repo_mappings;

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
              void statusQuery.refetch();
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
                    'inline-flex h-5 items-center gap-1 rounded-[5px] border px-1.5 font-mono text-2xs',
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
                className="inline-flex h-5 max-w-full items-center gap-1 rounded-[5px] border border-border bg-secondary px-2 font-mono text-2xs text-foreground"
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
    </div>
  );
}
