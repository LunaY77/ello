import { useMemo, useState } from 'react';

import {
  matchesSettingsQuery,
  useSettingsSearch,
} from '../model/settings-search';

import {
  CollapsibleSettingsList,
  SettingsGroup,
  SettingsInlineError,
  SettingsSectionHeader,
  SettingsStatusBadge,
  type SettingsStatusTone,
} from './SettingsParts';

import { Skeleton } from '@/components/ui/skeleton';
import { useBots } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot } from '@/lib/api';
import { harnessText } from '@/lib/delegation';

/** C31 · Bots 概览：统一迁入 SettingsGroup，支持 3 档中性状态微标、超 5 行平滑截断与宽锁重试。 */
export function AgentsSection() {
  const { pick } = useI18n();
  const { bots, isLoading, isError, refetch } = useBots();
  const { query, sectionMatched } = useSettingsSearch();
  const [retrying, setRetrying] = useState(false);

  const visibleBots = useMemo(() => {
    if (query.trim().length === 0 || sectionMatched) return bots;
    return bots.filter((bot) =>
      matchesSettingsQuery(
        query,
        bot.handle,
        bot.display_name,
        bot.role,
        bot.id,
        bot.default_model,
        bot.allowed_skills.join(' '),
        'agents bots skills',
      ),
    );
  }, [bots, query, sectionMatched]);

  const handleRetry = async () => {
    if (retrying) return;
    setRetrying(true);
    try {
      await refetch();
    } finally {
      setRetrying(false);
    }
  };

  return (
    <div className="flex flex-col gap-5">
      <SettingsSectionHeader
        title="Bots"
        description={pick({
          zh: 'Ello 采用去中心化多 Bot 一等公民架构，每个 Bot 拥有独立人格、记忆目录与引擎配置。',
          en: 'Ello uses a decentralized multi-bot architecture where each bot owns its persona, memory, and engine defaults.',
        })}
      />

      {isError ? (
        <SettingsGroup title={pick({ zh: '读取失败', en: 'Load failed' })}>
          <SettingsInlineError
            message={pick({
              zh: '读取 Bot 列表失败。',
              en: 'Failed to load bot list.',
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
            <Skeleton className="h-4 w-48" />
            <Skeleton className="h-4 w-72" />
            <Skeleton className="h-4 w-56" />
          </div>
        </SettingsGroup>
      ) : (
        <SettingsGroup
          title={
            <span className="inline-flex items-center gap-1.5">
              <span>{pick({ zh: '已注册 Bot', en: 'Registered bots' })}</span>
              <span className="font-mono text-[11px] font-normal text-muted-foreground tabular-nums">
                {visibleBots.length}
              </span>
            </span>
          }
        >
          {visibleBots.length > 0 ? (
            <CollapsibleSettingsList
              items={visibleBots}
              limit={5}
              ariaLabel={pick({ zh: 'Bot 列表', en: 'Bot list' })}
              testIdPrefix="agents"
              getKey={(bot) => bot.id}
              getItemAriaLabel={(bot) => `@${bot.handle}`}
              expandLabel={(remaining) =>
                pick({
                  zh: `展开其余 ${remaining} 项`,
                  en: `Show ${remaining} more`,
                })
              }
              collapseLabel={pick({ zh: '收起', en: 'Show less' })}
              renderItem={(bot) => <BotOverviewRow bot={bot} />}
            />
          ) : (
            <div className="px-4 py-4 text-[12px] text-muted-foreground">
              {pick({
                zh: '控制面尚未创建任何 Bot。',
                en: 'No bots have been created on the control plane yet.',
              })}
            </div>
          )}
        </SettingsGroup>
      )}
    </div>
  );
}

function BotOverviewRow({ bot }: { bot: Bot }) {
  const { pick } = useI18n();
  const statusTone: SettingsStatusTone = !bot.enabled
    ? 'error'
    : bot.paused
      ? 'neutral'
      : 'ready';
  const statusLabel = !bot.enabled
    ? pick({ zh: '已停用', en: 'Disabled' })
    : bot.paused
      ? pick({ zh: '已暂停', en: 'Paused' })
      : pick({ zh: '启用中', en: 'Active' });

  return (
    <div className="flex flex-col gap-2 px-4 py-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-baseline gap-2">
          <h3 className="font-mono text-[13px] font-medium text-foreground">
            @{bot.handle}
          </h3>
          <span className="text-[13px] text-muted-foreground">
            {bot.display_name}
          </span>
        </div>
        <SettingsStatusBadge tone={statusTone}>
          {statusLabel}
        </SettingsStatusBadge>
      </div>

      {bot.role && (
        <p className="text-[12px] [overflow-wrap:anywhere] text-muted-foreground">
          {bot.role}
        </p>
      )}

      <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-[11px]">
        <dt className="text-muted-foreground">
          {pick({ zh: '不可变 ID', en: 'Immutable ID' })}
        </dt>
        <dd className="min-w-0 font-mono [overflow-wrap:anywhere] text-foreground">
          {bot.id}
        </dd>
        <dt className="text-muted-foreground">
          {pick({ zh: '默认引擎', en: 'Default engine' })}
        </dt>
        <dd className="min-w-0 text-foreground">
          {harnessText(bot.default_harness_id)} ·{' '}
          <span className="font-mono text-muted-foreground">
            {bot.default_model ??
              pick({ zh: '跟随引擎默认', en: 'Engine default' })}
          </span>
        </dd>
        <dt className="text-muted-foreground">
          {pick({ zh: '默认权限', en: 'Permission' })}
        </dt>
        <dd className="min-w-0 font-mono text-foreground">
          {bot.default_permission_mode}
        </dd>
        <dt className="text-muted-foreground">
          {pick({ zh: '运行摘要', en: 'Runtime' })}
        </dt>
        <dd className="min-w-0 text-foreground tabular-nums">
          {pick({ zh: '运行中', en: 'Running' })}{' '}
          {bot.runtime_summary.active_run_count} ·{' '}
          {pick({ zh: '待办', en: 'Inbox' })}{' '}
          {bot.runtime_summary.pending_inbox_count} ·{' '}
          {pick({ zh: '未读', en: 'Unread' })}{' '}
          {bot.runtime_summary.unread_session_count}
        </dd>
        <dt className="text-muted-foreground">
          {pick({ zh: '授权 Skills', en: 'Allowed skills' })}
        </dt>
        <dd className="min-w-0 [overflow-wrap:anywhere] text-foreground">
          {bot.allowed_skills.length > 0
            ? bot.allowed_skills.join('、')
            : pick({ zh: '全部', en: 'All' })}
        </dd>
      </dl>
    </div>
  );
}
