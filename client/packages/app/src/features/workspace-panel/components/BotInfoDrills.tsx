import {
  Brain,
  Check,
  Folder,
  Globe,
  MessageSquare,
  Monitor,
  Sparkles,
  Terminal,
  Trash2,
} from 'lucide-react';
import type { ReactNode } from 'react';

import { SESSION_PERMS } from '../model/panel-helpers';

import { RelativeTime } from '@/components/time';
import { Button } from '@/components/ui/button';
import { Switch } from '@/components/ui/switch';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useBotMemory, useSkills } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type {
  Bot,
  BotPermissionMode,
  ComputerTarget,
  Connector,
  MemoryTopicItem,
  Project,
  UpdateBotInput,
  WhoCanAskMode,
} from '@/lib/api';
import type { BotDrillSection } from '@/store/workbench';
import { cn } from '@/utils/cn';

const KNOWN_SKILL_PREFIXES = new Set([
  'builtin',
  'project',
  'personal',
  'bot',
  'plugin',
]);

function normalizeSkillName(raw: string): string {
  const trimmed = raw.trim();
  const colonIdx = trimmed.indexOf(':');
  if (colonIdx > 0) {
    const prefix = trimmed.slice(0, colonIdx).toLowerCase();
    const rest = trimmed.slice(colonIdx + 1).trim();
    if (KNOWN_SKILL_PREFIXES.has(prefix) && rest.length > 0) {
      return rest;
    }
  }
  return trimmed;
}

interface RadioOption<T extends string> {
  id: T;
  label: string;
  desc: string;
}

function RadioList<T extends string>({
  label,
  items,
  current,
  onSelect,
}: {
  label: string;
  items: readonly RadioOption<T>[];
  current: T;
  onSelect: (id: T) => void;
}) {
  return (
    <div
      role="radiogroup"
      aria-label={label}
      className="divide-y divide-border/70 overflow-hidden rounded-lg border border-border bg-card"
    >
      {items.map((item) => {
        const checked = current === item.id;
        return (
          <button
            key={item.id}
            type="button"
            role="radio"
            aria-checked={checked}
            onClick={() => {
              onSelect(item.id);
            }}
            className="flex min-h-11 w-full items-center gap-3 px-3 py-2 text-left transition-colors hover:bg-accent/50"
          >
            <span className="grid min-w-0 flex-1 gap-0.5">
              <span className="text-sm text-foreground">{item.label}</span>
              <span className="text-xs text-muted-foreground">{item.desc}</span>
            </span>
            <Check
              aria-hidden
              className={cn(
                'size-4 shrink-0 text-link',
                !checked && 'invisible',
              )}
            />
          </button>
        );
      })}
    </div>
  );
}

function DrillRow({
  icon,
  label,
  hint,
  control,
}: {
  icon?: ReactNode;
  label: string;
  hint?: string;
  control: ReactNode;
}) {
  return (
    <div className="flex min-h-11 items-center gap-3 px-3 py-2">
      {icon ? (
        <span className="inline-flex shrink-0 text-muted-foreground">
          {icon}
        </span>
      ) : null}
      <span className="grid min-w-0 flex-1 gap-0.5">
        <span className="truncate text-sm text-foreground">{label}</span>
        {hint ? (
          <span className="truncate text-xs text-muted-foreground">{hint}</span>
        ) : null}
      </span>
      <span className="flex shrink-0 items-center gap-1.5">{control}</span>
    </div>
  );
}

export interface BotInfoDrillsProps {
  drill: Exclude<BotDrillSection, null | 'agent' | 'soul'>;
  bot: Bot;
  projects: readonly Project[];
  connectors: readonly Connector[];
  onUpdateBot: (
    patch: Omit<UpdateBotInput, 'expected_revision'>,
  ) => Promise<void>;
  onToggleProject: (
    projectId: string,
    currentlyLinked: boolean,
  ) => Promise<void>;
  onToggleConnector: (connector: Connector) => Promise<void>;
  onDeleteMemoryTopic: (topic: MemoryTopicItem) => Promise<void>;
}

