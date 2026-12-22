import { Ban, CircleX, ShieldCheck } from 'lucide-react';
import { memo, useId } from 'react';

import { receiptText, type EventInput } from '../../model/event-input';

import { useI18n } from '@/hooks/use-i18n';
import { useWorkbenchActions, useExpanded } from '@/store/workbench';
import { cn } from '@/utils/cn';
import { timeOfDay } from '@/utils/format';

const PREVIEW_CHARS = 80;

/**
 * `approval.answered` 进会话时的回执（事件头，不是你的消息）：“你同意了 #3”加结果的开头，
 * “你同意了 #3，但执行失败”，或“你拒绝了 #3”；结果超过一行时可以展开看全文。
 */
export const ApprovalReceipt = memo(function ApprovalReceipt({
  sessionId,
  stepKey,
  input,
  at,
}: {
  sessionId: string;
  stepKey: string;
  input: EventInput;
  at: string;
}) {
  const { locale, pick } = useI18n();
  const key = `${sessionId}/${stepKey}`;
  const expanded = useExpanded(key) ?? false;
  const setExpanded = useWorkbenchActions().setExpanded;
  const id = useId();
  const denied =
    input.approval?.status === 'denied' ||
    input.approval?.decision === 'denied';
  const failed = input.approval?.status === 'failed';
  const Icon = denied ? Ban : failed ? CircleX : ShieldCheck;
  const body = input.body.trim();
  const firstLine = body.split('\n')[0] ?? '';
  const preview =
    firstLine.length > PREVIEW_CHARS
      ? `${firstLine.slice(0, PREVIEW_CHARS)}…`
      : firstLine;
  const long = body.length > preview.length;
  const heading = receiptText(input, locale);
  return (
    <section
      aria-label={heading}
      className={cn(
        'max-w-[88%] rounded-lg border border-border bg-card px-3 py-2',
        failed && 'border-destructive/40',
      )}
    >
      <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
        <Icon
          aria-hidden
          className={cn('size-3.5 shrink-0', failed && 'text-destructive')}
        />
        <span
          className={cn(
            'font-medium text-foreground',
            failed && 'text-destructive',
          )}
        >
          {heading}
        </span>
        <span className="ml-auto shrink-0 tabular-nums">
          {timeOfDay(at, locale)}
        </span>
      </div>
      {body && !expanded && (
        <div className="mt-1 text-sm break-words text-muted-foreground">
          {preview}
        </div>
      )}
      {body && expanded && (
        <pre
          id={id}
          className={cn(
            'mt-1 max-h-[calc(320rem/14)] overflow-auto rounded-md bg-muted px-2.5 py-2 font-mono text-xs leading-[1.6] break-words whitespace-pre-wrap',
          )}
        >
          {body}
        </pre>
      )}
      {long && (
        <button
          type="button"
          aria-expanded={expanded}
          aria-controls={id}
          onClick={() => {
            setExpanded(key, !expanded);
          }}
          className="mt-1 text-2xs whitespace-nowrap text-muted-foreground underline underline-offset-2 hover:text-foreground"
        >
          {expanded
            ? pick({ zh: '收起', en: 'Collapse' })
            : pick({ zh: '展开全文', en: 'Show full text' })}
        </button>
      )}
    </section>
  );
});
