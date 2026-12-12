import {
  BellOff,
  ChevronRight,
  Copy,
  FolderInput,
  MessageSquarePlus,
  MoreHorizontal,
  Pause,
  Pin,
  PinOff,
  Play,
  Plus,
  RotateCcw,
  Settings,
  Trash2,
} from 'lucide-react';
import { memo, useState, type KeyboardEvent, type PointerEvent } from 'react';
import { toast } from 'sonner';

import type { BotAttentionSummary } from '../model/sidebar-state';
import { botDisplayName } from '../model/workbench-sessions';

import { BotAvatar } from '@/components/bot-avatar';
import { UnreadCount } from '@/components/status';
import { RelativeTime } from '@/components/time';
import {
  ContextMenu,
  ContextMenuCheckboxItem,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuSub,
  ContextMenuSubContent,
  ContextMenuSubTrigger,
  ContextMenuTrigger,
} from '@/components/ui/context-menu';
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot } from '@/lib/api';
import { copyText } from '@/lib/clipboard';
import type { TeamFolder } from '@/store/prefs';
import { normalizeBotNameKey } from '@/utils/bot-name';
import { cn } from '@/utils/cn';

export interface BotRowProps {
  bot: Bot;
  current: boolean;
  childCount: number;
  expanded: boolean;
  pinned: boolean;
  dndEnabled?: boolean;
  attention: BotAttentionSummary;
  folders: readonly TeamFolder[];
  currentFolderId?: string | null;
  /** 是否处于 TeamFolder 竖线缩进容器内（取消左侧多余 ml-1.5）。 */
  inFolder?: boolean;
  now?: number;
  /** Manual 排序模式下允许原生 Pointer Events 拖拽与 ⌥↑/⌥↓ 移位。 */
  manualSortable?: boolean;
  isDragging?: boolean;
  dropIndicator?: 'before' | 'after' | null;
  onDragPointerDown?: (event: PointerEvent<HTMLDivElement>) => void;
  onMoveByKeyboard?: (delta: -1 | 1) => void;
  onToggle: () => void;
  onOpenHome: () => void;
  onNewChat: () => void;
  onStartFreshHomeChat: () => void;
  onTogglePin: () => void;
  onMoveToFolder: (folderId: string | null) => void;
  onOpenSettings: () => void;
  onTogglePause: () => void;
  onToggleMute: () => void;
  onDeleteBot: () => void;
}

/**
 * C11：紧凑 44px Bot 行（纯 Bot-First，去 WhoCanAsk 锁图标，32px 头像 + 同心 2px 镂空角标）。
 * Hover 露出 1 步直达 `+`（New Side Chat）与同源 `⋯` 菜单（含 Start Fresh Home Chat）。
 */
