import { memo, useMemo } from 'react';

import { Markdown } from './Markdown';
import { StreamingToolTrace } from './StreamingToolTrace';
import { Thinking } from './Thinking';

import { useI18n } from '@/hooks/use-i18n';
import type {
  StreamBuffer as Draft,
  StreamBufferItem,
  StreamToolItem,
} from '@/store/stream-buffer';

type DraftSegment =
  | { kind: 'reasoning'; itemIndex: number; text: string }
  | { kind: 'text'; itemIndex: number; text: string }
  | { kind: 'tools'; key: string; tools: StreamToolItem[] };

/**
 * 将流式草稿按到达顺序分段（相邻工具调用归并为同一段 `StreamingToolTrace`）。
 * 若同一 `itemIndex` 同时存在 `reasoning` 与 `text`，保证 `reasoning` 稳居其上方不跳底。
 */
function segmentDraftItems(items: readonly StreamBufferItem[]): DraftSegment[] {
  const ordered: StreamBufferItem[] = [];
  const textPositions = new Map<number, number>();
  for (const item of items) {
    if (item.kind === 'reasoning') {
      const sameIndexTextAt = textPositions.get(item.itemIndex);
      if (sameIndexTextAt !== undefined) {
        ordered.splice(sameIndexTextAt, 0, item);
        for (const [idx, pos] of textPositions) {
          if (pos >= sameIndexTextAt) textPositions.set(idx, pos + 1);
        }
        continue;
      }
    }
    if (item.kind === 'text' && !textPositions.has(item.itemIndex)) {
      textPositions.set(item.itemIndex, ordered.length);
    }
    ordered.push(item);
  }

  const segments: DraftSegment[] = [];
  for (const item of ordered) {
    if (item.kind === 'tool') {
      const prev = segments.at(-1);
      if (prev?.kind === 'tools') {
        prev.tools.push(item);
      } else {
        segments.push({
          kind: 'tools',
          key: `tools:${item.callId}`,
          tools: [item],
        });
      }
    } else {
      segments.push(item);
    }
  }
  return segments;
}

/**
 * 流式输出的一份实时响应：推理摘要用“思考”的样式，工具调用用实时活动轨迹，回答正文用回答的样式，
 * 按时序排列且保证思考块稳居正文上方。记录读到后整份换成记录里的步骤。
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
              key={`reasoning:${segment.itemIndex}`}
              sessionId={sessionId}
              stepKey={`draft:${draft.runId}:${segment.itemIndex}`}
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
            key={`text:${segment.itemIndex}`}
            className="w-full max-w-full min-w-0 text-[14px] leading-[1.65]"
          >
            <Markdown text={segment.text} streaming={live} draft />
          </div>
        );
      })}
    </div>
  );
});
