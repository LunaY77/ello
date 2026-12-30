import { create } from 'zustand';

/**
 * 应用内路由历史栈（对齐 Orca 顶栏左上角 `←` / `→` 历史导航）。
 *
 * 维护规则：
 * 1. 普通跳转（`PUSH`）：将新路径压栈并截断当前指针之后的前方历史，连续相同路径自动去重；
 * 2. 重定向替换（`REPLACE`）：原位替换当前条目，不留下无意义的中间跳转帧；
 * 3. 点击 `←` / `→` 或快捷键回退/前进：先推进指针并记录 `pendingTraversalTarget`，
 *    当 React Router 的 `location` 到达该目标路径时消费标记而不重复压栈，彻底杜绝循环入栈；
 * 4. 浏览器/鼠标原生前进后退（`POP`）：若目标路径恰好命中相邻槽位则同步移动指针，否则按普通记录兜底。
 */

export const MAX_NAV_HISTORY_ENTRIES = 100;

export type NavLocationAction = 'PUSH' | 'REPLACE' | 'POP';

export interface NavLiveCatalog {
  /** 已加载的有效 Bot ID 集合；`null` 表示尚未水合，默认视为存活。 */
  readonly validBotIds: ReadonlySet<string> | null;
  /** 已加载的有效会话 ID 集合；`null` 表示尚未水合，默认视为存活。 */
  readonly validSessionIds: ReadonlySet<string> | null;
}

export const EMPTY_NAV_LIVE_CATALOG: NavLiveCatalog = Object.freeze({
  validBotIds: null,
  validSessionIds: null,
});

export interface NavHistorySnapshot {
  /** 已访问的有序规范化路径列表。 */
  readonly entries: readonly string[];
  /** 当前所处索引；初始化前为 `-1`。 */
  readonly index: number;
  /** 本栈主动触发回退/前进后等待路由落地的目标路径。 */
  readonly pendingTraversalTarget: string | null;
  /** 与 `entries` 一一对应的浏览器 `window.history.state.idx`（可选，用于对齐原生侧键 `POP` 步进避免栈倒置）。 */
  readonly historyIndices?: readonly (number | null)[];
}

export const INITIAL_NAV_HISTORY_SNAPSHOT: NavHistorySnapshot = Object.freeze({
  entries: [],
  index: -1,
  pendingTraversalTarget: null,
  historyIndices: [],
});

/** 规范化路由路径（保留查询串与片断，去除非根路径多余尾斜杠）。 */
export function normalizeNavPath(rawPath: string): string {
  const trimmed = rawPath.trim();
  if (!trimmed) return '/';

  const hashIdx = trimmed.indexOf('#');
  const beforeHash = hashIdx >= 0 ? trimmed.slice(0, hashIdx) : trimmed;
  const hash = hashIdx >= 0 ? trimmed.slice(hashIdx) : '';

  const queryIdx = beforeHash.indexOf('?');
  const rawPathname =
    queryIdx >= 0 ? beforeHash.slice(0, queryIdx) : beforeHash;
  const search = queryIdx >= 0 ? beforeHash.slice(queryIdx) : '';

  const withLeadingSlash = rawPathname.startsWith('/')
    ? rawPathname
    : `/${rawPathname}`;
  const cleanPathname =
    withLeadingSlash.length > 1
      ? withLeadingSlash.replace(/\/+$/, '') || '/'
      : withLeadingSlash;

  return `${cleanPathname}${search}${hash}`;
}

/** 组合 React Router 的 `location` 三元组为统一历史路径。 */
export function formatNavLocation(location: {
  pathname: string;
  search?: string;
  hash?: string;
}): string {
  return normalizeNavPath(
    `${location.pathname || '/'}${location.search ?? ''}${location.hash ?? ''}`,
  );
}

/**
 * 判断某条历史路径对应的目标实体是否仍然存活（对齐 Orca `isLiveEntry`）：
 * - 非实体全页视图（`/`、`/new`、`/mission-control`、`/automations`、`/connectors`、`/settings/*`）恒视为存活；
 * - `/b/:botId` 与 `/s/:sessionId` 在目录已水合后校验实体是否仍存在，已删除的实体在后退/前进时自动跳过。
 */
