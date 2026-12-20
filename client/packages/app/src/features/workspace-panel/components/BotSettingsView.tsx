import {
  Bot as BotIcon,
  Brain,
  ChevronLeft,
  ChevronRight,
  Folder,
  Laptop,
  Pause,
  Plug,
  Share2,
  Shield,
  Smile,
  Trash2,
  Users,
  Wrench,
} from 'lucide-react';
import {
  useEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from 'react';
import { toast } from 'sonner';

import { permLabelKey, validateBotName } from '../model/panel-helpers';

import { BotAgentPicker } from './BotAgentPicker';
import { BotInfoDrills } from './BotInfoDrills';
import { BOT_INFO_COPY } from './BotInfoPanelCopy';
import { pureBotName } from './items-helpers';
import { SoulCard } from './SoulCard';

import { BotAvatar, BotAvatarPicker } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { Switch } from '@/components/ui/switch';
import { useI18n } from '@/hooks/use-i18n';
import {
  isBotColorToken,
  isBotIconName,
  isHarnessId,
  type Bot,
  type Connector,
  type MemoryTopicItem,
  type Project,
  type UpdateBotInput,
} from '@/lib/api';
import { copyText } from '@/lib/clipboard';
import { harnessText } from '@/lib/delegation';
import type { BotDrillSection } from '@/store/workbench';

function SettingsGroup({
  title,
  children,
}: {
  title: string;
  children: ReactNode;
}) {
  return (
    <section className="flex flex-col gap-1.5">
      <h3 className="px-0.5 text-[11.5px] font-medium text-muted-foreground">
        {title}
      </h3>
      <div className="divide-y divide-border overflow-hidden rounded-[10px] border border-border bg-foreground/[0.025]">
        {children}
      </div>
    </section>
  );
}

function SettingsDrillRow({
  icon,
  label,
  value,
  onClick,
}: {
  icon: ReactNode;
  label: string;
  value?: ReactNode;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      className="flex min-h-[38px] w-full items-center gap-2.5 px-3 py-2 text-left text-[12.5px] text-foreground transition-colors hover:bg-accent focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
    >
      <span
        aria-hidden
        className="inline-flex size-[15px] shrink-0 items-center justify-center text-muted-foreground"
      >
        {icon}
      </span>
      <span className="min-w-0 flex-1 truncate">{label}</span>
      <span className="inline-flex shrink-0 items-center gap-1 text-[12px] text-muted-foreground">
        {value}
        <ChevronRight aria-hidden className="size-3.5 shrink-0 opacity-75" />
      </span>
    </button>
  );
}

function SettingsControlRow({
  icon,
  label,
  valueText,
  control,
}: {
  icon?: ReactNode;
  label: string;
  valueText?: string;
  control: ReactNode;
}) {
  return (
    <div className="flex min-h-[38px] items-center gap-2.5 px-3 py-2 text-[12.5px] text-foreground">
      {icon ? (
        <span
          aria-hidden
          className="inline-flex size-[15px] shrink-0 items-center justify-center text-muted-foreground"
        >
          {icon}
        </span>
      ) : null}
      <div className="min-w-0 flex-1">
        <div className="truncate">{label}</div>
      </div>
      <div className="flex shrink-0 items-center gap-2">
        {valueText ? (
          <span className="text-[12px] text-muted-foreground tabular-nums">
            {valueText}
          </span>
        ) : null}
        {control}
      </div>
    </div>
  );
}

export interface BotSettingsViewProps {
  bot: Bot;
  allBots: readonly Bot[];
  projects: readonly Project[];
  connectors: readonly Connector[];
  memoryTopicCount: number;
  botDrill: BotDrillSection;
  onSetBotDrill: (section: BotDrillSection) => void;
  onBackToHome: () => void;
  onPopoutSoul: () => void;
  onUpdateBot: (
    patch: Omit<UpdateBotInput, 'expected_revision'>,
  ) => Promise<void>;
  onTogglePause?: () => Promise<void>;
  onToggleMute?: () => Promise<void>;
  /** 历史兼容保留；项目绑定已统一收敛为多选 `projects` 钻取页。 */
  onBindProject?: (projectId: string | null) => Promise<void>;
  onToggleProject: (
    projectId: string,
    currentlyLinked: boolean,
  ) => Promise<void>;
  onToggleConnector: (connector: Connector) => Promise<void>;
  onDeleteMemoryTopic: (topic: MemoryTopicItem) => Promise<void>;
  onRequestDelete: () => void;
}

export function BotSettingsView({
  bot,
  allBots,
  projects,
  connectors,
  memoryTopicCount,
  botDrill,
  onSetBotDrill,
  onBackToHome,
  onPopoutSoul,
  onUpdateBot,
  onTogglePause,
  onToggleMute,
  onToggleProject,
  onToggleConnector,
  onDeleteMemoryTopic,
  onRequestDelete,
}: BotSettingsViewProps) {
  const { t, pick } = useI18n();
  const rootRef = useRef<HTMLDivElement>(null);
  const displayName = pureBotName(bot.name);
  const isPaused = bot.paused || !bot.enabled;

  const [avatarOpen, setAvatarOpen] = useState(false);
  const [nameDraft, setNameDraft] = useState(displayName);

  useEffect(() => {
    setNameDraft(pureBotName(bot.name));
  }, [bot.name]);

  useEffect(() => {
    rootRef.current?.focus();
  }, []);

  useEffect(() => {
    const onWinKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.defaultPrevented) return;
      const target = event.target as HTMLElement | null;
      const isEditable =
        target?.tagName === 'INPUT' ||
        target?.tagName === 'TEXTAREA' ||
        target?.isContentEditable;
      if (isEditable) return;
      if (
        document.querySelector(
          '[role="dialog"], [role="listbox"], [role="menu"]',
        )
      ) {
        return;
      }
      if (
        event.key === 'Escape' ||
        ((event.metaKey || event.ctrlKey) && event.key === '[')
      ) {
        event.preventDefault();
        if (botDrill !== null) {
          onSetBotDrill(null);
        } else {
          onBackToHome();
        }
      }
    };
    window.addEventListener('keydown', onWinKeyDown);
    return () => {
      window.removeEventListener('keydown', onWinKeyDown);
    };
  }, [botDrill, onBackToHome, onSetBotDrill]);

  const commitName = async () => {
    const cleaned = pureBotName(nameDraft);
    const result = validateBotName(
      cleaned,
      bot.name,
      allBots.map((b) => b.name),
    );
    if ('errorKey' in result) {
      toast.error(t(result.errorKey));
      setNameDraft(displayName);
      return;
    }
    if (result.name === bot.name) {
      setNameDraft(displayName);
      return;
    }
    await onUpdateBot({ name: result.name });
    toast.success(t('bot.updated'));
  };

  const handleNameKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Enter') {
      event.preventDefault();
      event.currentTarget.blur();
    } else if (event.key === 'Escape') {
      event.stopPropagation();
      setNameDraft(displayName);
      event.currentTarget.blur();
    }
  };

  const handleRootKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const target = event.target as HTMLElement | null;
    const isEditable =
      target?.tagName === 'INPUT' ||
      target?.tagName === 'TEXTAREA' ||
      target?.isContentEditable;

    if (event.key === 'Escape' && !isEditable) {
      event.preventDefault();
      if (botDrill !== null) {
        onSetBotDrill(null);
      } else {
        onBackToHome();
      }
      return;
    }
    if ((event.metaKey || event.ctrlKey) && event.key === '[') {
      event.preventDefault();
      if (botDrill !== null) {
        onSetBotDrill(null);
      } else {
        onBackToHome();
      }
    }
  };

  const drillTitle = (section: Exclude<BotDrillSection, null>): string => {
    switch (section) {
      case 'agent':
        return t('bot.agent');
      case 'perm':
        return t('bot.permissions');
      case 'computer':
        return t('bot.computer');
      case 'connectors':
        return t('nav.connectors');
      case 'projects':
        return t('bot.linkedProj');
      case 'who_can_ask':
        return t('bot.whoCanAsk');
      case 'tools':
        return t('bot.tools');
      case 'skills':
        return t('bot.skills');
      case 'soul':
        return t('bot.soul');
      case 'memory':
        return t('bot.memory');
    }
  };

  const harnessId = isHarnessId(bot.default_harness_id)
    ? bot.default_harness_id
    : 'native';
  const harnessLabel = harnessText(harnessId);
  const connCount = connectors.filter((c) =>
    c.allowed_bot_ids.includes(bot.id),
  ).length;
  const toolCount = [
    bot.tools_config.web,
    bot.tools_config.browser,
    bot.tools_config.terminal,
  ].filter(Boolean).length;

  const linkedProjects = projects.filter((p) => bot.project_ids.includes(p.id));
  const linkedProjectSummary =
    bot.project_ids.length === 0
      ? pick(BOT_INFO_COPY.linkedProjectsNone)
      : linkedProjects.length === 1 && bot.project_ids.length === 1
        ? (linkedProjects[0]?.name ?? '1')
        : linkedProjects.length > 0 && linkedProjects[0]
          ? `${linkedProjects[0].name} +${String(bot.project_ids.length - 1)}`
          : String(bot.project_ids.length);

  const whoCanAskLabel =
    bot.who_can_ask === 'owner_only'
      ? t('bot.whoOnlyYou')
      : bot.who_can_ask === 'whitelist'
        ? t('bot.whoWorkspace')
        : t('bot.whoConnectors');

  return (
    <div
      ref={rootRef}
      tabIndex={-1}
      onKeyDown={handleRootKeyDown}
      data-testid="bot-settings-view"
      className="flex h-full min-h-0 flex-col bg-card outline-none"
    >
      {/* Top breadcrumb bar (h-[38px]) */}
      <div className="flex h-[38px] shrink-0 items-center gap-1.5 border-b border-border px-2 text-[12.5px]">
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          aria-label={t('nav.back')}
          onClick={() => {
            if (botDrill !== null) {
              onSetBotDrill(null);
            } else {
              onBackToHome();
            }
          }}
        >
          <ChevronLeft aria-hidden className="size-4" />
        </Button>

        <nav
          aria-label="breadcrumb"
          className="flex min-w-0 flex-1 items-center gap-1.5 overflow-hidden whitespace-nowrap"
        >
          <button
            type="button"
            onClick={onBackToHome}
            className="truncate text-muted-foreground transition-colors hover:text-foreground"
          >
            {displayName}
          </button>
          <span aria-hidden className="text-muted-foreground/60">
            /
          </span>
          {botDrill !== null ? (
            <>
              <button
                type="button"
                onClick={() => {
                  onSetBotDrill(null);
                }}
                className="text-muted-foreground transition-colors hover:text-foreground"
              >
                {t('nav.settings')}
              </button>
              <span aria-hidden className="text-muted-foreground/60">
                /
              </span>
              <span className="truncate font-semibold text-foreground">
                {drillTitle(botDrill)}
              </span>
            </>
          ) : (
            <span className="truncate font-semibold text-foreground">
              {t('nav.settings')}
            </span>
          )}
        </nav>
      </div>

      {/* Scrollable body */}
      {botDrill !== null ? (
        <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-3 pt-3 pb-6">
          {botDrill === 'agent' ? (
            <BotAgentPicker bot={bot} onUpdate={onUpdateBot} />
          ) : botDrill === 'soul' ? (
            <SoulCard botId={bot.id} popout onPopout={onPopoutSoul} />
          ) : (
            <BotInfoDrills
              drill={botDrill}
              bot={bot}
              projects={projects}
              connectors={connectors}
              onUpdateBot={onUpdateBot}
              onToggleProject={onToggleProject}
              onToggleConnector={onToggleConnector}
              onDeleteMemoryTopic={onDeleteMemoryTopic}
            />
          )}
        </div>
      ) : (
        <div className="flex min-h-0 flex-1 flex-col gap-3.5 overflow-y-auto overscroll-contain px-3 pt-3 pb-6">
          {/* Single-row Identity Card */}
          <div className="flex items-center gap-2.5 rounded-[10px] border border-border bg-foreground/[0.025] px-3 py-2.5">
            <Popover open={avatarOpen} onOpenChange={setAvatarOpen}>
              <PopoverTrigger asChild>
                <button
                  type="button"
                  aria-label={t('bot.changeAvatar')}
                  className="shrink-0 rounded-[8px] ring-1 ring-foreground/[0.10] transition-transform ring-inset hover:scale-[1.03]"
                >
                  <BotAvatar
                    botId={bot.id}
                    icon={isBotIconName(bot.icon) ? bot.icon : undefined}
                    color={isBotColorToken(bot.color) ? bot.color : 'indigo'}
                    avatar={bot.avatar_ref ?? undefined}
                    name={bot.name}
                    size="md"
                  />
                </button>
              </PopoverTrigger>
              <PopoverContent align="start" className="w-64 p-3">
                <BotAvatarPicker
                  avatar={bot.avatar_ref ?? undefined}
                  icon={isBotIconName(bot.icon) ? bot.icon : 'code'}
                  color={isBotColorToken(bot.color) ? bot.color : 'indigo'}
                  onChange={(patch) => {
                    void onUpdateBot({
                      icon: patch.icon,
                      color: patch.color,
                      avatar_ref:
                        'avatar' in patch ? (patch.avatar ?? null) : undefined,
                    });
                  }}
                />
              </PopoverContent>
            </Popover>

            <div className="min-w-0 flex-1">
              <label
                className="sr-only"
                htmlFor={`bot-settings-name-${bot.id}`}
              >
                {t('bot.name')}
              </label>
              <input
                id={`bot-settings-name-${bot.id}`}
                type="text"
                value={nameDraft}
                onChange={(event) => {
                  setNameDraft(event.target.value);
                }}
                onBlur={() => {
                  void commitName();
                }}
                onKeyDown={handleNameKeyDown}
                spellCheck={false}
                autoComplete="off"
                className="-ml-1.5 w-full rounded-md border border-transparent bg-transparent px-1.5 py-0.5 text-[14px] font-semibold text-foreground transition-colors hover:bg-accent/50 focus:border-ring focus:bg-muted/60 focus:outline-none"
              />
            </div>

            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={pick({ zh: '分享 Bot 配置', en: 'Share bot config' })}
              onClick={() => {
                void copyText(`${displayName} (${harnessLabel})`);
                toast.success(
                  pick({ zh: '已复制 Bot 配置摘要', en: 'Bot summary copied' }),
                );
              }}
            >
              <Share2 aria-hidden className="size-3.5" />
            </Button>
          </div>

          {/* 1. Agent */}
          <SettingsGroup title={t('bot.agent')}>
            <SettingsDrillRow
              icon={<BotIcon className="size-3.5" />}
              label={t('bot.agent')}
              value={harnessLabel}
              onClick={() => {
                onSetBotDrill('agent');
              }}
            />
            <SettingsDrillRow
              icon={<Shield className="size-3.5" />}
              label={t('bot.permissions')}
              value={t(permLabelKey(bot.default_permission_mode))}
              onClick={() => {
                onSetBotDrill('perm');
              }}
            />
            <SettingsDrillRow
              icon={<Laptop className="size-3.5" />}
              label={t('bot.computer')}
              value={
                bot.computer_target === 'local'
                  ? t('bot.localMac')
                  : t('bot.cloudBox')
              }
              onClick={() => {
                onSetBotDrill('computer');
              }}
            />
            <SettingsControlRow
              icon={<Pause className="size-3.5" />}
              label={t('bot.pause')}
              control={
                <Switch
                  checked={isPaused}
                  aria-label={t('bot.pause')}
                  onCheckedChange={(nextPaused) => {
                    if (onTogglePause) {
                      void onTogglePause();
                    } else {
                      void onUpdateBot({
                        paused: nextPaused,
                        enabled: !nextPaused,
                      });
                    }
                  }}
                />
              }
            />
          </SettingsGroup>

          {/* 2. Project (multi-select drill-in) */}
          <SettingsGroup title={pick({ zh: '项目', en: 'Project' })}>
            <SettingsDrillRow
              icon={<Folder className="size-3.5" />}
              label={t('bot.linkedProj')}
              value={linkedProjectSummary}
              onClick={() => {
                onSetBotDrill('projects');
              }}
            />
          </SettingsGroup>

          {/* 3. Soul and memory */}
          <SettingsGroup title={t('bot.soulMem')}>
            <SettingsDrillRow
              icon={<Smile className="size-3.5" />}
              label={t('bot.soul')}
              onClick={() => {
                onSetBotDrill('soul');
              }}
            />
            <SettingsDrillRow
              icon={<Brain className="size-3.5" />}
              label={t('bot.memory')}
              value={pick({
                zh: `${String(memoryTopicCount)} 个文件`,
                en: `${String(memoryTopicCount)} files`,
              })}
              onClick={() => {
                onSetBotDrill('memory');
              }}
            />
          </SettingsGroup>

          {/* 4. Access */}
          <SettingsGroup title={t('bot.access')}>
            <SettingsDrillRow
              icon={<Plug className="size-3.5" />}
              label={t('nav.connectors')}
              value={String(connCount)}
              onClick={() => {
                onSetBotDrill('connectors');
              }}
            />
            <SettingsDrillRow
              icon={<Users className="size-3.5" />}
              label={t('bot.whoCanAsk')}
              value={whoCanAskLabel}
              onClick={() => {
                onSetBotDrill('who_can_ask');
              }}
            />
            <SettingsDrillRow
              icon={<Wrench className="size-3.5" />}
              label={t('bot.tools')}
              value={String(toolCount)}
              onClick={() => {
                onSetBotDrill('tools');
              }}
            />
          </SettingsGroup>

          {/* 5. Notifications */}
          <SettingsGroup title={t('bot.notifGroup')}>
            <SettingsControlRow
              label={t('bot.muteNotif')}
              control={
                <Switch
                  checked={bot.muted}
                  aria-label={t('bot.muteNotif')}
                  onCheckedChange={(nextMuted) => {
                    if (onToggleMute) {
                      void onToggleMute();
                    } else {
                      void onUpdateBot({ muted: nextMuted });
                    }
                  }}
                />
              }
            />
          </SettingsGroup>

          {/* Destructive action: borderless red text */}
          <button
            type="button"
            onClick={onRequestDelete}
            className="inline-flex items-center gap-2 self-start rounded-md px-1 py-1.5 text-[12.5px] font-medium text-destructive transition-colors hover:bg-destructive/10 focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
          >
            <Trash2 aria-hidden className="size-3.5" />
            <span>{pick({ zh: '删除 Bot…', en: 'Delete bot…' })}</span>
          </button>
        </div>
      )}
    </div>
  );
}
