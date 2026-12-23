/**
 * 极简工作台顶栏组件（`WorkbenchTopBar`）：
 * - 展示当前 Bot 身份标识（纯名零 `@` 前缀）与活跃会话标题；
 * - 提供一键在当前会话右侧开分屏的工具入口（代码 / 终端 / 浏览器）、分屏切换按钮、
 *   后台运行进程浮层、活跃终端关闭确认弹窗与展开右侧栏入口；
 * - 严格零裸像素字号与圆角，保持与宿主路由兼容的属性接口。
 */

import {
  Columns2,
  ExternalLink,
  FileCode2,
  Globe,
  PanelRightOpen,
  Square,
  Terminal,
} from 'lucide-react';
import { useEffect, useState } from 'react';

import { BotAvatar } from '@/components/bot-avatar';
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
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { isBotColorToken, isBotIconName } from '@/lib/api';
import { handleTitlebarDoubleClick } from '@/lib/desktop';
import { isMac } from '@/lib/platform';
import {
  botSpaceKey,
  getWorkbenchActions,
  registerSpaceTabCloseBridge,
  useSpaceV3,
  type BotSpaceLayout,
  type SpacePaneKey,
} from '@/store/workbench';
import { countPanes } from '@/store/workbench-layout';
import { cn } from '@/utils/cn';

export type NewSpaceTabAction = 'draft' | 'terminal' | 'browser' | 'file';

export interface SpaceTabDragPayload {
  tabId: string;
  fromPane: SpacePaneKey;
}

export interface SpaceBotMeta {
  id: string;
  name: string;
  icon?: string | null;
  color?: string | null;
  avatarRef?: string | null;
}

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

export interface SpaceTabBarProps {
  spaceKind: 'bot';
  layout: BotSpaceLayout;
  botMeta?: SpaceBotMeta | null;
  /** 当右侧栏收起时展示展开右侧栏按钮。 */
  showExpandRightPanel?: boolean;
  onExpandRightPanel?: () => void;
  /** 当前等待确认关闭的活跃终端目标。 */
  pendingCloseTerminal?: PendingCloseTerminalTarget | null;
  onDismissCloseTerminal?: () => void;
  onCloseTerminalViewOnly?: (target: PendingCloseTerminalTarget) => void;
  onTerminateAndCloseTerminal?: (target: PendingCloseTerminalTarget) => void;
  /** 当前工作区活跃后台进程列表（含仅关标签保活进程）。 */
  backgroundProcesses?: readonly BackgroundProcessItem[];
  onFocusBackgroundProcess?: (item: BackgroundProcessItem) => void;
  onStopBackgroundProcess?: (item: BackgroundProcessItem) => void;
  onStopAllBackgroundProcesses?: () => void;
  onSelectTab: (pane: SpacePaneKey, tabId: string) => void;
  onCloseTab: (pane: SpacePaneKey, tabId: string) => void;
  onCreateTab?: (action: NewSpaceTabAction, targetPane: SpacePaneKey) => void;
  onReorderTab: (
    pane: SpacePaneKey,
    fromIndex: number,
    toIndex: number,
  ) => void;
  onMoveTabAcrossPanes: (
    fromPane: SpacePaneKey,
    tabId: string,
    toPane: SpacePaneKey,
    toIndex?: number,
  ) => void;
  onToggleSplit: () => void;
  onFocusPane: (pane: SpacePaneKey) => void;
  onTabDragStateChange?: (payload: SpaceTabDragPayload | null) => void;
}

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

function pureBotDisplayName(raw: string): string {
  return raw.trim().replace(/^@+/, '');
}

/**
 * 极简工作台顶栏：在顶栏保留 Bot/会话身份、开分屏快捷入口（代码/终端/浏览器）、
 * 后台进程巡检浮层、活跃终端关闭确认弹窗与展开右侧栏入口。
 */
