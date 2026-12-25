import {
  isTerminalWorkItemStatus,
  type MissionControlRowEntry,
} from '../model/work-item-helpers';

import type { MissionControlBot } from './mission-control-types';
import { WorkItemPrBadge } from './WorkItemPrBadge';
import { WorkItemStatusGlyph } from './WorkItemStatusGlyph';

import { BotAvatar } from '@/components/bot-avatar';
import { formatCompactAge, pureBotName } from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import type { WorkItemStatus } from '@/lib/api';
import { cn } from '@/utils/cn';

/**
 * 任务行 `10×10px` 几何状态图标：
 * - `in_progress`（无待拍板冒泡）：渲染与 Deck 统一的静冷蓝半填充环（`var(--running)`）；
 * - 其余状态复用共享 `WorkItemStatusGlyph`。
 */
function MissionControlStatusGlyph({
  status,
  pendingInboxCount = 0,
  mutedAttention = false,
}: {
  status: WorkItemStatus;
  pendingInboxCount?: number;
  mutedAttention?: boolean;
}) {
  if (status === 'in_progress' && pendingInboxCount <= 0) {
    return (
      <svg
        data-slot="mc-status-running"
        data-status="in_progress"
        viewBox="0 0 10 10"
        width={10}
        height={10}
        fill="none"
        aria-hidden="true"
        className="shrink-0"
      >
        <circle
          cx={5}
          cy={5}
          r={3.75}
          stroke="var(--running)"
          strokeWidth={1.2}
        />
        <path d="M5 1.25 A3.75 3.75 0 0 1 5 8.75 Z" fill="var(--running)" />
      </svg>
    );
  }

  return (
    <WorkItemStatusGlyph
      status={status}
      pendingInboxCount={pendingInboxCount}
      mutedAttention={mutedAttention}
    />
  );
}

export interface MissionControlRowProps {
  entry: MissionControlRowEntry;
  ownerBot?: MissionControlBot;
  isSelected: boolean;
  /** 保留兼容属性；扁平任务行不展开子任务树。 */
  isExpanded?: boolean;
  /** 保留兼容属性；扁平任务行不渲染展开箭头。 */
  hasChildren?: boolean;
  /** 是否在行下方渲染细分隔线（末行不画硬横线）。 */
  showBottomDivider: boolean;
  /** DND 且关闭 P0 绕过时弱化 needs_you 视觉强调。 */
  mutedAttention?: boolean;
  /** 保留兼容属性；扁平任务行不展开子任务树。 */
  onToggleExpand?: (itemId: string) => void;
  onSelect: (entry: MissionControlRowEntry) => void;
  rowRef?: (el: HTMLElement | null) => void;
}

/**
 * 全局任务页单层扁平工作项行（落于 `--paper` 分组卡内）：
 * - 行首直接呈现 `10px` 几何状态图标 + 清晰任务标题（无 4 位随机短码、无父子树导轨、无子任务进度环）；
 * - 右侧展示可选等待备注、PR 徽标、归属 Bot 头像与纯名（零 `@` 前缀）及紧凑更新时间；
 * - 点击任意行仅聚焦并唤起全局唯一 `DeckDialog`，绝不原地变更工作项状态。
 */
export function MissionControlRow({
  entry,
  ownerBot,
  isSelected,
  showBottomDivider,
  mutedAttention = false,
  onSelect,
  rowRef,
}: MissionControlRowProps) {
  const { locale } = useI18n();
  const { item } = entry;
  const terminal = isTerminalWorkItemStatus(item.status);
  const ownerName = pureBotName(
    ownerBot?.name || item.owner_bot_name || item.owner_bot_id,
  );
  const compactAge = formatCompactAge(item.updated_at, undefined, locale);

  const selectedSurfaceClass = isSelected
    ? 'bg-paper-inset shadow-[inset_0_0_0_1px_var(--ring)]'
    : 'pointer-hover:hover:bg-foreground/[0.045]';

  return (
    <div className="flex flex-col">
      <div className="px-1.5 py-0.5">
        <div
          ref={rowRef}
          tabIndex={isSelected ? 0 : -1}
          aria-current={isSelected ? 'true' : undefined}
          data-slot="mc-row"
          data-row-key={entry.rowKey}
          data-item-id={item.id}
          data-row-variant="flat"
          data-selected={isSelected ? 'true' : 'false'}
          onClick={() => {
            onSelect(entry);
          }}
          className={cn(
            'group flex min-h-[40px] cursor-pointer items-center gap-2.5 rounded-[var(--radius-md)] px-2.5 py-1.5 text-sm transition-[background-color,box-shadow,color] duration-[180ms] ease-[var(--ease-row)] outline-none focus-visible:ring-1 focus-visible:ring-ring',
            selectedSurfaceClass,
          )}
        >
          <MissionControlStatusGlyph
            status={item.status}
            pendingInboxCount={item.pending_inbox_count}
            mutedAttention={mutedAttention}
          />

          <div className="flex min-w-[120px] flex-1 items-center overflow-hidden">
            <span
              data-slot="mc-row-title"
              className={cn(
                'min-w-[120px] flex-1 truncate font-[480] transition-colors',
                terminal
                  ? 'text-muted-foreground group-hover:text-foreground'
                  : 'text-foreground',
              )}
            >
              {item.title}
            </span>
          </div>

          <div className="flex shrink-0 items-center gap-2 text-2xs text-muted-foreground">
            {item.status === 'waiting' && item.waiting_note ? (
              <span
                data-slot="mc-waiting-note"
                title={item.waiting_note}
                className="hidden max-w-[160px] truncate text-2xs text-muted-foreground @[760px]/mc-list:inline"
              >
                {item.waiting_note}
              </span>
            ) : null}

            {item.github_pr_snapshot ? (
              <WorkItemPrBadge snapshot={item.github_pr_snapshot} compact />
            ) : null}

            <span
              data-slot="mc-owner"
              className="inline-flex max-w-[126px] shrink-0 items-center gap-1.5 text-2xs text-muted-foreground"
            >
              <BotAvatar
                botId={ownerBot?.id ?? item.owner_bot_id}
                avatar={ownerBot?.avatar_ref}
                icon={ownerBot?.icon}
                color={ownerBot?.color}
                name={ownerName}
                size="2xs"
              />
              <span className="truncate font-medium text-foreground">
                {ownerName}
              </span>
            </span>

            <span
              data-slot="mc-row-age"
              className="min-w-[30px] shrink-0 text-right text-2xs whitespace-nowrap text-muted-foreground tabular-nums"
            >
              {compactAge}
            </span>
          </div>
        </div>
      </div>

      {showBottomDivider ? (
        <div aria-hidden="true" className="mx-3 h-px bg-border-subtle" />
      ) : null}
    </div>
  );
}
