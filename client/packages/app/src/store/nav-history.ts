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

export interface NavHistorySnapshot {
  /** 已访问的有序规范化路径列表。 */
  readonly entries: readonly string[];
  /** 当前所处索引；初始化前为 `-1`。 */
  readonly index: number;
  /** 本栈主动触发回退/前进后等待路由落地的目标路径。 */
  readonly pendingTraversalTarget: string | null;
}

export const INITIAL_NAV_HISTORY_SNAPSHOT: NavHistorySnapshot = Object.freeze({
  entries: [],
  index: -1,
  pendingTraversalTarget: null,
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

/** 当前是否可后退。 */
export function canStepBack(state: NavHistorySnapshot): boolean {
  return state.index > 0 && state.entries.length > 1;
}

/** 当前是否可前进。 */
export function canStepForward(state: NavHistorySnapshot): boolean {
  return state.index >= 0 && state.index < state.entries.length - 1;
}

/**
 * 纯函数：当路由到达新路径时更新历史栈状态。
 */
export function recordNavLocation(
  state: NavHistorySnapshot,
  rawPath: string,
  action: NavLocationAction = 'PUSH',
): NavHistorySnapshot {
  const path = normalizeNavPath(rawPath);

  // 1. 消费本栈主动发起的 back/forward 跳转：指针已就位，绝不重复入栈
  if (state.pendingTraversalTarget !== null) {
    if (state.pendingTraversalTarget === path) {
      return {
        entries: state.entries,
        index: state.index,
        pendingTraversalTarget: null,
      };
    }
    // 路由发生了重定向或用户抢先跳往其它页面：清除挂起标记并按实际落地路径更新
    return recordNavLocation(
      {
        entries: state.entries,
        index: state.index,
        pendingTraversalTarget: null,
      },
      path,
      action,
    );
  }

  // 2. 空栈初始化
  if (state.entries.length === 0 || state.index < 0) {
    return {
      entries: [path],
      index: 0,
      pendingTraversalTarget: null,
    };
  }

  // 3. 连续同路径去重
  if (state.entries[state.index] === path) {
    return state;
  }

  // 4. REPLACE：原位更新当前槽位，避免重定向污染后退链
  if (action === 'REPLACE') {
    const nextEntries = [...state.entries];
    nextEntries[state.index] = path;
    // 若替换后与前一条完全一致，折叠连续重复项
    if (state.index > 0 && nextEntries[state.index - 1] === path) {
      nextEntries.splice(state.index, 1);
      return {
        entries: nextEntries,
        index: state.index - 1,
        pendingTraversalTarget: null,
      };
    }
    return {
      entries: nextEntries,
      index: state.index,
      pendingTraversalTarget: null,
    };
  }

  // 5. POP（例如浏览器/鼠标侧键前进后退）：若命中相邻条目直接移动指针
  if (action === 'POP') {
    if (state.index > 0 && state.entries[state.index - 1] === path) {
      return {
        entries: state.entries,
        index: state.index - 1,
        pendingTraversalTarget: null,
      };
    }
    if (
      state.index + 1 < state.entries.length &&
      state.entries[state.index + 1] === path
    ) {
      return {
        entries: state.entries,
        index: state.index + 1,
        pendingTraversalTarget: null,
      };
    }
  }

  // 6. 常规 PUSH：截断前方历史并压入新路径，超上限时裁剪最早条目
  const base = state.entries.slice(0, state.index + 1);
  base.push(path);
  const trimmed =
    base.length > MAX_NAV_HISTORY_ENTRIES
      ? base.slice(base.length - MAX_NAV_HISTORY_ENTRIES)
      : base;

  return {
    entries: trimmed,
    index: trimmed.length - 1,
    pendingTraversalTarget: null,
  };
}

/** 纯函数：向后退一步，返回更新后的状态与目标路径（边界不可退时 `target: null`）。 */
export function stepBackNavHistory(state: NavHistorySnapshot): {
  state: NavHistorySnapshot;
  target: string | null;
} {
  if (!canStepBack(state)) {
    return { state, target: null };
  }
  const nextIndex = state.index - 1;
  const target = state.entries[nextIndex] ?? null;
  if (!target) {
    return { state, target: null };
  }
  return {
    state: {
      entries: state.entries,
      index: nextIndex,
      pendingTraversalTarget: target,
    },
    target,
  };
}

/** 纯函数：向前进一步，返回更新后的状态与目标路径（边界不可进时 `target: null`）。 */
export function stepForwardNavHistory(state: NavHistorySnapshot): {
  state: NavHistorySnapshot;
  target: string | null;
} {
  if (!canStepForward(state)) {
    return { state, target: null };
  }
  const nextIndex = state.index + 1;
  const target = state.entries[nextIndex] ?? null;
  if (!target) {
    return { state, target: null };
  }
  return {
    state: {
      entries: state.entries,
      index: nextIndex,
      pendingTraversalTarget: target,
    },
    target,
  };
}

export interface EditableTargetLike {
  readonly tagName?: string;
  readonly isContentEditable?: boolean;
  getAttribute?: (name: string) => string | null;
  closest?: (selector: string) => unknown;
}

/**
 * 判断键盘事件目标是否位于输入框、文本域、富文本编辑区或内置终端内，
 * 防止历史导航快捷键误抢编辑器缩进（`⌘[`/`⌘]`）或按词移动光标（`Alt+←`/`Alt+→`）。
 */
export function isEditableNavShortcutTarget(target: unknown): boolean {
  if (!target || typeof target !== 'object') return false;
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
 * - macOS：`⌘[`（后退）、`⌘]`（前进）
 * - 非 macOS：`Alt+Left`（后退）、`Alt+Right`（前进）
 * 自动忽略输入法组字（IME）、长按重复、已处理事件及编辑控件内按键。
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
  if (isEditableNavShortcutTarget(event.target)) {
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

  if (!event.altKey || event.metaKey || event.ctrlKey || event.shiftKey) {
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

interface NavHistoryActions {
  record: (path: string, action?: NavLocationAction) => void;
  stepBack: () => string | null;
  stepForward: () => string | null;
  reset: () => void;
}

interface NavHistoryStore extends NavHistorySnapshot {
  actions: NavHistoryActions;
}

const useNavHistoryStore = create<NavHistoryStore>()((set, get) => ({
  ...INITIAL_NAV_HISTORY_SNAPSHOT,
  actions: {
    record: (path, action = 'PUSH') => {
      set((state) => {
        const next = recordNavLocation(state, path, action);
        if (
          next.entries === state.entries &&
          next.index === state.index &&
          next.pendingTraversalTarget === state.pendingTraversalTarget
        ) {
          return state;
        }
        return next;
      });
    },
    stepBack: () => {
      const current = get();
      const { state: next, target } = stepBackNavHistory(current);
      if (target !== null) {
        set(next);
      }
      return target;
    },
    stepForward: () => {
      const current = get();
      const { state: next, target } = stepForwardNavHistory(current);
      if (target !== null) {
        set(next);
      }
      return target;
    },
    reset: () => {
      set(INITIAL_NAV_HISTORY_SNAPSHOT);
    },
  },
}));

export const useNavCanGoBack = () =>
  useNavHistoryStore((state) => canStepBack(state));

export const useNavCanGoForward = () =>
  useNavHistoryStore((state) => canStepForward(state));

export const useNavHistoryActions = () =>
  useNavHistoryStore((state) => state.actions);

export const getNavHistoryState = (): NavHistorySnapshot => {
  const { entries, index, pendingTraversalTarget } =
    useNavHistoryStore.getState();
  return { entries, index, pendingTraversalTarget };
};

export const getNavHistoryActions = (): NavHistoryActions =>
  useNavHistoryStore.getState().actions;

export const resetNavHistoryState = () => {
  useNavHistoryStore.getState().actions.reset();
};
