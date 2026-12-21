import type { MouseEvent, ReactNode } from 'react';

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
  onToggleExpand: (commentId: string, expand: boolean) => void;
  onOptionClick: (
    event: MouseEvent<HTMLButtonElement>,
    option: AskOptionItem,
    askCommentId: string,
    askQuestion: string,
  ) => void;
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
  onToggleExpand,
  onOptionClick,
  onFocusBottomReply,
  registerRef,
}: ItemDetailViewAskCardProps) {
  const { pick } = useI18n();
  const isAnswered = ask.state === 'answered';
  const isSuperseded = ask.state === 'superseded';
  const isVoided = ask.state === 'voided';
  const isOpen = ask.state === 'open';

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
          'rounded-[11px] border border-border bg-foreground/[0.02] px-3 py-2 transition-colors',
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
          className="mt-1 text-left text-[12.5px] text-muted-foreground hover:text-foreground"
        >
          {statusPrefix}{' '}
          <strong
            className={cn(
              'font-medium',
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
        'rounded-[11px] border border-border bg-foreground/[0.03] px-3 py-2.5 transition-colors',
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
        <span className="ml-auto shrink-0 text-[11px] text-muted-foreground tabular-nums">
          <RelativeTime value={comment.created_at} />
        </span>
      </div>

      {comment.body ? (
        <p className="mt-1.5 text-[12.5px] leading-relaxed whitespace-pre-wrap text-muted-foreground">
          {comment.body}
        </p>
      ) : null}

      <CommentAttachmentsList
        itemId={comment.item_id}
        attachments={comment.attachments}
      />

      {ask.question ? (
        <div className="mt-1.5 text-[12.5px] font-semibold text-foreground">
          {ask.question}
        </div>
      ) : null}

      {isOpen ? (
        ask.options.length > 0 ? (
          <div className="mt-2 flex flex-col gap-0.5 rounded-[9px] border border-border bg-foreground/[0.035] p-1">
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
                    'flex min-h-[31px] w-full items-start gap-2 rounded-[6px] px-2 py-1.5 text-left text-[12.5px] text-foreground transition-colors hover:bg-accent/70 focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none disabled:cursor-default disabled:opacity-60',
                    isRecommended && 'border border-border bg-popover',
                  )}
                >
                  <span className="mt-0.5 inline-flex size-[18px] shrink-0 items-center justify-center rounded-[4px] border border-border bg-muted text-[10.5px] text-muted-foreground tabular-nums">
                    {optIdx + 1}
                  </span>
                  <span className="flex min-w-0 flex-1 flex-col">
                    <span className="leading-snug">{opt.label}</span>
                    {opt.description ? (
                      <span className="mt-0.5 text-[11.5px] leading-snug text-muted-foreground">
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
              className="flex min-h-[31px] w-full items-center gap-2 rounded-[6px] px-2 py-1 text-left text-[12px] text-muted-foreground transition-colors hover:bg-accent/70 hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none disabled:cursor-default disabled:opacity-60"
            >
              <span className="inline-flex size-[18px] shrink-0 items-center justify-center rounded-[4px] border border-border bg-muted text-[10.5px] text-muted-foreground tabular-nums">
                {ask.options.length + 1}
              </span>
              <span className="min-w-0 flex-1">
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
            className="mt-2 flex min-h-[31px] w-full items-center rounded-[8px] border border-dashed border-border bg-foreground/[0.025] px-2.5 py-1 text-left text-[12px] text-muted-foreground transition-colors hover:border-[var(--input)] hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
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
