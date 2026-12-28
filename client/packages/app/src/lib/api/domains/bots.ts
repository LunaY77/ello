import { createIdempotencyKey, type ApiTransport } from '../transport';
import type {
  Bot,
  BotDetail,
  BotMemoryIndexDocument,
  BotMemoryList,
  BotPage,
  BotProjectGrant,
  CreateBotInput,
  DeleteBotOptions,
  DeleteBotResult,
  HomeSessionResetRequest,
  HomeSessionResetResponse,
  MemoryRebuildResponse,
  MemoryTidyRun,
  MemoryTidyRunPage,
  MemoryTidyTriggerResponse,
  MemoryTopicArchiveRequest,
  MemoryTopicDetail,
  MemoryTopicPatchRequest,
  MemoryTopicPutRequest,
  MemoryTopicRestoreRequest,
  SoulDocument,
  SoulPutRequest,
  UndoScope,
  UndoTidyResult,
  UpdateBotInput,
} from '../types';

/**
 * Bots 控制面、项目授权、SOUL 人格文档、记忆主题与记忆整理（Memory Tidy）接口。
 */
export function createBotsApi(transport: ApiTransport) {
  return {
    listBots: (
      query: {
        include_archived?: boolean;
        include_paused?: boolean;
        cursor?: string | null;
        limit?: number;
      } = {},
      signal?: AbortSignal,
    ): Promise<BotPage> => {
      return transport.unwrap(
        transport.client.GET('/v1/bots', { params: { query }, signal }),
      );
    },

    createBot: (
      body: CreateBotInput,
      signal?: AbortSignal,
      idempotencyKey = createIdempotencyKey(),
    ): Promise<Bot> => {
      return transport.unwrap(
        transport.client.POST('/v1/bots', {
          body: {
            folder_position: 0,
            ...body,
          },
          headers: { 'Idempotency-Key': idempotencyKey },
          signal,
        }),
      );
    },

    getBot: (botId: string, signal?: AbortSignal): Promise<BotDetail> => {
      return transport.unwrap(
        transport.client.GET('/v1/bots/{bot_id}', {
          params: { path: { bot_id: botId } },
          signal,
        }),
      );
    },

    updateBot: (
      botId: string,
      body: UpdateBotInput,
      signal?: AbortSignal,
    ): Promise<Bot> => {
      return transport.unwrap(
        transport.client.PATCH('/v1/bots/{bot_id}', {
          params: { path: { bot_id: botId } },
          body,
          signal,
        }),
      );
    },

    deleteBot: (
      botId: string,
      options: DeleteBotOptions = {},
      signal?: AbortSignal,
    ): Promise<DeleteBotResult> => {
      return transport.unwrap(
        transport.client.DELETE('/v1/bots/{bot_id}', {
          params: {
            path: { bot_id: botId },
            query: {
              mode: options.mode ?? 'archive',
              reassign_to_bot_id: options.reassign_to_bot_id ?? undefined,
              force_orphan_sessions: options.force_orphan_sessions ?? undefined,
            },
          },
          signal,
        }),
      );
    },

    pauseBot: (
      botId: string,
      expectedRevision?: number,
      signal?: AbortSignal,
    ): Promise<Bot> => {
      return transport.unwrap(
        transport.client.POST('/v1/bots/{bot_id}/pause', {
          params: { path: { bot_id: botId } },
          body:
            expectedRevision !== undefined
              ? { expected_revision: expectedRevision }
              : undefined,
          signal,
        }),
      );
    },

    resumeBot: (
      botId: string,
      expectedRevision?: number,
      signal?: AbortSignal,
    ): Promise<Bot> => {
      return transport.unwrap(
        transport.client.POST('/v1/bots/{bot_id}/resume', {
          params: { path: { bot_id: botId } },
          body:
            expectedRevision !== undefined
              ? { expected_revision: expectedRevision }
              : undefined,
          signal,
        }),
      );
    },

    muteBot: (
      botId: string,
      expectedRevision?: number,
      signal?: AbortSignal,
    ): Promise<Bot> => {
      return transport.unwrap(
        transport.client.POST('/v1/bots/{bot_id}/mute', {
          params: { path: { bot_id: botId } },
          body:
            expectedRevision !== undefined
              ? { expected_revision: expectedRevision }
              : undefined,
          signal,
        }),
      );
    },

    unmuteBot: (
      botId: string,
      expectedRevision?: number,
      signal?: AbortSignal,
    ): Promise<Bot> => {
      return transport.unwrap(
        transport.client.POST('/v1/bots/{bot_id}/unmute', {
          params: { path: { bot_id: botId } },
          body:
            expectedRevision !== undefined
              ? { expected_revision: expectedRevision }
              : undefined,
          signal,
        }),
      );
    },

    grantBotProject: (
      botId: string,
      projectId: string,
      accessRole: 'readonly' | 'member' = 'member',
      signal?: AbortSignal,
    ): Promise<BotProjectGrant> => {
      return transport.unwrap(
        transport.client.PUT('/v1/bots/{bot_id}/projects/{project_id}', {
          params: { path: { bot_id: botId, project_id: projectId } },
          body: { access_role: accessRole },
          signal,
        }),
      );
    },

    revokeBotProject: (
      botId: string,
      projectId: string,
      signal?: AbortSignal,
    ): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/bots/{bot_id}/projects/{project_id}', {
          params: { path: { bot_id: botId, project_id: projectId } },
          signal,
        }),
      );
    },

    getBotSoul: (
      botId: string,
      signal?: AbortSignal,
    ): Promise<SoulDocument> => {
      return transport.unwrap(
        transport.client.GET('/v1/bots/{bot_id}/soul', {
          params: { path: { bot_id: botId } },
          signal,
        }),
      );
    },

    putBotSoul: (
      botId: string,
      body: SoulPutRequest,
      signal?: AbortSignal,
    ): Promise<SoulDocument> => {
      return transport.unwrap(
        transport.client.PUT('/v1/bots/{bot_id}/soul', {
          params: { path: { bot_id: botId } },
          body,
          signal,
        }),
      );
    },

    getBotMemoryIndex: (
      botId: string,
      signal?: AbortSignal,
    ): Promise<BotMemoryIndexDocument> => {
      return transport.unwrap(
        transport.client.GET('/v1/bots/{bot_id}/memory-index', {
          params: { path: { bot_id: botId } },
          signal,
        }),
      );
    },

    listBotMemory: (
      botId: string,
      query: {
        cursor?: string | null;
        limit?: number;
        include_archived?: boolean;
      } = {},
      signal?: AbortSignal,
    ): Promise<BotMemoryList> => {
      return transport.unwrap(
        transport.client.GET('/v1/bots/{bot_id}/memory', {
          params: { path: { bot_id: botId }, query },
          signal,
        }),
      );
    },

    getBotMemoryTopic: (
      botId: string,
      topic: string,
      signal?: AbortSignal,
    ): Promise<MemoryTopicDetail> => {
      return transport.unwrap(
        transport.client.GET('/v1/bots/{bot_id}/memory/{topic}', {
          params: { path: { bot_id: botId, topic } },
          signal,
        }),
      );
    },

    putBotMemoryTopic: (
      botId: string,
      topic: string,
      body: MemoryTopicPutRequest,
      signal?: AbortSignal,
    ): Promise<MemoryTopicDetail> => {
      return transport.unwrap(
        transport.client.PUT('/v1/bots/{bot_id}/memory/{topic}', {
          params: { path: { bot_id: botId, topic } },
          body,
          signal,
        }),
      );
    },

    patchBotMemoryTopic: (
      botId: string,
      topic: string,
      body: MemoryTopicPatchRequest,
      signal?: AbortSignal,
    ): Promise<MemoryTopicDetail> => {
      return transport.unwrap(
        transport.client.POST('/v1/bots/{bot_id}/memory/{topic}/patch', {
          params: { path: { bot_id: botId, topic } },
          body,
          signal,
        }),
      );
    },

    archiveBotMemoryTopic: (
      botId: string,
      topic: string,
      body: MemoryTopicArchiveRequest = {},
      signal?: AbortSignal,
    ): Promise<MemoryTopicDetail> => {
      return transport.unwrap(
        transport.client.POST('/v1/bots/{bot_id}/memory/{topic}/archive', {
          params: { path: { bot_id: botId, topic } },
          body,
          signal,
        }),
      );
    },

    restoreBotMemoryTopic: (
      botId: string,
      topic: string,
      body: MemoryTopicRestoreRequest = {},
      signal?: AbortSignal,
    ): Promise<MemoryTopicDetail> => {
      return transport.unwrap(
        transport.client.POST('/v1/bots/{bot_id}/memory/{topic}/restore', {
          params: { path: { bot_id: botId, topic } },
          body,
          signal,
        }),
      );
    },

    rebuildBotMemory: (
      botId: string,
      signal?: AbortSignal,
    ): Promise<MemoryRebuildResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/bots/{bot_id}/memory/rebuild', {
          params: { path: { bot_id: botId } },
          signal,
        }),
      );
    },

    deleteBotMemoryTopic: (
      botId: string,
      topic: string,
      expectedRevision: string,
      signal?: AbortSignal,
    ): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/bots/{bot_id}/memory/{topic}', {
          params: {
            path: { bot_id: botId, topic },
            query: { expected_revision: expectedRevision },
          },
          signal,
        }),
      );
    },

    listBotMemoryTidyRuns: (
      botId: string,
      query: { cursor?: string | null; limit?: number } = {},
      signal?: AbortSignal,
    ): Promise<MemoryTidyRunPage> => {
      return transport.unwrap(
        transport.client.GET('/v1/bots/{bot_id}/memory/tidy-runs', {
          params: { path: { bot_id: botId }, query },
          signal,
        }),
      );
    },

    getBotMemoryTidyRun: (
      botId: string,
      runId: string,
      signal?: AbortSignal,
    ): Promise<MemoryTidyRun> => {
      return transport.unwrap(
        transport.client.GET('/v1/bots/{bot_id}/memory/tidy-runs/{run_id}', {
          params: { path: { bot_id: botId, run_id: runId } },
          signal,
        }),
      );
    },

    triggerBotMemoryTidy: (
      botId: string,
      signal?: AbortSignal,
    ): Promise<MemoryTidyTriggerResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/bots/{bot_id}/memory/tidy', {
          params: { path: { bot_id: botId } },
          body: {},
          signal,
        }),
      );
    },

    undoBotMemoryTidy: (
      botId: string,
      runId: string,
      scope: UndoScope = 'index_only',
      signal?: AbortSignal,
    ): Promise<UndoTidyResult> => {
      return transport.unwrap(
        transport.client.POST(
          '/v1/bots/{bot_id}/memory/tidy-runs/{run_id}/undo',
          {
            params: { path: { bot_id: botId, run_id: runId } },
            body: { scope },
            signal,
          },
        ),
      );
    },

    resetBotHomeSession: (
      botId: string,
      body: HomeSessionResetRequest = { force_stop: false },
      signal?: AbortSignal,
      idempotencyKey = createIdempotencyKey(),
    ): Promise<HomeSessionResetResponse> => {
      return transport.requestJson<HomeSessionResetResponse>(
        'POST',
        `/v1/bots/${encodeURIComponent(botId)}/home-session/reset`,
        {
          body,
          headers: { 'Idempotency-Key': idempotencyKey },
          signal,
        },
      );
    },
  };
}

export type BotsApi = ReturnType<typeof createBotsApi>;
