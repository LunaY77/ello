import { closeDesktopBrowserTab, isElectronDesktop } from '@/lib/desktop';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  type SpaceFileViewMode,
  type SpaceKey,
  type SpacePaneKey,
} from '@/store/workbench';

const LEASE_TERMINAL_CLEANUP_SYMBOL = Symbol.for(
  'ello.workbench.leaseTerminalCleanup',
);

function cleanupLeasedTerminalResources(tid: string): void {
  const handler: unknown = Reflect.get(
    globalThis,
    LEASE_TERMINAL_CLEANUP_SYMBOL,
  );
  if (typeof handler === 'function') {
    (handler as (terminalId: string) => void)(tid);
  }
}

export type WorkbenchFileRootKind =
  'worktree' | 'bot_workspace' | 'item_artifacts' | 'session_scratch';

export interface WorkbenchCommandPayload {
  command_id?: string;
  action?:
    'open_tab' | 'close_tab' | 'focus_tab' | 'toggle_split' | 'cleanup_lease';
  bot_id?: string;
  bot_name?: string;
  session_id?: string;
  tab_kind?: 'terminal' | 'browser' | 'file' | 'preview';
  tab_id?: string;
  pane?: SpacePaneKey;
  focus?: boolean | 'smart';
  url?: string;
  file_path?: string;
  root_kind?: WorkbenchFileRootKind;
  root_id?: string;
  allowed_local_root?: string;
  line?: number;
  view_mode?: SpaceFileViewMode;
  terminal_id?: string;
  browser_tab_id?: string;
  lease_id?: string;
  title?: string;
  reuse_origin?: boolean;
  summary?: string;
}

export interface DispatchWorkbenchCommandContext {
  fallbackBotId?: string | null;
  fallbackBotName?: string | null;
  fallbackSessionId?: string | null;
  /** 当前路由路径（缺省读取真实 HashRouter 路由 `window.location.hash`）。 */
  currentPathname?: string;
  /** 可选租约标签关闭前资源释放钩子（用于清理保活 PTY 视图与原生浏览器视图，不二次调后端删除）。 */
  onBeforeCloseLeaseTab?: (tab: {
    kind: string;
    id: string;
    terminalId?: string;
    browserTabId?: string;
  }) => void;
}

export interface DispatchWorkbenchCommandResult {
  applied: boolean;
  backgroundStaged: boolean;
  tabId: string | null;
  /** 若同一 `command_id` 已在另一条实时通道（Session SSE / Global SSE）消费过则为 true。 */
  deduped?: boolean;
}

const MAX_PROCESSED_COMMAND_IDS = 256;
const processedCommandResults = new Map<
  string,
  DispatchWorkbenchCommandResult
>();

/** 清空已处理的 `command_id` 去重表（供单测隔离与连接切换重置使用）。 */
export function resetProcessedWorkbenchCommands(): void {
  processedCommandResults.clear();
}

function rememberCommandResult(
  commandId: string,
  result: DispatchWorkbenchCommandResult,
): DispatchWorkbenchCommandResult {
  if (!commandId) return result;
  if (processedCommandResults.has(commandId)) {
    processedCommandResults.delete(commandId);
  }
  processedCommandResults.set(commandId, result);
  while (processedCommandResults.size > MAX_PROCESSED_COMMAND_IDS) {
    const oldest = processedCommandResults.keys().next().value;
    if (oldest === undefined) break;
    processedCommandResults.delete(oldest);
  }
  return result;
}

/**
 * 读取当前真实前端路由路径：
 * 应用运行于 `HashRouter`（`#/b/:botId`、`#/s/:sid`、`#/mission-control`、`#/workflows` 等），
 * `window.location.pathname` 在 Web / Electron 下恒为 `'/'` 或 `'/index.html'`，必须优先读取 `window.location.hash`。
 */
