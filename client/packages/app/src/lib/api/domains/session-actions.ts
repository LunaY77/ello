import type { components } from '../schema';
import { createIdempotencyKey, type ApiTransport } from '../transport';
import type {
  CompactSessionRequest,
  CompactSessionResponse,
  ForkResponse,
  ForkSessionInput,
  HandoverRequest,
  HandoverResponse,
  MergeSideChatRequest,
  MergeSideChatResponse,
  PromoteSessionRequest,
  ResolveBotOfferRequest,
  ResolveBotOfferResponse,
  RestoreRequest,
  RestoreResponse,
  ResumeSessionRequest,
  ResumeSessionResponse,
  RewindRequest,
  RewindResponse,
  Session,
  SessionBranchesResponse,
  StopSessionResponse,
} from '../types';

/** 旁问提炼预览草稿来源方式。 */
export type SideChatMergeDistillSource = 'llm' | 'heuristic' | 'verbatim';

/** 旁问提炼预览请求体。 */
export type PreviewSideChatMergeRequest =
  components['schemas']['PreviewSideChatMergeRequest'];

/** 旁问提炼预览响应体。 */
export type PreviewSideChatMergeResponse =
  components['schemas']['PreviewSideChatMergeResponse'];

/** 原子审批/决议动作枚举（对齐后端单事务 `ResolveBotOffer`，不修改生成的 `schema.d.ts`）。 */
export type BotOfferResolveAction = 'accept' | 'approve' | 'dismiss' | 'reopen';

/** 对 `ResolveBotOfferRequest` 的窄可选扩展：支持传入 `action` 触发服务端单事务原子创建。 */
export type ResolveBotOfferRequestCompat = ResolveBotOfferRequest & {
  action?: BotOfferResolveAction;
};

/** 对 `ResolveBotOfferResponse` 的窄可选扩展：兼容后端单事务原子创建返回的 `status: "accepted"`。 */
export type ResolveBotOfferResponseCompat = Omit<
  ResolveBotOfferResponse,
  'status'
> & {
  status?: ResolveBotOfferResponse['status'] | 'accepted';
};

/**
 * 会话运行控制与分支编排接口：
 * 停止/取消/恢复/压缩、Rewind/Restore、Fork/分支列表、Side Chat 晋升与合并、以及 Handover 交接。
 */
