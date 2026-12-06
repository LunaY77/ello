import { useQueryClient } from '@tanstack/react-query';
import { ChevronLeft, ChevronRight, Trash2 } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from 'react';
import { useNavigate } from 'react-router';
import { toast } from 'sonner';

import { permLabelKey, validateBotHandle } from '../model/panel-helpers';

import { BotAgentPicker } from './BotAgentPicker';
import { BotInfoDrills } from './BotInfoDrills';
import { ItemsPanel } from './ItemsPanel';
import { SoulCard } from './SoulCard';

import {
  BotAvatar,
  BotAvatarPicker,
  HarnessIcon,
} from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';
import { paths } from '@/config/paths';
import {
  queryKeys,
  useBootstrapWorktrees,
  useBotDetail,
  useBots,
  useConnectors,
  useProjects,
  useShell,
} from '@/features/connection';
import { DeleteBotDialog } from '@/features/sessions';
import { useI18n } from '@/hooks/use-i18n';
import {
  isBotColorToken,
  isBotIconName,
  isHarnessId,
  type Connector,
  type MemoryTopicItem,
  type UpdateBotInput,
  type WhoCanAskMode,
} from '@/lib/api';
import { harnessText } from '@/lib/delegation';
import { describeError } from '@/lib/errors';
import { useUiStore, type BotDrillSection } from '@/store/ui';

function SectionGroup({
  title,
  children,
}: {
  title: string;
  children: ReactNode;
}) {
  return (
    <section className="mt-4">
      <h3 className="px-0.5 pb-1.5 text-[11px] font-medium text-muted-foreground">
        {title}
      </h3>
      <div className="divide-y divide-border/70 border-y border-border bg-card">
        {children}
      </div>
    </section>
  );
}

function DrillTriggerRow({
  label,
  value,
  onClick,
}: {
  label: string;
  value: ReactNode;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      className="flex min-h-11 w-full items-center gap-3 px-3 py-1.5 text-left transition-colors hover:bg-accent/50"
    >
      <span className="min-w-0 flex-1 text-sm text-foreground">{label}</span>
      <span className="min-w-0 truncate text-sm text-muted-foreground">
        {value}
      </span>
      <ChevronRight
        aria-hidden
        className="size-3.5 shrink-0 text-muted-foreground"
      />
    </button>
  );
}

function ControlRow({ label, control }: { label: string; control: ReactNode }) {
  return (
    <div className="flex min-h-11 items-center gap-3 px-3 py-1.5">
      <span className="min-w-0 flex-1 text-sm text-foreground">{label}</span>
      <span className="flex shrink-0 items-center gap-2">{control}</span>
    </div>
  );
}

function formatPatrolEvery(sec: number): string {
  if (sec < 60) return `${sec}s`;
  if (sec < 3600) return `${Math.round(sec / 60)}m`;
  return `${Math.round(sec / 3600)}h`;
}

export interface BotInfoPanelProps {
  botId: string;
}

