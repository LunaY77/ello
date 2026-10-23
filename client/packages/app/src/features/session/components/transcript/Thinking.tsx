import type { PartTiming } from '@ello/client';
import { ChevronRight } from 'lucide-react';
import { memo, useId } from 'react';

import { thinkingTail } from '../../model/thinking';

import { useNow } from '@/hooks/use-now';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';
import { duration } from '@/utils/format';

interface Props {
  sessionId: string;
  blockKey: string;
  text: string;
  timing: PartTiming | null;
  active: boolean;
}

/** 进行中显示“思考中 · 12s”与尾部预览；结束后“已思考 12s”，默认折叠。用户展开过的保持展开。 */
export const Thinking = memo(function Thinking({
  sessionId,
  blockKey,
  text,
  timing,
  active,
}: Props) {
  const key = `${sessionId}/${blockKey}`;
  const expanded = useUiStore((state) => state.expanded[key] ?? false);
  const setExpanded = useUiStore((state) => state.setExpanded);
  const now = useNow(active);
  const id = useId();
  const elapsed = timing ? (timing.endedAt ?? now) - timing.startedAt : null;
  const label = active
    ? `思考中${elapsed !== null ? ` · ${duration(elapsed)}` : ''}`
    : elapsed !== null
      ? `已思考 ${duration(elapsed)}`
      : '已思考';
  return (
    <div className="text-xs text-muted-foreground">
      <button
        type="button"
        aria-expanded={expanded}
        aria-controls={id}
        onClick={() => setExpanded(key, !expanded)}
        className="-ml-1 flex items-center gap-1 rounded-sm px-1 py-0.5 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden
          className={cn(
            'size-3 transition-transform duration-[120ms]',
            expanded && 'rotate-90',
          )}
        />
        <span className="tabular-nums">{label}</span>
      </button>
      {active && !expanded && (
        <p className="mt-0.5 truncate pl-4 opacity-80">{thinkingTail(text)}</p>
      )}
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
