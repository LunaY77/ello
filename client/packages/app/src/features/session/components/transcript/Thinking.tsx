import { ChevronRight } from 'lucide-react';
import { memo, useId } from 'react';

import { thinkingTail } from '../../model/thinking';

import { Breathing } from '@/components/status';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

interface Props {
  sessionId: string;
  stepKey: string;
  /** reasoning 的 summary；加密内容永不显示。 */
  text: string;
  /** 逐字流的草稿：“思考”后面带呼吸点，折叠时的预览跟着新文字走。 */
  live?: boolean;
}

/** 推理摘要：默认折叠，折叠时显示一行预览。用户展开过的保持展开。 */
export const Thinking = memo(function Thinking({
  sessionId,
  stepKey,
  text,
  live = false,
}: Props) {
  const key = `${sessionId}/${stepKey}`;
  const expanded = useUiStore((state) => state.expanded[key] ?? false);
  const setExpanded = useUiStore((state) => state.setExpanded);
  const id = useId();
  return (
    <div className="text-xs text-muted-foreground">
      <button
        type="button"
        aria-expanded={expanded}
        aria-controls={id}
        onClick={() => setExpanded(key, !expanded)}
        className="-ml-1 flex max-w-full min-w-0 items-center gap-1 rounded-sm px-1 py-0.5 text-left hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden
          className={cn(
            'size-3 shrink-0 transition-transform duration-[120ms]',
            expanded && 'rotate-90',
          )}
        />
        <span className="shrink-0">思考</span>
        {live && <Breathing className="mx-0.5" label="正在输出" />}
        {!expanded && (
          <span className="min-w-0 truncate opacity-80">
            {thinkingTail(text, 80)}
          </span>
        )}
      </button>
      <div
        id={id}
        hidden={!expanded}
        className="mt-1 ml-1.5 border-l-2 border-border pl-3 leading-[1.6] whitespace-pre-wrap"
      >
        {expanded && text}
      </div>
    </div>
  );
});
