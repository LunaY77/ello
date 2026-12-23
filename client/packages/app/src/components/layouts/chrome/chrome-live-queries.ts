import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
  type InfiniteData,
} from '@tanstack/react-query';
import { createContext, useContext, useMemo } from 'react';

import type {
  ApiClient,
  Bot,
  BotDetail,
  BotFolderListResponse,
  BotFolderView,
  BotPage,
  InboxItem,
  Session,
  SessionListResponse,
  WorkItemView,
} from '@/lib/api';

/**
 * 桌面外壳实时查询所需的最小控制面 API 契约（与 `ApiClient` 100% 兼容，可直接传入 `shell.api`）。
 */
export type ChromeLiveApi = Pick<
  ApiClient,
  | 'listBots'
  | 'listBotFolders'
  | 'listSessions'
  | 'listWorkItems'
  | 'listInbox'
  | 'getSession'
  | 'getBot'
  | 'createBotFolder'
>;

/**
 * 可选控制面 API 上下文：
 * 允许外层壳路由一次注入 `shell.api`，令 `LiveAppSidebar` 与 `LiveTopBar` 直接对接真实接口，
 * 同时保持组件层与 `features/` 的严格单向依赖边界。
 */
export const ChromeLiveApiContext = createContext<ChromeLiveApi | null>(null);

export function useChromeLiveApi(
  overrideApi?: ChromeLiveApi | null,
): ChromeLiveApi | null {
  const fromContext = useContext(ChromeLiveApiContext);
  return overrideApi !== undefined ? overrideApi : fromContext;
}

const ATTENTION_PAGE_LIMIT = 200;
const MAX_ATTENTION_PAGES = 25;

interface PaginatedAttentionPage<T extends { id: string }> {
  items: readonly T[];
  has_more?: boolean;
  next_cursor?: string | null;
}

async function fetchAllCursorPages<T extends { id: string }>(
  fetchPage: (cursor: string | undefined) => Promise<PaginatedAttentionPage<T>>,
  maxPages: number = MAX_ATTENTION_PAGES,
): Promise<T[]> {
  const merged: T[] = [];
  const seenIds = new Set<string>();
  const seenCursors = new Set<string>();
  let cursor: string | undefined;

  for (let pageIndex = 0; pageIndex < maxPages; pageIndex += 1) {
    const page = await fetchPage(cursor);
    for (const item of page.items) {
      if (seenIds.has(item.id)) continue;
      seenIds.add(item.id);
      merged.push(item);
    }
    const nextCursor =
      typeof page.next_cursor === 'string' && page.next_cursor.trim()
        ? page.next_cursor.trim()
        : null;
    if (!page.has_more || !nextCursor || seenCursors.has(nextCursor)) {
      break;
    }
    seenCursors.add(nextCursor);
    cursor = nextCursor;
  }

  return merged;
}

function flattenInfiniteItems<T extends { id: string }>(
  data: InfiniteData<{ items: T[] }> | undefined,
): T[] {
  if (!data) return [];
  const seen = new Set<string>();
  const out: T[] = [];
  for (const page of data.pages) {
    for (const item of page.items) {
      if (seen.has(item.id)) continue;
      seen.add(item.id);
      out.push(item);
    }
  }
  return out;
}

/** 共享 Query Key，与连接层 `queryKeys` 与待办聚合 `attentionQueryKeys` 100% 对齐，自动复用同一份缓存与 SSE 失效。 */
export const CHROME_QUERY_KEYS = {
  bots: () => ['bots', { include_paused: true }] as const,
  botDetail: (botId: string) => ['bot', botId] as const,
  botFolders: () => ['bot-folders'] as const,
  sessions: () =>
    [
      'sessions',
      { include_home: true, include_archived: false, limit: 200 },
    ] as const,
  sessionsWithArchived: () =>
    [
      'sessions',
      { include_home: true, include_archived: true, limit: 200 },
    ] as const,
  session: (sessionId: string) => ['session', sessionId] as const,
  needsYouWorkItems: () => ['work-items', 'attention', 'needs-you'] as const,
  pendingInbox: () =>
    ['inbox', { scope: 'attention', state: 'pending' }] as const,
};