export const BotRow = memo(function BotRow({
  bot,
  current,
  childCount,
  expanded,
  pinned,
  dndEnabled = false,
  attention,
  folders,
  currentFolderId = null,
  inFolder = false,
  now,
  manualSortable = false,
  isDragging = false,
  dropIndicator = null,
  onDragPointerDown,
  onMoveByKeyboard,
  onToggle,
  onOpenHome,
  onNewChat,
  onStartFreshHomeChat,
  onTogglePin,
  onMoveToFolder,
  onOpenSettings,
  onTogglePause,
  onToggleMute,
  onDeleteBot,
}: BotRowProps) {
  const { t } = useI18n();
  const [menuOpen, setMenuOpen] = useState(false);

  const hasChildren = childCount > 0;
  const isDimmed = !bot.enabled || bot.paused;
  const hasUnmutedUnread = !bot.muted && attention.unreadCount > 0;
  const displayName = botDisplayName(bot);
  const botPath = `~/.ello/bots/${bot.id}`;
  const botNameKeys = new Set(
    [displayName, bot.name]
      .map((value) => normalizeBotNameKey(value))
      .filter(Boolean),
  );
  const isDuplicateBotNameText = (
    value: string | null | undefined,
  ): boolean => {
    const trimmed = value?.trim() ?? '';
    if (!trimmed) return true;
    return botNameKeys.has(normalizeBotNameKey(trimmed));
  };
  const fallbackSubtitle = isDuplicateBotNameText(bot.role)
    ? ''
    : bot.role.trim();
  const previewSubtitle = isDuplicateBotNameText(attention.latestPreview)
    ? ''
    : (attention.latestPreview?.trim() ?? '');
  const secondarySubtitle = previewSubtitle || fallbackSubtitle;

  const handleKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (!manualSortable || !onMoveByKeyboard || !event.altKey) return;
    if (event.key === 'ArrowUp') {
      event.preventDefault();
      onMoveByKeyboard(-1);
    } else if (event.key === 'ArrowDown') {
      event.preventDefault();
      onMoveByKeyboard(1);
    }
  };

  const renderMenuItems = (variant: 'dropdown' | 'context') => {
    const Item = variant === 'dropdown' ? DropdownMenuItem : ContextMenuItem;
    const CheckboxItem =
      variant === 'dropdown'
        ? DropdownMenuCheckboxItem
        : ContextMenuCheckboxItem;
    const Sep =
      variant === 'dropdown' ? DropdownMenuSeparator : ContextMenuSeparator;
    const Sub = variant === 'dropdown' ? DropdownMenuSub : ContextMenuSub;
    const SubTrigger =
      variant === 'dropdown' ? DropdownMenuSubTrigger : ContextMenuSubTrigger;
    const SubContent =
      variant === 'dropdown' ? DropdownMenuSubContent : ContextMenuSubContent;

    return (
      <>
        <Item onSelect={onNewChat}>
          <MessageSquarePlus />
          {t('bot.newSideChat')}
        </Item>
        <Item onSelect={onStartFreshHomeChat}>
          <RotateCcw />
          {t('bot.startFreshHome')}
        </Item>
        <Sep />
        <Item onSelect={onTogglePin}>
          {pinned ? <PinOff /> : <Pin />}
          {t(pinned ? 'bot.unpin' : 'bot.pin')}
        </Item>
        <Sub>
          <SubTrigger className="gap-2">
            <FolderInput />
            {t('bot.moveToFolder')}
          </SubTrigger>
          <SubContent className="w-44">
            {folders.length === 0 ? (
              <div className="px-2 py-1.5 text-xs text-muted-foreground">
                {t('bot.noFolders')}
              </div>
            ) : (
              folders.map((folder) => {
                const inFolder = folder.botIds.includes(bot.id);
                return (
                  <CheckboxItem
                    key={folder.id}
                    checked={inFolder}
                    onSelect={() => {
                      onMoveToFolder(inFolder ? null : folder.id);
                    }}
                  >
                    <span className="truncate">{folder.name}</span>
                  </CheckboxItem>
                );
              })
            )}
            {currentFolderId ? (
              <>
                <Sep />
                <Item
                  onSelect={() => {
                    onMoveToFolder(null);
                  }}
                >
                  {t('bot.removeFromFolder')}
                </Item>
              </>
            ) : null}
          </SubContent>
        </Sub>
        <Sep />
        <CheckboxItem checked={bot.muted} onSelect={onToggleMute}>
          {t('bot.muteNotif')}
        </CheckboxItem>
        <Item onSelect={onTogglePause}>
          {bot.paused ? <Play /> : <Pause />}
          {t(bot.paused ? 'bot.resume' : 'bot.pause')}
        </Item>
        <Item onSelect={onOpenSettings}>
          <Settings />
          {t('bot.settingsMenu')}
        </Item>
        <Item
          onSelect={() => {
            void copyText(botPath);
            toast(t('bot.pathCopied'));
          }}
        >
          <Copy />
          {t('bot.copyPath')}
        </Item>
        <Sep />
        <Item variant="destructive" onSelect={onDeleteBot}>
          <Trash2 />
          {t('bot.deleteDots')}
        </Item>
      </>
    );
  };

  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>
        <div
          data-bot-id={bot.id}
          data-bot-name={bot.name}
          data-slot="bot-row"
          onPointerDown={manualSortable ? onDragPointerDown : undefined}
          onKeyDown={handleKeyDown}
          className={cn(
            'group/bot relative flex items-center transition-colors duration-[120ms]',
            inFolder
              ? 'h-[38px] gap-[7px] rounded-[6px] px-[5px]'
              : 'h-[44px] gap-1 rounded-[7px] pr-[6px] pl-[2px]',
            current
              ? 'bg-accent text-foreground'
              : 'text-sidebar-foreground hover:bg-accent/60',
            isDragging && 'opacity-50',
            manualSortable && 'cursor-grab active:cursor-grabbing',
          )}
        >
          {/* Manual 拖拽水平落点引导线 */}
          {dropIndicator === 'before' ? (
            <span
              aria-hidden="true"
              className="pointer-events-none absolute inset-x-1 -top-[1px] z-10 h-[2px] rounded-full bg-foreground/60"
            />
          ) : null}
          {dropIndicator === 'after' ? (
            <span
              aria-hidden="true"
              className="pointer-events-none absolute inset-x-1 -bottom-[1px] z-10 h-[2px] rounded-full bg-foreground/60"
            />
          ) : null}

          {/* 顶层独立 Bot 与群聊行共享 10.0px 左侧箭头槽（无子项时保留 16px 占位使所有顶层 32px 头像共轴） */}
          {!inFolder ? (
            hasChildren ? (
              <button
                type="button"
                data-no-drag="true"
                aria-expanded={expanded}
                aria-label={displayName}
                onClick={onToggle}
                className="flex h-7 w-4 shrink-0 items-center justify-center rounded-[5px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                <ChevronRight
                  aria-hidden="true"
                  className={cn(
                    'size-3 transition-transform duration-150 ease-[var(--ease-out)] motion-reduce:transition-none',
                    expanded && 'rotate-90',
                  )}
                />
              </button>
            ) : (
              <span aria-hidden="true" className="w-4 shrink-0" />
            )
          ) : null}

          <button
            type="button"
            aria-current={current ? 'page' : undefined}
            onClick={onOpenHome}
            className={cn(
              'flex h-full min-w-0 flex-1 items-center rounded-[5px] text-left outline-none focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring',
              inFolder ? 'gap-[7px]' : 'gap-2',
            )}
          >
            <span className={cn('shrink-0', isDimmed && 'opacity-60')}>
              <BotAvatar
                botId={bot.id}
                icon={bot.icon}
                color={bot.color}
                avatar={bot.avatar_ref}
                name={displayName}
                size="md"
                className={inFolder ? 'size-[26px] rounded-[7px]' : undefined}
                status={attention.avatarStatus}
                dnd={dndEnabled}
              />
            </span>
            <span className="flex min-w-0 flex-1 flex-col justify-center">
              <span className="flex items-center gap-1.5">
                <span
                  className={cn(
                    'min-w-0 flex-1 truncate leading-[1.3]',
                    inFolder ? 'text-[12.5px]' : 'text-[13px]',
                    isDimmed || bot.muted
                      ? 'font-medium text-muted-foreground'
                      : hasUnmutedUnread
                        ? 'font-semibold text-foreground'
                        : 'font-medium text-foreground',
                  )}
                >
                  {displayName}
                </span>
                {/* 常态右侧区：短相对时间 + 未读微数字 / 静音图标（零实心圆点） */}
                <span
                  className={cn(
                    'flex shrink-0 items-center gap-1.5',
                    menuOpen
                      ? 'hidden'
                      : 'group-focus-within/bot:hidden group-hover/bot:hidden',
                  )}
                >
                  {attention.unreadCount > 0 ? (
                    <UnreadCount
                      count={attention.unreadCount}
                      muted={bot.muted}
                      dnd={dndEnabled}
                    />
                  ) : bot.muted ? (
                    <BellOff
                      aria-label={t('bot.muteNotif')}
                      className="size-3 text-muted-foreground/70"
                    />
                  ) : null}
                  {attention.lastActiveAt ? (
                    <RelativeTime
                      value={attention.lastActiveAt}
                      now={now}
                      className="text-[11px] text-muted-foreground tabular-nums"
                    />
                  ) : null}
                </span>
              </span>

              {/* 第 2 行：Needs you 优先暖琥珀副文案，否则去重后的最新摘要或角色简介（绝不重复印出 Bot 名） */}
              {(attention.needsYouCount > 0 || secondarySubtitle) && (
                <span
                  className={cn(
                    'truncate leading-[1.3]',
                    inFolder ? 'text-[11px]' : 'text-[11.5px]',
                    attention.needsYouCount > 0
                      ? 'font-medium text-[var(--warning)]'
                      : 'text-muted-foreground',
                  )}
                >
                  {attention.needsYouCount > 0
                    ? t('bot.needsYouCount', {
                        count: String(attention.needsYouCount),
                      })
                    : secondarySubtitle}
                </span>
              )}
            </span>
          </button>

          {/* 右侧轻操作区 + 组内折叠箭头（data-no-drag 排除拖拽触发，静息态 hidden 占宽 0px） */}
          <div
            data-no-drag="true"
            className="flex shrink-0 items-center gap-0.5"
          >
            <div
              className={cn(
                'items-center gap-0.5',
                menuOpen
                  ? 'flex'
                  : 'hidden group-focus-within/bot:flex group-hover/bot:flex [@media(pointer:coarse)]:flex',
              )}
            >
              <Tooltip>
                <TooltipTrigger asChild>
                  <button
                    type="button"
                    aria-label={`${t('bot.newSideChat')} ${displayName}`}
                    onClick={onNewChat}
                    className="flex size-6 items-center justify-center rounded-[6px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <Plus aria-hidden="true" className="size-3.5" />
                  </button>
                </TooltipTrigger>
                <TooltipContent>{t('bot.newSideChat')}</TooltipContent>
              </Tooltip>

              <DropdownMenu open={menuOpen} onOpenChange={setMenuOpen}>
                <DropdownMenuTrigger asChild>
                  <button
                    type="button"
                    aria-label={`${t('bot.moreActions')} ${displayName}`}
                    className="flex size-6 items-center justify-center rounded-[6px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <MoreHorizontal aria-hidden="true" className="size-3.5" />
                  </button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" className="w-52">
                  {renderMenuItems('dropdown')}
                </DropdownMenuContent>
              </DropdownMenu>
            </div>

            {inFolder && hasChildren ? (
              <button
                type="button"
                aria-expanded={expanded}
                aria-label={displayName}
                onClick={onToggle}
                className="flex size-4 shrink-0 items-center justify-center rounded-[4px] text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                <ChevronRight
                  aria-hidden="true"
                  className={cn(
                    'size-3 transition-transform duration-150 ease-[var(--ease-out)] motion-reduce:transition-none',
                    expanded && 'rotate-90',
                  )}
                />
              </button>
            ) : null}
          </div>
        </div>
      </ContextMenuTrigger>

      <ContextMenuContent className="w-52">
        {renderMenuItems('context')}
      </ContextMenuContent>
    </ContextMenu>
  );
});
