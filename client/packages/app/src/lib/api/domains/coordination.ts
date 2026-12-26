import { createIdempotencyKey, type ApiTransport } from '../transport';
import type {
  Automation,
  AutomationPage,
  AutomationRunPage,
  BotFolderListResponse,
  BotFolderView,
  CreateAutomationInput,
  CreateBotFolderInput,
  InboxItem,
  InboxListResponse,
  InboxQuery,
  InboxResolveRequest,
  InboxResolveResponse,
  MarkBotFolderReadResponse,
  ReorderBotFoldersInput,
  SwarmMessageListResponse,
  SwarmTaskListResponse,
  TriggerAutomationRequest,
  TriggerAutomationResponse,
  UpdateAutomationInput,
  UpdateBotFolderInput,
} from '../types';

/**
 * 协同控制面接口：统一审批收件箱（Inbox）、定时/触发自动化（Automations）、
 * 多 Agent Swarm 与左侧栏 Bot 文件夹分类（Bot Folders）。
 */
export function createCoordinationApi(transport: ApiTransport) {
  return {
    // ---- Inbox ----

    listInbox: (
      query: InboxQuery = {},
      signal?: AbortSignal,
    ): Promise<InboxListResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/inbox', { params: { query }, signal }),
      );
    },

    getInboxItem: (
      itemId: string,
      signal?: AbortSignal,
    ): Promise<InboxItem> => {
      return transport.unwrap(
        transport.client.GET('/v1/inbox/{item_id}', {
          params: { path: { item_id: itemId } },
          signal,
        }),
      );
    },

    resolveInboxItem: (
      itemId: string,
      body: InboxResolveRequest,
      signal?: AbortSignal,
      idempotencyKey = createIdempotencyKey(),
    ): Promise<InboxResolveResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/inbox/{item_id}/resolve', {
          params: { path: { item_id: itemId } },
          body,
          headers: { 'Idempotency-Key': idempotencyKey },
          signal,
        }),
      );
    },

    // ---- Automations ----

    listAutomations: (
      query: {
        bot_id?: string;
        project_id?: string;
        enabled?: boolean;
        cursor?: string | null;
        limit?: number;
      } = {},
      signal?: AbortSignal,
    ): Promise<AutomationPage> => {
      return transport.unwrap(
        transport.client.GET('/v1/automations', {
          params: {
            query: {
              bot_id: query.bot_id,
              enabled_only: query.enabled,
              cursor: query.cursor,
              limit: query.limit,
            },
          },
          signal,
        }),
      );
    },

    createAutomation: (
      body: CreateAutomationInput,
      signal?: AbortSignal,
    ): Promise<Automation> => {
      return transport.unwrap(
        transport.client.POST('/v1/automations', { body, signal }),
      );
    },

    getAutomation: (
      automationId: string,
      signal?: AbortSignal,
    ): Promise<Automation> => {
      return transport.unwrap(
        transport.client.GET('/v1/automations/{automation_id}', {
          params: { path: { automation_id: automationId } },
          signal,
        }),
      );
    },

    updateAutomation: (
      automationId: string,
      body: UpdateAutomationInput,
      signal?: AbortSignal,
    ): Promise<Automation> => {
      return transport.unwrap(
        transport.client.PATCH('/v1/automations/{automation_id}', {
          params: { path: { automation_id: automationId } },
          body,
          signal,
        }),
      );
    },

    deleteAutomation: (
      automationId: string,
      signal?: AbortSignal,
    ): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/automations/{automation_id}', {
          params: { path: { automation_id: automationId } },
          signal,
        }),
      );
    },

    triggerAutomation: (
      automationId: string,
      body: TriggerAutomationRequest = {},
      signal?: AbortSignal,
      idempotencyKey = createIdempotencyKey(),
    ): Promise<TriggerAutomationResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/automations/{automation_id}/run', {
          params: { path: { automation_id: automationId } },
          body,
          headers: { 'Idempotency-Key': idempotencyKey },
          signal,
        }),
      );
    },

    listAutomationRuns: (
      automationId: string,
      query: { cursor?: string | null; limit?: number } = {},
      signal?: AbortSignal,
    ): Promise<AutomationRunPage> => {
      return transport.unwrap(
        transport.client.GET('/v1/automations/{automation_id}/runs', {
          params: { path: { automation_id: automationId }, query },
          signal,
        }),
      );
    },

    // ---- Swarms ----

    listSwarmTasks: (
      swarmId: string,
      signal?: AbortSignal,
    ): Promise<SwarmTaskListResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/swarms/{swarm_id}/tasks', {
          params: { path: { swarm_id: swarmId } },
          signal,
        }),
      );
    },

    listSwarmMessages: (
      swarmId: string,
      signal?: AbortSignal,
    ): Promise<SwarmMessageListResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/swarms/{swarm_id}/messages', {
          params: { path: { swarm_id: swarmId } },
          signal,
        }),
      );
    },

    // ---- Bot Folders ----

    listBotFolders: (signal?: AbortSignal): Promise<BotFolderListResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/bot-folders', { signal }),
      );
    },

    createBotFolder: (
      body: CreateBotFolderInput,
      signal?: AbortSignal,
    ): Promise<BotFolderView> => {
      return transport.unwrap(
        transport.client.POST('/v1/bot-folders', {
          body: {
            bot_ids: [],
            ...body,
          },
          signal,
        }),
      );
    },

    updateBotFolder: (
      folderId: string,
      body: UpdateBotFolderInput,
      signal?: AbortSignal,
    ): Promise<BotFolderView> => {
      return transport.unwrap(
        transport.client.PATCH('/v1/bot-folders/{folder_id}', {
          params: { path: { folder_id: folderId } },
          body,
          signal,
        }),
      );
    },

    reorderBotFolders: (
      body: ReorderBotFoldersInput,
      signal?: AbortSignal,
    ): Promise<BotFolderListResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/bot-folders/reorder', {
          body,
          signal,
        }),
      );
    },

    deleteBotFolder: (
      folderId: string,
      signal?: AbortSignal,
    ): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/bot-folders/{folder_id}', {
          params: { path: { folder_id: folderId } },
          signal,
        }),
      );
    },

    markBotFolderRead: (
      folderId: string,
      signal?: AbortSignal,
    ): Promise<MarkBotFolderReadResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/bot-folders/{folder_id}/mark-read', {
          params: { path: { folder_id: folderId } },
          signal,
        }),
      );
    },
  };
}

export type CoordinationApi = ReturnType<typeof createCoordinationApi>;
