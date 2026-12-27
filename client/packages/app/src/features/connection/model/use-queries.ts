import {
  useInfiniteQuery,
  useQuery,
  type UseInfiniteQueryResult,
} from '@tanstack/react-query';
import { useMemo } from 'react';

import { useShell } from './context';
import { queryKeys } from './query-keys';

import type {
  AgyAuthStatusResponse,
  AgyQuotaSnapshot,
  AppSettings,
  Bootstrap,
  Automation,
  AutomationPage,
  AutomationRunPage,
  Bot,
  BotDetail,
  BotFolderListResponse,
  BotMemoryList,
  BotPage,
  CodeCommentListResponse,
  Connector,
  ConnectorListResponse,
  DesktopHostInfo,
  DeviceListResponse,
  DeviceView,
  FileContentResponse,
  GitDiffResult,
  GitStatusResult,
  HarnessId,
  HarnessInfo,
  HarnessListResponse,
  HostListResponse,
  InboxItem,
  InboxListResponse,
  InboxQuery,
  ListeningPortListResponse,
  MemoryTidyRunPage,
  ObservabilityStatus,
  Project,
  ProjectListResponse,
  QueueListResponse,
  SearchMode,
  SearchResponse,
  Session,
  SessionDelegationsResponse,
  SessionListResponse,
  SessionQuery,
  SkillListResponse,
  SoulDocument,
  TerminalListResponse,
  TreeResponse,
  UsageQuery,
  UsageReport,
  WhitelistListResponse,
  Worktree,
  WorktreeListResponse,
} from '@/lib/api';
import { isElectronDesktop, readDesktopLocalTextFile } from '@/lib/desktop';
import { pickText } from '@/lib/i18n';
import { getPrefsState } from '@/store/prefs';

function flattenPages<T>(
  query: UseInfiniteQueryResult<{ pages: { items: T[] }[] }>,
): T[] {
  if (!query.data) return [];
  const seen = new Set<string>();
  const out: T[] = [];
  for (const page of query.data.pages) {
    for (const item of page.items) {
      const key =
        typeof item === 'object' &&
        item !== null &&
        'id' in item &&
        typeof (item as { id: unknown }).id === 'string'
          ? (item as { id: string }).id
          : null;
      if (key !== null) {
        if (seen.has(key)) continue;
        seen.add(key);
      }
      out.push(item);
    }
  }
  return out;
}

/** 轻首屏引导聚合（`GET /v1/bootstrap`）：严禁夹带源码/Diff/PR/长消息。 */
export function useBootstrap() {
  const shell = useShell();
  return useQuery<Bootstrap>({
    queryKey: queryKeys.bootstrap(),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Not connected');
      return shell.api.bootstrap(signal);
    },
    enabled: shell !== null,
  });
}

/** 全局控制面设置（`GET /v1/settings`）。 */
export function useSettings() {
  const shell = useShell();
  return useQuery<AppSettings>({
    queryKey: queryKeys.settings(),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Not connected');
      return shell.api.getSettings(signal);
    },
    enabled: shell !== null,
  });
}

/** 动态探测的 4 大 Harness 与模型能力矩阵（`GET /v1/harnesses`）。 */
export function useHarnesses() {
  const shell = useShell();
  const query = useQuery<HarnessListResponse>({
    queryKey: queryKeys.harnesses(),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Not connected');
      return shell.api.listHarnesses({}, signal);
    },
    enabled: shell !== null,
  });
  const byId = useMemo(() => {
    const map = new Map<HarnessId, HarnessInfo>();
    for (const item of query.data?.items ?? []) {
      map.set(item.harness_id, item);
    }
    return map;
  }, [query.data]);
  return {
    ...query,
    harnesses: query.data?.items ?? [],
    byId,
  };
}

/**
 * Antigravity 当前 Google 登录态与进行中登录流（`GET /v1/harnesses/agy/auth/status`）。
 * 当存在活跃登录流（`starting` / `waiting` / `verifying`）时自动每 2 秒轮询兜底，
 * 确保浏览器本地回调自动完成后无需手动刷新即可切换到已登录状态。
 */
export function useAgyAuthStatus(enabled = true) {
  const shell = useShell();
  return useQuery<AgyAuthStatusResponse>({
    queryKey: queryKeys.agyAuth(),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Not connected');
      return shell.api.getAgyAuthStatus(signal);
    },
    enabled: shell !== null && enabled,
    refetchInterval: (query) => {
      const phase = query.state.data?.flow?.phase;
      if (
        phase === 'starting' ||
        phase === 'waiting' ||
        phase === 'verifying'
      ) {
        return 2_000;
      }
      return false;
    },
  });
}

