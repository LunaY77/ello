import { errorFromResponse, isAbort, NetworkError } from '../errors';
import {
  abortError,
  createIdempotencyKey,
  type ApiTransport,
} from '../transport';
import type {
  MessageIngressRequest,
  MessageIngressResponse,
  QueueItem,
  QueueItemPatchRequest,
  QueueListResponse,
  RecordItem,
  RecordLine,
  RecordsPage,
  RecordsQuery,
  Session,
  SessionCreateRequest,
  SessionDelegationsResponse,
  SessionListResponse,
  SessionPatchRequest,
  SessionQuery,
  SessionRecordsResponse,
} from '../types';

/** `POST /v1/sessions/:sid/queue/:qid/promote` 后端返回的真实投递结果语义。 */
export type PromoteQueueOutcome =
  'live_steered' | 'interrupted_and_dispatched' | 'promoted_to_front';

/** 提升排队消息时的可选控制参数。 */
export interface PromoteQueueItemOptions {
  /** 为 `true` 时中止当前活跃轮次并立即派发目标队列项（供 `live_steer=false` 引擎显式打断）。 */
  interrupt?: boolean;
}

/** 队列置顶/打断发送的窄响应契约（在不改动生成 `schema.d.ts` 的前提下向后兼容可选扩展字段）。 */
export type PromoteQueueItemResponse = QueueItem & {
  promote_outcome?: PromoteQueueOutcome;
  live_steer_supported?: boolean;
  active_run_interrupted?: boolean;
  dispatched_run_id?: string;
};

function recordItemToLine(item: RecordItem): RecordLine {
  return {
    seq: item.seq,
    node_id: item.node_id,
    parent_node_id: item.parent_node_id ?? null,
    run_id: item.run_id ?? null,
    created_at: item.created_at,
    has_file_changes: item.has_file_changes,
    has_file_changes_after: item.has_file_changes_after,
    reply_to_node_id: item.reply_to_node_id ?? null,
    source_kind: item.source_kind ?? null,
    uri: item.uri,
    kind: item.kind,
    data: item.data,
  } as RecordLine;
}

/** 将后端分页记录响应归一化为前端对话流统一使用的 `RecordsPage` 结构。 */
export function normalizeRecordsPage(
  response: SessionRecordsResponse,
  query: RecordsQuery = {},
): RecordsPage {
  const records = response.items.map(recordItemToLine);
  const first = records.length > 0 ? (records[0]?.seq ?? null) : null;
  const last =
    records.length > 0 ? (records[records.length - 1]?.seq ?? null) : null;
  const hasMore = response.has_more;
  const isAround = query.around_seq !== undefined;
  const rawBefore: unknown = response.has_more_before;
  const rawAfter: unknown = response.has_more_after;
  const explicitBefore = typeof rawBefore === 'boolean' ? rawBefore : undefined;
  const explicitAfter = typeof rawAfter === 'boolean' ? rawAfter : undefined;
  const hasMoreBefore =
    explicitBefore ??
    (isAround ? false : query.after_seq === undefined ? hasMore : false);
  const hasMoreAfter =
    explicitAfter ??
    (isAround ? false : query.after_seq !== undefined ? hasMore : false);
  return {
    records,
    items: response.items,
    first_seq: first,
    last_seq: last,
    has_more_before: hasMoreBefore,
    has_more_after: hasMoreAfter,
    next_cursor: response.next_cursor ?? null,
  };
}

/**
 * 统一 Session 基础 CRUD、消息记录分页、待发队列与会话图片附件接口。
 */
