import type { BackgroundProcessItem } from './SessionTopBarActions';

import type { Bot, ListeningPort, TerminalSnapshot, Worktree } from '@/lib/api';
import type { BotSpaceLayout, SpacePaneKey, SpaceTab } from '@/store/workbench';

/** 已打开且携带活进程状态的终端标签输入视图（由 `Root.tsx` 聚合前端 PTY 状态后传入）。 */
export interface ActiveOpenTerminalTabInput {
  pane: SpacePaneKey;
  tab: SpaceTab;
  localTid: string;
  backendTerminalId: string | null;
  localLabel: string;
}

/** 单个后端终端关联的真实运行时元信息（PID、监听端口、存活态与命令摘要）。 */
export interface TerminalRuntimeMetadata {
  snapshot: TerminalSnapshot | null;
  pid: number | null;
  ports: number[];
  isRunning: boolean | null;
  commandLabel: string | null;
}

/** 后端终端与监听端口的快速索引结构。 */
export interface TerminalRuntimeIndex {
  byId: ReadonlyMap<string, TerminalSnapshot>;
  portsByTerminalId: ReadonlyMap<string, number[]>;
}

/**
 * 为当前 Bot Space 解析用于查询终端与监听端口的 `worktreeId`：
 * 1. 优先采用当前聚焦/任意已打开终端标签上显式绑定的 `worktreeId`；
 * 2. 其次采用空间内其他工具标签或当前路由会话的 `worktree_id`；
 * 3. 最后兜底当前 Bot 绑定项目在 bootstrap 中的主工作树。
 */
export function resolveActiveSpaceWorktreeId(params: {
  layout: BotSpaceLayout | null;
  routeSessionWorktreeId?: string | null;
  bot?: Pick<Bot, 'id' | 'project_ids'> | null;
  bootstrapWorktrees: readonly Pick<
    Worktree,
    'id' | 'project_id' | 'is_primary'
  >[];
}): string | null {
  const { layout, routeSessionWorktreeId, bot, bootstrapWorktrees } = params;
  const allTabs: SpaceTab[] = layout
    ? [
        ...layout.primary.tabs,
        ...(layout.secondary ? layout.secondary.tabs : []),
      ]
    : [];

  for (const tab of allTabs) {
    if (tab.kind === 'terminal' && tab.worktreeId?.trim()) {
      return tab.worktreeId.trim();
    }
  }
  for (const tab of allTabs) {
    if (tab.worktreeId?.trim()) {
      return tab.worktreeId.trim();
    }
  }
  if (routeSessionWorktreeId?.trim()) {
    return routeSessionWorktreeId.trim();
  }
  const botProjectIds = bot?.project_ids ?? [];
  if (botProjectIds.length > 0 && bootstrapWorktrees.length > 0) {
    const projectSet = new Set(botProjectIds);
    const primary = bootstrapWorktrees.find(
      (wt) => wt.is_primary && projectSet.has(wt.project_id),
    );
    if (primary) return primary.id;
    const anyBound = bootstrapWorktrees.find((wt) =>
      projectSet.has(wt.project_id),
    );
    if (anyBound) return anyBound.id;
  }
  return null;
}

/**
 * 从 `GET /v1/worktrees/{wid}/terminals` 与 `GET /v1/worktrees/{wid}/ports` 构造终端运行时索引：
 * 端口优先按 `port.terminal_id` 精确匹配，同时兼容按 `terminal.pid` 或 `foreground_process.pid` 关联。
 */
export function buildTerminalRuntimeIndex(
  terminals: readonly TerminalSnapshot[],
  ports: readonly ListeningPort[],
): TerminalRuntimeIndex {
  const byId = new Map<string, TerminalSnapshot>();
  const terminalIdsByPid = new Map<number, string[]>();

  for (const term of terminals) {
    byId.set(term.id, term);
    const pids = new Set<number>();
    if (term.pid > 0) pids.add(term.pid);
    if (term.foreground_process && term.foreground_process.pid > 0) {
      pids.add(term.foreground_process.pid);
    }
    for (const pid of pids) {
      const list = terminalIdsByPid.get(pid) ?? [];
      list.push(term.id);
      terminalIdsByPid.set(pid, list);
    }
  }

  const portSetByTerminal = new Map<string, Set<number>>();
  const addPort = (terminalId: string, port: number) => {
    if (!Number.isInteger(port) || port <= 0) return;
    let set = portSetByTerminal.get(terminalId);
    if (!set) {
      set = new Set<number>();
      portSetByTerminal.set(terminalId, set);
    }
    set.add(port);
  };

  for (const entry of ports) {
    if (entry.terminal_id?.trim()) {
      addPort(entry.terminal_id.trim(), entry.port);
    } else if (entry.pid > 0) {
      const matchedIds = terminalIdsByPid.get(entry.pid);
      if (matchedIds) {
        for (const tid of matchedIds) {
          addPort(tid, entry.port);
        }
      }
    }
  }

  const portsByTerminalId = new Map<string, number[]>();
  for (const [tid, set] of portSetByTerminal.entries()) {
    portsByTerminalId.set(
      tid,
      [...set].sort((a, b) => a - b),
    );
  }

  return { byId, portsByTerminalId };
}

