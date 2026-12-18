import { memo, useMemo } from 'react';

import { segmentDraftItems } from '../../model/drafts';

import { Markdown } from './Markdown';
import { StreamingToolTrace } from './StreamingToolTrace';
import { Thinking } from './Thinking';

import { useI18n } from '@/hooks/use-i18n';
import type { StreamBuffer as Draft } from '@/store/stream-buffer';

/**
 * 流式输出的一份实时响应：推理摘要用“思考”的样式，工具调用用实时活动轨迹，回答正文用回答的样式，
 * 按真实「思考 ↔ 工具批 ↔ 阶段正文」到达顺序呈现，且仅在同阶段内保证思考块居于正文上方。
 */
export const DraftView = memo(function DraftView({
  sessionId,
  draft,
}: {
  sessionId: string;
  draft: Draft;
}) {
  const { pick } = useI18n();
  const live = !draft.ended;
  const segments = useMemo(() => segmentDraftItems(draft.items), [draft.items]);

  return (
    <div
      data-draft
      aria-busy={live}
      aria-label={pick({ zh: '正在输出的回答', en: 'Streaming response' })}
      role="group"
      className="flex flex-col gap-3 select-none"
    >
      {segments.map((segment) => {
        if (segment.kind === 'reasoning') {
          return (
            <Thinking
              key={segment.key}
              sessionId={sessionId}
              stepKey={`draft:${draft.runId}:${segment.key}`}
              text={segment.text}
              live={live}
            />
          );
        }
        if (segment.kind === 'tools') {
          return (
            <StreamingToolTrace
              key={segment.key}
              tools={segment.tools}
              live={live}
            />
          );
        }
        return (
          <div
            key={segment.key}
            className="w-full max-w-full min-w-0 text-[14px] leading-[1.65]"
          >
            <Markdown text={segment.text} streaming={live} draft />
          </div>
        );
      })}
    </div>
  );
});
