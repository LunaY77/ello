import {
  Archive,
  ArchiveRestore,
  ArrowDownLeft,
  ArrowRightLeft,
  BellOff,
  CalendarClock,
  CheckCircle2,
  CircleDot,
  Columns2,
  Copy,
  Home,
  MessageSquare,
  MoreHorizontal,
  PanelBottom,
  PanelRight,
  Pencil,
  Pin,
  PinOff,
  RotateCcw,
  Trash2,
} from 'lucide-react';
import { memo, useCallback, useRef, useState } from 'react';
import { Link } from 'react-router';
import { toast } from 'sonner';

import {
  isIncomingDelegationSession,
  isSessionArchived,
  isSessionUnread,
  sessionDisplayTitle,
} from '../model/workbench-sessions';

import { InlineEdit } from '@/components/inline-edit';
import { StatusDot, type StatusDotValue } from '@/components/status';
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
import type { Bot, Project, Session, SessionPatchRequest } from '@/lib/api';
import { copyText } from '@/lib/clipboard';
import { describeError } from '@/lib/errors';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

export type SessionRowPatch = Omit<SessionPatchRequest, 'expected_revision'>;

export interface SessionRowProps {
  session: Session;
  bot?: Bot;
  project?: Project;
  /** 兼容历史调用；Bot-First 侧栏统一左缩进 pl-7。 */
  context?: 'bot' | 'project';
  /** 是否处于 BotFolderRow 竖线缩进容器内（取消左侧多余 ml-1.5）。 */
  inFolder?: boolean;
  current: boolean;
  /** 该会话是否存在待处理的非阻塞审批/决策卡（如不带 `--wait` 的 `ello ask`）。 */
  hasPendingInbox?: boolean;
  /** 其他 Bot 通过 mail / handoff / swarm 传入时的源 Bot 纯名（零 `@` 前缀）。 */
  delegationSourceBotName?: string | null;
  /** 该会话是否同时在当前 Bot 工作区右分屏打开（展示极轻 `Columns2` 标识）。 */
  inSecondarySplit?: boolean;
  now?: number;
  onPatchSession: (session: Session, patch: SessionRowPatch) => Promise<void>;
  onDelete: (id: string) => Promise<void>;
  onStartFreshHomeChat?: () => void;
  onHandToBot?: (session: Session) => void;
  onOpenSession?: (session: Session) => void;
  onNavigate?: () => void;
}

function SessionSourceIcon({
  session,
  current,
  isDelegation,
}: {
  session: Session;
  current: boolean;
  isDelegation: boolean;
}) {
  const cls = 'size-3 shrink-0 text-muted-foreground/75';
  if (session.session_kind === 'home') {
    return (
      <Home
        aria-hidden="true"
        data-icon="home"
        className={cn(
          'size-3 shrink-0',
          current ? 'text-foreground' : 'text-foreground/72',
        )}
      />
    );
  }
  if (session.session_kind === 'workflow') {
    return (
      <CalendarClock aria-hidden="true" data-icon="workflow" className={cls} />
    );
  }
  if (isDelegation) {
    return (
      <ArrowDownLeft
        aria-hidden="true"
        data-icon="delegation"
        className={cls}
      />
    );
  }
  return (
    <MessageSquare
      aria-hidden="true"
      data-icon="message-square"
      className={cls}
    />
  );
}

function resolveSessionDotStatus(
  session: Session,
  hasPendingInbox = false,
): StatusDotValue {
  const status = session.active_run?.status;
  if (status === 'waiting_for_user' || hasPendingInbox) return 'needs_you';
  if (
    status === 'running' ||
    status === 'queued' ||
    status === 'waiting_for_peer'
  ) {
    return 'running';
  }
  if (status === 'failed') return 'failed';
  return 'idle';
}

/**
 * C12：24px 紧凑会话行。
 * - 左缩进 pl-7 与 BotRow 文本列左齐；
 * - 严格拆分 waiting_for_user -> needs_you 暖琥珀点，杜绝误显蓝色运行态；
 * - 抽取单一 renderSessionMenuItems 消除重复，清理假 Finder/Terminal/Editor 操作。
 */
