import {
  ArrowRightLeft,
  BellOff,
  ChevronRight,
  Copy,
  Loader2,
  Lock,
  Pause,
  Play,
  Plug,
  Plus,
  Settings,
  Trash2,
  Users,
} from 'lucide-react';
import { memo } from 'react';
import { toast } from 'sonner';

import { BotAvatar } from '@/components/bot-avatar';
import { RelativeTime } from '@/components/time';
import { Button } from '@/components/ui/button';
import {
  ContextMenu,
  ContextMenuCheckboxItem,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from '@/components/ui/context-menu';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot, WhoCanAskMode } from '@/lib/api';
import { copyText } from '@/lib/clipboard';
import { cn } from '@/utils/cn';

export interface BotRowProps {
  bot: Bot;
  current: boolean;
  childCount: number;
  expanded: boolean;
  onToggle: () => void;
  onOpenHome: () => void;
  onNewChat: () => void;
  onOpenSettings: () => void;
  onTogglePause: () => void;
  onToggleMute: () => void;
  onHandToBot: () => void;
  onDeleteBot: () => void;
}

function WhoCanAskIndicator({ whoCanAsk }: { whoCanAsk: WhoCanAskMode }) {
  const { t } = useI18n();
  const label =
    whoCanAsk === 'owner_only'
      ? t('bot.whoOnlyYou')
      : whoCanAsk === 'whitelist'
        ? t('bot.whoWorkspace')
        : t('bot.whoConnectors');
  const Icon =
    whoCanAsk === 'owner_only'
      ? Lock
      : whoCanAsk === 'whitelist'
        ? Users
        : Plug;

  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span
          aria-hidden
          title={`${t('bot.whoCanAsk')}: ${label}`}
          className="inline-flex shrink-0 items-center text-muted-foreground"
        >
          <Icon aria-hidden className="size-2.5" />
        </span>
      </TooltipTrigger>
      <TooltipContent side="right">
        {t('bot.whoCanAsk')}: {label}
      </TooltipContent>
    </Tooltip>
  );
}

/** 只读消费后端派生 `runtime_summary`（禁止客户端写 `bot.status`）。 */
function BotStatusBadge({ bot }: { bot: Bot }) {
  const { t } = useI18n();
  if (!bot.enabled) {
    return (
      <span className="text-2xs text-muted-foreground">
        {t('status.disabled')}
      </span>
    );
  }
  if (bot.paused) {
    return (
      <span className="inline-flex items-center gap-0.5 text-2xs text-muted-foreground">
        <Pause aria-hidden className="size-2.5" />
        {t('status.paused')}
      </span>
    );
  }
  if (bot.runtime_summary.active_run_count > 0) {
    return (
      <Loader2
        aria-label={t('status.running')}
        className="size-3.5 animate-spin text-running"
      />
    );
  }
  if (bot.runtime_summary.next_scheduled_at) {
    return (
      <RelativeTime
        value={bot.runtime_summary.next_scheduled_at}
        className="font-mono text-2xs text-muted-foreground tabular-nums"
      />
    );
  }
  return null;
}