function formatBackendTerminalLabel(term: TerminalSnapshot): string {
  const fg = term.foreground_process;
  if (fg?.cmdline.trim()) return fg.cmdline.trim();
  if (fg?.name.trim()) return fg.name.trim();
  if (term.title.trim()) return term.title.trim();
  return term.shell.trim() || term.id;
}

/** 查询单个后端终端 ID 对应的真实 PID、监听端口列表与运行状态。 */
export function resolveTerminalRuntimeInfo(
  index: TerminalRuntimeIndex,
  backendTerminalId: string | null | undefined,
): TerminalRuntimeMetadata {
  const cleanId = backendTerminalId?.trim() || '';
  if (!cleanId) {
    return {
      snapshot: null,
      pid: null,
      ports: [],
      isRunning: null,
      commandLabel: null,
    };
  }
  const snapshot = index.byId.get(cleanId) ?? null;
  const ports = index.portsByTerminalId.get(cleanId) ?? [];
  if (!snapshot) {
    return {
      snapshot: null,
      pid: null,
      ports,
      isRunning: null,
      commandLabel: null,
    };
  }
  const fgPid = snapshot.foreground_process?.pid;
  const pid =
    typeof fgPid === 'number' && fgPid > 0
      ? fgPid
      : snapshot.pid > 0
        ? snapshot.pid
        : null;
  return {
    snapshot,
    pid,
    ports,
    isRunning: snapshot.status === 'running',
    commandLabel: formatBackendTerminalLabel(snapshot),
  };
}

/**
 * 将已打开的活跃终端标签、「仅关标签」内存列表与真实后端终端/端口列表三方对账：
 * 1. 为所有已打开活跃终端填充真实 `pid`、`ports` 与前台命令名；
 * 2. 当后端终端列表已就绪时，自动淘汰已自然退出或已删除的「仅关标签」条目；
 * 3. 页面刷新后自动恢复未打开标签但后端仍在运行（有活跃前台进程或监听端口）的后台终端胶囊。
 */
export function reconcileBackgroundProcesses(params: {
  openActiveTabs: readonly ActiveOpenTerminalTabInput[];
  openTerminalBackendIds: ReadonlySet<string>;
  detachedItems: readonly BackgroundProcessItem[];
  backendTerminals: readonly TerminalSnapshot[];
  backendPorts: readonly ListeningPort[];
  backendLoaded: boolean;
}): BackgroundProcessItem[] {
  const {
    openActiveTabs,
    openTerminalBackendIds,
    detachedItems,
    backendTerminals,
    backendPorts,
    backendLoaded,
  } = params;
  const index = buildTerminalRuntimeIndex(backendTerminals, backendPorts);
  const result: BackgroundProcessItem[] = [];
  const seenIds = new Set<string>();

  for (const open of openActiveTabs) {
    const resolvedBackendId = open.backendTerminalId ?? open.localTid;
    const meta = resolveTerminalRuntimeInfo(index, open.backendTerminalId);
    seenIds.add(resolvedBackendId);
    seenIds.add(open.localTid);
    result.push({
      id: open.tab.id,
      terminalId: resolvedBackendId,
      tabId: open.tab.id,
      pane: open.pane,
      label: open.localLabel || meta.commandLabel || open.tab.title,
      pid: meta.pid,
      ports: meta.ports,
      hasOpenTab: true,
    });
  }

  for (const detached of detachedItems) {
    if (seenIds.has(detached.terminalId)) continue;
    const meta = resolveTerminalRuntimeInfo(index, detached.terminalId);
    if (backendLoaded) {
      // 后端列表已就绪：若该终端已不存在或已退出，则自动退场，避免幽灵胶囊残留
      if (!meta.snapshot || meta.isRunning === false) {
        continue;
      }
    }
    seenIds.add(detached.terminalId);
    result.push({
      ...detached,
      label: meta.commandLabel || detached.label,
      pid: meta.pid ?? detached.pid ?? null,
      ports: meta.ports.length > 0 ? meta.ports : (detached.ports ?? []),
      hasOpenTab: false,
    });
  }

  if (backendLoaded) {
    for (const term of backendTerminals) {
      if (term.status !== 'running') continue;
      if (seenIds.has(term.id) || openTerminalBackendIds.has(term.id)) continue;
      const ports = index.portsByTerminalId.get(term.id) ?? [];
      const hasLiveWork =
        term.has_active_foreground_process ||
        term.active_process_count > 0 ||
        ports.length > 0;
      if (!hasLiveWork) continue;
      seenIds.add(term.id);
      const fgPid = term.foreground_process?.pid;
      result.push({
        id: term.id,
        terminalId: term.id,
        label: formatBackendTerminalLabel(term),
        pid:
          typeof fgPid === 'number' && fgPid > 0
            ? fgPid
            : term.pid > 0
              ? term.pid
              : null,
        ports,
        hasOpenTab: false,
      });
    }
  }

  return result;
}
