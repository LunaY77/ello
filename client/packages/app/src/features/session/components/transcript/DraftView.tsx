import { memo, useMemo } from 'react';

import { buildDraftTimelineSegments } from '../../model/process-timeline';

import { Markdown } from './Markdown';
import { ProcessTimeline } from './ProcessTimeline';
import type { ProcessNoiseLevel } from './transcript-state';

import { useI18n } from '@/hooks/use-i18n';
import type { StreamBuffer as Draft } from '@/store/stream-buffer';

/**
 * 流式输出的实时响应（与落盘 `TurnView` 100% 同构）：
 * - 按实质正文自然切分为交替的局部 `ProcessTimeline` 与永久外露正文段；
 * - 同一轮内仅最后一个活跃局部过程组显示唯一蓝色呼吸点，落盘替换零结构跳变。
 */
export const DraftView = memo(function DraftView({
  sessionId,
  draft,
  startedAt = null,
  noiseLevel = 'show_all',
  awaitingApproval = false,
  awaitingApprovalSince = null,
}: {
  sessionId: string;
  draft: Draft;
  startedAt?: string | null;
  noiseLevel?: ProcessNoiseLevel;
  awaitingApproval?: boolean;
  awaitingApprovalSince?: string | null;
}) {
  const { pick } = useI18n();
  const live = !draft.ended;
  const { segments } = useMemo(
    () => buildDraftTimelineSegments(draft, { startedAt }),
    [draft, startedAt],
  );

  return (
    <div
      data-draft
      aria-busy={live && !awaitingApproval}
      aria-label={pick({ zh: '正在输出的回答', en: 'Streaming response' })}
      role="group"
      className="flex flex-col gap-3.5"
    >
      {segments.map((seg, idx) =>
        seg.kind === 'timeline' ? (
          <ProcessTimeline
            key={seg.key}
            sessionId={sessionId}
            timelineKey={seg.timelineKey}
            model={seg.model}
            noiseLevel={noiseLevel}
            awaitingApproval={awaitingApproval}
            awaitingApprovalSince={awaitingApprovalSince}
          />
        ) : (
          <div
            key={seg.key}
            className="w-full max-w-full min-w-0 text-[14px] leading-[1.68] text-foreground"
          >
            <Markdown
              text={seg.text}
              streaming={live && idx === segments.length - 1}
              draft
              sessionId={sessionId}
            />
          </div>
        ),
      )}
    </div>
  );
});