/** Antigravity 实时分组额度池快照（`GET /v1/harnesses/agy/quota`）。 */
export function useAgyQuota(enabled = true) {
  const shell = useShell();
  return useQuery<AgyQuotaSnapshot>({
    queryKey: queryKeys.agyQuota(),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Not connected');
      return shell.api.getAgyQuota(signal);
    },
    enabled: shell !== null && enabled,
    staleTime: 60_000,
  });
}

/** 本机动态扫描 Skills 列表（`GET /v1/skills`）。 */
export function useSkills(
  query: {
    harness_id?: HarnessId;
    bot_id?: string;
    project_id?: string;
    q?: string;
  } = {},
  enabled = true,
) {
  const shell = useShell();
  const result = useQuery<SkillListResponse>({
    queryKey: queryKeys.skills(query),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Not connected');
      return shell.api.listSkills(query, signal);
    },
    enabled: shell !== null && enabled,
  });
  return {
    ...result,
    skills: result.data?.items ?? [],
  };
}

/** FinOps 全局用量与缓存节省聚合（`GET /v1/usage`）。 */
export function useUsage(query: UsageQuery = {}, enabled = true) {
  const shell = useShell();
  return useQuery<UsageReport>({
    queryKey: queryKeys.usage(query),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Not connected');
      return shell.api.getUsage(query, signal);
    },
    enabled: shell !== null && enabled,
  });
}

/** 可观测性 / Langfuse 导出状态（`GET /v1/observability/status`）。 */
export function useObservabilityStatus(enabled = true) {
  const shell = useShell();
  return useQuery<ObservabilityStatus>({
    queryKey: queryKeys.observabilityStatus(),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Not connected');
      return shell.api.getObservabilityStatus(signal);
    },
    enabled: shell !== null && enabled,
  });
}

/** 游标分页 Bot 列表（`GET /v1/bots`）。 */
export function useBots(
  query: { include_archived?: boolean; include_paused?: boolean } = {},
) {
  const shell = useShell();
  const result = useInfiniteQuery<BotPage>({
    queryKey: queryKeys.bots(query),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => {
      if (!shell) throw new Error('Not connected');
      return shell.api.listBots(
        {
          ...query,
          cursor: typeof pageParam === 'string' ? pageParam : undefined,
          limit: 100,
        },
        signal,
      );
    },
    getNextPageParam: (lastPage) =>
      lastPage.has_more ? (lastPage.next_cursor ?? undefined) : undefined,
    enabled: shell !== null,
  });
  const bots = useMemo(() => flattenPages<Bot>(result), [result]);
  return { ...result, bots };
}

export function useBotDetail(botId: string | null) {
  const shell = useShell();
  return useQuery<BotDetail>({
    queryKey: queryKeys.botDetail(botId ?? ''),
    queryFn: ({ signal }) => {
      if (!shell || !botId) throw new Error('Not connected');
      return shell.api.getBot(botId, signal);
    },
    enabled: shell !== null && Boolean(botId),
  });
}

export function useBotSoul(botId: string | null) {
  const shell = useShell();
  return useQuery<SoulDocument>({
    queryKey: queryKeys.botSoul(botId ?? ''),
    queryFn: ({ signal }) => {
      if (!shell || !botId) throw new Error('Not connected');
      return shell.api.getBotSoul(botId, signal);
    },
    enabled: shell !== null && Boolean(botId),
  });
}

export function useBotMemory(
  botId: string | null,
  options: { includeArchived?: boolean } = {},
) {
  const shell = useShell();
  const includeArchived = options.includeArchived ?? false;
  return useQuery<BotMemoryList>({
    queryKey: includeArchived
      ? ([...queryKeys.botMemory(botId ?? ''), 'with-archived'] as const)
      : queryKeys.botMemory(botId ?? ''),
    queryFn: ({ signal }) => {
      if (!shell || !botId) throw new Error('Not connected');
      return shell.api.listBotMemory(
        botId,
        {
          limit: 100,
          ...(includeArchived ? { include_archived: true } : {}),
        },
        signal,
      );
    },
    enabled: shell !== null && Boolean(botId),
  });
}

export function useBotMemoryTidyRuns(botId: string | null) {
  const shell = useShell();
  return useQuery<MemoryTidyRunPage>({
    queryKey: queryKeys.botMemoryTidyRuns(botId ?? ''),
    queryFn: ({ signal }) => {
      if (!shell || !botId) throw new Error('Not connected');
      return shell.api.listBotMemoryTidyRuns(botId, { limit: 20 }, signal);
    },
    enabled: shell !== null && Boolean(botId),
  });
}

