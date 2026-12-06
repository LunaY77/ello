import { Check, X } from 'lucide-react';

import { useAnswer } from '../model/use-answer';

import { Button } from '@/components/ui/button';

export function AnswerButtons({
  id,
  expectedRevision,
  expectedArgsHash,
}: {
  id: string;
  expectedRevision?: number;
  expectedArgsHash?: string | null;
}) {
  const { busy, error, answer } = useAnswer(
    id,
    expectedRevision,
    expectedArgsHash,
  );
  const working = busy !== null;
  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex flex-wrap items-center gap-3">
        <Button
          size="sm"
          disabled={working}
          aria-label={`允许 #${id}`}
          onClick={() => void answer('allow')}
        >
          <Check aria-hidden />
          {busy === 'allow' ? '处理中…' : '允许'}
        </Button>
        <Button
          size="sm"
          variant="outline"
          disabled={working}
          aria-label={`拒绝 #${id}`}
          onClick={() => void answer('deny')}
        >
          <X aria-hidden />
          {busy === 'deny' ? '处理中…' : '拒绝'}
        </Button>
      </div>
      {error && (
        <p role="alert" className="text-xs text-destructive">
          没有提交成功：{error}。可以再试一次。
        </p>
      )}
    </div>
  );
}
