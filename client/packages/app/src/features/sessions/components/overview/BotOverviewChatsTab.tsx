import {
  Archive,
  ArchiveRestore,
  CalendarClock,
  ChevronDown,
  Columns2,
  CornerDownRight,
  Ellipsis,
  ListChecks,
  ListFilter,
  Loader2,
  MessageSquare,
  Pencil,
  Plus,
  Search,
  Trash2,
  X,
} from 'lucide-react';
import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type SyntheticEvent,
} from 'react';

import {
  collectOriginFilterOptions,
  formatPureBotName,
  groupSessionsByDate,
  matchesSessionFilter,
  partitionBotSessions,
} from './bot-overview-helpers';
import type { SessionThumbnailItem } from './bot-overview-types';
import { SessionThumbnailCard } from './SessionThumbnailCard';

import { RelativeTime } from '@/components/time';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { useNow } from '@/hooks/use-now';
import { cn } from '@/utils/cn';

/** 默认首屏渲染的安静会话条数。 */
const DEFAULT_INITIAL_QUIET_COUNT = 6;
/** 每次点击「更早的 N 个」增量展开条数，避免 100+ 会话一次性灌入 DOM。 */
const DEFAULT_QUIET_PAGE_SIZE = 20;
/** 来源下拉单选组中代表「全部来源」的哨兵值。 */
const ALL_ORIGINS_RADIO_VALUE = '__all__';

export interface BotOverviewChatsTabProps {
  readonly sessions: readonly SessionThumbnailItem[];
  /** 可选服务端返回的安静会话总数（分页未全量拉取时用于精确展示「更早的 N 个」）。 */
  readonly totalQuietCount?: number;
  /** 可选首屏安静会话展示条数，默认 6。 */
  readonly initialQuietCount?: number;
  /** 可选分页增量步长，默认 20。 */
  readonly quietPageSize?: number;
  /** 确定性基准时间（Storybook 与单测传入，避免相对时间漂移）。 */
  readonly now?: number;
  readonly onOpenSession?: (sessionId: string) => void;
  readonly onOpenBeside?: (sessionId: string) => void;
  /** 点击会话卡片或行上的待处理工作项时直接打开全局一叠（Deck）。 */
  readonly onOpenItem?: (itemId: string) => void;
  readonly onLoadMoreQuiet?: () => void;
  /** 可选实时会话写操作（由 `LiveBotOverviewPage` 注入）。 */
  readonly onCreateSession?: () => void;
  readonly isCreatingSession?: boolean;
  readonly onRenameSession?: (
    sessionId: string,
    nextTitle: string,
  ) => Promise<void> | void;
  readonly onArchiveSession?: (
    sessionId: string,
    archived: boolean,
  ) => Promise<void> | void;
  readonly onDeleteSession?: (sessionId: string) => Promise<void> | void;
  /** 正在提交写操作的会话 ID 集合，用于防连击禁用。 */
  readonly pendingSessionIds?: ReadonlySet<string>;
}

interface SessionActionsMenuProps {
  readonly session: SessionThumbnailItem;
  readonly resolvedTitle: string;
  readonly testIdPrefix: 'bot-overview-session' | 'bot-overview-card-session';
  readonly open: boolean;
  readonly pending: boolean;
  readonly onOpenChange: (open: boolean) => void;
  readonly onOpenBeside?: (sessionId: string) => void;
  readonly onOpenItem?: (itemId: string) => void;
  readonly onRequestRename?: (session: SessionThumbnailItem) => void;
  readonly onArchiveSession?: (
    sessionId: string,
    archived: boolean,
  ) => Promise<void> | void;
  readonly onDeleteSession?: (sessionId: string) => Promise<void> | void;
  readonly triggerClassName?: string;
}

/** 判断列表行是否实际挂载会话操作菜单（与 `mountedMenuKeys` 共享同一判定逻辑）。 */
function hasRowActionMenu(
  session: SessionThumbnailItem,
  opts: {
    readonly hasRename: boolean;
    readonly hasArchive: boolean;
    readonly hasDelete: boolean;
    readonly hasOpenItem: boolean;
  },
): boolean {
  const isHome = session.kind === 'home';
  return (
    opts.hasRename ||
    (!isHome && opts.hasArchive) ||
    (!isHome && opts.hasDelete) ||
    (Boolean(session.pendingWorkItemId?.trim()) && opts.hasOpenItem)
  );
}

