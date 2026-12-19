import { useQueryClient } from '@tanstack/react-query';
import { Check } from 'lucide-react';
import { useCallback, useMemo, useRef, useState } from 'react';

import {
  formatSelectedChoiceSummary,
  isChoiceMultiSelect,
  isChoiceNoteAllowed,
  parseChoiceOptions,
} from '../model/choice';
import { ALREADY_ANSWERED_TEXT } from '../model/use-answer';

import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  createIdempotencyKey,
  type InboxItem,
  type InboxResolveRequest,
} from '@/lib/api';
import { describeError, isConflict } from '@/lib/errors';
import { cn } from '@/utils/cn';

export interface InlineChoiceCardProps {
  approval: InboxItem;
  title: string;
  resolvedAnswer?: string | null;
  onAlreadyResolved?: () => void;
}

/**
 * 独立 `ello ask`（`kind === 'choice'` 且无关联 `work_item`）对话流内就地交互决策卡：
 * - 待决态严格遵循单色 `.security-surface` + `7px` 暖琥珀圆点视觉规范，严禁 `> 20px` 大面积琥珀底色；
 * - 清晰展示问题标题、可点击选项（标出推荐项）、可选自定义说明与提交按钮，调用既有 `POST /v1/inbox/:id/resolve`；
 * - 答复后原位平滑收敛为安静单行 `✓ 已答复 · <问题> → <答案>`，不出现无效的 `Open` 按钮。
 */
