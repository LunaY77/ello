import { useQueryClient } from '@tanstack/react-query';
import {
  ArrowRightLeft,
  BellRing,
  Check,
  MessageCircle,
  PanelRight,
  SlidersHorizontal,
  Terminal,
} from 'lucide-react';
import { useMemo, useState, type ReactNode } from 'react';
import { toast } from 'sonner';

import { resolveSessionContext } from '../model/session-meta';

import { HandoffDialog } from './transcript/HandoffDialog';
import {
  getSideChatState,
  useSideChatStore,
  type SideChatThread,
} from './transcript/side-chat-store';
import { SideChatsPopover } from './transcript/SideChatsPopover';
import {
  getTranscriptV2State,
  useTranscriptV2Store,
  type HandoffStrategy,
  type ProcessNoiseLevel,
} from './transcript/transcript-state';

import { BotAvatar } from '@/components/bot-avatar';
import { InlineEdit } from '@/components/inline-edit';
import { PageHeader } from '@/components/layouts';
import { Breathing, StatusDot } from '@/components/status';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  queryKeys,
  useShell,
  useSystemTimerIds,
  useWorkbench,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { HARNESSES, type Session } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { ariaShortcut, shortcutText } from '@/lib/keymap';
import { navigate, navigateBot } from '@/lib/navigation';
import { usePrefsStore } from '@/store/prefs';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';
import { timerDisplayName } from '@/utils/timer-name';

const NOISE_OPTIONS: readonly {
  value: ProcessNoiseLevel;
  labelKey: 'noise.showAll' | 'noise.hideSuccessful' | 'noise.zen';
  descKey: 'noise.showAllDesc' | 'noise.hideSuccessfulDesc' | 'noise.zenDesc';
}[] = [
  {
    value: 'show_all',
    labelKey: 'noise.showAll',
    descKey: 'noise.showAllDesc',
  },
  {
    value: 'hide_successful',
    labelKey: 'noise.hideSuccessful',
    descKey: 'noise.hideSuccessfulDesc',
  },
  {
    value: 'zen',
    labelKey: 'noise.zen',
    descKey: 'noise.zenDesc',
  },
];

/** 解析外部 CLI 接力命令（A9：`cli_resume_command` 仅在项目外部 Harness 会话中展示）。 */
function resolveCliResumeCommand(
  session: Session & { cli_resume_command?: string | null },
  ctx: ReturnType<typeof resolveSessionContext>,
): string | null {
  if (typeof session.cli_resume_command === 'string') {
    const trimmed = session.cli_resume_command.trim();
    return trimmed.length > 0 ? trimmed : null;
  }
  if (ctx.isHome || !ctx.project) return null;
  switch (ctx.engine) {
    case 'claude':
      return `claude --resume ${session.id}`;
    case 'codex':
      return `codex resume ${session.id}`;
    case 'agy':
      return `agy --conversation ${session.id}`;
    default:
      return null;
  }
}

