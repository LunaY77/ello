import { ArrowUpRight, Sparkles } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useSearchParams } from 'react-router';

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

import { BotAvatar } from '@/components/bot-avatar';
import { Skeleton } from '@/components/ui/skeleton';
import { useBots, useSkills } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot, SkillDescriptor } from '@/lib/api';
import { harnessText } from '@/lib/delegation';
import { navigateBot } from '@/lib/navigation';
import { cn } from '@/utils/cn';

type AgentsSubView = 'bots' | 'skills';

function formatPermissionMode(
  mode: string,
  pick: (labels: { zh: string; en: string }) => string,
): string {
  switch (mode) {
    case 'inherit':
      return pick({ zh: '跟随全局默认', en: 'Follow global default' });
    case 'ask':
      return pick({ zh: '执行前询问', en: 'Ask before running' });
    case 'accept_edits':
      return pick({ zh: '自动批准文件编辑', en: 'Accept file edits' });
    case 'smart_auto':
      return pick({ zh: '智能自动审批', en: 'Smart auto' });
    case 'full_access':
      return pick({ zh: '完全访问', en: 'Full access' });
    default:
      return mode;
  }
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
 * Bots 与技能概览：
 * - 统一侧栏与页头命名（Bots 与技能 / Bots & Skills）；
 * - 支持 Bots 列表（可点击直达 Bot 主聊页，隐藏不可变 ID、原始枚举与 `@` 前缀）与真实 `GET /v1/skills` 技能目录切换；
 * - AppRail `More → Skills` 携带 `?view=skills` 时直接落在 Skills 视图。
 */
export function AgentsSection() {
  const { pick } = useI18n();
  const [searchParams, setSearchParams] = useSearchParams();
  const initialView: AgentsSubView =
    searchParams.get('view') === 'skills' ? 'skills' : 'bots';
  const [subView, setSubView] = useState<AgentsSubView>(initialView);

  const activeView: AgentsSubView =
    searchParams.get('view') === 'skills' ? 'skills' : subView;

  const handleSwitchView = (next: AgentsSubView) => {
    setSubView(next);
    const nextParams = new URLSearchParams(searchParams);
    if (next === 'skills') {
      nextParams.set('view', 'skills');
    } else {
      nextParams.delete('view');
    }
    setSearchParams(nextParams, { replace: true });
  };

  const {
    bots,
    isLoading: botsLoading,
    isError: botsError,
    refetch: refetchBots,
  } = useBots();
  const {
    skills,
    isLoading: skillsLoading,
    isError: skillsError,
    refetch: refetchSkills,
  } = useSkills({}, activeView === 'skills');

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
        bot.default_model,
        bot.allowed_skills.join(' '),
        'agents bots skills 技能',
      ),
    );
  }, [bots, query, sectionMatched]);

  const visibleSkills = useMemo(() => {
    if (query.trim().length === 0 || sectionMatched) return skills;
    return skills.filter((skill) =>
      matchesSettingsQuery(
        query,
        skill.name,
        skill.slash_command,
        skill.summary,
        skill.description,
        skill.source,
        'skills 技能',
      ),
    );
  }, [skills, query, sectionMatched]);

  const handleRetryBots = async () => {
    if (retrying) return;
    setRetrying(true);
    try {
      await refetchBots();
    } finally {
      setRetrying(false);
    }
  };

  const handleRetrySkills = async () => {
    if (retrying) return;
    setRetrying(true);
    try {
      await refetchSkills();
    } finally {
      setRetrying(false);
    }
  };

  return (
    <div className="flex flex-col gap-5">
      <SettingsSectionHeader
        title={pick({ zh: 'Bots 与技能', en: 'Bots & Skills' })}
        description={pick({
          zh: '查看已注册的 Bot 成员与控制面发现的可用 Skills 技能目录，点击 Bot 可直达主聊页。',
          en: 'Inspect registered bots and control-plane skills. Click any bot to jump directly to its main chat.',
        })}
        actions={
          <div
            role="tablist"
            aria-label={pick({
              zh: 'Bots 与技能视图',
              en: 'Bots & Skills view',
            })}
            className="inline-flex rounded-[7px] border border-border bg-muted/50 p-0.5"
          >
            {(
              [
                { id: 'bots', label: pick({ zh: 'Bots', en: 'Bots' }) },
                {
                  id: 'skills',
                  label: pick({ zh: 'Skills 技能', en: 'Skills' }),
                },
              ] as const
            ).map((item) => {
              const selected = activeView === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  role="tab"
                  aria-selected={selected}
                  data-testid={`agents-subtab-${item.id}`}
                  onClick={() => {
                    handleSwitchView(item.id);
                  }}
                  className={cn(
                    'h-6 rounded-[5px] px-2.5 text-[11px] font-medium transition-[background-color,color] duration-[120ms] outline-none focus-visible:ring-1 focus-visible:ring-ring',
                    selected
                      ? 'bg-background text-foreground shadow-xs'
                      : 'text-muted-foreground hover:text-foreground',
                  )}
                >
                  {item.label}
                </button>
              );
            })}
          </div>
        }
      />

      {activeView === 'skills' ? (
        skillsError ? (
          <SettingsGroup title={pick({ zh: '读取失败', en: 'Load failed' })}>
            <SettingsInlineError
              message={pick({
                zh: '读取 Skills 列表失败。',
                en: 'Failed to load skills.',
              })}
              retrying={retrying}
              retryLabel={pick({ zh: '重试', en: 'Retry' })}
              onRetry={() => {
                void handleRetrySkills();
              }}
            />
          </SettingsGroup>
        ) : skillsLoading ? (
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
                <span>
                  {pick({ zh: '可用 Skills', en: 'Available skills' })}
                </span>
                <span className="font-mono text-[11px] font-normal text-muted-foreground tabular-nums">
                  {visibleSkills.length}
                </span>
              </span>
            }
          >
            {visibleSkills.length > 0 ? (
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
              <div className="px-4 py-4 text-[12px] text-muted-foreground">
                {pick({
                  zh: '当前控制面尚未发现可用的 Skills 技能。',
                  en: 'No skills discovered on the control plane yet.',
                })}
              </div>
            )}
          </SettingsGroup>
        )
      ) : botsError ? (
        <SettingsGroup title={pick({ zh: '读取失败', en: 'Load failed' })}>
          <SettingsInlineError
            message={pick({
              zh: '读取 Bot 列表失败。',
              en: 'Failed to load bot list.',
            })}
            retrying={retrying}
            retryLabel={pick({ zh: '重试', en: 'Retry' })}
            onRetry={() => {
              void handleRetryBots();
            }}
          />
        </SettingsGroup>
      ) : botsLoading ? (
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
              getItemAriaLabel={(bot) => bot.display_name.trim() || bot.handle}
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

  const primaryLabel = bot.display_name.trim() || bot.handle;
  const showHandleSub =
    bot.display_name.trim().length > 0 &&
    bot.display_name.trim().toLowerCase() !== bot.handle.toLowerCase();

  return (
    <button
      type="button"
      data-testid={`agent-bot-card-${bot.id}`}
      onClick={() => {
        navigateBot(bot.id);
      }}
      className="group flex w-full flex-col gap-2 px-4 py-3 text-left transition-colors hover:bg-accent/40 focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
    >
      <div className="flex w-full flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2.5">
          <BotAvatar
            icon={bot.icon}
            color={bot.color}
            avatar={bot.avatar_ref}
            size="sm"
          />
          <div className="flex min-w-0 flex-wrap items-baseline gap-2">
            <h3 className="truncate text-[13px] font-medium text-foreground">
              {primaryLabel}
            </h3>
            {showHandleSub && (
              <span className="truncate font-mono text-[11px] text-muted-foreground">
                {bot.handle}
              </span>
            )}
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          <SettingsStatusBadge tone={statusTone}>
            {statusLabel}
          </SettingsStatusBadge>
          <ArrowUpRight
            aria-hidden="true"
            className="size-3.5 text-muted-foreground opacity-60 transition-transform group-hover:translate-x-0.5 group-hover:-translate-y-0.5 group-hover:opacity-100"
          />
        </div>
      </div>

      {bot.role && (
        <p className="text-[12px] [overflow-wrap:anywhere] text-muted-foreground">
          {bot.role}
        </p>
      )}

      <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-[11px]">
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
        <dd className="min-w-0 text-foreground">
          {formatPermissionMode(bot.default_permission_mode, pick)}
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
    </button>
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
          <span className="truncate text-[13px] font-medium text-foreground">
            {skill.name}
          </span>
          {skill.slash_command && (
            <span className="rounded-[4px] bg-muted px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground">
              {skill.slash_command}
            </span>
          )}
        </div>
        <SettingsStatusBadge tone="neutral">
          {formatSkillSource(skill.source, pick)}
        </SettingsStatusBadge>
      </div>
      {(skill.summary || skill.description) && (
        <p className="text-[12px] [overflow-wrap:anywhere] text-muted-foreground">
          {skill.summary || skill.description}
        </p>
      )}
      {skill.harness_ids.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5 pt-0.5 text-[11px] text-muted-foreground">
          <span>{pick({ zh: '支持引擎：', en: 'Engines:' })}</span>
          {skill.harness_ids.map((hid) => (
            <span
              key={hid}
              className="rounded-[4px] border border-border bg-muted/40 px-1.5 py-0.5 text-[10px] text-foreground"
            >
              {harnessText(hid)}
            </span>
          ))}
        </div>
      )}
    </div>
  );
}
