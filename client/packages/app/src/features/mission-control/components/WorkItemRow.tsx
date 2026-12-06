import { ChevronRight, Lock } from 'lucide-react';
import type { MouseEvent } from 'react';

import {
  computeProgressMetrics,
  formatShortItemId,
  isTerminalWorkItemStatus,
  type MissionControlRowEntry,
} from '../model/work-item-helpers';

import { ProgressRing } from './ProgressRing';
import { WorkItemStatusGlyph } from './WorkItemStatusGlyph';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface WorkItemRowProps {
  entry: MissionControlRowEntry;
  selected: boolean;
  expanded: boolean;
  mutedAttention: boolean;
  onSelect: (entry: MissionControlRowEntry) => void;
  onToggleExpand: (itemId: string) => void;
  rowRef?: (el: HTMLDivElement | null) => void;
}

const SELECTED_SURFACE =
  'bg-[color-mix(in_srgb,var(--foreground)_10%,var(--background))] dark:bg-accent ring-1 ring-inset ring-border';

/**
 * 单条工作项行（父项 `h-[40px]` / 子项 `h-[34px]` 1px L 形树 / 投影行 / 孤儿行）。
 * 所有行内元数据折叠 100% 绑定 `@container/mc-list`（`<680px` / `<620px` / `<560px`）。
 */
