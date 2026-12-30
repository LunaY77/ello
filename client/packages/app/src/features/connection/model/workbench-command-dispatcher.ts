import { paths, type BotRouteTab } from '@/config/paths';
import type { UINavigatePayload } from '@/lib/api';
import { closeDesktopBrowserTab, isElectronDesktop } from '@/lib/desktop';
import { navigateTo } from '@/lib/navigation';
import {
  getOverlaysActions,
  SETTINGS_TABS,
  type SettingsTab,
} from '@/store/overlays';
import {
  botSpaceKey,
  extractBotIdFromSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  selectSpaceAllTabs,
  type SpaceFileViewMode,
  type SpaceKey,
  type SpacePaneKey,
  type SpaceTab,
} from '@/store/workbench';

type ExtendedUINavigatePayload = UINavigatePayload & {
  allowed_local_root?: string | null;
  title?: string | null;
};

function deriveFallbackBrowserTitle(rawUrl: string): string | undefined {
  const trimmed = rawUrl.trim();
  if (!trimmed) return undefined;
  if (/^file:\/\//i.test(trimmed)) {
    try {
      const parsed = new URL(trimmed);
      const base = decodeURIComponent(parsed.pathname).split('/').pop();
      if (base) return base;
    } catch {
      const base = trimmed.split('/').pop();
      if (base) return base;
    }
  }
  try {
    const parsed = new URL(trimmed);
    const host = parsed.port
      ? `${parsed.hostname}:${parsed.port}`
      : parsed.hostname;
    if (host) return host;
  } catch {
    // fallback below
  }
  return trimmed;
}

