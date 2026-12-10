import { memo } from 'react';

import { Markdown } from './Markdown';
import { Thinking } from './Thinking';

import type { StreamBuffer as Draft } from '@/store/stream-buffer';

/**
 * 流式输出的一份实时响应：推理摘要用“思考”的样式，回答正文用回答的样式，按到达的顺序排列。
 * 实时响应只是显示：不能选中（复制的是写进记录后的回答），记录读到后整份换成记录里的步骤。
 */
export const DraftView = memo(function DraftView({
  sessionId,
  draft,
}: {
  sessionId: string;
  draft: Draft;
}) {
  const live = !draft.ended;
  return (
    <div
      data-draft
      aria-busy={live}
      aria-label="正在输出的回答"
      role="group"
      className="flex flex-col gap-3 select-none"
    >
      {draft.items.map((item) =>
        item.kind === 'reasoning' ? (
          <Thinking
            key={`reasoning:${item.itemIndex}`}
            sessionId={sessionId}
            stepKey={`draft:${draft.runId}:${item.itemIndex}`}
            text={item.text}
            live={live}
          />
        ) : (
          <div
            key={`text:${item.itemIndex}`}
            className="max-w-[min(72ch,100%)] text-[14px] leading-[1.65]"
          >
            <Markdown text={item.text} streaming={live} draft />
          </div>
        ),
      )}
    </div>
  );
});