/** 游标分页 Project 列表（`GET /v1/projects`）。 */
export function useProjects(query: { include_archived?: boolean } = {}) {
  const shell = useShell();
  const result = useInfiniteQuery<ProjectListResponse>({
    queryKey: queryKeys.projects(query),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => {
      if (!shell) throw new Error('Not connected');
      return shell.api.listProjects(
        {
          ...query,
          cursor: typeof pageParam === 'string' ? pageParam : undefined,
          limit: 100,
        },
        signal,
      );
    },
    getNextPageParam: (lastPage) =>
      lastPage.has_more ? (lastPage.next_cursor ?? undefined) : undefined,
    enabled: shell !== null,
  });
  const projects = useMemo(() => flattenPages<Project>(result), [result]);
  return { ...result, projects };
}

export function useProjectWorktrees(projectId: string | null) {
  const shell = useShell();
  const result = useQuery<WorktreeListResponse>({
    queryKey: queryKeys.worktrees(projectId ?? ''),
    queryFn: ({ signal }) => {
      if (!shell || !projectId) throw new Error('Not connected');
      return shell.api.listWorktrees(projectId, { limit: 100 }, signal);
    },
    enabled: shell !== null && Boolean(projectId),
  });
  return {
    ...result,
    worktrees: result.data?.items ?? [],
  };
}

/** 游标分页统一 Session 列表（`GET /v1/sessions`）。 */
export function useSessions(query: Omit<SessionQuery, 'cursor'> = {}) {
  const shell = useShell();
  const result = useInfiniteQuery<SessionListResponse>({
    queryKey: queryKeys.sessions(query),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => {
      if (!shell) throw new Error('Not connected');
      return shell.api.listSessions(
        {
          ...query,
          cursor: typeof pageParam === 'string' ? pageParam : undefined,
          limit: query.limit ?? 100,
        },
        signal,
      );
    },
    getNextPageParam: (lastPage) =>
      lastPage.has_more ? (lastPage.next_cursor ?? undefined) : undefined,
    enabled: shell !== null,
  });
  const sessions = useMemo(() => flattenPages<Session>(result), [result]);
  return { ...result, sessions };
}

export function useSession(sid: string | null) {
  const shell = useShell();
  return useQuery<Session>({
    queryKey: queryKeys.session(sid ?? ''),
    queryFn: ({ signal }) => {
      if (!shell || !sid) throw new Error('Not connected');
      return shell.api.getSession(sid, signal);
    },
    enabled: shell !== null && Boolean(sid),
  });
}

export function useSessionQueue(sid: string | null) {
  const shell = useShell();
  const result = useQuery<QueueListResponse>({
    queryKey: queryKeys.sessionQueue(sid ?? ''),
    queryFn: ({ signal }) => {
      if (!shell || !sid) throw new Error('Not connected');
      return shell.api.listQueue(sid, signal);
    },
    enabled: shell !== null && Boolean(sid),
  });
  return { ...result, items: result.data?.items ?? [] };
}

/** 查询会话当前委派及 Swarm 队友实时摘要（`GET /v1/sessions/{sid}/delegations`）。 */
export function useSessionDelegations(sid: string | null, enabled = true) {
  const shell = useShell();
  const result = useQuery<SessionDelegationsResponse>({
    queryKey: queryKeys.sessionDelegations(sid ?? ''),
    queryFn: ({ signal }) => {
      if (!shell || !sid) throw new Error('Not connected');
      return shell.api.listSessionDelegations(sid, signal);
    },
    enabled: shell !== null && Boolean(sid) && enabled,
    staleTime: 15_000,
    retry: false,
  });
  return { ...result, items: result.data?.items ?? [] };
}

/** 统一收件箱（`GET /v1/inbox` 游标分页）。 */
export function useInbox(
  query: Omit<InboxQuery, 'cursor'> = {},
  enabled = true,
) {
  const shell = useShell();
  const result = useInfiniteQuery<InboxListResponse>({
    queryKey: queryKeys.inbox(query),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => {
      if (!shell) throw new Error('Not connected');
      return shell.api.listInbox(
        {
          ...query,
          cursor: typeof pageParam === 'string' ? pageParam : undefined,
          limit: query.limit ?? 50,
        },
        signal,
      );
    },
    getNextPageParam: (lastPage) =>
      lastPage.has_more ? (lastPage.next_cursor ?? undefined) : undefined,
    enabled: shell !== null && enabled,
  });
  const items = useMemo(() => flattenPages<InboxItem>(result), [result]);
  return { ...result, items };
}

