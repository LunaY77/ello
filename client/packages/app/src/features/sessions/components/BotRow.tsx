import {
  ArrowRightLeft,
  BellOff,
  CheckCircle2,
  ChevronRight,
  CircleDot,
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

import type { BotSidebarExtra } from '../model/workbench-worktrees';

import { BotAvatar } from '@/components/bot-avatar';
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
import type { WorkbenchBot } from '@/lib/api';
import { copyText } from '@/lib/clipboard';
import { cn } from '@/utils/cn';

export interface BotRowProps {
  bot: WorkbenchBot;
  extra: BotSidebarExtra;
  current: boolean;
  childCount: number;
  expanded: boolean;
  onToggle: () => void;
  onOpenHome: () => void;
  onNewChat: () => void;
  onOpenSettings: () => void;
  onTogglePause: () => void;
  onToggleMute: () => void;
  onToggleUnread: () => void;
  onHandToBot: () => void;
  onDeleteBot: () => void;
}

function WhoCanAskIndicator({
  whoCanAsk,
}: {
  whoCanAsk: BotSidebarExtra['whoCanAsk'];
}) {
  const { t } = useI18n();
  const label =
    whoCanAsk === 'only_you'
      ? t('bot.whoOnlyYou')
      : whoCanAsk === 'workspace'
        ? t('bot.whoWorkspace')
        : t('bot.whoConnectors');
  const Icon =
    whoCanAsk === 'only_you' ? Lock : whoCanAsk === 'workspace' ? Users : Plug;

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

function BotStatusBadge({
  bot,
  paused,
}: {
  bot: WorkbenchBot;
  paused: boolean;
}) {
  const { t } = useI18n();
  if (!bot.enabled) {
    return (
      <span className="text-2xs text-muted-foreground">
        {t('status.disabled')}
      </span>
    );
  }
  if (paused) {
    return (
      <span className="inline-flex items-center gap-0.5 text-2xs text-muted-foreground">
        <Pause aria-hidden className="size-2.5" />
        {t('status.paused')}
      </span>
    );
  }
  if (bot.status === 'running') {
    return (
      <Loader2
        aria-label={t('status.running')}
        className="size-3.5 animate-spin text-running"
      />
    );
  }
  if (bot.status === 'watch') {
    return (
      <span className="inline-flex items-center gap-1 text-2xs text-muted-foreground">
        <span aria-hidden className="size-1.5 rounded-full bg-success" />
        {t('status.watching')}
      </span>
    );
  }
  if (bot.status === 'sched' && bot.meta) {
    return (
      <span className="font-mono text-2xs text-muted-foreground tabular-nums">
        {bot.meta}
      </span>
    );
  }
  return null;
}

/** 侧栏 Bot 行：集成 7 项右键菜单（暂停与静音解耦、移交、复制路径、未读、D6 删除）与 Who can ask 指示器。 */
export const BotRow = memo(function BotRow({
  bot,
  extra,
  current,
  childCount,
  expanded,
  onToggle,
  onOpenHome,
  onNewChat,
  onOpenSettings,
  onTogglePause,
  onToggleMute,
  onToggleUnread,
  onHandToBot,
  onDeleteBot,
}: BotRowProps) {
  const { t, pick } = useI18n();
  const hasChildren = childCount > 0;
  const botPath = `~/.ello/bots/${bot.id}`;

  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>
        <div
          data-bot-id={bot.id}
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
            <span
              className={cn((!bot.enabled || extra.paused) && 'opacity-65')}
            >
              <BotAvatar
                icon={bot.icon}
                color={bot.color}
                avatar={bot.avatar}
                size="md"
              />
            </span>
            <span className="flex min-w-0 flex-1 flex-col gap-0.5">
              <span className="flex items-center gap-1.5">
                <span className="min-w-0 flex-1 truncate font-mono text-sm font-medium text-foreground">
                  @{bot.id}
                </span>
                <span className="flex shrink-0 items-center gap-1 group-focus-within/bot:hidden group-hover/bot:hidden">
                  {extra.unread ? (
                    <span
                      role="img"
                      aria-label={t('bot.markUnread')}
                      className="size-1.5 rounded-full bg-primary"
                    />
                  ) : null}
                  {bot.mute ? (
                    <BellOff
                      aria-label={t('bot.muteNotif')}
                      className="size-3 text-muted-foreground"
                    />
                  ) : null}
                  <BotStatusBadge bot={bot} paused={extra.paused} />
                </span>
              </span>
              <span className="flex items-center gap-1.5 text-2xs text-muted-foreground">
                <WhoCanAskIndicator whoCanAsk={extra.whoCanAsk} />
                <span className="min-w-0 flex-1 truncate">
                  {pick(bot.role)}
                </span>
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
                    aria-label={`${t('nav.newChat')} @${bot.id}`}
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
                    aria-label={`${t('panel.tabInfo')} @${bot.id}`}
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
                aria-label={`@${bot.id}`}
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

      {/* 7-action Bot Context Menu */}
      <ContextMenuContent className="w-48">
        <ContextMenuItem onSelect={onOpenSettings}>
          <Settings />
          {t('bot.settingsMenu')}
        </ContextMenuItem>
        <ContextMenuItem onSelect={onTogglePause}>
          {extra.paused ? <Play /> : <Pause />}
          {t(extra.paused ? 'bot.resume' : 'bot.pause')}
        </ContextMenuItem>
        <ContextMenuCheckboxItem checked={bot.mute} onSelect={onToggleMute}>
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
        <ContextMenuItem onSelect={onToggleUnread}>
          {extra.unread ? <CheckCircle2 /> : <CircleDot />}
          {t(extra.unread ? 'bot.markRead' : 'bot.markUnread')}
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
