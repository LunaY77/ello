import { ArrowLeft, ArrowRight, MoreHorizontal, Plus } from 'lucide-react';

import {
  formatBotDisplayName,
  type RedesignTopBarProps,
} from './redesign-chrome-types';
import { useRedesignI18n } from './redesign-i18n';
import { ToggleSidebarButton } from './ToggleSidebarButton';

import { BotAvatar } from '@/components/bot-avatar';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { isMac as detectIsMac } from '@/lib/platform';
import { cn } from '@/utils/cn';

/**
 * 统一 `44px` 高度桌面主区顶栏：
 * - 侧栏收起态（且非设置目录态）在最左紧贴 `72px` 缝隙右侧呈现空心 `Toggle Sidebar`，展开态彻底隐藏杜绝双开关；
 * - `← / →` 应用内前进后退导航永驻主顶栏最左，边界处呈 `opacity-[0.32]` 原生禁用态；
 * - 三级变焦地名按钮：「所有 Bot」→「`<Bot 名>`的会话 N」→ 会话标题 + 「来自 `<来源>`」+ 「⋯」会话菜单触发钮；
 * - 右侧聚合「`N` 个后台进程」胶囊与「`+`」新建会话按钮。
 */
export function RedesignTopBar({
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
  onSelectAllBots,
  onSelectBotSessions,
  onOpenSessionMenu,
  sessionMenuOpen = false,
  backgroundProcessCount = 0,
  onOpenBackgroundProcesses,
  onNewSession,
  isMac,
  ariaLabel,
  className,
}: RedesignTopBarProps) {
  const { pick } = useRedesignI18n();
  const mac = isMac ?? detectIsMac();

  const showTopBarToggle =
    sidebarVisualState === 'collapsed' && sidebarMode !== 'settings';

  const backLabel = pick({ zh: '后退', en: 'Back' });
  const forwardLabel = pick({ zh: '前进', en: 'Forward' });
  const backShortcut = mac ? '⌘[' : 'Alt+←';
  const forwardShortcut = mac ? '⌘]' : 'Alt+→';
  const backAriaShortcut = mac ? 'Meta+[' : 'Alt+ArrowLeft';
  const forwardAriaShortcut = mac ? 'Meta+]' : 'Alt+ArrowRight';

  const allBotsLabel = pick({ zh: '所有 Bot', en: 'All Bots' });
  const cleanBotName = activeBot ? formatBotDisplayName(activeBot.name) : '';
  const botSessionsLabel = activeBot
    ? pick({
        zh: `${cleanBotName}的会话`,
        en: `${cleanBotName}'s chats`,
      })
    : '';
  const sessionTitle = activeSession ? pick(activeSession.title) : '';
  const sessionSource = activeSession?.source ? pick(activeSession.source) : '';
  const sessionMenuLabel = pick({ zh: '会话操作', en: 'Session actions' });
  const newSessionLabel = pick({ zh: '新建会话', en: 'New session' });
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

  const showSessionSegment = activeSession !== null && zoomLevel === 'session';

  return (
    <header
      data-testid="redesign-topbar"
      className={cn(
        'app-drag-region @container flex h-[44px] w-full shrink-0 items-center gap-[4px] px-[4px] select-none',
        className,
      )}
    >
      {/* 仅在侧栏收起态且非设置态承接 Toggle Sidebar，紧贴 72px 缝隙右侧 4px */}
      {showTopBarToggle ? (
        <>
          <ToggleSidebarButton
            visualState="collapsed"
            onClick={onToggleSidebar}
            isMac={mac}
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
              data-testid="redesign-nav-back"
              aria-label={backLabel}
              aria-disabled={!canGoBack}
              aria-keyshortcuts={backAriaShortcut}
              disabled={!canGoBack}
              onClick={onGoBack}
              className={cn(
                'ello-press inline-flex size-[28px] shrink-0 items-center justify-center rounded-[7px] transition-colors duration-[120ms]',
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
            <kbd
              data-slot="redesign-tooltip-kbd"
              className="pointer-events-none inline-flex h-[18px] w-fit min-w-[18px] items-center justify-center rounded-[4px] border border-border bg-paper-inset px-1 font-mono text-[10px] font-medium text-muted-foreground tabular-nums select-none"
            >
              {backShortcut}
            </kbd>
          </TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger asChild>
            <button
              type="button"
              data-testid="redesign-nav-forward"
              aria-label={forwardLabel}
              aria-disabled={!canGoForward}
              aria-keyshortcuts={forwardAriaShortcut}
              disabled={!canGoForward}
              onClick={onGoForward}
              className={cn(
                'ello-press inline-flex size-[28px] shrink-0 items-center justify-center rounded-[7px] transition-colors duration-[120ms]',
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
            <kbd
              data-slot="redesign-tooltip-kbd"
              className="pointer-events-none inline-flex h-[18px] w-fit min-w-[18px] items-center justify-center rounded-[4px] border border-border bg-paper-inset px-1 font-mono text-[10px] font-medium text-muted-foreground tabular-nums select-none"
            >
              {forwardShortcut}
            </kbd>
          </TooltipContent>
        </Tooltip>
      </div>

      <span
        aria-hidden="true"
        className="mx-[4px] h-[14px] w-px shrink-0 bg-foreground/[0.12]"
      />

      {/* 三级变焦地名按钮 + 会话标题与来源 + 会话菜单 */}
      <nav
        aria-label={navAriaLabel}
        className="app-no-drag flex min-w-0 flex-1 items-center gap-[6px] overflow-hidden"
      >
        <button
          type="button"
          data-testid="redesign-zoom-all-bots"
          aria-current={zoomLevel === 'all-bots' ? 'page' : undefined}
          onClick={onSelectAllBots}
          className={cn(
            'ello-press inline-flex h-[28px] shrink-0 items-center gap-[6px] rounded-[8px] px-[10px] text-[12.5px] font-medium whitespace-nowrap transition-colors duration-[120ms]',
            zoomLevel === 'all-bots'
              ? 'bg-foreground text-background'
              : 'bg-paper/70 text-muted-foreground shadow-paper-lift hover:bg-paper hover:text-foreground',
          )}
        >
          <span>{allBotsLabel}</span>
        </button>

        {activeBot !== null &&
        (zoomLevel === 'bot-sessions' || zoomLevel === 'session') ? (
          <button
            type="button"
            data-testid="redesign-zoom-bot-sessions"
            aria-current={zoomLevel === 'bot-sessions' ? 'page' : undefined}
            onClick={onSelectBotSessions}
            className={cn(
              'ello-press inline-flex h-[28px] max-w-[104px] min-w-[72px] shrink items-center gap-[6px] overflow-hidden rounded-[8px] pr-[10px] pl-[7px] text-[12.5px] font-medium whitespace-nowrap transition-colors duration-[120ms] @[520px]:max-w-[140px] @[640px]:max-w-[164px] @[820px]:max-w-[200px] @[940px]:max-w-[220px]',
              zoomLevel === 'bot-sessions'
                ? 'bg-foreground text-background'
                : 'bg-paper/70 text-muted-foreground shadow-paper-lift hover:bg-paper hover:text-foreground',
            )}
          >
            <BotAvatar
              botId={activeBot.id}
              avatar={activeBot.avatar}
              name={cleanBotName}
              size="xs"
              className="size-[18px] rounded-[5px]"
            />
            <span className="truncate">{botSessionsLabel}</span>
            <span
              className={cn(
                'shrink-0 text-[11px] tabular-nums',
                zoomLevel === 'bot-sessions'
                  ? 'text-background/75'
                  : 'text-muted-foreground',
              )}
            >
              {activeBot.sessionCount}
            </span>
          </button>
        ) : null}

        {showSessionSegment ? (
          <div className="flex min-w-[92px] flex-1 items-center gap-[6px] overflow-hidden pl-[2px]">
            <span
              data-testid="redesign-zoom-session-title"
              className="min-w-0 shrink truncate text-[13px] font-semibold text-foreground"
            >
              {sessionTitle}
            </span>

            {sessionSource ? (
              <span
                data-testid="redesign-zoom-session-source"
                className="hidden h-[22px] max-w-[124px] min-w-0 shrink items-center overflow-hidden rounded-[6px] bg-foreground/[0.06] px-[8px] text-[11.5px] font-medium text-muted-foreground @[750px]:inline-flex @[900px]:max-w-[150px]"
              >
                <span className="truncate">
                  {pick({
                    zh: `来自 ${sessionSource}`,
                    en: `from ${sessionSource}`,
                  })}
                </span>
              </span>
            ) : null}

            <Tooltip>
              <TooltipTrigger asChild>
                <button
                  type="button"
                  data-testid="redesign-session-menu-trigger"
                  aria-label={sessionMenuLabel}
                  aria-haspopup="menu"
                  aria-expanded={sessionMenuOpen}
                  onClick={onOpenSessionMenu}
                  className={cn(
                    'ello-press inline-flex size-[28px] shrink-0 items-center justify-center rounded-[7px] transition-colors duration-[120ms]',
                    sessionMenuOpen
                      ? 'bg-foreground/[0.085] text-foreground'
                      : 'text-muted-foreground hover:bg-foreground/[0.05] hover:text-foreground',
                  )}
                >
                  <MoreHorizontal aria-hidden="true" className="size-[15px]" />
                </button>
              </TooltipTrigger>
              <TooltipContent side="bottom">{sessionMenuLabel}</TooltipContent>
            </Tooltip>
          </div>
        ) : null}
      </nav>

      {/* 右侧：后台进程计数胶囊（窄中宽顶栏 < 740px 收敛为呼吸点 + 数字微标，完整文案放入 Tooltip）+ 新建会话「+」 */}
      <div className="app-no-drag ml-auto flex shrink-0 items-center gap-[4px]">
        {backgroundProcessCount > 0 ? (
          <Tooltip>
            <TooltipTrigger asChild>
              <button
                type="button"
                data-testid="redesign-bg-processes"
                aria-label={bgProcessLabel}
                onClick={onOpenBackgroundProcesses}
                className="ello-press inline-flex h-[28px] shrink-0 items-center gap-[6px] rounded-[8px] px-[8px] text-[12px] font-medium whitespace-nowrap text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.05] hover:text-foreground @[740px]:px-[9px]"
              >
                <span
                  aria-hidden="true"
                  className="size-[6px] shrink-0 animate-breathe rounded-full bg-running"
                />
                <span
                  data-testid="redesign-bg-processes-compact"
                  className="tabular-nums @[740px]:hidden"
                >
                  {backgroundProcessCount}
                </span>
                <span
                  data-testid="redesign-bg-processes-full"
                  className="hidden tabular-nums @[740px]:inline"
                >
                  {bgProcessLabel}
                </span>
              </button>
            </TooltipTrigger>
            <TooltipContent side="bottom">{bgProcessLabel}</TooltipContent>
          </Tooltip>
        ) : null}

        <Tooltip>
          <TooltipTrigger asChild>
            <button
              type="button"
              data-testid="redesign-new-session"
              aria-label={newSessionLabel}
              onClick={onNewSession}
              className="ello-press inline-flex size-[28px] shrink-0 items-center justify-center rounded-[7px] text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.05] hover:text-foreground"
            >
              <Plus aria-hidden="true" className="size-[15px] stroke-[1.9]" />
            </button>
          </TooltipTrigger>
          <TooltipContent side="bottom">{newSessionLabel}</TooltipContent>
        </Tooltip>
      </div>
    </header>
  );
}
