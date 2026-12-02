import {
  Archive,
  ArchiveRestore,
  ArrowRightLeft,
  BellOff,
  CheckCircle2,
  CircleDot,
  Columns2,
  Copy,
  ExternalLink,
  GitPullRequest,
  Loader2,
  MoreHorizontal,
  PanelBottom,
  PanelRight,
  Pencil,
  Pin,
  PinOff,
  Trash2,
} from 'lucide-react';
import { memo, useCallback, useRef, useState } from 'react';
import { Link } from 'react-router';
import { toast } from 'sonner';

import { sessionDisplayTitle } from '../model/workbench-sessions';

import { BotAvatar } from '@/components/bot-avatar';
import { InlineEdit } from '@/components/inline-edit';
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
import { routeHref } from '@/config/paths';
import { useI18n } from '@/hooks/use-i18n';
import type {
  Session,
  SessionWorkbenchMeta,
  WorkbenchBot,
  WorkbenchProject,
} from '@/lib/api';
import { copyText } from '@/lib/clipboard';
import { describeError } from '@/lib/errors';
import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { cn } from '@/utils/cn';

const AUTO_COLLAPSE_PANEL_WIDTH = 1600;

export interface SessionRowProps {
  session: Session;
  meta?: SessionWorkbenchMeta | null;
  bot?: WorkbenchBot;
  project?: WorkbenchProject;
  /** `bot` 视图在尾部展示项目标签；`project` 视图在头部展示负责 Bot 头像。 */
  context?: 'bot' | 'project';
  current: boolean;
  now?: number;
  onRename: (id: string, title: string) => Promise<void>;
  onUpdateMeta: (
    id: string,
    patch: Partial<SessionWorkbenchMeta>,
  ) => Promise<void>;
  onDelete: (id: string) => Promise<void>;
  onHandToBot?: (session: Session, currentBotId: string | null) => void;
  onNavigate?: () => void;
}