/** 会话顶栏：面包屑、负责 Bot 胶囊、过程降噪三档、旁路索引、Hand off / 终端接力与右侧栏展开入口。 */
export function SessionHeader({
  session,
}: {
  session: Session & { cli_resume_command?: string | null };
}) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const { t, pick } = useI18n();
  const { data: workbench } = useWorkbench();
  const rightPanelOpen = usePrefsStore((state) => state.rightPanel.open);
  const setRightPanelOpen = usePrefsStore((state) => state.setRightPanelOpen);
  const setActiveTab = useUiStore((state) => state.setActiveTab);
  const openPanelTab = useUiStore((state) => state.openPanelTab);

  const noiseLevel = useTranscriptV2Store((state) => state.noiseLevel);
  const setNoiseLevel = useTranscriptV2Store((state) => state.setNoiseLevel);
  const allSideChats = useSideChatStore((state) => state.threads);

  const [renaming, setRenaming] = useState(false);
  const [noiseOpen, setNoiseOpen] = useState(false);
  const [handoffOpen, setHandoffOpen] = useState(false);
  const [handingOff, setHandingOff] = useState(false);
  const [handoffError, setHandoffError] = useState<string | null>(null);

  const title = session.title?.trim() || '新会话';
  const running = session.running_run_id !== null;
  const systemTimers = useSystemTimerIds();
  const timerName = timerDisplayName(
    session.timer_name,
    session.is_system_timer ||
      (session.timer_id !== null && systemTimers.has(session.timer_id)),
  );
  const ctx = useMemo(
    () => resolveSessionContext(workbench, session.id),
    [workbench, session.id],
  );
  const sideChats = useMemo(
    () =>
      Object.values(allSideChats)
        .filter((item) => item.sourceSessionId === session.id)
        .sort((a, b) => b.updatedAt.localeCompare(a.updatedAt)),
    [allSideChats, session.id],
  );
  const cliResumeCommand = useMemo(
    () => resolveCliResumeCommand(session, ctx),
    [session, ctx],
  );

  const handleOpenBot = (botId: string) => {
    setActiveTab('info');
    setRightPanelOpen(true);
    navigateBot(botId);
  };

  const handleOpenSideChat = (thread: SideChatThread) => {
    setRightPanelOpen(true);
    openPanelTab({
      id: thread.id,
      kind: 'fork',
      sourceSessionId: thread.sourceSessionId,
      sourceSeq: thread.sourceSeq,
      botId: thread.botId ?? undefined,
      title: thread.title,
      excerpt: thread.excerpt,
    });
  };

  const handleContinueInTerminal = () => {
    if (!cliResumeCommand) return;
    setRightPanelOpen(true);
    openPanelTab({ id: 'terminal', kind: 'terminal' });
    if (
      typeof navigator !== 'undefined' &&
      typeof navigator.clipboard.writeText === 'function'
    ) {
      void navigator.clipboard
        .writeText(cliResumeCommand)
        .catch(() => undefined);
    }
    toast.success(t('handoff.terminalReady', { cmd: cliResumeCommand }));
  };

  const handleConfirmHandoff = async (payload: {
    targetBotId: string;
    strategy: HandoffStrategy;
    note: string;
  }) => {
    if (!shell || handingOff) return;
    setHandingOff(true);
    setHandoffError(null);
    try {
      const targetBot = workbench?.bots.find(
        (item) => item.id === payload.targetBotId,
      );
      const nextSession = await shell.api.createWorkbenchSession({
        title: `${title} → @${payload.targetBotId}`,
        botId: payload.targetBotId,
        projectId: ctx.project?.id ?? null,
        branch: ctx.meta?.branch,
        model: targetBot?.model,
        effort: targetBot?.effort,
        fast: targetBot?.fast,
      });
      getTranscriptV2State().setHandoffOrigin(nextSession.id, {
        sourceSessionId: session.id,
        sourceTitle: title,
        sourceBotId: ctx.bot?.id ?? null,
        targetBotId: payload.targetBotId,
        targetHarness: targetBot
          ? pick(HARNESSES[targetBot.engine].label)
          : session.harness,
        strategy: payload.strategy,
        note: payload.note || undefined,
        handedOffAt: new Date().toISOString(),
      });
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['sessions'] }),
        queryClient.invalidateQueries({ queryKey: queryKeys.workbench() }),
      ]);
      setHandoffOpen(false);
      navigate(nextSession.id);
      toast.success(t('handoff.done'));
    } catch (error: unknown) {
      setHandoffError(describeError(error).text);
    } finally {
      setHandingOff(false);
    }
  };

  const bots = workbench?.bots ?? [];
  const sourceLabel = ctx.bot
    ? `@${ctx.bot.id} · ${pick(HARNESSES[ctx.engine].label)}`
    : title;

  const hasRunStatus =
    running ||
    session.last_run_status === 'failed' ||
    session.last_run_status === 'interrupted';

  return (
    <PageHeader>
      <div
        className="@container flex min-w-0 flex-1 items-center gap-1.5 overflow-hidden"
        data-tauri-drag-region
      >
        {ctx.isHome && ctx.bot ? (
          <div className="flex min-w-0 flex-1 items-center gap-2 overflow-hidden">
            <BotAvatar
              icon={ctx.bot.icon}
              color={ctx.bot.color}
              avatar={ctx.bot.avatar}
              size="sm"
            />
            <h1 className="shrink-0 font-medium text-foreground">
              @{ctx.bot.id}
            </h1>
            <span className="min-w-0 truncate text-xs text-muted-foreground">
              {pick(ctx.bot.role)}
            </span>
          </div>
        ) : (
          <nav
            aria-label="breadcrumb"
            className="flex min-w-0 flex-1 items-center gap-1.5 overflow-hidden"
          >
            {ctx.project && (
              <>
                <span className="hidden shrink-0 text-muted-foreground @[480px]:inline">
                  {ctx.project.name}
                </span>
                <span
                  aria-hidden
                  className="hidden shrink-0 text-muted-foreground/60 @[480px]:inline"
                >
                  /
                </span>
              </>
            )}
            {renaming ? (
              <InlineEdit
                label="会话标题"
                initial={title}
                className="h-7 w-72 max-w-full"
                onDone={(value) => {
                  setRenaming(false);
                  if (!value || value === title || !shell) return;
                  void shell
                    .renameSession(session.id, value)
                    .catch((error: unknown) => {
                      toast.error(`改名失败：${describeError(error).text}`);
                    });
                }}
              />
            ) : (
              <h1 className="min-w-0 shrink truncate font-medium" title={title}>
                <button
                  type="button"
                  aria-label={`会话标题：${title}，点击改名`}
                  onClick={() => {
                    setRenaming(true);
                  }}
                  className="block max-w-full truncate rounded-sm text-left hover:underline hover:underline-offset-4 focus-visible:outline-2 focus-visible:outline-ring"
                >
                  {title}
                </button>
              </h1>
            )}
            {ctx.bot && (
              <Tooltip>
                <TooltipTrigger asChild>
                  <button
                    type="button"
                    aria-label={`${t('session.owner')} @${ctx.bot.id}`}
                    data-testid="session-owner-pill"
                    onClick={() => {
                      if (ctx.bot) handleOpenBot(ctx.bot.id);
                    }}
                    className="inline-flex h-6 shrink-0 items-center gap-1 rounded-full border border-border bg-secondary/70 px-1 text-xs text-foreground transition-colors duration-[150ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring @[420px]:ml-0.5 @[420px]:px-1.5 @[420px]:pr-2"
                  >
                    <BotAvatar
                      icon={ctx.bot.icon}
                      color={ctx.bot.color}
                      avatar={ctx.bot.avatar}
                      size="xs"
                    />
                    <span className="hidden font-medium @[420px]:inline">
                      @{ctx.bot.id}
                    </span>
                  </button>
                </TooltipTrigger>
                <TooltipContent>
                  {t('session.owner')} @{ctx.bot.id}
                </TooltipContent>
              </Tooltip>
            )}
          </nav>
        )}

        {timerName && (
          <Tag icon={<BellRing />} title="由日程产生">
            {timerName}
          </Tag>
        )}
        {session.is_feishu_current && (
          <Tag icon={<MessageCircle />} title="飞书上发来的消息会进这个会话">
            飞书当前会话
          </Tag>
        )}

        <div className="flex shrink-0 items-center gap-0.5 @[440px]:gap-1">
          {hasRunStatus && (
            <span className="mr-0.5 flex shrink-0 items-center gap-1.5 text-xs text-muted-foreground @[500px]:mr-1">
              {running ? (
                <>
                  <Breathing label="运行中" />
                  <span className="hidden @[500px]:inline">运行中</span>
                </>
              ) : session.last_run_status === 'failed' ? (
                <>
                  <StatusDot status="failed" />
                  <span className="hidden @[500px]:inline">上次运行失败</span>
                </>
              ) : (
                <>
                  <StatusDot status="interrupted" />
                  <span className="hidden @[500px]:inline">上次运行被打断</span>
                </>
              )}
            </span>
          )}

          {/* Side chats index strip in session details (only shown when side chats exist) */}
          <SideChatsPopover
            sideChats={sideChats}
            onOpenSideChat={handleOpenSideChat}
            onOpenPromoted={(sid) => {
              navigate(sid);
            }}
            onDeleteSideChat={(sideChatId) => {
              getSideChatState().removeThread(sideChatId);
            }}
          />

          {/* 3-tier process noise toggle */}
          <Popover open={noiseOpen} onOpenChange={setNoiseOpen}>
            <Tooltip>
              <TooltipTrigger asChild>
                <PopoverTrigger asChild>
                  <button
                    type="button"
                    aria-label={t('noise.label')}
                    data-testid="noise-level-trigger"
                    data-noise-level={noiseLevel}
                    className={cn(
                      'relative flex size-7 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors duration-[150ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
                      noiseLevel !== 'show_all' &&
                        'bg-accent/70 text-foreground',
                    )}
                  >
                    <SlidersHorizontal aria-hidden className="size-3.5" />
                  </button>
                </PopoverTrigger>
              </TooltipTrigger>
              <TooltipContent side="bottom">{t('noise.label')}</TooltipContent>
            </Tooltip>
            <PopoverContent align="end" className="w-[260px] p-1.5">
              <div className="px-2 py-1 text-2xs font-medium text-muted-foreground">
                {t('noise.label')}
              </div>
              <div
                role="radiogroup"
                aria-label={t('noise.label')}
                className="space-y-0.5"
              >
                {NOISE_OPTIONS.map((opt) => {
                  const selected = noiseLevel === opt.value;
                  return (
                    <button
                      key={opt.value}
                      type="button"
                      role="radio"
                      aria-checked={selected}
                      onClick={() => {
                        setNoiseLevel(opt.value);
                        setNoiseOpen(false);
                      }}
                      className={cn(
                        'flex w-full items-start gap-2 rounded-md px-2 py-1.5 text-left text-xs transition-colors duration-[150ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring',
                        selected && 'bg-accent/70',
                      )}
                    >
                      <Check
                        aria-hidden
                        className={cn(
                          'mt-0.5 size-3.5 shrink-0 text-primary',
                          !selected && 'invisible',
                        )}
                      />
                      <span className="min-w-0">
                        <span className="block font-medium text-foreground">
                          {t(opt.labelKey)}
                        </span>
                        <span className="block text-2xs text-muted-foreground">
                          {t(opt.descKey)}
                        </span>
                      </span>
                    </button>
                  );
                })}
              </div>
              <div className="mt-1 border-t border-border px-2 pt-1.5 pb-0.5 text-2xs text-muted-foreground">
                {t('noise.alwaysVisibleNote')}
              </div>
            </PopoverContent>
          </Popover>

          {/* Continue in terminal (only shown when cli_resume_command is present) */}
          {cliResumeCommand && (
            <Tooltip>
              <TooltipTrigger asChild>
                <button
                  type="button"
                  aria-label={t('handoff.continueTerminal')}
                  data-testid="continue-in-terminal-btn"
                  onClick={handleContinueInTerminal}
                  className="flex size-7 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors duration-[150ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <Terminal aria-hidden className="size-3.5" />
                </button>
              </TooltipTrigger>
              <TooltipContent side="bottom" align="end">
                {t('handoff.continueTerminal')}
              </TooltipContent>
            </Tooltip>
          )}

          {/* Hand off to agent (D3: opens linked new session, keeps original unchanged) */}
          {bots.length > 0 && (
            <Tooltip>
              <TooltipTrigger asChild>
                <button
                  type="button"
                  aria-label={t('handoff.button')}
                  data-testid="handoff-trigger"
                  onClick={() => {
                    setHandoffError(null);
                    setHandoffOpen(true);
                  }}
                  className="flex size-7 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors duration-[150ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <ArrowRightLeft aria-hidden className="size-3.5" />
                </button>
              </TooltipTrigger>
              <TooltipContent side="bottom" align="end">
                {t('handoff.tooltip')}
              </TooltipContent>
            </Tooltip>
          )}

          {!rightPanelOpen && (
            <Tooltip>
              <TooltipTrigger asChild>
                <button
                  type="button"
                  aria-label={t('panel.open')}
                  aria-keyshortcuts={ariaShortcut('app.right-panel')}
                  onClick={() => {
                    setRightPanelOpen(true);
                  }}
                  className="relative z-10 flex size-7 cursor-pointer items-center justify-center rounded-md text-muted-foreground transition-colors duration-[150ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <PanelRight aria-hidden className="size-4" />
                </button>
              </TooltipTrigger>
              <TooltipContent side="bottom" align="end">
                {t('panel.open')} {shortcutText('app.right-panel')}
              </TooltipContent>
            </Tooltip>
          )}
        </div>
      </div>

      {bots.length > 0 && (
        <HandoffDialog
          open={handoffOpen}
          onOpenChange={setHandoffOpen}
          sourceLabel={sourceLabel}
          currentBotId={ctx.bot?.id ?? null}
          bots={bots}
          submitting={handingOff}
          error={handoffError}
          onConfirm={handleConfirmHandoff}
        />
      )}
    </PageHeader>
  );
}