const EMPTY_BOTS: readonly Bot[] = [];
const EMPTY_FOLDERS: readonly BotFolderView[] = [];
const EMPTY_SESSIONS: readonly Session[] = [];
const EMPTY_WORK_ITEMS: readonly WorkItemView[] = [];
const EMPTY_INBOX: readonly InboxItem[] = [];

/** 实时拉取或读取共享缓存中的 Bot 列表（`GET /v1/bots`）。 */
export function useChromeBots(
  api: ChromeLiveApi | null,
  overrideBots?: readonly Bot[],
) {
  const enabled = overrideBots === undefined && api !== null;
  const query = useInfiniteQuery<BotPage>({
    queryKey: CHROME_QUERY_KEYS.bots(),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => {
      if (!api) throw new Error('Chrome API unavailable');
      return api.listBots(
        {
          include_paused: true,
          cursor: typeof pageParam === 'string' ? pageParam : undefined,
          limit: 100,
        },
        signal,
      );
    },
    getNextPageParam: (lastPage) =>
      lastPage.has_more ? (lastPage.next_cursor ?? undefined) : undefined,
    enabled,
  });

  const cachedBots = useMemo(
    () => flattenInfiniteItems<Bot>(query.data),
    [query.data],
  );
  return {
    bots: overrideBots ?? (cachedBots.length > 0 ? cachedBots : EMPTY_BOTS),
    isLoading: enabled && query.isLoading,
    isLoaded: overrideBots !== undefined || query.isSuccess,
    allBotsLoaded:
      overrideBots !== undefined || (query.isSuccess && !query.hasNextPage),
  };
}

/** 实时拉取或读取共享缓存中的 Bot 文件夹列表（`GET /v1/bot-folders`）。 */
export function useChromeBotFolders(
  api: ChromeLiveApi | null,
  overrideFolders?: readonly BotFolderView[],
) {
  const enabled = overrideFolders === undefined && api !== null;
  const query = useQuery<BotFolderListResponse>({
    queryKey: CHROME_QUERY_KEYS.botFolders(),
    queryFn: ({ signal }) => {
      if (!api) throw new Error('Chrome API unavailable');
      return api.listBotFolders(signal);
    },
    enabled,
  });

  return {
    folders: overrideFolders ?? query.data?.items ?? EMPTY_FOLDERS,
    isLoading: enabled && query.isLoading,
    isLoaded: overrideFolders !== undefined || query.isSuccess,
  };
}

/** 实时拉取或读取共享缓存中的统一会话列表（`GET /v1/sessions`）。 */
export function useChromeSessions(
  api: ChromeLiveApi | null,
  overrideSessions?: readonly Session[],
) {
  const queryClient = useQueryClient();
  const enabled = overrideSessions === undefined && api !== null;

  const query = useInfiniteQuery<SessionListResponse>({
    queryKey: CHROME_QUERY_KEYS.sessions(),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => {
      if (!api) throw new Error('Chrome API unavailable');
      return api.listSessions(
        {
          include_home: true,
          include_archived: false,
          cursor: typeof pageParam === 'string' ? pageParam : undefined,
          limit: 200,
        },
        signal,
      );
    },
    getNextPageParam: (lastPage) =>
      lastPage.has_more ? (lastPage.next_cursor ?? undefined) : undefined,
    enabled,
  });

  // 若外层已通过含归档查询预热共享缓存（如根路由）且本查询无 API 直连，则无损读取该缓存。
  const archivedCache = !enabled
    ? queryClient.getQueryData<InfiniteData<SessionListResponse>>(
        CHROME_QUERY_KEYS.sessionsWithArchived(),
      )
    : undefined;

  const cachedSessions = useMemo(() => {
    const primary = flattenInfiniteItems<Session>(query.data);
    if (primary.length > 0) return primary;
    return flattenInfiniteItems<Session>(archivedCache);
  }, [archivedCache, query.data]);

  return {
    sessions:
      overrideSessions ??
      (cachedSessions.length > 0 ? cachedSessions : EMPTY_SESSIONS),
    allSessionsLoaded:
      overrideSessions !== undefined || (query.isSuccess && !query.hasNextPage),
    isLoading: enabled && query.isLoading,
  };
}

