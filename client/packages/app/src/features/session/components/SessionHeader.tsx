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

import {
  getSideChatState,
  useSideChatStore,
  type SideChatThread,
} from './transcript/side-chat-store';
import { SideChatsPopover } from './transcript/SideChatsPopover';
import {
  getTranscriptState,
  useTranscriptStore,
  type ProcessNoiseLevel,
} from './transcript/transcript-state';

import { BotAvatar } from '@/components/bot-avatar';
import { InlineEdit } from '@/components/inline-edit';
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
  useBots,
  useHarnesses,
  useProjects,
  useShell,
} from '@/features/connection';
import {
  SessionHandoverDialog,
  type SessionHandoverPayload,
} from '@/features/sessions';
import { useI18n } from '@/hooks/use-i18n';
import type { Session } from '@/lib/api';
import { harnessText } from '@/lib/delegation';
import { describeError } from '@/lib/errors';
import { ariaShortcut, shortcutText } from '@/lib/keymap';
import { navigate, navigateBot } from '@/lib/navigation';
import { usePrefsActions, useRightPanelPrefs } from '@/store/prefs';
import { getWorkbenchActions, useWorkbenchActions } from '@/store/workbench';
import { cn } from '@/utils/cn';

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

/** 解析外部 CLI 接力命令（严格以服务端返回的真实 `cli_resume_command` 为准，绝不拿 Ello 内部 `session.id` 伪造外部命令）。 */
function resolveCliResumeCommand(session: Session): string | null {
  if (typeof session.cli_resume_command === 'string') {
    const trimmed = session.cli_resume_command.trim();
    return trimmed.length > 0 ? trimmed : null;
  }
  return null;
}

