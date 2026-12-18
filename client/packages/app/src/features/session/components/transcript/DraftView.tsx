import { memo, useMemo } from 'react';

import { buildDraftTimelineSegments } from '../../model/process-timeline';

import { Markdown } from './Markdown';
import { ProcessTimeline } from './ProcessTimeline';
import type { ProcessNoiseLevel } from './transcript-state';

import { useI18n } from '@/hooks/use-i18n';
import type { StreamBuffer as Draft } from '@/store/stream-buffer';

/**
 * 流式输出的实时响应（与落盘 `TurnView` 100% 同构）：
 * - 思考、阶段旁白与工具调用全部经 `buildDraftTimelineSegments` 交由统一的 `ProcessTimeline` 渲染；
 * - 位于末尾的正式答复独占下方 `14px / 1.68` 全亮度 `--foreground` 正文位，落盘替换零结构跳变。
 */
export const DraftView = memo(function DraftView({
  sessionId,
  draft,
  startedAt = null,
  noiseLevel = 'show_all',
}: {
  sessionId: string;
  draft: Draft;
  startedAt?: string | null;
  noiseLevel?: ProcessNoiseLevel;
}) {
  const { pick } = useI18n();
  const live = !draft.ended;
  const { timeline, timelineKey, finalTexts } = useMemo(
    () => buildDraftTimelineSegments(draft, { startedAt }),
    [draft, startedAt],
  );

  return (
    <div
      data-draft
      aria-busy={live}
      aria-label={pick({ zh: '正在输出的回答', en: 'Streaming response' })}
      role="group"
      className="flex flex-col gap-3.5"
    >
      {timeline && (
        <ProcessTimeline
          sessionId={sessionId}
          timelineKey={timelineKey}
          model={timeline}
          noiseLevel={noiseLevel}
        />
      )}
      {finalTexts.map((item) => (
        <div
          key={item.key}
          className="w-full max-w-full min-w-0 text-[14px] leading-[1.68] text-foreground"
        >
          <Markdown
            text={item.text}
            streaming={live}
            draft
            sessionId={sessionId}
          />
        </div>
      ))}
    </div>
  );
});
