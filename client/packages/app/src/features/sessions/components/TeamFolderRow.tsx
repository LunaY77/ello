import {
  Bell,
  BellOff,
  ChevronRight,
  Folder,
  MoreHorizontal,
  Pencil,
  Plus,
  Trash2,
  Users,
} from 'lucide-react';
import { memo, useState } from 'react';

import type { FolderRollup } from '../model/sidebar-state';

import { InlineEdit } from '@/components/inline-edit';
import { NeedsYouBadge, UnreadCount } from '@/components/status';
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from '@/components/ui/context-menu';
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot } from '@/lib/api';
import type { TeamFolder } from '@/store/prefs';
import { cn } from '@/utils/cn';

export interface TeamFolderRowProps {
  folder: TeamFolder;
  expanded: boolean;
  muted: boolean;
  rollup: FolderRollup;
  allBots: readonly Bot[];
  onToggleExpand: () => void;
  onRename: (nextName: string) => void;
  onToggleMember: (botId: string) => void;
  onToggleMuteFolder: () => void;
  onDissolve: () => void;
}

/**
 * C10：本地 TeamFolder 折叠分组头（Linear 静默分组风格，与 BE-Wave 3 MultiBotRoom 视觉互斥）。
 * 折叠态严格按 Needs you > 未静音未读 > 静音 优先级冒泡，严禁简单混加求和。
 */
export const TeamFolderRow = memo(function TeamFolderRow({
  folder,
  expanded,
  muted,
  rollup,
  allBots,
  onToggleExpand,
  onRename,
  onToggleMember,
  onToggleMuteFolder,
  onDissolve,
}: TeamFolderRowProps) {
  const { t } = useI18n();
  const [renaming, setRenaming] = useState(false);
  const [addMenuOpen, setAddMenuOpen] = useState(false);
  const [moreMenuOpen, setMoreMenuOpen] = useState(false);

  const menuOpen = addMenuOpen || moreMenuOpen;

  if (renaming) {
    return (
      <div className="mx-1.5 flex h-7 items-center px-2">
        <InlineEdit
          label={t('folder.rename')}
          className="h-6 text-[12px]"
          initial={folder.name}
          onDone={(value) => {
            setRenaming(false);
            if (
              value !== null &&
              value.trim() &&
              value.trim() !== folder.name
            ) {
              onRename(value.trim());
            }
          }}
        />
      </div>
    );
  }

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
        <Item
          onSelect={() => {
            setAddMenuOpen(true);
          }}
        >
          <Users />
          {t('folder.manageMembers')}
        </Item>
        <Item onSelect={onToggleMuteFolder}>
          {muted ? <Bell /> : <BellOff />}
          {t(muted ? 'folder.unmuteAll' : 'folder.muteAll')}
        </Item>
        <Sep />
        <Item variant="destructive" onSelect={onDissolve}>
          <Trash2 />
          {t('folder.dissolve')}
        </Item>
      </>
    );
  };

  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>
        <div
          data-folder-id={folder.id}
          data-slot="team-folder-row"
          className="group/folder relative mx-1.5 flex h-7 items-center gap-1.5 rounded-[6px] px-2 text-[12px] font-medium text-muted-foreground transition-colors duration-150 hover:bg-accent/60 hover:text-foreground"
        >
          <button
            type="button"
            aria-expanded={expanded}
            onClick={onToggleExpand}
            className="flex h-full min-w-0 flex-1 items-center gap-1.5 rounded-[4px] text-left outline-none focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring"
          >
            <ChevronRight
              aria-hidden="true"
              className={cn(
                'size-3.5 shrink-0 transition-transform duration-150 ease-[var(--ease-out)] motion-reduce:transition-none',
                expanded && 'rotate-90',
              )}
            />
            <Folder
              aria-hidden="true"
              className="size-3.5 shrink-0 text-muted-foreground/75"
            />
            <span className="min-w-0 flex-1 truncate">{folder.name}</span>
          </button>

          {/* 折叠态优先级冒泡聚合（菜单未打开且非 hover 时显示） */}
          {!expanded ? (
            <div
              className={cn(
                'flex shrink-0 items-center gap-1',
                menuOpen
                  ? 'hidden'
                  : 'group-focus-within/folder:hidden group-hover/folder:hidden',
              )}
            >
              {rollup.kind === 'needs_you' ? (
                <NeedsYouBadge count={rollup.count} />
              ) : rollup.kind === 'unread' ? (
                <UnreadCount count={rollup.count} dnd={rollup.quiet} />
              ) : rollup.kind === 'muted' ? (
                <span className="inline-flex items-center gap-1 text-[11px] text-muted-foreground tabular-nums">
                  <BellOff
                    aria-label={t('folder.muteAll')}
                    className="size-3 shrink-0"
                  />
                  {rollup.count > 0 ? (
                    <span>{rollup.count > 99 ? '99+' : rollup.count}</span>
                  ) : null}
                </span>
              ) : rollup.count > 0 ? (
                <span className="text-[11px] text-muted-foreground tabular-nums">
                  {rollup.count}
                </span>
              ) : null}
            </div>
          ) : muted ? (
            <BellOff
              aria-label={t('folder.muteAll')}
              className={cn(
                'size-3 shrink-0 text-muted-foreground/65',
                menuOpen
                  ? 'hidden'
                  : 'group-focus-within/folder:hidden group-hover/folder:hidden',
              )}
            />
          ) : null}

          {/* Hover / focus-within / 菜单打开时露出操作钮 */}
          <div
            className={cn(
              'flex shrink-0 items-center gap-0.5 transition-opacity duration-100',
              menuOpen
                ? 'opacity-100'
                : 'opacity-0 group-focus-within/folder:opacity-100 group-hover/folder:opacity-100',
            )}
          >
            <DropdownMenu open={addMenuOpen} onOpenChange={setAddMenuOpen}>
              <DropdownMenuTrigger asChild>
                <button
                  type="button"
                  aria-label={`${t('folder.addBot')} ${folder.name}`}
                  className="flex size-5 items-center justify-center rounded-[5px] text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <Plus aria-hidden="true" className="size-3.5" />
                </button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-48">
                <DropdownMenuLabel>
                  {t('folder.manageMembers')}
                </DropdownMenuLabel>
                <DropdownMenuSeparator />
                {allBots.length === 0 ? (
                  <div className="px-2 py-1.5 text-xs text-muted-foreground">
                    {t('folder.emptyBots')}
                  </div>
                ) : (
                  allBots.map((bot) => (
                    <DropdownMenuCheckboxItem
                      key={bot.id}
                      checked={folder.botIds.includes(bot.id)}
                      onSelect={(event) => {
                        event.preventDefault();
                        onToggleMember(bot.id);
                      }}
                    >
                      <span className="truncate font-mono text-xs">
                        @{bot.handle}
                      </span>
                    </DropdownMenuCheckboxItem>
                  ))
                )}
              </DropdownMenuContent>
            </DropdownMenu>

            <DropdownMenu open={moreMenuOpen} onOpenChange={setMoreMenuOpen}>
              <DropdownMenuTrigger asChild>
                <button
                  type="button"
                  aria-label={`${t('bot.moreActions')} ${folder.name}`}
                  className="flex size-5 items-center justify-center rounded-[5px] text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <MoreHorizontal aria-hidden="true" className="size-3.5" />
                </button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-44">
                {renderMenuItems('dropdown')}
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </div>
      </ContextMenuTrigger>

      <ContextMenuContent className="w-44">
        {renderMenuItems('context')}
      </ContextMenuContent>
    </ContextMenu>
  );
});
