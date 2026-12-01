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
import { Switch } from '@/components/ui/switch';
import { paths } from '@/config/paths';
import { useShell, useWorkbench } from '@/features/connection';
import {
  DeleteBotDialog,
  getBotExtra,
  useWorkbenchWorktreesStore,
  type BotWhoCanAsk,
} from '@/features/sessions';
import { useI18n } from '@/hooks/use-i18n';
import {
  HARNESSES,
  type WorkbenchBot,
  type WorkbenchConnector,
} from '@/lib/api';
import { useUiStore, type BotDrillSection } from '@/store/ui';

function SectionGroup({
  title,
  children,
}: {
  title: string;
  children: ReactNode;
}) {
  return (
    <section className="mt-4.5">
      <h3 className="px-0.5 pb-1.5 text-xs font-semibold tracking-wide text-muted-foreground">
        {title}
      </h3>
      <div className="divide-y divide-border overflow-hidden rounded-lg border border-border bg-card shadow-sm">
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

export interface BotInfoPanelProps {
  botId: string;
}

export function BotInfoPanel({ botId }: BotInfoPanelProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const navigate = useNavigate();
  const { data: workbench, refresh } = useWorkbench();

  const botDrill = useUiStore((s) => s.botDrill);
  const setBotDrill = useUiStore((s) => s.setBotDrill);
  const openPanelTab = useUiStore((s) => s.openPanelTab);

  const bot = workbench?.bots.find((b) => b.id === botId) ?? null;

  const [avatarOpen, setAvatarOpen] = useState(false);
  const [handleDraft, setHandleDraft] = useState(`@${botId}`);
  const [deleteDialogOpen, setDeleteDialogOpen] = useState(false);

  const botExtras = useWorkbenchWorktreesStore((s) => s.botExtras);
  const worktrees = useWorkbenchWorktreesStore((s) => s.worktrees);
  const setBotWhoCanAsk = useWorkbenchWorktreesStore((s) => s.setBotWhoCanAsk);
  const archiveBotLocal = useWorkbenchWorktreesStore((s) => s.archiveBot);
  const hardDeleteBotLocal = useWorkbenchWorktreesStore((s) => s.hardDeleteBot);

  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    setHandleDraft(`@${botId}`);
    setDeleteDialogOpen(false);
  }, [botId]);

  const updateBot = useCallback(
    async (patch: Partial<WorkbenchBot> & { newId?: string }) => {
      if (!shell || !bot) return;
      try {
        await shell.api.updateBot(bot.id, patch);
        await refresh();
      } catch (err) {
        if (mountedRef.current) {
          toast.error(err instanceof Error ? err.message : String(err));
        }
      }
    },
    [bot, refresh, shell],
  );

  const toggleConnector = useCallback(
    async (conn: WorkbenchConnector) => {
      if (!shell || !bot) return;
      const allowed = conn.allowBots.includes(bot.id);
      const allowBots = allowed
        ? conn.allowBots.filter((id) => id !== bot.id)
        : [...conn.allowBots, bot.id];
      try {
        await shell.api.updateConnector(conn.id, { allowBots });
        await refresh();
      } catch (err) {
        if (mountedRef.current) {
          toast.error(err instanceof Error ? err.message : String(err));
        }
      }
    },
    [bot, refresh, shell],
  );

  const deleteMemory = useCallback(
    async (memId: string) => {
      if (!shell || !bot) return;
      try {
        await shell.api.deleteBotMemory(bot.id, memId);
        await refresh();
      } catch (err) {
        if (mountedRef.current) {
          toast.error(err instanceof Error ? err.message : String(err));
        }
      }
    },
    [bot, refresh, shell],
  );

  const commitHandle = async () => {
    if (!bot || !workbench) return;
    const result = validateBotHandle(
      handleDraft,
      bot.id,
      workbench.bots.map((b) => b.id),
    );
    if ('errorKey' in result) {
      toast.error(t(result.errorKey));
      setHandleDraft(`@${bot.id}`);
      return;
    }
    if (result.handle === bot.id) {
      setHandleDraft(`@${bot.id}`);
      return;
    }
    if (!shell) return;
    try {
      await shell.api.updateBot(bot.id, { newId: result.handle });
      await refresh();
      if (mountedRef.current) {
        setHandleDraft(`@${result.handle}`);
        toast.success(t('bot.updated'));
        void navigate(paths.bot.getHref(result.handle), { replace: true });
      }
    } catch (err) {
      if (mountedRef.current) {
        toast.error(err instanceof Error ? err.message : String(err));
        setHandleDraft(`@${bot.id}`);
      }
    }
  };

  const handleHandleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Enter') {
      event.preventDefault();
      event.currentTarget.blur();
    } else if (event.key === 'Escape' && bot) {
      setHandleDraft(`@${bot.id}`);
      event.currentTarget.blur();
    }
  };

  const handleArchiveBot = async (targetBotId: string) => {
    if (shell) {
      await shell.api.updateBot(targetBotId, { enabled: false });
      await refresh();
    }
    archiveBotLocal(targetBotId);
    if (mountedRef.current) {
      toast.success(t('bot.archivedToast', { id: targetBotId }));
      void navigate(paths.root.getHref());
    }
  };

  const handleHardDeleteBot = async (
    targetBotId: string,
    reassignToBotId: string,
  ) => {
    if (shell) {
      const metaEntries = Object.values(workbench?.sessionMeta ?? {});
      for (const meta of metaEntries) {
        if (meta.botId === targetBotId && !meta.isHome) {
          await shell.api.updateSessionMeta(meta.sessionId, {
            botId: reassignToBotId,
          });
        }
      }
      await shell.api.deleteBot(targetBotId);
      await refresh();
    }
    hardDeleteBotLocal(targetBotId, reassignToBotId);
    if (mountedRef.current) {
      toast.success(
        t('bot.hardDeletedToast', {
          id: targetBotId,
          target: reassignToBotId,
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
            <span className="truncate">@{bot.id}</span>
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
            bot={bot}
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
            projects={workbench?.projects ?? []}
            connectors={workbench?.connectors ?? []}
            onUpdateBot={updateBot}
            onToggleConnector={toggleConnector}
            onDeleteMemory={deleteMemory}
          />
        )}
      </div>
    );
  }

  const harnessSpec = HARNESSES[bot.engine];
  const connCount = (workbench?.connectors ?? []).filter((c) =>
    c.allowBots.includes(bot.id),
  ).length;
  const toolCount = Object.values(bot.tools).filter(Boolean).length;
  const unitGe = t('bot.unitGe');
  const formatCount = (count: number) =>
    unitGe ? `${count} ${unitGe}` : String(count);

  return (
    <div className="h-full overflow-y-auto overscroll-contain px-4 pt-4 pb-8">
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
                icon={bot.icon}
                color={bot.color}
                avatar={bot.avatar}
                size="lg"
              />
            </button>
          </PopoverTrigger>
          <PopoverContent align="start" className="w-64 p-3">
            <BotAvatarPicker
              avatar={bot.avatar}
              icon={bot.icon}
              color={bot.color}
              onChange={(patch) => {
                void updateBot(patch);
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
            {pick(bot.role)}
          </span>
        </div>
      </div>

      {/* Agent Group */}
      <SectionGroup title={t('bot.agent')}>
        <DrillTriggerRow
          label={t('bot.agent')}
          value={
            <span className="inline-flex items-center gap-1.5 text-foreground/85">
              <HarnessIcon engine={bot.engine} className="size-3.5" />
              <span>{pick(harnessSpec.label)}</span>
            </span>
          }
          onClick={() => {
            setBotDrill('agent');
          }}
        />
        <DrillTriggerRow
          label={t('bot.permissions')}
          value={t(permLabelKey(bot.perm))}
          onClick={() => {
            setBotDrill('perm');
          }}
        />
        <DrillTriggerRow
          label={t('bot.computer')}
          value={
            bot.computer === 'local' ? t('bot.localMac') : t('bot.cloudBox')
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
                {bot.patrol.every}
              </span>
              <Switch
                checked={bot.patrol.on}
                aria-label={t('bot.patrol')}
                onCheckedChange={(on) => {
                  void updateBot({ patrol: { ...bot.patrol, on } });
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
                checked={bot.memTidy.on}
                aria-label={t('bot.memTidy')}
                onCheckedChange={(on) => {
                  void updateBot({ memTidy: { on } });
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
          value={<span className="font-mono text-xs">Soul</span>}
          onClick={() => {
            setBotDrill('soul');
          }}
        />
        <DrillTriggerRow
          label={t('bot.memory')}
          value={`${bot.memory.length} ${t('bot.items')}`}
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
            <select
              aria-label={t('bot.whoCanAsk')}
              value={getBotExtra(botExtras, bot.id).whoCanAsk}
              onChange={(event) => {
                const next = event.target.value;
                if (
                  next === 'only_you' ||
                  next === 'workspace' ||
                  next === 'connectors'
                ) {
                  setBotWhoCanAsk(bot.id, next satisfies BotWhoCanAsk);
                }
              }}
              className="h-7 rounded-md border border-border bg-background px-2 text-xs text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <option value="only_you">{t('bot.whoOnlyYou')}</option>
              <option value="workspace">{t('bot.whoWorkspace')}</option>
              <option value="connectors">{t('bot.whoConnectors')}</option>
            </select>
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
          value={formatCount(bot.projects.length)}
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
          value={String(bot.skills.length)}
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
              checked={bot.mute}
              aria-label={t('bot.muteNotif')}
              onCheckedChange={(mute) => {
                void updateBot({ mute });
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
                checked={bot.notify[key] && !bot.mute}
                disabled={bot.mute}
                aria-label={t(labelKey)}
                onCheckedChange={(checked) => {
                  void updateBot({
                    notify: { ...bot.notify, [key]: checked },
                  });
                }}
              />
            }
          />
        ))}
      </SectionGroup>

      {/* Delete Bot Zone (D6 two-step modal: Archive vs Hard Delete & Reassign) */}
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
        allBots={workbench?.bots ?? []}
        ownedWorktreeCount={
          worktrees.filter((wt) => wt.ownerBotId === bot.id).length
        }
        onArchive={handleArchiveBot}
        onHardDelete={handleHardDeleteBot}
      />
    </div>
  );
}
