import { useQueryClient } from '@tanstack/react-query';
import {
  ArrowLeft,
  ArrowRightLeft,
  Check,
  CircleStop,
  Columns2,
  ExternalLink,
  FileCode2,
  Globe,
  Pencil,
  SlidersHorizontal,
  Square,
  Terminal,
} from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { toast } from 'sonner';

import { ConfirmDialog } from '@/components/confirm';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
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
  getTranscriptState,
  resolveSessionContext,
  useTranscriptStore,
  type ProcessNoiseLevel,
} from '@/features/session';
import {
  SessionHandoverDialog,
  type SessionHandoverPayload,
} from '@/features/sessions';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import type { Session } from '@/lib/api';
import { childStatus, harnessText } from '@/lib/delegation';
import { describeError } from '@/lib/errors';
import { navigate } from '@/lib/navigation';
import { isMac } from '@/lib/platform';
import {
  botSpaceKey,
  getWorkbenchActions,
  useSpaceV3,
  useWorkbenchActions,
  type BotSpaceLayout,
  type SpacePaneKey,
} from '@/store/workbench';
import { countPanes } from '@/store/workbench-layout';
import { cn } from '@/utils/cn';

/** 在会话右侧分屏快捷打开的工具标签类型。 */
export type NewSpaceTabAction = 'draft' | 'terminal' | 'browser' | 'file';

/** 关闭含活进程/租约的终端标签时弹出的确认目标上下文。 */
export interface PendingCloseTerminalTarget {
  pane: SpacePaneKey;
  tabId: string;
  commandLabel: string;
  pid?: number | null;
  ports?: readonly number[];
}

/** 顶栏后台进程胶囊展示的活跃后台进程条目（包含已隐藏标签但保活的终端进程）。 */
export interface BackgroundProcessItem {
  id: string;
  terminalId: string;
  tabId?: string;
  pane?: SpacePaneKey;
  label: string;
  pid?: number | null;
  ports?: readonly number[];
  hasOpenTab: boolean;
}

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

function formatProcessMetaTail(
  pid?: number | null,
  ports?: readonly number[],
): string {
  const parts: string[] = [];
  if (typeof pid === 'number' && Number.isFinite(pid) && pid > 0) {
    parts.push(`PID ${String(pid)}`);
  }
  if (ports && ports.length > 0) {
    for (const port of ports) {
      if (Number.isFinite(port) && port > 0) {
        parts.push(`:${String(port)}`);
      }
    }
  }
  return parts.join(' · ');
}

function resolveCliResumeCommand(session: Session): string | null {
  if (typeof session.cli_resume_command === 'string') {
    const trimmed = session.cli_resume_command.trim();
    return trimmed.length > 0 ? trimmed : null;
  }
  return null;
}

export interface SessionTopBarActionsProps {
  botId: string;
  layout: BotSpaceLayout;
  backgroundProcesses: readonly BackgroundProcessItem[];
  onFocusBackgroundProcess: (item: BackgroundProcessItem) => void;
  onStopBackgroundProcess: (item: BackgroundProcessItem) => void;
  onStopAllBackgroundProcesses: () => void;
  onCreateTab: (action: NewSpaceTabAction, targetPane: SpacePaneKey) => void;
  onToggleSplit: () => void;
}

/**
 * `/s/:sessionId` 顶栏右侧扩展操作区（注入 `LiveTopBar.actionsSlot`）：
 * - 后台运行进程胶囊与巡检浮层（打开/聚焦/停止/全部停止，对称维护原生浏览器遮挡避让）；
 * - 一键分屏打开代码浏览器、真 PTY 终端、内置浏览器与分屏切换按钮。
 */
