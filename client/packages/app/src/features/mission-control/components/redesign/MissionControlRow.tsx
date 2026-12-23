import { ChevronDown, ChevronRight, CornerDownRight, Lock } from 'lucide-react';
import type { MouseEvent } from 'react';

import {
  computeProgressMetrics,
  isTerminalWorkItemStatus,
  type MissionControlRowEntry,
} from '../../model/work-item-helpers';
import { ProgressRing } from '../ProgressRing';
import { WorkItemPrBadge } from '../WorkItemPrBadge';
import { WorkItemStatusGlyph } from '../WorkItemStatusGlyph';

import type { MissionControlRedesignBot } from './mission-control-redesign-types';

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
import type { WorkItemStatus } from '@/lib/api';
import { cn } from '@/utils/cn';

/**
 * 改版任务行 10×10px 状态图标（不修改共享旧组件 `WorkItemStatusGlyph`）：
 * - `in_progress`（且无待拍板冒泡）：渲染静冷蓝弧（`var(--running)`），与上方蓝色分组点一致并与暖琥珀 `needs_you` 清晰区分；
 * - 其余状态直接复用既有 `WorkItemStatusGlyph`。
 */
function RedesignStatusGlyph({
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
        data-slot="mc-redesign-status-running"
        data-status="in_progress"
        viewBox="0 0 10 10"
        width={10}
        height={10}
        fill="none"
        strokeLinecap="round"
        aria-hidden="true"
        className="shrink-0"
      >
        <circle
          cx={5}
          cy={5}
          r={3.75}
          stroke="var(--border)"
          strokeWidth={1.35}
        />
        <path
          d="M 5 1.25 A 3.75 3.75 0 0 1 8.75 5"
          stroke="var(--running)"
          strokeWidth={1.5}
        />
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
  ownerBot?: MissionControlRedesignBot;
  isSelected: boolean;
  isExpanded: boolean;
  hasChildren: boolean;
  /** 是否在行下方渲染细分隔线（末行及展开子项的父行与子项之间不画硬横线）。 */
  showBottomDivider: boolean;
  /** DND 且关闭 P0 绕过时弱化 needs_you 视觉强调。 */
  mutedAttention?: boolean;
  onToggleExpand: (itemId: string) => void;
  onSelect: (entry: MissionControlRowEntry) => void;
  rowRef?: (el: HTMLElement | null) => void;
}

/**
 * 改版全局任务页 2 层父子协作树行（落于 `--paper` 分组卡内）：
 * - 几何铁律：父行展开箭头槽中心锁定在距卡片左内缘精确 19px（外层 px-1.5 + 内层 px-1.5 + w-[14px]/2 = 19px），
 *   与子行 1px L 形树干 `left-[19px]` 0.00px 共轴；末子项 `h-[20px]` 截断无悬尾；子行高亮盒缩进 `ml-[34px]` 永不裁切树干；
 * - 头像只表归属铁律：跨 Bot 委派子项右侧仅展示 `origin -> [16px 归属头像] owner`（纯名零 `@`、零来源头像）；
 * - 交互铁律：点击任意父/子行永远只聚焦并打开真实 `DeckDialog`，绝不原地修改工作项状态。
 */
export function MissionControlRow({
  entry,
  ownerBot,
  isSelected,
  isExpanded,
  hasChildren,
  showBottomDivider,
  mutedAttention = false,
  onToggleExpand,
  onSelect,
  rowRef,
}: MissionControlRowProps) {
  const { pick } = useI18n();
  const { item, variant, isLastChild, parentTitle } = entry;
  const terminal = isTerminalWorkItemStatus(item.status);
  const progress = computeProgressMetrics(item.progress);
  const blockedCount = item.blocked_by_item_ids.length;
  const firstBlocker = item.blocked_by_item_ids[0];
  const ownerName = pureBotName(
    ownerBot?.name || item.owner_bot_name || item.owner_bot_id,
  );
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
            data-slot="mc-redesign-blocked-pill"
            className="inline-flex h-[18px] shrink-0 items-center gap-1 rounded-[4px] border border-foreground/12 bg-paper-inset px-1.5 font-mono text-[10.5px] text-muted-foreground tabular-nums"
          >
            <Lock aria-hidden="true" className="size-2.5 shrink-0" />
            <span className="hidden @[680px]/mc-list:inline">
              {pick({
                zh: `阻塞于 ${formatWorkItemNum(firstBlocker)}`,
                en: `Blocked by ${formatWorkItemNum(firstBlocker)}`,
              })}
              {blockedCount > 1 ? ` +${blockedCount - 1}` : ''}
            </span>
            <span className="@[680px]/mc-list:hidden">+{blockedCount}</span>
          </span>
        </TooltipTrigger>
        <TooltipContent side="top">
          {pick({
            zh: `被 ${blockedCount} 项前置任务阻塞：${item.blocked_by_item_ids.map((id) => formatWorkItemNum(id)).join(', ')}`,
            en: `Blocked by ${blockedCount} item(s): ${item.blocked_by_item_ids.map((id) => formatWorkItemNum(id)).join(', ')}`,
          })}
        </TooltipContent>
      </Tooltip>
    ) : null;

  const selectedSurfaceClass = isSelected
    ? 'bg-paper-inset shadow-[inset_0_0_0_1px_var(--ring)]'
    : 'pointer-hover:hover:bg-foreground/[0.045]';

  // ---- 第 2 层委派子项行：1px L 形导轨（竖干 left-[19px] 与父行箭头中心 0px 对齐） ----
  if (variant === 'child') {
    const showRelay = Boolean(originName && originName !== ownerName);
    return (
      <div className="flex flex-col">
        <div
          ref={rowRef}
          tabIndex={isSelected ? 0 : -1}
          aria-current={isSelected ? 'true' : undefined}
          data-slot="mc-redesign-row"
          data-row-key={entry.rowKey}
          data-item-id={item.id}
          data-row-variant="child"
          data-selected={isSelected ? 'true' : 'false'}
          onClick={() => {
            onSelect(entry);
          }}
          className="relative flex min-h-[36px] cursor-pointer items-center outline-none focus-visible:outline-none"
        >
          {/* 1px 竖干：非末项贯通到底，末项 20px 截断无悬尾 */}
          <span
            aria-hidden="true"
            data-slot="mc-redesign-tree-stem"
            data-last={isLastChild ? 'true' : 'false'}
            className={cn(
              'pointer-events-none absolute -top-[2px] left-[19px] w-px bg-border',
              isLastChild ? 'h-[20px]' : 'bottom-0',
            )}
          />
          {/* 14px 横臂衔接缩进内容盒 */}
          <span
            aria-hidden="true"
            data-slot="mc-redesign-tree-arm"
            className="pointer-events-none absolute top-[18px] left-[19px] h-px w-[14px] bg-border"
          />

          {/* 缩进内容盒 ml-[34px]：选中底色绝不裁切左侧树干 */}
          <div
            data-slot="mc-redesign-child-content"
            className={cn(
              'group my-0.5 mr-1.5 ml-[34px] flex min-h-[32px] min-w-0 flex-1 items-center gap-2 rounded-[8px] px-2.5 py-1.5 text-[12.5px] transition-[background-color,box-shadow,color] duration-[180ms] ease-[var(--ease-row)]',
              selectedSurfaceClass,
            )}
          >
            <RedesignStatusGlyph
              status={item.status}
              pendingInboxCount={item.pending_inbox_count}
              mutedAttention={mutedAttention}
            />
            <span className="shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums">
              {itemNum}
            </span>
            <span
              className={cn(
                'min-w-0 flex-1 truncate transition-colors',
                terminal
                  ? 'text-muted-foreground group-hover:text-foreground'
                  : 'text-foreground',
              )}
            >
              {item.title}
            </span>

            {item.github_pr_snapshot ? (
              <WorkItemPrBadge snapshot={item.github_pr_snapshot} compact />
            ) : null}

            {blockedPill}

            {progress.total > 0 ? (
              <span
                data-slot="mc-redesign-grandchild-fraction"
                className="shrink-0 font-mono text-[10.5px] text-muted-foreground tabular-nums"
              >
                {progress.done}/{progress.denom}
              </span>
            ) : null}

            {/* 头像只表归属：来源仅纯名文本，严禁给来源画头像或加 @ 前缀 */}
            <span
              data-slot="mc-redesign-child-relay"
              className="inline-flex shrink-0 items-center gap-1 text-[11.5px] whitespace-nowrap text-muted-foreground"
            >
              {showRelay ? (
                <>
                  <span
                    data-slot="mc-redesign-relay-origin"
                    className="hidden max-w-[92px] truncate @[640px]/mc-list:inline"
                  >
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

            <span className="min-w-[30px] shrink-0 text-right text-[11px] text-muted-foreground tabular-nums">
              {compactAge}
            </span>
          </div>
        </div>

        {showBottomDivider ? (
          <div
            aria-hidden="true"
            className="mx-3 my-0.5 h-px bg-border-subtle"
          />
        ) : null}
      </div>
    );
  }

  // ---- 父项 / 跨层置顶投影行 / 搜索孤儿行 ----
  const showBreadcrumb =
    (variant === 'projected' || variant === 'orphan') && Boolean(parentTitle);

  return (
    <div className="flex flex-col">
      <div className="px-1.5 py-0.5">
        <div
          ref={rowRef}
          tabIndex={isSelected ? 0 : -1}
          aria-current={isSelected ? 'true' : undefined}
          data-slot="mc-redesign-row"
          data-row-key={entry.rowKey}
          data-item-id={item.id}
          data-row-variant={variant}
          data-selected={isSelected ? 'true' : 'false'}
          onClick={() => {
            onSelect(entry);
          }}
          className={cn(
            'group flex min-h-[40px] cursor-pointer items-center gap-2 rounded-[9px] px-1.5 py-1.5 text-[13px] transition-[background-color,box-shadow,color] duration-[180ms] ease-[var(--ease-row)] outline-none focus-visible:ring-1 focus-visible:ring-ring',
            selectedSurfaceClass,
          )}
        >
          {/* 展开箭头槽 w-[15px]：几何中心位于 6 + 6 + 7.5 = 19.5px，与 1px 竖干 left-[19px]（中心 19.5px）0.00px 共轴 */}
          <div className="flex w-[15px] shrink-0 items-center justify-center">
            {variant === 'parent' && hasChildren ? (
              <button
                type="button"
                aria-label={
                  isExpanded
                    ? pick({ zh: '收起委派子项', en: 'Collapse subtasks' })
                    : pick({ zh: '展开委派子项', en: 'Expand subtasks' })
                }
                aria-expanded={isExpanded}
                data-slot="mc-redesign-expand-btn"
                onClick={handleToggle}
                className="ello-press inline-flex size-5 items-center justify-center rounded text-muted-foreground transition-colors hover:bg-foreground/[0.06] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                {isExpanded ? (
                  <ChevronDown aria-hidden="true" className="size-3.5" />
                ) : (
                  <ChevronRight aria-hidden="true" className="size-3.5" />
                )}
              </button>
            ) : null}
          </div>

          <RedesignStatusGlyph
            status={item.status}
            pendingInboxCount={item.pending_inbox_count}
            mutedAttention={mutedAttention}
          />

          <span className="shrink-0 font-mono text-[11.5px] text-muted-foreground tabular-nums">
            {itemNum}
          </span>

          {/* 标题 + 可选跨层父项面包屑（保证 720px 窄屏主标题 >= 120px，面包屑自动收缩退让且零横向溢出） */}
          <div className="flex min-w-[120px] flex-1 items-center gap-1.5 overflow-hidden">
            <span
              data-slot="mc-redesign-row-title"
              className={cn(
                'min-w-[120px] shrink truncate font-[480] transition-colors',
                !showBreadcrumb && 'flex-1',
                terminal
                  ? 'text-muted-foreground group-hover:text-foreground'
                  : 'text-foreground',
              )}
            >
              {item.title}
            </span>

            {showBreadcrumb ? (
              <span
                data-slot="mc-redesign-parent-breadcrumb"
                title={parentTitle}
                className="inline-flex max-w-[104px] min-w-0 shrink items-center gap-1 truncate text-[11px] text-muted-foreground @[760px]/mc-list:max-w-[180px]"
              >
                <CornerDownRight
                  aria-hidden="true"
                  className="size-3 shrink-0"
                />
                <span className="truncate">{parentTitle}</span>
              </span>
            ) : null}
          </div>

          {/* 右侧元数据组（响应式自动退让） */}
          <div className="flex shrink-0 items-center gap-2 text-[11.5px] text-muted-foreground">
            {item.status === 'waiting' && item.waiting_note ? (
              <span
                data-slot="mc-redesign-waiting-note"
                title={item.waiting_note}
                className="hidden max-w-[160px] truncate text-[11px] text-muted-foreground @[760px]/mc-list:inline"
              >
                {item.waiting_note}
              </span>
            ) : null}

            {item.github_pr_snapshot ? (
              <WorkItemPrBadge snapshot={item.github_pr_snapshot} compact />
            ) : null}

            {blockedPill}

            {variant === 'parent' && progress.total > 0 ? (
              <ProgressRing
                progress={item.progress}
                mutedAttention={mutedAttention}
              />
            ) : null}

            {/* 归属 Bot 头像 + 纯名（零 @ 前缀） */}
            <span
              data-slot="mc-redesign-owner"
              className="inline-flex max-w-[126px] shrink-0 items-center gap-1.5 text-[11.5px] text-muted-foreground"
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

            <span className="min-w-[30px] shrink-0 text-right text-[11px] text-muted-foreground tabular-nums">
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
