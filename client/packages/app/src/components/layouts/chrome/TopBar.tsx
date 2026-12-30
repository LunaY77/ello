import {
  ArrowLeft,
  ArrowRight,
  ChevronRight,
  Columns2,
  MoreHorizontal,
  Plus,
} from 'lucide-react';
import type { MouseEvent as ReactMouseEvent } from 'react';

import { useChromeI18n } from './chrome-i18n';
import { formatBotDisplayName, type TopBarProps } from './chrome-types';
import { ToggleSidebarButton } from './ToggleSidebarButton';

import { BotAvatar } from '@/components/bot-avatar';
import { useMacTrafficLightInset } from '@/components/layouts/use-mac-traffic-lights';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { handleTitlebarDoubleClick } from '@/lib/desktop';
import { isMac as detectIsMac } from '@/lib/platform';
import { cn } from '@/utils/cn';

/**
 * 顶栏高对比度 Tooltip 快捷键键帽（Light >= 6:1 / Dark >= 5:1）。
 */
function TooltipShortcutKbd({
  shortcut,
  testIdPrefix,
}: {
  shortcut: string;
  testIdPrefix: string;
}) {
  return (
    <kbd
      data-slot={`${testIdPrefix}-tooltip-kbd`}
      className="pointer-events-none inline-flex h-[18px] w-fit min-w-[18px] items-center justify-center rounded-[var(--radius-xs)] border border-foreground/[0.12] bg-paper-inset px-1 font-mono text-2xs font-medium text-muted-foreground tabular-nums select-none"
    >
      {shortcut}
    </kbd>
  );
}

/**
 * 统一 `44px` 高度桌面主区顶栏：
 * - 侧栏收起态（且非设置目录态）在最左紧贴 `72px` 缝隙右侧呈现空心 `Toggle Sidebar`，展开态隐藏避免双开关；
 * - 当顶栏位于窗口最左边缘且运行在 Electron macOS 非全屏无框窗时，自动预留 `76px` 红绿灯左安全区（浏览器/Windows/全屏不留空）；
 * - `← / →` 应用内前进后退导航永驻主顶栏最左，边界处呈 `opacity-[0.32]` 原生禁用态；
 * - 无框轻盈 `>` 路径面包屑：`所有 Bot` `›` `[18px 头像] <Bot 纯名>` `›` `会话标题` `· 来自 <来源>` + `⋯` 会话菜单触发钮，
 *   以及全局页路径 `所有 Bot › 任务 / 自动化 / 连接器`，祖先节点悬停 Tooltip 标注全局直达快捷键（`⌘⇧H` / `⌘⇧L`）；
 * - 右侧承接按需出现的后台进程胶囊、连接异常微提示（仅重连/离线态）与唯一常驻「+」按钮（`⌘T` / `Ctrl+T`）。
 */