/** 侧栏 Bot 行：集成右键菜单（暂停与静音解耦、移交、复制路径、两步删除）与 Who can ask 指示器。 */
export const BotRow = memo(function BotRow({
  bot,
  current,
  childCount,
  expanded,
  onToggle,
  onOpenHome,
  onNewChat,
  onOpenSettings,
  onTogglePause,
  onToggleMute,
  onHandToBot,
  onDeleteBot,
}: BotRowProps) {
  const { t } = useI18n();
  const hasChildren = childCount > 0;
  const hasUnread = bot.runtime_summary.unread_session_count > 0;
  const botPath = `~/.ello/bots/${bot.handle}`;

  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>
        <div
          data-bot-id={bot.id}
          data-bot-handle={bot.handle}
          className={cn(
            'group/bot relative mx-1.5 my-0.5 flex min-h-[50px] items-center gap-1 rounded-lg px-1.5 py-1.5 transition-colors duration-[120ms]',
            current
              ? 'bg-sidebar-accent text-sidebar-accent-foreground ring-1 ring-border/70'
              : 'text-sidebar-foreground hover:bg-sidebar-accent/70',
          )}
        >
          <button
            type="button"
            aria-current={current ? 'page' : undefined}
            onClick={onOpenHome}
            className="flex min-w-0 flex-1 items-center gap-2.5 rounded-md text-left outline-none focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
          >
            <span className={cn((!bot.enabled || bot.paused) && 'opacity-65')}>
              <BotAvatar
                icon={bot.icon}
                color={bot.color}
                avatar={bot.avatar_ref}
                size="md"
              />
            </span>
            <span className="flex min-w-0 flex-1 flex-col gap-0.5">
              <span className="flex items-center gap-1.5">
                <span className="min-w-0 flex-1 truncate font-mono text-sm font-medium text-foreground">
                  @{bot.handle}
                </span>
                <span className="flex shrink-0 items-center gap-1 group-focus-within/bot:hidden group-hover/bot:hidden">
                  {hasUnread ? (
                    <span
                      role="img"
                      aria-label={t('bot.markUnread')}
                      className="size-1.5 rounded-full bg-primary"
                    />
                  ) : null}
                  {bot.muted ? (
                    <BellOff
                      aria-label={t('bot.muteNotif')}
                      className="size-3 text-muted-foreground"
                    />
                  ) : null}
                  <BotStatusBadge bot={bot} />
                </span>
              </span>
              <span className="flex items-center gap-1.5 text-2xs text-muted-foreground">
                <WhoCanAskIndicator whoCanAsk={bot.who_can_ask} />
                <span className="min-w-0 flex-1 truncate">{bot.role}</span>
                {hasChildren ? (
                  <span className="shrink-0 rounded-full bg-secondary px-1.5 py-0.5 font-mono text-2xs leading-none tabular-nums group-focus-within/bot:hidden group-hover/bot:hidden">
                    {childCount}
                  </span>
                ) : null}
              </span>
            </span>
          </button>

          <div className="flex shrink-0 items-center gap-0.5">
            <div className="hidden items-center gap-0.5 group-focus-within/bot:flex group-hover/bot:flex">
              <Tooltip>
                <TooltipTrigger asChild>
                  <Button
                    variant="ghost"
                    size="icon-xs"
                    aria-label={`${t('nav.newChat')} @${bot.handle}`}
                    onClick={onNewChat}
                  >
                    <Plus />
                  </Button>
                </TooltipTrigger>
                <TooltipContent>{t('nav.newChat')}</TooltipContent>
              </Tooltip>
              <Tooltip>
                <TooltipTrigger asChild>
                  <Button
                    variant="ghost"
                    size="icon-xs"
                    aria-label={`${t('panel.tabInfo')} @${bot.handle}`}
                    onClick={onOpenSettings}
                  >
                    <Settings />
                  </Button>
                </TooltipTrigger>
                <TooltipContent>{t('panel.tabInfo')}</TooltipContent>
              </Tooltip>
            </div>

            {hasChildren ? (
              <button
                type="button"
                aria-expanded={expanded}
                aria-label={`@${bot.handle}`}
                onClick={onToggle}
                className="flex size-5 shrink-0 items-center justify-center rounded-sm text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                <ChevronRight
                  className={cn(
                    'size-3.5 transition-transform duration-150',
                    expanded && 'rotate-90',
                  )}
                />
              </button>
            ) : null}
          </div>
        </div>
      </ContextMenuTrigger>

      {/* Bot Context Menu */}
      <ContextMenuContent className="w-48">
        <ContextMenuItem onSelect={onOpenSettings}>
          <Settings />
          {t('bot.settingsMenu')}
        </ContextMenuItem>
        <ContextMenuItem onSelect={onTogglePause}>
          {bot.paused ? <Play /> : <Pause />}
          {t(bot.paused ? 'bot.resume' : 'bot.pause')}
        </ContextMenuItem>
        <ContextMenuCheckboxItem checked={bot.muted} onSelect={onToggleMute}>
          {t('bot.muteNotif')}
        </ContextMenuCheckboxItem>
        <ContextMenuItem onSelect={onHandToBot}>
          <ArrowRightLeft />
          {t('bot.handToBot')}
        </ContextMenuItem>
        <ContextMenuSeparator />
        <ContextMenuItem
          onSelect={() => {
            void copyText(botPath);
            toast(t('bot.pathCopied'));
          }}
        >
          <Copy />
          {t('bot.copyPath')}
        </ContextMenuItem>
        <ContextMenuSeparator />
        <ContextMenuItem variant="destructive" onSelect={onDeleteBot}>
          <Trash2 />
          {t('bot.deleteDots')}
        </ContextMenuItem>
      </ContextMenuContent>
    </ContextMenu>
  );
});