/** 实时拉取单个会话详情（用于直达深链 `/s/:sessionId` 且尚未出现在列表页时补齐面包屑标题）。 */
export function useChromeSessionDetail(
  api: ChromeLiveApi | null,
  sessionId: string | null,
  enabled = true,
) {
  const query = useQuery<Session>({
    queryKey: CHROME_QUERY_KEYS.session(sessionId ?? ''),
    queryFn: ({ signal }) => {
      if (!api || !sessionId) throw new Error('Chrome API unavailable');
      return api.getSession(sessionId, signal);
    },
    enabled: enabled && api !== null && Boolean(sessionId),
  });
  return query.data ?? null;
}

/** 实时拉取单个 Bot 详情（用于直达 `/b/:botId` 且列表尚未加载完成时补齐面包屑）。 */
export function useChromeBotDetail(
  api: ChromeLiveApi | null,
  botId: string | null,
  enabled = true,
) {
  const query = useQuery<BotDetail>({
    queryKey: CHROME_QUERY_KEYS.botDetail(botId ?? ''),
    queryFn: ({ signal }) => {
      if (!api || !botId) throw new Error('Chrome API unavailable');
      return api.getBot(botId, signal);
    },
    enabled: enabled && api !== null && Boolean(botId),
  });
  return query.data ?? null;
}

/** 实时分页拉取待处理工作项与 Pending Inbox（与 `useAttention()` 共用同一 Query Key）。 */
export function useChromeAttentionData(
  api: ChromeLiveApi | null,
  overrides?: {
    needsYouWorkItems?: readonly WorkItemView[];
    pendingInbox?: readonly InboxItem[];
    attentionLoaded?: boolean;
  },
) {
  const workItemsEnabled =
    overrides?.needsYouWorkItems === undefined && api !== null;
  const inboxEnabled = overrides?.pendingInbox === undefined && api !== null;

  const needsYouQuery = useQuery<WorkItemView[]>({
    queryKey: CHROME_QUERY_KEYS.needsYouWorkItems(),
    enabled: workItemsEnabled,
    queryFn: ({ signal }) => {
      if (!api) throw new Error('Chrome API unavailable');
      return fetchAllCursorPages((cursor) =>
        api.listWorkItems(
          {
            status: 'needs_you',
            limit: ATTENTION_PAGE_LIMIT,
            cursor,
          },
          signal,
        ),
      );
    },
  });

  const pendingInboxQuery = useQuery<{ items: InboxItem[] }>({
    queryKey: CHROME_QUERY_KEYS.pendingInbox(),
    enabled: inboxEnabled,
    queryFn: async ({ signal }) => {
      if (!api) throw new Error('Chrome API unavailable');
      const items = await fetchAllCursorPages((cursor) =>
        api.listInbox(
          {
            state: 'pending',
            limit: ATTENTION_PAGE_LIMIT,
            cursor,
          },
          signal,
        ),
      );
      return { items };
    },
  });

  const needsYouWorkItems =
    overrides?.needsYouWorkItems ?? needsYouQuery.data ?? EMPTY_WORK_ITEMS;
  const pendingInbox =
    overrides?.pendingInbox ?? pendingInboxQuery.data?.items ?? EMPTY_INBOX;
  const isLoaded =
    overrides?.attentionLoaded ??
    ((overrides?.needsYouWorkItems !== undefined || needsYouQuery.isSuccess) &&
      (overrides?.pendingInbox !== undefined || pendingInboxQuery.isSuccess));

  return {
    needsYouWorkItems,
    pendingInbox,
    isLoaded,
  };
}
