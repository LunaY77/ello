import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  type SpaceFileViewMode,
  type SpacePaneKey,
} from '@/store/workbench';

export interface WorkbenchCommandPayload {
  command_id?: string;
  action?:
    'open_tab' | 'close_tab' | 'focus_tab' | 'toggle_split' | 'cleanup_lease';
  bot_id?: string;
  bot_name?: string;
  tab_kind?: 'terminal' | 'browser' | 'file' | 'preview';
  tab_id?: string;
  pane?: SpacePaneKey;
  focus?: boolean | 'smart';
  url?: string;
  file_path?: string;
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
  /** 当前浏览器路由路径（用于判断用户是否在 Bots Space 视图内）。 */
  currentPathname?: string;
}

export interface DispatchWorkbenchCommandResult {
  applied: boolean;
  backgroundStaged: boolean;
  tabId: string | null;
}

function isViewingBotSpaceRoute(pathname: string): boolean {
  if (!pathname) return true;
  if (
    pathname.startsWith('/tasks') ||
    pathname.startsWith('/settings') ||
    pathname.startsWith('/automations') ||
    pathname.startsWith('/connectors') ||
    pathname.startsWith('/g/')
  ) {
    return false;
  }
  return true;
}

function parsePane(raw: unknown): SpacePaneKey {
  return raw === 'primary' ? 'primary' : 'secondary';
}

function parseViewMode(raw: unknown): SpaceFileViewMode | undefined {
  if (raw === 'preview' || raw === 'source' || raw === 'diff') return raw;
  return undefined;
}

/**
 * 解析并执行来自 `SessionStreamService` 的 `workbench.command` 指令：
 * - **焦点礼仪**：
 *   - 若用户正在当前目标 Bot Space，直接滑开右分屏并按 `focus` 聚焦；
 *   - 若用户正在其他 Bot Space 或 Mission Control / Settings，绝不强切抢屏，后台铺好后发顶部非打断轻提示条。
 */
export function dispatchWorkbenchCommand(
  rawPayload: Record<string, unknown>,
  context: DispatchWorkbenchCommandContext = {},
): DispatchWorkbenchCommandResult {
  const payload = rawPayload as WorkbenchCommandPayload;
  const botId =
    (typeof payload.bot_id === 'string' && payload.bot_id.trim()) ||
    context.fallbackBotId ||
    null;
  if (!botId) {
    return { applied: false, backgroundStaged: false, tabId: null };
  }

  const actions = getWorkbenchActions();
  const state = getWorkbenchState();
  const targetSpaceKey = botSpaceKey(botId);
  const pathname =
    context.currentPathname ??
    (typeof window !== 'undefined' ? window.location.pathname : '/');
  const userInTargetSpace =
    state.activeSpaceKey === targetSpaceKey && isViewingBotSpaceRoute(pathname);

  const action = payload.action ?? 'open_tab';

  if (action === 'cleanup_lease') {
    const leaseId =
      typeof payload.lease_id === 'string' ? payload.lease_id.trim() : '';
    if (!leaseId) {
      return { applied: false, backgroundStaged: false, tabId: null };
    }
    actions.closeTabsByLease(targetSpaceKey, leaseId);
    return { applied: true, backgroundStaged: !userInTargetSpace, tabId: null };
  }

  if (action === 'close_tab') {
    const tabId = typeof payload.tab_id === 'string' ? payload.tab_id : '';
    if (!tabId) {
      return { applied: false, backgroundStaged: false, tabId: null };
    }
    actions.closeSpaceTab(targetSpaceKey, parsePane(payload.pane), tabId);
    return { applied: true, backgroundStaged: !userInTargetSpace, tabId };
  }

  if (action === 'toggle_split') {
    if (userInTargetSpace) {
      actions.toggleSplit(targetSpaceKey);
      return { applied: true, backgroundStaged: false, tabId: null };
    }
    return { applied: false, backgroundStaged: true, tabId: null };
  }

  if (action === 'focus_tab') {
    const tabId = typeof payload.tab_id === 'string' ? payload.tab_id : '';
    if (!tabId) {
      return { applied: false, backgroundStaged: false, tabId: null };
    }
    const pane = parsePane(payload.pane);
    if (userInTargetSpace) {
      actions.selectSpaceTab(targetSpaceKey, pane, tabId);
      return { applied: true, backgroundStaged: false, tabId };
    }
    const botName =
      (typeof payload.bot_name === 'string' && payload.bot_name.trim()) ||
      context.fallbackBotName ||
      botId;
    actions.setStageReadyNotice({
      id: payload.command_id || `stage_${Date.now()}`,
      botId,
      botName: botName.replace(/^@+/, ''),
      spaceKey: targetSpaceKey,
      tabId,
      pane,
      summary: payload.summary || '',
      targetLabel: payload.title || tabId,
      createdAt: Date.now(),
    });
    return { applied: true, backgroundStaged: true, tabId };
  }

  // 默认：open_tab；若服务端仍下发旧值 'preview'，平滑映射为内置浏览器 'browser'（无行号 HTML）或代码页 'file'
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
  const viewMode = line ? 'source' : parseViewMode(payload.view_mode);

  const openedTab = actions.openToolTab(
    botId,
    {
      kind: tabKind,
      id: typeof payload.tab_id === 'string' ? payload.tab_id : undefined,
      title: typeof payload.title === 'string' ? payload.title : undefined,
      url: typeof payload.url === 'string' ? payload.url : undefined,
      filePath:
        typeof payload.file_path === 'string' ? payload.file_path : undefined,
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
      id: payload.command_id || `stage_${Date.now()}`,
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

  return {
    applied: true,
    backgroundStaged: !userInTargetSpace,
    tabId: openedTab.id,
  };
}
