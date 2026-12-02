import { createParser } from 'eventsource-parser';
import { z } from 'zod';

import type {
  GlobalStreamFrame,
  SessionEventType,
  SessionStreamFrame,
} from './types';

import { logger } from '@/lib/logger';

/** SSE 的一个事件帧：`id:`、`event:`（缺省 `message`）与 `data:` 负载。 */
export interface SseFrame {
  id?: string;
  event: string;
  data: string;
}

/**
 * 基于 `eventsource-parser` 的 SSE 分帧器，正确处理 `\r\n` 跨块边界、`id:` 与心跳注释。
 */
export class SseParser {
  #frames: SseFrame[] = [];
  #parser = createParser({
    onEvent: (event) => {
      this.#frames.push({
        id: event.id,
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

const HarnessIdSchema = z.enum(['native', 'claude', 'codex', 'agy']);

const GlobalDeltaSchema = z.object({
  seq: z.number().int().min(1),
  event: z.string().min(1).default('entity.changed'),
  entity: z.string().min(1),
  entity_id: z.string().min(1),
  op: z.enum(['created', 'updated', 'deleted']),
  revision: z.number().int().min(0).nullable().optional(),
  payload: z.record(z.string(), z.unknown()).default({}),
  scope: z.record(z.string(), z.string()).default({}),
  at: z.string().min(1),
});

const GlobalResyncSchema = z.object({
  event: z.literal('resync_required'),
  reason: z.string().min(1),
  requested_seq: z.number().int().nullable().optional(),
  oldest_available_seq: z.number().int().nullable().optional(),
  latest_seq: z.number().int().min(0),
  at: z.string().min(1),
});

const SESSION_EVENT_TYPES: readonly [SessionEventType, ...SessionEventType[]] =
  [
    'run.state',
    'text.delta',
    'thinking.delta',
    'tool.started',
    'tool.delta',
    'tool.finished',
    'approval.requested',
    'approval.resolved',
    'context.updated',
    'queue.updated',
    'browser.agent_cursor',
    'browser.handoff_required',
    'suggestion.generated',
    'error',
  ];

const SessionEventTypeSchema = z.enum(SESSION_EVENT_TYPES);

const SessionStreamEventSchema = z.object({
  seq: z.number().int().min(1),
  event: SessionEventTypeSchema,
  session_id: z.string().min(1),
  harness: HarnessIdSchema,
  run_id: z.string().nullable().optional(),
  payload: z.record(z.string(), z.unknown()).default({}),
  at: z.string().min(1),
});

const SessionResyncSchema = z.object({
  event: z.literal('resync_required'),
  session_id: z.string().min(1),
  reason: z.string().min(1),
  requested_seq: z.number().int().nullable().optional(),
  oldest_available_seq: z.number().int().nullable().optional(),
  latest_seq: z.number().int().min(0),
  at: z.string().min(1),
});

function parseFrameJson(frame: SseFrame): unknown {
  try {
    return JSON.parse(frame.data) as unknown;
  } catch (error) {
    logger.warn('SSE 帧 JSON 解析失败', {
      event: frame.event,
      error: error instanceof Error ? error.message : String(error),
    });
    return undefined;
  }
}

/**
 * 解析通道一（`GET /v1/events/stream`）全局控制面增量 SSE 帧。
 */
export function decodeGlobalEvent(frame: SseFrame): GlobalStreamFrame | null {
  const data = parseFrameJson(frame);
  if (data === undefined) return null;

  if (
    frame.event === 'resync_required' ||
    frame.event === 'sync.resync_required'
  ) {
    const parsed = GlobalResyncSchema.safeParse(data);
    if (!parsed.success) {
      logger.warn('Global SSE resync_required 帧校验失败', {
        issues: parsed.error.issues,
      });
      return null;
    }
    return { kind: 'resync', data: parsed.data };
  }

  const parsed = GlobalDeltaSchema.safeParse(data);
  if (!parsed.success) {
    logger.warn('Global SSE 增量帧校验失败', {
      event: frame.event,
      issues: parsed.error.issues,
    });
    return null;
  }
  return { kind: 'delta', data: parsed.data };
}

/**
 * 解析通道二（`GET /v1/sessions/{sid}/stream`）统一多 Harness 会话 SSE 帧。
 */
export function decodeSessionStreamEvent(
  frame: SseFrame,
): SessionStreamFrame | null {
  const data = parseFrameJson(frame);
  if (data === undefined) return null;

  if (frame.event === 'resync_required') {
    const parsed = SessionResyncSchema.safeParse(data);
    if (!parsed.success) {
      logger.warn('Session SSE resync_required 帧校验失败', {
        issues: parsed.error.issues,
      });
      return null;
    }
    return { kind: 'resync', data: parsed.data };
  }

  const parsed = SessionStreamEventSchema.safeParse(data);
  if (!parsed.success) {
    logger.warn('Session SSE 事件帧校验失败', {
      event: frame.event,
      issues: parsed.error.issues,
    });
    return null;
  }
  return { kind: 'event', data: parsed.data };
}
