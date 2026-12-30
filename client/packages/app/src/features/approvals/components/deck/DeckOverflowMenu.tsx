import {
  ArrowRightLeft,
  Check,
  CheckCircle2,
  CircleDot,
  CircleSlash,
  Copy,
  MoreHorizontal,
  ShieldAlert,
  Trash2,
} from 'lucide-react';
import { useState, type KeyboardEvent } from 'react';

import {
  formatDeckStatusLabel,
  isImeComposingEvent,
  stripLeadingAtPrefix,
  type DeckBotRef,
  type DeckItemStatus,
  type DeckOverflowAction,
} from './deck-types';
import { DeckItemStatusIcon } from './DeckItemStatusIcon';

import { BotAvatar } from '@/components/bot-avatar';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuPortal,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { useI18n } from '@/hooks/use-i18n';
import { copyText } from '@/lib/clipboard';
import { cn } from '@/utils/cn';

/** 由右上角 `⋯` 菜单拉起的内联轻量操作面板类型（绝不嵌套第二层重弹窗）。 */
export type DeckInlineOverflowMode =
  'force_complete' | 'force_cancel' | 'delete';

export interface DeckOverflowMenuProps {
  itemId: string;
  /** 隐藏收进「复制内部引用 ID」的内部标识（默认回退 `itemId`）。 */
  internalRefId?: string | null;
  /** 是否展示工作项运维操作（独立 Inbox 卡仅展示「复制内部引用 ID」）。 */
  showWorkItemActions?: boolean;
  currentStatus: DeckItemStatus;
  currentOwnerBotId: string;
  availableBots?: readonly DeckBotRef[];
  /** 向外同步下拉开关态，供 `DeckDialog` 在菜单开启时优先让 Radix 处理 `Esc`。 */
  onMenuOpenChange?: (open: boolean) => void;
  /** 立即执行的菜单动作（改状态 / 转交 Bot）。 */
  onAction?: (action: DeckOverflowAction) => void;
  /** 需要轻量原因输入或二次确认的动作（由宿主在左栏原位渲染内联条）。 */
  onRequestInlineAction?: (mode: DeckInlineOverflowMode) => void;
  className?: string;
}

const DIRECT_STATUS_OPTIONS: readonly (
  'in_progress' | 'waiting' | 'done' | 'cancelled'
)[] = ['in_progress', 'waiting', 'done', 'cancelled'];

/**
 * 一叠右上角 `⋯` 任务运维菜单（使用 Radix `DropdownMenu`，层级严格高于 `--z-deck`）：
 * - 改状态（进行中 / 等待中 / 标记完成 / 取消），与顶栏共享统一的蓝色进行中语义；
 * - 填原因强制完成 / 强制取消（触发内联轻量原因输入条，不嵌套重弹窗）；
 * - 转交 `owner_bot_id`（目标 Bot 列表均展示纯名，零 `@`）；
 * - 删除任务（触发显式二次确认防误删）。
 */
