import {
  BellOff,
  Check,
  CheckCheck,
  ChevronRight,
  Copy,
  Folder,
  FolderInput,
  FolderOutput,
  FolderPlus,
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
import type { Bot, BotFolderView } from '@/lib/api';
import { copyText } from '@/lib/clipboard';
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
  folders: readonly BotFolderView[];
  currentFolderId?: string | null;
  /** 是否处于 BotFolderRow 竖线缩进容器内。 */
  inFolder?: boolean;
  now?: number;
  /** Manual 排序模式下允许 ⌥↑/⌥↓ 键盘移位与同级精准排序。 */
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
  onNewFolderAndMove?: () => void;
  onOpenSettings: () => void;
  onMarkAllRead?: () => void;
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
  onNewFolderAndMove,
  onOpenSettings,
  onMarkAllRead,
  onTogglePause,
  onToggleMute,
  onDeleteBot,
}: BotRowProps) {
  const { locale, t } = useI18n();
  const [menuOpen, setMenuOpen] = useState(false);

  const hasChildren = childCount > 0;
  const effectiveFolderId = currentFolderId ?? bot.folder_id ?? null;
  const isPaused = !bot.enabled || bot.paused;
  const isDimmed = isPaused;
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
          <SubContent className="max-w-[224px] min-w-[184px]">
            {folders.map((folder) => {
              const isCurrent = effectiveFolderId === folder.id;
              return (
                <Item
                  key={folder.id}
                  data-testid={`bot-move-to-folder-${folder.id}`}
                  onSelect={() => {
                    if (!isCurrent) {
                      onMoveToFolder(folder.id);
                    }
                  }}
                >
                  <Folder aria-hidden="true" />
                  <span className="min-w-0 flex-1 truncate">{folder.name}</span>
                  {isCurrent ? (
                    <Check
                      aria-hidden="true"
                      className="size-3.5 shrink-0 text-foreground"
                    />
                  ) : null}
                </Item>
              );
            })}
            {effectiveFolderId ? (
              <>
                {folders.length > 0 ? <Sep /> : null}
                <Item
                  data-testid="bot-remove-from-folder"
                  onSelect={() => {
                    onMoveToFolder(null);
                  }}
                >
                  <FolderOutput aria-hidden="true" />
                  {t('bot.removeFromFolder')}
                </Item>
              </>
            ) : null}
            {onNewFolderAndMove ? (
              <>
                {folders.length > 0 || effectiveFolderId ? <Sep /> : null}
                <Item
                  data-testid="bot-new-folder-and-move"
                  onSelect={() => {
                    onNewFolderAndMove();
                  }}
                >
                  <FolderPlus aria-hidden="true" />
                  {t('bot.newFolderAndMove')}
                </Item>
              </>
            ) : null}
          </SubContent>
        </Sub>
        <Sep />
        {onMarkAllRead ? (
          <Item
            disabled={attention.unreadCount === 0}
            data-testid={`bot-menu-mark-read-${bot.id}`}
            onSelect={() => {
              if (attention.unreadCount > 0) {
                onMarkAllRead();
              }
            }}
          >
            <CheckCheck aria-hidden="true" />
            {t('bot.markRead')}
          </Item>
        ) : null}
        <CheckboxItem checked={bot.muted} onSelect={onToggleMute}>
          {t('bot.muteNotif')}
        </CheckboxItem>
        <Item onSelect={onTogglePause}>
          {isPaused ? <Play /> : <Pause />}
          {t(isPaused ? 'bot.resume' : 'bot.pause')}
        </Item>
        <Item onSelect={onOpenSettings}>
          <Settings />
          {t('bot.settingsMenu')}
        </Item>
        <Item
          onSelect={() => {
            void copyText(botPath, locale);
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
          onPointerDown={onDragPointerDown}
          onKeyDown={handleKeyDown}
          className={cn(
            /* Owner 覆盖裁决 ②：列表行选中态切换采用 180ms ease 柔和渐变 */
            'group/bot relative flex items-center transition-[background-color,border-color,color] duration-[180ms] ease-[var(--ease-row)]',
            inFolder
              ? 'h-[38px] gap-[7px] rounded-[6px] px-[5px]'
              : 'h-[44px] gap-1 rounded-[7px] pr-[6px] pl-[2px]',
            current
              ? 'bg-accent text-foreground'
              : 'text-sidebar-foreground pointer-hover:hover:bg-accent/60',
            isDragging && 'opacity-40',
            manualSortable && 'cursor-grab active:cursor-grabbing',
          )}
        >
          {/* 拖拽水平落点引导线（带左侧 6px 锚点圆） */}
          {dropIndicator === 'before' ? (
            <span
              aria-hidden="true"
              className="pointer-events-none absolute inset-x-1.5 -top-[1px] z-20 h-[2px] rounded-full bg-foreground/75 before:absolute before:-top-[2px] before:-left-[2px] before:size-[6px] before:rounded-full before:bg-foreground before:content-['']"
            />
          ) : null}
          {dropIndicator === 'after' ? (
            <span
              aria-hidden="true"
              className="pointer-events-none absolute inset-x-1.5 -bottom-[1px] z-20 h-[2px] rounded-full bg-foreground/75 before:absolute before:-top-[2px] before:-left-[2px] before:size-[6px] before:rounded-full before:bg-foreground before:content-['']"
            />
          ) : null}

          {/* 顶层独立 Bot 与 BotFolderRow 共享 10.0px 左侧箭头槽（无子项时保留 16px 占位使所有顶层 32px 头像共轴） */}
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
                  data-testid={
                    attention.needsYouCount > 0
                      ? 'bot-row-needs-you'
                      : undefined
                  }
                  title={
                    attention.needsYouCount > 0
                      ? (attention.pendingTitle ?? undefined)
                      : undefined
                  }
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