/** 自动化（`GET /v1/automations` 游标分页）。 */
export function useAutomations(
  query: { bot_id?: string; project_id?: string; enabled?: boolean } = {},
) {
  const shell = useShell();
  const result = useInfiniteQuery<AutomationPage>({
    queryKey: queryKeys.automations(query),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => {
      if (!shell) throw new Error('Not connected');
      return shell.api.listAutomations(
        {
          ...query,
          cursor: typeof pageParam === 'string' ? pageParam : undefined,
          limit: 50,
        },
        signal,
      );
    },
    getNextPageParam: (lastPage) =>
      lastPage.has_more ? (lastPage.next_cursor ?? undefined) : undefined,
    enabled: shell !== null,
  });
  const automations = useMemo(() => flattenPages<Automation>(result), [result]);
  return { ...result, automations };
}

export function useAutomationRuns(automationId: string | null) {
  const shell = useShell();
  return useQuery<AutomationRunPage>({
    queryKey: queryKeys.automationRuns(automationId ?? ''),
    queryFn: ({ signal }) => {
      if (!shell || !automationId) throw new Error('Not connected');
      return shell.api.listAutomationRuns(automationId, { limit: 30 }, signal);
    },
    enabled: shell !== null && Boolean(automationId),
  });
}

/** 连接器（`GET /v1/connectors` 游标分页）。 */
export function useConnectors(query: { kind?: string } = {}) {
  const shell = useShell();
  const result = useInfiniteQuery<ConnectorListResponse>({
    queryKey: queryKeys.connectors(query),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => {
      if (!shell) throw new Error('Not connected');
      return shell.api.listConnectors(
        {
          ...query,
          cursor: typeof pageParam === 'string' ? pageParam : undefined,
          limit: 50,
        },
        signal,
      );
    },
    getNextPageParam: (lastPage) =>
      lastPage.has_more ? (lastPage.next_cursor ?? undefined) : undefined,
    enabled: shell !== null,
  });
  const connectors = useMemo(() => flattenPages<Connector>(result), [result]);
  return { ...result, connectors };
}

export function useConnectorWhitelist(cid: string | null, enabled = true) {
  const shell = useShell();
  const result = useQuery<WhitelistListResponse>({
    queryKey: queryKeys.connectorWhitelist(cid ?? ''),
    queryFn: ({ signal }) => {
      if (!shell || !cid) throw new Error('Not connected');
      return shell.api.listConnectorWhitelist(cid, signal);
    },
    enabled: shell !== null && Boolean(cid) && enabled,
  });
  return { ...result, members: result.data?.items ?? [] };
}

/** 行级代码批注（`GET /v1/code-comments`）。 */
export function useCodeComments(
  query: {
    session_id?: string;
    worktree_id?: string;
    status?: 'open' | 'sent' | 'resolved';
  } = {},
  enabled = true,
) {
  const shell = useShell();
  const result = useQuery<CodeCommentListResponse>({
    queryKey: queryKeys.codeComments(query),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Not connected');
      return shell.api.listCodeComments({ ...query, limit: 100 }, signal);
    },
    enabled: shell !== null && enabled,
  });
  return { ...result, comments: result.data?.items ?? [] };
}

// ---- 按 worktree_id 懒加载的研发工作台工具 ----

export function useWorktreeTree(
  worktreeId: string | null,
  path = '',
  enabled = true,
) {
  const shell = useShell();
  return useQuery<TreeResponse>({
    queryKey: queryKeys.worktreeTree(worktreeId ?? '', path),
    queryFn: ({ signal }) => {
      if (!shell || !worktreeId) throw new Error('Not connected');
      return shell.api.getWorktreeTree(worktreeId, { path, depth: 3 }, signal);
    },
    enabled: shell !== null && Boolean(worktreeId) && enabled,
  });
}

function useWorktreeFile(
  worktreeId: string | null,
  filePath: string | null,
  enabled = true,
) {
  const shell = useShell();
  return useQuery<FileContentResponse>({
    queryKey: queryKeys.worktreeFile(worktreeId ?? '', filePath ?? ''),
    queryFn: ({ signal }) => {
      if (!shell || !worktreeId || !filePath) throw new Error('Not connected');
      return shell.api.getWorktreeFile(worktreeId, filePath, signal);
    },
    enabled:
      shell !== null && Boolean(worktreeId) && Boolean(filePath) && enabled,
  });
}

function inferLanguageFromPath(filePath: string): string {
  const base = filePath.split('/').pop() ?? '';
  const dot = base.lastIndexOf('.');
  if (dot <= 0 || dot === base.length - 1) return 'text';
  return base.slice(dot + 1).toLowerCase();
}

