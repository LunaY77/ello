import {
  Check,
  Folder,
  Globe,
  MessageSquare,
  Monitor,
  Sparkles,
  Terminal,
} from 'lucide-react';
import type { ReactNode } from 'react';

import { SESSION_PERMS } from '../model/panel-helpers';

import { BotInfoDrillsMemory } from './BotInfoDrillsMemory';
import { BOT_INFO_COPY } from './BotInfoPanelCopy';

import { Switch } from '@/components/ui/switch';
import { useSkills } from '@/features/connection';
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
            className="flex min-h-10 w-full items-center gap-3 px-3 py-2 text-left transition-colors hover:bg-accent/50"
          >
            <span className="min-w-0 flex-1 truncate text-sm text-foreground">
              {item.label}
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
  title,
  control,
}: {
  icon?: ReactNode;
  label: string;
  title?: string;
  control: ReactNode;
}) {
  return (
    <div title={title} className="flex min-h-10 items-center gap-3 px-3 py-2">
      {icon ? (
        <span className="inline-flex shrink-0 text-muted-foreground">
          {icon}
        </span>
      ) : null}
      <span className="min-w-0 flex-1 truncate text-sm text-foreground">
        {label}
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

  if (drill === 'perm') {
    const items: RadioOption<BotPermissionMode>[] = [
      {
        id: 'inherit',
        label: t('bot.permInherit'),
      },
      ...SESSION_PERMS.map((p) => ({
        id: p.id,
        label: t(p.labelKey),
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
      },
      {
        id: 'cloud',
        label: t('bot.cloudBox'),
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
      },
      {
        id: 'whitelist',
        label: t('bot.whoWorkspace'),
      },
      {
        id: 'any_connector_peer',
        label: t('bot.whoConnectors'),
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
    if (connectors.length === 0) {
      return (
        <div className="rounded-lg border border-border bg-card px-4 py-8 text-center text-xs text-muted-foreground">
          {pick(BOT_INFO_COPY.connectorsEmpty)}
        </div>
      );
    }
    return (
      <div className="divide-y divide-border/70 overflow-hidden rounded-lg border border-border bg-card">
        {connectors.map((conn) => {
          const allowed = conn.allowed_bot_ids.includes(bot.id);
          return (
            <DrillRow
              key={conn.id}
              icon={<MessageSquare aria-hidden className="size-4" />}
              label={conn.name}
              control={
                <Switch
                  checked={allowed}
                  aria-label={conn.name}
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
    if (projects.length === 0) {
      return (
        <div className="rounded-lg border border-border bg-card px-4 py-8 text-center text-xs text-muted-foreground">
          {pick(BOT_INFO_COPY.projectsEmpty)}
        </div>
      );
    }
    return (
      <div className="divide-y divide-border/70 overflow-hidden rounded-lg border border-border bg-card">
        {projects.map((proj) => {
          const linked = bot.project_ids.includes(proj.id);
          return (
            <DrillRow
              key={proj.id}
              icon={<Folder aria-hidden className="size-4" />}
              label={proj.name}
              title={proj.root_path}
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
    return (
      <div className="divide-y divide-border/70 overflow-hidden rounded-lg border border-border bg-card">
        <DrillRow
          icon={<Globe aria-hidden className="size-4" />}
          label={t('bot.tWeb')}
          control={
            <Switch
              checked={bot.tools_config.web}
              aria-label={t('bot.tWeb')}
              onCheckedChange={(web) => {
                void onUpdateBot({
                  tools_config: { ...bot.tools_config, web },
                });
              }}
            />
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

  return (
    <BotInfoDrillsMemory bot={bot} onDeleteMemoryTopic={onDeleteMemoryTopic} />
  );
}