export function isLiveNavPath(
  rawPath: string,
  catalog: NavLiveCatalog = EMPTY_NAV_LIVE_CATALOG,
): boolean {
  const normalized = normalizeNavPath(rawPath);
  const pathname = normalized.split(/[?#]/)[0] ?? '/';
  const botMatch = /^\/b\/([^/]+)$/.exec(pathname);
  if (botMatch?.[1]) {
    if (!catalog.validBotIds) return true;
    try {
      return catalog.validBotIds.has(decodeURIComponent(botMatch[1]));
    } catch {
      return catalog.validBotIds.has(botMatch[1]);
    }
  }
  const sessionMatch = /^\/s\/([^/]+)$/.exec(pathname);
  if (sessionMatch?.[1]) {
    if (!catalog.validSessionIds) return true;
    try {
      return catalog.validSessionIds.has(decodeURIComponent(sessionMatch[1]));
    } catch {
      return catalog.validSessionIds.has(sessionMatch[1]);
    }
  }
  return true;
}

/** 查找当前指针之前最近一条仍存活的历史索引；无可用项返回 `null`。 */
export function findPrevLiveNavIndex(
  state: NavHistorySnapshot,
  catalog: NavLiveCatalog = EMPTY_NAV_LIVE_CATALOG,
): number | null {
  if (state.index <= 0 || state.entries.length <= 1) return null;
  for (let i = state.index - 1; i >= 0; i -= 1) {
    const candidate = state.entries[i];
    if (candidate && isLiveNavPath(candidate, catalog)) {
      return i;
    }
  }
  return null;
}

/** 查找当前指针之后最近一条仍存活的历史索引；无可用项返回 `null`。 */
export function findNextLiveNavIndex(
  state: NavHistorySnapshot,
  catalog: NavLiveCatalog = EMPTY_NAV_LIVE_CATALOG,
): number | null {
  if (state.index < 0 || state.index >= state.entries.length - 1) return null;
  for (let i = state.index + 1; i < state.entries.length; i += 1) {
    const candidate = state.entries[i];
    if (candidate && isLiveNavPath(candidate, catalog)) {
      return i;
    }
  }
  return null;
}

/** 当前是否可后退（自动忽略已删除实体）。 */
export function canStepBack(
  state: NavHistorySnapshot,
  catalog: NavLiveCatalog = EMPTY_NAV_LIVE_CATALOG,
): boolean {
  return findPrevLiveNavIndex(state, catalog) !== null;
}

/** 当前是否可前进（自动忽略已删除实体）。 */
export function canStepForward(
  state: NavHistorySnapshot,
  catalog: NavLiveCatalog = EMPTY_NAV_LIVE_CATALOG,
): boolean {
  return findNextLiveNavIndex(state, catalog) !== null;
}

function alignedHistoryIndices(state: NavHistorySnapshot): (number | null)[] {
  const raw = state.historyIndices;
  if (raw && raw.length === state.entries.length) {
    return [...raw];
  }
  return state.entries.map((_, i) => raw?.[i] ?? null);
}

/**
 * 纯函数：当路由到达新路径时更新历史栈状态。
 */
export function recordNavLocation(
  state: NavHistorySnapshot,
  rawPath: string,
  action: NavLocationAction = 'PUSH',
  browserHistoryIdx: number | null = null,
): NavHistorySnapshot {
  const path = normalizeNavPath(rawPath);
  const indices = alignedHistoryIndices(state);

  // 1. 消费本栈主动发起的 back/forward 跳转：指针已就位，绝不重复入栈
  if (state.pendingTraversalTarget !== null) {
    if (state.pendingTraversalTarget === path) {
      if (browserHistoryIdx !== null && state.index >= 0) {
        indices[state.index] = browserHistoryIdx;
      }
      return {
        entries: state.entries,
        index: state.index,
        pendingTraversalTarget: null,
        historyIndices: indices,
      };
    }
    // 路由发生了重定向或用户抢先跳往其它页面：清除挂起标记并按实际落地路径更新
    return recordNavLocation(
      {
        entries: state.entries,
        index: state.index,
        pendingTraversalTarget: null,
        historyIndices: indices,
      },
      path,
      action,
      browserHistoryIdx,
    );
  }

  // 2. 空栈初始化
  if (state.entries.length === 0 || state.index < 0) {
    return {
      entries: [path],
      index: 0,
      pendingTraversalTarget: null,
      historyIndices: [browserHistoryIdx],
    };
  }

  // 3. 连续同路径去重
  if (state.entries[state.index] === path) {
    if (
      browserHistoryIdx !== null &&
      indices[state.index] !== browserHistoryIdx
    ) {
      indices[state.index] = browserHistoryIdx;
      return {
        ...state,
        historyIndices: indices,
      };
    }
    return state;
  }

  // 4. REPLACE：原位更新当前槽位，避免重定向污染后退链
  if (action === 'REPLACE') {
    const nextEntries = [...state.entries];
    nextEntries[state.index] = path;
    indices[state.index] = browserHistoryIdx ?? indices[state.index] ?? null;
    // 若替换后与前一条完全一致，折叠连续重复项
    if (state.index > 0 && nextEntries[state.index - 1] === path) {
      nextEntries.splice(state.index, 1);
      if (browserHistoryIdx !== null) {
        indices[state.index - 1] = browserHistoryIdx;
      }
      indices.splice(state.index, 1);
      return {
        entries: nextEntries,
        index: state.index - 1,
        pendingTraversalTarget: null,
        historyIndices: indices,
      };
    }
    return {
      entries: nextEntries,
      index: state.index,
      pendingTraversalTarget: null,
      historyIndices: indices,
    };
  }

  // 5. POP（例如浏览器/鼠标侧键前进后退）：优先按精确 browserHistoryIdx 或相邻槽位同步移动指针，避免栈倒置
  if (action === 'POP') {
    if (browserHistoryIdx !== null) {
      const exactIdx = indices.findIndex(
        (idx, slot) =>
          idx === browserHistoryIdx && state.entries[slot] === path,
      );
      if (exactIdx >= 0) {
        return {
          entries: state.entries,
          index: exactIdx,
          pendingTraversalTarget: null,
          historyIndices: indices,
        };
      }
    }
    if (state.index > 0 && state.entries[state.index - 1] === path) {
      if (browserHistoryIdx !== null) {
        indices[state.index - 1] = browserHistoryIdx;
      }
      return {
        entries: state.entries,
        index: state.index - 1,
        pendingTraversalTarget: null,
        historyIndices: indices,
      };
    }
    if (
      state.index + 1 < state.entries.length &&
      state.entries[state.index + 1] === path
    ) {
      if (browserHistoryIdx !== null) {
        indices[state.index + 1] = browserHistoryIdx;
      }
      return {
        entries: state.entries,
        index: state.index + 1,
        pendingTraversalTarget: null,
        historyIndices: indices,
      };
    }
    // 跨越多步的 POP（如跳过已删条目后落点）：向前后扫描最近匹配槽位
    for (let offset = 2; offset < state.entries.length; offset += 1) {
      const backSlot = state.index - offset;
      if (backSlot >= 0 && state.entries[backSlot] === path) {
        if (browserHistoryIdx !== null) indices[backSlot] = browserHistoryIdx;
        return {
          entries: state.entries,
          index: backSlot,
          pendingTraversalTarget: null,
          historyIndices: indices,
        };
      }
      const fwdSlot = state.index + offset;
      if (fwdSlot < state.entries.length && state.entries[fwdSlot] === path) {
        if (browserHistoryIdx !== null) indices[fwdSlot] = browserHistoryIdx;
        return {
          entries: state.entries,
          index: fwdSlot,
          pendingTraversalTarget: null,
          historyIndices: indices,
        };
      }
    }
  }

  // 6. 常规 PUSH：截断前方历史并压入新路径，超上限时裁剪最早条目
  const base = state.entries.slice(0, state.index + 1);
  const baseIndices = indices.slice(0, state.index + 1);
  base.push(path);
  baseIndices.push(browserHistoryIdx);
  const trimmed =
    base.length > MAX_NAV_HISTORY_ENTRIES
      ? base.slice(base.length - MAX_NAV_HISTORY_ENTRIES)
      : base;
  const trimmedIndices =
    baseIndices.length > MAX_NAV_HISTORY_ENTRIES
      ? baseIndices.slice(baseIndices.length - MAX_NAV_HISTORY_ENTRIES)
      : baseIndices;

  return {
    entries: trimmed,
    index: trimmed.length - 1,
    pendingTraversalTarget: null,
    historyIndices: trimmedIndices,
  };
}

export interface NavStepResult {
  state: NavHistorySnapshot;
  target: string | null;
  targetHistoryIdx: number | null;
}

/** 纯函数：向后退到最近存活条目，返回更新后的状态与目标路径（边界不可退时 `target: null`）。 */
export function stepBackNavHistory(
  state: NavHistorySnapshot,
  catalog: NavLiveCatalog = EMPTY_NAV_LIVE_CATALOG,
): NavStepResult {
  const nextIndex = findPrevLiveNavIndex(state, catalog);
  if (nextIndex === null) {
    return { state, target: null, targetHistoryIdx: null };
  }
  const target = state.entries[nextIndex] ?? null;
  if (!target) {
    return { state, target: null, targetHistoryIdx: null };
  }
  const indices = alignedHistoryIndices(state);
  return {
    state: {
      entries: state.entries,
      index: nextIndex,
      pendingTraversalTarget: target,
      historyIndices: indices,
    },
    target,
    targetHistoryIdx: indices[nextIndex] ?? null,
  };
}

/** 纯函数：向前进到最近存活条目，返回更新后的状态与目标路径（边界不可进时 `target: null`）。 */
export function stepForwardNavHistory(
  state: NavHistorySnapshot,
  catalog: NavLiveCatalog = EMPTY_NAV_LIVE_CATALOG,
): NavStepResult {
  const nextIndex = findNextLiveNavIndex(state, catalog);
  if (nextIndex === null) {
    return { state, target: null, targetHistoryIdx: null };
  }
  const target = state.entries[nextIndex] ?? null;
  if (!target) {
    return { state, target: null, targetHistoryIdx: null };
  }
  const indices = alignedHistoryIndices(state);
  return {
    state: {
      entries: state.entries,
      index: nextIndex,
      pendingTraversalTarget: target,
      historyIndices: indices,
    },
    target,
    targetHistoryIdx: indices[nextIndex] ?? null,
  };
}

export interface EditableTargetLike {
  readonly tagName?: string;
  readonly isContentEditable?: boolean;
  readonly classList?: { contains?: (token: string) => boolean };
  getAttribute?: (name: string) => string | null;
  closest?: (selector: string) => unknown;
}

/**
 * 判断键盘事件目标是否位于内置终端（`.xterm`）内，
 * 防止导航快捷键干扰终端会话按键或 `Ctrl+[`（ASCII ESC）。
 */
export function isTerminalNavShortcutTarget(target: unknown): boolean {
  if (!target || typeof target !== 'object') return false;
  const candidate = target as EditableTargetLike;
  if (candidate.classList?.contains?.('xterm-helper-textarea')) {
    return true;
  }
  if (
    typeof candidate.closest === 'function' &&
    Boolean(candidate.closest('.xterm'))
  ) {
    return true;
  }
  return false;
}

/**
 * 判断键盘事件目标是否位于输入框、文本域、富文本编辑区或内置终端内，
 * 防止 `Alt+←`/`Alt+→` 历史导航快捷键误抢编辑器按词移动光标。
 */
export function isEditableNavShortcutTarget(target: unknown): boolean {
  if (!target || typeof target !== 'object') return false;
  if (isTerminalNavShortcutTarget(target)) {
    return true;
  }
  const candidate = target as EditableTargetLike;
  const tag =
    typeof candidate.tagName === 'string'
      ? candidate.tagName.toUpperCase()
      : '';
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') {
    return true;
  }
  if (candidate.isContentEditable === true) {
    return true;
  }
  const role =
    typeof candidate.getAttribute === 'function'
      ? candidate.getAttribute('role')
      : null;
  if (role === 'textbox' || role === 'combobox' || role === 'searchbox') {
    return true;
  }
  if (
    typeof candidate.closest === 'function' &&
    candidate.closest(
      'input, textarea, select, [contenteditable="true"], [contenteditable=""], [role="textbox"], .xterm',
    )
  ) {
    return true;
  }
  return false;
}

export interface NavShortcutEventLike {
  readonly key: string;
  readonly code?: string;
  readonly metaKey: boolean;
  readonly ctrlKey: boolean;
  readonly altKey: boolean;
  readonly shiftKey: boolean;
  readonly repeat?: boolean;
  readonly isComposing?: boolean;
  readonly keyCode?: number;
  readonly defaultPrevented?: boolean;
  readonly target?: unknown;
}

/**
 * 匹配历史导航快捷键：
 * - macOS：`⌘[`（后退）、`⌘]`（前进）放行 `#composer` 与常规输入框，仅对 `.xterm` 终端让渡；
 * - Windows / Linux：`Ctrl+[` / `Ctrl+]` 放行 `#composer` 与常规输入框（仅对 `.xterm` 让渡），
 *   `Alt+Left` / `Alt+Right` 在编辑控件与终端内让渡，避免与按词移动冲突；
 * - 全平台自动忽略输入法组字（IME）、长按重复与已处理事件。
 */
export function matchNavHistoryShortcut(
  event: NavShortcutEventLike,
  options: { mac: boolean },
): 'back' | 'forward' | null {
  if (
    event.defaultPrevented ||
    event.repeat ||
    event.isComposing ||
    event.keyCode === 229
  ) {
    return null;
  }
  if (isTerminalNavShortcutTarget(event.target)) {
    return null;
  }

  if (options.mac) {
    if (!event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) {
      return null;
    }
    if (event.key === '[' || event.code === 'BracketLeft') {
      return 'back';
    }
    if (event.key === ']' || event.code === 'BracketRight') {
      return 'forward';
    }
    return null;
  }

  if (event.ctrlKey && !event.metaKey && !event.altKey && !event.shiftKey) {
    if (event.key === '[' || event.code === 'BracketLeft') {
      return 'back';
    }
    if (event.key === ']' || event.code === 'BracketRight') {
      return 'forward';
    }
    return null;
  }

  if (!event.altKey || event.metaKey || event.ctrlKey || event.shiftKey) {
    return null;
  }
  if (isEditableNavShortcutTarget(event.target)) {
    return null;
  }
  if (event.key === 'ArrowLeft') {
    return 'back';
  }
  if (event.key === 'ArrowRight') {
    return 'forward';
  }
  return null;
}

export type NavTriggerSource = 'keydown' | 'ipc' | 'mouse';

/**
 * 跨来源历史导航防重入守卫：
 * 若同一方向在短时间窗内由不同触发源（如 Electron 原生菜单 IPC 与渲染层 `keydown`）重复送达，
 * 仅允许首次执行，杜绝单次按键连续跳转两步；同来源连续操作不受限。
 */
export function createNavHistoryTriggerGuard(windowMs = 80): {
  shouldAllow: (
    direction: 'back' | 'forward',
    source: NavTriggerSource,
    now?: number,
  ) => boolean;
  reset: () => void;
} {
  let lastDirection: 'back' | 'forward' | null = null;
  let lastSource: NavTriggerSource | null = null;
  let lastAt = Number.NEGATIVE_INFINITY;
  return {
    shouldAllow(direction, source, now = Date.now()) {
      if (
        lastDirection === direction &&
        lastSource !== null &&
        lastSource !== source &&
        now - lastAt >= 0 &&
        now - lastAt <= windowMs
      ) {
        return false;
      }
      lastDirection = direction;
      lastSource = source;
      lastAt = now;
      return true;
    },
    reset() {
      lastDirection = null;
      lastSource = null;
      lastAt = Number.NEGATIVE_INFINITY;
    },
  };
}

let primaryNavHistoryBridgeCount = 0;

/**
 * 声明根壳常驻的 `NavHistoryShortcutBridge` 已挂载，避免 `LiveTopBar` 与根壳重复记录同一路由切换。
 */
export function registerPrimaryNavHistoryBridge(): () => void {
  primaryNavHistoryBridgeCount += 1;
  let released = false;
  return () => {
    if (released) return;
    released = true;
    primaryNavHistoryBridgeCount = Math.max(
      0,
      primaryNavHistoryBridgeCount - 1,
    );
  };
}

/** 查询当前是否已有根壳常驻历史桥接器接管路由记录。 */
export function hasPrimaryNavHistoryBridge(): boolean {
  return primaryNavHistoryBridgeCount > 0;
}

/** 识别鼠标前进/后退侧键（`button === 3` 后退、`button === 4` 前进）。 */
export function matchNavMouseButton(event: {
  readonly button: number;
  readonly defaultPrevented?: boolean;
}): 'back' | 'forward' | null {
  if (event.defaultPrevented) return null;
  if (event.button === 3) return 'back';
  if (event.button === 4) return 'forward';
  return null;
}

export interface NavTraversalPlan {
  readonly target: string | null;
  readonly targetHistoryIdx: number | null;
}

interface NavHistoryActions {
  record: (
    path: string,
    action?: NavLocationAction,
    browserHistoryIdx?: number | null,
  ) => void;
  setLiveCatalog: (catalog: NavLiveCatalog) => void;
  stepBack: () => string | null;
  stepForward: () => string | null;
  stepBackPlan: () => NavTraversalPlan;
  stepForwardPlan: () => NavTraversalPlan;
  reset: () => void;
}

interface NavHistoryStore extends NavHistorySnapshot {
  liveCatalog: NavLiveCatalog;
  actions: NavHistoryActions;
}

const useNavHistoryStore = create<NavHistoryStore>()((set, get) => ({
  ...INITIAL_NAV_HISTORY_SNAPSHOT,
  liveCatalog: EMPTY_NAV_LIVE_CATALOG,
  actions: {
    record: (path, action = 'PUSH', browserHistoryIdx = null) => {
      set((state) => {
        const next = recordNavLocation(state, path, action, browserHistoryIdx);
        if (
          next.entries === state.entries &&
          next.index === state.index &&
          next.pendingTraversalTarget === state.pendingTraversalTarget &&
          next.historyIndices === state.historyIndices
        ) {
          return state;
        }
        return next;
      });
    },
    setLiveCatalog: (liveCatalog) => {
      set({ liveCatalog });
    },
    stepBack: () => get().actions.stepBackPlan().target,
    stepForward: () => get().actions.stepForwardPlan().target,
    stepBackPlan: () => {
      const current = get();
      const {
        state: next,
        target,
        targetHistoryIdx,
      } = stepBackNavHistory(current, current.liveCatalog);
      if (target !== null) {
        set(next);
      }
      return { target, targetHistoryIdx };
    },
    stepForwardPlan: () => {
      const current = get();
      const {
        state: next,
        target,
        targetHistoryIdx,
      } = stepForwardNavHistory(current, current.liveCatalog);
      if (target !== null) {
        set(next);
      }
      return { target, targetHistoryIdx };
    },
    reset: () => {
      set({
        ...INITIAL_NAV_HISTORY_SNAPSHOT,
        liveCatalog: EMPTY_NAV_LIVE_CATALOG,
      });
    },
  },
}));

export const useNavCanGoBack = () =>
  useNavHistoryStore((state) => canStepBack(state, state.liveCatalog));

export const useNavCanGoForward = () =>
  useNavHistoryStore((state) => canStepForward(state, state.liveCatalog));

export const useNavCurrentPath = (): string | null =>
  useNavHistoryStore((state) =>
    state.index >= 0 ? (state.entries[state.index] ?? null) : null,
  );

export const useNavHistoryActions = () =>
  useNavHistoryStore((state) => state.actions);

export const getNavHistoryState = (): NavHistorySnapshot & {
  liveCatalog: NavLiveCatalog;
} => {
  const {
    entries,
    index,
    pendingTraversalTarget,
    historyIndices,
    liveCatalog,
  } = useNavHistoryStore.getState();
  return {
    entries,
    index,
    pendingTraversalTarget,
    historyIndices,
    liveCatalog,
  };
};

export const getNavHistoryActions = (): NavHistoryActions =>
  useNavHistoryStore.getState().actions;

export const resetNavHistoryState = () => {
  useNavHistoryStore.getState().actions.reset();
};
