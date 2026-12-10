import type { components } from '../schema';
import { createIdempotencyKey, type ApiTransport } from '../transport';
import type {
  BotGroupListResponse,
  BotGroupMessageListResponse,
  BotGroupMessagesQuery,
  BotGroupView,
  CreateBotGroupInput,
  CreateWorkflowInput,
  InboxItem,
  InboxListResponse,
  InboxQuery,
  InboxResolveRequest,
  InboxResolveResponse,
  MarkBotGroupReadInput,
  SendBotGroupMessageInput,
  SendBotGroupMessageResponse,
  SwarmMessageListResponse,
  SwarmTaskListResponse,
  TriggerWorkflowRequest,
  TriggerWorkflowResponse,
  UpdateBotGroupInput,
  UpdateWorkflowInput,
  Workflow,
  WorkflowPage,
  WorkflowRunPage,
} from '../types';

/**
 * 协同控制面接口：统一审批收件箱（Inbox）、定时/触发工作流（Workflows）、
 * 多 Agent Swarm 与多 Bot 群聊（Bot Groups）。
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
          body: body as components['schemas']['CmdResolveRequest'],
          headers: { 'Idempotency-Key': idempotencyKey },
          signal,
        }),
      );
    },

    // ---- Workflows ----

    listWorkflows: (
      query: {
        bot_id?: string;
        project_id?: string;
        enabled?: boolean;
        cursor?: string | null;
        limit?: number;
      } = {},
      signal?: AbortSignal,
    ): Promise<WorkflowPage> => {
      return transport.unwrap(
        transport.client.GET('/v1/workflows', { params: { query }, signal }),
      );
    },

    createWorkflow: (
      body: CreateWorkflowInput,
      signal?: AbortSignal,
    ): Promise<Workflow> => {
      return transport.unwrap(
        transport.client.POST('/v1/workflows', { body, signal }),
      );
    },

    getWorkflow: (wfId: string, signal?: AbortSignal): Promise<Workflow> => {
      return transport.unwrap(
        transport.client.GET('/v1/workflows/{wf_id}', {
          params: { path: { wf_id: wfId } },
          signal,
        }),
      );
    },

    updateWorkflow: (
      wfId: string,
      body: UpdateWorkflowInput,
      signal?: AbortSignal,
    ): Promise<Workflow> => {
      return transport.unwrap(
        transport.client.PATCH('/v1/workflows/{wf_id}', {
          params: { path: { wf_id: wfId } },
          body,
          signal,
        }),
      );
    },

    deleteWorkflow: (wfId: string, signal?: AbortSignal): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/workflows/{wf_id}', {
          params: { path: { wf_id: wfId } },
          signal,
        }),
      );
    },

    triggerWorkflow: (
      wfId: string,
      body: TriggerWorkflowRequest = {},
      signal?: AbortSignal,
      idempotencyKey = createIdempotencyKey(),
    ): Promise<TriggerWorkflowResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/workflows/{wf_id}/run', {
          params: { path: { wf_id: wfId } },
          body,
          headers: { 'Idempotency-Key': idempotencyKey },
          signal,
        }),
      );
    },

    listWorkflowRuns: (
      wfId: string,
      query: { cursor?: string | null; limit?: number } = {},
      signal?: AbortSignal,
    ): Promise<WorkflowRunPage> => {
      return transport.unwrap(
        transport.client.GET('/v1/workflows/{wf_id}/runs', {
          params: { path: { wf_id: wfId }, query },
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

    // ---- Bot Groups ----

    listBotGroups: (signal?: AbortSignal): Promise<BotGroupListResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/bot-groups', { signal }),
      );
    },

    createBotGroup: (
      body: CreateBotGroupInput,
      signal?: AbortSignal,
    ): Promise<BotGroupView> => {
      return transport.unwrap(
        transport.client.POST('/v1/bot-groups', {
          body: {
            muted: false,
            ...body,
          },
          signal,
        }),
      );
    },

    getBotGroup: (
      groupId: string,
      signal?: AbortSignal,
    ): Promise<BotGroupView> => {
      return transport.unwrap(
        transport.client.GET('/v1/bot-groups/{group_id}', {
          params: { path: { group_id: groupId } },
          signal,
        }),
      );
    },

    updateBotGroup: (
      groupId: string,
      body: UpdateBotGroupInput,
      signal?: AbortSignal,
    ): Promise<BotGroupView> => {
      return transport.unwrap(
        transport.client.PATCH('/v1/bot-groups/{group_id}', {
          params: { path: { group_id: groupId } },
          body,
          signal,
        }),
      );
    },

    deleteBotGroup: (groupId: string, signal?: AbortSignal): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/bot-groups/{group_id}', {
          params: { path: { group_id: groupId } },
          signal,
        }),
      );
    },

    listBotGroupMessages: (
      groupId: string,
      query: BotGroupMessagesQuery = {},
      signal?: AbortSignal,
    ): Promise<BotGroupMessageListResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/bot-groups/{group_id}/messages', {
          params: { path: { group_id: groupId }, query },
          signal,
        }),
      );
    },

    sendBotGroupMessage: (
      groupId: string,
      body: SendBotGroupMessageInput,
      signal?: AbortSignal,
    ): Promise<SendBotGroupMessageResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/bot-groups/{group_id}/messages', {
          params: { path: { group_id: groupId } },
          body: {
            mentioned_bot_ids: [],
            sender_name: 'You',
            ...body,
          },
          signal,
        }),
      );
    },

    markBotGroupRead: (
      groupId: string,
      body: Partial<MarkBotGroupReadInput> = {},
      signal?: AbortSignal,
    ): Promise<BotGroupView> => {
      return transport.unwrap(
        transport.client.POST('/v1/bot-groups/{group_id}/read', {
          params: { path: { group_id: groupId } },
          body: { unread: body.unread ?? false },
          signal,
        }),
      );
    },
  };
}

export type CoordinationApi = ReturnType<typeof createCoordinationApi>;