export function BotInfoDrills({
  drill,
  bot,
  projects,
  connectors,
  onUpdateBot,
  onToggleProject,
  onToggleConnector,
  onDeleteMemoryTopic,
}: BotInfoDrillsProps) {
  const { t, pick } = useI18n();
  const { skills } = useSkills({ bot_id: bot.id }, drill === 'skills');
  const memoryQuery = useBotMemory(drill === 'memory' ? bot.id : null);

  if (drill === 'perm') {
    const items: RadioOption<BotPermissionMode>[] = [
      {
        id: 'inherit',
        label: t('bot.permInherit'),
        desc: t('bot.permInheritDesc'),
      },
      ...SESSION_PERMS.map((p) => ({
        id: p.id,
        label: t(p.labelKey),
        desc: t(p.descKey),
      })),
    ];
    return (
      <RadioList
        label={t('bot.permissions')}
        items={items}
        current={bot.default_permission_mode}
        onSelect={(mode) => {
          void onUpdateBot({ default_permission_mode: mode });
        }}
      />
    );
  }

  if (drill === 'computer') {
    const items: RadioOption<ComputerTarget>[] = [
      {
        id: 'local',
        label: t('bot.localMac'),
        desc: t('bot.localMacDesc'),
      },
      {
        id: 'cloud',
        label: t('bot.cloudBox'),
        desc: t('bot.cloudBoxDesc'),
      },
    ];
    return (
      <RadioList
        label={t('bot.computer')}
        items={items}
        current={bot.computer_target}
        onSelect={(target) => {
          void onUpdateBot({ computer_target: target });
        }}
      />
    );
  }

  if (drill === 'who_can_ask') {
    const items: RadioOption<WhoCanAskMode>[] = [
      {
        id: 'owner_only',
        label: t('bot.whoOnlyYou'),
        desc: pick({
          zh: '仅你本人可直接向该 Bot 发起对话或指令',
          en: 'Only you can message or instruct this bot',
        }),
      },
      {
        id: 'whitelist',
        label: t('bot.whoWorkspace'),
        desc: pick({
          zh: '允许工作区内的协作者与白名单成员触发',
          en: 'Allow workspace members on the allowlist',
        }),
      },
      {
        id: 'any_connector_peer',
        label: t('bot.whoConnectors'),
        desc: pick({
          zh: '允许已连接渠道中的成员触发该 Bot',
          en: 'Allow peers from connected channels to ask',
        }),
      },
    ];
    return (
      <RadioList
        label={t('bot.whoCanAsk')}
        items={items}
        current={bot.who_can_ask}
        onSelect={(mode) => {
          void onUpdateBot({ who_can_ask: mode });
        }}
      />
    );
  }

  if (drill === 'connectors') {
    return (
      <div className="divide-y divide-border/70 overflow-hidden rounded-lg border border-border bg-card">
        {connectors.map((conn) => {
          const allowed = conn.allowed_bot_ids.includes(bot.id);
          return (
            <DrillRow
              key={conn.id}
              icon={<MessageSquare aria-hidden className="size-4" />}
              label={conn.name}
              hint={t('bot.canMsg')}
              control={
                <Switch
                  checked={allowed}
                  aria-label={`${conn.name} ${t('bot.canMsg')}`}
                  onCheckedChange={() => {
                    void onToggleConnector(conn);
                  }}
                />
              }
            />
          );
        })}
      </div>
    );
  }

  if (drill === 'projects') {
    return (
      <div className="divide-y divide-border/70 overflow-hidden rounded-lg border border-border bg-card">
        {projects.map((proj) => {
          const linked = bot.project_ids.includes(proj.id);
          return (
            <DrillRow
              key={proj.id}
              icon={<Folder aria-hidden className="size-4" />}
              label={proj.name}
              hint={proj.root_path}
              control={
                <button
                  type="button"
                  role="checkbox"
                  aria-checked={linked}
                  aria-label={proj.name}
                  onClick={() => {
                    void onToggleProject(proj.id, linked);
                  }}
                  className={cn(
                    'grid size-4 place-items-center rounded-[4px] border transition-colors',
                    linked
                      ? 'border-transparent bg-primary text-primary-foreground'
                      : 'border-muted-foreground/60 bg-transparent text-transparent',
                  )}
                >
                  <Check aria-hidden className="size-3 stroke-[2.5]" />
                </button>
              }
            />
          );
        })}
      </div>
    );
  }

  if (drill === 'tools') {
    const isAgy = bot.default_harness_id === 'agy';
    const agyWebTooltip = pick({
      zh: 'Antigravity 服务端内置联网搜索不支持客户端关闭；如需禁用请切换至 Ello Native、Claude Code 或 Codex。',
      en: 'Antigravity runs built-in web search on the server and cannot be disabled on the client. Switch to Ello Native, Claude Code, or Codex to turn it off.',
    });
    return (
      <div className="divide-y divide-border/70 overflow-hidden rounded-lg border border-border bg-card">
        <DrillRow
          icon={<Globe aria-hidden className="size-4" />}
          label={t('bot.tWeb')}
          hint={
            isAgy
              ? pick({
                  zh: '由 Antigravity 服务端托管',
                  en: 'Managed by Antigravity server',
                })
              : undefined
          }
          control={
            isAgy ? (
              <Tooltip>
                <TooltipTrigger asChild>
                  <span
                    tabIndex={0}
                    data-testid="bot-tool-web-agy-locked"
                    className="inline-flex cursor-not-allowed"
                  >
                    <Switch
                      checked
                      disabled
                      aria-label={t('bot.tWeb')}
                    />
                  </span>
                </TooltipTrigger>
                <TooltipContent side="left" className="max-w-[260px]">
                  {agyWebTooltip}
                </TooltipContent>
              </Tooltip>
            ) : (
              <Switch
                checked={bot.tools_config.web}
                aria-label={t('bot.tWeb')}
                onCheckedChange={(web) => {
                  void onUpdateBot({
                    tools_config: { ...bot.tools_config, web },
                  });
                }}
              />
            )
          }
        />
        <DrillRow
          icon={<Monitor aria-hidden className="size-4" />}
          label={t('bot.tBrowser')}
          control={
            <Switch
              checked={bot.tools_config.browser}
              aria-label={t('bot.tBrowser')}
              onCheckedChange={(browser) => {
                void onUpdateBot({
                  tools_config: { ...bot.tools_config, browser },
                });
              }}
            />
          }
        />
        <DrillRow
          icon={<Terminal aria-hidden className="size-4" />}
          label={t('bot.tTerm')}
          control={
            <Switch
              checked={bot.tools_config.terminal}
              aria-label={t('bot.tTerm')}
              onCheckedChange={(terminal) => {
                void onUpdateBot({
                  tools_config: { ...bot.tools_config, terminal },
                });
              }}
            />
          }
        />
      </div>
    );
  }

  if (drill === 'skills') {
    if (skills.length === 0) {
      return (
        <div className="rounded-lg border border-border bg-card px-4 py-8 text-center text-xs text-muted-foreground">
          {pick({
            zh: '未在本机扫描到可用 Skills',
            en: 'No skills discovered on this machine',
          })}
        </div>
      );
    }
    const normalizedAllowed = Array.from(
      new Set(bot.allowed_skills.map(normalizeSkillName).filter(Boolean)),
    );
    return (
      <div className="divide-y divide-border/70 overflow-hidden rounded-lg border border-border bg-card">
        {skills.map((skill) => {
          const enabled =
            normalizedAllowed.includes(skill.name) ||
            bot.allowed_skills.includes(skill.id);
          return (
            <DrillRow
              key={skill.id}
              icon={<Sparkles aria-hidden className="size-4" />}
              label={skill.name}
              hint={skill.description || skill.source}
              control={
                <Switch
                  checked={enabled}
                  aria-label={skill.name}
                  onCheckedChange={(checked) => {
                    const next = checked
                      ? Array.from(new Set([...normalizedAllowed, skill.name]))
                      : normalizedAllowed.filter((name) => name !== skill.name);
                    void onUpdateBot({ allowed_skills: next });
                  }}
                />
              }
            />
          );
        })}
      </div>
    );
  }

  // Memory drill-in (backed by GET /v1/bots/{bot_id}/memory)
  const topics = memoryQuery.data?.items ?? [];
  if (topics.length === 0) {
    return (
      <div className="flex flex-col items-center justify-center gap-2 rounded-lg border border-border bg-card px-4 py-10 text-muted-foreground">
        <Brain aria-hidden className="size-6 opacity-60" />
        <span className="text-sm font-medium">{t('bot.memEmpty')}</span>
      </div>
    );
  }

  return (
    <div className="divide-y divide-border/70 overflow-hidden rounded-lg border border-border bg-card">
      {topics.map((topic) => (
        <div key={topic.name} className="flex items-start gap-2.5 px-3 py-2.5">
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1.5">
              <span className="truncate font-mono text-xs font-medium text-foreground">
                {topic.name}
              </span>
              <span className="rounded bg-muted px-1 py-0.5 text-2xs text-muted-foreground">
                {topic.type}
              </span>
            </div>
            {topic.description ? (
              <p className="mt-0.5 text-xs leading-relaxed text-foreground/85">
                {topic.description}
              </p>
            ) : null}
            <div className="mt-0.5 font-mono text-2xs text-muted-foreground">
              <RelativeTime value={topic.updated_at} />
            </div>
          </div>
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={t('bot.forget')}
                onClick={() => {
                  void onDeleteMemoryTopic(topic);
                }}
              >
                <Trash2 aria-hidden className="size-3.5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="left">{t('bot.forget')}</TooltipContent>
          </Tooltip>
        </div>
      ))}
    </div>
  );
}