/** 会话顶栏：面包屑、负责 Bot 胶囊、过程降噪三档、旁路索引、Hand off / 终端接力与右侧栏展开入口。 */
export function SessionHeader({ session }: { session: Session }) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const { locale, t, pick } = useI18n();
  const { bots } = useBots();
  const { projects } = useProjects();
  const { harnesses } = useHarnesses();
  const rightPanelOpen = useRightPanelPrefs().open;
  const setRightPanelOpen = usePrefsActions().setRightPanelOpen;
  const setActiveTab = useWorkbenchActions().setActiveTab;
  const openPanelTab = useWorkbenchActions().openPanelTab;

  const noiseLevel = useTranscriptStore((state) => state.noiseLevel);
  const setNoiseLevel = useTranscriptStore((state) => state.setNoiseLevel);
  const allSideChats = useSideChatStore((state) => state.threads);

  const [renaming, setRenaming] = useState(false);
  const [noiseOpen, setNoiseOpen] = useState(false);
  const [handoffOpen, setHandoffOpen] = useState(false);
  const [handingOff, setHandingOff] = useState(false);
  const [handoffError, setHandoffError] = useState<string | null>(null);

  const title =
    session.title.trim() || pick({ zh: '新会话', en: 'New conversation' });
  const activeRunStatus = session.active_run?.status ?? null;
  const waitingForUser = activeRunStatus === 'waiting_for_user';
  const running =
    activeRunStatus === 'running' ||
    activeRunStatus === 'waiting_for_peer' ||
    activeRunStatus === 'queued';

  const ctx = useMemo(
    () =>
      resolveSessionContext({
        session,
        bots,
        projects,
        harnesses,
        sessionId: session.id,
      }),
    [session, bots, projects, harnesses],
  );
  const sideChats = useMemo(() => {
    const localThreads = Object.values(allSideChats).filter(
      (item) => item.sourceSessionId === session.id,
    );
    const seenSideIds = new Set<string>();
    for (const item of localThreads) {
      seenSideIds.add(item.id);
      if (item.sideSessionId) {
        seenSideIds.add(item.sideSessionId);
      }
    }
    const hydratedServerThreads: SideChatThread[] = [];
    for (const summary of session.side_chats) {
      const tabId = `fork:${session.id}:${summary.id}`;
      if (seenSideIds.has(summary.id) || seenSideIds.has(tabId)) {
        continue;
      }
      seenSideIds.add(summary.id);
      seenSideIds.add(tabId);
      hydratedServerThreads.push({
        id: tabId,
        sourceSessionId: session.id,
        sourceNodeId: summary.forked_at_node_id ?? undefined,
        sideSessionId: summary.id,
        botId: session.bot_id,
        title: summary.title.trim() || t('panel.tabFork'),
        status: 'active',
        turns: [],
        updatedAt: summary.updated_at,
      });
    }
    return [...localThreads, ...hydratedServerThreads].sort((a, b) =>
      b.updatedAt.localeCompare(a.updatedAt),
    );
  }, [allSideChats, session.bot_id, session.id, session.side_chats, t]);
  const cliResumeCommand = useMemo(
    () => resolveCliResumeCommand(session),
    [session],
  );
  // 项目/Worktree 会话支持在 Bot Space 右分屏直接打开工作树终端；
  // 仅当服务端明确返回真实 `cli_resume_command` 时才复制外部 CLI 恢复命令，绝不拿 Ello 内部 `session.id` 伪造命令。
  const canContinueInTerminal =
    cliResumeCommand !== null ||
    (!ctx.isHome && Boolean(ctx.project || session.worktree_id));
  const canHandoff =
    bots.length > 0 && !(ctx.isHome && session.latest_seq <= 0);

  const handleOpenBot = (botId: string) => {
    setActiveTab('info');
    setRightPanelOpen(true);
    navigateBot(botId);
  };

  const handleOpenSideChat = (thread: SideChatThread) => {
    const forkTab = {
      id: thread.id,
      kind: 'fork' as const,
      sourceSessionId: thread.sourceSessionId,
      sourceSeq: thread.sourceSeq,
      sourceNodeId: thread.sourceNodeId,
      sideSessionId: thread.sideSessionId,
      botId: thread.botId ?? session.bot_id,
      title: thread.title,
      excerpt: thread.excerpt,
    };
    if (session.bot_id) {
      getWorkbenchActions().openToolTab(
        session.bot_id,
        {
          kind: 'fork',
          id: thread.id,
          title: thread.title || t('panel.tabFork'),
          forkTab,
        },
        'secondary',
      );
      return;
    }
    openPanelTab(forkTab);
  };

  const handleContinueInTerminal = () => {
    if (!canContinueInTerminal) return;
    if (session.bot_id) {
      getWorkbenchActions().openToolTab(
        session.bot_id,
        {
          kind: 'terminal',
          title: t('panel.tabTerminal'),
          sessionId: session.id,
          worktreeId: session.worktree_id ?? undefined,
        },
        'secondary',
      );
    } else {
      openPanelTab({ id: 'terminal', kind: 'terminal' });
    }
    if (cliResumeCommand) {
      if (
        typeof navigator !== 'undefined' &&
        typeof navigator.clipboard.writeText === 'function'
      ) {
        void navigator.clipboard
          .writeText(cliResumeCommand)
          .catch(() => undefined);
      }
      toast.success(t('handoff.terminalReady', { cmd: cliResumeCommand }));
    }
  };

  const handleConfirmHandoff = async (payload: SessionHandoverPayload) => {
    if (!shell || handingOff) return;
    setHandingOff(true);
    setHandoffError(null);
    try {
      const targetBot = bots.find((item) => item.id === payload.targetBotId);
      const res = await shell.api.handoverSession(session.id, {
        target_bot_id: payload.targetBotId,
        handoff_strategy: payload.strategy,
        harness_policy: 'fork_new_session',
        transfer_worktree: true,
        auto_start_run: true,
        instruction: payload.note.trim() || null,
        expected_revision: session.revision,
      });
      const nextSession = res.session;
      getTranscriptState().setHandoffOrigin(nextSession.id, {
        sourceSessionId: session.id,
        sourceTitle: title,
        sourceBotId: ctx.bot?.id ?? null,
        targetBotId: payload.targetBotId,
        targetHarness: harnessText(
          targetBot?.default_harness_id ?? nextSession.harness_id,
        ),
        strategy: payload.strategy,
        note: payload.note || undefined,
        handedOffAt: new Date().toISOString(),
      });
      // 先预填查询缓存并切入目标 Bot Space 标签页，再切换路由，避免首帧闪烁与白屏
      queryClient.setQueryData(queryKeys.session(nextSession.id), nextSession);
      getWorkbenchActions().openSessionTab({
        botId: res.target_bot_id,
        sessionId: nextSession.id,
        title: nextSession.title || t('nav.newChat'),
      });
      setHandoffOpen(false);
      navigate(nextSession.id);
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['sessions'] }),
        queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() }),
      ]);
      toast.success(
        targetBot
          ? t('bot.handToBotDone', { name: targetBot.name })
          : t('handoff.done'),
      );
    } catch (error: unknown) {
      const msg = describeError(error, locale).text;
      setHandoffError(msg);
      throw new Error(msg, { cause: error });
    } finally {
      setHandingOff(false);
    }
  };

  const botName = ctx.bot?.name || session.bot_name;

  const hasRunStatus =
    waitingForUser ||
    running ||
    activeRunStatus === 'failed' ||
    activeRunStatus === 'interrupted';

  return (
    <header className="flex h-8 shrink-0 items-center gap-2 border-b border-border/60 bg-background px-3 text-xs">
      <div className="@container flex min-w-0 flex-1 items-center gap-1.5 overflow-hidden">
        {ctx.isHome && ctx.bot ? (
          <div className="flex min-w-0 flex-1 items-center gap-2 overflow-hidden">
            <BotAvatar
              botId={ctx.bot.id}
              icon={ctx.bot.icon}
              color={ctx.bot.color}
              avatar={ctx.bot.avatar_ref}
              name={botName}
              size="sm"
            />
            <h1 className="shrink-0 font-medium text-foreground">{botName}</h1>
            <span className="min-w-0 truncate text-xs text-muted-foreground">
              {ctx.bot.role}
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
                label={pick({ zh: '会话标题', en: 'Conversation title' })}
                initial={title}
                className="h-7 w-72 max-w-full"
                onDone={(value) => {
                  setRenaming(false);
                  if (!value || value === title || !shell) return;
                  void shell
                    .renameSession(session.id, value)
                    .catch((error: unknown) => {
                      const errText = describeError(error, locale).text;
                      toast.error(
                        pick({
                          zh: `改名失败：${errText}`,
                          en: `Rename failed: ${errText}`,
                        }),
                      );
                    });
                }}
              />
            ) : (
              <h1 className="min-w-0 shrink truncate font-medium" title={title}>
                <button
                  type="button"
                  aria-label={pick({
                    zh: `会话标题：${title}，点击改名`,
                    en: `Conversation title: ${title}, click to rename`,
                  })}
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
                    aria-label={`${t('session.owner')} ${botName}`}
                    data-testid="session-owner-pill"
                    onClick={() => {
                      if (ctx.bot) handleOpenBot(ctx.bot.id);
                    }}
                    className="inline-flex h-6 shrink-0 items-center gap-1 rounded-full border border-border bg-secondary/70 px-1 text-xs text-foreground transition-colors duration-[150ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring @[420px]:ml-0.5 @[420px]:px-1.5 @[420px]:pr-2"
                  >
                    <BotAvatar
                      botId={ctx.bot.id}
                      icon={ctx.bot.icon}
                      color={ctx.bot.color}
                      avatar={ctx.bot.avatar_ref}
                      name={botName}
                      size="xs"
                    />
                    <span className="hidden font-medium @[420px]:inline">
                      {botName}
                    </span>
                  </button>
                </TooltipTrigger>
                <TooltipContent>
                  {t('session.owner')} {botName}
                </TooltipContent>
              </Tooltip>
            )}
          </nav>
        )}

        {session.session_kind === 'workflow' && (
          <Tag
            icon={<BellRing />}
            title={pick({
              zh: '由工作流触发产生',
              en: 'Triggered by workflow',
            })}
          >
            {pick({ zh: '工作流任务', en: 'Workflow' })}
          </Tag>
        )}
        {session.session_kind === 'delegation' && (
          <Tag
            icon={<MessageCircle />}
            title={pick({
              zh: '由父会话分派执行',
              en: 'Delegated from parent session',
            })}
          >
            {pick({ zh: '子分派会话', en: 'Subtask' })}
          </Tag>
        )}

        <div className="flex shrink-0 items-center gap-0.5 @[440px]:gap-1">
          {hasRunStatus && (
            <span className="mr-0.5 flex shrink-0 items-center gap-1.5 text-xs text-muted-foreground @[500px]:mr-1">
              {waitingForUser ? (
                <>
                  <StatusDot status="needs_you" />
                  <span className="hidden text-[var(--warning)] @[500px]:inline">
                    {pick({ zh: '等待处理', en: 'Needs you' })}
                  </span>
                </>
              ) : running ? (
                <>
                  <Breathing label={pick({ zh: '运行中', en: 'Running' })} />
                  <span className="hidden @[500px]:inline">
                    {pick({ zh: '运行中', en: 'Running' })}
                  </span>
                </>
              ) : activeRunStatus === 'failed' ? (
                <>
                  <StatusDot status="failed" />
                  <span className="hidden @[500px]:inline">
                    {pick({ zh: '上次运行失败', en: 'Last run failed' })}
                  </span>
                </>
              ) : (
                <>
                  <StatusDot status="interrupted" />
                  <span className="hidden @[500px]:inline">
                    {pick({
                      zh: '上次运行被打断',
                      en: 'Last run interrupted',
                    })}
                  </span>
                </>
              )}
            </span>
          )}

          {/* Side chats index strip in session details */}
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

          {/* Continue in terminal (opens Bot Space secondary terminal; copies external resume command only if server provides cli_resume_command) */}
          {canContinueInTerminal && (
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

          {/* Hand off to agent (opens linked new session via POST /v1/sessions/{sid}/handover; hidden for empty Home session) */}
          {canHandoff && (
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

      {canHandoff && (
        <SessionHandoverDialog
          open={handoffOpen}
          onOpenChange={setHandoffOpen}
          sessionTitle={title}
          hasProject={Boolean(session.project_id || session.worktree_id)}
          currentBotId={ctx.bot?.id ?? null}
          bots={bots}
          loadingOverride={handingOff}
          errorOverride={handoffError}
          onConfirm={handleConfirmHandoff}
        />
      )}
    </header>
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
  const rightPanelOpen = useRightPanelPrefs().open;
  const setRightPanelOpen = usePrefsActions().setRightPanelOpen;

  return (
    <header className="flex h-8 shrink-0 items-center gap-2 border-b border-border/60 bg-background px-3 text-xs">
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
    </header>
  );
}
