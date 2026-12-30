import type { ReactNode } from 'react';

import { useAnswer } from '../model/use-answer';

import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';
import type { InboxKind } from '@/lib/api';

export function AnswerButtons({
  id,
  kind,
  expectedRevision,
  expectedArgsHash,
  hint,
  onAlreadyResolved,
}: {
  id: string;
  kind?: InboxKind;
  expectedRevision?: number;
  expectedArgsHash?: string | null;
  hint?: ReactNode;
  onAlreadyResolved?: () => void;
}) {
  const { t, pick } = useI18n();
  const { busy, error, answer } = useAnswer(id, {
    kind,
    expectedRevision,
    expectedArgsHash,
    onAlreadyResolved,
  });
  const working = busy !== null;
  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex flex-wrap items-center justify-between gap-2.5">
        {hint ? (
          <span className="text-2xs text-[var(--sec-muted,var(--muted-foreground))]">
            {hint}
          </span>
        ) : null}
        <div className="ml-auto flex flex-wrap items-center gap-2">
          <Button
            size="sm"
            variant="outline"
            loading={busy === 'deny'}
            disabled={working}
            aria-label={t('approval.rejectAria', { id })}
            onClick={() => void answer('deny')}
            className="h-[30px] rounded-[var(--radius-sm)] border-[var(--sec-border,var(--border))] bg-transparent px-3 text-xs font-medium whitespace-nowrap text-[var(--sec-muted,var(--muted-foreground))] transition-[background-color,color,transform] duration-[120ms] hover:bg-[var(--sec-hover,var(--secondary))] hover:text-[var(--sec-fg,var(--foreground))] active:scale-[0.97]"
          >
            {t('approval.reject')}
          </Button>
          <Button
            size="sm"
            loading={busy === 'allow'}
            disabled={working}
            aria-label={t('approval.allowAria', { id })}
            onClick={() => void answer('allow')}
            className="h-[30px] rounded-[var(--radius-sm)] bg-[var(--sec-primary-bg,var(--primary))] px-3 text-xs font-medium whitespace-nowrap text-[var(--sec-primary-fg,var(--primary-foreground))] transition-[opacity,transform] duration-[120ms] hover:opacity-90 active:scale-[0.97]"
          >
            {t('approval.allow')}
          </Button>
        </div>
      </div>
      {error && (
        <p role="alert" className="text-xs text-[var(--sec-danger)]">
          {pick({
            zh: `没有提交成功：${error}。可以再试一次。`,
            en: `Submission failed: ${error}. Please try again.`,
          })}
        </p>
      )}
    </div>
  );
}
