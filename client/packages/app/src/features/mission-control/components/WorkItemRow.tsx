import { ChevronDown, ChevronRight, CornerDownRight, Lock } from 'lucide-react';
import type { MouseEvent } from 'react';

import {
  computeProgressMetrics,
  formatShortItemId,
  isTerminalWorkItemStatus,
  type MissionControlRowEntry,
} from '../model/work-item-helpers';

import { ProgressRing } from './ProgressRing';
import { WorkItemPrBadge } from './WorkItemPrBadge';
import { WorkItemStatusGlyph } from './WorkItemStatusGlyph';

import { BotAvatar } from '@/components/bot-avatar';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  formatCompactAge,
  formatWorkItemNum,
  pureBotName,
} from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface WorkItemRowProps {
  entry: MissionControlRowEntry;
  ownerBot?: Bot;
  isSelected: boolean;
  /** 右侧抽屉展开且聚焦某行时启用 Spotlight 轻降噪（其余行 opacity 0.56，hover 回 1）。 */
  hasSpotlightFocus: boolean;
  isExpanded: boolean;
  hasChildren: boolean;
  onToggleExpand: (itemId: string) => void;
  onSelect: (entry: MissionControlRowEntry) => void;
  rowRef?: (el: HTMLElement | null) => void;
}

/**
 * Mission Control 2 层父子协作树行（严格零 `@` 前缀、严禁点击改状态）：
 * - 父项：`min-h-[38px] px-2 rounded-[8px]`，展开箭头（独立 `stopPropagation`）+ 状态图标 + `#编号` + 截断标题 + 进度环 + 纯名 `owner` + 相对时间；
 * - 委派子项：`min-h-[34px] relative`，左侧 `1px` L 形连续连线（非末项 `-top-[2px] bottom-0`，末项 `-top-[2px] h-[19px]` 无悬尾），
 *   行内呈 `{origin} → {owner}` 纯名；点击父行或子行整行永远只 Spotlight 聚焦并打开该项自己的 `ItemDetail`。
 */