export function createSessionsApi(transport: ApiTransport) {
  return {
    listSessions: (
      query: SessionQuery = {},
      signal?: AbortSignal,
    ): Promise<SessionListResponse> => {
      const params = new URLSearchParams();
      if (query.bot_id !== undefined) params.set('bot_id', query.bot_id);
      if (query.origin_bot_id !== undefined)
        params.set('origin_bot_id', query.origin_bot_id);
      if (query.project_id !== undefined)
        params.set('project_id', query.project_id);
      if (query.worktree_id !== undefined)
        params.set('worktree_id', query.worktree_id);
      if (query.session_kind !== undefined)
        params.set('session_kind', query.session_kind);
      if (query.include_ephemeral !== undefined)
        params.set('include_ephemeral', String(query.include_ephemeral));
      if (query.include_archived !== undefined)
        params.set('include_archived', String(query.include_archived));
      if (query.include_home !== undefined)
        params.set('include_home', String(query.include_home));
      if (query.unread_only !== undefined)
        params.set('unread_only', String(query.unread_only));
      if (query.live !== undefined) params.set('live', String(query.live));
      if (query.q !== undefined) params.set('q', query.q);
      if (query.cursor !== undefined && query.cursor !== null)
        params.set('cursor', query.cursor);
      if (query.limit !== undefined) params.set('limit', String(query.limit));
      const qs = params.toString();
      return transport.requestJson<SessionListResponse>(
        'GET',
        `/v1/sessions${qs ? `?${qs}` : ''}`,
        { signal },
      );
    },

    createSession: (
      body: SessionCreateRequest,
      signal?: AbortSignal,
      idempotencyKey = createIdempotencyKey(),
    ): Promise<Session> => {
      return transport.unwrap(
        transport.client.POST('/v1/sessions', {
          body,
          headers: { 'Idempotency-Key': idempotencyKey },
          signal,
        }),
      );
    },

    getSession: (sid: string, signal?: AbortSignal): Promise<Session> => {
      return transport.unwrap(
        transport.client.GET('/v1/sessions/{sid}', {
          params: { path: { sid } },
          signal,
        }),
      );
    },

    patchSession: (
      sid: string,
      body: SessionPatchRequest,
      signal?: AbortSignal,
    ): Promise<Session> => {
      return transport.unwrap(
        transport.client.PATCH('/v1/sessions/{sid}', {
          params: { path: { sid } },
          body,
          signal,
        }),
      );
    },

    deleteSession: (sid: string, signal?: AbortSignal): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/sessions/{sid}', {
          params: { path: { sid } },
          signal,
        }),
      );
    },

    records: async (
      sid: string,
      query: RecordsQuery = {},
      signal?: AbortSignal,
    ): Promise<RecordsPage> => {
      const res = await transport.unwrap(
        transport.client.GET('/v1/sessions/{sid}/records', {
          params: { path: { sid }, query },
          signal,
        }),
      );
      return normalizeRecordsPage(res, query);
    },

    sendMessage: (
      sid: string,
      body: MessageIngressRequest,
      signal?: AbortSignal,
      idempotencyKey = createIdempotencyKey(),
    ): Promise<MessageIngressResponse> => {
      const { segments, ...rest } = body;
      return transport.unwrap(
        transport.client.POST('/v1/sessions/{sid}/messages', {
          params: { path: { sid } },
          body: segments ? { ...rest, segments } : rest,
          headers: { 'Idempotency-Key': idempotencyKey },
          signal,
        }),
      );
    },

    listQueue: (
      sid: string,
      signal?: AbortSignal,
    ): Promise<QueueListResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/sessions/{sid}/queue', {
          params: { path: { sid } },
          signal,
        }),
      );
    },

    listSessionDelegations: (
      sid: string,
      signal?: AbortSignal,
    ): Promise<SessionDelegationsResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/sessions/{sid}/delegations', {
          params: { path: { sid } },
          signal,
        }),
      );
    },

    patchQueueItem: (
      sid: string,
      qid: string,
      body: QueueItemPatchRequest,
      signal?: AbortSignal,
    ): Promise<QueueItem> => {
      return transport.unwrap(
        transport.client.PATCH('/v1/sessions/{sid}/queue/{qid}', {
          params: { path: { sid, qid } },
          body,
          signal,
        }),
      );
    },

    deleteQueueItem: (
      sid: string,
      qid: string,
      signal?: AbortSignal,
    ): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/sessions/{sid}/queue/{qid}', {
          params: { path: { sid, qid } },
          signal,
        }),
      );
    },

    promoteQueueItem: (
      sid: string,
      qid: string,
      optionsOrSignal?: PromoteQueueItemOptions | AbortSignal,
      signalArg?: AbortSignal,
    ): Promise<PromoteQueueItemResponse> => {
      const isAbortSignal =
        optionsOrSignal !== undefined &&
        typeof (optionsOrSignal as AbortSignal).aborted === 'boolean';
      const options = isAbortSignal
        ? undefined
        : (optionsOrSignal as PromoteQueueItemOptions | undefined);
      const signal = isAbortSignal
        ? (optionsOrSignal as AbortSignal)
        : signalArg;
      const qs = options?.interrupt ? '?interrupt=true' : '';
      return transport.requestJson<PromoteQueueItemResponse>(
        'POST',
        `/v1/sessions/${encodeURIComponent(sid)}/queue/${encodeURIComponent(qid)}/promote${qs}`,
        { signal },
      );
    },

    /** 拉取会话消息内嵌图片附件二进制 Blob。 */
    image: async (
      sessionId: string,
      seq: number,
      index: number,
      signal?: AbortSignal,
    ): Promise<Blob> => {
      const request = new Request(
        `${transport.baseUrl}/v1/sessions/${encodeURIComponent(sessionId)}/images/${seq}/${index}`,
        { method: 'GET', signal },
      );
      const response = await transport.send(request);
      if (!response.ok) {
        if (response.status === 401) transport.notifyUnauthorized();
        throw await errorFromResponse(response, signal);
      }
      try {
        return await response.blob();
      } catch (error) {
        if (signal?.aborted || isAbort(error)) throw abortError(error);
        throw new NetworkError(
          error instanceof Error ? error.message : String(error),
          { cause: error },
        );
      }
    },
  };
}

export type SessionsApi = ReturnType<typeof createSessionsApi>;
