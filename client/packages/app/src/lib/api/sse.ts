import { createParser } from 'eventsource-parser';
import { z } from 'zod';

import { errorFromResponse, isAbort, NetworkError } from './errors';
import { abortError, type ApiTransport } from './transport';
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

export interface GlobalStreamHandlers {
  onOpen?(): void;
  onData?(): void;
  onFrame(frame: GlobalStreamFrame): void;
}

export interface SessionStreamHandlers {
  onOpen?(): void;
  onData?(): void;
  onFrame(frame: SessionStreamFrame): void;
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
  op: z.enum([
    'created',
    'updated',
    'deleted',
    'revoked',
    'state_changed',
    'activity',
    'command',
    'navigate',
  ]),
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
    'system.notice',
    'workbench.command',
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
    logger.warn('Failed to parse SSE frame JSON', {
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
      logger.warn('Global SSE resync_required frame validation failed', {
        issues: parsed.error.issues,
      });
      return null;
    }
    return { kind: 'resync', data: parsed.data };
  }

  const parsed = GlobalDeltaSchema.safeParse(data);
  if (!parsed.success) {
    logger.warn('Global SSE delta frame validation failed', {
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
      logger.warn('Session SSE resync_required frame validation failed', {
        issues: parsed.error.issues,
      });
      return null;
    }
    return { kind: 'resync', data: parsed.data };
  }

  const parsed = SessionStreamEventSchema.safeParse(data);
  if (!parsed.success) {
    logger.warn('Session SSE event frame validation failed', {
      event: frame.event,
      issues: parsed.error.issues,
    });
    return null;
  }
  return { kind: 'event', data: parsed.data };
}

/**
 * 底层 SSE 流式消费循环：
 * - 长连接显式跳过默认超时；
 * - 每帧回调前后检查 `signal.aborted`，并在 `finally` 中安全释放 reader，杜绝连接泄漏。
 */
async function consumeSse(
  transport: ApiTransport,
  url: string,
  headers: Record<string, string>,
  signal: AbortSignal,
  onOpen: (() => void) | undefined,
  onData: (() => void) | undefined,
  onRawFrame: (frame: SseFrame) => void,
): Promise<void> {
  const request = new Request(url, {
    method: 'GET',
    headers,
    signal: transport.withNoDefaultTimeout(signal),
  });
  const response = await transport.send(request, true);
  if (!response.ok) {
    if (response.status === 401) transport.notifyUnauthorized();
    throw await errorFromResponse(response, signal);
  }
  if (!response.body) throw new NetworkError('SSE response has no body');
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  const parser = new SseParser();
  onOpen?.();
  try {
    for (;;) {
      let chunk: ReadableStreamReadResult<Uint8Array>;
      try {
        chunk = await reader.read();
      } catch (error) {
        if (isAbort(error) || signal.aborted) throw abortError(error);
        throw new NetworkError(
          error instanceof Error ? error.message : String(error),
          { cause: error },
        );
      }
      if (signal.aborted) throw abortError(signal.reason);
      const text = chunk.done
        ? decoder.decode()
        : decoder.decode(chunk.value, { stream: true });
      if (!chunk.done) onData?.();
      const isSignalAborted = () => signal.aborted;
      for (const frame of parser.push(text)) {
        onRawFrame(frame);
        if (isSignalAborted()) throw abortError(signal.reason);
      }
      if (chunk.done) return;
    }
  } finally {
    reader.cancel().catch(() => undefined);
  }
}

/** 通道一：订阅全局控制面增量流（`GET /v1/events/stream`），支持 `Last-Event-ID` 断点续传。 */
export async function streamGlobalEvents(
  transport: ApiTransport,
  lastEventId: number | undefined,
  handlers: GlobalStreamHandlers,
  signal: AbortSignal,
): Promise<void> {
  const headers: Record<string, string> = { Accept: 'text/event-stream' };
  if (lastEventId !== undefined && lastEventId > 0) {
    headers['Last-Event-ID'] = String(lastEventId);
  }
  const url =
    lastEventId !== undefined && lastEventId > 0
      ? `${transport.baseUrl}/v1/events/stream?client=gui&after=${lastEventId}`
      : `${transport.baseUrl}/v1/events/stream?client=gui`;
  await consumeSse(
    transport,
    url,
    headers,
    signal,
    () => {
      handlers.onOpen?.();
    },
    () => {
      handlers.onData?.();
    },
    (frame) => {
      const decoded = decodeGlobalEvent(frame);
      if (decoded) handlers.onFrame(decoded);
    },
  );
}

/** 通道二：订阅单会话多类型复用流（`GET /v1/sessions/{sid}/stream`），统一支持四大 Harness 与 `btw`。 */
export async function streamSession(
  transport: ApiTransport,
  sessionId: string,
  handlers: SessionStreamHandlers,
  signal: AbortSignal,
  lastEventId?: number,
): Promise<void> {
  const headers: Record<string, string> = { Accept: 'text/event-stream' };
  if (lastEventId !== undefined && lastEventId > 0) {
    headers['Last-Event-ID'] = String(lastEventId);
  }
  const base = `${transport.baseUrl}/v1/sessions/${encodeURIComponent(sessionId)}/stream`;
  const url =
    lastEventId !== undefined && lastEventId > 0
      ? `${base}?last_event_id=${lastEventId}`
      : base;
  await consumeSse(
    transport,
    url,
    headers,
    signal,
    () => {
      handlers.onOpen?.();
    },
    () => {
      handlers.onData?.();
    },
    (frame) => {
      const decoded = decodeSessionStreamEvent(frame);
      if (decoded) handlers.onFrame(decoded);
    },
  );
}