export function WorkItemRow({
  entry,
  selected,
  expanded,
  mutedAttention,
  onSelect,
  onToggleExpand,
  rowRef,
}: WorkItemRowProps) {
  const { t } = useI18n();
  const { item, variant, isLastChild, parentTitle } = entry;
  const isChild = variant === 'child';
  const isParent = variant === 'parent';
  const isTerminal = isTerminalWorkItemStatus(item.status);
  const progressTotal = item.progress?.total ?? 0;
  const hasChildren = isParent && progressTotal > 0;
  const blockers = !isTerminal ? item.blocked_by_item_ids : [];
  const firstBlocker = blockers[0];
  const extraBlockerCount = Math.max(0, blockers.length - 1);

  const handleExpandClick = (event: MouseEvent<HTMLButtonElement>) => {
    event.stopPropagation();
    onToggleExpand(item.id);
  };

  const fullAttribution = item.origin_bot_handle
    ? `@${item.owner_bot_handle} · from @${item.origin_bot_handle}`
    : `@${item.owner_bot_handle}`;

  const rowContent = (
    <>
      {isParent &&
        (hasChildren ? (
          <button
            type="button"
            data-slot="mc-expand-btn"
            aria-label={expanded ? 'Collapse sub-items' : 'Expand sub-items'}
            aria-expanded={expanded}
            onClick={handleExpandClick}
            className="inline-flex size-3.5 shrink-0 items-center justify-center rounded text-muted-foreground transition-colors hover:text-foreground"
          >
            <ChevronRight
              aria-hidden="true"
              className={cn(
                'size-3.5 transition-transform duration-120 motion-reduce:transition-none',
                expanded && 'rotate-90',
              )}
            />
          </button>
        ) : (
          <span aria-hidden="true" className="w-3.5 shrink-0" />
        ))}

      <WorkItemStatusGlyph
        status={item.status}
        pendingInboxCount={item.pending_inbox_count}
        mutedAttention={mutedAttention}
      />

      <div className="flex min-w-[140px] flex-1 items-center gap-1.5 overflow-hidden">
        {(variant === 'projected' || variant === 'orphan') && parentTitle && (
          <span
            data-slot="mc-parent-breadcrumb"
            className="max-w-[140px] shrink-0 truncate text-[11px] text-muted-foreground"
          >
            ↳ {parentTitle}
          </span>
        )}
        <span
          className={cn(
            'min-w-0 flex-1 truncate text-[13px] leading-5',
            item.status === 'cancelled'
              ? 'text-muted-foreground/75 line-through'
              : item.status === 'done'
                ? 'text-muted-foreground'
                : 'text-foreground',
          )}
        >
          {item.title}
        </span>
      </div>

      {/* planned 静态“待启动”轻标：容器 < 620px 隐藏并保留于 Tooltip */}
      {item.status === 'planned' && item.pending_inbox_count === 0 && (
        <Tooltip>
          <TooltipTrigger asChild>
            <span
              data-slot="mc-planned-badge"
              className="hidden shrink-0 rounded bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground @[620px]/mc-list:inline-flex"
            >
              {t('mc.plannedBadge')}
            </span>
          </TooltipTrigger>
          <TooltipContent>{t('mc.plannedBadge')}</TooltipContent>
        </Tooltip>
      )}

      {/* waiting_note：容器 < 620px 隐藏并收入 Tooltip */}
      {item.status === 'waiting' && item.waiting_note && (
        <Tooltip>
          <TooltipTrigger asChild>
            <span
              data-slot="mc-waiting-note"
              className="hidden max-w-[160px] shrink-0 truncate text-[11px] text-muted-foreground @[620px]/mc-list:inline"
            >
              {item.waiting_note}
            </span>
          </TooltipTrigger>
          <TooltipContent>{item.waiting_note}</TooltipContent>
        </Tooltip>
      )}

      {/* 阻塞签：>=560px 显 Blocked by #ID (+N)；<560px 压缩为 Lock (+N)，完整链入 Tooltip */}
      {firstBlocker && (
        <Tooltip>
          <TooltipTrigger asChild>
            <span
              data-slot="mc-blocked-chip"
              className="inline-flex shrink-0 items-center gap-1 rounded border border-border bg-muted/60 px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground tabular-nums"
            >
              <Lock aria-hidden="true" className="size-2.5 shrink-0" />
              <span className="hidden @[560px]/mc-list:inline">
                {t('mc.blockedBy', { id: formatShortItemId(firstBlocker) })}
              </span>
              {extraBlockerCount > 0 && (
                <span data-slot="mc-blocked-extra">+{extraBlockerCount}</span>
              )}
            </span>
          </TooltipTrigger>
          <TooltipContent>
            {blockers.map((id) => `#${formatShortItemId(id)}`).join(', ')}
          </TooltipContent>
        </Tooltip>
      )}

      {/* 父项聚合进度环 / Depth-2 孙任务紧凑分数 */}
      {isParent && progressTotal > 0 && item.progress && (
        <ProgressRing
          progress={item.progress}
          mutedAttention={mutedAttention}
        />
      )}
      {!isParent && item.depth >= 2 && progressTotal > 0 && item.progress && (
        <GrandchildrenFraction progress={item.progress} />
      )}

      {/* 强制显式 @owner · from @sender（<680px 隐藏 from @sender，完整归属入 Tooltip） */}
      <Tooltip>
        <TooltipTrigger asChild>
          <span
            data-slot="mc-attribution"
            className="inline-flex shrink-0 items-center gap-1 font-mono text-[11px] text-muted-foreground"
          >
            <span className="max-w-[104px] truncate text-foreground/85">
              @{item.owner_bot_handle}
            </span>
            {item.origin_bot_handle && (
              <span
                data-slot="mc-origin-handle"
                className="hidden items-center gap-1 @[680px]/mc-list:inline-flex"
              >
                <span aria-hidden="true">· from</span>
                <span className="max-w-[104px] truncate">
                  @{item.origin_bot_handle}
                </span>
              </span>
            )}
          </span>
        </TooltipTrigger>
        <TooltipContent>{fullAttribution}</TooltipContent>
      </Tooltip>
    </>
  );

  if (isChild) {
    return (
      <div
        ref={rowRef}
        role="listitem"
        aria-current={selected ? 'true' : undefined}
        tabIndex={selected ? 0 : -1}
        data-slot="mc-row"
        data-row-variant="child"
        data-item-id={item.id}
        data-selected={selected ? 'true' : 'false'}
        onClick={() => {
          onSelect(entry);
        }}
        className="relative mx-1.5 flex h-[34px] cursor-pointer items-center outline-none"
      >
        {/* 1px 垂直竖干：left-[19px] 精准对齐父项箭头中轴；-top-[2px] 消除 gap-0.5 2px 断口，末项止于 top 17px L 臂交点（h-[19px]）无悬尾 */}
        <span
          aria-hidden="true"
          data-slot="tree-stem"
          data-last={isLastChild ? 'true' : 'false'}
          className={cn(
            'pointer-events-none absolute -top-[2px] left-[19px] w-px bg-border',
            isLastChild ? 'h-[19px]' : 'bottom-0',
          )}
        />
        {/* 1px 水平 L 折臂：指向子项状态图标 */}
        <span
          aria-hidden="true"
          data-slot="tree-arm"
          className="pointer-events-none absolute top-[17px] left-[19px] h-px w-[13px] bg-border"
        />
        {/* hover 与选中环仅施加于树干右侧内部内容盒（ml-[32px]），绝不切断竖干 */}
        <div
          data-slot="mc-child-content"
          className={cn(
            'ml-[32px] flex h-full min-w-0 flex-1 items-center gap-2 rounded-[6px] px-2 transition-colors duration-120 hover:bg-accent/55',
            selected && SELECTED_SURFACE,
          )}
        >
          {rowContent}
        </div>
      </div>
    );
  }

  return (
    <div
      ref={rowRef}
      role="listitem"
      aria-current={selected ? 'true' : undefined}
      tabIndex={selected ? 0 : -1}
      data-slot="mc-row"
      data-row-variant={variant}
      data-item-id={item.id}
      data-selected={selected ? 'true' : 'false'}
      onClick={() => {
        onSelect(entry);
      }}
      className={cn(
        'mx-1.5 flex h-[40px] cursor-pointer items-center gap-2 rounded-[6px] px-3 transition-colors duration-120 outline-none hover:bg-accent/55',
        selected && SELECTED_SURFACE,
      )}
    >
      {rowContent}
    </div>
  );
}

function GrandchildrenFraction({
  progress,
}: {
  progress: NonNullable<MissionControlRowEntry['item']['progress']>;
}) {
  const { done, denom } = computeProgressMetrics(progress);
  return (
    <span
      data-slot="mc-grandchildren-fraction"
      className="shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums"
    >
      {done}/{denom}
    </span>
  );
}
