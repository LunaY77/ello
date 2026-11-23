import { Check, X } from 'lucide-react';

import { useAnswer } from '../model/use-answer';

import { Button } from '@/components/ui/button';

/**
 * 允许与拒绝两个按钮。点了之后两个都进入处理中、不能再点；失败时原因留在下面，可以再点。
 * 两个按钮之间留出间距，“允许”是实心的主按钮，“拒绝”是描边的次按钮，按钮上写明编号。
 */
export function AnswerButtons({ id }: { id: number }) {
  const { busy, error, answer } = useAnswer(id);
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