export function TopBar({
  sidebarVisualState,
  sidebarMode = 'workspace',
  onToggleSidebar,
  canGoBack,
  canGoForward,
  onGoBack,
  onGoForward,
  zoomLevel,
  activeBot = null,
  activeSession = null,
  globalPage = null,
  onSelectAllBots,
  onSelectBotSessions,
  onOpenSessionMenu,
  sessionMenuOpen = false,
  sessionMenuSlot,
  sessionWorkItemChip = null,
  actionsSlot,
  activeRunCount = 0,
  backgroundProcessCount = 0,
  onOpenBackgroundProcesses,
  connectionStatus = 'online',
  showSplitAction,
  onNewTask,
  onNewTab,
  onNewSession,
  leadingTrafficLightInset = false,
  simulateMacTrafficLights,
  isMac,
  ariaLabel,
  testIdPrefix = 'chrome',
  className,
}: TopBarProps) {
  const { pick, t } = useChromeI18n();
  const hasMacTrafficLights = useMacTrafficLightInset(simulateMacTrafficLights);
  const applyTrafficLightInset =
    leadingTrafficLightInset && hasMacTrafficLights;
  const mac = isMac ?? detectIsMac();

  const showTopBarToggle =
    sidebarVisualState !== 'pinned' && sidebarMode !== 'settings';
  const collapsedRailTrafficLightClearance =
    !applyTrafficLightInset &&
    hasMacTrafficLights &&
    sidebarVisualState !== 'pinned' &&
    sidebarMode !== 'settings';

  const backLabel = pick({ zh: '后退', en: 'Back' });
  const forwardLabel = pick({ zh: '前进', en: 'Forward' });
  const backShortcut = mac ? '⌘[' : 'Alt+←';
  const forwardShortcut = mac ? '⌘]' : 'Alt+→';
  const backAriaShortcut = mac ? 'Meta+[' : 'Alt+ArrowLeft';
  const forwardAriaShortcut = mac ? 'Meta+]' : 'Alt+ArrowRight';

  const allBotsShortcut = mac ? '⌘⇧H' : 'Ctrl+Shift+H';
  const allBotsAriaShortcut = mac ? 'Meta+Shift+H' : 'Control+Shift+H';
  const botSessionsShortcut = mac ? '⌘⇧L' : 'Ctrl+Shift+L';
  const botSessionsAriaShortcut = mac ? 'Meta+Shift+L' : 'Control+Shift+L';

  const allBotsLabel = pick({ zh: '全局舞台', en: 'Command Stage' });
  const cleanBotName = activeBot ? formatBotDisplayName(activeBot.name) : '';
  const globalPageLabel = globalPage ? pick(globalPage.title) : '';
  const sessionTitle = activeSession ? pick(activeSession.title) : '';
  const sessionSource = activeSession?.source ? pick(activeSession.source) : '';
  const sessionMenuLabel = pick({ zh: '会话操作', en: 'Session actions' });
  const newTaskLabel = pick({ zh: '新建任务', en: 'New task' });
  const splitLabel = pick({ zh: '分屏', en: 'Split' });
  const newTabLabel = t('launcher.newTabTooltip');
  const newTabShortcut = mac ? '⌘T' : 'Ctrl+T';
  const newTabAriaShortcut = mac ? 'Meta+T' : 'Control+T';
  const handlePlusAction = onNewTab ?? onNewSession;
  const shouldShowSplitAction =
    (showSplitAction ?? zoomLevel === 'session') && Boolean(handlePlusAction);
  const activeRunLabel = pick({
    zh: `${activeRunCount} 路运行中`,
    en: `${activeRunCount} running`,
  });
  const connectionAlertLabel =
    connectionStatus === 'reconnecting'
      ? pick({ zh: '重连中', en: 'Reconnecting' })
      : connectionStatus === 'offline'
        ? pick({ zh: '离线', en: 'Offline' })
        : '';
  const bgProcessLabel =
    backgroundProcessCount === 1
      ? pick({
          zh: '1 个后台进程',
          en: '1 background process',
        })
      : pick({
          zh: `${backgroundProcessCount} 个后台进程`,
          en: `${backgroundProcessCount} background processes`,
        });

  const navAriaLabel =
    ariaLabel ?? pick({ zh: '主视口导航栏', en: 'Main navigation bar' });

  const isAllBotsCurrent = zoomLevel === 'all-bots';
  const isBotSessionsCurrent = zoomLevel === 'bot-sessions';
  const showGlobalPageSegment =
    globalPage !== null && zoomLevel === 'global-page';
  const showBotSessionsSegment =
    activeBot !== null &&
    (zoomLevel === 'bot-sessions' || zoomLevel === 'session');
  const showSessionSegment = activeSession !== null && zoomLevel === 'session';

  const handleHeaderDoubleClick = (event: ReactMouseEvent<HTMLElement>) => {
    handleTitlebarDoubleClick(event);
  };

  const allBotsButton = (
    <button
      type="button"
      data-testid={`${testIdPrefix}-zoom-all-bots`}
      aria-current={isAllBotsCurrent ? 'page' : undefined}
      aria-keyshortcuts={allBotsAriaShortcut}
      onClick={onSelectAllBots}
      className={cn(
        'h-7 shrink-0 items-center rounded-[var(--radius-sm)] whitespace-nowrap transition-colors duration-[120ms] focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
        showSessionSegment ? 'hidden @[540px]:inline-flex' : 'inline-flex',
        isAllBotsCurrent
          ? 'cursor-default px-2 text-sm font-semibold text-foreground'
          : 'ello-press cursor-pointer px-1.5 text-xs font-medium text-muted-foreground hover:bg-foreground/[0.06] hover:text-foreground @[640px]:px-2',
      )}
    >
      <span>{allBotsLabel}</span>
    </button>
  );

  const botSessionsButton = activeBot ? (
    <button
      type="button"
      data-testid={`${testIdPrefix}-zoom-bot-sessions`}
      aria-current={isBotSessionsCurrent ? 'page' : undefined}
      aria-keyshortcuts={botSessionsAriaShortcut}
      onClick={onSelectBotSessions}
      className={cn(
        'inline-flex h-7 shrink items-center overflow-hidden rounded-[var(--radius-sm)] whitespace-nowrap transition-colors duration-[120ms] focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
        isBotSessionsCurrent
          ? 'max-w-full min-w-0 cursor-default gap-[6px] px-2 text-sm font-semibold text-foreground'
          : 'ello-press max-w-[76px] min-w-[28px] cursor-pointer gap-[5px] px-1.5 text-xs font-medium text-muted-foreground hover:bg-foreground/[0.06] hover:text-foreground @[540px]:max-w-[132px] @[540px]:min-w-[68px] @[640px]:max-w-[152px] @[640px]:gap-[6px] @[640px]:px-2 @[820px]:max-w-[196px] @[940px]:max-w-[224px]',
      )}
    >
      <BotAvatar
        botId={activeBot.id}
        avatar={activeBot.avatar}
        name={cleanBotName}
        size="xs"
        className="size-[18px] rounded-[var(--radius-xs)]"
      />
      <span className="truncate">{cleanBotName}</span>
    </button>
  ) : null;

  return (
    <header
      data-testid={`${testIdPrefix}-topbar`}
      data-mac-traffic-lights={hasMacTrafficLights ? 'true' : 'false'}
      data-traffic-light-inset={applyTrafficLightInset ? 'true' : 'false'}
      onDoubleClick={handleHeaderDoubleClick}
      className={cn(
        'app-drag-region @container flex h-[44px] w-full shrink-0 items-center gap-[4px] pr-[4px] select-none',
        applyTrafficLightInset
          ? 'pl-[76px]'
          : collapsedRailTrafficLightClearance
            ? 'pl-[16px]'
            : 'pl-[4px]',
        className,
      )}
    >
      {/* 非固定态且非设置态承接唯一 Toggle Sidebar（独立悬浮卡片不改变 56px 窄轨占位，顶栏零水平位移） */}
      {showTopBarToggle ? (
        <>
          <ToggleSidebarButton
            visualState={sidebarVisualState}
            onClick={onToggleSidebar}
            isMac={mac}
            testIdPrefix={testIdPrefix}
          />
          <span
            aria-hidden="true"
            className="mx-[4px] h-[14px] w-px shrink-0 bg-foreground/[0.12]"
          />
        </>
      ) : null}

      {/* 永驻 ← / → 应用内前进后退导航 */}
      <div
        role="group"
        aria-label={pick({ zh: '历史记录导航', en: 'History navigation' })}
        className="app-no-drag flex shrink-0 items-center gap-[2px]"
      >
        <Tooltip>
          <TooltipTrigger asChild>
            <button
              type="button"
              data-testid={`${testIdPrefix}-nav-back`}
              aria-label={backLabel}
              aria-disabled={!canGoBack}
              aria-keyshortcuts={backAriaShortcut}
              disabled={!canGoBack}
              onClick={onGoBack}
              className={cn(
                'ello-press inline-flex size-[28px] shrink-0 items-center justify-center rounded-[var(--radius-sm)] transition-colors duration-[120ms]',
                canGoBack
                  ? 'text-muted-foreground hover:bg-foreground/[0.05] hover:text-foreground'
                  : 'pointer-events-none text-muted-foreground opacity-[0.32]',
              )}
            >
              <ArrowLeft
                aria-hidden="true"
                className="size-[15px] stroke-[1.75]"
              />
            </button>
          </TooltipTrigger>
          <TooltipContent side="bottom">
            <span>{backLabel}</span>
            <TooltipShortcutKbd
              shortcut={backShortcut}
              testIdPrefix={testIdPrefix}
            />
          </TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger asChild>
            <button
              type="button"
              data-testid={`${testIdPrefix}-nav-forward`}
              aria-label={forwardLabel}
              aria-disabled={!canGoForward}
              aria-keyshortcuts={forwardAriaShortcut}
              disabled={!canGoForward}
              onClick={onGoForward}
              className={cn(
                'ello-press inline-flex size-[28px] shrink-0 items-center justify-center rounded-[var(--radius-sm)] transition-colors duration-[120ms]',
                canGoForward
                  ? 'text-muted-foreground hover:bg-foreground/[0.05] hover:text-foreground'
                  : 'pointer-events-none text-muted-foreground opacity-[0.32]',
              )}
            >
              <ArrowRight
                aria-hidden="true"
                className="size-[15px] stroke-[1.75]"
              />
            </button>
          </TooltipTrigger>
          <TooltipContent side="bottom">
            <span>{forwardLabel}</span>
            <TooltipShortcutKbd
              shortcut={forwardShortcut}
              testIdPrefix={testIdPrefix}
            />
          </TooltipContent>
        </Tooltip>
      </div>

      <span
        aria-hidden="true"
        className="mx-[4px] h-[14px] w-px shrink-0 bg-foreground/[0.12]"
      />

      {/* 无框轻盈 `>` 路径面包屑 + 极轻次级来源文字 + 会话菜单（仅祖先可跳转节点悬停弹快捷键 Tooltip） */}
      <nav
        aria-label={navAriaLabel}
        className="app-no-drag flex min-w-0 flex-1 items-center gap-[2px] overflow-hidden"
      >
        {isAllBotsCurrent ? (
          allBotsButton
        ) : (
          <Tooltip>
            <TooltipTrigger asChild>{allBotsButton}</TooltipTrigger>
            <TooltipContent side="bottom">
              <span>{allBotsLabel}</span>
              <TooltipShortcutKbd
                shortcut={allBotsShortcut}
                testIdPrefix={testIdPrefix}
              />
            </TooltipContent>
          </Tooltip>
        )}

        {showGlobalPageSegment ? (
          <>
            <ChevronRight
              aria-hidden="true"
              data-slot={`${testIdPrefix}-breadcrumb-sep`}
              className="size-3.5 shrink-0 text-muted-foreground/45"
            />
            <span
              data-testid={`${testIdPrefix}-zoom-global-page`}
              aria-current="page"
              className="min-w-0 truncate px-2 text-sm font-semibold text-foreground"
            >
              {globalPageLabel}
            </span>
          </>
        ) : null}

        {showBotSessionsSegment && botSessionsButton ? (
          <>
            <ChevronRight
              aria-hidden="true"
              data-slot={`${testIdPrefix}-breadcrumb-sep`}
              className={cn(
                'size-3.5 shrink-0 text-muted-foreground/45',
                showSessionSegment && 'hidden @[540px]:block',
              )}
            />
            {isBotSessionsCurrent ? (
              botSessionsButton
            ) : (
              <Tooltip>
                <TooltipTrigger asChild>{botSessionsButton}</TooltipTrigger>
                <TooltipContent side="bottom">
                  <span>{cleanBotName}</span>
                  <TooltipShortcutKbd
                    shortcut={botSessionsShortcut}
                    testIdPrefix={testIdPrefix}
                  />
                </TooltipContent>
              </Tooltip>
            )}
          </>
        ) : null}

        {showSessionSegment ? (
          <>
            <ChevronRight
              aria-hidden="true"
              data-slot={`${testIdPrefix}-breadcrumb-sep`}
              className="size-3.5 shrink-0 text-muted-foreground/45"
            />
            <div className="flex min-w-0 flex-1 items-center gap-[5px] overflow-hidden pl-[2px] @[560px]:min-w-[80px]">
              <span
                data-testid={`${testIdPrefix}-zoom-session-title`}
                className="min-w-0 shrink truncate text-sm font-semibold text-foreground"
              >
                {sessionTitle}
              </span>

              {sessionSource ? (
                <span
                  data-testid={`${testIdPrefix}-zoom-session-source`}
                  className="hidden max-w-[100px] min-w-0 shrink items-center gap-[4px] overflow-hidden text-xs font-normal whitespace-nowrap text-muted-foreground @[750px]:inline-flex @[900px]:max-w-[144px]"
                >
                  <span aria-hidden="true" className="shrink-0">
                    ·
                  </span>
                  <span className="truncate">
                    {pick({
                      zh: `来自 ${sessionSource}`,
                      en: `from ${sessionSource}`,
                    })}
                  </span>
                </span>
              ) : null}

              {sessionMenuSlot ?? (
                <Tooltip>
                  <TooltipTrigger asChild>
                    <button
                      type="button"
                      data-testid={`${testIdPrefix}-session-menu-trigger`}
                      aria-label={sessionMenuLabel}
                      aria-haspopup="menu"
                      aria-expanded={sessionMenuOpen}
                      onClick={onOpenSessionMenu}
                      className={cn(
                        'ello-press inline-flex size-[28px] shrink-0 items-center justify-center rounded-[var(--radius-sm)] transition-colors duration-[120ms]',
                        sessionMenuOpen
                          ? 'bg-foreground/[0.085] text-foreground'
                          : 'text-muted-foreground hover:bg-foreground/[0.05] hover:text-foreground',
                      )}
                    >
                      <MoreHorizontal
                        aria-hidden="true"
                        className="size-[15px]"
                      />
                    </button>
                  </TooltipTrigger>
                  <TooltipContent side="bottom">
                    {sessionMenuLabel}
                  </TooltipContent>
                </Tooltip>
              )}

              {sessionWorkItemChip ? (
                <button
                  type="button"
                  data-testid={`${testIdPrefix}-session-work-item`}
                  data-work-item-id={sessionWorkItemChip.id}
                  title={sessionWorkItemChip.title}
                  onClick={sessionWorkItemChip.onSelect}
                  className="ello-press ml-[4px] inline-flex h-[24px] max-w-[184px] shrink-0 cursor-pointer items-center gap-[6px] rounded-[var(--radius-sm)] border border-border-subtle bg-secondary/70 px-[8px] text-xs font-medium text-foreground transition-[background-color] duration-[120ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <span
                    aria-hidden="true"
                    className={cn(
                      'size-[6px] shrink-0 rounded-full',
                      sessionWorkItemChip.status === 'needs_you'
                        ? 'bg-warning-dot'
                        : sessionWorkItemChip.status === 'in_progress'
                          ? 'bg-running'
                          : sessionWorkItemChip.status === 'done'
                            ? 'bg-success'
                            : 'bg-muted-foreground',
                    )}
                  />
                  <span className="min-w-0 truncate">
                    {sessionWorkItemChip.title}
                  </span>
                  {sessionWorkItemChip.extraCount &&
                  sessionWorkItemChip.extraCount > 0 ? (
                    <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
                      +{String(sessionWorkItemChip.extraCount)}
                    </span>
                  ) : null}
                </button>
              ) : null}
            </div>
          </>
        ) : null}
      </nav>

      {/* 右侧：全站统一运行态微丸 + 扩展动作插槽 + 后台进程胶囊 + 连接异常微提示 + 路由专属主行动钮 */}
      <div className="app-no-drag ml-auto flex shrink-0 items-center gap-[6px]">
        {activeRunCount > 0 ? (
          <span
            role="status"
            data-testid={`${testIdPrefix}-active-runs-pill`}
            data-active-run-count={String(activeRunCount)}
            className="inline-flex h-[22px] shrink-0 items-center gap-[5px] rounded-full bg-[var(--running-pill-bg)] px-[8px] text-xs font-medium whitespace-nowrap text-running tabular-nums"
          >
            <span
              aria-hidden="true"
              className="size-[6px] shrink-0 animate-breathe rounded-full bg-running"
            />
            <span>{activeRunLabel}</span>
          </span>
        ) : null}

        {actionsSlot ? (
          <div
            data-testid={`${testIdPrefix}-topbar-actions`}
            className="flex shrink-0 items-center gap-[4px]"
          >
            {actionsSlot}
          </div>
        ) : null}

        {backgroundProcessCount > 0 ? (
          <Tooltip>
            <TooltipTrigger asChild>
              <button
                type="button"
                data-testid={`${testIdPrefix}-bg-processes`}
                aria-label={bgProcessLabel}
                onClick={onOpenBackgroundProcesses}
                className="ello-press inline-flex h-[28px] shrink-0 items-center gap-[6px] rounded-[var(--radius-md)] px-[8px] text-xs font-medium whitespace-nowrap text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.05] hover:text-foreground @[740px]:px-[9px]"
              >
                <span
                  aria-hidden="true"
                  className="size-[6px] shrink-0 animate-breathe rounded-full bg-running"
                />
                <span
                  data-testid={`${testIdPrefix}-bg-processes-compact`}
                  className="tabular-nums @[740px]:hidden"
                >
                  {backgroundProcessCount}
                </span>
                <span
                  data-testid={`${testIdPrefix}-bg-processes-full`}
                  className="hidden tabular-nums @[740px]:inline"
                >
                  {bgProcessLabel}
                </span>
              </button>
            </TooltipTrigger>
            <TooltipContent side="bottom">{bgProcessLabel}</TooltipContent>
          </Tooltip>
        ) : null}

        {connectionAlertLabel ? (
          <span
            role="status"
            data-testid={`${testIdPrefix}-connection-alert`}
            data-connection-status={connectionStatus}
            className={cn(
              'inline-flex h-[20px] shrink-0 items-center gap-[5px] rounded-full px-[7px] text-2xs font-medium whitespace-nowrap',
              connectionStatus === 'reconnecting'
                ? 'bg-warning-surface text-warning'
                : 'bg-destructive/10 text-destructive',
            )}
          >
            <span
              aria-hidden="true"
              className={cn(
                'size-[6px] shrink-0 rounded-full',
                connectionStatus === 'reconnecting'
                  ? 'animate-breathe bg-warning-dot'
                  : 'bg-destructive',
              )}
            />
            <span>{connectionAlertLabel}</span>
          </span>
        ) : null}

        {isAllBotsCurrent && onNewTask ? (
          <button
            type="button"
            data-testid={`${testIdPrefix}-new-task`}
            data-action="new-task"
            onClick={onNewTask}
            className="ello-press inline-flex h-[28px] shrink-0 cursor-pointer items-center gap-[5px] rounded-[var(--radius-sm)] border border-border bg-card px-[10px] text-xs font-medium whitespace-nowrap text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
          >
            <Plus aria-hidden="true" className="size-[13px] stroke-[2]" />
            <span>{newTaskLabel}</span>
          </button>
        ) : shouldShowSplitAction ? (
          <Tooltip>
            <TooltipTrigger asChild>
              <button
                type="button"
                data-testid={`${testIdPrefix}-new-session`}
                data-action="new-tab"
                aria-label={splitLabel}
                aria-keyshortcuts={newTabAriaShortcut}
                onClick={handlePlusAction}
                className="ello-press inline-flex h-[28px] shrink-0 cursor-pointer items-center gap-[5px] rounded-[var(--radius-sm)] bg-foreground/[0.065] px-[9px] text-xs font-medium whitespace-nowrap text-foreground shadow-[inset_0_0_0_1px_color-mix(in_srgb,var(--foreground)_8%,transparent)] transition-colors duration-[120ms] hover:bg-foreground/[0.11] focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
              >
                <Columns2
                  aria-hidden="true"
                  className="size-[14px] stroke-[1.8]"
                />
                <span>{splitLabel}</span>
              </button>
            </TooltipTrigger>
            <TooltipContent side="bottom" align="end">
              <span>{newTabLabel}</span>
              <TooltipShortcutKbd
                shortcut={newTabShortcut}
                testIdPrefix={testIdPrefix}
              />
            </TooltipContent>
          </Tooltip>
        ) : null}
      </div>
    </header>
  );
}
