import { ChevronRight } from 'lucide-react';
import { memo, useId } from 'react';

import { thinkingTail } from '../../model/thinking';

import { Breathing } from '@/components/status';
import { useI18n } from '@/hooks/use-i18n';
import { useWorkbenchActions, useExpanded } from '@/store/workbench';
import { cn } from '@/utils/cn';

interface Props {
  sessionId: string;
  stepKey: string;
  /** reasoning 的 summary；加密内容永不显示。 */
  text: string;
  /** 流式输出的实时响应：“思考”后面带呼吸点，折叠时的预览跟着新文字走。 */
  live?: boolean;
}

/** 推理摘要：默认折叠，折叠时显示一行预览。用户展开过的保持展开。 */
export const Thinking = memo(function Thinking({
  sessionId,
  stepKey,
  text,
  live = false,
}: Props) {
  const { pick } = useI18n();
  const key = `${sessionId}/${stepKey}`;
  const expanded = useExpanded(key) ?? false;
  const setExpanded = useWorkbenchActions().setExpanded;
  const id = useId();
  return (
    <div className="text-xs text-muted-foreground">
      <button
        type="button"
        aria-expanded={expanded}
        aria-controls={id}
        onClick={() => {
          setExpanded(key, !expanded);
        }}
        className="-ml-1 flex max-w-full min-w-0 items-center gap-1 rounded-sm px-1 py-0.5 text-left hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden
          className={cn(
            'size-3 shrink-0 transition-transform duration-[120ms]',
            expanded && 'rotate-90',
          )}
        />
        <span className="shrink-0">{pick({ zh: '思考', en: 'Thinking' })}</span>
        {live && (
          <Breathing
            className="mx-0.5"
            label={pick({ zh: '正在输出', en: 'Streaming' })}
          />
        )}
        {!expanded && (
          <span className="min-w-0 truncate">{thinkingTail(text, 80)}</span>
        )}
      </button>
      <div
        id={id}
        hidden={!expanded}
        className="mt-1 ml-1.5 space-y-1 border-l border-border pl-3 leading-[1.6] whitespace-pre-wrap"
      >
        {expanded && text}
      </div>
    </div>
  );
});