export function DeckOverflowMenu({
  itemId,
  internalRefId,
  showWorkItemActions = true,
  currentStatus,
  currentOwnerBotId,
  availableBots = [],
  onMenuOpenChange,
  onAction,
  onRequestInlineAction,
  className,
}: DeckOverflowMenuProps) {
  const { locale, pick } = useI18n();
  const refIdToCopy = (internalRefId?.trim() || itemId).trim();

  return (
    <DropdownMenu onOpenChange={onMenuOpenChange}>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          data-testid="deck-overflow-trigger"
          aria-label={pick({ zh: '更多操作', en: 'More actions' })}
          className={cn(
            'ello-press inline-flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground transition-colors hover:bg-paper-inset hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
            className,
          )}
        >
          <MoreHorizontal aria-hidden className="size-4" />
        </button>
      </DropdownMenuTrigger>

      <DropdownMenuContent
        align="end"
        sideOffset={6}
        data-testid="deck-overflow-content"
        className="z-[var(--z-overlay)] w-52"
      >
        <DropdownMenuItem
          data-testid="deck-overflow-copy-ref"
          onSelect={() => {
            void copyText(refIdToCopy, locale);
          }}
        >
          <Copy aria-hidden className="size-3.5" />
          <span>
            {pick({
              zh: '复制内部引用 ID',
              en: 'Copy internal reference ID',
            })}
          </span>
        </DropdownMenuItem>

        {showWorkItemActions ? (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuSub>
              <DropdownMenuSubTrigger data-testid="deck-overflow-status-sub">
                <CircleDot aria-hidden className="size-3.5" />
                <span>{pick({ zh: '更改状态', en: 'Change status' })}</span>
              </DropdownMenuSubTrigger>
              <DropdownMenuPortal>
                <DropdownMenuSubContent className="z-[var(--z-overlay)] w-44">
                  {DIRECT_STATUS_OPTIONS.map((statusOption) => {
                    const isCurrent = currentStatus === statusOption;
                    const label =
                      statusOption === 'done'
                        ? pick({ zh: '标记完成', en: 'Mark done' })
                        : statusOption === 'cancelled'
                          ? pick({ zh: '取消任务', en: 'Cancel task' })
                          : formatDeckStatusLabel(statusOption, locale);
                    return (
                      <DropdownMenuItem
                        key={statusOption}
                        data-testid={`deck-overflow-status-${statusOption}`}
                        disabled={isCurrent}
                        onSelect={() => {
                          onAction?.({
                            type: 'set_status',
                            itemId,
                            status: statusOption,
                          });
                        }}
                      >
                        <DeckItemStatusIcon status={statusOption} />
                        <span className="flex-1 truncate">{label}</span>
                        {isCurrent && (
                          <Check
                            aria-hidden
                            className="size-3.5 shrink-0 text-foreground"
                          />
                        )}
                      </DropdownMenuItem>
                    );
                  })}
                </DropdownMenuSubContent>
              </DropdownMenuPortal>
            </DropdownMenuSub>

            <DropdownMenuItem
              data-testid="deck-overflow-force-complete"
              onSelect={() => {
                onRequestInlineAction?.('force_complete');
              }}
            >
              <CheckCircle2 aria-hidden className="size-3.5" />
              <span>{pick({ zh: '强制完成…', en: 'Force complete…' })}</span>
            </DropdownMenuItem>

            <DropdownMenuItem
              data-testid="deck-overflow-force-cancel"
              onSelect={() => {
                onRequestInlineAction?.('force_cancel');
              }}
            >
              <CircleSlash aria-hidden className="size-3.5" />
              <span>{pick({ zh: '强制取消…', en: 'Force cancel…' })}</span>
            </DropdownMenuItem>

            {availableBots.length > 0 && (
              <>
                <DropdownMenuSeparator />
                <DropdownMenuSub>
                  <DropdownMenuSubTrigger data-testid="deck-overflow-transfer-sub">
                    <ArrowRightLeft aria-hidden className="size-3.5" />
                    <span>{pick({ zh: '转交给', en: 'Transfer to' })}</span>
                  </DropdownMenuSubTrigger>
                  <DropdownMenuPortal>
                    <DropdownMenuSubContent className="z-[var(--z-overlay)] w-48">
                      {availableBots.map((bot) => {
                        const pureName = stripLeadingAtPrefix(bot.name);
                        const isCurrentOwner = bot.id === currentOwnerBotId;
                        return (
                          <DropdownMenuItem
                            key={bot.id}
                            data-testid={`deck-overflow-transfer-${bot.id}`}
                            disabled={isCurrentOwner}
                            onSelect={() => {
                              onAction?.({
                                type: 'transfer_owner',
                                itemId,
                                targetBotId: bot.id,
                              });
                            }}
                          >
                            <BotAvatar
                              botId={bot.id}
                              avatar={bot.avatar}
                              name={pureName}
                              size="2xs"
                            />
                            <span className="min-w-0 flex-1 truncate">
                              {pureName}
                            </span>
                            {isCurrentOwner && (
                              <Check
                                aria-hidden
                                className="size-3.5 shrink-0 text-foreground"
                              />
                            )}
                          </DropdownMenuItem>
                        );
                      })}
                    </DropdownMenuSubContent>
                  </DropdownMenuPortal>
                </DropdownMenuSub>
              </>
            )}

            <DropdownMenuSeparator />

            <DropdownMenuItem
              variant="destructive"
              data-testid="deck-overflow-delete"
              onSelect={() => {
                onRequestInlineAction?.('delete');
              }}
            >
              <Trash2 aria-hidden className="size-3.5" />
              <span>{pick({ zh: '删除任务', en: 'Delete task' })}</span>
            </DropdownMenuItem>
          </>
        ) : null}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

export interface DeckInlineOverflowPanelProps {
  mode: DeckInlineOverflowMode;
  itemId: string;
  itemTitle: string;
  onConfirm: (action: DeckOverflowAction) => void;
  onCancel: () => void;
}

/**
 * 内联轻量原因输入与防误删二次确认面板：
 * 直接嵌于一叠左栏顶部，严禁叠出第二层重模态弹窗。
 */
export function DeckInlineOverflowPanel({
  mode,
  itemId,
  itemTitle,
  onConfirm,
  onCancel,
}: DeckInlineOverflowPanelProps) {
  const { pick } = useI18n();
  const [reason, setReason] = useState('');

  if (mode === 'delete') {
    return (
      <div
        role="region"
        aria-label={pick({ zh: '确认删除任务', en: 'Confirm task deletion' })}
        data-testid="deck-inline-delete-confirm"
        className="ello-enter-morph flex flex-col gap-2 rounded-[var(--radius-lg)] border border-destructive/45 bg-paper-inset px-3 py-2.5"
      >
        <div className="flex items-start gap-2 text-xs font-medium text-foreground">
          <ShieldAlert
            aria-hidden
            className="mt-0.5 size-4 shrink-0 text-destructive"
          />
          <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words">
            {pick({
              zh: `确认删除「${itemTitle}」？`,
              en: `Delete "${itemTitle}"?`,
            })}
          </span>
        </div>
        <div className="flex items-center justify-end gap-1.5">
          <button
            type="button"
            data-testid="deck-inline-cancel-btn"
            onClick={onCancel}
            className="ello-press inline-flex h-[26px] cursor-pointer items-center rounded-[var(--radius-sm)] border border-[var(--deck-inset-border)] bg-paper px-2.5 text-xs font-medium text-foreground transition-colors hover:bg-foreground/[0.045] focus-visible:outline-2 focus-visible:outline-ring"
          >
            {pick({ zh: '取消', en: 'Cancel' })}
          </button>
          <button
            type="button"
            data-testid="deck-inline-confirm-delete-btn"
            onClick={() => {
              onConfirm({ type: 'delete', itemId });
            }}
            className="ello-press inline-flex h-[26px] cursor-pointer items-center rounded-[var(--radius-sm)] bg-destructive px-2.5 text-xs font-medium text-destructive-foreground transition-opacity hover:opacity-90 focus-visible:outline-2 focus-visible:outline-ring"
          >
            {pick({ zh: '确认删除', en: 'Delete' })}
          </button>
        </div>
      </div>
    );
  }

  const isForceComplete = mode === 'force_complete';
  const trimmedReason = reason.trim();

  const submitReason = () => {
    if (!trimmedReason) return;
    onConfirm({
      type: isForceComplete ? 'force_complete' : 'force_cancel',
      itemId,
      reason: trimmedReason,
    });
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (isImeComposingEvent(event.nativeEvent) || event.repeat) return;
    if (event.key !== 'Enter') return;
    event.preventDefault();
    submitReason();
  };

  const placeholder = isForceComplete
    ? pick({
        zh: '填写强制完成原因…',
        en: 'Enter reason to force complete…',
      })
    : pick({
        zh: '填写强制取消原因…',
        en: 'Enter reason to force cancel…',
      });

  return (
    <div
      data-testid={`deck-inline-${mode}-panel`}
      className="ello-enter-morph flex flex-col gap-2 rounded-[var(--radius-lg)] border border-[var(--deck-inset-border)] bg-paper-inset px-3 py-2.5"
    >
      <input
        type="text"
        autoFocus
        value={reason}
        data-testid="deck-inline-reason-input"
        aria-label={placeholder}
        placeholder={placeholder}
        onChange={(event) => {
          setReason(event.target.value);
        }}
        onKeyDown={handleKeyDown}
        className="h-8 w-full rounded-[var(--radius-sm)] border border-input bg-paper px-2.5 text-xs text-foreground outline-none placeholder:text-muted-foreground focus-visible:ring-2 focus-visible:ring-ring"
      />
      <div className="flex items-center justify-end gap-1.5">
        <button
          type="button"
          data-testid="deck-inline-cancel-btn"
          onClick={onCancel}
          className="ello-press inline-flex h-[26px] cursor-pointer items-center rounded-[var(--radius-sm)] border border-[var(--deck-inset-border)] bg-paper px-2.5 text-xs font-medium text-foreground transition-colors hover:bg-foreground/[0.045] focus-visible:outline-2 focus-visible:outline-ring"
        >
          {pick({ zh: '取消', en: 'Cancel' })}
        </button>
        <button
          type="button"
          disabled={!trimmedReason}
          data-testid="deck-inline-confirm-reason-btn"
          onClick={submitReason}
          className={cn(
            'ello-press inline-flex h-[26px] cursor-pointer items-center rounded-[var(--radius-sm)] px-2.5 text-xs font-medium transition-opacity hover:opacity-90 focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed disabled:opacity-45',
            isForceComplete
              ? 'bg-primary text-primary-foreground'
              : 'bg-destructive text-destructive-foreground',
          )}
        >
          {isForceComplete
            ? pick({ zh: '强制完成', en: 'Force complete' })
            : pick({ zh: '强制取消', en: 'Force cancel' })}
        </button>
      </div>
    </div>
  );
}