export function SessionTopBarActions({
  botId,
  layout,
  backgroundProcesses,
  onFocusBackgroundProcess,
  onStopBackgroundProcess,
  onStopAllBackgroundProcesses,
  onCreateTab,
  onToggleSplit,
}: SessionTopBarActionsProps) {
  const { pick } = useI18n();
  const [bgProcessesOpen, setBgProcessesOpen] = useState(false);

  const spaceKey = botSpaceKey(botId);
  const spaceV3 = useSpaceV3(spaceKey);

  useEffect(() => {
    if (backgroundProcesses.length === 0 && bgProcessesOpen) {
      setBgProcessesOpen(false);
    }
  }, [backgroundProcesses.length, bgProcessesOpen]);

  useNativeBrowserOcclusion(bgProcessesOpen);

  const modKey = isMac() ? '⌘' : 'Ctrl+';
  const activeV3Layout = spaceV3?.activeSessionId
    ? spaceV3.layoutsBySessionId[spaceV3.activeSessionId]
    : undefined;
  const isSplit =
    layout.secondary !== null ||
    (activeV3Layout !== undefined && countPanes(activeV3Layout) > 1);

  return (
    <div
      data-testid="session-topbar-actions"
      className="flex shrink-0 items-center gap-[2px]"
    >
      {backgroundProcesses.length > 0 ? (
        <Popover open={bgProcessesOpen} onOpenChange={setBgProcessesOpen}>
          <PopoverTrigger asChild>
            <button
              type="button"
              data-testid="space-bg-processes-trigger"
              aria-label={pick({
                zh: `${String(backgroundProcesses.length)} 个后台进程`,
                en: `${String(backgroundProcesses.length)} background processes`,
              })}
              className="ello-press app-no-drag mr-1 inline-flex h-[26px] items-center gap-1.5 rounded-full border border-border bg-secondary/70 px-2 text-2xs font-medium text-foreground tabular-nums hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
            >
              <span
                aria-hidden="true"
                className="size-1.5 shrink-0 animate-breathe rounded-full bg-running"
              />
              <span className="hidden @[740px]:inline">
                {pick({
                  zh: `${String(backgroundProcesses.length)} 个后台进程`,
                  en: `${String(backgroundProcesses.length)} running`,
                })}
              </span>
              <span className="@[740px]:hidden">
                {String(backgroundProcesses.length)}
              </span>
            </button>
          </PopoverTrigger>
          <PopoverContent
            align="end"
            sideOffset={6}
            className="w-80 overflow-hidden p-0"
          >
            <div className="flex items-center justify-between gap-2 border-b border-border px-3 py-2">
              <span className="text-xs font-medium text-foreground">
                {pick({ zh: '后台进程', en: 'Background processes' })}
              </span>
              {backgroundProcesses.length > 1 ? (
                <button
                  type="button"
                  onClick={() => {
                    onStopAllBackgroundProcesses();
                    setBgProcessesOpen(false);
                  }}
                  className="rounded-xs px-1.5 py-0.5 text-2xs font-medium text-destructive hover:bg-destructive/10 focus-visible:outline-2 focus-visible:outline-ring"
                >
                  {pick({ zh: '全部停止', en: 'Stop all' })}
                </button>
              ) : null}
            </div>
            <div className="max-h-64 divide-y divide-border/70 overflow-y-auto">
              {backgroundProcesses.map((proc) => {
                const metaTail = formatProcessMetaTail(proc.pid, proc.ports);
                return (
                  <div
                    key={proc.id}
                    data-testid={`space-bg-process-row-${proc.id}`}
                    className="flex items-center justify-between gap-2 px-3 py-2"
                  >
                    <div className="flex min-w-0 flex-1 items-start gap-2">
                      <span
                        aria-hidden="true"
                        className="mt-1.5 size-1.5 shrink-0 rounded-full bg-running"
                      />
                      <div className="min-w-0 flex-1">
                        <div className="truncate text-xs font-medium text-foreground">
                          {proc.label}
                        </div>
                        {metaTail ? (
                          <div className="truncate font-mono text-2xs text-muted-foreground tabular-nums">
                            {metaTail}
                          </div>
                        ) : null}
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-1">
                      <button
                        type="button"
                        data-testid={`space-bg-process-open-${proc.id}`}
                        aria-label={
                          proc.hasOpenTab
                            ? pick({ zh: '聚焦终端', en: 'Focus terminal' })
                            : pick({ zh: '打开终端', en: 'Open terminal' })
                        }
                        onClick={() => {
                          onFocusBackgroundProcess(proc);
                          setBgProcessesOpen(false);
                        }}
                        className="inline-flex h-6 items-center gap-1 rounded-xs px-1.5 text-2xs font-medium text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                      >
                        <ExternalLink aria-hidden="true" className="size-3" />
                        <span>
                          {proc.hasOpenTab
                            ? pick({ zh: '聚焦', en: 'Focus' })
                            : pick({ zh: '打开终端', en: 'Open' })}
                        </span>
                      </button>
                      <button
                        type="button"
                        data-testid={`space-bg-process-stop-${proc.id}`}
                        aria-label={pick({
                          zh: `停止 ${proc.label}`,
                          en: `Stop ${proc.label}`,
                        })}
                        onClick={() => {
                          onStopBackgroundProcess(proc);
                        }}
                        className="inline-flex h-6 items-center gap-1 rounded-xs px-1.5 text-2xs font-medium text-destructive hover:bg-destructive/10 focus-visible:outline-2 focus-visible:outline-ring"
                      >
                        <Square
                          aria-hidden="true"
                          className="size-2.5 fill-current"
                        />
                        <span>{pick({ zh: '停止', en: 'Stop' })}</span>
                      </button>
                    </div>
                  </div>
                );
              })}
            </div>
          </PopoverContent>
        </Popover>
      ) : null}

      <Tooltip>
        <TooltipTrigger asChild>
          <button
            type="button"
            data-testid="workbench-open-file"
            aria-label={pick({ zh: '打开代码文件', en: 'Open code file' })}
            onClick={() => {
              const wbActions = getWorkbenchActions();
              wbActions.setCodeTreeOpen(true);
              const activeSessionId =
                spaceV3?.activeSessionId &&
                !spaceV3.activeSessionId.startsWith('home:') &&
                !spaceV3.activeSessionId.startsWith('draft:')
                  ? spaceV3.activeSessionId
                  : undefined;
              wbActions.openToolTab(
                botId,
                {
                  id: `file:explorer:${botId}:${activeSessionId ?? 'home'}`,
                  kind: 'file',
                  title: pick({ zh: '代码', en: 'Code' }),
                  filePath: '',
                  viewMode: 'source',
                  ...(activeSessionId ? { sessionId: activeSessionId } : {}),
                },
                'secondary',
              );
            }}
            className="ello-press app-no-drag inline-flex size-[28px] cursor-pointer items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.05] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <FileCode2 aria-hidden="true" className="size-[15px]" />
          </button>
        </TooltipTrigger>
        <TooltipContent side="bottom">
          {pick({ zh: '打开代码', en: 'Code' })}
        </TooltipContent>
      </Tooltip>

      <Tooltip>
        <TooltipTrigger asChild>
          <button
            type="button"
            data-testid="workbench-open-terminal"
            aria-label={pick({ zh: '打开终端', en: 'Open terminal' })}
            onClick={() => {
              onCreateTab('terminal', 'secondary');
            }}
            className="ello-press app-no-drag inline-flex size-[28px] cursor-pointer items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.05] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <Terminal aria-hidden="true" className="size-[15px]" />
          </button>
        </TooltipTrigger>
        <TooltipContent side="bottom">
          {pick({ zh: '终端', en: 'Terminal' })} {modKey}J
        </TooltipContent>
      </Tooltip>

      <Tooltip>
        <TooltipTrigger asChild>
          <button
            type="button"
            data-testid="workbench-open-browser"
            aria-label={pick({ zh: '打开内置浏览器', en: 'Open browser' })}
            onClick={() => {
              onCreateTab('browser', 'secondary');
            }}
            className="ello-press app-no-drag inline-flex size-[28px] cursor-pointer items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.05] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <Globe aria-hidden="true" className="size-[15px]" />
          </button>
        </TooltipTrigger>
        <TooltipContent side="bottom">
          {pick({ zh: '内置浏览器', en: 'Browser' })}
        </TooltipContent>
      </Tooltip>

      <Tooltip>
        <TooltipTrigger asChild>
          <button
            type="button"
            data-testid="space-split-toggle"
            aria-label={pick({ zh: '分屏视图', en: 'Toggle split view' })}
            aria-pressed={isSplit}
            onClick={onToggleSplit}
            className={cn(
              'ello-press app-no-drag inline-flex size-[28px] cursor-pointer items-center justify-center rounded-[var(--radius-sm)] transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-ring',
              isSplit
                ? 'bg-foreground/[0.085] text-foreground'
                : 'text-muted-foreground hover:bg-foreground/[0.05] hover:text-foreground',
            )}
          >
            <Columns2 aria-hidden="true" className="size-[15px]" />
          </button>
        </TooltipTrigger>
        <TooltipContent side="bottom" align="end">
          {pick({ zh: '分屏', en: 'Split' })} {modKey}\
        </TooltipContent>
      </Tooltip>
    </div>
  );
}

