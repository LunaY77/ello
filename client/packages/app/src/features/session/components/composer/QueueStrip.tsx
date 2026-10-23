import { contentText, imageCount } from '@ello/client';
import type { QueuedInput } from '@ello/protocol';

const QUEUE_VISIBLE = 3;

/** 待交付输入：只读条带，交付后从这里消失、出现在 transcript 中。 */
export function QueueStrip({ queue }: { queue: readonly QueuedInput[] }) {
  if (!queue.length) return null;
  const shown =
    queue.length > QUEUE_VISIBLE ? queue.slice(0, QUEUE_VISIBLE - 1) : queue;
  return (
    <div
      aria-label="排队的消息"
      className="mx-3 -mb-px flex animate-in flex-col gap-0.5 rounded-t-xl border border-b-0 border-border bg-muted px-3 py-1.5 duration-200 fade-in-0 slide-in-from-bottom-1"
    >
      {shown.map((input) => {
        const images = imageCount(input.content);
        return (
          <div
            key={input.id}
            className="flex min-w-0 items-center gap-2 text-xs"
          >
            <span className="shrink-0 rounded-sm bg-background px-1.5 text-2xs text-muted-foreground">
              {input.kind === 'steer' ? '追加' : '排队'}
            </span>
            <span className="min-w-0 truncate">
              {contentText(input.content).replace(/\s+/g, ' ') || '（图片）'}
            </span>
            {images > 0 && (
              <span className="shrink-0 text-2xs text-muted-foreground">
                {images} 张图片
              </span>
            )}
          </div>
        );
      })}
      {queue.length > QUEUE_VISIBLE && (
        <div className="text-2xs text-muted-foreground">
          还有 {queue.length - shown.length} 条
        </div>
      )}
    </div>
  );
}