export function resolveCurrentWorkbenchRoutePath(
  overridePath?: string,
): string {
  const normalize = (raw: string): string => {
    const withoutHash = raw.trim().replace(/^#/, '');
    const withoutQuery = (withoutHash.split('?')[0] ?? '').trim();
    if (!withoutQuery) return '/';
    return withoutQuery.startsWith('/') ? withoutQuery : `/${withoutQuery}`;
  };

  if (overridePath !== undefined) {
    return normalize(overridePath);
  }
  if (typeof window === 'undefined') {
    return '/';
  }
  const rawHash = window.location.hash.replace(/^#/, '').trim();
  if (rawHash.length > 0) {
    return normalize(rawHash);
  }
  const rawPath = window.location.pathname.trim();
  if (!rawPath || rawPath === '/index.html' || rawPath.endsWith('.html')) {
    return '/';
  }
  return normalize(rawPath);
}

/**
 * 判断当前路由是否正停留在目标 `botId` 的 Bot 工作台内：
 * - 首页 `'/'`（所有 Bot 画布）与全局页 `/mission-control`、`/workflows`、`/connectors`、`/settings`、`/new`（及别名 `/tasks`、`/automations`）均不在会话工作台；
 * - `/b/:routeBotId` 必须与目标 `botId` 精确一致；
 * - 会话路由 `/s/:sessionId` 等工作台内路径按 `activeSpaceKey === bot:${botId}` 判定。
 */
export function isViewingTargetBotSpace(
  routePath: string,
  targetBotId: string,
  activeSpaceKey: SpaceKey | null,
): boolean {
  const targetSpaceKey = botSpaceKey(targetBotId);
  if (
    routePath === '/' ||
    routePath === '/mission-control' ||
    routePath.startsWith('/mission-control/') ||
    routePath === '/workflows' ||
    routePath.startsWith('/workflows/') ||
    routePath === '/connectors' ||
    routePath.startsWith('/connectors/') ||
    routePath === '/settings' ||
    routePath.startsWith('/settings/') ||
    routePath === '/new' ||
    routePath.startsWith('/new/') ||
    routePath.startsWith('/tasks') ||
    routePath.startsWith('/automations')
  ) {
    return false;
  }

  if (routePath.startsWith('/b/')) {
    const rawSegment = routePath.slice('/b/'.length).split('/')[0] ?? '';
    let routeBotId: string;
    try {
      routeBotId = decodeURIComponent(rawSegment);
    } catch {
      routeBotId = rawSegment;
    }
    if (routeBotId && routeBotId !== targetBotId) {
      return false;
    }
    return activeSpaceKey === null || activeSpaceKey === targetSpaceKey;
  }

  return activeSpaceKey === targetSpaceKey;
}

function parsePane(raw: unknown): SpacePaneKey {
  return raw === 'primary' ? 'primary' : 'secondary';
}

function parseViewMode(raw: unknown): SpaceFileViewMode | undefined {
  if (raw === 'preview' || raw === 'source' || raw === 'diff') return raw;
  return undefined;
}

/**
 * 解析并执行来自 `SessionStreamService` 或 `ChangeSyncBridge`（全局 SSE）的 `workbench.command` 指令：
 * - **双通道幂等去重**：同一 `command_id` 经单会话 SSE 与全局 SSE 同时到达时仅执行一次；
 * - **焦点礼仪**：
 *   - 若用户正在当前目标 Bot Space，直接滑开右分屏并按 `focus` 聚焦；
 *   - 若用户正在其他 Bot Space 或 `/mission-control` / `/workflows` / `/connectors` / `/settings`，
 *     绝不强切抢屏，后台铺好后发顶部非打断 `StageReadyBanner`。
 */
export function dispatchWorkbenchCommand(
  rawPayload: Record<string, unknown>,
  context: DispatchWorkbenchCommandContext = {},
): DispatchWorkbenchCommandResult {
  const payload = rawPayload as WorkbenchCommandPayload;
  const commandId =
    typeof payload.command_id === 'string' ? payload.command_id.trim() : '';
  if (commandId) {
    const previous = processedCommandResults.get(commandId);
    if (previous) {
      return { ...previous, applied: false, deduped: true };
    }
  }

  const actions = getWorkbenchActions();
  const state = getWorkbenchState();
  const action = payload.action ?? 'open_tab';
  const explicitBotId =
    (typeof payload.bot_id === 'string' && payload.bot_id.trim()) ||
    context.fallbackBotId ||
    null;

  // cleanup_lease 支持携带 bot_id 定向清场，也支持缺省 bot_id 时跨全部已打开 Bot Space 按 leaseId 精确清场
  if (action === 'cleanup_lease') {
    const leaseId =
      typeof payload.lease_id === 'string' ? payload.lease_id.trim() : '';
    if (!leaseId) {
      return { applied: false, backgroundStaged: false, tabId: null };
    }
    const candidateSpaceKeys: SpaceKey[] = explicitBotId
      ? [botSpaceKey(explicitBotId)]
      : (Object.keys(state.spacesByKey) as SpaceKey[]);

    let closedAny = false;
    for (const spaceKey of candidateSpaceKeys) {
      const layout = state.spacesByKey[spaceKey];
      if (layout) {
        const allTabs = [
          ...layout.primary.tabs,
          ...(layout.secondary?.tabs ?? []),
        ];
        for (const tab of allTabs) {
          if (tab.leaseId === leaseId) {
            closedAny = true;
            if (tab.kind === 'terminal') {
              const tid = tab.terminalId ?? tab.id;
              cleanupLeasedTerminalResources(tid);
            } else if (tab.kind === 'browser' && isElectronDesktop()) {
              const btabId = tab.browserTabId ?? tab.id;
              void closeDesktopBrowserTab(btabId).catch(() => undefined);
            }
            context.onBeforeCloseLeaseTab?.(tab);
          }
        }
      }
      actions.closeTabsByLease(spaceKey, leaseId);
    }

    const routePath = resolveCurrentWorkbenchRoutePath(context.currentPathname);
    const inTarget = explicitBotId
      ? isViewingTargetBotSpace(routePath, explicitBotId, state.activeSpaceKey)
      : false;
    return rememberCommandResult(commandId, {
      applied: explicitBotId !== null || closedAny,
      backgroundStaged: !inTarget,
      tabId: null,
    });
  }

  if (!explicitBotId) {
    return { applied: false, backgroundStaged: false, tabId: null };
  }

  const botId = explicitBotId;
  const resolvedSessionId =
    (typeof payload.session_id === 'string' && payload.session_id.trim()) ||
    context.fallbackSessionId ||
    null;
  const targetSpaceKey = botSpaceKey(botId);
  const routePath = resolveCurrentWorkbenchRoutePath(context.currentPathname);
  const userInTargetSpace = isViewingTargetBotSpace(
    routePath,
    botId,
    state.activeSpaceKey,
  );

  if (action === 'close_tab') {
    const tabId = typeof payload.tab_id === 'string' ? payload.tab_id : '';
    if (!tabId) {
      return { applied: false, backgroundStaged: false, tabId: null };
    }
    actions.closeSpaceTab(targetSpaceKey, parsePane(payload.pane), tabId);
    return rememberCommandResult(commandId, {
      applied: true,
      backgroundStaged: !userInTargetSpace,
      tabId,
    });
  }

  if (action === 'toggle_split') {
    if (userInTargetSpace) {
      actions.toggleSplit(targetSpaceKey);
      return rememberCommandResult(commandId, {
        applied: true,
        backgroundStaged: false,
        tabId: null,
      });
    }
    return rememberCommandResult(commandId, {
      applied: false,
      backgroundStaged: true,
      tabId: null,
    });
  }

  if (action === 'focus_tab') {
    const tabId = typeof payload.tab_id === 'string' ? payload.tab_id : '';
    if (!tabId) {
      return { applied: false, backgroundStaged: false, tabId: null };
    }
    const pane = parsePane(payload.pane);
    if (userInTargetSpace) {
      actions.selectSpaceTab(targetSpaceKey, pane, tabId);
      return rememberCommandResult(commandId, {
        applied: true,
        backgroundStaged: false,
        tabId,
      });
    }
    const botName =
      (typeof payload.bot_name === 'string' && payload.bot_name.trim()) ||
      context.fallbackBotName ||
      botId;
    actions.setStageReadyNotice({
      id: commandId || `stage_${Date.now()}`,
      botId,
      botName: botName.replace(/^@+/, ''),
      spaceKey: targetSpaceKey,
      tabId,
      pane,
      summary: payload.summary || '',
      targetLabel: payload.title || tabId,
      createdAt: Date.now(),
    });
    return rememberCommandResult(commandId, {
      applied: true,
      backgroundStaged: true,
      tabId,
    });
  }

  // 默认：open_tab；若服务端仍下发旧值 'preview'，平滑映射为内置浏览器 'browser'
  const rawTabKind = payload.tab_kind;
  const tabKind: 'terminal' | 'browser' | 'file' =
    rawTabKind === 'terminal' ||
    rawTabKind === 'browser' ||
    rawTabKind === 'file'
      ? rawTabKind
      : 'browser';
  const pane = parsePane(payload.pane);
  const wantsFocus = payload.focus !== false;
  const line =
    typeof payload.line === 'number' && payload.line > 0
      ? payload.line
      : undefined;
  const rawFilePath =
    typeof payload.file_path === 'string' ? payload.file_path.trim() : '';
  const rootKind: WorkbenchFileRootKind | undefined =
    payload.root_kind === 'worktree' ||
    payload.root_kind === 'bot_workspace' ||
    payload.root_kind === 'item_artifacts' ||
    payload.root_kind === 'session_scratch'
      ? payload.root_kind
      : undefined;
  const rootId =
    typeof payload.root_id === 'string' ? payload.root_id.trim() : '';
  const allowedLocalRoot =
    typeof payload.allowed_local_root === 'string' &&
    payload.allowed_local_root.trim()
      ? payload.allowed_local_root.trim()
      : undefined;

  let filePath: string | undefined = rawFilePath || undefined;
  let explicitWorktreeId: string | undefined;
  if (tabKind === 'file' && rawFilePath && rootKind && rootId) {
    if (rootKind === 'worktree') {
      explicitWorktreeId = rootId;
      const prefix = `worktree:${rootId}/`;
      filePath = rawFilePath.startsWith(prefix)
        ? rawFilePath.slice(prefix.length)
        : rawFilePath;
    } else {
      const prefix = `${rootKind}:${rootId}/`;
      const cleanedRel = rawFilePath.replace(/^\.\//, '').replace(/^\/+/, '');
      filePath = rawFilePath.startsWith(prefix)
        ? rawFilePath
        : `${prefix}${cleanedRel}`;
    }
  } else if (rootKind === 'worktree' && rootId) {
    explicitWorktreeId = rootId;
  }

  const viewMode = line
    ? 'source'
    : (parseViewMode(payload.view_mode) ??
      (tabKind === 'file' && filePath && /\.(md|mdx)$/i.test(filePath)
        ? 'preview'
        : undefined));

  const openedTab = actions.openToolTab(
    botId,
    {
      kind: tabKind,
      id: typeof payload.tab_id === 'string' ? payload.tab_id : undefined,
      title: typeof payload.title === 'string' ? payload.title : undefined,
      sessionId: resolvedSessionId ?? undefined,
      worktreeId: explicitWorktreeId,
      url: typeof payload.url === 'string' ? payload.url : undefined,
      allowedLocalRoot,
      filePath,
      viewMode,
      revealLine: line,
      terminalId:
        typeof payload.terminal_id === 'string'
          ? payload.terminal_id
          : undefined,
      browserTabId:
        typeof payload.browser_tab_id === 'string'
          ? payload.browser_tab_id
          : undefined,
      leaseId:
        typeof payload.lease_id === 'string' ? payload.lease_id : undefined,
      reuseOrigin: payload.reuse_origin === true,
      focus: wantsFocus,
      // 焦点礼仪核心：若用户不在目标 Bot Space，后台铺好但绝不切换 activeSpaceKey！
      preserveActiveSpace: !userInTargetSpace,
    },
    pane,
  );

  if (line && openedTab.filePath) {
    actions.setCodeFlash({
      file: openedTab.filePath,
      start: line,
      end: line,
    });
  }

  if (!userInTargetSpace && wantsFocus) {
    const rawBotName =
      (typeof payload.bot_name === 'string' && payload.bot_name.trim()) ||
      context.fallbackBotName ||
      botId;
    actions.setStageReadyNotice({
      id: commandId || `stage_${Date.now()}`,
      botId,
      botName: rawBotName.replace(/^@+/, ''),
      spaceKey: targetSpaceKey,
      tabId: openedTab.id,
      pane,
      summary: typeof payload.summary === 'string' ? payload.summary : '',
      targetLabel: openedTab.title,
      createdAt: Date.now(),
    });
  }

  return rememberCommandResult(commandId, {
    applied: true,
    backgroundStaged: !userInTargetSpace,
    tabId: openedTab.id,
  });
}