export const SessionRow = memo(function SessionRow({
  session,
  project,
  inFolder = false,
  current,
  hasPendingInbox = false,
  delegationSourceBotName,
  inSecondarySplit = false,
  now,
  onPatchSession,
  onDelete,
  onStartFreshHomeChat,
  onHandToBot,
  onOpenSession,
  onNavigate,
}: SessionRowProps) {
  const { locale, t } = useI18n();
  const [renaming, setRenaming] = useState(false);
  const [menuOpen, setMenuOpen] = useState(false);
  const linkRef = useRef<HTMLAnchorElement>(null);

  const isHome = session.session_kind === 'home';
  const cleanDelegationSource =
    delegationSourceBotName?.trim().replace(/^@+/, '') || null;
  const isDelegation = isIncomingDelegationSession(
    session,
    cleanDelegationSource,
  );
  const title = sessionDisplayTitle(
    session,
    isHome ? t('session.homeDefaultTitle') : t('nav.newChat'),
  );
  const pinned = session.pinned;
  const unread = isSessionUnread(session);
  const muted = session.muted;
  const archived = isSessionArchived(session);
  const dotStatus = resolveSessionDotStatus(session, hasPendingInbox);
  const branch = session.branch ?? 'main';
  const projectPath = project?.root_path ?? '~';

  const handlePatch = useCallback(
    async (patch: SessionRowPatch, onSuccess?: () => void) => {
      try {
        await onPatchSession(session, patch);
        onSuccess?.();
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [onPatchSession, session],
  );

  const handleTogglePin = useCallback(() => {
    void handlePatch({ pinned: !pinned });
  }, [handlePatch, pinned]);

  const handleToggleUnread = useCallback(() => {
    const nextReadSeq = unread
      ? session.latest_seq
      : Math.max(0, session.latest_seq - 1);
    void handlePatch({ mark_read_seq: nextReadSeq });
  }, [handlePatch, session.latest_seq, unread]);

  const handleToggleMute = useCallback(() => {
    const nextMuted = !muted;
    void handlePatch({ muted: nextMuted }, () => {
      toast(t(nextMuted ? 'session.mutedOn' : 'session.mutedOff'));
    });
  }, [handlePatch, muted, t]);

  const handleSplit = useCallback(() => {
    const targetBotId = session.bot_id;
    if (!targetBotId) return;
    const wb = getWorkbenchState();
    const spaceKey = botSpaceKey(targetBotId);
    const spaceV3 = wb.spacesV3ByKey[spaceKey];
    const currentSessionKey = spaceV3?.activeSessionId ?? null;
    const title = sessionDisplayTitle(session, t('nav.newChat'));
    if (currentSessionKey && currentSessionKey !== session.id) {
      getWorkbenchActions().openSessionCompareTab(
        targetBotId,
        currentSessionKey,
        session.id,
        title,
      );
      return;
    }
    getWorkbenchActions().openSessionTab({
      botId: targetBotId,
      sessionId: session.id,
      title,
      pane: 'secondary',
    });
  }, [session, t]);

  const handleToggleArchive = useCallback(() => {
    const nextArchived = !archived;
    void handlePatch({ archived: nextArchived }, () => {
      if (nextArchived) {
        toast(t('session.archived'), {
          action: {
            label: t('common.undo'),
            onClick: () => {
              void handlePatch({ archived: false });
            },
          },
        });
      } else {
        toast(t('session.unarchive'));
      }
    });
  }, [archived, handlePatch, t]);

  const handleDelete = useCallback(() => {
    void onDelete(session.id)
      .then(() => {
        toast(t('session.deleted'));
      })
      .catch((error: unknown) => {
        toast.error(describeError(error).text);
      });
  }, [onDelete, session.id, t]);

  const renderSessionMenuItems = (variant: 'dropdown' | 'context') => {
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
        <Item
          onSelect={() => {
            setRenaming(true);
          }}
        >
          <Pencil />
          {t('session.rename')}
        </Item>
        <Item onSelect={handleTogglePin}>
          {pinned ? <PinOff /> : <Pin />}
          {t(pinned ? 'session.unpin' : 'session.pin')}
        </Item>
        <Item onSelect={handleToggleUnread}>
          {unread ? <CheckCircle2 /> : <CircleDot />}
          {t(unread ? 'session.markRead' : 'session.markUnread')}
        </Item>
        <CheckboxItem checked={muted} onSelect={handleToggleMute}>
          {t('session.mute')}
        </CheckboxItem>
        {onHandToBot && (!isHome || session.latest_seq > 0) ? (
          <Item
            onSelect={() => {
              onHandToBot(session);
            }}
          >
            <ArrowRightLeft />
            {t('bot.handToBot')}
          </Item>
        ) : null}
        <Sep />
        <Sub>
          <SubTrigger className="gap-2">
            <Columns2 />
            {t('session.split')}
          </SubTrigger>
          <SubContent className="w-40">
            <Item
              onSelect={() => {
                handleSplit();
              }}
            >
              <PanelRight />
              {t('session.splitRight')}
            </Item>
            <Item
              onSelect={() => {
                handleSplit();
              }}
            >
              <PanelBottom />
              {t('session.splitDown')}
            </Item>
          </SubContent>
        </Sub>
        <Sub>
          <SubTrigger className="gap-2">
            <Copy />
            {t('session.copy')}
          </SubTrigger>
          <SubContent className="w-36">
            <Item
              onSelect={() => {
                void copyText(branch, locale);
                toast(t('msg.copied'));
              }}
            >
              {t('session.copyBranch')}
            </Item>
            <Item
              onSelect={() => {
                void copyText(projectPath, locale);
                toast(t('bot.pathCopied'));
              }}
            >
              {t('session.copyPath')}
            </Item>
          </SubContent>
        </Sub>
        <Sep />
        {isHome ? (
          onStartFreshHomeChat ? (
            <Item onSelect={onStartFreshHomeChat}>
              <RotateCcw />
              {t('bot.startFreshHome')}
            </Item>
          ) : null
        ) : (
          <>
            <Item onSelect={handleToggleArchive}>
              {archived ? <ArchiveRestore /> : <Archive />}
              {t(archived ? 'session.unarchive' : 'session.archive')}
            </Item>
            <Item variant="destructive" onSelect={handleDelete}>
              <Trash2 />
              {t('session.delete')}
            </Item>
          </>
        )}
      </>
    );
  };

  if (renaming) {
    return (
      <div className={cn('py-0.5 pr-[6px]', inFolder ? 'pl-[14px]' : 'pl-2')}>
        <InlineEdit
          label={t('session.rename')}
          className="h-6 text-[12px]"
          initial={title}
          onDone={(value) => {
            setRenaming(false);
            if (value !== null && value !== title) {
              void onPatchSession(session, { title: value })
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
          data-session-id={session.id}
          data-session-kind={session.session_kind}
          data-slot="session-row"
          className={cn(
            /* Owner 覆盖裁决 ②：会话列表行选中态切换采用 180ms ease 柔和渐变 */
            'group/row relative flex h-6 items-center rounded-[6px] transition-[background-color,border-color,color] duration-[180ms] ease-[var(--ease-row)]',
            current
              ? 'bg-accent font-medium text-foreground'
              : 'text-sidebar-foreground pointer-hover:hover:bg-accent/60',
          )}
        >
          <Link
            ref={linkRef}
            to={routeHref(session.id)}
            aria-current={current ? 'page' : undefined}
            onClick={() => {
              onOpenSession?.(session);
              onNavigate?.();
            }}
            className={cn(
              'flex h-full min-w-0 flex-1 items-center gap-[5px] rounded-[6px] pr-[6px] text-[12px] outline-none focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring',
              inFolder ? 'pl-[14px]' : 'pl-2',
            )}
          >
            <SessionSourceIcon
              session={session}
              current={current}
              isDelegation={isDelegation}
            />
            {dotStatus !== 'idle' ? <StatusDot status={dotStatus} /> : null}
            <span
              className={cn(
                'min-w-0 flex-1 truncate',
                muted || archived
                  ? 'text-muted-foreground'
                  : unread
                    ? 'font-semibold text-foreground'
                    : current
                      ? 'font-medium text-foreground'
                      : 'text-foreground/85',
              )}
            >
              {title}
            </span>
            {isHome && title.trim().toLowerCase() !== 'home' ? (
              <span
                data-slot="home-badge"
                className="inline-flex h-[15px] shrink-0 items-center rounded-[4px] bg-foreground/[0.06] px-1 text-[10px] font-medium text-muted-foreground"
              >
                Home
              </span>
            ) : null}
            {inSecondarySplit ? (
              <Columns2
                aria-hidden="true"
                data-slot="split-indicator"
                className="size-[11px] shrink-0 text-muted-foreground/65"
              />
            ) : null}
            {cleanDelegationSource ? (
              <span
                data-slot="delegation-source-chip"
                title={`← ${cleanDelegationSource}`}
                className="inline-flex h-[15px] max-w-[68px] shrink-0 items-center truncate rounded-[4px] bg-secondary px-[4.5px] text-[10px] font-medium text-muted-foreground"
              >
                {`← ${cleanDelegationSource}`}
              </span>
            ) : null}
            {unread && !muted ? (
              <span
                aria-label={t('session.markUnread')}
                className="size-[5px] shrink-0 rounded-full bg-foreground/75"
              />
            ) : null}
            {pinned ? (
              <Pin
                aria-hidden="true"
                className="size-2.5 shrink-0 text-muted-foreground/70"
              />
            ) : null}
            {muted ? (
              <BellOff
                aria-hidden="true"
                className="size-2.5 shrink-0 text-muted-foreground/70"
              />
            ) : null}
          </Link>

          {/* 右侧：短时间与 ⋯ 原位互换 */}
          <div className="relative mr-1 flex shrink-0 items-center">
            <RelativeTime
              value={session.updated_at}
              now={now}
              className={cn(
                'px-0.5 text-[11px] text-muted-foreground tabular-nums',
                menuOpen
                  ? 'hidden'
                  : 'group-focus-within/row:hidden group-hover/row:hidden [@media(pointer:coarse)]:hidden',
              )}
            />
            <DropdownMenu open={menuOpen} onOpenChange={setMenuOpen}>
              <DropdownMenuTrigger asChild>
                <button
                  type="button"
                  aria-label={`${t('bot.moreActions')} ${title}`}
                  className={cn(
                    'size-5 items-center justify-center rounded-[5px] text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
                    menuOpen
                      ? 'flex'
                      : 'hidden group-focus-within/row:flex group-hover/row:flex [@media(pointer:coarse)]:flex',
                  )}
                >
                  <MoreHorizontal aria-hidden="true" className="size-3.5" />
                </button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-48">
                {renderSessionMenuItems('dropdown')}
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </div>
      </ContextMenuTrigger>

      <ContextMenuContent className="w-48">
        {renderSessionMenuItems('context')}
      </ContextMenuContent>
    </ContextMenu>
  );
});
