import { createParser } from 'eventsource-parser';
import { z } from 'zod';

import type { StreamEvent } from './types';

import { logger } from '@/lib/logger';

/** SSE 的一个事件：`event:` 字段（缺省 `message`）与 `data:` 各行用换行连起来的文字。 */
export interface SseFrame {
  event: string;
  data: string;
}

/**
 * 基于 `eventsource-parser` 的 SSE 分帧器，正确处理 `\r\n` 跨块边界与心跳注释。
 */
export class SseParser {
  #frames: SseFrame[] = [];
  #parser = createParser({
    onEvent: (event) => {
      this.#frames.push({
        event: event.event ?? 'message',
        data: event.data,
      });
    },
  });

  push(chunk: string): SseFrame[] {
    this.#parser.feed(chunk);
    if (this.#frames.length === 0) return [];
    const out = this.#frames;
    this.#frames = [];
    return out;
  }
}

const StreamItemSchema = z.object({
  kind: z.enum(['text', 'reasoning']),
  item_index: z.number().int().min(0),
  text: z.string(),
});

const FullEventSchema = z.object({
  run_id: z.string(),
  items: z.array(StreamItemSchema),
});

const DeltaEventSchema = StreamItemSchema.extend({
  run_id: z.string(),
});

const RunIdEventSchema = z.object({
  run_id: z.string(),
});

/**
 * 把一个 SSE 事件解成流式输出的事件（契约 §10.10）：事件名取 `event:` 字段，`data:` 是 JSON。
 * 未知的事件名、不是 JSON 或缺字段时记录诊断告警并返回 null，调用方跳过它。
 */
export function decodeStreamEvent(frame: SseFrame): StreamEvent | null {
  let data: unknown;
  try {
    data = JSON.parse(frame.data);
  } catch (error) {
    logger.warn('SSE 帧 JSON 解析失败', {
      event: frame.event,
      error: error instanceof Error ? error.message : String(error),
    });
    return null;
  }

  switch (frame.event) {
    case 'full': {
      const parsed = FullEventSchema.safeParse(data);
      if (!parsed.success) {
        logger.warn('SSE full 帧校验失败', { issues: parsed.error.issues });
        return null;
      }
      return { event: 'full', ...parsed.data };
    }
    case 'delta': {
      const parsed = DeltaEventSchema.safeParse(data);
      if (!parsed.success) {
        logger.warn('SSE delta 帧校验失败', { issues: parsed.error.issues });
        return null;
      }
      return { event: 'delta', ...parsed.data };
    }
    case 'discard':
    case 'end': {
      const parsed = RunIdEventSchema.safeParse(data);
      if (!parsed.success) {
        logger.warn(`SSE ${frame.event} 帧校验失败`, {
          issues: parsed.error.issues,
        });
        return null;
      }
      return { event: frame.event, run_id: parsed.data.run_id };
    }
    default:
      logger.warn('收到未知的 SSE 事件名', { event: frame.event });
      return null;
  }
}