export function WorkItemRow({
  entry,
  ownerBot,
  isSelected,
  hasSpotlightFocus,
  isExpanded,
  hasChildren,
  onToggleExpand,
  onSelect,
  rowRef,
}: WorkItemRowProps) {
  const { t, pick } = useI18n();
  const { item, variant, isLastChild, parentTitle } = entry;
  const terminal = isTerminalWorkItemStatus(item.status);
  const progress = computeProgressMetrics(item.progress);
  const blockedCount = item.blocked_by_item_ids.length;
  const firstBlocker = item.blocked_by_item_ids[0];
  const ownerName = pureBotName(item.owner_bot_name || item.owner_bot_id);
  const originName = pureBotName(item.origin_bot_name);
  const itemNum = formatWorkItemNum(item.id);
  const compactAge = formatCompactAge(item.updated_at);

  const handleToggle = (event: MouseEvent<HTMLButtonElement>) => {
    event.stopPropagation();
    onToggleExpand(item.id);
  };

  const blockedPill =
    blockedCount > 0 && firstBlocker ? (
      <Tooltip>
        <TooltipTrigger asChild>
          <span
            data-slot="mc-blocked-pill"
            className="inline-flex h-[18px] shrink-0 items-center gap-1 rounded-[4px] border border-border bg-secondary px-1.5 font-mono text-[10.5px] text-muted-foreground tabular-nums"
          >
            <Lock aria-hidden="true" className="size-2.5 shrink-0" />
            <span className="hidden @[680px]/mc-list:inline">
              {t('mc.blockedBy')} #{formatShortItemId(firstBlocker)}
              {blockedCount > 1 ? ` +${blockedCount - 1}` : ''}
            </span>
            <span className="@[680px]/mc-list:hidden">+{blockedCount}</span>
          </span>
        </TooltipTrigger>
        <TooltipContent side="top">
          {pick({
            zh: `被 ${blockedCount} 项前置任务阻塞：${item.blocked_by_item_ids.map((id) => `#${formatShortItemId(id)}`).join(', ')}`,
            en: `Blocked by ${blockedCount} item(s): ${item.blocked_by_item_ids.map((id) => `#${formatShortItemId(id)}`).join(', ')}`,
          })}
        </TooltipContent>
      </Tooltip>
    ) : null;

  const spotlightDimmed = hasSpotlightFocus && !isSelected;

  // WCAG AA >= 4.5:1 Spotlight dimming: row opacity-[0.82] + muted title gives soft background focus
  // while keeping Light/Dark contrast >= 4.5:1 for axe-core verification.
  const spotlightDimClass = spotlightDimmed
    ? 'opacity-[0.82] hover:opacity-100 focus-visible:opacity-100'
    : '';

  const spotlightGlyphDimClass = spotlightDimmed
    ? 'opacity-[0.56] group-hover:opacity-100 group-focus-visible:opacity-100 transition-opacity duration-[150ms] ease-[var(--ease-out)]'
    : '';

  const focusedSurfaceClass = isSelected
    ? 'bg-popover border-border shadow-xs dark:border-[var(--ring)] dark:shadow-none'
    : 'border-transparent hover:bg-accent';

  // ---- Depth-2 delegated child row: 1px L-shaped tree connector ----
  if (variant === 'child') {
    const showRelay = Boolean(originName && originName !== ownerName);
    return (
      <div
        ref={rowRef}
        tabIndex={isSelected ? 0 : -1}
        aria-current={isSelected ? 'true' : undefined}
        data-slot="mc-row"
        data-row-key={entry.rowKey}
        data-item-id={item.id}
        data-row-variant="child"
        onClick={() => {
          onSelect(entry);
        }}
        className="relative mx-1.5 flex min-h-[34px] cursor-pointer items-center outline-none focus-visible:outline-none"
      >
        {/* Continuous vertical stem aligned 0.00px with parent chevron center (left-[16px]) */}
        <span
          aria-hidden="true"
          data-slot="tree-stem"
          data-last={isLastChild ? 'true' : 'false'}
          className={cn(
            'pointer-events-none absolute -top-[2px] left-[16px] w-px bg-border',
            isLastChild ? 'h-[19px]' : 'bottom-0',
          )}
        />
        {/* 16px horizontal L-arm flush to ml-[32px] content box */}
        <span
          aria-hidden="true"
          data-slot="tree-arm"
          className="pointer-events-none absolute top-[17px] left-[16px] h-px w-[16px] bg-border"
        />

        {/* Highlight box strictly inside ml-[32px] so vertical stem is never cut */}
        <div
          data-slot="mc-child-content"
          className={cn(
            /* Owner 覆盖裁决 ②：列表行选中态切换采用 180ms ease 柔和渐变 */
            'group ml-[32px] flex min-h-[32px] min-w-0 flex-1 items-center gap-2 rounded-[7px] border px-2 py-1 text-[12.5px] transition-[background-color,border-color,color,opacity] duration-[180ms] ease-[var(--ease-row)]',
            focusedSurfaceClass,
            spotlightDimClass,
          )}
        >
          <span className={cn('inline-flex shrink-0', spotlightGlyphDimClass)}>
            <WorkItemStatusGlyph
              status={item.status}
              pendingInboxCount={item.pending_inbox_count}
            />
          </span>
          <span className="shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums">
            {itemNum}
          </span>
          <span
            className={cn(
              'min-w-[100px] flex-1 truncate transition-colors',
              terminal || spotlightDimmed
                ? 'text-muted-foreground group-hover:text-foreground'
                : 'text-foreground',
            )}
          >
            {item.title}
          </span>

          {item.github_pr_snapshot && (
            <WorkItemPrBadge snapshot={item.github_pr_snapshot} compact />
          )}

          {blockedPill}

          {progress.total > 0 && (
            <span
              data-slot="mc-grandchild-fraction"
              className="shrink-0 font-mono text-[10.5px] text-muted-foreground tabular-nums"
            >
              {progress.done}/{progress.denom}
            </span>
          )}

          {/* Inline pure-name collaboration relay: origin → owner (ZERO @ prefix!) */}
          <span
            data-slot="mc-child-relay"
            className="inline-flex shrink-0 items-center gap-1 text-[11px] whitespace-nowrap text-muted-foreground"
          >
            {showRelay ? (
              <>
                <span className="hidden max-w-[92px] truncate @[640px]/mc-list:inline">
                  {originName}
                </span>
                <span
                  aria-hidden="true"
                  className="hidden @[640px]/mc-list:inline"
                >
                  →
                </span>
              </>
            ) : null}
            <BotAvatar
              botId={ownerBot?.id ?? item.owner_bot_id}
              avatar={ownerBot?.avatar_ref}
              icon={ownerBot?.icon}
              color={ownerBot?.color}
              name={ownerName}
              size="2xs"
            />
            <span className="max-w-[104px] truncate font-medium text-foreground">
              {ownerName}
            </span>
          </span>

          <span className="shrink-0 text-[11px] text-muted-foreground tabular-nums">
            {compactAge}
          </span>
        </div>
      </div>
    );
  }

  // ---- Parent / Projected / Orphan row ----
  const showBreadcrumb =
    (variant === 'projected' || variant === 'orphan') && Boolean(parentTitle);

  return (
    <div
      ref={rowRef}
      tabIndex={isSelected ? 0 : -1}
      aria-current={isSelected ? 'true' : undefined}
      data-slot="mc-row"
      data-row-key={entry.rowKey}
      data-item-id={item.id}
      data-row-variant={variant}
      onClick={() => {
        onSelect(entry);
      }}
      className={cn(
        /* Owner 覆盖裁决 ②：列表行选中态切换采用 180ms ease 柔和渐变 */
        'group mx-1.5 flex min-h-[38px] cursor-pointer items-center gap-2 rounded-[8px] border px-2 py-1 text-[13px] transition-[background-color,border-color,color,opacity] duration-[180ms] ease-[var(--ease-row)] outline-none focus-visible:ring-1 focus-visible:ring-ring',
        focusedSurfaceClass,
        spotlightDimClass,
      )}
    >
      {/* Expand / Collapse chevron slot (center at left-[16px] from list edge) */}
      <div className="flex w-[14px] shrink-0 items-center justify-center">
        {variant === 'parent' && hasChildren ? (
          <button
            type="button"
            aria-label={isExpanded ? t('mc.collapseRow') : t('mc.expandRow')}
            aria-expanded={isExpanded}
            data-slot="mc-expand-btn"
            onClick={handleToggle}
            className="inline-flex size-5 items-center justify-center rounded text-muted-foreground transition-colors hover:bg-background/70 hover:text-foreground"
          >
            {isExpanded ? (
              <ChevronDown aria-hidden="true" className="size-3.5" />
            ) : (
              <ChevronRight aria-hidden="true" className="size-3.5" />
            )}
          </button>
        ) : null}
      </div>

      {/* Status glyph */}
      <span className={cn('inline-flex shrink-0', spotlightGlyphDimClass)}>
        <WorkItemStatusGlyph
          status={item.status}
          pendingInboxCount={item.pending_inbox_count}
        />
      </span>

      {/* Compact #ID */}
      <span className="shrink-0 font-mono text-[11.5px] text-muted-foreground tabular-nums">
        {itemNum}
      </span>

      {/* Title + optional projected/orphan parent breadcrumb */}
      <div className="flex min-w-[120px] flex-1 items-center gap-1.5 overflow-hidden">
        <span
          className={cn(
            'truncate transition-colors',
            terminal || spotlightDimmed
              ? 'text-muted-foreground group-hover:text-foreground'
              : 'text-foreground',
          )}
        >
          {item.title}
        </span>

        {showBreadcrumb && (
          <span
            data-slot="mc-parent-breadcrumb"
            className="inline-flex max-w-[180px] shrink-0 items-center gap-1 truncate text-[11px] text-muted-foreground"
            title={parentTitle}
          >
            <CornerDownRight aria-hidden="true" className="size-3 shrink-0" />
            <span className="truncate">{parentTitle}</span>
          </span>
        )}
      </div>

      {/* Right metadata */}
      <div className="flex shrink-0 items-center gap-2 text-[11.5px] text-muted-foreground">
        {item.status === 'waiting' && item.waiting_note && (
          <span
            data-slot="mc-waiting-note"
            title={item.waiting_note}
            className="hidden max-w-[160px] truncate text-[11px] text-muted-foreground @[760px]/mc-list:inline"
          >
            {item.waiting_note}
          </span>
        )}

        {item.github_pr_snapshot && (
          <WorkItemPrBadge snapshot={item.github_pr_snapshot} compact />
        )}

        {blockedPill}

        {/* Micro progress ring when parent has delegated children */}
        {variant === 'parent' && progress.total > 0 && item.progress && (
          <ProgressRing progress={item.progress} />
        )}

        {/* Owner unified BotAvatar + pure name (ZERO @ prefix!) */}
        <span className="inline-flex max-w-[126px] shrink-0 items-center gap-1.5 text-[11.5px] text-muted-foreground">
          <BotAvatar
            botId={ownerBot?.id ?? item.owner_bot_id}
            avatar={ownerBot?.avatar_ref}
            icon={ownerBot?.icon}
            color={ownerBot?.color}
            name={ownerName}
            size="2xs"
          />
          <span className="truncate">{ownerName}</span>
        </span>

        <span className="text-[11px] text-muted-foreground tabular-nums">
          {compactAge}
        </span>
      </div>
    </div>
  );
}
