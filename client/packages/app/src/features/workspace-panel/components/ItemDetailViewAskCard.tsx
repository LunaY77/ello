import { Check } from 'lucide-react';
import { useEffect, useState, type MouseEvent, type ReactNode } from 'react';

import { ITEM_DETAIL_COPY } from './item-detail-copy';
import type { AskOptionItem, ParsedAskPayload } from './item-detail-helpers';
import { CommentAttachmentsList } from './ItemDetailViewAttachments';

import { RelativeTime } from '@/components/time';
import { useI18n } from '@/hooks/use-i18n';
import type { WorkItemComment } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface ItemDetailViewAskCardProps {
  comment: WorkItemComment;
  ask: ParsedAskPayload;
  authorName: string;
  avatarNode: ReactNode;
  isExpanded: boolean;
  isHighlighted: boolean;
  submittingReply: boolean;
  replyStripHidden: boolean;
  /** 底部答复栏是否有补充文字或待发附件（用于多选态允许「仅写补充说明」提交）。 */
  hasSupplementNote?: boolean;
  onToggleExpand: (commentId: string, expand: boolean) => void;
  onOptionClick: (
    event: MouseEvent<HTMLButtonElement>,
    option: AskOptionItem,
    askCommentId: string,
    askQuestion: string,
  ) => void;
  onSubmitMultiSelect?: (params: {
    askCommentId: string;
    inboxItemId?: string;
    selectedOptionIds: string[];
    selectedLabels: string[];
  }) => void;
  onFocusBottomReply: () => void;
  registerRef: (node: HTMLDivElement | null) => void;
}