/** 同步会话行：承载 9 项右键菜单与 `···` 菜单，以及 Bot / 项目双视图高亮同步。 */
export const SessionRow = memo(function SessionRow({
  session,
  meta,
  bot,
  project,
  context = 'project',
  current,
  now,
  onRename,
  onUpdateMeta,
  onDelete,
  onHandToBot,
  onNavigate,
}: SessionRowProps) {
  const { t } = useI18n();
  const [renaming, setRenaming] = useState(false);
  const linkRef = useRef<HTMLAnchorElement>(null);

  const title = sessionDisplayTitle(session, t('nav.newChat'));
  const pinned = Boolean(meta?.pinned);
  const unread = Boolean(meta?.unread);
  const muted = Boolean(meta?.muted);
  const archived = Boolean(meta?.archived);
  const running = session.running_run_id !== null;
  const branch = meta?.branch ?? 'master';
  const projectPath = project?.path ?? '~/code/ello';

  const handleMetaUpdate = useCallback(
    async (patch: Partial<SessionWorkbenchMeta>, onSuccess?: () => void) => {
      try {
        await onUpdateMeta(session.id, patch);
        onSuccess?.();
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [onUpdateMeta, session.id],
  );

  const handleTogglePin = useCallback(() => {
    void handleMetaUpdate({ pinned: !pinned });
  }, [handleMetaUpdate, pinned]);

  const handleToggleUnread = useCallback(() => {
    void handleMetaUpdate({ unread: !unread });
  }, [handleMetaUpdate, unread]);

  const handleToggleMute = useCallback(() => {
    const nextMuted = !muted;
    void handleMetaUpdate({ muted: nextMuted }, () => {
      toast(t(nextMuted ? 'session.mutedOn' : 'session.mutedOff'));
    });
  }, [handleMetaUpdate, muted, t]);

  const handleSplit = useCallback(
    (direction: 'right' | 'down') => {
      const ui = getUiState();
      if (
        ui.split?.sessionId === session.id &&
        ui.split.direction === direction
      ) {
        toast(t('session.alreadyOpen'));
        return;
      }
      if (
        direction === 'right' &&
        typeof window !== 'undefined' &&
        window.innerWidth < AUTO_COLLAPSE_PANEL_WIDTH
      ) {
        getPrefsState().setRightPanelOpen(false);
      }
      ui.setSplit({ sessionId: session.id, direction });
    },
    [session.id, t],
  );

  const handleToggleArchive = useCallback(() => {
    const nextArchived = !archived;
    void handleMetaUpdate({ archived: nextArchived }, () => {
      if (nextArchived) {
        toast(t('session.archived'), {
          action: {
            label: t('common.undo'),
            onClick: () => {
              void handleMetaUpdate({ archived: false });
            },
          },
        });
      } else {
        toast(t('session.unarchive'));
      }
    });
  }, [archived, handleMetaUpdate, t]);

  const handleDelete = useCallback(() => {
    void onDelete(session.id)
      .then(() => {
        toast(t('session.deleted'));
      })
      .catch((error: unknown) => {
        toast.error(describeError(error).text);
      });
  }, [onDelete, session.id, t]);

  const handleOpenIn = useCallback(
    (target: string) => {
      void copyText(projectPath);
      toast(t('session.openedIn', { target }));
    },
    [projectPath, t],
  );

  if (renaming) {
    return (
      <div className={cn('mx-2 py-0.5', context === 'bot' ? 'pl-5' : 'pl-2')}>
        <InlineEdit
          label={t('session.rename')}
          className="h-7 text-xs"
          initial={title}
          onDone={(value) => {
            setRenaming(false);
            if (value !== null && value !== title) {
              void onRename(session.id, value)
                .then(() => {
                  toast(t('session.renamed'));
                })
                .catch((error: unknown) => {
                  toast.error(describeError(error).text);
                })
                .finally(() => {
                  requestAnimationFrame(() => linkRef.current?.focus());
                });
            } else {
              requestAnimationFrame(() => linkRef.current?.focus());
            }
          }}
        />
      </div>
    );
  }

  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>
        <div
          className={cn(
            'group/row relative mx-1.5 flex h-8 items-center rounded-md transition-colors duration-[120ms]',
            current
              ? 'bg-sidebar-accent font-medium text-sidebar-accent-foreground'
              : 'text-sidebar-foreground hover:bg-sidebar-accent/70',
            archived && 'opacity-60',
          )}
        >
          <Link
            ref={linkRef}
            to={routeHref(session.id)}
            aria-current={current ? 'page' : undefined}
            onClick={() => onNavigate?.()}
            className={cn(
              'flex h-full min-w-0 flex-1 items-center gap-1.5 rounded-md pr-1.5 text-sm outline-none focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring',
              context === 'bot' ? 'pl-6' : 'pl-2.5',
            )}
          >
            {context === 'project' && bot && (
              <span title={`@${bot.id}`} className="inline-flex shrink-0">
                <BotAvatar
                  icon={bot.icon}
                  color={bot.color}
                  avatar={bot.avatar}
                  size="xs"
                />
              </span>
            )}
            <span className="min-w-0 flex-1 truncate" title={title}>
              {title}
            </span>
            {context === 'bot' && project && (
              <span className="shrink-0 rounded bg-sidebar-accent/90 px-1.5 py-0.5 font-mono text-2xs text-muted-foreground">
                {project.name}
              </span>
            )}
            <span className="flex shrink-0 items-center gap-1 group-focus-within/row:hidden group-hover/row:hidden">
              {muted && (
                <BellOff
                  aria-label={t('session.mute')}
                  className="size-3 text-muted-foreground"
                />
              )}
              {pinned && (
                <Pin
                  aria-label={t('session.pin')}
                  className="size-3 text-muted-foreground"
                />
              )}
              {unread && (
                <span
                  role="img"
                  aria-label={t('session.markUnread')}
                  className="size-1.5 rounded-full bg-primary"
                />
              )}
              {meta?.pr && (
                <span className="inline-flex items-center gap-0.5 font-mono text-2xs text-muted-foreground">
                  <GitPullRequest aria-hidden className="size-3" />
                  {meta.pr}
                </span>
              )}
              {running && (
                <Loader2
                  aria-label={t('status.running')}
                  className="size-3.5 animate-spin text-running"
                />
              )}
              {context === 'bot' && !running && (
                <RelativeTime
                  value={session.updated_at}
                  now={now}
                  className="text-2xs font-normal text-muted-foreground tabular-nums"
                />
              )}
            </span>
          </Link>

          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <button
                type="button"
                aria-label={t('session.moreActions')}
                className={cn(
                  'mr-1 hidden size-6 shrink-0 items-center justify-center rounded-sm text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
                  'group-focus-within/row:flex group-hover/row:flex data-[state=open]:flex [@media(pointer:coarse)]:flex',
                )}
              >
                <MoreHorizontal className="size-3.5" />
              </button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" className="w-44">
              <DropdownMenuItem
                onSelect={() => {
                  setRenaming(true);
                }}
              >
                <Pencil />
                {t('session.rename')}
              </DropdownMenuItem>
              <DropdownMenuItem onSelect={handleTogglePin}>
                {pinned ? <PinOff /> : <Pin />}
                {t(pinned ? 'session.unpin' : 'session.pin')}
              </DropdownMenuItem>
              <DropdownMenuItem onSelect={handleToggleUnread}>
                {unread ? <CheckCircle2 /> : <CircleDot />}
                {t(unread ? 'session.markRead' : 'session.markUnread')}
              </DropdownMenuItem>
              <DropdownMenuCheckboxItem
                checked={muted}
                onSelect={handleToggleMute}
              >
                {t('session.mute')}
              </DropdownMenuCheckboxItem>
              {onHandToBot ? (
                <DropdownMenuItem
                  onSelect={() => {
                    onHandToBot(session, meta?.botId ?? bot?.id ?? null);
                  }}
                >
                  <ArrowRightLeft />
                  {t('bot.handToBot')}
                </DropdownMenuItem>
              ) : null}
              <DropdownMenuSeparator />
              <DropdownMenuSub>
                <DropdownMenuSubTrigger>
                  <Columns2 />
                  {t('session.split')}
                </DropdownMenuSubTrigger>
                <DropdownMenuSubContent className="w-36">
                  <DropdownMenuItem
                    onSelect={() => {
                      handleSplit('right');
                    }}
                  >
                    <PanelRight />
                    {t('session.splitRight')}
                  </DropdownMenuItem>
                  <DropdownMenuItem
                    onSelect={() => {
                      handleSplit('down');
                    }}
                  >
                    <PanelBottom />
                    {t('session.splitDown')}
                  </DropdownMenuItem>
                </DropdownMenuSubContent>
              </DropdownMenuSub>
              <DropdownMenuSub>
                <DropdownMenuSubTrigger>
                  <Copy />
                  {t('session.copy')}
                </DropdownMenuSubTrigger>
                <DropdownMenuSubContent className="w-36">
                  <DropdownMenuItem
                    onSelect={() => {
                      void copyText(title);
                    }}
                  >
                    {t('session.copyTitle')}
                  </DropdownMenuItem>
                  <DropdownMenuItem
                    onSelect={() => {
                      void copyText(branch);
                    }}
                  >
                    {t('session.copyBranch')}
                  </DropdownMenuItem>
                  <DropdownMenuItem
                    onSelect={() => {
                      void copyText(projectPath);
                    }}
                  >
                    {t('session.copyPath')}
                  </DropdownMenuItem>
                </DropdownMenuSubContent>
              </DropdownMenuSub>
              <DropdownMenuSub>
                <DropdownMenuSubTrigger>
                  <ExternalLink />
                  {t('session.openIn')}
                </DropdownMenuSubTrigger>
                <DropdownMenuSubContent className="w-36">
                  <DropdownMenuItem
                    onSelect={() => {
                      handleOpenIn(t('session.finder'));
                    }}
                  >
                    {t('session.finder')}
                  </DropdownMenuItem>
                  <DropdownMenuItem
                    onSelect={() => {
                      handleOpenIn(t('session.terminal'));
                    }}
                  >
                    {t('session.terminal')}
                  </DropdownMenuItem>
                  <DropdownMenuItem
                    onSelect={() => {
                      handleOpenIn(t('session.editor'));
                    }}
                  >
                    {t('session.editor')}
                  </DropdownMenuItem>
                </DropdownMenuSubContent>
              </DropdownMenuSub>
              <DropdownMenuSeparator />
              <DropdownMenuItem onSelect={handleToggleArchive}>
                {archived ? <ArchiveRestore /> : <Archive />}
                {t(archived ? 'session.unarchive' : 'session.archive')}
              </DropdownMenuItem>
              <DropdownMenuItem variant="destructive" onSelect={handleDelete}>
                <Trash2 />
                {t('session.delete')}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </ContextMenuTrigger>

      <ContextMenuContent className="w-44">
        <ContextMenuItem
          onSelect={() => {
            setRenaming(true);
          }}
        >
          <Pencil />
          {t('session.rename')}
        </ContextMenuItem>
        <ContextMenuItem onSelect={handleTogglePin}>
          {pinned ? <PinOff /> : <Pin />}
          {t(pinned ? 'session.unpin' : 'session.pin')}
        </ContextMenuItem>
        <ContextMenuItem onSelect={handleToggleUnread}>
          {unread ? <CheckCircle2 /> : <CircleDot />}
          {t(unread ? 'session.markRead' : 'session.markUnread')}
        </ContextMenuItem>
        <ContextMenuCheckboxItem checked={muted} onSelect={handleToggleMute}>
          {t('session.mute')}
        </ContextMenuCheckboxItem>
        {onHandToBot ? (
          <ContextMenuItem
            onSelect={() => {
              onHandToBot(session, meta?.botId ?? bot?.id ?? null);
            }}
          >
            <ArrowRightLeft />
            {t('bot.handToBot')}
          </ContextMenuItem>
        ) : null}
        <ContextMenuSeparator />
        <ContextMenuSub>
          <ContextMenuSubTrigger className="gap-2">
            <Columns2 />
            {t('session.split')}
          </ContextMenuSubTrigger>
          <ContextMenuSubContent className="w-36">
            <ContextMenuItem
              onSelect={() => {
                handleSplit('right');
              }}
            >
              <PanelRight />
              {t('session.splitRight')}
            </ContextMenuItem>
            <ContextMenuItem
              onSelect={() => {
                handleSplit('down');
              }}
            >
              <PanelBottom />
              {t('session.splitDown')}
            </ContextMenuItem>
          </ContextMenuSubContent>
        </ContextMenuSub>
        <ContextMenuSub>
          <ContextMenuSubTrigger className="gap-2">
            <Copy />
            {t('session.copy')}
          </ContextMenuSubTrigger>
          <ContextMenuSubContent className="w-36">
            <ContextMenuItem
              onSelect={() => {
                void copyText(title);
              }}
            >
              {t('session.copyTitle')}
            </ContextMenuItem>
            <ContextMenuItem
              onSelect={() => {
                void copyText(branch);
              }}
            >
              {t('session.copyBranch')}
            </ContextMenuItem>
            <ContextMenuItem
              onSelect={() => {
                void copyText(projectPath);
              }}
            >
              {t('session.copyPath')}
            </ContextMenuItem>
          </ContextMenuSubContent>
        </ContextMenuSub>
        <ContextMenuSub>
          <ContextMenuSubTrigger className="gap-2">
            <ExternalLink />
            {t('session.openIn')}
          </ContextMenuSubTrigger>
          <ContextMenuSubContent className="w-36">
            <ContextMenuItem
              onSelect={() => {
                handleOpenIn(t('session.finder'));
              }}
            >
              {t('session.finder')}
            </ContextMenuItem>
            <ContextMenuItem
              onSelect={() => {
                handleOpenIn(t('session.terminal'));
              }}
            >
              {t('session.terminal')}
            </ContextMenuItem>
            <ContextMenuItem
              onSelect={() => {
                handleOpenIn(t('session.editor'));
              }}
            >
              {t('session.editor')}
            </ContextMenuItem>
          </ContextMenuSubContent>
        </ContextMenuSub>
        <ContextMenuSeparator />
        <ContextMenuItem onSelect={handleToggleArchive}>
          {archived ? <ArchiveRestore /> : <Archive />}
          {t(archived ? 'session.unarchive' : 'session.archive')}
        </ContextMenuItem>
        <ContextMenuItem variant="destructive" onSelect={handleDelete}>
          <Trash2 />
          {t('session.delete')}
        </ContextMenuItem>
      </ContextMenuContent>
    </ContextMenu>
  );
});
