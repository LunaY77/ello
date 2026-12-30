import {
  ArrowUpRight,
  Check,
  ChevronRight,
  CircleSlash,
  CornerUpRight,
  Layers,
} from 'lucide-react';
import { useId, useState } from 'react';

import type {
  DecisionResolutionState,
  DecisionSupersededItem,
} from './decision-types';
import {
  DecisionInputBlock,
  type DecisionInputBlockProps,
} from './DecisionInputBlock';

import { CollapsibleRegion } from '@/components/motion';
import { InlineCodeText } from '@/components/ui/inline-code-text';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface InSessionDecisionCardProps extends Omit<
  DecisionInputBlockProps,
  'surfaceVariant'
> {
  /** 提问正文标题（作为卡片主体唯一标题，绝不加灰色解释副行）。 */
  question: string;
  /** 当前决策项状态；非 `pending` 或 `submitPhase === 'conflict'` 时自动原位收敛为清爽回执。 */
  state?: DecisionResolutionState;
  /** 已答复态展示的最终答案摘要。 */
  resolvedAnswer?: string | null;
  /** 关联任务标题；存在时于顶栏以最多 180px 截断的微签展示。 */
  taskTitle?: string | null;
  /** 相对等待时长（如 `40 分钟` / `40m`），使用 `tabular-nums`。 */
  waitLabel?: string | null;
  /** 被取代态折叠列表条目；缺省使用当前 `question` 构造单条记录。 */
  supersededItems?: readonly DecisionSupersededItem[];
  /** 被取代态折叠条默认是否展开。 */
  defaultSupersededOpen?: boolean;
  /** 右上角入口形态：`deck`（展开一叠，默认）或 `detail`（打开详情 ↗，Phase 2 切至 DeckDialog）。 */
  openDeckVariant?: 'deck' | 'detail';
  /** 由顶部任务条或滚离胶囊跳回定位时的短暂高亮态。 */
  highlighted?: boolean;
  /** 关联工作项 ID（透传 DOM 属性便于追踪与定位）。 */
  workItemId?: string | null;
  /** 关联收件箱项 ID（透传 DOM 属性便于追踪与定位）。 */
  inboxId?: string | null;
  /** 点击右上角入口或已答复/作废回执整行时打开详情或一叠（Deck）。 */
  onOpenDeck?: () => void;
  /** 可选：点击顶栏任务微签的回调；未传时任务微签保持纯静态展示。 */
  onOpenTask?: () => void;
  /** 可选：点击折叠列表内某条历史提问的回调。 */
  onOpenSupersededItem?: (item: DecisionSupersededItem) => void;
}

/**
 * 方案 A（正式版）：会话对话流原位中性纸面决策卡（严禁挂入 `SessionComposer`）。
 * - `pending`：顶部 `7px` 琥珀点 + 「等你处理」+ 任务微签 + 等待时长 + 右上角详情/一叠按钮，
 *   主体直接嵌入共享 `DecisionInputBlock`，严格零 `> 20px` 琥珀铺底；
 * - `answered` / `409 conflict`：自动收敛为单行安静回执（`.ello-enter-morph`），点击可打开详情/一叠；
 * - `superseded` / `voided` / `cancelled`：独立四态语义展示，严禁误标为「已答复」。
 */
