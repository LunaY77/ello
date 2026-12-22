import { ArrowUpRight, Check, CircleSlash } from 'lucide-react';

import type { DecisionResolutionState } from './decision-types';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface InSessionDecisionStripProps {
  /** 提问正文标题（单行截断展示）。 */
  question: string;
  /** 候选项个数；`> 0` 时与等待时长组合为紧凑元信息芯片（如 `2 项 · 40m`）。 */
  optionCount?: number;
  /** 相对等待时长短文本（如 `40m`）。 */
  waitLabel?: string | null;
  /** 当前状态；非 `pending` 时自动收敛为单行回执。 */
  state?: DecisionResolutionState;
  /** 已答复态展示的最终答案。 */
  resolvedAnswer?: string | null;
  /** 点击整行或右侧「去决定」弹出一叠（Deck）作答。 */
  onOpenDeck?: () => void;
  className?: string;
}

/**
 * 方案 B（备选）：对话流 `44px` 极简单行提示条（点击整行或「去决定」统一弹出一叠作答）。
 * - 整行作为单一 `<button>` 呈现（避免按钮嵌套触发 `nested-interactive` a11y 违规），
 *   右侧「去决定 ↗」以主按钮视觉样式内联呈现；
 * - 严格中性纸面背景 + 细微暖色描边，零 `> 20px` 琥珀铺底。
 */
export function InSessionDecisionStrip({
  question,
  optionCount = 0,
  waitLabel = null,
  state = 'pending',
  resolvedAnswer = null,
  onOpenDeck,
  className,
}: InSessionDecisionStripProps) {
  const { pick } = useI18n();

  if (state === 'answered') {
    const answeredLabel = pick({ zh: '已答复', en: 'Answered' });
    const answerText =
      resolvedAnswer ?? pick({ zh: '已完成', en: 'Completed' });
    return (
      <button
        type="button"
        data-testid="in-session-decision-strip-resolved"
        disabled={!onOpenDeck}
        onClick={onOpenDeck}
        className={cn(
          'group ello-enter-morph flex min-h-[32px] w-full max-w-[min(72ch,100%)] cursor-pointer items-center gap-2 rounded-[8px] border border-transparent bg-foreground/[0.03] px-3 py-1.5 text-left transition-colors hover:bg-foreground/[0.055] focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-default',
          className,
        )}
      >
        <Check
          aria-hidden
          className="size-3.5 shrink-0 text-success"
          strokeWidth={2.4}
        />
        <span
          title={`${answeredLabel} · ${question} → ${answerText}`}
          className="min-w-0 flex-1 truncate text-[12.5px] text-muted-foreground"
        >
          {answeredLabel} · {question} →{' '}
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

  if (state === 'superseded' || state === 'voided' || state === 'cancelled') {
    const prefix =
      state === 'superseded'
        ? pick({ zh: '已取代', en: 'Superseded' })
        : state === 'cancelled'
          ? pick({ zh: '已取消', en: 'Cancelled' })
          : pick({ zh: '已作废', en: 'Voided' });
    return (
      <button
        type="button"
        data-testid={`in-session-decision-strip-${state}`}
        disabled={!onOpenDeck}
        onClick={onOpenDeck}
        className={cn(
          'ello-press-subtle -ml-1 inline-flex h-[26px] max-w-[min(72ch,100%)] cursor-pointer items-center gap-1.5 rounded-[6px] px-1.5 text-left text-[12px] text-muted-foreground transition-colors hover:bg-foreground/[0.04] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-default',
          className,
        )}
      >
        <CircleSlash aria-hidden className="size-[13px] shrink-0" />
        <span title={`${prefix} · ${question}`} className="min-w-0 truncate">
          {prefix} · {question}
        </span>
      </button>
    );
  }

  const statusText = pick({ zh: '等你处理', en: 'Needs you' });
  const metaParts: string[] = [];
  if (optionCount > 0) {
    metaParts.push(
      pick({
        zh: `${optionCount} 项`,
        en: optionCount === 1 ? '1 opt' : `${optionCount} opts`,
      }),
    );
  }
  if (waitLabel) {
    metaParts.push(waitLabel);
  }
  const metaLabel = metaParts.join(' · ');

  return (
    <button
      type="button"
      data-testid="in-session-decision-strip"
      onClick={onOpenDeck}
      className={cn(
        'group ello-press-subtle flex min-h-[44px] w-full max-w-[min(72ch,100%)] cursor-pointer flex-wrap items-center gap-x-2.5 gap-y-1.5 rounded-[10px] border border-[color-mix(in_srgb,var(--warning-dot)_36%,var(--border))] bg-card py-2 pr-2.5 pl-3.5 text-left transition-colors hover:bg-accent/55 focus-visible:outline-2 focus-visible:outline-ring dark:border-[color-mix(in_srgb,var(--warning-dot)_32%,var(--border))] dark:bg-[color-mix(in_srgb,var(--background)_38%,var(--paper))] dark:hover:bg-accent/40',
        className,
      )}
    >
      <span className="flex min-w-0 flex-1 items-center gap-2">
        <span
          aria-hidden
          className="size-[7px] shrink-0 rounded-full bg-warning-dot"
        />
        <span className="shrink-0 text-[12px] font-semibold whitespace-nowrap text-warning">
          {statusText}
        </span>
        <span
          title={question}
          className="min-w-0 flex-1 truncate text-[13px] font-[550] text-foreground"
        >
          {question}
        </span>
      </span>

      <span className="ml-auto flex shrink-0 items-center gap-2">
        {metaLabel && (
          <span
            data-testid="decision-strip-meta"
            className="inline-flex h-[20px] shrink-0 items-center rounded-[5px] bg-secondary px-1.5 text-[11px] whitespace-nowrap text-muted-foreground tabular-nums"
          >
            {metaLabel}
          </span>
        )}
        <span className="inline-flex h-[26px] shrink-0 items-center gap-1 rounded-[6px] bg-primary px-2.5 text-[12px] font-medium whitespace-nowrap text-primary-foreground transition-opacity group-hover:opacity-90">
          <span>{pick({ zh: '去决定', en: 'Decide' })}</span>
          <ArrowUpRight aria-hidden className="size-3 shrink-0" />
        </span>
      </span>
    </button>
  );
}
