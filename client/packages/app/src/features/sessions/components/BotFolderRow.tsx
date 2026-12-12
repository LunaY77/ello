import {
  BellOff,
  Bot as BotIcon,
  CheckCheck,
  ChevronRight,
  Folder,
  FolderMinus,
  FolderOpen,
  MoreHorizontal,
  Pencil,
  Plus,
} from 'lucide-react';
import {
  memo,
  useEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type PointerEvent,
  type ReactNode,
} from 'react';

import type { BotFolderRollup } from '../model/sidebar-state';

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
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import type { BotFolderView } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface BotFolderRowProps {
  folder: BotFolderView;
  expanded: boolean;
  rollup: BotFolderRollup;
  /** 文件夹内成员总数（含当前被置顶到顶部的成员），用于区分「暂无 Bot」与「已置顶」。 */
  totalMemberCount: number;
  /** 当前展示的未置顶子成员数（受搜索过滤影响）。 */
  visibleMemberCount: number;
  /** 是否处于原地重命名态（也支持外部通过菜单或新建触发）。 */
  editing?: boolean;
  /** 正在拖拽 Bot 悬停于此文件夹上方（1.5px 高亮描边）。 */
  isDropTarget?: boolean;
  /** 正在拖拽本文件夹排序（源行降透明度）。 */
  isDragging?: boolean;
  /** 拖拽文件夹排序时的上下插入指示线。 */
  dropIndicator?: 'before' | 'after' | null;
  onToggleExpand: () => void;
  onStartRename: () => void;
  onCommitRename: (nextName: string) => void;
  onCancelRename: () => void;
  onNewBotHere: () => void;
  onMarkAllRead: () => void;
  onUngroup: () => void;
  onDragPointerDown?: (event: PointerEvent<HTMLDivElement>) => void;
  /** 展开时渲染于 1px 纵向引导线内的子 Bot 列表。 */
  children?: ReactNode;
}

export interface InlineFolderCreateRowProps {
  defaultName: string;
  onCommit: (name: string) => void;
  onCancel: () => void;
}

function formatCompactCount(count: number): string {
  return count > 99 ? '99+' : String(count);
}

/** 顶部原地新建文件夹 30px 输入行（零模态框，自动聚焦全选，Enter/blur 保存，Esc 撤销）。 */
export function InlineFolderCreateRow({
  defaultName,
  onCommit,
  onCancel,
}: InlineFolderCreateRowProps) {
  const { t } = useI18n();
  const [draft, setDraft] = useState(defaultName);
  const inputRef = useRef<HTMLInputElement>(null);
  const settledRef = useRef(false);
  const mountedAtRef = useRef(Date.now());

  useEffect(() => {
    mountedAtRef.current = Date.now();
    const focusInput = () => {
      const el = inputRef.current;
      if (!el) return;
      el.focus();
      el.select();
      el.scrollIntoView({ block: 'nearest' });
    };
    focusInput();
    const frame = requestAnimationFrame(focusInput);
    return () => {
      cancelAnimationFrame(frame);
    };
  }, []);

  const commit = () => {
    if (settledRef.current) return;
    settledRef.current = true;
    const trimmed = draft.trim();
    if (trimmed) {
      onCommit(trimmed);
    } else {
      onCancel();
    }
  };

  const handleBlur = () => {
    // 防御 Radix DropdownMenu / ContextMenu 关闭瞬间把焦点拉回触发按钮导致的误提交
    if (Date.now() - mountedAtRef.current < 180) {
      requestAnimationFrame(() => {
        const el = inputRef.current;
        if (!el || settledRef.current) return;
        el.focus();
        el.select();
      });
      return;
    }
    commit();
  };

  const cancel = () => {
    if (settledRef.current) return;
    settledRef.current = true;
    onCancel();
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.nativeEvent.isComposing) return;
    if (event.key === 'Enter') {
      event.preventDefault();
      commit();
    } else if (event.key === 'Escape') {
      event.preventDefault();
      cancel();
    }
  };

  return (
    <div
      data-slot="bot-folder-create-row"
      className="relative flex h-[30px] items-center gap-1 rounded-[6px] bg-accent/55 pr-[6px] pl-[2px]"
    >
      <span
        aria-hidden="true"
        className="flex h-6 w-4 shrink-0 items-center justify-center text-muted-foreground"
      >
        <ChevronRight className="size-3 rotate-90" />
      </span>
      <span
        aria-hidden="true"
        className="flex size-4 shrink-0 items-center justify-center text-foreground/84"
      >
        <FolderOpen className="size-3.5" strokeWidth={1.75} />
      </span>
      <input
        ref={inputRef}
        type="text"
        value={draft}
        maxLength={64}
        aria-label={t('folder.new')}
        data-testid="folder-inline-create-input"
        onChange={(event) => {
          setDraft(event.target.value);
        }}
        onKeyDown={handleKeyDown}
        onBlur={handleBlur}
        className="h-[22px] min-w-0 flex-1 rounded-[5px] border border-ring bg-background px-1.5 text-[12.5px] leading-none font-medium text-foreground outline-none"
      />
    </div>
  );
}

