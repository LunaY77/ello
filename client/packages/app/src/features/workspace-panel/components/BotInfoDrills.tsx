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

import { Button } from '@/components/ui/button';
import { Switch } from '@/components/ui/switch';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import {
  BOT_SKILLS,
  type ComputerTarget,
  type PermissionMode,
  type WorkbenchBot,
  type WorkbenchConnector,
  type WorkbenchProject,
} from '@/lib/api';
import type { BotDrillSection } from '@/store/ui';
import { cn } from '@/utils/cn';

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
      className="divide-y divide-border overflow-hidden rounded-lg border border-border bg-card shadow-sm"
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
  bot: WorkbenchBot;
  projects: readonly WorkbenchProject[];
  connectors: readonly WorkbenchConnector[];
  onUpdateBot: (patch: Partial<WorkbenchBot>) => Promise<void>;
  onToggleConnector: (connector: WorkbenchConnector) => Promise<void>;
  onDeleteMemory: (memId: string) => Promise<void>;
}

export function BotInfoDrills({
  drill,
  bot,
  projects,
  connectors,
  onUpdateBot,
  onToggleConnector,
  onDeleteMemory,
}: BotInfoDrillsProps) {
  const { t, pick } = useI18n();

  if (drill === 'perm') {
    const items: RadioOption<PermissionMode>[] = [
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
        current={bot.perm}
        onSelect={(perm) => {
          void onUpdateBot({ perm });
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
        current={bot.computer}
        onSelect={(computer) => {
          void onUpdateBot({ computer });
        }}
      />
    );
  }

  if (drill === 'connectors') {
    return (
      <div className="divide-y divide-border overflow-hidden rounded-lg border border-border bg-card shadow-sm">
        {connectors.map((conn) => {
          const allowed = conn.allowBots.includes(bot.id);
          const name = pick(conn.name);
          return (
            <DrillRow
              key={conn.id}
              icon={<MessageSquare aria-hidden className="size-4" />}
              label={name}
              hint={t('bot.canMsg')}
              control={
                <Switch
                  checked={allowed}
                  aria-label={`${name} ${t('bot.canMsg')}`}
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
      <div className="divide-y divide-border overflow-hidden rounded-lg border border-border bg-card shadow-sm">
        {projects.map((proj) => {
          const linked = bot.projects.includes(proj.id);
          return (
            <DrillRow
              key={proj.id}
              icon={<Folder aria-hidden className="size-4" />}
              label={proj.name}
              hint={proj.path}
              control={
                <button
                  type="button"
                  role="checkbox"
                  aria-checked={linked}
                  aria-label={proj.name}
                  onClick={() => {
                    const next = linked
                      ? bot.projects.filter((id) => id !== proj.id)
                      : [...bot.projects, proj.id];
                    void onUpdateBot({ projects: next });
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
      <div className="divide-y divide-border overflow-hidden rounded-lg border border-border bg-card shadow-sm">
        <DrillRow
          icon={<Globe aria-hidden className="size-4" />}
          label={t('bot.tWeb')}
          control={
            <Switch
              checked={bot.tools.web}
              aria-label={t('bot.tWeb')}
              onCheckedChange={(web) => {
                void onUpdateBot({ tools: { ...bot.tools, web } });
              }}
            />
          }
        />
        <DrillRow
          icon={<Monitor aria-hidden className="size-4" />}
          label={t('bot.tBrowser')}
          control={
            <Switch
              checked={bot.tools.browser}
              aria-label={t('bot.tBrowser')}
              onCheckedChange={(browser) => {
                void onUpdateBot({ tools: { ...bot.tools, browser } });
              }}
            />
          }
        />
        <DrillRow
          icon={<Terminal aria-hidden className="size-4" />}
          label={t('bot.tTerm')}
          control={
            <Switch
              checked={bot.tools.term}
              aria-label={t('bot.tTerm')}
              onCheckedChange={(term) => {
                void onUpdateBot({ tools: { ...bot.tools, term } });
              }}
            />
          }
        />
      </div>
    );
  }

  if (drill === 'skills') {
    return (
      <div className="divide-y divide-border overflow-hidden rounded-lg border border-border bg-card shadow-sm">
        {BOT_SKILLS.map((skill) => {
          const enabled = bot.skills.includes(skill.id);
          const name = pick(skill.name);
          return (
            <DrillRow
              key={skill.id}
              icon={<Sparkles aria-hidden className="size-4" />}
              label={name}
              control={
                <Switch
                  checked={enabled}
                  aria-label={name}
                  onCheckedChange={(checked) => {
                    const next = checked
                      ? [...bot.skills, skill.id]
                      : bot.skills.filter((id) => id !== skill.id);
                    void onUpdateBot({ skills: next });
                  }}
                />
              }
            />
          );
        })}
      </div>
    );
  }

  // Memory drill-in
  if (bot.memory.length === 0) {
    return (
      <div className="flex flex-col items-center justify-center gap-2 rounded-lg border border-border bg-card px-4 py-10 text-muted-foreground">
        <Brain aria-hidden className="size-6 opacity-60" />
        <span className="text-sm font-medium">{t('bot.memEmpty')}</span>
      </div>
    );
  }

  return (
    <div className="divide-y divide-border overflow-hidden rounded-lg border border-border bg-card shadow-sm">
      {bot.memory.map((item) => (
        <div key={item.id} className="flex items-start gap-2.5 px-3 py-2.5">
          <p className="min-w-0 flex-1 text-sm leading-relaxed text-foreground">
            {pick(item.text)}
            <span className="mt-0.5 block font-mono text-2xs text-muted-foreground">
              {item.date}
            </span>
          </p>
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={t('bot.forget')}
                onClick={() => {
                  void onDeleteMemory(item.id);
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