export interface SessionTopBarMenuItemsProps {
  session: Session;
  onCloseMenu: () => void;
  onOpenRename: () => void;
  onOpenHandover: () => void;
  onRequestStopChild: () => void;
}

/**
 * 挂载在 `LiveTopBar` 会话「⋯」弹层顶部的会话级操作项：
 * - 三档过程显示降噪切换（显示全部 / 隐藏成功步骤 / 专注模式）；
 * - 重命名会话、在终端中继续（复制服务端 `cli_resume_command` 或打开工作树终端）、移交会话；
 * - 子分派会话专属入口：回到父会话、停止运行中的子任务。
 */
export function SessionTopBarMenuItems({
  session,
  onCloseMenu,
  onOpenRename,
  onOpenHandover,
  onRequestStopChild,
}: SessionTopBarMenuItemsProps) {
  const { t, pick } = useI18n();
  const { bots } = useBots();
  const { projects } = useProjects();
  const { harnesses } = useHarnesses();
  const openPanelTab = useWorkbenchActions().openPanelTab;

  const noiseLevel = useTranscriptStore((state) => state.noiseLevel);
  const setNoiseLevel = useTranscriptStore((state) => state.setNoiseLevel);

  const ctx = useMemo(
    () =>
      resolveSessionContext({
        session,
        bots,
        projects,
        harnesses,
        sessionId: session.id,
      }),
    [bots, harnesses, projects, session],
  );

  const cliResumeCommand = useMemo(
    () => resolveCliResumeCommand(session),
    [session],
  );
  const canContinueInTerminal =
    cliResumeCommand !== null ||
    (!ctx.isHome && Boolean(ctx.project || session.worktree_id));
  const canHandoff =
    bots.length > 0 && !(ctx.isHome && session.latest_seq <= 0);
  const isChildSession = Boolean(session.parent_session_id);
  const childRunning =
    isChildSession && childStatus(session, null) === 'running';

  const handleContinueInTerminal = () => {
    onCloseMenu();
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

  return (
    <>
      {isChildSession && session.parent_session_id ? (
        <button
          type="button"
          role="menuitem"
          data-testid="session-menu-parent"
          onClick={() => {
            onCloseMenu();
            if (session.parent_session_id) {
              navigate(session.parent_session_id);
            }
          }}
          className="flex h-8 w-full items-center gap-2 rounded-[var(--radius-sm)] px-2 text-left text-xs text-foreground transition-colors hover:bg-accent"
        >
          <ArrowLeft
            aria-hidden="true"
            className="size-3.5 shrink-0 text-muted-foreground"
          />
          <span className="truncate">
            {pick({ zh: '回到父会话', en: 'Back to parent chat' })}
          </span>
        </button>
      ) : null}

      {childRunning ? (
        <button
          type="button"
          role="menuitem"
          data-testid="session-menu-stop-child"
          onClick={() => {
            onCloseMenu();
            onRequestStopChild();
          }}
          className="flex h-8 w-full items-center gap-2 rounded-[var(--radius-sm)] px-2 text-left text-xs text-destructive transition-colors hover:bg-destructive/10"
        >
          <CircleStop aria-hidden="true" className="size-3.5 shrink-0" />
          <span className="truncate">
            {pick({ zh: '停止子任务', en: 'Stop delegated task' })}
          </span>
        </button>
      ) : null}

      {!ctx.isHome ? (
        <button
          type="button"
          role="menuitem"
          data-testid="session-menu-rename"
          onClick={() => {
            onCloseMenu();
            onOpenRename();
          }}
          className="flex h-8 w-full items-center gap-2 rounded-[var(--radius-sm)] px-2 text-left text-xs text-foreground transition-colors hover:bg-accent"
        >
          <Pencil
            aria-hidden="true"
            className="size-3.5 shrink-0 text-muted-foreground"
          />
          <span className="truncate">
            {pick({ zh: '重命名会话…', en: 'Rename chat…' })}
          </span>
        </button>
      ) : null}

      {canContinueInTerminal ? (
        <button
          type="button"
          role="menuitem"
          data-testid="continue-in-terminal-btn"
          onClick={handleContinueInTerminal}
          className="flex h-8 w-full items-center gap-2 rounded-[var(--radius-sm)] px-2 text-left text-xs text-foreground transition-colors hover:bg-accent"
        >
          <Terminal
            aria-hidden="true"
            className="size-3.5 shrink-0 text-muted-foreground"
          />
          <span className="truncate">{t('handoff.continueTerminal')}</span>
        </button>
      ) : null}

      {canHandoff ? (
        <button
          type="button"
          role="menuitem"
          data-testid="handoff-trigger"
          onClick={() => {
            onCloseMenu();
            onOpenHandover();
          }}
          className="flex h-8 w-full items-center gap-2 rounded-[var(--radius-sm)] px-2 text-left text-xs text-foreground transition-colors hover:bg-accent"
        >
          <ArrowRightLeft
            aria-hidden="true"
            className="size-3.5 shrink-0 text-muted-foreground"
          />
          <span className="truncate">{t('handoff.button')}</span>
        </button>
      ) : null}

      <div className="my-1 border-t border-border" />
      <div className="flex items-center gap-1.5 px-2 py-1 text-2xs font-medium text-muted-foreground">
        <SlidersHorizontal aria-hidden="true" className="size-3 shrink-0" />
        <span>{t('noise.label')}</span>
      </div>
      {NOISE_OPTIONS.map((opt) => {
        const selected = noiseLevel === opt.value;
        return (
          <button
            key={opt.value}
            type="button"
            role="menuitemradio"
            aria-checked={selected}
            data-testid={`noise-level-option-${opt.value}`}
            onClick={() => {
              setNoiseLevel(opt.value);
              onCloseMenu();
            }}
            className={cn(
              'flex h-7 w-full items-center gap-2 rounded-[var(--radius-sm)] px-2 text-left text-xs transition-colors hover:bg-accent',
              selected && 'bg-accent/70 font-medium text-foreground',
            )}
          >
            <Check
              aria-hidden="true"
              className={cn(
                'size-3.5 shrink-0 text-primary',
                !selected && 'invisible',
              )}
            />
            <span className="truncate">{t(opt.labelKey)}</span>
          </button>
        );
      })}
      <div className="my-1 border-t border-border" />
    </>
  );
}

export interface SessionActionDialogsProps {
  session: Session | null;
  renameOpen: boolean;
  onRenameOpenChange: (open: boolean) => void;
  handoverOpen: boolean;
  onHandoverOpenChange: (open: boolean) => void;
  stopChildOpen: boolean;
  onStopChildOpenChange: (open: boolean) => void;
}

/**
 * 顶栏会话菜单拉起的独立对话框宿主（挂在 `RootRoute` 顶层，关闭弹层不卸载弹窗）：
 * 包含重命名会话弹窗、三策略移交会话弹窗（`SessionHandoverDialog`）与子任务停止确认弹窗。
 */
export function SessionActionDialogs({
  session,
  renameOpen,
  onRenameOpenChange,
  handoverOpen,
  onHandoverOpenChange,
  stopChildOpen,
  onStopChildOpenChange,
}: SessionActionDialogsProps) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const { locale, t, pick } = useI18n();
  const { bots } = useBots();

  const [renameDraft, setRenameDraft] = useState('');
  const [renaming, setRenaming] = useState(false);
  const [handingOff, setHandingOff] = useState(false);
  const [handoffError, setHandoffError] = useState<string | null>(null);

  useNativeBrowserOcclusion(
    Boolean(session) && (renameOpen || handoverOpen || stopChildOpen),
  );

  // 当会话被切换清空为 null 时同步复位弹窗态，避免后续切回会话误弹并确保遮罩计数严格对称
  useEffect(() => {
    if (session) return;
    if (renameOpen) onRenameOpenChange(false);
    if (handoverOpen) onHandoverOpenChange(false);
    if (stopChildOpen) onStopChildOpenChange(false);
  }, [
    handoverOpen,
    onHandoverOpenChange,
    onRenameOpenChange,
    onStopChildOpenChange,
    renameOpen,
    session,
    stopChildOpen,
  ]);

  useEffect(() => {
    if (renameOpen && session) {
      setRenameDraft(session.title.trim());
    }
  }, [renameOpen, session]);

  useEffect(() => {
    if (handoverOpen) {
      setHandoffError(null);
    }
  }, [handoverOpen]);

  if (!session) return null;

  const sessionTitle =
    session.title.trim() || pick({ zh: '新会话', en: 'New conversation' });
  const ownerBot = bots.find((item) => item.id === session.bot_id) ?? null;
  const botLabel = ownerBot?.name.trim() || session.bot_name;

  const handleConfirmRename = async () => {
    const trimmed = renameDraft.trim();
    if (!trimmed || trimmed === sessionTitle || !shell || renaming) {
      onRenameOpenChange(false);
      return;
    }
    setRenaming(true);
    try {
      await shell.renameSession(session.id, trimmed);
      onRenameOpenChange(false);
    } catch (error: unknown) {
      const errText = describeError(error, locale).text;
      toast.error(
        pick({
          zh: `改名失败：${errText}`,
          en: `Rename failed: ${errText}`,
        }),
      );
    } finally {
      setRenaming(false);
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
        sourceTitle: sessionTitle,
        sourceBotId: ownerBot?.id ?? session.bot_id,
        targetBotId: payload.targetBotId,
        targetHarness: harnessText(
          targetBot?.default_harness_id ?? nextSession.harness_id,
        ),
        strategy: payload.strategy,
        note: payload.note || undefined,
        handedOffAt: new Date().toISOString(),
      });
      queryClient.setQueryData(queryKeys.session(nextSession.id), nextSession);
      getWorkbenchActions().openSessionTab({
        botId: res.target_bot_id,
        sessionId: nextSession.id,
        title: nextSession.title || t('nav.newChat'),
      });
      onHandoverOpenChange(false);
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

  return (
    <>
      <Dialog open={renameOpen} onOpenChange={onRenameOpenChange}>
        <DialogContent className="max-w-sm">
          <DialogHeader>
            <DialogTitle>
              {pick({ zh: '重命名会话', en: 'Rename conversation' })}
            </DialogTitle>
            <DialogDescription className="sr-only">
              {pick({
                zh: '输入新的会话标题',
                en: 'Enter a new conversation title',
              })}
            </DialogDescription>
          </DialogHeader>
          <form
            onSubmit={(event) => {
              event.preventDefault();
              void handleConfirmRename();
            }}
            className="flex flex-col gap-3"
          >
            <input
              type="text"
              autoFocus
              data-testid="session-rename-input"
              aria-label={pick({ zh: '会话标题', en: 'Conversation title' })}
              value={renameDraft}
              disabled={renaming}
              onChange={(event) => {
                setRenameDraft(event.target.value);
              }}
              className="h-9 w-full rounded-[var(--radius-sm)] border border-border bg-paper px-3 text-sm text-foreground focus:border-ring focus:outline-none"
            />
            <DialogFooter className="gap-2">
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={() => {
                  onRenameOpenChange(false);
                }}
              >
                {pick({ zh: '取消', en: 'Cancel' })}
              </Button>
              <Button
                type="submit"
                size="sm"
                disabled={!renameDraft.trim() || renaming}
              >
                {pick({ zh: '保存', en: 'Save' })}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <SessionHandoverDialog
        open={handoverOpen}
        onOpenChange={onHandoverOpenChange}
        sessionTitle={sessionTitle}
        hasProject={Boolean(session.project_id || session.worktree_id)}
        currentBotId={ownerBot?.id ?? session.bot_id}
        bots={bots}
        loadingOverride={handingOff}
        errorOverride={handoffError}
        onConfirm={handleConfirmHandoff}
      />

      <ConfirmDialog
        open={stopChildOpen}
        onOpenChange={onStopChildOpenChange}
        title={pick({ zh: '停止这个任务？', en: 'Stop this task?' })}
        description={pick({
          zh: `${botLabel} 会停下手上的事，父会话会收到“已停止”的回执。已经完成的部分不会撤销。`,
          en: `${botLabel} will stop working and notify the parent session. Completed changes will not be reverted.`,
        })}
        confirmLabel={pick({ zh: '停止', en: 'Stop' })}
        destructive
        onConfirm={async () => {
          if (!shell) return;
          const stopped = await shell.cancelSession(session.id);
          if (stopped.stopped) toast(pick({ zh: '已停止', en: 'Stopped' }));
          else
            toast(
              pick({
                zh: '它已经完成了，不用停止。',
                en: 'Already finished.',
              }),
            );
        }}
      />
    </>
  );
}

