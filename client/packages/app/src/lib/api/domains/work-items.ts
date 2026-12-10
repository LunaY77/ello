import { createIdempotencyKey, type ApiTransport } from '../transport';
import type {
  CreateWorkItemCommentInput,
  CreateWorkItemDependencyInput,
  CreateWorkItemInput,
  CreateWorkItemLinkInput,
  UpdateWorkItemInput,
  WorkItemCommentListResponse,
  WorkItemCommentQuery,
  WorkItemCommentView,
  WorkItemDependencyView,
  WorkItemDetailView,
  WorkItemLinkView,
  WorkItemListResponse,
  WorkItemQuery,
  WorkItemView,
} from '../types';

/** 兼容历史调用方的 `(signal, idempotencyKey)` 与 `({ idempotencyKey }, signal)` 两种重载签名。 */
function resolveSignalAndIdempotencyKey(
  signalOrOptions?: AbortSignal | { idempotencyKey?: string },
  idempotencyKeyOrSignal?: string | AbortSignal,
): { signal?: AbortSignal; idempotencyKey: string } {
  const isOpts =
    signalOrOptions !== undefined && !(signalOrOptions instanceof AbortSignal);
  const signal = isOpts
    ? idempotencyKeyOrSignal instanceof AbortSignal
      ? idempotencyKeyOrSignal
      : undefined
    : signalOrOptions;
  const idempotencyKey = isOpts
    ? (signalOrOptions.idempotencyKey ?? createIdempotencyKey())
    : typeof idempotencyKeyOrSignal === 'string'
      ? idempotencyKeyOrSignal
      : createIdempotencyKey();
  return { signal, idempotencyKey };
}

/**
 * Work Items 控制面接口（任务 CRUD、评论、关联链接与前置依赖管理）。
 */
export function createWorkItemsApi(transport: ApiTransport) {
  const updateWorkItem = (
    itemId: string,
    body: UpdateWorkItemInput,
    signal?: AbortSignal,
  ): Promise<WorkItemView> =>
    transport.unwrap(
      transport.client.PATCH('/v1/items/{item_id}', {
        params: { path: { item_id: itemId } },
        body,
        signal,
      }),
    );

  return {
    listWorkItems: async (
      query: WorkItemQuery = {},
      signal?: AbortSignal,
    ): Promise<WorkItemListResponse> => {
      const res = await transport.unwrap(
        transport.client.GET('/v1/items', { params: { query }, signal }),
      );
      return {
        ...res,
        next_cursor: res.next_cursor ?? null,
      };
    },

    createWorkItem: (
      body: CreateWorkItemInput,
      signalOrOptions?: AbortSignal | { idempotencyKey?: string },
      idempotencyKeyOrSignal?: string | AbortSignal,
    ): Promise<WorkItemView> => {
      const { signal, idempotencyKey } = resolveSignalAndIdempotencyKey(
        signalOrOptions,
        idempotencyKeyOrSignal,
      );
      return transport.unwrap(
        transport.client.POST('/v1/items', {
          body: {
            description: '',
            done_means: '',
            status: 'planned',
            priority: 'p2',
            depends_on_item_ids: [],
            ...body,
          },
          headers: { 'Idempotency-Key': idempotencyKey },
          signal,
        }),
      );
    },

    getWorkItem: (
      itemId: string,
      signal?: AbortSignal,
    ): Promise<WorkItemDetailView> => {
      return transport.unwrap(
        transport.client.GET('/v1/items/{item_id}', {
          params: { path: { item_id: itemId } },
          signal,
        }),
      );
    },

    updateWorkItem,

    patchWorkItem: (
      itemId: string,
      body: UpdateWorkItemInput,
      signal?: AbortSignal,
    ): Promise<WorkItemView> => {
      return updateWorkItem(itemId, body, signal);
    },

    deleteWorkItem: (
      itemId: string,
      force = false,
      signal?: AbortSignal,
    ): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/items/{item_id}', {
          params: { path: { item_id: itemId }, query: { force } },
          signal,
        }),
      );
    },

    listWorkItemComments: async (
      itemId: string,
      query: WorkItemCommentQuery = {},
      signal?: AbortSignal,
    ): Promise<WorkItemCommentListResponse> => {
      const res = await transport.unwrap(
        transport.client.GET('/v1/items/{item_id}/comments', {
          params: { path: { item_id: itemId }, query },
          signal,
        }),
      );
      return {
        ...res,
        next_cursor: res.next_cursor ?? null,
      };
    },

    createWorkItemComment: (
      itemId: string,
      body: CreateWorkItemCommentInput,
      signalOrOptions?: AbortSignal | { idempotencyKey?: string },
      idempotencyKeyOrSignal?: string | AbortSignal,
    ): Promise<WorkItemCommentView> => {
      const { signal, idempotencyKey } = resolveSignalAndIdempotencyKey(
        signalOrOptions,
        idempotencyKeyOrSignal,
      );
      return transport.unwrap(
        transport.client.POST('/v1/items/{item_id}/comments', {
          params: { path: { item_id: itemId } },
          body: {
            author_kind: 'user',
            attachments: [],
            ...body,
          },
          headers: { 'Idempotency-Key': idempotencyKey },
          signal,
        }),
      );
    },

    createWorkItemLink: (
      itemId: string,
      body: CreateWorkItemLinkInput,
      signal?: AbortSignal,
    ): Promise<WorkItemLinkView> => {
      return transport.unwrap(
        transport.client.POST('/v1/items/{item_id}/links', {
          params: { path: { item_id: itemId } },
          body,
          signal,
        }),
      );
    },

    deleteWorkItemLink: (
      itemId: string,
      linkId: string,
      signal?: AbortSignal,
    ): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/items/{item_id}/links/{link_id}', {
          params: { path: { item_id: itemId, link_id: linkId } },
          signal,
        }),
      );
    },

    createWorkItemDependency: (
      itemId: string,
      body: CreateWorkItemDependencyInput,
      signal?: AbortSignal,
    ): Promise<WorkItemDependencyView> => {
      return transport.unwrap(
        transport.client.POST('/v1/items/{item_id}/dependencies', {
          params: { path: { item_id: itemId } },
          body,
          signal,
        }),
      );
    },

    deleteWorkItemDependency: (
      itemId: string,
      dependsOnItemId: string,
      signal?: AbortSignal,
    ): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE(
          '/v1/items/{item_id}/dependencies/{depends_on_item_id}',
          {
            params: {
              path: { item_id: itemId, depends_on_item_id: dependsOnItemId },
            },
            signal,
          },
        ),
      );
    },
  };
}

export type WorkItemsApi = ReturnType<typeof createWorkItemsApi>;