export function InSessionDecisionCard({
  question,
  state = 'pending',
  resolvedAnswer = null,
  taskTitle = null,
  waitLabel = null,
  supersededItems,
  defaultSupersededOpen = false,
  openDeckVariant = 'deck',
  highlighted = false,
  workItemId = null,
  inboxId = null,
  onOpenDeck,
  onOpenTask,
  onOpenSupersededItem,
  submitPhase,
  conflictResolution,
  className,
  ...inputProps
}: InSessionDecisionCardProps) {
  const { pick } = useI18n();
  const [supersededOpen, setSupersededOpen] = useState(defaultSupersededOpen);
  const foldRegionId = useId();

  // 409 他端已答：与 `answered` 同样原位无缝收敛为单行安静回执，绝不弹错。
  const isConflictResolved = submitPhase === 'conflict';
  if (state === 'answered' || isConflictResolved) {
    const answerText = isConflictResolved
      ? (conflictResolution?.answer ??
        resolvedAnswer ??
        pick({ zh: '已在其他设备完成处理', en: 'Answered elsewhere' }))
      : (resolvedAnswer ?? pick({ zh: '已完成', en: 'Completed' }));
    const prefixLabel = isConflictResolved
      ? pick({ zh: '已由他端答复', en: 'Answered elsewhere' })
      : pick({ zh: '已答复', en: 'Answered' });
    const viaSuffix =
      isConflictResolved && conflictResolution?.decidedBy
        ? ` (${conflictResolution.decidedBy})`
        : '';

    return (
      <button
        type="button"
        data-testid="in-session-decision-receipt"
        data-decision-state={isConflictResolved ? 'conflict' : 'answered'}
        data-item-id={workItemId || undefined}
        data-inbox-id={inboxId || undefined}
        onClick={onOpenDeck}
        disabled={!onOpenDeck}
        className={cn(
          'group ello-enter-morph flex min-h-[32px] w-full max-w-[min(72ch,100%)] cursor-pointer items-center gap-2 rounded-[var(--radius-md)] border border-transparent bg-foreground/[0.03] px-3 py-1.5 text-left transition-colors duration-[140ms] hover:bg-foreground/[0.055] focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-default',
          className,
        )}
      >
        <Check
          aria-hidden
          className="size-3.5 shrink-0 text-success"
          strokeWidth={2.4}
        />
        <span
          title={`${prefixLabel}${viaSuffix} · ${question} → ${answerText}`}
          className="min-w-0 flex-1 truncate text-xs text-muted-foreground"
        >
          {prefixLabel}
          {viaSuffix} · {question} →{' '}
          <strong className="font-medium text-foreground">{answerText}</strong>
        </span>
        {onOpenDeck && (
          <ArrowUpRight
            aria-hidden
            className="size-3.5 shrink-0 text-muted-foreground/75 transition-colors group-hover:text-foreground"
          />
        )}
      </button>
    );
  }

  if (state === 'superseded') {
    const entries: readonly DecisionSupersededItem[] =
      supersededItems && supersededItems.length > 0
        ? supersededItems
        : [{ id: question, question, state: 'superseded', workItemId }];
    const count = entries.length;
    const hasVoided = entries.some((entry) => entry.state === 'voided');
    const hasSuperseded = entries.some((entry) => entry.state === 'superseded');
    const summaryLabel =
      hasVoided && hasSuperseded
        ? pick({
            zh: `${count} 条旧提问已取代或作废`,
            en: `${count} superseded or voided questions`,
          })
        : hasVoided
          ? pick({
              zh: `${count} 条旧提问已作废`,
              en: `${count} voided questions`,
            })
          : pick({
              zh: `${count} 条旧提问已被取代`,
              en:
                count === 1
                  ? '1 superseded question'
                  : `${count} superseded questions`,
            });

    return (
      <div
        data-testid="in-session-decision-superseded"
        className={cn('flex max-w-[min(72ch,100%)] flex-col', className)}
      >
        <button
          type="button"
          data-testid="in-session-decision-superseded-toggle"
          aria-expanded={supersededOpen}
          aria-controls={foldRegionId}
          onClick={() => {
            setSupersededOpen((prev) => !prev);
          }}
          className="ello-press-subtle -ml-1 inline-flex h-[26px] w-fit max-w-full cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] px-1.5 text-left text-xs text-muted-foreground transition-colors hover:bg-foreground/[0.04] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          <ChevronRight
            aria-hidden
            className={cn(
              'size-3 shrink-0 transition-transform duration-[150ms] ease-[var(--ease-out)]',
              supersededOpen && 'rotate-90',
            )}
          />
          <span className="truncate">{summaryLabel}</span>
        </button>

        <CollapsibleRegion
          id={foldRegionId}
          open={supersededOpen}
          slot="superseded-decisions"
        >
          <div className="mt-0.5 ml-3 flex flex-col gap-0.5 border-l border-border pl-2.5">
            {entries.map((entry) => {
              const entryPrefix =
                entry.state === 'voided'
                  ? pick({ zh: '已作废', en: 'Voided' })
                  : entry.state === 'cancelled'
                    ? pick({ zh: '已取消', en: 'Cancelled' })
                    : pick({ zh: '已取代', en: 'Superseded' });
              const clickable = Boolean(onOpenSupersededItem ?? onOpenDeck);
              return (
                <button
                  key={entry.id}
                  type="button"
                  disabled={!clickable}
                  onClick={() => {
                    if (onOpenSupersededItem) {
                      onOpenSupersededItem(entry);
                    } else {
                      onOpenDeck?.();
                    }
                  }}
                  className="flex min-h-[24px] w-full cursor-pointer items-center gap-1.5 rounded-[var(--radius-xs)] px-1.5 text-left text-xs text-muted-foreground transition-colors hover:bg-foreground/[0.04] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-default"
                >
                  {entry.state === 'superseded' ? (
                    <CornerUpRight aria-hidden className="size-3 shrink-0" />
                  ) : (
                    <CircleSlash aria-hidden className="size-3 shrink-0" />
                  )}
                  <span className="shrink-0">{entryPrefix} ·</span>
                  <span className="min-w-0 flex-1 truncate">
                    {entry.question}
                  </span>
                </button>
              );
            })}
          </div>
        </CollapsibleRegion>
      </div>
    );
  }

  if (state === 'voided' || state === 'cancelled') {
    const quietPrefix =
      state === 'cancelled'
        ? pick({ zh: '已取消', en: 'Cancelled' })
        : pick({ zh: '已作废', en: 'Voided' });
    return (
      <button
        type="button"
        data-testid={`in-session-decision-${state}`}
        data-item-id={workItemId || undefined}
        data-inbox-id={inboxId || undefined}
        disabled={!onOpenDeck}
        onClick={onOpenDeck}
        className={cn(
          'ello-press-subtle -ml-1 inline-flex h-[26px] max-w-[min(72ch,100%)] cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] px-1.5 text-left text-xs text-muted-foreground transition-colors hover:bg-foreground/[0.04] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-default',
          className,
        )}
      >
        <CircleSlash aria-hidden className="size-[13px] shrink-0" />
        <span
          title={`${quietPrefix} · ${question}`}
          className="min-w-0 truncate"
        >
          {quietPrefix} · {question}
        </span>
      </button>
    );
  }

  const statusText = pick({ zh: '等你拍板', en: 'Needs you' });

  return (
    <section
      aria-label={`${statusText}: ${question}`}
      data-testid="in-session-decision-card"
      data-decision-state="pending"
      data-item-id={workItemId || undefined}
      data-inbox-id={inboxId || undefined}
      data-highlighted={highlighted ? 'true' : undefined}
      className={cn(
        'w-full max-w-[min(72ch,100%)] overflow-hidden rounded-[var(--radius-xl)] border border-[color-mix(in_srgb,var(--warning-dot)_38%,var(--border))] bg-card shadow-sm transition-shadow duration-200 dark:border-[color-mix(in_srgb,var(--warning-dot)_34%,var(--border))] dark:bg-[color-mix(in_srgb,var(--background)_38%,var(--paper))]',
        highlighted &&
          'ring-2 ring-warning-dot/60 ring-offset-2 ring-offset-background',
        className,
      )}
    >
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1.5 border-b border-border-subtle px-3.5 py-2">
        <span
          aria-hidden
          data-testid="decision-card-warning-dot"
          className="size-[7px] shrink-0 rounded-full bg-warning-dot"
        />
        <span
          data-testid="decision-card-status"
          className="shrink-0 text-xs font-semibold whitespace-nowrap text-warning"
        >
          {statusText}
        </span>

        {taskTitle &&
          (onOpenTask ? (
            <button
              type="button"
              data-testid="decision-card-task-chip"
              title={taskTitle}
              onClick={onOpenTask}
              className="ello-press-subtle inline-flex h-[20px] max-w-[180px] cursor-pointer items-center rounded-[var(--radius-xs)] bg-secondary px-[7px] text-2xs font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <span className="truncate">{taskTitle}</span>
            </button>
          ) : (
            <span
              data-testid="decision-card-task-chip"
              title={taskTitle}
              className="inline-flex h-[20px] max-w-[180px] items-center rounded-[var(--radius-xs)] bg-secondary px-[7px] text-2xs font-medium text-muted-foreground"
            >
              <span className="truncate">{taskTitle}</span>
            </span>
          ))}

        <div className="ml-auto flex shrink-0 items-center gap-2">
          {waitLabel && (
            <span
              data-testid="decision-card-wait"
              className="text-2xs whitespace-nowrap text-warning tabular-nums"
            >
              {waitLabel}
            </span>
          )}
          <button
            type="button"
            data-testid="decision-card-open-deck"
            onClick={onOpenDeck}
            className="ello-press inline-flex h-[24px] shrink-0 cursor-pointer items-center gap-1 rounded-[var(--radius-sm)] border border-border bg-paper px-2 text-2xs font-medium whitespace-nowrap text-muted-foreground transition-colors hover:bg-foreground/[0.045] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            {openDeckVariant === 'detail' ? (
              <>
                <span>{pick({ zh: '打开详情', en: 'Open details' })}</span>
                <ArrowUpRight aria-hidden className="size-3 shrink-0" />
              </>
            ) : (
              <>
                <Layers aria-hidden className="size-3 shrink-0" />
                <span>{pick({ zh: '展开一叠', en: 'Open in Deck' })}</span>
              </>
            )}
          </button>
        </div>
      </div>

      <div className="px-3.5 pt-3 pb-2.5">
        <div
          data-testid="decision-card-question"
          className="text-base leading-[1.4] font-semibold tracking-[-0.01em] [overflow-wrap:anywhere] break-words text-foreground"
        >
          <InlineCodeText text={question} codeSize="sm" />
        </div>
      </div>

      <DecisionInputBlock
        {...inputProps}
        decisionId={inputProps.decisionId ?? question}
        submitPhase={submitPhase}
        conflictResolution={conflictResolution}
        surfaceVariant="inline"
      />
    </section>
  );
}