export interface PendingCloseTerminalDialogProps {
  pendingCloseTerminal: PendingCloseTerminalTarget | null;
  onDismiss: () => void;
  onCloseViewOnly: () => void;
  onTerminateAndClose: () => void;
}

/** 关闭含活跃进程/租约的终端分屏时的确认弹窗（支持后台保留或终止进程）。 */
export function PendingCloseTerminalDialog({
  pendingCloseTerminal,
  onDismiss,
  onCloseViewOnly,
  onTerminateAndClose,
}: PendingCloseTerminalDialogProps) {
  const { pick } = useI18n();

  useNativeBrowserOcclusion(pendingCloseTerminal !== null);

  const terminalMetaSummary = pendingCloseTerminal
    ? formatProcessMetaTail(
        pendingCloseTerminal.pid,
        pendingCloseTerminal.ports,
      )
    : '';

  return (
    <Dialog
      open={pendingCloseTerminal !== null}
      onOpenChange={(open) => {
        if (!open) onDismiss();
      }}
    >
      <DialogContent className="max-w-sm">
        <DialogHeader>
          <DialogTitle>
            {pick({
              zh: '关闭正在运行的终端？',
              en: 'Close running terminal?',
            })}
          </DialogTitle>
          <DialogDescription>
            {pendingCloseTerminal
              ? pick({
                  zh: `当前仍在运行 ${pendingCloseTerminal.commandLabel}${terminalMetaSummary ? `（${terminalMetaSummary}）` : ''}。你可以仅关闭视图保留后台进程，或直接终止该进程。`,
                  en: `${pendingCloseTerminal.commandLabel}${terminalMetaSummary ? ` (${terminalMetaSummary})` : ''} is still running. Keep it running in the background or terminate it now.`,
                })
              : ''}
          </DialogDescription>
        </DialogHeader>
        <DialogFooter className="gap-2">
          <Button type="button" variant="ghost" size="sm" onClick={onDismiss}>
            {pick({ zh: '取消', en: 'Cancel' })}
          </Button>
          {pendingCloseTerminal ? (
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={onCloseViewOnly}
            >
              {pick({ zh: '后台运行', en: 'Keep running' })}
            </Button>
          ) : null}
          {pendingCloseTerminal ? (
            <Button
              type="button"
              variant="destructive"
              size="sm"
              onClick={onTerminateAndClose}
            >
              {pick({ zh: '终止并关闭', en: 'Terminate' })}
            </Button>
          ) : null}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