export function ItemDetailViewAskCard({
  comment,
  ask,
  authorName,
  avatarNode,
  isExpanded,
  isHighlighted,
  submittingReply,
  replyStripHidden,
  hasSupplementNote = false,
  onToggleExpand,
  onOptionClick,
  onSubmitMultiSelect,
  onFocusBottomReply,
  registerRef,
}: ItemDetailViewAskCardProps) {
  const { pick } = useI18n();
  const isAnswered = ask.state === 'answered';
  const isSuperseded = ask.state === 'superseded';
  const isVoided = ask.state === 'voided';
  const isOpen = ask.state === 'open';
  const isMultiSelect = ask.multiSelect && isOpen && ask.options.length > 0;

  const [selectedIds, setSelectedIds] = useState<string[]>([]);

  useEffect(() => {
    setSelectedIds([]);
  }, [comment.id, ask.state, ask.multiSelect]);

  const toggleMultiOption = (optionId: string) => {
    setSelectedIds((prev) =>
      prev.includes(optionId)
        ? prev.filter((id) => id !== optionId)
        : [...prev, optionId],
    );
  };

  const handleConfirmMulti = () => {
    if (submittingReply) return;
    if (selectedIds.length === 0 && !hasSupplementNote) return;
    // 按选项定义顺序归一化已选 ID 与标签，与服务端保持完全一致。
    const pickedSet = new Set(selectedIds);
    const orderedIds: string[] = [];
    const orderedLabels: string[] = [];
    for (const opt of ask.options) {
      if (pickedSet.has(opt.id)) {
        orderedIds.push(opt.id);
        orderedLabels.push(opt.label);
      }
    }
    onSubmitMultiSelect?.({
      askCommentId: comment.id,
      inboxItemId: ask.inboxItemId,
      selectedOptionIds: orderedIds,
      selectedLabels: orderedLabels,
    });
  };

  if ((isAnswered || isSuperseded || isVoided) && !isExpanded) {
    const statusPrefix = isAnswered
      ? pick({ zh: '已答复', en: 'Answered' })
      : isSuperseded
        ? pick(ITEM_DETAIL_COPY.askSuperseded)
        : pick(ITEM_DETAIL_COPY.askVoided);

    return (
      <div
        ref={registerRef}
        data-testid={`ask-card-${comment.id}`}
        data-ask-state={ask.state}
        className={cn(
          'min-w-0 overflow-hidden rounded-[11px] border border-border bg-foreground/[0.02] px-3 py-2 transition-colors',
          isHighlighted && 'border-[var(--ring)]',
        )}
      >
        <div className="flex min-w-0 items-center gap-2">
          {avatarNode}
          <strong className="min-w-0 truncate text-[12.5px] font-medium text-foreground">
            {authorName}
          </strong>
          <span className="ml-auto shrink-0 text-[11px] text-muted-foreground tabular-nums">
            <RelativeTime value={comment.created_at} />
          </span>
        </div>
        <button
          type="button"
          onClick={() => {
            onToggleExpand(comment.id, true);
          }}
          className="mt-1 block w-full min-w-0 text-left text-[12.5px] [overflow-wrap:anywhere] break-words text-muted-foreground hover:text-foreground"
        >
          {statusPrefix}{' '}
          <strong
            className={cn(
              'min-w-0 font-medium [overflow-wrap:anywhere] break-words',
              isAnswered ? 'text-foreground' : 'text-muted-foreground',
            )}
          >
            {ask.question}
          </strong>
        </button>
      </div>
    );
  }

  return (
    <div
      ref={registerRef}
      data-testid={`ask-card-${comment.id}`}
      data-ask-state={ask.state}
      className={cn(
        'min-w-0 overflow-hidden rounded-[11px] border border-border bg-foreground/[0.03] px-3 py-2.5 transition-colors',
        isHighlighted && 'border-[var(--ring)]',
      )}
    >
      <div className="flex min-w-0 items-center gap-2">
        {avatarNode}
        <strong className="min-w-0 truncate text-[12.5px] font-medium text-foreground">
          {authorName}
        </strong>
        {isOpen ? (
          <span
            data-testid="needs-you-pill"
            className="inline-flex h-[18px] shrink-0 items-center gap-1.5 rounded-full bg-warning/15 px-2 text-[11px] font-semibold text-warning"
          >
            <span
              aria-hidden
              className="size-1.5 rounded-full bg-warning-dot"
            />
            {pick({ zh: '待你处理', en: 'Needs you' })}
          </span>
        ) : (
          <button
            type="button"
            onClick={() => {
              onToggleExpand(comment.id, false);
            }}
            className="shrink-0 text-[11px] text-muted-foreground hover:text-foreground"
          >
            {pick({ zh: '收起', en: 'Collapse' })}
          </button>
        )}
        {isMultiSelect ? (
          <span
            data-testid="ask-multi-select-badge"
            className="inline-flex h-[18px] shrink-0 items-center rounded-full border border-border bg-secondary px-1.5 text-[10.5px] font-medium text-muted-foreground"
          >
            {pick(ITEM_DETAIL_COPY.multiSelectBadge)}
          </span>
        ) : null}
        <span className="ml-auto shrink-0 text-[11px] text-muted-foreground tabular-nums">
          <RelativeTime value={comment.created_at} />
        </span>
      </div>

      {comment.body ? (
        <p className="mt-1.5 min-w-0 text-[12.5px] leading-relaxed [overflow-wrap:anywhere] break-words whitespace-pre-wrap text-muted-foreground">
          {comment.body}
        </p>
      ) : null}

      <CommentAttachmentsList
        itemId={comment.item_id}
        attachments={comment.attachments}
      />

      {ask.question ? (
        <div className="mt-1.5 min-w-0 text-[12.5px] font-semibold [overflow-wrap:anywhere] break-words text-foreground">
          {ask.question}
        </div>
      ) : null}

      {isOpen ? (
        isMultiSelect ? (
          <div
            data-testid={`ask-multi-group-${comment.id}`}
            role="group"
            aria-label={ask.question}
            className="mt-2 flex min-w-0 flex-col gap-0.5 rounded-[9px] border border-border bg-foreground/[0.035] p-1"
          >
            {ask.options.map((opt, optIdx) => {
              const isSelected = selectedIds.includes(opt.id);
              const isRecommended =
                Boolean(opt.recommended) ||
                (Boolean(ask.recommended) &&
                  (ask.recommended === opt.id ||
                    ask.recommended === opt.label));
              return (
                <button
                  key={`${comment.id}-opt-${opt.id}-${String(optIdx)}`}
                  type="button"
                  role="checkbox"
                  aria-checked={isSelected}
                  disabled={submittingReply}
                  data-ask-option={String(optIdx + 1)}
                  data-option-id={opt.id}
                  onClick={() => {
                    toggleMultiOption(opt.id);
                  }}
                  className={cn(
                    'flex min-h-[31px] w-full min-w-0 items-start gap-2 rounded-[6px] px-2 py-1.5 text-left text-[12.5px] text-foreground transition-colors hover:bg-accent/70 focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none disabled:cursor-default disabled:opacity-60',
                    isSelected
                      ? 'border border-foreground/25 bg-popover'
                      : isRecommended
                        ? 'border border-border bg-popover/70'
                        : 'border border-transparent',
                  )}
                >
                  <span
                    aria-hidden
                    className={cn(
                      'mt-0.5 inline-flex size-[16px] shrink-0 items-center justify-center rounded-[4px] border transition-colors',
                      isSelected
                        ? 'border-foreground bg-foreground text-background'
                        : 'border-border bg-background text-transparent',
                    )}
                  >
                    <Check className="size-3" strokeWidth={2.5} />
                  </span>
                  <span className="flex min-w-0 flex-1 flex-col">
                    <span className="min-w-0 leading-snug [overflow-wrap:anywhere] break-words">
                      {opt.label}
                    </span>
                    {opt.description ? (
                      <span className="mt-0.5 min-w-0 text-[11.5px] leading-snug [overflow-wrap:anywhere] break-words text-muted-foreground">
                        {opt.description}
                      </span>
                    ) : null}
                  </span>
                  {isRecommended ? (
                    <span
                      data-testid="ask-option-recommended-badge"
                      className="mt-0.5 inline-flex h-[18px] shrink-0 items-center rounded-full border border-border bg-secondary px-1.5 text-[10.5px] font-medium text-foreground"
                    >
                      {pick(ITEM_DETAIL_COPY.recommendedBadge)}
                    </span>
                  ) : null}
                </button>
              );
            })}

            <div className="mt-1 flex min-w-0 items-center justify-between gap-2 border-t border-border/70 px-1.5 pt-1.5 pb-0.5">
              <button
                type="button"
                disabled={submittingReply}
                data-testid={`ask-other-btn-${comment.id}`}
                onClick={onFocusBottomReply}
                className="min-w-0 truncate rounded-[5px] px-1.5 py-1 text-left text-[12px] text-muted-foreground transition-colors hover:bg-accent/70 hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none disabled:cursor-default disabled:opacity-60"
              >
                {selectedIds.length > 0
                  ? pick({
                      zh: `已选 ${String(selectedIds.length)} 项 · 补充说明…`,
                      en: `${String(selectedIds.length)} selected · Add note…`,
                    })
                  : pick(ITEM_DETAIL_COPY.multiSelectAddNote)}
              </button>
              <button
                type="button"
                data-testid={`ask-multi-submit-${comment.id}`}
                disabled={
                  submittingReply ||
                  (selectedIds.length === 0 && !hasSupplementNote)
                }
                onClick={handleConfirmMulti}
                className="inline-flex h-[28px] shrink-0 cursor-pointer items-center justify-center rounded-[6px] bg-primary px-3 text-[12px] font-medium text-primary-foreground transition-opacity hover:opacity-90 focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none disabled:cursor-default disabled:opacity-40"
              >
                {pick(ITEM_DETAIL_COPY.multiSelectConfirm)}
              </button>
            </div>
          </div>
        ) : ask.options.length > 0 ? (
          <div className="mt-2 flex min-w-0 flex-col gap-0.5 rounded-[9px] border border-border bg-foreground/[0.035] p-1">
            {ask.options.map((opt, optIdx) => {
              const isRecommended =
                Boolean(opt.recommended) ||
                (Boolean(ask.recommended) &&
                  (ask.recommended === opt.id ||
                    ask.recommended === opt.label));
              return (
                <button
                  key={`${comment.id}-opt-${opt.id}-${String(optIdx)}`}
                  type="button"
                  disabled={submittingReply}
                  data-ask-option={String(optIdx + 1)}
                  onClick={(event) => {
                    onOptionClick(event, opt, comment.id, ask.question);
                  }}
                  className={cn(
                    'flex min-h-[31px] w-full min-w-0 items-start gap-2 rounded-[6px] px-2 py-1.5 text-left text-[12.5px] text-foreground transition-colors hover:bg-accent/70 focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none disabled:cursor-default disabled:opacity-60',
                    isRecommended && 'border border-border bg-popover',
                  )}
                >
                  <span className="mt-0.5 inline-flex size-[18px] shrink-0 items-center justify-center rounded-[4px] border border-border bg-muted text-[10.5px] text-muted-foreground tabular-nums">
                    {optIdx + 1}
                  </span>
                  <span className="flex min-w-0 flex-1 flex-col">
                    <span className="min-w-0 leading-snug [overflow-wrap:anywhere] break-words">
                      {opt.label}
                    </span>
                    {opt.description ? (
                      <span className="mt-0.5 min-w-0 text-[11.5px] leading-snug [overflow-wrap:anywhere] break-words text-muted-foreground">
                        {opt.description}
                      </span>
                    ) : null}
                  </span>
                  {isRecommended ? (
                    <span
                      data-testid="ask-option-recommended-badge"
                      className="mt-0.5 inline-flex h-[18px] shrink-0 items-center rounded-full border border-border bg-secondary px-1.5 text-[10.5px] font-medium text-foreground"
                    >
                      {pick(ITEM_DETAIL_COPY.recommendedBadge)}
                    </span>
                  ) : null}
                </button>
              );
            })}

            {/* Clickable Other… button row -> focuses the single bottom reply textarea (zero duplicate input) */}
            <button
              type="button"
              disabled={submittingReply}
              data-testid={`ask-other-btn-${comment.id}`}
              data-ask-option={String(ask.options.length + 1)}
              onClick={onFocusBottomReply}
              className="flex min-h-[31px] w-full min-w-0 items-center gap-2 rounded-[6px] px-2 py-1 text-left text-[12px] text-muted-foreground transition-colors hover:bg-accent/70 hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none disabled:cursor-default disabled:opacity-60"
            >
              <span className="inline-flex size-[18px] shrink-0 items-center justify-center rounded-[4px] border border-border bg-muted text-[10.5px] text-muted-foreground tabular-nums">
                {ask.options.length + 1}
              </span>
              <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words">
                {pick(ITEM_DETAIL_COPY.otherFocusReply)}
              </span>
            </button>
          </div>
        ) : (
          <button
            type="button"
            disabled={submittingReply}
            data-testid={`ask-open-ended-btn-${comment.id}`}
            onClick={onFocusBottomReply}
            className="mt-2 flex min-h-[31px] w-full min-w-0 items-center rounded-[8px] border border-dashed border-border bg-foreground/[0.025] px-2.5 py-1 text-left text-[12px] [overflow-wrap:anywhere] break-words text-muted-foreground transition-colors hover:border-[var(--input)] hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
          >
            {pick(ITEM_DETAIL_COPY.openEndedReplyAction)}
          </button>
        )
      ) : null}

      {isOpen && replyStripHidden ? (
        <div className="mt-1.5 flex justify-end">
          <button
            type="button"
            data-testid="reattach-reply-target-btn"
            onClick={onFocusBottomReply}
            className="text-[11px] font-medium text-link hover:underline"
          >
            {pick(ITEM_DETAIL_COPY.reattachReplyTarget)}
          </button>
        </div>
      ) : null}
    </div>
  );
}