export function InlineChoiceCard({
  approval,
  title,
  resolvedAnswer = null,
  onAlreadyResolved,
}: InlineChoiceCardProps) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const { t, pick } = useI18n();
  const payload = approval.payload as Record<string, unknown>;
  const options = useMemo(() => parseChoiceOptions(payload), [payload]);
  const multiSelect = isChoiceMultiSelect(payload);
  const allowNote = isChoiceNoteAllowed(payload);

  const [selectedIds, setSelectedIds] = useState<string[]>(() => {
    const initial =
      options.find((opt) => opt.recommended)?.id ?? options[0]?.id;
    return initial ? [initial] : [];
  });
  const [note, setNote] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [localAnswer, setLocalAnswer] = useState<string | null>(null);
  const composingRef = useRef(false);
  const lockedRef = useRef(false);
  const idempotencyRef = useRef<{ sig: string; key: string } | null>(null);

  const effectiveResolvedAnswer = resolvedAnswer ?? localAnswer;

  const toggleOption = useCallback(
    (optId: string) => {
      if (submitting) return;
      setSelectedIds((prev) => {
        if (multiSelect) {
          return prev.includes(optId)
            ? prev.filter((id) => id !== optId)
            : [...prev, optId];
        }
        return [optId];
      });
    },
    [multiSelect, submitting],
  );

  const handleSubmit = useCallback(async () => {
    if (!shell || lockedRef.current || selectedIds.length === 0) return;
    lockedRef.current = true;
    setSubmitting(true);
    setError(null);

    const trimmedNote = allowNote ? note.trim() : '';
    const req: InboxResolveRequest = {
      kind: 'choice',
      decision: 'selected',
      selected_option_ids: selectedIds,
      note: trimmedNote || null,
      decided_via: 'app',
      expected_revision: approval.revision,
    };
    const sig = `${approval.id}:${approval.revision}:${selectedIds.join(',')}:${trimmedNote}`;
    if (!idempotencyRef.current || idempotencyRef.current.sig !== sig) {
      idempotencyRef.current = { sig, key: createIdempotencyKey() };
    }

    try {
      const result = await shell.resolveInboxItem(
        approval.id,
        req,
        idempotencyRef.current.key,
      );
      idempotencyRef.current = null;
      if (
        'already_resolved' in result &&
        (result as { already_resolved?: boolean }).already_resolved === true
      ) {
        setLocalAnswer(ALREADY_ANSWERED_TEXT);
        onAlreadyResolved?.();
      } else {
        const answerSummary =
          formatSelectedChoiceSummary(selectedIds, options, trimmedNote) ??
          pick({ zh: '已答复', en: 'Answered' });
        setLocalAnswer(answerSummary);
      }
      void queryClient.invalidateQueries({ queryKey: ['inbox'] });
      void queryClient.invalidateQueries({ queryKey: ['bots'] });
    } catch (reason) {
      if (isConflict(reason)) {
        idempotencyRef.current = null;
        setLocalAnswer(ALREADY_ANSWERED_TEXT);
        void queryClient.invalidateQueries({ queryKey: ['inbox'] });
        void queryClient.invalidateQueries({ queryKey: ['bots'] });
        onAlreadyResolved?.();
      } else {
        setError(describeError(reason).text);
      }
    } finally {
      lockedRef.current = false;
      setSubmitting(false);
    }
  }, [
    allowNote,
    approval.id,
    approval.revision,
    note,
    onAlreadyResolved,
    options,
    pick,
    queryClient,
    selectedIds,
    shell,
  ]);

  if (effectiveResolvedAnswer) {
    return (
      <div
        data-testid="inline-choice-resolved"
        data-approval-id={approval.id}
        className="ello-enter-morph flex min-h-[30px] items-center gap-2 rounded-[7px] px-2 py-1 text-[12.5px] text-muted-foreground"
      >
        <Check
          aria-hidden
          className="size-3.5 shrink-0 text-[var(--success)]"
          strokeWidth={2.2}
        />
        <span className="min-w-0 flex-1 truncate">
          {pick({ zh: '已答复', en: 'Answered' })} · {title} →{' '}
          <span className="font-medium text-foreground">
            {effectiveResolvedAnswer}
          </span>
        </span>
      </div>
    );
  }

  return (
    <section
      aria-label={title}
      data-testid="inline-choice-card"
      data-approval-id={approval.id}
      data-security-surface="true"
      className="security-surface my-1 flex flex-col gap-3 rounded-[10px] border border-[var(--sec-border)] bg-[var(--sec-surface)] px-4 py-3.5 text-[var(--sec-fg)] shadow-[var(--sec-shadow)]"
    >
      <div className="flex flex-wrap items-start justify-between gap-x-2.5 gap-y-1.5">
        <div className="flex min-w-0 flex-1 basis-[200px] items-start gap-2.5">
          <span
            aria-hidden
            title={pick({ zh: '等待你的选择', en: 'Waiting for your choice' })}
            className="inline-flex h-5 w-4 shrink-0 items-center justify-center"
          >
            <span className="size-[7px] rounded-full bg-[var(--sec-dot-amber)]" />
          </span>
          <div className="min-w-0 flex-1 text-[13.5px] leading-[1.45] font-semibold tracking-[-0.01em] [overflow-wrap:anywhere] break-words text-[var(--sec-fg)]">
            {title}
          </div>
        </div>
        <span
          title={`#${approval.id}`}
          data-testid="inline-choice-id-badge"
          className="inline-flex h-5 max-w-[110px] shrink-0 items-center rounded-[5px] border border-[var(--sec-border)] bg-[var(--sec-code-bg)] px-1.5 font-mono text-[11px] font-medium text-[var(--sec-muted)] tabular-nums"
        >
          <span className="truncate">#{approval.id}</span>
        </span>
      </div>

      {options.length > 0 && (
        <div
          role={multiSelect ? 'group' : 'radiogroup'}
          aria-label={title}
          className="flex flex-col gap-1.5"
        >
          {options.map((opt) => {
            const selected = selectedIds.includes(opt.id);
            return (
              <button
                key={opt.id}
                type="button"
                role={multiSelect ? undefined : 'radio'}
                aria-checked={multiSelect ? undefined : selected}
                aria-pressed={multiSelect ? selected : undefined}
                disabled={submitting}
                data-testid={`inline-choice-option-${opt.id}`}
                onClick={() => {
                  toggleOption(opt.id);
                }}
                className={cn(
                  'ello-press-subtle flex w-full items-center gap-2.5 rounded-[7px] border px-3 py-2 text-left text-[12.5px] transition-[background-color,border-color,color] duration-[120ms] focus-visible:outline-2 focus-visible:outline-ring',
                  selected
                    ? 'border-[var(--sec-fg)]/45 bg-[var(--sec-hover)] font-medium text-[var(--sec-fg)]'
                    : 'border-[var(--sec-border)] bg-transparent text-[var(--sec-fg)]/90 hover:bg-[var(--sec-hover)]',
                )}
              >
                <span
                  aria-hidden
                  className={cn(
                    'flex size-3.5 shrink-0 items-center justify-center border',
                    multiSelect ? 'rounded-[4px]' : 'rounded-full',
                    selected
                      ? 'border-[var(--sec-fg)] bg-[var(--sec-fg)] text-[var(--sec-surface)]'
                      : 'border-[var(--sec-muted)]/60',
                  )}
                >
                  {selected &&
                    (multiSelect ? (
                      <Check className="size-2.5" strokeWidth={3} />
                    ) : (
                      <span className="size-1.5 rounded-full bg-[var(--sec-surface)]" />
                    ))}
                </span>
                <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words">
                  {opt.label}
                </span>
                {opt.recommended && (
                  <span
                    data-testid={`inline-choice-recommended-${opt.id}`}
                    className="shrink-0 rounded-full border border-[var(--sec-border)] bg-[var(--sec-code-bg)] px-2 py-0.5 text-[10.5px] font-medium text-[var(--sec-muted)]"
                  >
                    {t('home.recommended')}
                  </span>
                )}
              </button>
            );
          })}
        </div>
      )}

      <div className="flex flex-wrap items-center gap-2">
        {allowNote && (
          <Input
            value={note}
            disabled={submitting}
            data-testid="inline-choice-note"
            aria-label={t('home.replyOptional')}
            placeholder={t('home.replyOptional')}
            onChange={(event) => {
              setNote(event.target.value);
            }}
            onCompositionStart={() => {
              composingRef.current = true;
            }}
            onCompositionEnd={() => {
              composingRef.current = false;
            }}
            onKeyDown={(event) => {
              if (
                composingRef.current ||
                event.nativeEvent.isComposing ||
                event.key === 'Process'
              ) {
                return;
              }
              if (event.key === 'Enter' && !event.shiftKey) {
                event.preventDefault();
                void handleSubmit();
              }
            }}
            className="h-[30px] min-w-[160px] flex-1 border-[var(--sec-border)] bg-transparent text-[12.5px] text-[var(--sec-fg)] placeholder:text-[var(--sec-muted)]"
          />
        )}
        <Button
          type="button"
          size="sm"
          loading={submitting}
          disabled={submitting || selectedIds.length === 0 || !shell}
          data-testid="inline-choice-submit"
          onClick={() => {
            void handleSubmit();
          }}
          className="ml-auto h-[30px] rounded-[7px] bg-[var(--sec-primary-bg,var(--primary))] px-3 text-[12px] font-medium text-[var(--sec-primary-fg,var(--primary-foreground))] transition-[opacity,transform] duration-[120ms] hover:opacity-90 active:scale-[0.97]"
        >
          {t('home.sendAnswer')}
        </Button>
      </div>

      {error && (
        <p role="alert" className="text-xs text-[var(--sec-danger)]">
          {pick({
            zh: `没有提交成功：${error}。可以再试一次。`,
            en: `Failed to submit: ${error}. Please try again.`,
          })}
        </p>
      )}
    </section>
  );
}
