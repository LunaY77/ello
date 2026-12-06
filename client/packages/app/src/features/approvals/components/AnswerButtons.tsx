import { Check, X } from 'lucide-react';

import { useAnswer } from '../model/use-answer';

import { Button } from '@/components/ui/button';
import type { InboxKind } from '@/lib/api';

export function AnswerButtons({
  id,
  kind,
  expectedRevision,
  expectedArgsHash,
  onAlreadyResolved,
}: {
  id: string;
  kind?: InboxKind;
  expectedRevision?: number;
  expectedArgsHash?: string | null;
  onAlreadyResolved?: () => void;
}) {
  const { busy, error, answer } = useAnswer(id, {
    kind,
    expectedRevision,
    expectedArgsHash,
    onAlreadyResolved,
  });
  const working = busy !== null;
  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex flex-wrap items-center gap-2.5">
        <Button
          size="sm"
          loading={busy === 'allow'}
          disabled={working}
          aria-label={`允许 #${id}`}
          onClick={() => void answer('allow')}
          className="bg-[var(--sec-primary-bg)] text-[var(--sec-primary-fg)] hover:bg-[var(--sec-primary-bg)]/90"
        >
          <Check aria-hidden />
          允许
        </Button>
        <Button
          size="sm"
          variant="outline"
          loading={busy === 'deny'}
          disabled={working}
          aria-label={`拒绝 #${id}`}
          onClick={() => void answer('deny')}
          className="border-[var(--sec-border)] bg-[var(--sec-bg)] text-[var(--sec-fg)] hover:bg-[var(--sec-surface)] hover:text-[var(--sec-fg)]"
        >
          <X aria-hidden />
          拒绝
        </Button>
      </div>
      {error && (
        <p role="alert" className="text-xs text-[var(--sec-danger)]">
          没有提交成功：{error}。可以再试一次。
        </p>
      )}
    </div>
  );
}