export function createSessionActionsApi(transport: ApiTransport) {
  return {
    stopSession: (
      sid: string,
      signal?: AbortSignal,
    ): Promise<StopSessionResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/sessions/{sid}/stop', {
          params: { path: { sid } },
          signal,
        }),
      );
    },

    cancelSession: (
      sid: string,
      signal?: AbortSignal,
    ): Promise<StopSessionResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/sessions/{sid}/cancel', {
          params: { path: { sid } },
          signal,
        }),
      );
    },

    resumeSession: (
      sid: string,
      body: Partial<ResumeSessionRequest> = {},
      signal?: AbortSignal,
    ): Promise<ResumeSessionResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/sessions/{sid}/resume', {
          params: { path: { sid } },
          body: {
            allow_in_place_handoff: body.allow_in_place_handoff ?? false,
            fallback_model: body.fallback_model ?? null,
          },
          signal,
        }),
      );
    },

    compactSession: (
      sid: string,
      body: CompactSessionRequest = {},
      signal?: AbortSignal,
    ): Promise<CompactSessionResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/sessions/{sid}/compact', {
          params: { path: { sid } },
          body,
          signal,
        }),
      );
    },

    rewindSession: async (
      sid: string,
      body: RewindRequest,
      signal?: AbortSignal,
    ): Promise<RewindResponse> => {
      const raw = await transport.unwrap(
        transport.client.POST('/v1/sessions/{sid}/rewind', {
          params: { path: { sid } },
          body,
          signal,
        }),
      );
      return {
        ...raw,
        prefill_segments: Array.isArray(raw.prefill_segments)
          ? (raw.prefill_segments as unknown as RewindResponse['prefill_segments'])
          : null,
      };
    },

    restoreRewind: (
      sid: string,
      body: RestoreRequest,
      signal?: AbortSignal,
    ): Promise<RestoreResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/sessions/{sid}/restore', {
          params: { path: { sid } },
          body,
          signal,
        }),
      );
    },

    forkSession: (
      sid: string,
      body: ForkSessionInput = {},
      signal?: AbortSignal,
      idempotencyKey = createIdempotencyKey(),
    ): Promise<ForkResponse> => {
      const requestBody = {
        mode: body.mode ?? 'standalone',
        handoff_strategy: body.handoff_strategy ?? 'recent_turns',
        up_to_node_id: body.up_to_node_id ?? null,
        target_bot_id: body.target_bot_id ?? null,
        target_harness: body.target_harness ?? null,
        title: body.title ?? null,
        ...(body.model_override !== undefined
          ? { model_override: body.model_override }
          : {}),
        ...(body.effort_override !== undefined
          ? { effort_override: body.effort_override }
          : {}),
        ...(body.fast_override !== undefined
          ? { fast_override: body.fast_override }
          : {}),
      } as unknown as components['schemas']['ForkSessionRequest'];
      return transport.unwrap(
        transport.client.POST('/v1/sessions/{sid}/fork', {
          params: { path: { sid } },
          body: requestBody,
          headers: { 'Idempotency-Key': idempotencyKey },
          signal,
        }),
      );
    },

    listSessionBranches: (
      sid: string,
      signal?: AbortSignal,
    ): Promise<SessionBranchesResponse> => {
      return transport.requestJson<SessionBranchesResponse>(
        'GET',
        `/v1/sessions/${encodeURIComponent(sid)}/branches`,
        { signal, notifyUnauthorized: false },
      );
    },

    promoteSession: (
      sid: string,
      body: PromoteSessionRequest = {},
      signal?: AbortSignal,
    ): Promise<Session> => {
      return transport.unwrap(
        transport.client.POST('/v1/sessions/{sid}/promote', {
          params: { path: { sid } },
          body,
          signal,
        }),
      );
    },

    previewSideChatMerge: (
      sid: string,
      sideId: string,
      body: Partial<PreviewSideChatMergeRequest> = {},
      signal?: AbortSignal,
    ): Promise<PreviewSideChatMergeResponse> => {
      return transport.unwrap(
        transport.client.POST(
          '/v1/sessions/{sid}/side-chats/{side_id}/merge-preview',
          {
            params: { path: { sid, side_id: sideId } },
            body: {
              mode: body.mode ?? 'summary',
            },
            signal,
          },
        ),
      );
    },

    mergeSideChat: (
      sid: string,
      sideId: string,
      body: Partial<MergeSideChatRequest> = {},
      signal?: AbortSignal,
    ): Promise<MergeSideChatResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/sessions/{sid}/side-chats/{side_id}/merge', {
          params: { path: { sid, side_id: sideId } },
          body: {
            mode: body.mode ?? 'summary',
            conclusion: body.conclusion ?? null,
          },
          signal,
        }),
      );
    },

    handoverSession: (
      sid: string,
      body: HandoverRequest,
      signal?: AbortSignal,
      idempotencyKey = createIdempotencyKey(),
    ): Promise<HandoverResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/sessions/{sid}/handover', {
          params: { path: { sid } },
          body,
          headers: { 'Idempotency-Key': idempotencyKey },
          signal,
        }),
      );
    },

    resolveBotOffer: (
      sid: string,
      offerId: string,
      body: ResolveBotOfferRequestCompat,
      signal?: AbortSignal,
    ): Promise<ResolveBotOfferResponseCompat> => {
      return transport.requestJson<ResolveBotOfferResponseCompat>(
        'POST',
        `/v1/sessions/${encodeURIComponent(sid)}/bot-offers/${encodeURIComponent(offerId)}`,
        { body, signal },
      );
    },
  };
}

export type SessionActionsApi = ReturnType<typeof createSessionActionsApi>;
