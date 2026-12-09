import {
  Bell,
  BellOff,
  ChevronRight,
  MoreHorizontal,
  Pencil,
  Trash2,
  Users,
} from 'lucide-react';
import { memo, useState } from 'react';

import type { GroupRoomPreview } from '../model/bot-groups';
import type { FolderRollup } from '../model/sidebar-state';

import { BotGroupFaces } from './BotGroupFaces';

import { InlineEdit } from '@/components/inline-edit';
import { RelativeTime } from '@/components/time';
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from '@/components/ui/context-menu';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot } from '@/lib/api';
import type { TeamFolder } from '@/store/prefs';
import { cn } from '@/utils/cn';

export interface BotGroupRowProps {
  group: Pick<TeamFolder, 'id' | 'name'>;
  members: readonly Bot[];
  expanded: boolean;
  current: boolean;
  muted: boolean;
  unread: boolean;
  rollup: FolderRollup;
  preview: GroupRoomPreview | null;
  now?: number;
  onOpenGroup: () => void;
  onToggleExpand: () => void;
  onRename: (name: string) => void;
  onManageMembers: () => void;
  onToggleUnread: () => void;
  onToggleMute: () => void;
  onDeleteGroup: () => void;
}

/**
 * R3.5.1–R3.5.4 方案 A「可折叠群聊容器」顶层行：
 * - 双热区零嵌套按钮（axe-core 0 违规）：底层 `absolute inset-0` button 进入群聊房间，前景最左独立 `aria-expanded` button 展收成员；
 * - 左侧 `pl-[2px]` + `w-4` 箭头槽中心精确落于 `10.0px`，与下方 `ml-[9.5px] border-l` 竖线呈 0.0px 对齐；
 * - 叠放圆形头像 `BotGroupFaces`（32×32px），1/2/3 人无 `+N`，>= 4 人显前 2 头像 + `+N`；
 * - 右键 / hover `⋯` 菜单严格对齐 Orca 5 项（Rename / Manage members… / Mark Unread / Mute Notifications / Delete group…）。
 */