export function WorkbenchTopBar({
  layout,
  botMeta,
  showExpandRightPanel = false,
  onExpandRightPanel,
  pendingCloseTerminal = null,
  onDismissCloseTerminal,
  onCloseTerminalViewOnly,
  onTerminateAndCloseTerminal,
  backgroundProcesses = [],
  onFocusBackgroundProcess,
  onStopBackgroundProcess,
  onStopAllBackgroundProcesses,
  onSelectTab,
  onCloseTab,
  onCreateTab,
  onToggleSplit,
}: SpaceTabBarProps) {
  const { pick } = useI18n();
  const [bgProcessesOpen, setBgProcessesOpen] = useState(false);

  const spaceKey = botMeta ? botSpaceKey(botMeta.id) : null;
  const spaceV3 = useSpaceV3(spaceKey);

  // 将宿主传入的统一标签关闭确认链注册至当前空间桥接表，供分屏 × 与 ⌘W 复用
  useEffect(() => {
    if (!spaceKey) return;
    return registerSpaceTabCloseBridge(spaceKey, onCloseTab);
  }, [onCloseTab, spaceKey]);

  useEffect(() => {
    if (backgroundProcesses.length === 0 && bgProcessesOpen) {
      setBgProcessesOpen(false);
    }
  }, [backgroundProcesses.length, bgProcessesOpen]);

  useNativeBrowserOcclusion(bgProcessesOpen || pendingCloseTerminal !== null);

  const modKey = isMac() ? '⌘' : 'Ctrl+';
  const homeTab = layout.primary.tabs[0] ?? null;
  const activePrimaryTab =
    layout.primary.tabs.find((t) => t.id === layout.primary.activeTabId) ??
    homeTab;
  const activeV3Layout = spaceV3?.activeSessionId
    ? spaceV3.layoutsBySessionId[spaceV3.activeSessionId]
    : undefined;
  const isSplit =
    layout.secondary !== null ||
    (activeV3Layout !== undefined && countPanes(activeV3Layout) > 1);

  const botName = botMeta ? pureBotDisplayName(botMeta.name) : '';
  const sessionTitle =
    activePrimaryTab && activePrimaryTab.kind !== 'home'
      ? activePrimaryTab.title
      : null;

  const terminalMetaSummary = pendingCloseTerminal
    ? formatProcessMetaTail(
        pendingCloseTerminal.pid,
        pendingCloseTerminal.ports,
      )
    : '';

  return (
    <div
      data-testid="workbench-top-bar"
      onDoubleClick={handleTitlebarDoubleClick}
      className="app-drag-region flex h-full min-w-0 flex-1 items-center gap-2 px-2.5"
    >
      {/* 左侧身份与当前会话标题：点击 Bot 身份可返回主对话 */}
      <div className="flex min-w-0 flex-1 items-center gap-1.5 overflow-hidden">
        {botMeta ? (
          <button
            type="button"
            data-testid="workbench-bot-home-btn"
            onClick={() => {
              if (homeTab) {
                onSelectTab('primary', homeTab.id);
              }
            }}
            className="ello-press app-no-drag inline-flex h-6 max-w-full min-w-0 items-center gap-1.5 rounded-sm px-1.5 text-xs font-medium text-foreground transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
          >
            <BotAvatar
              botId={botMeta.id}
              icon={
                botMeta.icon && isBotIconName(botMeta.icon)
                  ? botMeta.icon
                  : undefined
              }
              color={
                botMeta.color && isBotColorToken(botMeta.color)
                  ? botMeta.color
                  : 'indigo'
              }
              avatar={botMeta.avatarRef ?? undefined}
              name={botName}
              size="xs"
            />
            <span className="truncate">{botName}</span>
          </button>
        ) : null}
        {sessionTitle ? (
          <>
            <span
              aria-hidden="true"
              className="shrink-0 text-xs text-muted-foreground/60"
            >
              /
            </span>
            <span
              data-testid="workbench-active-session-title"
              className="min-w-0 truncate text-xs text-muted-foreground"
            >
              {sessionTitle}
            </span>
          </>
        ) : null}
      </div>

      {/* 右侧固定工具分屏触发与后台进程控制 */}
      <div className="flex shrink-0 items-center gap-0.5">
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
                className="ello-press app-no-drag mr-1 inline-flex h-6 items-center gap-1.5 rounded-full border border-border bg-secondary/70 px-2 text-2xs font-medium text-foreground tabular-nums hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
              >
                <span
                  aria-hidden="true"
                  className="size-1.5 shrink-0 rounded-full bg-running"
                />
                <span>
                  {pick({
                    zh: `${String(backgroundProcesses.length)} 后台进程`,
                    en: `${String(backgroundProcesses.length)} running`,
                  })}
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
                {onStopAllBackgroundProcesses &&
                backgroundProcesses.length > 1 ? (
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
                        {onFocusBackgroundProcess ? (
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
                            <ExternalLink
                              aria-hidden="true"
                              className="size-3"
                            />
                            <span>
                              {proc.hasOpenTab
                                ? pick({ zh: '聚焦', en: 'Focus' })
                                : pick({ zh: '打开终端', en: 'Open' })}
                            </span>
                          </button>
                        ) : null}
                        {onStopBackgroundProcess ? (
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
                        ) : null}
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
                if (botMeta?.id) {
                  const wbActions = getWorkbenchActions();
                  wbActions.setCodeTreeOpen(true);
                  const activeSessionId =
                    spaceV3?.activeSessionId &&
                    !spaceV3.activeSessionId.startsWith('home:') &&
                    !spaceV3.activeSessionId.startsWith('draft:')
                      ? spaceV3.activeSessionId
                      : undefined;
                  wbActions.openToolTab(
                    botMeta.id,
                    {
                      id: `file:explorer:${botMeta.id}:${activeSessionId ?? 'home'}`,
                      kind: 'file',
                      title: pick({ zh: '代码', en: 'Code' }),
                      filePath: '',
                      viewMode: 'source',
                      ...(activeSessionId
                        ? { sessionId: activeSessionId }
                        : {}),
                    },
                    'secondary',
                  );
                  return;
                }
                onCreateTab?.('file', 'secondary');
              }}
              className="ello-press app-no-drag inline-flex size-6 cursor-pointer items-center justify-center rounded-xs text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <FileCode2 aria-hidden="true" className="size-3.5" />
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
                onCreateTab?.('terminal', 'secondary');
              }}
              className="ello-press app-no-drag inline-flex size-6 cursor-pointer items-center justify-center rounded-xs text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <Terminal aria-hidden="true" className="size-3.5" />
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
                onCreateTab?.('browser', 'secondary');
              }}
              className="ello-press app-no-drag inline-flex size-6 cursor-pointer items-center justify-center rounded-xs text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <Globe aria-hidden="true" className="size-3.5" />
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
                'ello-press app-no-drag inline-flex size-6 cursor-pointer items-center justify-center rounded-xs focus-visible:outline-2 focus-visible:outline-ring',
                isSplit
                  ? 'bg-accent text-foreground'
                  : 'text-muted-foreground hover:bg-accent hover:text-foreground',
              )}
            >
              <Columns2 aria-hidden="true" className="size-3.5" />
            </button>
          </TooltipTrigger>
          <TooltipContent side="bottom" align="end">
            {pick({ zh: '分屏', en: 'Split' })} {modKey}\
          </TooltipContent>
        </Tooltip>

        {showExpandRightPanel && onExpandRightPanel ? (
          <Tooltip>
            <TooltipTrigger asChild>
              <button
                type="button"
                data-testid="space-expand-right-panel"
                aria-label={pick({ zh: '展开右侧栏', en: 'Show right panel' })}
                onClick={onExpandRightPanel}
                className="ello-press app-no-drag inline-flex size-6 cursor-pointer items-center justify-center rounded-xs text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                <PanelRightOpen aria-hidden="true" className="size-3.5" />
              </button>
            </TooltipTrigger>
            <TooltipContent side="bottom" align="end">
              {pick({ zh: '展开右侧栏', en: 'Show right panel' })} {modKey}.
            </TooltipContent>
          </Tooltip>
        ) : null}
      </div>

      {/* 活跃终端关窗确认弹窗 */}
      <Dialog
        open={pendingCloseTerminal !== null}
        onOpenChange={(open) => {
          if (!open) onDismissCloseTerminal?.();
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
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => {
                onDismissCloseTerminal?.();
              }}
            >
              {pick({ zh: '取消', en: 'Cancel' })}
            </Button>
            {pendingCloseTerminal && onCloseTerminalViewOnly ? (
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => {
                  onCloseTerminalViewOnly(pendingCloseTerminal);
                }}
              >
                {pick({ zh: '后台运行', en: 'Keep running' })}
              </Button>
            ) : null}
            {pendingCloseTerminal && onTerminateAndCloseTerminal ? (
              <Button
                type="button"
                variant="destructive"
                size="sm"
                onClick={() => {
                  onTerminateAndCloseTerminal(pendingCloseTerminal);
                }}
              >
                {pick({ zh: '终止并关闭', en: 'Terminate' })}
              </Button>
            ) : null}
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
