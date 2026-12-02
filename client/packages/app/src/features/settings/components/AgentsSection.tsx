import { Fact, Facts, Page, ReadGate } from './SettingsParts';

import { useBots } from '@/features/connection';
import type { Bot } from '@/lib/api';
import { harnessText } from '@/lib/delegation';
import { cn } from '@/utils/cn';

/** 设置里的“Bots 概览”：展示控制面注册的全部一等 Bot 及其配置与只读运行摘要。 */
export function AgentsSection() {
  const { bots, isLoading, isError, refetch } = useBots();
  const status = isError ? 'error' : isLoading ? 'loading' : 'ready';

  return (
    <Page
      title="Bots"
      intro="Ello v2 采用去中心化多 Bot 一等公民架构，每个 Bot 拥有独立人格、记忆目录与引擎配置。"
    >
      <ReadGate status={status} what="Bot 列表" onRetry={() => void refetch()}>
        {bots.length > 0 ? (
          <ul className="flex flex-col gap-3" aria-label="Bot 列表">
            {bots.map((bot) => (
              <BotOverviewCard key={bot.id} bot={bot} />
            ))}
          </ul>
        ) : (
          <p className="text-muted-foreground">控制面尚未创建任何 Bot。</p>
        )}
      </ReadGate>
    </Page>
  );
}

function BotOverviewCard({ bot }: { bot: Bot }) {
  return (
    <li
      aria-label={`@${bot.handle}`}
      className="flex flex-col gap-2.5 rounded-lg border border-border px-4 py-3"
    >
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="font-mono text-sm font-medium">@{bot.handle}</h3>
        <span className="text-sm text-foreground">{bot.display_name}</span>
        <Badge tone={bot.enabled && !bot.paused ? 'accent' : undefined}>
          {!bot.enabled ? '已停用' : bot.paused ? '已暂停' : '启用中'}
        </Badge>
      </div>
      {bot.role && <p className="text-xs text-muted-foreground">{bot.role}</p>}
      <Facts>
        <Fact label="不可变 ID" mono>
          {bot.id}
        </Fact>
        <Fact label="默认引擎">{harnessText(bot.default_harness_id)}</Fact>
        <Fact label="默认模型">{bot.default_model ?? '跟随引擎默认'}</Fact>
        <Fact label="默认权限">{bot.default_permission_mode}</Fact>
        <Fact label="运行摘要">
          运行中 {bot.runtime_summary.active_run_count} · 待办{' '}
          {bot.runtime_summary.pending_inbox_count} · 未读{' '}
          {bot.runtime_summary.unread_session_count}
        </Fact>
        <Fact label="授权 Skills">
          {bot.allowed_skills.length > 0
            ? bot.allowed_skills.join('、')
            : '全部'}
        </Fact>
      </Facts>
    </li>
  );
}

function Badge({ children, tone }: { children: string; tone?: 'accent' }) {
  return (
    <span
      className={cn(
        'rounded-full px-2 py-0.5 text-2xs',
        tone === 'accent'
          ? 'bg-accent font-medium text-accent-foreground'
          : 'bg-muted text-muted-foreground',
      )}
    >
      {children}
    </span>
  );
}