function pickBestSearchMatch(
  requestedPath: string,
  items: readonly { path: string }[],
): string | null {
  if (items.length === 0) return null;
  const cleanRequested = requestedPath.replace(/^\.\//, '').replace(/^\/+/, '');
  const exact = items.find((item) => item.path === cleanRequested);
  if (exact) return exact.path;

  const suffixMatches = items.filter((item) =>
    item.path.endsWith(`/${cleanRequested}`),
  );
  if (suffixMatches.length > 0) {
    suffixMatches.sort((a, b) => a.path.length - b.path.length);
    return suffixMatches[0]?.path ?? null;
  }

  const baseName = cleanRequested.split('/').pop() ?? cleanRequested;
  const baseMatches = items.filter(
    (item) => (item.path.split('/').pop() ?? item.path) === baseName,
  );
  if (baseMatches.length === 1) {
    return baseMatches[0]?.path ?? null;
  }
  if (items.length === 1) {
    return items[0]?.path ?? null;
  }
  return null;
}

const SAFE_SCOPE_ID_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/;

const EXPLICIT_FILE_SCOPE_PREFIX_RE =
  /^(worktree|bot_workspace|item_artifacts|session_scratch):([^/]+)\/(.+)$/;

const MANAGED_BOT_WORKSPACE_PATH_RE =
  /(?:^~\/\.ello|\/\.ello)\/bots\/([A-Za-z0-9][A-Za-z0-9._-]{0,127})\/workspace\/(.+)$/i;

const MANAGED_ITEM_ARTIFACTS_PATH_RE =
  /(?:^~\/\.ello|\/\.ello)\/(?:items\/([A-Za-z0-9][A-Za-z0-9._-]{0,127})\/artifacts|attachments\/([A-Za-z0-9][A-Za-z0-9._-]{0,127}))\/(.+)$/i;

/** 判断 worktreeId 是否为非 Git 虚拟文件作用域根（不应触发 Git status/diff 请求）。 */
export function isVirtualFileScopeRootId(
  worktreeId: string | null | undefined,
): boolean {
  if (!worktreeId) return false;
  return (
    worktreeId.startsWith('botws_') ||
    worktreeId.startsWith('item_') ||
    worktreeId.startsWith('scratch_') ||
    worktreeId.startsWith('bot_workspace:') ||
    worktreeId.startsWith('item_artifacts:') ||
    worktreeId.startsWith('session_scratch:')
  );
}

function hasParentTraversalSegment(relPath: string): boolean {
  return relPath.split('/').some((seg) => seg === '..');
}

function toVirtualScopeWorktreeId(
  kind: 'worktree' | 'bot_workspace' | 'item_artifacts' | 'session_scratch',
  id: string,
): string {
  switch (kind) {
    case 'bot_workspace':
      return `botws_${id}`;
    case 'item_artifacts':
      return `item_${id}`;
    case 'session_scratch':
      return `scratch_${id}`;
    default:
      return id;
  }
}

export function resolveWorkspaceFileTarget(
  worktreeId: string | null,
  normalizedInput: string,
  bootstrapWorktrees: readonly { id: string; path: string }[],
): {
  targetWorktreeId: string | null;
  targetPath: string;
  isExternalAbsolute: boolean;
} {
  if (!normalizedInput) {
    return {
      targetWorktreeId: worktreeId,
      targetPath: '',
      isExternalAbsolute: false,
    };
  }

  // 1. 显式 File-Scope Root 前缀（worktree:<id>/...、bot_workspace:<id>/...、item_artifacts:<id>/...、session_scratch:<id>/...）
  const explicitMatch = EXPLICIT_FILE_SCOPE_PREFIX_RE.exec(normalizedInput);
  if (explicitMatch) {
    const kind = explicitMatch[1] as
      'worktree' | 'bot_workspace' | 'item_artifacts' | 'session_scratch';
    const rawId = explicitMatch[2] ?? '';
    const relPath = (explicitMatch[3] ?? '').replace(/^\.\//, '');
    if (
      SAFE_SCOPE_ID_RE.test(rawId) &&
      relPath &&
      !hasParentTraversalSegment(relPath)
    ) {
      return {
        targetWorktreeId: toVirtualScopeWorktreeId(kind, rawId),
        targetPath: relPath,
        isExternalAbsolute: false,
      };
    }
  }

  // 2. 识别 `~/.ello/` 或绝对路径下的受管 Bot 工作区与 WorkItem 产物目录，跨 Web 与 Electron 统一走受控文件读取接口
  const isTildePath =
    normalizedInput === '~' || normalizedInput.startsWith('~/');
  const isAbsPath =
    normalizedInput.startsWith('/') || /^[A-Za-z]:\//.test(normalizedInput);

  if (isTildePath || isAbsPath) {
    if (isAbsPath) {
      for (const wt of bootstrapWorktrees) {
        const wtRoot = wt.path.replaceAll('\\', '/').replace(/\/+$/, '');
        if (wtRoot && normalizedInput.startsWith(`${wtRoot}/`)) {
          return {
            targetWorktreeId: wt.id,
            targetPath: normalizedInput.slice(wtRoot.length + 1),
            isExternalAbsolute: false,
          };
        }
      }
    }

    const botWsMatch = MANAGED_BOT_WORKSPACE_PATH_RE.exec(normalizedInput);
    if (botWsMatch) {
      const botId = botWsMatch[1] ?? '';
      const relPath = (botWsMatch[2] ?? '').replace(/^\.\//, '');
      if (botId && relPath && !hasParentTraversalSegment(relPath)) {
        return {
          targetWorktreeId: `botws_${botId}`,
          targetPath: relPath,
          isExternalAbsolute: false,
        };
      }
    }

    const itemArtMatch = MANAGED_ITEM_ARTIFACTS_PATH_RE.exec(normalizedInput);
    if (itemArtMatch) {
      const itemId = itemArtMatch[1] ?? itemArtMatch[2] ?? '';
      const relPath = (itemArtMatch[3] ?? '').replace(/^\.\//, '');
      if (itemId && relPath && !hasParentTraversalSegment(relPath)) {
        return {
          targetWorktreeId: `item_${itemId}`,
          targetPath: relPath,
          isExternalAbsolute: false,
        };
      }
    }

    return {
      targetWorktreeId: null,
      targetPath: normalizedInput,
      isExternalAbsolute: true,
    };
  }

  return {
    targetWorktreeId: worktreeId,
    targetPath: normalizedInput.replace(/^\.\//, ''),
    isExternalAbsolute: false,
  };
}

/**
 * 统一的工作区文件读取 Hook（带三层自动兜底）：
 * 1. 若为绝对路径，优先匹配已加载 Worktree 根目录并还原为对应 `worktreeId + relativePath`；
 * 2. 若相对路径/文件名直读 `/files/content` 404，自动调 `searchWorktree(mode='names')` 按精确后缀或唯一文件名重定向加载；
 * 3. 若为当前 Worktree 之外的本机绝对路径且在 Electron 桌面端，走受控只读 `readDesktopLocalTextFile` 兜底渲染。
 */
export function useResolvedWorkspaceFile(
  worktreeId: string | null,
  filePath: string | null,
  enabled = true,
): {
  data: FileContentResponse | undefined;
  isLoading: boolean;
  isError: boolean;
  /** 统一文件读取错误对象，供预览页展示具体失败原因与重试入口。 */
  error: unknown;
  resolvedPath: string;
  resolvedWorktreeId: string | null;
  isReadOnlyLocal: boolean;
  refetch: () => Promise<unknown>;
} {
  const shell = useShell();
  const bootstrapWorktrees = useBootstrapWorktrees();
  const normalizedInput = (filePath ?? '').trim().replaceAll('\\', '/');

  const mapped = resolveWorkspaceFileTarget(
    worktreeId,
    normalizedInput,
    bootstrapWorktrees,
  );

  const primaryQuery = useWorktreeFile(
    mapped.targetWorktreeId,
    mapped.targetPath || null,
    enabled && !mapped.isExternalAbsolute,
  );

  const searchBasename = useMemo(() => {
    if (!mapped.targetPath || mapped.isExternalAbsolute) return '';
    return mapped.targetPath.split('/').pop() ?? mapped.targetPath;
  }, [mapped.isExternalAbsolute, mapped.targetPath]);

  const shouldSearchFallback =
    enabled &&
    !mapped.isExternalAbsolute &&
    Boolean(mapped.targetWorktreeId) &&
    Boolean(searchBasename) &&
    primaryQuery.isError;

  const fallbackSearchQuery = useQuery<SearchResponse>({
    queryKey: [
      'worktree',
      mapped.targetWorktreeId ?? '',
      'resolve-name-fallback',
      mapped.targetPath,
    ],
    queryFn: ({ signal }) => {
      if (!shell || !mapped.targetWorktreeId || !searchBasename) {
        throw new Error('Not connected');
      }
      return shell.api.searchWorktree(
        mapped.targetWorktreeId,
        { mode: 'names', q: searchBasename, limit: 25 },
        signal,
      );
    },
    enabled: shell !== null && shouldSearchFallback,
    retry: false,
    staleTime: 30_000,
  });

  const matchedFallbackPath = useMemo(() => {
    if (!shouldSearchFallback || !fallbackSearchQuery.data) return null;
    const candidate = pickBestSearchMatch(
      mapped.targetPath,
      fallbackSearchQuery.data.items,
    );
    if (!candidate || candidate === mapped.targetPath) return null;
    return candidate;
  }, [fallbackSearchQuery.data, mapped.targetPath, shouldSearchFallback]);

  const fallbackFileQuery = useWorktreeFile(
    mapped.targetWorktreeId,
    matchedFallbackPath,
    enabled && Boolean(matchedFallbackPath),
  );

  const localTextQuery = useQuery<FileContentResponse>({
    queryKey: ['desktop-local-file', mapped.targetPath],
    queryFn: async () => {
      const res = await readDesktopLocalTextFile(mapped.targetPath);
      if (!res) {
        throw new Error(
          pickText(getPrefsState().locale, {
            zh: '仅桌面端支持读取工作区外本机文件',
            en: 'Reading local files outside the workspace is only supported in the desktop app',
          }),
        );
      }
      return {
        path: res.path,
        content: res.content,
        etag: `local:${res.sizeBytes}`,
        is_binary: false,
        language: inferLanguageFromPath(res.path),
        size_bytes: res.sizeBytes,
        truncated: false,
      };
    },
    enabled:
      enabled &&
      mapped.isExternalAbsolute &&
      Boolean(mapped.targetPath) &&
      isElectronDesktop(),
    retry: false,
    staleTime: 10_000,
  });

  if (mapped.isExternalAbsolute) {
    return {
      data: localTextQuery.data,
      isLoading: localTextQuery.isLoading,
      isError: !isElectronDesktop() || localTextQuery.isError,
      error:
        localTextQuery.error ??
        (!isElectronDesktop()
          ? new Error(
              pickText(getPrefsState().locale, {
                zh: '仅桌面端支持读取工作区外本机文件',
                en: 'Reading local files outside the workspace is only supported in the desktop app',
              }),
            )
          : null),
      resolvedPath: localTextQuery.data?.path ?? mapped.targetPath,
      resolvedWorktreeId: null,
      isReadOnlyLocal: true,
      refetch: () => localTextQuery.refetch(),
    };
  }

  if (matchedFallbackPath) {
    return {
      data: fallbackFileQuery.data,
      isLoading: fallbackFileQuery.isLoading,
      isError: fallbackFileQuery.isError,
      error: fallbackFileQuery.error,
      resolvedPath: matchedFallbackPath,
      resolvedWorktreeId: mapped.targetWorktreeId,
      isReadOnlyLocal: false,
      refetch: () => fallbackFileQuery.refetch(),
    };
  }

  return {
    data: primaryQuery.data,
    isLoading:
      primaryQuery.isLoading ||
      (shouldSearchFallback && fallbackSearchQuery.isLoading),
    isError:
      primaryQuery.isError &&
      (!shouldSearchFallback || !fallbackSearchQuery.isLoading),
    error: primaryQuery.error ?? fallbackSearchQuery.error,
    resolvedPath: mapped.targetPath,
    resolvedWorktreeId: mapped.targetWorktreeId,
    isReadOnlyLocal: false,
    refetch: () => primaryQuery.refetch(),
  };
}

export function useWorktreeSearch(
  worktreeId: string | null,
  query: {
    mode?: SearchMode;
    q: string;
    case_sensitive?: boolean;
    whole_word?: boolean;
  },
  enabled = true,
) {
  const shell = useShell();
  return useQuery<SearchResponse>({
    queryKey: queryKeys.worktreeSearch(worktreeId ?? '', query),
    queryFn: ({ signal }) => {
      if (!shell || !worktreeId) throw new Error('Not connected');
      return shell.api.searchWorktree(
        worktreeId,
        { ...query, limit: 100 },
        signal,
      );
    },
    enabled:
      shell !== null &&
      Boolean(worktreeId) &&
      query.q.trim().length > 0 &&
      enabled,
  });
}

export function useWorktreeGitStatus(
  worktreeId: string | null,
  repoPath?: string,
  enabled = true,
) {
  const shell = useShell();
  return useQuery<GitStatusResult>({
    queryKey: queryKeys.worktreeGitStatus(worktreeId ?? '', repoPath ?? ''),
    queryFn: ({ signal }) => {
      if (!shell || !worktreeId) throw new Error('Not connected');
      return shell.api.getWorktreeGitStatus(worktreeId, repoPath, signal);
    },
    enabled:
      shell !== null &&
      Boolean(worktreeId) &&
      !isVirtualFileScopeRootId(worktreeId) &&
      enabled,
  });
}

export function useWorktreeGitDiff(
  worktreeId: string | null,
  query: {
    scope?: string;
    repo_path?: string;
    base_ref?: string;
    exclude_tests?: boolean;
    path?: string;
    include_hunks?: boolean;
  } = {},
  enabled = true,
) {
  const shell = useShell();
  return useQuery<GitDiffResult>({
    queryKey: queryKeys.worktreeGitDiff(worktreeId ?? '', query),
    queryFn: ({ signal }) => {
      if (!shell || !worktreeId) throw new Error('Not connected');
      return shell.api.getWorktreeGitDiff(
        worktreeId,
        { include_hunks: true, ...query },
        signal,
      );
    },
    enabled:
      shell !== null &&
      Boolean(worktreeId) &&
      !isVirtualFileScopeRootId(worktreeId) &&
      enabled,
  });
}

export function useWorktreePorts(
  worktreeId: string | null,
  enabled = true,
  options?: { refetchInterval?: number | false },
) {
  const shell = useShell();
  const result = useQuery<ListeningPortListResponse>({
    queryKey: queryKeys.worktreePorts(worktreeId ?? ''),
    queryFn: ({ signal }) => {
      if (!shell || !worktreeId) throw new Error('Not connected');
      return shell.api.listWorktreePorts(worktreeId, false, signal);
    },
    enabled: shell !== null && Boolean(worktreeId) && enabled,
    refetchInterval: options?.refetchInterval ?? false,
  });
  return { ...result, ports: result.data?.items ?? [] };
}

export function useWorktreeTerminals(
  worktreeId: string | null,
  enabled = true,
  options?: { refetchInterval?: number | false },
) {
  const shell = useShell();
  const result = useQuery<TerminalListResponse>({
    queryKey: queryKeys.worktreeTerminals(worktreeId ?? ''),
    queryFn: ({ signal }) => {
      if (!shell || !worktreeId) throw new Error('Not connected');
      return shell.api.listWorktreeTerminals(worktreeId, false, signal);
    },
    enabled: shell !== null && Boolean(worktreeId) && enabled,
    refetchInterval: options?.refetchInterval ?? false,
  });
  return { ...result, terminals: result.data?.items ?? [] };
}

/** 左侧栏单层 Bot 文件夹列表（`GET /v1/bot-folders`）。 */
export function useBotFolders() {
  const shell = useShell();
  const result = useQuery<BotFolderListResponse>({
    queryKey: queryKeys.botFolders(),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Not connected');
      return shell.api.listBotFolders(signal);
    },
    enabled: shell !== null,
  });
  return {
    ...result,
    folders: result.data?.items ?? [],
  };
}

/** 已配对设备与执行节点清单（`GET /v1/devices`），配合 Global SSE `device.*` 实时刷新。 */
export function useDevices(query: { include_revoked?: boolean } = {}) {
  const shell = useShell();
  const result = useQuery<DeviceListResponse>({
    queryKey: queryKeys.devices(),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Not connected');
      return shell.api.listDevices(query, signal);
    },
    enabled: shell !== null,
  });
  return {
    ...result,
    devices: (result.data?.items ?? []) as readonly DeviceView[],
  };
}

/** 在线执行宿主清单（`GET /v1/hosts`），配合 Global SSE `host_bridge.*` 实时刷新。 */
export function useHosts() {
  const shell = useShell();
  const result = useQuery<HostListResponse>({
    queryKey: queryKeys.hosts(),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('Not connected');
      return shell.api.listHosts(signal);
    },
    enabled: shell !== null,
  });
  return {
    ...result,
    hosts: (result.data?.items ?? []) as readonly DesktopHostInfo[],
  };
}

/** 根据项目与引导摘要快速查出某 Project 的主 Worktree ID（或按 ID 查找 Worktree）。 */
export function usePrimaryWorktreeId(
  projectId: string | null | undefined,
): string | null {
  const { data: bootstrap } = useBootstrap();
  return useMemo(() => {
    if (!projectId || !bootstrap) return null;
    const proj = bootstrap.projects.find((p) => p.id === projectId);
    if (!proj || proj.worktrees.length === 0) return null;
    const primary =
      proj.worktrees.find((w) => w.is_primary) ?? proj.worktrees[0];
    return primary?.id ?? null;
  }, [bootstrap, projectId]);
}

/** 从 bootstrap 汇总所有项目下的轻量 Worktree 列表（用于侧栏与工作区定位）。 */
export function useBootstrapWorktrees(): readonly (Pick<
  Worktree,
  'id' | 'project_id' | 'branch' | 'path' | 'revision'
> & {
  name: string;
  display_name?: string | null;
  emoji?: string | null;
  is_primary: boolean;
  owner_bot_id?: string | null;
  kanban_status: 'todo' | 'in_progress' | 'in_review' | 'done';
  sleep_state: 'active' | 'sleeping';
})[] {
  const { data: bootstrap } = useBootstrap();
  return useMemo(() => {
    if (!bootstrap) return [];
    return bootstrap.projects.flatMap((p) => p.worktrees);
  }, [bootstrap]);
}