function Tag({
  icon,
  title,
  children,
}: {
  icon: ReactNode;
  title: string;
  children: ReactNode;
}) {
  return (
    <span
      title={title}
      className="flex max-w-24 min-w-0 shrink items-center gap-1 rounded-sm border border-border px-1.5 text-2xs text-muted-foreground @[520px]:max-w-44 [&_svg]:size-3 [&_svg]:shrink-0"
    >
      {icon}
      <span className="truncate">{children}</span>
    </span>
  );
}

/** 新会话与加载中的 header：标题 + 右侧栏收起时的展开入口。 */
export function PlainHeader({ title }: { title: string }) {
  const { t } = useI18n();
  const rightPanelOpen = usePrefsStore((state) => state.rightPanel.open);
  const setRightPanelOpen = usePrefsStore((state) => state.setRightPanelOpen);

  return (
    <PageHeader>
      <h1 className="font-medium">{title}</h1>
      {!rightPanelOpen && (
        <div className="ml-auto flex shrink-0 items-center">
          <Tooltip>
            <TooltipTrigger asChild>
              <button
                type="button"
                aria-label={t('panel.open')}
                aria-keyshortcuts={ariaShortcut('app.right-panel')}
                onClick={() => {
                  setRightPanelOpen(true);
                }}
                className="relative z-10 flex size-7 cursor-pointer items-center justify-center rounded-md text-muted-foreground transition-colors duration-[150ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                <PanelRight aria-hidden className="size-4" />
              </button>
            </TooltipTrigger>
            <TooltipContent side="bottom" align="end">
              {t('panel.open')} {shortcutText('app.right-panel')}
            </TooltipContent>
          </Tooltip>
        </div>
      )}
    </PageHeader>
  );
}