const LEASE_TERMINAL_CLEANUP_SYMBOL = Symbol.for(
  'ello.workbench.leaseTerminalCleanup',
);
const BROWSER_SESSION_CLEANUP_SYMBOL = Symbol.for(
  'ello.workbench.browserSessionCleanup',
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

function cleanupBrowserSessionResources(primaryBrowserTabId: string): void {
  const handler: unknown = Reflect.get(
    globalThis,
    BROWSER_SESSION_CLEANUP_SYMBOL,
  );
  if (typeof handler === 'function') {
    (handler as (browserTabId: string) => void)(primaryBrowserTabId);
    return;
  }
  if (isElectronDesktop()) {
    void closeDesktopBrowserTab(primaryBrowserTabId).catch(() => undefined);
  }
}

/** 释放服务端指令关闭的工具标签底层资源（PTY 池/Store 与桌面原生网页预览主/子标签视图），不误杀后端受管终端进程。 */
function cleanupClosedToolTabResources(
  tab: Pick<SpaceTab, 'kind' | 'id' | 'terminalId' | 'browserTabId'>,
): void {
  if (tab.kind === 'terminal') {
    const tid = tab.terminalId ?? tab.id;
    cleanupLeasedTerminalResources(tid);
  } else if (tab.kind === 'browser') {
    const btabId = tab.browserTabId ?? tab.id;
    cleanupBrowserSessionResources(btabId);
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
const UI_NAVIGATE_MAX_AGE_MS = 10_000;
const processedCommandResults = new Map<
  string,
  DispatchWorkbenchCommandResult
>();
const processedNavigateResults = new Map<string, DispatchUINavigateResult>();

export interface DispatchUINavigateContext {
  fallbackBotId?: string | null;
  fallbackBotName?: string | null;
  fallbackSessionId?: string | null;
  /** 兜底事件时间戳（当 `payload.at` 缺失时使用）。 */
  eventAt?: string;
  /** 当前路由路径（缺省读取 HashRouter 路径）。 */
  currentPathname?: string;
  /** 可注入当前时间戳（毫秒），用于单元测试确定性校验 10s 过期丢弃窗口。 */
  now?: () => number;
}

export interface DispatchUINavigateResult {
  applied: boolean;
  ackStatus: 'navigated' | 'ignored';
  backgroundStaged: boolean;
  tabId: string | null;
  deduped?: boolean;
  expired?: boolean;
}

/** 清空已处理的 `command_id` 与 `ui.navigate` `request_id` 去重表（供单测隔离与连接切换重置使用）。 */
export function resetProcessedWorkbenchCommands(): void {
  processedCommandResults.clear();
  processedNavigateResults.clear();
}

function rememberNavigateResult(
  requestId: string,
  result: DispatchUINavigateResult,
): DispatchUINavigateResult {
  if (!requestId) return result;
  if (processedNavigateResults.has(requestId)) {
    processedNavigateResults.delete(requestId);
  }
  processedNavigateResults.set(requestId, result);
  while (processedNavigateResults.size > MAX_PROCESSED_COMMAND_IDS) {
    const oldest = processedNavigateResults.keys().next().value;
    if (oldest === undefined) break;
    processedNavigateResults.delete(oldest);
  }
  return result;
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
 * 应用运行于 `HashRouter`（`#/b/:botId`、`#/s/:sid`、`#/mission-control`、`#/automations` 等），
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
 * - 首页 `'/'`（所有 Bot 画布）与全局页 `/mission-control`、`/automations`、`/connectors`、`/settings`、`/new`（及别名 `/tasks`）均不在会话工作台；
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
    routePath === '/automations' ||
    routePath.startsWith('/automations/') ||
    routePath === '/connectors' ||
    routePath.startsWith('/connectors/') ||
    routePath === '/settings' ||
    routePath.startsWith('/settings/') ||
    routePath === '/new' ||
    routePath.startsWith('/new/') ||
    routePath.startsWith('/tasks')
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
 *   - 若用户正在其他 Bot Space 或 `/mission-control` / `/automations` / `/connectors` / `/settings`，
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
      const space = state.spacesByKey[spaceKey];
      for (const tab of selectSpaceAllTabs(space)) {
        if (tab.leaseId === leaseId) {
          closedAny = true;
          cleanupClosedToolTabResources(tab);
          context.onBeforeCloseLeaseTab?.(tab);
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
    const targetTab = state.spacesByKey[targetSpaceKey]?.tabsById[tabId];
    if (targetTab && !targetTab.pinned && targetTab.kind !== 'home') {
      cleanupClosedToolTabResources(targetTab);
    }
    const closedTab = actions.closeSpaceTab(targetSpaceKey, tabId);
    if (closedTab) {
      context.onBeforeCloseLeaseTab?.(closedTab);
    }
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
      actions.selectSpaceTab(targetSpaceKey, tabId);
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

  // 默认：open_tab；若服务端下发 'preview'，统一映射为分屏网页预览标签 'browser'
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

function isSettingsTab(raw: string): raw is SettingsTab {
  return (SETTINGS_TABS as readonly string[]).includes(raw);
}

function parseBotRouteTab(raw: string | undefined): BotRouteTab | undefined {
  if (raw === 'chats' || raw === 'items' || raw === 'about') return raw;
  return undefined;
}

/**
 * 解析并执行由 `POST /v1/workbench/focus`（`ello open`）经 Global SSE 下发的 `ui.navigate` 指令：
 * - **幂等去重**：按 `request_id` 做有界 LRU 去重，重复帧直接忽略不重复导航或重复 ack；
 * - **10s 过期丢弃**：事件时间戳超过 10 秒的积压导航指令自动静默丢弃；
 * - **温和焦点礼仪**：默认 `focus: false` 仅后台挂载标签页/轻提示绝不抢夺当前输入焦点或路由；
 *   仅当宿主机显式 `ello open --focus`（`focus: true`）时才激活标签页、弹出抽屉或切换路由。
 */
export function dispatchUINavigate(
  rawPayload: Record<string, unknown>,
  context: DispatchUINavigateContext = {},
): DispatchUINavigateResult {
  const payload = rawPayload as UINavigatePayload;
  const requestId =
    typeof payload.request_id === 'string' ? payload.request_id.trim() : '';
  if (requestId) {
    const previous = processedNavigateResults.get(requestId);
    if (previous) {
      return { ...previous, applied: false, deduped: true };
    }
  }

  const nowMs = (context.now ?? Date.now)();
  const rawAt =
    (typeof payload.at === 'string' && payload.at.trim()) ||
    context.eventAt?.trim() ||
    '';
  if (rawAt) {
    const parsedAt = Date.parse(rawAt);
    if (
      Number.isFinite(parsedAt) &&
      nowMs - parsedAt > UI_NAVIGATE_MAX_AGE_MS
    ) {
      return rememberNavigateResult(requestId, {
        applied: false,
        ackStatus: 'ignored',
        backgroundStaged: false,
        tabId: null,
        expired: true,
      });
    }
  }

  const targetType =
    typeof payload.target_type === 'string'
      ? payload.target_type.trim().toLowerCase()
      : '';
  const targetId =
    typeof payload.target_id === 'string' ? payload.target_id.trim() : '';
  const wantsFocus = payload.focus === true;
  const actions = getWorkbenchActions();
  const state = getWorkbenchState();

  const resolvedBotId =
    (typeof payload.bot_id === 'string' && payload.bot_id.trim()) ||
    context.fallbackBotId?.trim() ||
    extractBotIdFromSpaceKey(state.activeSpaceKey) ||
    extractBotIdFromSpaceKey(state.lastBotSpaceKey) ||
    null;
  const resolvedSessionId =
    (typeof payload.session_id === 'string' && payload.session_id.trim()) ||
    context.fallbackSessionId?.trim() ||
    null;
  const resolvedWorktreeId =
    typeof payload.worktree_id === 'string' && payload.worktree_id.trim()
      ? payload.worktree_id.trim()
      : undefined;
  const navPayload = payload as ExtendedUINavigatePayload;
  const resolvedAllowedLocalRoot =
    typeof navPayload.allowed_local_root === 'string' &&
    navPayload.allowed_local_root.trim()
      ? navPayload.allowed_local_root.trim()
      : undefined;
  const resolvedExplicitTitle =
    typeof navPayload.title === 'string' && navPayload.title.trim()
      ? navPayload.title.trim()
      : undefined;
  const line =
    typeof payload.line === 'number' && payload.line > 0
      ? payload.line
      : undefined;
  const tabParam = typeof payload.tab === 'string' ? payload.tab.trim() : '';
  const routePath = resolveCurrentWorkbenchRoutePath(context.currentPathname);

  const stageNoticeIfBackground = (
    botId: string,
    tabId: string,
    targetLabel: string,
  ): void => {
    const rawBotName = context.fallbackBotName?.trim() || botId;
    actions.setStageReadyNotice({
      id: requestId || `nav_${nowMs}`,
      botId,
      botName: rawBotName.replace(/^@+/, ''),
      spaceKey: botSpaceKey(botId),
      tabId,
      pane: 'secondary',
      summary: '',
      targetLabel,
      createdAt: nowMs,
    });
  };

  switch (targetType) {
    case 'file':
    case 'diff': {
      const filePath =
        (typeof payload.file_path === 'string' && payload.file_path.trim()) ||
        (targetType === 'file' ? targetId : '');
      if (targetType === 'file' && !filePath) {
        return rememberNavigateResult(requestId, {
          applied: false,
          ackStatus: 'ignored',
          backgroundStaged: false,
          tabId: null,
        });
      }
      if (!resolvedBotId) {
        return rememberNavigateResult(requestId, {
          applied: false,
          ackStatus: 'ignored',
          backgroundStaged: false,
          tabId: null,
        });
      }
      const userInTargetSpace = isViewingTargetBotSpace(
        routePath,
        resolvedBotId,
        state.activeSpaceKey,
      );
      const viewMode: SpaceFileViewMode | undefined =
        targetType === 'diff'
          ? 'diff'
          : line
            ? 'source'
            : filePath && /\.(md|mdx)$/i.test(filePath)
              ? 'preview'
              : undefined;
      const openedTab = actions.openToolTab(
        resolvedBotId,
        {
          kind: 'file',
          filePath: filePath || undefined,
          worktreeId: resolvedWorktreeId,
          sessionId: resolvedSessionId ?? undefined,
          allowedLocalRoot: resolvedAllowedLocalRoot,
          viewMode,
          revealLine: line,
          focus: wantsFocus,
          preserveActiveSpace: !wantsFocus,
        },
        'secondary',
      );
      if (line && openedTab.filePath) {
        actions.setCodeFlash({
          file: openedTab.filePath,
          start: line,
          end: line,
        });
      }
      if (wantsFocus && !userInTargetSpace) {
        navigateTo(
          resolvedSessionId
            ? paths.session.getHref(resolvedSessionId)
            : paths.bot.getHref(resolvedBotId),
        );
      }
      return rememberNavigateResult(requestId, {
        applied: true,
        ackStatus: 'navigated',
        backgroundStaged: !wantsFocus,
        tabId: openedTab.id,
      });
    }

    case 'url':
    case 'browser': {
      const rawUrl =
        (typeof payload.url === 'string' && payload.url.trim()) || targetId;
      if (!rawUrl || !resolvedBotId) {
        return rememberNavigateResult(requestId, {
          applied: false,
          ackStatus: 'ignored',
          backgroundStaged: false,
          tabId: null,
        });
      }
      const userInTargetSpace = isViewingTargetBotSpace(
        routePath,
        resolvedBotId,
        state.activeSpaceKey,
      );
      const openedTab = actions.openToolTab(
        resolvedBotId,
        {
          kind: 'browser',
          title: resolvedExplicitTitle ?? deriveFallbackBrowserTitle(rawUrl),
          url: rawUrl,
          sessionId: resolvedSessionId ?? undefined,
          worktreeId: resolvedWorktreeId,
          allowedLocalRoot: resolvedAllowedLocalRoot,
          reuseOrigin: true,
          focus: wantsFocus,
          preserveActiveSpace: !wantsFocus,
        },
        'secondary',
      );
      if (wantsFocus && !userInTargetSpace) {
        navigateTo(
          resolvedSessionId
            ? paths.session.getHref(resolvedSessionId)
            : paths.bot.getHref(resolvedBotId),
        );
      }
      return rememberNavigateResult(requestId, {
        applied: true,
        ackStatus: 'navigated',
        backgroundStaged: !wantsFocus,
        tabId: openedTab.id,
      });
    }

    case 'terminal': {
      if (!targetId || !resolvedBotId) {
        return rememberNavigateResult(requestId, {
          applied: false,
          ackStatus: 'ignored',
          backgroundStaged: false,
          tabId: null,
        });
      }
      const userInTargetSpace = isViewingTargetBotSpace(
        routePath,
        resolvedBotId,
        state.activeSpaceKey,
      );
      const openedTab = actions.openToolTab(
        resolvedBotId,
        {
          kind: 'terminal',
          terminalId: targetId,
          sessionId: resolvedSessionId ?? undefined,
          worktreeId: resolvedWorktreeId,
          focus: wantsFocus,
          preserveActiveSpace: !wantsFocus,
        },
        'secondary',
      );
      if (wantsFocus && !userInTargetSpace) {
        navigateTo(
          resolvedSessionId
            ? paths.session.getHref(resolvedSessionId)
            : paths.bot.getHref(resolvedBotId),
        );
      }
      return rememberNavigateResult(requestId, {
        applied: true,
        ackStatus: 'navigated',
        backgroundStaged: !wantsFocus,
        tabId: openedTab.id,
      });
    }

    case 'work_item': {
      if (!targetId) {
        return rememberNavigateResult(requestId, {
          applied: false,
          ackStatus: 'ignored',
          backgroundStaged: false,
          tabId: null,
        });
      }
      if (wantsFocus) {
        getOverlaysActions().openDeckItem(targetId);
      } else if (resolvedBotId) {
        stageNoticeIfBackground(resolvedBotId, `item:${targetId}`, targetId);
      }
      return rememberNavigateResult(requestId, {
        applied: true,
        ackStatus: 'navigated',
        backgroundStaged: !wantsFocus,
        tabId: null,
      });
    }

    case 'session': {
      const sid = resolvedSessionId || targetId;
      if (!sid) {
        return rememberNavigateResult(requestId, {
          applied: false,
          ackStatus: 'ignored',
          backgroundStaged: false,
          tabId: null,
        });
      }
      if (wantsFocus) {
        navigateTo(paths.session.getHref(sid));
      } else if (resolvedBotId) {
        stageNoticeIfBackground(resolvedBotId, `session:${sid}`, sid);
      }
      return rememberNavigateResult(requestId, {
        applied: true,
        ackStatus: 'navigated',
        backgroundStaged: !wantsFocus,
        tabId: null,
      });
    }

    case 'bot': {
      const targetBotId =
        (typeof payload.bot_id === 'string' && payload.bot_id.trim()) ||
        targetId;
      if (!targetBotId) {
        return rememberNavigateResult(requestId, {
          applied: false,
          ackStatus: 'ignored',
          backgroundStaged: false,
          tabId: null,
        });
      }
      const routeTab = parseBotRouteTab(tabParam);
      if (wantsFocus) {
        navigateTo(paths.bot.getHref(targetBotId, routeTab));
      } else {
        stageNoticeIfBackground(
          targetBotId,
          `home:${targetBotId}`,
          context.fallbackBotName?.trim() || targetBotId,
        );
      }
      return rememberNavigateResult(requestId, {
        applied: true,
        ackStatus: 'navigated',
        backgroundStaged: !wantsFocus,
        tabId: null,
      });
    }

    case 'mission_control': {
      if (wantsFocus) {
        navigateTo(paths.missionControl.getHref());
      }
      return rememberNavigateResult(requestId, {
        applied: true,
        ackStatus: 'navigated',
        backgroundStaged: !wantsFocus,
        tabId: null,
      });
    }

    case 'automations': {
      if (wantsFocus) {
        navigateTo(paths.automations.getHref());
      }
      return rememberNavigateResult(requestId, {
        applied: true,
        ackStatus: 'navigated',
        backgroundStaged: !wantsFocus,
        tabId: null,
      });
    }

    case 'settings': {
      if (wantsFocus) {
        if (tabParam && isSettingsTab(tabParam)) {
          getOverlaysActions().openSettings(tabParam);
        } else {
          navigateTo(paths.settings.getHref(tabParam || undefined));
        }
      }
      return rememberNavigateResult(requestId, {
        applied: true,
        ackStatus: 'navigated',
        backgroundStaged: !wantsFocus,
        tabId: null,
      });
    }

    default:
      return rememberNavigateResult(requestId, {
        applied: false,
        ackStatus: 'ignored',
        backgroundStaged: false,
        tabId: null,
      });
  }
}