/**
 * 左侧栏 30px 单层 Bot 文件夹行（`BotFolderRow`）。
 * - 16px 旋转箭头槽中心与顶层 `BotRow` 箭头及展开态 `1px` 纵向引导线严格落于 `10.0px`（`0.0px` 共轴）；
 * - 折叠态右端按优先级聚合运行呼吸点、`7px` Needs you 琥珀点+计数、单色未读徽标、静音计数或成员数；展开态自动隐藏全部聚合标；
 * - 支持 CSS Grid `0fr -> 1fr` 平滑展收、双击/菜单原地重命名、原生 Pointer 拖拽排序与拖放目标高亮。
 */
export const BotFolderRow = memo(function BotFolderRow({
  folder,
  expanded,
  rollup,
  totalMemberCount,
  visibleMemberCount,
  editing = false,
  isDropTarget = false,
  isDragging = false,
  dropIndicator = null,
  onToggleExpand,
  onStartRename,
  onCommitRename,
  onCancelRename,
  onNewBotHere,
  onMarkAllRead,
  onUngroup,
  onDragPointerDown,
  children,
}: BotFolderRowProps) {
  const { t } = useI18n();
  const [menuOpen, setMenuOpen] = useState(false);
  const [draft, setDraft] = useState(folder.name);
  const inputRef = useRef<HTMLInputElement>(null);
  const settledRef = useRef(false);
  const editStartedAtRef = useRef(0);
  const skipMenuFocusRestoreRef = useRef(false);

  useEffect(() => {
    if (!editing) return;
    settledRef.current = false;
    editStartedAtRef.current = Date.now();
    setDraft(folder.name);
    const frame = requestAnimationFrame(() => {
      const el = inputRef.current;
      if (!el) return;
      el.focus();
      el.select();
    });
    return () => {
      cancelAnimationFrame(frame);
    };
  }, [editing, folder.name]);

  const commitRename = () => {
    if (settledRef.current) return;
    settledRef.current = true;
    const trimmed = draft.trim();
    if (trimmed && trimmed !== folder.name) {
      onCommitRename(trimmed);
    } else {
      onCancelRename();
    }
  };

  const handleRenameBlur = () => {
    if (Date.now() - editStartedAtRef.current < 180) {
      requestAnimationFrame(() => {
        const el = inputRef.current;
        if (!el || settledRef.current) return;
        el.focus();
        el.select();
      });
      return;
    }
    commitRename();
  };

  const cancelRename = () => {
    if (settledRef.current) return;
    settledRef.current = true;
    setDraft(folder.name);
    onCancelRename();
  };

  const handleRenameKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.nativeEvent.isComposing) return;
    if (event.key === 'Enter') {
      event.preventDefault();
      commitRename();
    } else if (event.key === 'Escape') {
      event.preventDefault();
      cancelRename();
    }
  };

  const hasCollapsedUnmutedUnread = !expanded && rollup.unmutedUnreadTotal > 0;
  const activeCollapsed = !expanded && rollup.hasActive;
  const totalUnread = rollup.unmutedUnreadTotal + rollup.mutedUnreadTotal;
  const hasAnyRollupIndicator =
    rollup.runningCount > 0 ||
    rollup.needsYouTotal > 0 ||
    rollup.unmutedUnreadTotal > 0 ||
    rollup.mutedUnreadTotal > 0 ||
    rollup.memberCount > 0;

  const renderMenuItems = (variant: 'dropdown' | 'context') => {
    const Item = variant === 'dropdown' ? DropdownMenuItem : ContextMenuItem;
    const Sep =
      variant === 'dropdown' ? DropdownMenuSeparator : ContextMenuSeparator;

    return (
      <>
        <Item
          data-testid={`folder-menu-rename-${folder.id}`}
          onSelect={() => {
            skipMenuFocusRestoreRef.current = true;
            onStartRename();
          }}
        >
          <Pencil aria-hidden="true" />
          {t('folder.rename')}
        </Item>
        <Item
          data-testid={`folder-menu-new-bot-${folder.id}`}
          onSelect={() => {
            onNewBotHere();
          }}
        >
          <BotIcon aria-hidden="true" />
          {t('folder.newBotHere')}
        </Item>
        <Item
          disabled={totalUnread === 0}
          data-testid={`folder-menu-mark-read-${folder.id}`}
          onSelect={() => {
            if (totalUnread > 0) {
              onMarkAllRead();
            }
          }}
        >
          <CheckCheck aria-hidden="true" />
          {t('folder.markAllRead')}
        </Item>
        <Sep />
        <Item
          variant="destructive"
          data-testid={`folder-menu-ungroup-${folder.id}`}
          onSelect={() => {
            onUngroup();
          }}
        >
          <FolderMinus aria-hidden="true" />
          {t('folder.ungroup')}
        </Item>
      </>
    );
  };

  return (
    <div
      data-slot="bot-folder-block"
      data-folder-block-id={folder.id}
      data-folder-expanded={expanded ? 'true' : 'false'}
      data-drop-target={isDropTarget ? 'true' : 'false'}
      className={cn(
        'relative rounded-[7px] transition-[background-color,box-shadow] duration-[180ms] ease-out motion-reduce:transition-none',
        isDropTarget &&
          'bg-[color-mix(in_srgb,var(--foreground)_6%,var(--sidebar))] shadow-[inset_0_0_0_1.5px_color-mix(in_srgb,var(--ring)_80%,transparent)]',
        isDragging && 'opacity-40',
      )}
    >
      {/* 文件夹拖拽重排水平插入线 + 左侧 6px 锚点圆 */}
      {dropIndicator === 'before' ? (
        <span
          aria-hidden="true"
          data-slot="folder-drop-line"
          className="pointer-events-none absolute inset-x-1.5 -top-[1px] z-20 h-[2px] rounded-full bg-foreground/75 before:absolute before:-top-[2px] before:-left-[2px] before:size-[6px] before:rounded-full before:bg-foreground before:content-['']"
        />
      ) : null}
      {dropIndicator === 'after' ? (
        <span
          aria-hidden="true"
          data-slot="folder-drop-line"
          className="pointer-events-none absolute inset-x-1.5 -bottom-[1px] z-20 h-[2px] rounded-full bg-foreground/75 before:absolute before:-top-[2px] before:-left-[2px] before:size-[6px] before:rounded-full before:bg-foreground before:content-['']"
        />
      ) : null}

      <ContextMenu>
        <ContextMenuTrigger asChild>
          <div
            data-slot="bot-folder-row"
            data-folder-id={folder.id}
            data-folder-name={folder.name}
            data-folder-expanded={expanded ? 'true' : 'false'}
            onPointerDown={editing ? undefined : onDragPointerDown}
            className={cn(
              'group/folder relative flex h-[30px] items-center gap-1 rounded-[6px] pr-[6px] pl-[2px] text-sidebar-foreground transition-[background-color,color,transform] duration-[150ms] ease-[var(--ease-out)] select-none motion-reduce:transform-none motion-reduce:transition-none',
              !editing && 'cursor-pointer active:scale-[0.988]',
              menuOpen
                ? 'bg-accent/70'
                : activeCollapsed
                  ? 'bg-accent/65'
                  : '[@media(hover:hover)_and_(pointer:fine)]:hover:bg-accent/60',
            )}
          >
            {editing ? (
              <div className="flex min-w-0 flex-1 items-center gap-1">
                {/* 16×24px 旋转箭头槽：2px + 8px = 10.0px 与顶层 BotRow 箭头 0.0px 共轴 */}
                <span
                  aria-hidden="true"
                  className="flex h-6 w-4 shrink-0 items-center justify-center rounded-[4px] text-muted-foreground"
                >
                  <ChevronRight
                    className={cn(
                      'size-3 transition-transform duration-[160ms] ease-[var(--ease-out)] motion-reduce:transition-none',
                      expanded && 'rotate-90',
                    )}
                  />
                </span>
                {/* 16×16px 文件夹微标槽（14px Folder / FolderOpen） */}
                <span
                  aria-hidden="true"
                  className="flex size-4 shrink-0 items-center justify-center text-foreground/84"
                >
                  {expanded ? (
                    <FolderOpen className="size-3.5" strokeWidth={1.75} />
                  ) : (
                    <Folder className="size-3.5" strokeWidth={1.75} />
                  )}
                </span>
                <input
                  ref={inputRef}
                  type="text"
                  value={draft}
                  maxLength={64}
                  data-no-drag="true"
                  data-testid={`folder-rename-input-${folder.id}`}
                  aria-label={t('folder.rename')}
                  onClick={(event) => {
                    event.stopPropagation();
                  }}
                  onChange={(event) => {
                    setDraft(event.target.value);
                  }}
                  onKeyDown={handleRenameKeyDown}
                  onBlur={handleRenameBlur}
                  className="h-[22px] min-w-0 flex-1 rounded-[5px] border border-ring bg-background px-1.5 text-[12.5px] leading-none font-medium text-foreground outline-none"
                />
              </div>
            ) : (
              <button
                type="button"
                data-slot="bot-folder-toggle"
                aria-expanded={expanded}
                onClick={onToggleExpand}
                className="flex h-full min-w-0 flex-1 cursor-pointer items-center gap-1 rounded-[5px] text-left outline-none focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring"
              >
                {/* 16×24px 旋转箭头槽：2px + 8px = 10.0px 与顶层 BotRow 箭头 0.0px 共轴 */}
                <span
                  aria-hidden="true"
                  className="flex h-6 w-4 shrink-0 items-center justify-center rounded-[4px] text-muted-foreground"
                >
                  <ChevronRight
                    className={cn(
                      'size-3 transition-transform duration-[160ms] ease-[var(--ease-out)] motion-reduce:transition-none',
                      expanded && 'rotate-90',
                    )}
                  />
                </span>

                {/* 16×16px 文件夹微标槽（14px Folder / FolderOpen） */}
                <span
                  aria-hidden="true"
                  className={cn(
                    'flex size-4 shrink-0 items-center justify-center transition-colors duration-[180ms]',
                    hasCollapsedUnmutedUnread
                      ? 'text-foreground/84'
                      : 'text-muted-foreground group-hover/folder:text-foreground/84',
                  )}
                >
                  {expanded ? (
                    <FolderOpen className="size-3.5" strokeWidth={1.75} />
                  ) : (
                    <Folder className="size-3.5" strokeWidth={1.75} />
                  )}
                </span>

                <span
                  onDoubleClick={(event) => {
                    event.stopPropagation();
                    onStartRename();
                  }}
                  className={cn(
                    'min-w-0 flex-1 truncate pl-[1px] text-[12.5px] leading-[1.25]',
                    hasCollapsedUnmutedUnread
                      ? 'font-semibold text-foreground'
                      : activeCollapsed
                        ? 'font-medium text-foreground'
                        : 'font-medium text-foreground/84 group-hover/folder:text-foreground',
                  )}
                >
                  {folder.name}
                </span>

                {/* 折叠态静息聚合指示（展开态、编辑态与 Hover/Menu 态自动隐藏，零重复与零宽度抖动） */}
                {!expanded && hasAnyRollupIndicator ? (
                  <span
                    data-slot="folder-rollup"
                    className={cn(
                      'flex shrink-0 items-center gap-[6px] pl-1',
                      menuOpen
                        ? 'hidden'
                        : 'group-hover/folder:hidden group-has-[:focus-visible]/folder:hidden',
                    )}
                  >
                    {rollup.runningCount > 0 ? (
                      <span
                        aria-hidden="true"
                        data-slot="folder-rollup-running"
                        className="size-[6px] shrink-0 animate-breathe rounded-full bg-running motion-reduce:animate-none"
                      />
                    ) : null}

                    {rollup.needsYouTotal > 0 ? (
                      <span
                        data-slot="folder-rollup-needs-you"
                        className="inline-flex shrink-0 items-center gap-1 text-[11px] leading-none font-semibold text-[var(--warning)] tabular-nums"
                      >
                        <span
                          aria-hidden="true"
                          className="size-[7px] shrink-0 rounded-full bg-warning-dot"
                        />
                        <span>{formatCompactCount(rollup.needsYouTotal)}</span>
                      </span>
                    ) : rollup.unmutedUnreadTotal > 0 ? (
                      <span
                        data-slot="folder-rollup-unread"
                        className="inline-flex h-4 min-w-4 shrink-0 items-center justify-center rounded-[4px] bg-foreground/8 px-1 text-[11px] leading-none font-semibold text-foreground/82 tabular-nums"
                      >
                        {formatCompactCount(rollup.unmutedUnreadTotal)}
                      </span>
                    ) : rollup.mutedUnreadTotal > 0 ? (
                      <span
                        data-slot="folder-rollup-muted"
                        className="inline-flex shrink-0 items-center gap-[3px] text-[11px] leading-none text-muted-foreground tabular-nums"
                      >
                        <BellOff aria-hidden="true" className="size-[11px]" />
                        <span>
                          {formatCompactCount(rollup.mutedUnreadTotal)}
                        </span>
                      </span>
                    ) : rollup.runningCount === 0 && rollup.memberCount > 0 ? (
                      <span
                        data-slot="folder-rollup-count"
                        className="text-[11px] leading-none text-muted-foreground tabular-nums"
                      >
                        {rollup.memberCount}
                      </span>
                    ) : null}
                  </span>
                ) : null}
              </button>
            )}

            {/* Hover / Focus-within / MenuOpen 双快捷按钮（22×22px，静息占宽 0px，与左侧主触发器为兄弟关系，零嵌套交互） */}
            {!editing ? (
              <div
                data-no-drag="true"
                onClick={(event) => {
                  event.stopPropagation();
                }}
                className={cn(
                  'shrink-0 items-center gap-0.5',
                  menuOpen
                    ? 'flex'
                    : 'hidden group-hover/folder:flex group-has-[:focus-visible]/folder:flex [@media(pointer:coarse)]:flex',
                )}
              >
                <Tooltip>
                  <TooltipTrigger asChild>
                    <button
                      type="button"
                      data-no-drag="true"
                      data-testid={`folder-new-bot-${folder.id}`}
                      aria-label={`${t('folder.newBotHere')} ${folder.name}`}
                      onClick={(event) => {
                        event.stopPropagation();
                        onNewBotHere();
                      }}
                      className="flex size-[22px] items-center justify-center rounded-[5px] text-muted-foreground transition-[background-color,color,transform] duration-[120ms] ease-[var(--ease-out)] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring active:scale-95 motion-reduce:transform-none"
                    >
                      <Plus aria-hidden="true" className="size-[13px]" />
                    </button>
                  </TooltipTrigger>
                  <TooltipContent>{t('folder.newBotHere')}</TooltipContent>
                </Tooltip>

                <DropdownMenu open={menuOpen} onOpenChange={setMenuOpen}>
                  <DropdownMenuTrigger asChild>
                    <button
                      type="button"
                      data-no-drag="true"
                      data-testid={`folder-more-${folder.id}`}
                      aria-label={`${t('folder.moreActions')} ${folder.name}`}
                      onClick={(event) => {
                        event.stopPropagation();
                      }}
                      className={cn(
                        'flex size-[22px] items-center justify-center rounded-[5px] text-muted-foreground transition-[background-color,color,transform] duration-[120ms] ease-[var(--ease-out)] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring active:scale-95 motion-reduce:transform-none',
                        menuOpen && 'bg-accent text-foreground',
                      )}
                    >
                      <MoreHorizontal
                        aria-hidden="true"
                        className="size-[14px]"
                      />
                    </button>
                  </DropdownMenuTrigger>
                  <DropdownMenuContent
                    align="end"
                    className="w-48"
                    onCloseAutoFocus={(event) => {
                      if (skipMenuFocusRestoreRef.current) {
                        event.preventDefault();
                        skipMenuFocusRestoreRef.current = false;
                      }
                    }}
                    onClick={(event) => {
                      event.stopPropagation();
                    }}
                  >
                    {renderMenuItems('dropdown')}
                  </DropdownMenuContent>
                </DropdownMenu>
              </div>
            ) : null}
          </div>
        </ContextMenuTrigger>

        <ContextMenuContent
          className="w-48"
          onCloseAutoFocus={(event) => {
            if (skipMenuFocusRestoreRef.current) {
              event.preventDefault();
              skipMenuFocusRestoreRef.current = false;
            }
          }}
        >
          {renderMenuItems('context')}
        </ContextMenuContent>
      </ContextMenu>

      {/* CSS Grid 0fr -> 1fr 平滑展收容器 + 0.0px 共轴 1px 纵向引导线（折叠态 inert + invisible 防止键盘聚焦隐藏子元素） */}
      <div
        inert={!expanded}
        className={cn(
          'grid transition-[grid-template-rows] duration-200 ease-[var(--ease-out)] motion-reduce:transition-none',
          expanded ? 'grid-rows-[1fr]' : 'grid-rows-[0fr]',
        )}
      >
        <div
          className={cn(
            'overflow-hidden transition-[opacity,visibility] duration-150 ease-[var(--ease-out)] motion-reduce:transition-none',
            expanded
              ? 'visible opacity-100'
              : 'pointer-events-none invisible opacity-0',
          )}
        >
          <div
            data-slot="bot-folder-children"
            className="mt-0.5 mb-1 ml-[9.5px] flex flex-col gap-0.5 border-l border-border pl-[6px]"
          >
            {visibleMemberCount > 0 ? (
              children
            ) : totalMemberCount > 0 ? (
              <div
                data-slot="folder-pinned-above-hint"
                className="flex h-[26px] items-center px-2 text-[11.5px] text-muted-foreground"
              >
                {t('folder.pinnedAbove')}
              </div>
            ) : (
              <div
                data-slot="folder-empty-hint"
                className="flex h-[26px] items-center px-2 text-[11.5px] text-muted-foreground"
              >
                {t('folder.empty')}
              </div>
            )}
          </div>
        </div>
      </div>
    </div>
  );
});
