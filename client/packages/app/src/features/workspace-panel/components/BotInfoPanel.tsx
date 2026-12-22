import { useQueryClient } from '@tanstack/react-query';
import {
  BellOff,
  BookOpen,
  Copy,
  ListFilter,
  MoreHorizontal,
  Pause,
  Play,
  Settings,
} from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router';
import { toast } from 'sonner';

import { BotChatsPanel } from './BotChatsPanel';
import { BotInfoDrills } from './BotInfoDrills';
import { BOT_INFO_COPY } from './BotInfoPanelCopy';
import { BotSettingsView } from './BotSettingsView';
import { pureBotName } from './items-helpers';
import {
  ItemsPanel,
  type AutomationSummaryRow,
  type ItemFilterGroup,
} from './ItemsPanel';
import { SoulCard } from './SoulCard';

import { BotAvatar } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { paths } from '@/config/paths';
import {
  queryKeys,
  useBootstrapWorktrees,
  useBotDetail,
  useBotMemory,
  useBots,
  useConnectors,
  useProjects,
  useSessions,
  useShell,
  useWorkflows,
} from '@/features/connection';
import {
  DeleteBotDialog,
  deleteBotWithPolicy,
  SESSIONS_COPY,
  teardownBotSpaceResources,
} from '@/features/sessions';
import { useI18n } from '@/hooks/use-i18n';
import {
  ApiError,
  isBotColorToken,
  isBotIconName,
  type Bot,
  type Connector,
  type MemoryTopicItem,
  type UpdateBotInput,
} from '@/lib/api';
import { copyText } from '@/lib/clipboard';
import { describeError } from '@/lib/errors';
import {
  useBotDrill,
  useSelectedInboxId,
  useSelectedItemId,
  useWorkbenchActions,
  type InspectorTab,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

export interface BotInfoPanelProps {
  botId: string;
  /** 受控视图切页（由 Bot Spaces v2 右侧三切页 WorkspacePanel 传入）。 */
  mode?: InspectorTab;
  onRequestModeChange?: (mode: InspectorTab) => void;
  initialSettingsOpen?: boolean;
  onNeedsCountChange?: (count: number) => void;
}

/**
 * 100% 纯净 Bot Home + 原地钻取 Bot Settings：
 * - Sticky 极简顶栏：32×32px 头像（仅 needs_you / running 显右下角同心状态点）+ 纯名（零 @ 前缀）+ 状态副标题 + 严格 3 枚 icon-sm 钮（筛选 / 设置 / 更多）
 * - 主体：无框分组清单（Needs you → In progress → Waiting → Closed + Automations）
 * - 点击 ⚙️ 原地钻取 BotSettingsView，Esc / ⌘[ / ‹ 返回并归焦至 ⚙️
 */
export function BotInfoPanel({
  botId,
  mode,
  onRequestModeChange,
  initialSettingsOpen = false,
  onNeedsCountChange,
}: BotInfoPanelProps) {
  const { locale, pick } = useI18n();
  const shell = useShell();
  const navigate = useNavigate();
  const queryClient = useQueryClient();

  const botDetailQuery = useBotDetail(botId);
  const botMemoryQuery = useBotMemory(botId);
  const { bots } = useBots({ include_paused: true });
  const { projects } = useProjects();
  const { connectors } = useConnectors();
  const { workflows } = useWorkflows({ bot_id: botId });
  const { sessions: botSessions } = useSessions({
    bot_id: botId,
    include_home: true,
    limit: 50,
  });
  const worktrees = useBootstrapWorktrees();

  const botDrill = useBotDrill();
  const selectedInboxId = useSelectedInboxId();
  const selectedItemId = useSelectedItemId();
  const setBotDrill = useWorkbenchActions().setBotDrill;

  const bot = botDetailQuery.data ?? bots.find((b) => b.id === botId) ?? null;

  const [settingsOpen, setSettingsOpen] = useState(
    initialSettingsOpen || botDrill !== null,
  );
  const [memoryDocTab, setMemoryDocTab] = useState<'soul' | 'memory'>('soul');
  const [filterGroup, setFilterGroup] = useState<ItemFilterGroup>('all');
  const [needsYouCount, setNeedsYouCount] = useState(0);
  const [deleteDialogOpen, setDeleteDialogOpen] = useState(false);

  const settingsBtnRef = useRef<HTMLButtonElement>(null);
  const mountedRef = useRef(true);
  const botRef = useRef<Bot | null>(bot);
  const latestRevisionRef = useRef<number>(bot?.revision ?? 1);
  const trackedBotIdRef = useRef<string>(botId);
  const mutationQueueRef = useRef<Promise<void>>(Promise.resolve());

  if (trackedBotIdRef.current !== botId) {
    trackedBotIdRef.current = botId;
    botRef.current = bot;
    latestRevisionRef.current = bot?.revision ?? 1;
    mutationQueueRef.current = Promise.resolve();
  } else if (
    bot &&
    (!botRef.current ||
      botRef.current.id !== botId ||
      bot.revision >= botRef.current.revision)
  ) {
    botRef.current = bot;
    if (bot.revision > latestRevisionRef.current) {
      latestRevisionRef.current = bot.revision;
    }
  }

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    if (botDrill !== null) {
      setSettingsOpen(true);
    }
  }, [botDrill]);

  useEffect(() => {
    if ((selectedInboxId || selectedItemId) && !mode) {
      setSettingsOpen(false);
    }
  }, [mode, selectedInboxId, selectedItemId]);

  useEffect(() => {
    setDeleteDialogOpen(false);
    setFilterGroup('all');
  }, [botId]);

  const invalidateBot = useCallback(async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: queryKeys.botDetail(botId) }),
      queryClient.invalidateQueries({ queryKey: queryKeys.botsRoot() }),
      queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() }),
    ]);
  }, [botId, queryClient]);

  const enqueueBotRevisionMutation = useCallback(
    (execute: (currentBot: Bot, expectedRevision: number) => Promise<Bot>) => {
      const nextTask = mutationQueueRef.current.then(async () => {
        const currentBot = botRef.current;
        if (!shell || !currentBot) return;
        const expected = Math.max(
          latestRevisionRef.current,
          currentBot.revision,
        );
        try {
          const updated = await execute(currentBot, expected);
          latestRevisionRef.current = updated.revision;
          botRef.current = updated;
          await invalidateBot();
        } catch (err) {
          if (err instanceof ApiError && err.status === 409) {
            try {
              const fresh = await shell.api.getBot(currentBot.id);
              latestRevisionRef.current = fresh.revision;
              botRef.current = fresh;
              const retried = await execute(fresh, fresh.revision);
              latestRevisionRef.current = retried.revision;
              botRef.current = retried;
              await invalidateBot();
              return;
            } catch (retryErr) {
              if (mountedRef.current) {
                toast.error(describeError(retryErr).text);
              }
              await invalidateBot();
              return;
            }
          }
          if (mountedRef.current) {
            toast.error(describeError(err).text);
          }
        }
      });
      mutationQueueRef.current = nextTask.catch(() => undefined);
      return nextTask;
    },
    [invalidateBot, shell],
  );

  const updateBot = useCallback(
    async (patch: Omit<UpdateBotInput, 'expected_revision'>) => {
      if (!shell) return;
      await enqueueBotRevisionMutation((currentBot, expectedRevision) =>
        shell.api.updateBot(currentBot.id, {
          ...patch,
          expected_revision: expectedRevision,
        }),
      );
    },
    [enqueueBotRevisionMutation, shell],
  );

  const togglePause = useCallback(async () => {
    if (!shell) return;
    await enqueueBotRevisionMutation(async (currentBot, expectedRevision) => {
      const currentlyPaused = currentBot.paused || !currentBot.enabled;
      const updated = currentlyPaused
        ? await shell.api.resumeBot(currentBot.id, expectedRevision)
        : await shell.api.pauseBot(currentBot.id, expectedRevision);
      if (mountedRef.current) {
        const cleanName = pureBotName(updated.name);
        toast(
          pick(
            currentlyPaused
              ? SESSIONS_COPY.resumedToast(cleanName)
              : SESSIONS_COPY.pausedToast(cleanName),
          ),
        );
      }
      return updated;
    });
  }, [enqueueBotRevisionMutation, pick, shell]);

  const toggleMute = useCallback(async () => {
    if (!shell) return;
    await enqueueBotRevisionMutation((currentBot, expectedRevision) =>
      currentBot.muted
        ? shell.api.unmuteBot(currentBot.id, expectedRevision)
        : shell.api.muteBot(currentBot.id, expectedRevision),
    );
  }, [enqueueBotRevisionMutation, shell]);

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
          queryClient.invalidateQueries({
            queryKey: ['bots', 'memory-index', bot.id],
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

  const handleHardDeleteBot = async (
    targetBotId: string,
    reassignToBotId: string,
  ) => {
    const deletedName = pureBotName(bot?.name ?? targetBotId);
    if (shell) {
      await deleteBotWithPolicy(shell.api, targetBotId, reassignToBotId);
      teardownBotSpaceResources(targetBotId, shell.api);
      await Promise.all([
        invalidateBot(),
        queryClient.invalidateQueries({ queryKey: queryKeys.sessionsRoot() }),
      ]);
    } else {
      teardownBotSpaceResources(targetBotId, null);
    }
    const targetBot = bots.find((b) => b.id === reassignToBotId);
    if (mountedRef.current) {
      if (reassignToBotId) {
        toast.success(
          pick(
            SESSIONS_COPY.deletedReassignToast(
              deletedName,
              pureBotName(targetBot?.name ?? reassignToBotId),
            ),
          ),
        );
      } else {
        toast.success(pick(SESSIONS_COPY.deletedOrphanToast(deletedName)));
      }
      void navigate(paths.root.getHref());
    }
  };

  const handleBackToHome = useCallback(() => {
    setBotDrill(null);
    setSettingsOpen(false);
    onRequestModeChange?.('home');
    requestAnimationFrame(() => {
      settingsBtnRef.current?.focus();
    });
  }, [onRequestModeChange, setBotDrill]);

  const handleNeedsCountChange = useCallback(
    (count: number) => {
      setNeedsYouCount(count);
      onNeedsCountChange?.(count);
    },
    [onNeedsCountChange],
  );

  const automations = useMemo<AutomationSummaryRow[]>(() => {
    return workflows.map((wf) => ({
      id: wf.id,
      name: wf.name,
      schedule:
        wf.schedule_expr?.trim() ||
        (wf.trigger_kind === 'manual'
          ? pick({ zh: '手动触发', en: 'Manual' })
          : wf.trigger_kind === 'event'
            ? pick({ zh: '事件触发', en: 'Event' })
            : pick({ zh: '定时', en: 'Scheduled' })),
      enabled: wf.enabled,
      icon:
        wf.trigger_kind === 'cron' || wf.trigger_kind === 'interval'
          ? 'repeat'
          : 'moon',
    }));
  }, [pick, workflows]);

  if (!bot) {
    return (
      <div className="flex h-full items-center justify-center p-6 text-sm text-muted-foreground">
        {pureBotName(botId)}
      </div>
    );
  }

  const displayName = pureBotName(bot.name);
  const isPaused = bot.paused || !bot.enabled;
  const isRunning =
    bot.runtime_summary.active_run_count > 0 ||
    botSessions.some((s) => {
      const st = s.active_run?.status;
      return st === 'running' || st === 'queued' || st === 'waiting_for_peer';
    });
  const memoryTopicCount =
    botMemoryQuery.data?.items.length ??
    botDetailQuery.data?.memory_stats.topic_count ??
    0;
  const boundProject = projects.find((p) => bot.project_ids.includes(p.id));
  const workspacePath =
    worktrees.find((w) => w.project_id === boundProject?.id)?.path ??
    boundProject?.root_path ??
    `~/.ello/bots/${bot.id}`;

  const activeAutomationsCount = automations.filter((a) => a.enabled).length;
  const statusSubtitle =
    needsYouCount > 0
      ? pick(BOT_INFO_COPY.statusNeedsYou(needsYouCount))
      : isRunning
        ? pick(BOT_INFO_COPY.statusRunning)
        : isPaused
          ? pick(BOT_INFO_COPY.statusPaused)
          : activeAutomationsCount > 0
            ? pick(BOT_INFO_COPY.statusIdleAutomations(activeAutomationsCount))
            : pick(BOT_INFO_COPY.statusIdle);

  const showNeedsDot = needsYouCount > 0;
  const showRunningDot = !showNeedsDot && isRunning;
  const effectiveMode: InspectorTab =
    mode ?? (settingsOpen ? 'settings' : 'home');

  if (effectiveMode === 'chats') {
    return (
      <BotChatsPanel
        botId={bot.id}
        botName={displayName}
        homeSessionId={bot.home_session_id}
      />
    );
  }

  if (effectiveMode === 'memory') {
    return (
      <div
        data-testid="bot-memory-inspector"
        className="flex h-full min-h-0 flex-col bg-card"
      >
        <div className="flex shrink-0 items-center justify-between gap-2 border-b border-border px-3 py-2">
          <div
            role="tablist"
            aria-label={pick({ zh: '记忆文档', en: 'Memory documents' })}
            className="inline-flex rounded-[7px] bg-muted/65 p-0.5"
          >
            <button
              type="button"
              role="tab"
              aria-selected={memoryDocTab === 'soul'}
              data-testid="bot-memory-tab-soul"
              onClick={() => {
                setMemoryDocTab('soul');
              }}
              className={cn(
                'rounded-[5px] px-2.5 py-1 font-mono text-[11px] font-medium transition-colors',
                memoryDocTab === 'soul'
                  ? 'bg-card text-foreground shadow-xs'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              SOUL.md
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={memoryDocTab === 'memory'}
              data-testid="bot-memory-tab-topics"
              onClick={() => {
                setMemoryDocTab('memory');
              }}
              className={cn(
                'rounded-[5px] px-2.5 py-1 font-mono text-[11px] font-medium transition-colors',
                memoryDocTab === 'memory'
                  ? 'bg-card text-foreground shadow-xs'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              MEMORY.md
              {memoryTopicCount > 0 ? ` (${String(memoryTopicCount)})` : ''}
            </button>
          </div>
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto">
          {memoryDocTab === 'soul' ? (
            <SoulCard botId={bot.id} standalone />
          ) : (
            <div className="p-3">
              <BotInfoDrills
                drill="memory"
                bot={bot}
                projects={projects}
                connectors={connectors}
                onUpdateBot={updateBot}
                onToggleProject={toggleProject}
                onToggleConnector={toggleConnector}
                onDeleteMemoryTopic={deleteMemoryTopic}
              />
            </div>
          )}
        </div>
      </div>
    );
  }

  if (effectiveMode === 'settings') {
    return (
      <>
        <BotSettingsView
          bot={bot}
          allBots={bots}
          projects={projects}
          connectors={connectors}
          memoryTopicCount={memoryTopicCount}
          botDrill={botDrill}
          onSetBotDrill={setBotDrill}
          onBackToHome={handleBackToHome}
          onPopoutSoul={() => {
            setMemoryDocTab('soul');
            onRequestModeChange?.('memory');
          }}
          onUpdateBot={updateBot}
          onTogglePause={togglePause}
          onToggleMute={toggleMute}
          onToggleProject={toggleProject}
          onToggleConnector={toggleConnector}
          onDeleteMemoryTopic={deleteMemoryTopic}
          onRequestDelete={() => {
            setDeleteDialogOpen(true);
          }}
        />
        <DeleteBotDialog
          open={deleteDialogOpen}
          bot={bot}
          allBots={bots}
          ownedWorktreeCount={
            worktrees.filter((w) => w.owner_bot_id === bot.id).length
          }
          onOpenChange={setDeleteDialogOpen}
          onHardDelete={handleHardDeleteBot}
        />
      </>
    );
  }

  const homeHeader = (
    <header
      data-testid="bot-home-header"
      className="sticky top-0 z-10 flex shrink-0 items-center gap-2.5 bg-card px-3 pt-3 pb-2"
    >
      {/* 32×32px avatar with concentric 8×8px status dot for needs_you / running */}
      <div className="relative size-8 shrink-0">
        <div className="size-8 overflow-hidden rounded-[8px] ring-1 ring-foreground/[0.10] ring-inset">
          <BotAvatar
            botId={bot.id}
            icon={isBotIconName(bot.icon) ? bot.icon : undefined}
            color={isBotColorToken(bot.color) ? bot.color : 'indigo'}
            avatar={bot.avatar_ref ?? undefined}
            name={displayName}
            size="md"
          />
        </div>
        {showNeedsDot ? (
          <span
            aria-hidden="true"
            title={pick({ zh: '待你处理', en: 'Needs you' })}
            data-testid="bot-home-avatar-dot"
            className="absolute -right-0.5 -bottom-0.5 size-2.5 rounded-full border-2 border-card bg-warning-dot"
          />
        ) : showRunningDot ? (
          <span
            aria-hidden="true"
            title={pick(BOT_INFO_COPY.statusRunning)}
            data-testid="bot-home-avatar-dot"
            className="absolute -right-0.5 -bottom-0.5 size-2.5 animate-breathe rounded-full border-2 border-card bg-running"
          />
        ) : null}
      </div>

      {/* Pure Bot name (zero @ prefix) + compact status subtitle */}
      <div className="min-w-0 flex-1">
        <div className="truncate text-[14px] leading-5 font-semibold text-foreground">
          {displayName}
        </div>
        <div className="truncate text-[12px] text-muted-foreground">
          {statusSubtitle}
        </div>
      </div>

      {/* Strictly 3 icon-sm (28×28px) ghost buttons: Filter / Settings / More */}
      <div className="flex shrink-0 items-center gap-0.5">
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              aria-label={pick({ zh: '筛选工作项', en: 'Filter items' })}
              title={pick({ zh: '筛选工作项', en: 'Filter items' })}
              className={
                filterGroup !== 'all'
                  ? 'bg-accent text-foreground'
                  : 'text-muted-foreground hover:text-foreground'
              }
            >
              <ListFilter aria-hidden className="size-3.5" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-40">
            <DropdownMenuRadioGroup
              value={filterGroup}
              onValueChange={(val) => {
                setFilterGroup(val as ItemFilterGroup);
              }}
            >
              <DropdownMenuRadioItem value="all">
                {pick({ zh: '全部', en: 'All' })}
              </DropdownMenuRadioItem>
              <DropdownMenuRadioItem value="needs_you">
                {pick({ zh: '待你处理', en: 'Needs you' })}
              </DropdownMenuRadioItem>
              <DropdownMenuRadioItem value="in_progress">
                {pick({ zh: '进行中', en: 'In progress' })}
              </DropdownMenuRadioItem>
              <DropdownMenuRadioItem value="waiting">
                {pick({ zh: '等待中', en: 'Waiting' })}
              </DropdownMenuRadioItem>
              <DropdownMenuRadioItem value="planned">
                {pick({ zh: '已规划', en: 'Planned' })}
              </DropdownMenuRadioItem>
              <DropdownMenuRadioItem value="closed">
                {pick({ zh: '已关闭', en: 'Closed' })}
              </DropdownMenuRadioItem>
            </DropdownMenuRadioGroup>
          </DropdownMenuContent>
        </DropdownMenu>

        <Button
          ref={settingsBtnRef}
          type="button"
          variant="ghost"
          size="icon-sm"
          aria-label="Bot Settings"
          title="Bot Settings"
          onClick={() => {
            setBotDrill(null);
            if (onRequestModeChange) {
              onRequestModeChange('settings');
            } else {
              setSettingsOpen(true);
            }
          }}
          className="text-muted-foreground hover:text-foreground"
        >
          <Settings aria-hidden className="size-3.5" />
        </Button>

        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              aria-label={pick({ zh: '更多操作', en: 'More actions' })}
              title={pick({ zh: '更多操作', en: 'More actions' })}
              className="text-muted-foreground hover:text-foreground"
            >
              <MoreHorizontal aria-hidden className="size-3.5" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-48">
            <DropdownMenuItem
              onClick={() => {
                void togglePause();
              }}
            >
              {!isPaused ? (
                <>
                  <Pause aria-hidden className="size-3.5" />
                  <span>{pick({ zh: '暂停 Bot', en: 'Pause bot' })}</span>
                </>
              ) : (
                <>
                  <Play aria-hidden className="size-3.5" />
                  <span>{pick({ zh: '恢复 Bot', en: 'Resume bot' })}</span>
                </>
              )}
            </DropdownMenuItem>
            <DropdownMenuItem
              onClick={() => {
                void toggleMute();
              }}
            >
              <BellOff aria-hidden className="size-3.5" />
              <span>
                {bot.muted
                  ? pick({ zh: '取消静音通知', en: 'Unmute notifications' })
                  : pick({ zh: '静音通知', en: 'Mute notifications' })}
              </span>
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem
              onClick={() => {
                setMemoryDocTab('soul');
                if (onRequestModeChange) {
                  onRequestModeChange('memory');
                }
              }}
            >
              <BookOpen aria-hidden className="size-3.5" />
              <span>{pick({ zh: '查看 SOUL.md', en: 'View SOUL.md' })}</span>
            </DropdownMenuItem>
            <DropdownMenuItem
              onClick={() => {
                void copyText(workspacePath, locale);
                toast.success(
                  pick({
                    zh: '已复制工作目录路径',
                    en: 'Copied workspace path',
                  }),
                );
              }}
            >
              <Copy aria-hidden className="size-3.5" />
              <span>
                {pick({ zh: '复制工作目录路径', en: 'Copy workspace path' })}
              </span>
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </header>
  );

  return (
    <ItemsPanel
      botId={bot.id}
      botDisplayName={displayName}
      headerSlot={homeHeader}
      filterGroup={filterGroup}
      automations={automations}
      onNeedsCountChange={handleNeedsCountChange}
    />
  );
}