export function BotInfoPanel({ botId }: BotInfoPanelProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const navigate = useNavigate();
  const queryClient = useQueryClient();

  const botDetailQuery = useBotDetail(botId);
  const { bots } = useBots({ include_paused: true });
  const { projects } = useProjects();
  const { connectors } = useConnectors();
  const worktrees = useBootstrapWorktrees();

  const botDrill = useUiStore((s) => s.botDrill);
  const setBotDrill = useUiStore((s) => s.setBotDrill);
  const openPanelTab = useUiStore((s) => s.openPanelTab);

  const bot = botDetailQuery.data ?? bots.find((b) => b.id === botId) ?? null;

  const [avatarOpen, setAvatarOpen] = useState(false);
  const [infoView, setInfoView] = useState<'overview' | 'items'>('overview');
  const [handleDraft, setHandleDraft] = useState(
    bot ? `@${bot.handle}` : `@${botId}`,
  );
  const [deleteDialogOpen, setDeleteDialogOpen] = useState(false);

  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    setHandleDraft(bot ? `@${bot.handle}` : `@${botId}`);
    setDeleteDialogOpen(false);
  }, [bot, botId]);

  const invalidateBot = useCallback(async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: queryKeys.botDetail(botId) }),
      queryClient.invalidateQueries({ queryKey: queryKeys.botsRoot() }),
      queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() }),
    ]);
  }, [botId, queryClient]);

  const updateBot = useCallback(
    async (patch: Omit<UpdateBotInput, 'expected_revision'>) => {
      if (!shell || !bot) return;
      try {
        await shell.api.updateBot(bot.id, {
          ...patch,
          expected_revision: bot.revision,
        });
        await invalidateBot();
      } catch (err) {
        if (mountedRef.current) {
          toast.error(describeError(err).text);
        }
      }
    },
    [bot, invalidateBot, shell],
  );

  const toggleProject = useCallback(
    async (projectId: string, currentlyLinked: boolean) => {
      if (!shell || !bot) return;
      try {
        if (currentlyLinked) {
          await shell.api.revokeBotProject(bot.id, projectId);
        } else {
          await shell.api.grantBotProject(bot.id, projectId, 'member');
        }
        await invalidateBot();
      } catch (err) {
        if (mountedRef.current) {
          toast.error(describeError(err).text);
        }
      }
    },
    [bot, invalidateBot, shell],
  );

  const toggleConnector = useCallback(
    async (conn: Connector) => {
      if (!shell || !bot) return;
      const allowed = conn.allowed_bot_ids.includes(bot.id);
      try {
        if (allowed) {
          await shell.api.revokeConnectorBotAcl(conn.id, bot.id);
        } else {
          await shell.api.grantConnectorBotAcl(conn.id, bot.id);
        }
        await queryClient.invalidateQueries({
          queryKey: queryKeys.connectorsRoot(),
        });
      } catch (err) {
        if (mountedRef.current) {
          toast.error(describeError(err).text);
        }
      }
    },
    [bot, queryClient, shell],
  );

  const deleteMemoryTopic = useCallback(
    async (topic: MemoryTopicItem) => {
      if (!shell || !bot) return;
      try {
        await shell.api.deleteBotMemoryTopic(
          bot.id,
          topic.name,
          topic.revision,
        );
        await Promise.all([
          queryClient.invalidateQueries({
            queryKey: queryKeys.botMemory(bot.id),
          }),
          queryClient.invalidateQueries({
            queryKey: queryKeys.botDetail(bot.id),
          }),
        ]);
      } catch (err) {
        if (mountedRef.current) {
          toast.error(describeError(err).text);
        }
      }
    },
    [bot, queryClient, shell],
  );

  const commitHandle = async () => {
    if (!bot) return;
    const result = validateBotHandle(
      handleDraft,
      bot.handle,
      bots.map((b) => b.handle),
    );
    if ('errorKey' in result) {
      toast.error(t(result.errorKey));
      setHandleDraft(`@${bot.handle}`);
      return;
    }
    if (result.handle === bot.handle) {
      setHandleDraft(`@${bot.handle}`);
      return;
    }
    if (!shell) return;
    try {
      await shell.api.updateBot(bot.id, {
        handle: result.handle,
        expected_revision: bot.revision,
      });
      await invalidateBot();
      if (mountedRef.current) {
        setHandleDraft(`@${result.handle}`);
        toast.success(t('bot.updated'));
      }
    } catch (err) {
      if (mountedRef.current) {
        toast.error(describeError(err).text);
        setHandleDraft(`@${bot.handle}`);
      }
    }
  };

  const handleHandleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Enter') {
      event.preventDefault();
      event.currentTarget.blur();
    } else if (event.key === 'Escape' && bot) {
      setHandleDraft(`@${bot.handle}`);
      event.currentTarget.blur();
    }
  };

  const handleArchiveBot = async (targetBotId: string) => {
    if (shell) {
      await shell.api.deleteBot(targetBotId, { mode: 'archive' });
      await invalidateBot();
    }
    if (mountedRef.current) {
      toast.success(t('bot.archivedToast', { id: bot?.handle ?? targetBotId }));
      void navigate(paths.root.getHref());
    }
  };

  const handleHardDeleteBot = async (
    targetBotId: string,
    reassignToBotId: string,
  ) => {
    if (shell) {
      await shell.api.deleteBot(targetBotId, {
        mode: 'hard',
        reassign_to_bot_id: reassignToBotId || null,
      });
      await Promise.all([
        invalidateBot(),
        queryClient.invalidateQueries({ queryKey: queryKeys.sessionsRoot() }),
      ]);
    }
    const targetBot = bots.find((b) => b.id === reassignToBotId);
    if (mountedRef.current) {
      toast.success(
        t('bot.hardDeletedToast', {
          id: bot?.handle ?? targetBotId,
          target: targetBot?.handle ?? reassignToBotId,
        }),
      );
      void navigate(paths.root.getHref());
    }
  };

  if (!bot) {
    return (
      <div className="flex h-full items-center justify-center p-6 text-sm text-muted-foreground">
        @{botId}
      </div>
    );
  }

  const drillTitle = (section: Exclude<BotDrillSection, null>): string => {
    switch (section) {
      case 'agent':
        return t('bot.agentAndModel');
      case 'perm':
        return t('bot.permissions');
      case 'computer':
        return t('bot.computer');
      case 'connectors':
        return t('nav.connectors');
      case 'projects':
        return t('bot.linkedProj');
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

  if (botDrill !== null) {
    return (
      <div className="h-full overflow-y-auto overscroll-contain px-4 pt-3 pb-8">
        <div className="mb-3.5 flex items-center gap-2">
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t('nav.back')}
            onClick={() => {
              setBotDrill(null);
            }}
          >
            <ChevronLeft aria-hidden className="size-4" />
          </Button>
          <nav
            aria-label="breadcrumb"
            className="flex min-w-0 flex-1 items-center gap-1.5 overflow-hidden text-sm whitespace-nowrap text-muted-foreground"
          >
            <span className="truncate">@{bot.handle}</span>
            <span aria-hidden className="opacity-60">
              /
            </span>
            <span>{t('nav.settings')}</span>
            <span aria-hidden className="opacity-60">
              /
            </span>
            <span className="truncate font-semibold text-foreground">
              {drillTitle(botDrill)}
            </span>
          </nav>
        </div>

        {botDrill === 'agent' ? (
          <BotAgentPicker bot={bot} onUpdate={updateBot} />
        ) : botDrill === 'soul' ? (
          <SoulCard
            botId={bot.id}
            popout
            onPopout={() => {
              openPanelTab({
                id: `soul:${bot.id}`,
                kind: 'soul',
                botId: bot.id,
              });
            }}
          />
        ) : (
          <BotInfoDrills
            drill={botDrill}
            bot={bot}
            projects={projects}
            connectors={connectors}
            onUpdateBot={updateBot}
            onToggleProject={toggleProject}
            onToggleConnector={toggleConnector}
            onDeleteMemoryTopic={deleteMemoryTopic}
          />
        )}
      </div>
    );
  }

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
    bot.tools_config.computer_use,
  ].filter(Boolean).length;
  const memoryTopicCount = botDetailQuery.data?.memory_stats.topic_count ?? 0;
  const unitGe = t('bot.unitGe');
  const formatCount = (count: number) =>
    unitGe ? `${count} ${unitGe}` : String(count);

  if (infoView === 'items') {
    return (
      <div className="flex h-full min-h-0 flex-col bg-card">
        <div className="flex h-9 shrink-0 items-center justify-between border-b border-border px-3">
          <div className="inline-flex items-center rounded-md border border-border bg-muted/60 p-0.5">
            <button
              type="button"
              aria-pressed={false}
              onClick={() => {
                setInfoView('overview');
              }}
              className="h-6 rounded-[5px] px-2.5 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground"
            >
              {pick({ zh: '概览', en: 'Overview' })}
            </button>
            <button
              type="button"
              aria-pressed={true}
              onClick={() => {
                setInfoView('items');
              }}
              className="h-6 rounded-[5px] bg-card px-2.5 text-xs font-medium text-foreground"
            >
              {pick({ zh: '工作项', en: 'Items' })}
            </button>
          </div>
          <span className="truncate font-mono text-[11px] text-muted-foreground">
            @{bot.handle}
          </span>
        </div>
        <div className="min-h-0 flex-1 overflow-hidden">
          <ItemsPanel botId={bot.id} />
        </div>
      </div>
    );
  }

  return (
    <div className="h-full overflow-y-auto overscroll-contain bg-card px-4 pt-3 pb-8">
      {/* Quiet Overview / Items switch */}
      <div className="mb-3 flex items-center justify-between">
        <div className="inline-flex items-center rounded-md border border-border bg-muted/60 p-0.5">
          <button
            type="button"
            aria-pressed={true}
            onClick={() => {
              setInfoView('overview');
            }}
            className="h-6 rounded-[5px] bg-card px-2.5 text-xs font-medium text-foreground"
          >
            {pick({ zh: '概览', en: 'Overview' })}
          </button>
          <button
            type="button"
            aria-pressed={false}
            onClick={() => {
              setInfoView('items');
            }}
            className="h-6 rounded-[5px] px-2.5 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground"
          >
            {pick({ zh: '工作项', en: 'Items' })}
          </button>
        </div>
      </div>

      {/* Header: Editable Avatar + Inline Handle + Role */}
      <div className="flex items-center gap-3 px-0.5 pb-1">
        <Popover open={avatarOpen} onOpenChange={setAvatarOpen}>
          <PopoverTrigger asChild>
            <button
              type="button"
              aria-label={t('bot.changeAvatar')}
              className="shrink-0 rounded-[12px] transition-transform hover:scale-[1.04]"
            >
              <BotAvatar
                icon={isBotIconName(bot.icon) ? bot.icon : 'code'}
                color={isBotColorToken(bot.color) ? bot.color : 'indigo'}
                avatar={bot.avatar_ref ?? undefined}
                size="lg"
              />
            </button>
          </PopoverTrigger>
          <PopoverContent align="start" className="w-64 p-3">
            <BotAvatarPicker
              avatar={bot.avatar_ref ?? undefined}
              icon={isBotIconName(bot.icon) ? bot.icon : 'code'}
              color={isBotColorToken(bot.color) ? bot.color : 'indigo'}
              onChange={(patch) => {
                void updateBot({
                  icon: patch.icon,
                  color: patch.color,
                  avatar_ref:
                    'avatar' in patch ? (patch.avatar ?? null) : undefined,
                });
              }}
            />
          </PopoverContent>
        </Popover>

        <div className="grid min-w-0 flex-1 gap-0.5">
          <label className="sr-only" htmlFor={`bot-handle-${bot.id}`}>
            {t('bot.handle')}
          </label>
          <input
            id={`bot-handle-${bot.id}`}
            type="text"
            value={handleDraft}
            onChange={(event) => {
              setHandleDraft(event.target.value);
            }}
            onBlur={() => {
              void commitHandle();
            }}
            onKeyDown={handleHandleKeyDown}
            spellCheck={false}
            autoComplete="off"
            className="-ml-1.5 w-full rounded-md border border-transparent bg-transparent px-1.5 py-0.5 text-base font-semibold tracking-tight text-foreground transition-colors hover:bg-accent/50 focus:border-primary focus:bg-muted/60 focus:outline-none"
          />
          <span className="truncate text-xs text-muted-foreground">
            {bot.role}
          </span>
        </div>
      </div>

      {/* Agent Group */}
      <SectionGroup title={t('bot.agent')}>
        <DrillTriggerRow
          label={t('bot.agent')}
          value={
            <span className="inline-flex items-center gap-1.5 text-foreground/85">
              <HarnessIcon engine={harnessId} className="size-3.5" />
              <span>{harnessLabel}</span>
            </span>
          }
          onClick={() => {
            setBotDrill('agent');
          }}
        />
        <DrillTriggerRow
          label={t('bot.permissions')}
          value={t(permLabelKey(bot.default_permission_mode))}
          onClick={() => {
            setBotDrill('perm');
          }}
        />
        <DrillTriggerRow
          label={t('bot.computer')}
          value={
            bot.computer_target === 'local'
              ? t('bot.localMac')
              : t('bot.cloudBox')
          }
          onClick={() => {
            setBotDrill('computer');
          }}
        />
        <ControlRow
          label={t('bot.active')}
          control={
            <Switch
              checked={bot.enabled}
              aria-label={t('bot.active')}
              onCheckedChange={(enabled) => {
                void updateBot({ enabled });
              }}
            />
          }
        />
      </SectionGroup>

      {/* Schedule Group */}
      <SectionGroup title={t('bot.schedGroup')}>
        <ControlRow
          label={t('bot.patrol')}
          control={
            <>
              <span className="text-xs text-muted-foreground tabular-nums">
                {formatPatrolEvery(bot.patrol_config.every_sec)}
              </span>
              <Switch
                checked={bot.patrol_config.enabled}
                aria-label={t('bot.patrol')}
                onCheckedChange={(enabled) => {
                  void updateBot({
                    patrol_config: { ...bot.patrol_config, enabled },
                  });
                }}
              />
            </>
          }
        />
        <ControlRow
          label={t('bot.memTidy')}
          control={
            <>
              <span className="text-xs text-muted-foreground">
                {t('bot.nightly')}
              </span>
              <Switch
                checked={bot.mem_tidy_config.enabled}
                aria-label={t('bot.memTidy')}
                onCheckedChange={(enabled) => {
                  void updateBot({
                    mem_tidy_config: { ...bot.mem_tidy_config, enabled },
                  });
                }}
              />
            </>
          }
        />
      </SectionGroup>

      {/* Soul & Memory Group */}
      <SectionGroup title={t('bot.soulMem')}>
        <DrillTriggerRow
          label={t('bot.soul')}
          value={<span className="font-mono text-xs">SOUL.md</span>}
          onClick={() => {
            setBotDrill('soul');
          }}
        />
        <DrillTriggerRow
          label={t('bot.memory')}
          value={`${memoryTopicCount} ${t('bot.items')}`}
          onClick={() => {
            setBotDrill('memory');
          }}
        />
      </SectionGroup>

      {/* Access Group */}
      <SectionGroup title={t('bot.access')}>
        <ControlRow
          label={t('bot.whoCanAsk')}
          control={
            <Select
              value={bot.who_can_ask}
              onValueChange={(next) => {
                if (
                  next === 'owner_only' ||
                  next === 'whitelist' ||
                  next === 'any_connector_peer'
                ) {
                  void updateBot({ who_can_ask: next satisfies WhoCanAskMode });
                }
              }}
            >
              <SelectTrigger
                size="sm"
                aria-label={t('bot.whoCanAsk')}
                className="h-7 min-w-32 bg-background text-xs"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="owner_only" className="text-xs">
                  {t('bot.whoOnlyYou')}
                </SelectItem>
                <SelectItem value="whitelist" className="text-xs">
                  {t('bot.whoWorkspace')}
                </SelectItem>
                <SelectItem value="any_connector_peer" className="text-xs">
                  {t('bot.whoConnectors')}
                </SelectItem>
              </SelectContent>
            </Select>
          }
        />
        <DrillTriggerRow
          label={t('nav.connectors')}
          value={formatCount(connCount)}
          onClick={() => {
            setBotDrill('connectors');
          }}
        />
        <DrillTriggerRow
          label={t('bot.linkedProj')}
          value={formatCount(bot.project_ids.length)}
          onClick={() => {
            setBotDrill('projects');
          }}
        />
        <DrillTriggerRow
          label={t('bot.tools')}
          value={String(toolCount)}
          onClick={() => {
            setBotDrill('tools');
          }}
        />
        <DrillTriggerRow
          label={t('bot.skills')}
          value={String(bot.allowed_skills.length)}
          onClick={() => {
            setBotDrill('skills');
          }}
        />
      </SectionGroup>

      {/* Notifications Group */}
      <SectionGroup title={t('bot.notifGroup')}>
        <ControlRow
          label={t('bot.muteNotif')}
          control={
            <Switch
              checked={bot.muted}
              aria-label={t('bot.muteNotif')}
              onCheckedChange={(muted) => {
                void updateBot({ muted });
              }}
            />
          }
        />
        {(
          [
            ['ask', 'bot.onAsk'],
            ['done', 'bot.onDone'],
            ['fail', 'bot.onFail'],
          ] as const
        ).map(([key, labelKey]) => (
          <ControlRow
            key={key}
            label={t(labelKey)}
            control={
              <Switch
                checked={bot.notify_prefs[key] && !bot.muted}
                disabled={bot.muted}
                aria-label={t(labelKey)}
                onCheckedChange={(checked) => {
                  void updateBot({
                    notify_prefs: { ...bot.notify_prefs, [key]: checked },
                  });
                }}
              />
            }
          />
        ))}
      </SectionGroup>

      {/* Delete Bot Zone (two-step modal: Archive vs Hard Delete & Reassign) */}
      <div className="mt-6 flex flex-wrap items-center gap-2">
        <Button
          type="button"
          variant="ghost"
          size="sm"
          className="text-destructive hover:bg-destructive/10 hover:text-destructive"
          onClick={() => {
            setDeleteDialogOpen(true);
          }}
        >
          <Trash2 aria-hidden className="size-3.5" />
          {t('bot.deleteDots')}
        </Button>
      </div>

      <DeleteBotDialog
        open={deleteDialogOpen}
        onOpenChange={setDeleteDialogOpen}
        bot={bot}
        allBots={bots}
        ownedWorktreeCount={
          worktrees.filter((wt) => wt.owner_bot_id === bot.id).length
        }
        onArchive={handleArchiveBot}
        onHardDelete={handleHardDeleteBot}
      />
    </div>
  );
}