export const BotGroupRow = memo(function BotGroupRow({
  group,
  members,
  expanded,
  current,
  muted,
  unread,
  rollup,
  preview,
  now,
  onOpenGroup,
  onToggleExpand,
  onRename,
  onManageMembers,
  onToggleUnread,
  onToggleMute,
  onDeleteGroup,
}: BotGroupRowProps) {
  const { t } = useI18n();
  const [renaming, setRenaming] = useState(false);
  const [menuOpen, setMenuOpen] = useState(false);

  const hasCollapsedNeedsYou = !expanded && rollup.kind === 'needs_you';
  const showUnreadDot =
    !muted && (unread || (!expanded && rollup.kind === 'unread'));
  const hasBoldName =
    !muted && (unread || (!expanded && rollup.kind === 'unread'));

  const subtitleText = hasCollapsedNeedsYou
    ? t('bot.needsYouCount', { count: String(rollup.count) })
    : preview
      ? `${preview.senderName}: ${preview.content}`
      : t('group.memberCount', { count: String(members.length) });

  const renderMenuItems = (variant: 'dropdown' | 'context') => {
    const Item = variant === 'dropdown' ? DropdownMenuItem : ContextMenuItem;
    const Sep =
      variant === 'dropdown' ? DropdownMenuSeparator : ContextMenuSeparator;

    return (
      <>
        <Item
          onSelect={() => {
            setRenaming(true);
          }}
        >
          <Pencil />
          {t('folder.rename')}
        </Item>
        <Item onSelect={onManageMembers}>
          <Users />
          {t('group.manageMembersMenu')}
        </Item>
        <Item onSelect={onToggleUnread}>
          <Bell />
          {t(unread ? 'group.markRead' : 'group.markUnread')}
        </Item>
        <Item onSelect={onToggleMute}>
          <BellOff />
          {t(muted ? 'group.unmuteNotifications' : 'group.muteNotifications')}
        </Item>
        <Sep />
        <Item variant="destructive" onSelect={onDeleteGroup}>
          <Trash2 />
          {t('group.deleteMenu')}
        </Item>
      </>
    );
  };

  if (renaming) {
    return (
      <div
        data-slot="bot-group-row"
        data-group-id={group.id}
        className="flex h-[44px] items-center gap-1 rounded-[7px] pr-[6px] pl-[2px]"
      >
        <span aria-hidden="true" className="w-4 shrink-0" />
        <BotGroupFaces members={members} size={32} ringBg="sidebar" />
        <div className="min-w-0 flex-1 pl-1">
          <InlineEdit
            label={t('folder.rename')}
            className="h-6 text-[13px]"
            initial={group.name}
            onDone={(value) => {
              setRenaming(false);
              if (
                value !== null &&
                value.trim() &&
                value.trim() !== group.name
              ) {
                onRename(value.trim());
              }
            }}
          />
        </div>
      </div>
    );
  }

  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>
        <div
          data-slot="bot-group-row"
          data-group-id={group.id}
          className={cn(
            'group/group relative flex h-[44px] items-center gap-1 rounded-[7px] pr-[6px] pl-[2px] transition-colors duration-[120ms]',
            current
              ? 'bg-accent text-foreground'
              : 'text-sidebar-foreground hover:bg-accent/60',
          )}
        >
          {/* 热区 1：底层全行按钮，进入群聊房间（零嵌套按钮） */}
          <button
            type="button"
            data-slot="bot-group-open-btn"
            aria-current={current ? 'page' : undefined}
            aria-label={t('group.openRoomLabel', { name: group.name })}
            onClick={onOpenGroup}
            className="absolute inset-0 z-[1] rounded-[7px] outline-none focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring"
          />

          {/* 前景层：独立展开箭头 + 叠放头像 + 双行信息 */}
          <div className="pointer-events-none relative z-[2] flex min-w-0 flex-1 items-center gap-1">
            {/* 热区 2：左侧独立展开/收起按钮（中心精确在 2px + 8px = 10.0px） */}
            <button
              type="button"
              data-slot="bot-group-toggle-btn"
              aria-expanded={expanded}
              aria-label={t('group.toggleMembersLabel', { name: group.name })}
              onClick={onToggleExpand}
              className="pointer-events-auto relative z-[3] flex h-7 w-4 shrink-0 items-center justify-center rounded-[5px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <ChevronRight
                aria-hidden="true"
                className={cn(
                  'size-3 transition-transform duration-150 ease-[var(--ease-out)] motion-reduce:transition-none',
                  expanded && 'rotate-90',
                )}
              />
            </button>

            <div className="flex min-w-0 flex-1 items-center gap-2">
              <BotGroupFaces
                members={members}
                size={32}
                ringBg={current ? 'accent' : 'sidebar'}
              />

              <div className="flex min-w-0 flex-1 flex-col justify-center gap-[1px]">
                <div className="flex items-center gap-1.5">
                  <span
                    className={cn(
                      'min-w-0 flex-1 truncate text-[13px] leading-[1.25]',
                      muted
                        ? 'font-medium text-muted-foreground'
                        : hasBoldName
                          ? 'font-semibold text-foreground'
                          : 'font-medium text-foreground',
                    )}
                  >
                    {group.name}
                  </span>

                  {/* 静息态右侧元信息：折叠 Needs you 微标 / 未读点 / 静音标 / 相对时间 */}
                  <span
                    className={cn(
                      'flex shrink-0 items-center gap-1',
                      menuOpen
                        ? 'hidden'
                        : 'group-focus-within/group:hidden group-hover/group:hidden [@media(pointer:coarse)]:hidden',
                    )}
                  >
                    {hasCollapsedNeedsYou ? (
                      <span
                        data-slot="group-needs-you-badge"
                        className="inline-flex h-4 items-center rounded-[4px] bg-[var(--warning-surface)] px-1 text-[10.5px] font-semibold text-[var(--warning)] tabular-nums"
                      >
                        {rollup.count > 99 ? '99+' : rollup.count}
                      </span>
                    ) : null}
                    {showUnreadDot ? (
                      <span
                        aria-hidden="true"
                        data-slot="group-unread-dot"
                        className="size-[5px] shrink-0 rounded-full bg-foreground/75"
                      />
                    ) : null}
                    {muted ? (
                      <BellOff
                        aria-label={t('group.muteNotifications')}
                        className="size-3 text-muted-foreground/75"
                      />
                    ) : null}
                    {preview?.createdAt ? (
                      <RelativeTime
                        value={preview.createdAt}
                        now={now}
                        className="text-[11px] text-muted-foreground tabular-nums"
                      />
                    ) : null}
                  </span>
                </div>

                <span
                  className={cn(
                    'truncate text-[11.5px] leading-[1.25]',
                    hasCollapsedNeedsYou
                      ? 'font-medium text-[var(--warning)]'
                      : 'text-muted-foreground',
                  )}
                >
                  {subtitleText}
                </span>
              </div>
            </div>
          </div>

          {/* 热区 3：hover / focus / 菜单打开时在右侧露出 ⋯ 按钮（静息态占宽 0px） */}
          <div
            className={cn(
              'pointer-events-auto relative z-[4] shrink-0 items-center',
              menuOpen
                ? 'flex'
                : 'hidden group-focus-within/group:flex group-hover/group:flex [@media(pointer:coarse)]:flex',
            )}
          >
            <DropdownMenu open={menuOpen} onOpenChange={setMenuOpen}>
              <DropdownMenuTrigger asChild>
                <button
                  type="button"
                  aria-label={`${t('bot.moreActions')} ${group.name}`}
                  className="flex size-6 items-center justify-center rounded-[6px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <MoreHorizontal aria-hidden="true" className="size-3.5" />
                </button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-48">
                {renderMenuItems('dropdown')}
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </div>
      </ContextMenuTrigger>

      <ContextMenuContent className="w-48">
        {renderMenuItems('context')}
      </ContextMenuContent>
    </ContextMenu>
  );
});