/** 统一会话操作下拉菜单（受控 `open` 由父层按挂载槽位汇总接入 `useNativeBrowserOcclusion`）。 */
function SessionActionsMenu({
  session,
  resolvedTitle,
  testIdPrefix,
  open,
  pending,
  onOpenChange,
  onOpenBeside,
  onOpenItem,
  onRequestRename,
  onArchiveSession,
  onDeleteSession,
  triggerClassName,
}: SessionActionsMenuProps) {
  const { pick } = useI18n();
  const isHome = session.kind === 'home';
  const pendingWorkItemId = session.pendingWorkItemId?.trim() || null;

  const hasArchiveOrDelete =
    !isHome && (Boolean(onArchiveSession) || Boolean(onDeleteSession));
  const hasAnyAction =
    Boolean(onOpenBeside) ||
    Boolean(pendingWorkItemId && onOpenItem) ||
    Boolean(onRequestRename) ||
    hasArchiveOrDelete;

  if (!hasAnyAction) return null;

  return (
    <DropdownMenu open={open} onOpenChange={onOpenChange}>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          disabled={pending}
          data-testid={`${testIdPrefix}-menu-${session.id}`}
          aria-label={pick({
            zh: `会话操作：${resolvedTitle}`,
            en: `Session actions: ${resolvedTitle}`,
          })}
          className={cn(
            'ello-press inline-flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-md)] bg-paper text-muted-foreground shadow-[var(--paper-lift)] transition-[opacity,background-color,color] duration-[120ms] ease-[var(--ease-out)] outline-none hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50',
            triggerClassName,
          )}
        >
          {pending ? (
            <Loader2 aria-hidden="true" className="size-3.5 animate-spin" />
          ) : (
            <Ellipsis aria-hidden="true" className="size-3.5" />
          )}
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-44">
        {onOpenBeside ? (
          <DropdownMenuItem
            data-testid={`${testIdPrefix}-beside-${session.id}`}
            onSelect={() => {
              onOpenBeside(session.id);
            }}
          >
            <Columns2 aria-hidden="true" className="size-3.5" />
            <span>{pick({ zh: '放到旁边', en: 'Open beside' })}</span>
          </DropdownMenuItem>
        ) : null}

        {pendingWorkItemId && onOpenItem ? (
          <DropdownMenuItem
            data-testid={`${testIdPrefix}-open-item-${session.id}`}
            onSelect={() => {
              onOpenItem(pendingWorkItemId);
            }}
          >
            <ListChecks aria-hidden="true" className="size-3.5" />
            <span>{pick({ zh: '打开关联任务', en: 'Open linked item' })}</span>
          </DropdownMenuItem>
        ) : null}

        {onRequestRename ? (
          <DropdownMenuItem
            disabled={pending}
            data-testid={`${testIdPrefix}-rename-${session.id}`}
            onSelect={() => {
              onRequestRename(session);
            }}
          >
            <Pencil aria-hidden="true" className="size-3.5" />
            <span>{pick({ zh: '重命名', en: 'Rename' })}</span>
          </DropdownMenuItem>
        ) : null}

        {hasArchiveOrDelete ? <DropdownMenuSeparator /> : null}

        {!isHome && onArchiveSession ? (
          <DropdownMenuItem
            disabled={pending}
            data-testid={`${testIdPrefix}-archive-${session.id}`}
            onSelect={() => {
              void onArchiveSession(session.id, !session.archived);
            }}
          >
            {session.archived ? (
              <ArchiveRestore aria-hidden="true" className="size-3.5" />
            ) : (
              <Archive aria-hidden="true" className="size-3.5" />
            )}
            <span>
              {session.archived
                ? pick({ zh: '取消归档', en: 'Unarchive' })
                : pick({ zh: '归档会话', en: 'Archive' })}
            </span>
          </DropdownMenuItem>
        ) : null}

        {!isHome && onDeleteSession ? (
          <DropdownMenuItem
            disabled={pending}
            data-testid={`${testIdPrefix}-delete-${session.id}`}
            onSelect={() => {
              void onDeleteSession(session.id);
            }}
            className="text-destructive focus:text-destructive"
          >
            <Trash2 aria-hidden="true" className="size-3.5" />
            <span>{pick({ zh: '关闭并删除', en: 'Close & delete' })}</span>
          </DropdownMenuItem>
        ) : null}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/** 单条安静/检索结果会话行，悬停或键盘聚焦时右侧浮现「放到旁边」与操作菜单。 */
function QuietSessionRow({
  session,
  now,
  menuOpen,
  pending,
  onMenuOpenChange,
  onOpenSession,
  onOpenBeside,
  onOpenItem,
  onRequestRename,
  onArchiveSession,
  onDeleteSession,
}: {
  readonly session: SessionThumbnailItem;
  readonly now?: number;
  readonly menuOpen: boolean;
  readonly pending: boolean;
  readonly onMenuOpenChange: (open: boolean) => void;
  readonly onOpenSession?: (sessionId: string) => void;
  readonly onOpenBeside?: (sessionId: string) => void;
  readonly onOpenItem?: (itemId: string) => void;
  readonly onRequestRename?: (session: SessionThumbnailItem) => void;
  readonly onArchiveSession?: (
    sessionId: string,
    archived: boolean,
  ) => Promise<void> | void;
  readonly onDeleteSession?: (sessionId: string) => Promise<void> | void;
}) {
  const { pick } = useI18n();
  const cleanOriginBot = formatPureBotName(session.originBotName);
  const workflowName = session.originWorkflowName?.trim() || null;

  const resolvedTitle =
    session.title.trim() ||
    (session.kind === 'home'
      ? pick({ zh: '主对话', en: 'Home' })
      : pick({ zh: '未命名会话', en: 'Untitled session' }));

  const subtitle =
    session.state === 'asking' && session.pendingQuestionTitle?.trim()
      ? session.pendingQuestionTitle.trim()
      : session.lastMessagePreview?.trim() ||
        pick({ zh: '暂无消息', en: 'No messages yet' });

  const besideLabel = pick({ zh: '放到旁边', en: 'Open beside' });
  const canOpenBeside = Boolean(onOpenBeside);
  const hasMutationMenu = hasRowActionMenu(session, {
    hasRename: Boolean(onRequestRename),
    hasArchive: Boolean(onArchiveSession),
    hasDelete: Boolean(onDeleteSession),
    hasOpenItem: Boolean(onOpenItem),
  });
  const hasRowActions = canOpenBeside || hasMutationMenu;

  return (
    <div
      data-slot="bot-overview-session-row"
      data-testid={`bot-overview-session-row-${session.id}`}
      className="group/row relative flex items-center gap-1 rounded-[var(--radius-lg)] transition-[background-color] duration-[var(--duration-row)] ease-[var(--ease-row)] hover:bg-foreground/[0.05]"
    >
      <button
        type="button"
        onClick={() => {
          onOpenSession?.(session.id);
        }}
        className="flex min-w-0 flex-1 cursor-pointer items-center gap-3 rounded-[var(--radius-lg)] px-2.5 py-2 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        <span
          aria-hidden="true"
          className="grid size-[22px] shrink-0 place-items-center rounded-[var(--radius-sm)] bg-foreground/[0.06] text-muted-foreground"
        >
          {cleanOriginBot ? (
            <CornerDownRight className="size-3" />
          ) : workflowName ? (
            <CalendarClock className="size-3.5" />
          ) : (
            <MessageSquare className="size-3.5" />
          )}
        </span>

        <span className="min-w-0 flex-1">
          <span className="flex items-center gap-1.5">
            <span
              className={cn(
                'min-w-0 truncate text-sm text-foreground',
                session.state === 'quiet' ? 'font-[450]' : 'font-[550]',
              )}
            >
              {resolvedTitle}
            </span>
            {cleanOriginBot ? (
              <span
                data-slot="quiet-session-origin"
                className="max-w-[140px] shrink-0 truncate rounded-[var(--radius-xs)] bg-foreground/[0.06] px-1.5 text-2xs text-muted-foreground"
              >
                {pick({
                  zh: `${cleanOriginBot} 交代`,
                  en: `From ${cleanOriginBot}`,
                })}
              </span>
            ) : workflowName ? (
              <span className="max-w-[140px] shrink-0 truncate rounded-[var(--radius-xs)] bg-foreground/[0.06] px-1.5 text-2xs text-muted-foreground">
                {workflowName}
              </span>
            ) : null}
            {session.archived ? (
              <span className="shrink-0 rounded-[var(--radius-xs)] bg-muted px-1.5 text-2xs font-medium text-muted-foreground">
                {pick({ zh: '已归档', en: 'Archived' })}
              </span>
            ) : null}
          </span>
          <span
            className={cn(
              'block truncate text-xs',
              session.state === 'asking'
                ? 'text-warning'
                : 'text-muted-foreground',
            )}
          >
            {subtitle}
          </span>
        </span>

        <span
          className={cn(
            'flex shrink-0 items-center gap-1.5 text-xs text-muted-foreground tabular-nums',
            hasRowActions &&
              (menuOpen
                ? 'opacity-0'
                : 'group-focus-within/row:opacity-0 pointer-hover:group-hover/row:opacity-0'),
          )}
        >
          {session.state === 'asking' ? (
            <span
              aria-hidden="true"
              className="size-1.5 rounded-full bg-warning-dot"
            />
          ) : session.state === 'running' ? (
            <span
              aria-hidden="true"
              className="size-1.5 animate-breathe rounded-full bg-running"
            />
          ) : session.state === 'unread' ? (
            <span
              aria-hidden="true"
              className="size-1.5 rounded-full bg-foreground"
            />
          ) : null}
          <RelativeTime value={session.updatedAt} now={now} />
        </span>
      </button>

      {/* 右侧悬停 / 键盘聚焦显现操作组（与行主按钮平级，零按钮嵌套） */}
      {hasRowActions ? (
        <div
          className={cn(
            'absolute right-2 flex items-center gap-1 transition-opacity duration-[120ms] ease-[var(--ease-out)]',
            menuOpen
              ? 'pointer-events-auto opacity-100'
              : 'pointer-events-none opacity-0 group-focus-within/row:pointer-events-auto group-focus-within/row:opacity-100 pointer-hover:group-hover/row:pointer-events-auto pointer-hover:group-hover/row:opacity-100',
          )}
        >
          {canOpenBeside ? (
            <button
              type="button"
              aria-label={pick({
                zh: `放到旁边：${resolvedTitle}`,
                en: `Open beside: ${resolvedTitle}`,
              })}
              onClick={() => {
                onOpenBeside?.(session.id);
              }}
              className="ello-press inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-[var(--radius-md)] bg-paper px-2.5 text-xs font-medium text-foreground shadow-[var(--paper-lift)] transition-[background-color] duration-[120ms] ease-[var(--ease-out)] focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none pointer-hover:hover:bg-accent"
            >
              <Columns2
                aria-hidden="true"
                className="size-3.5 text-muted-foreground"
              />
              <span>{besideLabel}</span>
            </button>
          ) : null}

          {hasMutationMenu ? (
            <SessionActionsMenu
              session={session}
              resolvedTitle={resolvedTitle}
              testIdPrefix="bot-overview-session"
              open={menuOpen}
              pending={pending}
              onOpenChange={onMenuOpenChange}
              onOpenBeside={onOpenBeside}
              onOpenItem={onOpenItem}
              onRequestRename={onRequestRename}
              onArchiveSession={onArchiveSession}
              onDeleteSession={onDeleteSession}
            />
          ) : null}
        </div>
      ) : null}
    </div>
  );
}

interface RenameSessionDialogProps {
  readonly target: SessionThumbnailItem | null;
  readonly submitting: boolean;
  readonly onClose: () => void;
  readonly onSubmit: (sessionId: string, nextTitle: string) => Promise<void>;
}

/** 受控重命名会话弹窗（内置与外部双防连击锁 + IME 组合输入保护）。 */
function RenameSessionDialog({
  target,
  submitting,
  onClose,
  onSubmit,
}: RenameSessionDialogProps) {
  const { pick } = useI18n();
  const inputId = useId();
  const [draft, setDraft] = useState(target?.title ?? '');
  const [errorText, setErrorText] = useState<string | null>(null);
  const [localSubmitting, setLocalSubmitting] = useState(false);
  const submittingRef = useRef(false);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const isBusy = submitting || localSubmitting;

  const handleFormSubmit = (event: SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!target || isBusy || submittingRef.current) return;
    const trimmed = draft.trim();
    if (!trimmed) {
      setErrorText(
        pick({ zh: '请输入会话名称', en: 'Please enter a session title' }),
      );
      return;
    }
    submittingRef.current = true;
    setLocalSubmitting(true);
    setErrorText(null);
    void onSubmit(target.id, trimmed)
      .then(() => {
        if (mountedRef.current) {
          onClose();
        }
      })
      .catch((err: unknown) => {
        if (mountedRef.current) {
          setErrorText(err instanceof Error ? err.message : String(err));
        }
      })
      .finally(() => {
        submittingRef.current = false;
        if (mountedRef.current) {
          setLocalSubmitting(false);
        }
      });
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.nativeEvent.isComposing || event.key === 'Process') {
      event.stopPropagation();
    }
  };

  return (
    <Dialog
      open={target !== null}
      onOpenChange={(nextOpen) => {
        if (!nextOpen && !isBusy) {
          onClose();
        }
      }}
    >
      <DialogContent
        data-testid="bot-overview-rename-dialog"
        className="sm:max-w-[400px]"
      >
        <DialogHeader>
          <DialogTitle>
            {pick({ zh: '重命名会话', en: 'Rename session' })}
          </DialogTitle>
        </DialogHeader>
        <form onSubmit={handleFormSubmit} className="grid gap-3">
          <div className="grid gap-1.5">
            <label
              htmlFor={inputId}
              className="text-xs font-medium text-foreground"
            >
              {pick({ zh: '会话名称', en: 'Session title' })}
            </label>
            <input
              id={inputId}
              data-testid="bot-overview-rename-input"
              type="text"
              autoFocus
              maxLength={120}
              value={draft}
              onKeyDown={handleKeyDown}
              onChange={(event) => {
                setDraft(event.target.value);
                if (errorText) setErrorText(null);
              }}
              placeholder={pick({
                zh: '输入会话标题',
                en: 'Enter session title',
              })}
              className="h-9 rounded-[var(--radius-md)] border border-border bg-background px-3 text-sm text-foreground outline-none focus:border-ring"
            />
          </div>

          {errorText ? (
            <p role="alert" className="text-xs text-destructive">
              {errorText}
            </p>
          ) : null}

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={isBusy}
              onClick={onClose}
            >
              {pick({ zh: '取消', en: 'Cancel' })}
            </Button>
            <Button
              type="submit"
              size="sm"
              disabled={isBusy}
              data-testid="bot-overview-rename-submit"
            >
              {isBusy ? (
                <Loader2 aria-hidden="true" className="size-3.5 animate-spin" />
              ) : null}
              <span>{pick({ zh: '保存', en: 'Save' })}</span>
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

/**
 * Bot 概览页「会话」切页：
 * - 上半区：固定首张主对话缩略图（`home` 档 `292×150`）+ 活跃会话缩略图（`active` 档 `220×136`）；
 * - 中部：搜索框 + 轻量单色「来源筛选」下拉菜单（零他家 Bot 头像）+ 可选「新建会话」按钮 + 勾选「包含已归档」；
 * - 下半区：安静会话按日期分组（先展示 6 条 + 精确「更早的 N 个」增量加载按钮），悬停/聚焦显示「放到旁边」与操作菜单；
 * - 所有下拉菜单与弹窗统一受控接入 `useNativeBrowserOcclusion`。
 */
export function BotOverviewChatsTab({
  sessions,
  totalQuietCount,
  initialQuietCount = DEFAULT_INITIAL_QUIET_COUNT,
  quietPageSize = DEFAULT_QUIET_PAGE_SIZE,
  now,
  onOpenSession,
  onOpenBeside,
  onOpenItem,
  onLoadMoreQuiet,
  onCreateSession,
  isCreatingSession = false,
  onRenameSession,
  onArchiveSession,
  onDeleteSession,
  pendingSessionIds,
}: BotOverviewChatsTabProps) {
  const { locale, pick } = useI18n();
  const [query, setQuery] = useState('');
  const [includeArchived, setIncludeArchived] = useState(false);
  const [selectedOriginKey, setSelectedOriginKey] = useState<string | null>(
    null,
  );
  const [originMenuOpen, setOriginMenuOpen] = useState(false);
  /** 按实际渲染槽位隔离的操作菜单受控键：`card:<id>`（活跃条）或 `row:<id>`（列表行）。 */
  const [actionMenuKey, setActionMenuKey] = useState<string | null>(null);
  const [renameTarget, setRenameTarget] = useState<SessionThumbnailItem | null>(
    null,
  );
  const [visibleQuietLimit, setVisibleQuietLimit] = useState(initialQuietCount);
  const originTriggerRef = useRef<HTMLButtonElement | null>(null);
  const closeOriginMenuByPointerRef = useRef(false);

  const liveNow = useNow(now === undefined, 60_000);
  const bucketNow = now ?? liveNow;

  const { homeSession, activeSessions, quietSessions, archivedCount } = useMemo(
    () => partitionBotSessions(sessions, includeArchived),
    [sessions, includeArchived],
  );

  const originOptions = useMemo(
    () => collectOriginFilterOptions(sessions, includeArchived),
    [sessions, includeArchived],
  );

  /** 当取消勾选归档导致当前选中的来源项消失时自动清空来源过滤。 */
  const activeOriginOption = useMemo(
    () =>
      selectedOriginKey
        ? (originOptions.find((option) => option.key === selectedOriginKey) ??
          null)
        : null,
    [originOptions, selectedOriginKey],
  );
  const activeOriginKey = activeOriginOption?.key ?? null;

  const isFiltering = query.trim().length > 0 || activeOriginKey !== null;

  const filteredActive = useMemo(() => {
    if (!isFiltering) return [];
    const pool = homeSession
      ? [homeSession, ...activeSessions]
      : activeSessions;
    return pool.filter((item) =>
      matchesSessionFilter(item, query, activeOriginKey),
    );
  }, [activeOriginKey, activeSessions, homeSession, isFiltering, query]);

  const filteredQuiet = useMemo(() => {
    if (!isFiltering) return quietSessions;
    return quietSessions.filter((item) =>
      matchesSessionFilter(item, query, activeOriginKey),
    );
  }, [activeOriginKey, isFiltering, query, quietSessions]);

  const shownQuiet = useMemo(() => {
    const limit = Math.max(initialQuietCount, visibleQuietLimit);
    return filteredQuiet.slice(0, limit);
  }, [filteredQuiet, initialQuietCount, visibleQuietLimit]);

  const dateBuckets = useMemo(
    () => groupSessionsByDate(shownQuiet, bucketNow, locale),
    [bucketNow, locale, shownQuiet],
  );

  const unfilteredQuietTotal =
    !includeArchived && totalQuietCount !== undefined
      ? Math.max(totalQuietCount, quietSessions.length)
      : quietSessions.length;

  const totalQuietForCount = isFiltering
    ? filteredQuiet.length
    : unfilteredQuietTotal;
  const remainingQuietCount = Math.max(
    0,
    totalQuietForCount - shownQuiet.length,
  );

  const searchPlaceholderCount =
    activeOriginKey !== null
      ? filteredActive.length + filteredQuiet.length
      : (homeSession ? 1 : 0) + activeSessions.length + unfilteredQuietTotal;

  const hasAnySessions = sessions.length > 0;
  const botOriginOptions = originOptions.filter((opt) => opt.kind === 'bot');
  const workflowOriginOptions = originOptions.filter(
    (opt) => opt.kind === 'workflow',
  );
  const hasCardMutationActions =
    Boolean(onRenameSession) ||
    Boolean(onArchiveSession) ||
    Boolean(onDeleteSession);

  // 计算本次渲染实际挂载的全部操作菜单槽位集合，严格同步清理已卸载的菜单与重命名弹窗，彻底杜绝原生浏览器遮挡泄漏。
  const mountedMenuKeys = useMemo(() => {
    const keys = new Set<string>();
    if (!hasAnySessions) return keys;
    const rowMenuOpts = {
      hasRename: Boolean(onRenameSession),
      hasArchive: Boolean(onArchiveSession),
      hasDelete: Boolean(onDeleteSession),
      hasOpenItem: Boolean(onOpenItem),
    };
    if (hasCardMutationActions) {
      for (const session of activeSessions) {
        keys.add(`card:${session.id}`);
      }
    }
    if (isFiltering) {
      for (const session of filteredActive) {
        if (hasRowActionMenu(session, rowMenuOpts)) {
          keys.add(`row:${session.id}`);
        }
      }
    }
    for (const session of shownQuiet) {
      if (hasRowActionMenu(session, rowMenuOpts)) {
        keys.add(`row:${session.id}`);
      }
    }
    return keys;
  }, [
    activeSessions,
    filteredActive,
    hasAnySessions,
    hasCardMutationActions,
    isFiltering,
    onArchiveSession,
    onDeleteSession,
    onOpenItem,
    onRenameSession,
    shownQuiet,
  ]);

  const effectiveOriginMenuOpen =
    hasAnySessions && originMenuOpen && originOptions.length > 0;
  const effectiveActionMenuKey =
    actionMenuKey !== null && mountedMenuKeys.has(actionMenuKey)
      ? actionMenuKey
      : null;
  const effectiveRenameTarget =
    renameTarget !== null &&
    hasAnySessions &&
    Boolean(onRenameSession) &&
    sessions.some((item) => item.id === renameTarget.id)
      ? renameTarget
      : null;

  if (originMenuOpen && !effectiveOriginMenuOpen) {
    setOriginMenuOpen(false);
  }
  if (actionMenuKey !== null && effectiveActionMenuKey === null) {
    setActionMenuKey(null);
  }
  if (renameTarget !== null && effectiveRenameTarget === null) {
    setRenameTarget(null);
  }

  const anyOverlayOpen =
    effectiveOriginMenuOpen ||
    effectiveActionMenuKey !== null ||
    effectiveRenameTarget !== null;
  useNativeBrowserOcclusion(anyOverlayOpen);

  const handleLoadEarlier = () => {
    setVisibleQuietLimit((prev) => prev + quietPageSize);
    onLoadMoreQuiet?.();
  };

  const handleClearFilters = () => {
    setQuery('');
    setSelectedOriginKey(null);
  };

  /** 清除按钮卸载前将焦点安全归还给来源筛选触发器，避免焦点跌回 document.body。 */
  const handleClearOrigin = () => {
    setSelectedOriginKey(null);
    originTriggerRef.current?.focus();
  };

  const handleRequestRename = onRenameSession
    ? (session: SessionThumbnailItem) => {
        setActionMenuKey(null);
        setRenameTarget(session);
      }
    : undefined;

  const handleConfirmRename = async (sessionId: string, nextTitle: string) => {
    if (!onRenameSession) return;
    await onRenameSession(sessionId, nextTitle);
  };

  if (!hasAnySessions) {
    return (
      <div
        data-testid="bot-overview-chats-empty"
        className="flex flex-col items-center justify-center gap-3 rounded-[var(--radius-paper)] bg-paper px-6 py-12 text-center shadow-[var(--paper-lift)]"
      >
        <MessageSquare
          aria-hidden="true"
          className="size-6 text-muted-foreground"
        />
        <p className="text-sm font-medium text-foreground">
          {pick({ zh: '还没有会话', en: 'No sessions yet' })}
        </p>
        {onCreateSession ? (
          <button
            type="button"
            data-testid="bot-overview-new-session"
            disabled={isCreatingSession}
            onClick={onCreateSession}
            className="ello-press inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-[var(--radius-md)] bg-primary px-3.5 text-xs font-medium text-primary-foreground transition-[opacity] duration-[120ms] ease-[var(--ease-out)] hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-60"
          >
            {isCreatingSession ? (
              <Loader2 aria-hidden="true" className="size-3.5 animate-spin" />
            ) : (
              <Plus aria-hidden="true" className="size-3.5" />
            )}
            <span>{pick({ zh: '新建会话', en: 'New session' })}</span>
          </button>
        ) : null}
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-4">
      {/* 上半区：横向固定主对话缩略图（home 292×150）+ 活跃会话缩略图（active 220×136） */}
      {homeSession || activeSessions.length > 0 ? (
        <section
          aria-label={pick({
            zh: '主对话与活跃会话',
            en: 'Home and active sessions',
          })}
          data-testid="bot-overview-active-strip"
          className="-mx-2 -mb-2 flex items-end gap-3.5 overflow-x-auto px-2 pt-2 pb-3"
        >
          {homeSession ? (
            <SessionThumbnailCard
              session={homeSession}
              size="home"
              onOpen={onOpenSession}
              onOpenItem={onOpenItem}
            />
          ) : null}
          {activeSessions.map((session) => {
            const cardMenuKey = `card:${session.id}`;
            const isMenuOpen = effectiveActionMenuKey === cardMenuKey;
            const isPending = pendingSessionIds?.has(session.id) ?? false;
            const resolvedTitle =
              session.title.trim() ||
              pick({ zh: '未命名会话', en: 'Untitled session' });

            if (!hasCardMutationActions) {
              return (
                <SessionThumbnailCard
                  key={session.id}
                  session={session}
                  size="active"
                  onOpen={onOpenSession}
                  onOpenItem={onOpenItem}
                />
              );
            }

            return (
              <div
                key={session.id}
                className="group/active-card relative flex-none"
              >
                <SessionThumbnailCard
                  session={session}
                  size="active"
                  onOpen={onOpenSession}
                  onOpenItem={onOpenItem}
                />
                <div
                  className={cn(
                    'absolute top-2 right-2 z-10 transition-opacity duration-[120ms] ease-[var(--ease-out)]',
                    isMenuOpen
                      ? 'pointer-events-auto opacity-100'
                      : 'pointer-events-none opacity-0 group-focus-within/active-card:pointer-events-auto group-focus-within/active-card:opacity-100 pointer-hover:group-hover/active-card:pointer-events-auto pointer-hover:group-hover/active-card:opacity-100',
                  )}
                >
                  <SessionActionsMenu
                    session={session}
                    resolvedTitle={resolvedTitle}
                    testIdPrefix="bot-overview-card-session"
                    open={isMenuOpen}
                    pending={isPending}
                    onOpenChange={(nextOpen) => {
                      setActionMenuKey(nextOpen ? cardMenuKey : null);
                    }}
                    onOpenBeside={onOpenBeside}
                    onOpenItem={onOpenItem}
                    onRequestRename={handleRequestRename}
                    onArchiveSession={onArchiveSession}
                    onDeleteSession={onDeleteSession}
                    triggerClassName="size-6"
                  />
                </div>
              </div>
            );
          })}
        </section>
      ) : null}

      {/* 中部：搜索框 + 轻量单色「来源筛选」下拉触发器 + 可选「新建会话」按钮 */}
      <div className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <div className="flex min-h-[40px] min-w-[200px] flex-1 items-center gap-2 rounded-[var(--radius-xl)] bg-paper px-3 py-1.5 shadow-[var(--paper-lift)] focus-within:ring-1 focus-within:ring-ring">
            <Search
              aria-hidden="true"
              className="size-3.5 shrink-0 text-muted-foreground"
            />
            <input
              type="search"
              value={query}
              onChange={(event) => {
                setQuery(event.target.value);
              }}
              aria-label={pick({ zh: '搜索会话', en: 'Search sessions' })}
              placeholder={pick({
                zh: `搜索 ${searchPlaceholderCount} 个会话`,
                en:
                  searchPlaceholderCount === 1
                    ? 'Search 1 chat'
                    : `Search ${searchPlaceholderCount} chats`,
              })}
              className="min-w-[140px] flex-1 bg-transparent text-sm text-foreground placeholder:text-muted-foreground focus:outline-none"
            />

            {query ? (
              <button
                type="button"
                aria-label={pick({ zh: '清空搜索', en: 'Clear search' })}
                onClick={() => {
                  setQuery('');
                }}
                className="grid size-6 shrink-0 cursor-pointer place-items-center rounded-[var(--radius-sm)] text-muted-foreground transition-[background-color,color] duration-[120ms] ease-[var(--ease-out)] hover:bg-accent hover:text-foreground"
              >
                <X aria-hidden="true" className="size-3.5" />
              </button>
            ) : null}
          </div>

          {originOptions.length > 0 ? (
            <div
              data-slot="bot-overview-origin-filter-group"
              data-active={activeOriginOption ? 'true' : 'false'}
              className={cn(
                'inline-flex h-10 shrink-0 items-center overflow-hidden rounded-[var(--radius-xl)] transition-[background-color,box-shadow] duration-[120ms] ease-[var(--ease-out)]',
                activeOriginOption
                  ? 'bg-foreground/[0.09] text-foreground ring-1 ring-foreground/20 dark:bg-foreground/[0.13] dark:ring-foreground/25'
                  : 'bg-paper text-muted-foreground shadow-[var(--paper-lift)]',
                'has-[:focus-visible]:ring-1 has-[:focus-visible]:ring-ring',
              )}
            >
              <DropdownMenu
                open={effectiveOriginMenuOpen}
                onOpenChange={(nextOpen) => {
                  if (nextOpen) {
                    closeOriginMenuByPointerRef.current = false;
                  }
                  setOriginMenuOpen(nextOpen);
                }}
              >
                <DropdownMenuTrigger asChild>
                  <button
                    ref={originTriggerRef}
                    type="button"
                    data-testid="bot-overview-origin-filter"
                    className={cn(
                      'ello-press inline-flex h-full cursor-pointer items-center gap-1.5 px-3 text-xs font-medium transition-colors duration-[120ms] outline-none focus-visible:bg-foreground/[0.06]',
                      activeOriginOption
                        ? 'rounded-l-[var(--radius-xl)] pr-2.5 text-foreground hover:bg-foreground/[0.05]'
                        : 'rounded-[var(--radius-xl)] text-muted-foreground hover:text-foreground',
                    )}
                  >
                    {activeOriginOption?.kind === 'workflow' ? (
                      <CalendarClock
                        aria-hidden="true"
                        className="size-3.5 shrink-0 text-foreground/75"
                      />
                    ) : activeOriginOption?.kind === 'bot' ? (
                      <CornerDownRight
                        aria-hidden="true"
                        className="size-3.5 shrink-0 text-foreground/75"
                      />
                    ) : (
                      <ListFilter
                        aria-hidden="true"
                        className="size-3.5 shrink-0 text-muted-foreground"
                      />
                    )}
                    <span className="max-w-[160px] truncate">
                      {activeOriginOption
                        ? pick({
                            zh: `来源：${activeOriginOption.label}`,
                            en: `Origin: ${activeOriginOption.label}`,
                          })
                        : pick({ zh: '来源：全部', en: 'Origin: All' })}
                    </span>
                    <ChevronDown
                      aria-hidden="true"
                      className="size-3.5 shrink-0 opacity-70"
                    />
                  </button>
                </DropdownMenuTrigger>

                <DropdownMenuContent
                  align="end"
                  className="w-[220px]"
                  onPointerDownOutside={() => {
                    closeOriginMenuByPointerRef.current = true;
                  }}
                  onCloseAutoFocus={(event) => {
                    if (closeOriginMenuByPointerRef.current) {
                      closeOriginMenuByPointerRef.current = false;
                      event.preventDefault();
                    }
                  }}
                >
                  <DropdownMenuRadioGroup
                    value={activeOriginKey ?? ALL_ORIGINS_RADIO_VALUE}
                    onValueChange={(nextValue) => {
                      setSelectedOriginKey(
                        nextValue === ALL_ORIGINS_RADIO_VALUE
                          ? null
                          : nextValue,
                      );
                    }}
                  >
                    <DropdownMenuRadioItem
                      value={ALL_ORIGINS_RADIO_VALUE}
                      data-testid="bot-overview-origin-option-all"
                      onPointerDown={() => {
                        closeOriginMenuByPointerRef.current = true;
                      }}
                      className="flex cursor-pointer items-center gap-2 text-xs"
                    >
                      <span className="min-w-0 flex-1 truncate">
                        {pick({ zh: '全部来源', en: 'All origins' })}
                      </span>
                    </DropdownMenuRadioItem>

                    {botOriginOptions.length > 0 ? (
                      <>
                        <DropdownMenuSeparator />
                        <DropdownMenuLabel className="px-2 py-1 text-2xs font-medium text-muted-foreground">
                          {pick({ zh: '委派来源', en: 'Delegated from' })}
                        </DropdownMenuLabel>
                        {botOriginOptions.map((option) => (
                          <DropdownMenuRadioItem
                            key={option.key}
                            value={option.key}
                            data-testid={`bot-overview-origin-option-${option.key}`}
                            onPointerDown={() => {
                              closeOriginMenuByPointerRef.current = true;
                            }}
                            className="flex cursor-pointer items-center gap-2 text-xs"
                          >
                            <CornerDownRight
                              aria-hidden="true"
                              className="size-3 shrink-0 text-muted-foreground/75"
                            />
                            <span className="min-w-0 flex-1 truncate">
                              {option.label}
                            </span>
                            <span className="shrink-0 text-2xs text-muted-foreground tabular-nums">
                              {option.count}
                            </span>
                          </DropdownMenuRadioItem>
                        ))}
                      </>
                    ) : null}

                    {workflowOriginOptions.length > 0 ? (
                      <>
                        <DropdownMenuSeparator />
                        <DropdownMenuLabel className="px-2 py-1 text-2xs font-medium text-muted-foreground">
                          {pick({ zh: '自动化', en: 'Automations' })}
                        </DropdownMenuLabel>
                        {workflowOriginOptions.map((option) => (
                          <DropdownMenuRadioItem
                            key={option.key}
                            value={option.key}
                            data-testid={`bot-overview-origin-option-${option.key}`}
                            onPointerDown={() => {
                              closeOriginMenuByPointerRef.current = true;
                            }}
                            className="flex cursor-pointer items-center gap-2 text-xs"
                          >
                            <CalendarClock
                              aria-hidden="true"
                              className="size-3 shrink-0 text-muted-foreground/75"
                            />
                            <span className="min-w-0 flex-1 truncate">
                              {option.label}
                            </span>
                            <span className="shrink-0 text-2xs text-muted-foreground tabular-nums">
                              {option.count}
                            </span>
                          </DropdownMenuRadioItem>
                        ))}
                      </>
                    ) : null}
                  </DropdownMenuRadioGroup>
                </DropdownMenuContent>
              </DropdownMenu>

              {activeOriginOption ? (
                <>
                  <span
                    aria-hidden="true"
                    className="h-4 w-px shrink-0 bg-foreground/15"
                  />
                  <button
                    type="button"
                    data-testid="bot-overview-origin-filter-clear"
                    aria-label={pick({
                      zh: '清除来源筛选',
                      en: 'Clear origin filter',
                    })}
                    onClick={handleClearOrigin}
                    className="inline-flex h-full shrink-0 cursor-pointer items-center justify-center rounded-r-[var(--radius-xl)] px-2.5 text-muted-foreground transition-[background-color,color] duration-[120ms] ease-[var(--ease-out)] outline-none hover:bg-foreground/[0.08] hover:text-foreground focus-visible:bg-foreground/[0.06]"
                  >
                    <X aria-hidden="true" className="size-3.5" />
                  </button>
                </>
              ) : null}
            </div>
          ) : null}

          {onCreateSession ? (
            <button
              type="button"
              data-testid="bot-overview-new-session"
              disabled={isCreatingSession}
              onClick={onCreateSession}
              className="ello-press inline-flex h-10 shrink-0 cursor-pointer items-center gap-1.5 rounded-[var(--radius-xl)] bg-primary px-3.5 text-xs font-medium text-primary-foreground transition-[opacity] duration-[120ms] ease-[var(--ease-out)] outline-none hover:opacity-90 focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-60"
            >
              {isCreatingSession ? (
                <Loader2 aria-hidden="true" className="size-3.5 animate-spin" />
              ) : (
                <Plus aria-hidden="true" className="size-3.5" />
              )}
              <span>{pick({ zh: '新建会话', en: 'New session' })}</span>
            </button>
          ) : null}
        </div>

        {/* 次行：包含已归档勾选 + 筛选重置 */}
        <div className="flex flex-wrap items-center gap-2 px-0.5">
          <label className="inline-flex cursor-pointer items-center gap-1.5 text-xs text-muted-foreground select-none hover:text-foreground">
            <input
              type="checkbox"
              checked={includeArchived}
              onChange={(event) => {
                setIncludeArchived(event.target.checked);
              }}
              className="size-3.5 cursor-pointer rounded-[var(--radius-xs)] accent-primary"
            />
            <span>
              {archivedCount > 0
                ? pick({
                    zh: `包含已归档 (${archivedCount})`,
                    en: `Include archived (${archivedCount})`,
                  })
                : pick({ zh: '包含已归档', en: 'Include archived' })}
            </span>
          </label>

          {isFiltering ? (
            <button
              type="button"
              onClick={handleClearFilters}
              className="ml-auto cursor-pointer rounded-[var(--radius-sm)] px-2 py-0.5 text-xs text-muted-foreground transition-[background-color,color] duration-[120ms] ease-[var(--ease-out)] hover:bg-foreground/[0.06] hover:text-foreground"
            >
              {pick({ zh: '清除筛选', en: 'Clear filters' })}
            </button>
          ) : null}
        </div>
      </div>

      {/* 检索/筛选态命中的活跃会话区 */}
      {isFiltering && filteredActive.length > 0 ? (
        <section className="flex flex-col gap-0.5">
          <h2 className="px-2.5 pb-1 text-xs font-medium text-muted-foreground">
            {pick({ zh: '活跃会话', en: 'Active sessions' })}
          </h2>
          {filteredActive.map((session) => {
            const rowMenuKey = `row:${session.id}`;
            return (
              <QuietSessionRow
                key={session.id}
                session={session}
                now={now}
                menuOpen={effectiveActionMenuKey === rowMenuKey}
                pending={pendingSessionIds?.has(session.id) ?? false}
                onMenuOpenChange={(nextOpen) => {
                  setActionMenuKey(nextOpen ? rowMenuKey : null);
                }}
                onOpenSession={onOpenSession}
                onOpenBeside={onOpenBeside}
                onOpenItem={onOpenItem}
                onRequestRename={handleRequestRename}
                onArchiveSession={onArchiveSession}
                onDeleteSession={onDeleteSession}
              />
            );
          })}
        </section>
      ) : null}

      {/* 下半区：安静会话按日期分组 + 精确「更早的 N 个」增量加载 */}
      {dateBuckets.length > 0 ? (
        <div
          data-testid="bot-overview-quiet-list"
          className="flex flex-col gap-3"
        >
          {dateBuckets.map((bucket) => (
            <section key={bucket.key} className="flex flex-col gap-0.5">
              <h2 className="px-2.5 pb-1 text-xs font-medium text-muted-foreground">
                {bucket.label}
              </h2>
              {bucket.sessions.map((session) => {
                const rowMenuKey = `row:${session.id}`;
                return (
                  <QuietSessionRow
                    key={session.id}
                    session={session}
                    now={now}
                    menuOpen={effectiveActionMenuKey === rowMenuKey}
                    pending={pendingSessionIds?.has(session.id) ?? false}
                    onMenuOpenChange={(nextOpen) => {
                      setActionMenuKey(nextOpen ? rowMenuKey : null);
                    }}
                    onOpenSession={onOpenSession}
                    onOpenBeside={onOpenBeside}
                    onOpenItem={onOpenItem}
                    onRequestRename={handleRequestRename}
                    onArchiveSession={onArchiveSession}
                    onDeleteSession={onDeleteSession}
                  />
                );
              })}
            </section>
          ))}

          {remainingQuietCount > 0 ? (
            <div className="px-2.5 pt-0.5">
              <button
                type="button"
                data-testid="bot-overview-load-earlier"
                onClick={handleLoadEarlier}
                className="ello-press inline-flex h-8 cursor-pointer items-center rounded-[var(--radius-md)] px-2 text-xs font-medium text-muted-foreground tabular-nums transition-[background-color,color] duration-[120ms] ease-[var(--ease-out)] hover:bg-foreground/[0.06] hover:text-foreground"
              >
                {pick({
                  zh: `更早的 ${remainingQuietCount} 个`,
                  en: `${remainingQuietCount} earlier`,
                })}
              </button>
            </div>
          ) : null}
        </div>
      ) : isFiltering && filteredActive.length === 0 ? (
        <div
          data-testid="bot-overview-filter-empty"
          className="flex flex-col items-center justify-center gap-2 rounded-[var(--radius-paper)] bg-paper px-6 py-10 text-center shadow-[var(--paper-lift)]"
        >
          <p className="text-sm text-muted-foreground">
            {pick({ zh: '没有匹配的会话', en: 'No matching sessions' })}
          </p>
          <button
            type="button"
            onClick={handleClearFilters}
            className="ello-press cursor-pointer rounded-[var(--radius-md)] bg-secondary px-3 py-1.5 text-xs font-medium text-secondary-foreground hover:bg-accent"
          >
            {pick({ zh: '清除筛选', en: 'Clear filters' })}
          </button>
        </div>
      ) : null}

      {effectiveRenameTarget ? (
        <RenameSessionDialog
          key={effectiveRenameTarget.id}
          target={effectiveRenameTarget}
          submitting={pendingSessionIds?.has(effectiveRenameTarget.id) ?? false}
          onClose={() => {
            setRenameTarget(null);
          }}
          onSubmit={handleConfirmRename}
        />
      ) : null}
    </div>
  );
}
