import type {
  DelegationCounts,
  DelegationDiffStats,
  DelegationStatus,
  LiveDelegationItem,
} from './live-delegation-types';

/** 底部脉搏胶囊上最多叠放的活跃队友微缩头像数量。 */
export const MAX_STACKED_AVATARS = 3;

/**
 * 委派状态排序权重（数字越小优先级越高）：
 * `needs_you (0) > running (1) > failed (2) > completed (3)`。
 * 使用 `ReadonlyMap` 而非普通对象字典，彻底杜绝原型链键碰撞。
 */
const DELEGATION_STATUS_WEIGHT: ReadonlyMap<DelegationStatus, number> = new Map(
  [
    ['needs_you', 0],
    ['running', 1],
    ['failed', 2],
    ['completed', 3],
  ],
);

const VALID_DELEGATION_STATUSES: ReadonlySet<string> = new Set([
  'needs_you',
  'running',
  'failed',
  'completed',
]);

/**
 * 防御性归一化委派状态：遇到未知或异常运行时枚举值时安全回落为 `'running'`，
 * 避免上游扩展新中间态时导致排序、统计或渲染崩溃。
 */
export function normalizeDelegationStatus(status: unknown): DelegationStatus {
  if (typeof status === 'string' && VALID_DELEGATION_STATUSES.has(status)) {
    return status as DelegationStatus;
  }
  return 'running';
}

/**
 * 剥离 Bot 名称前导的 `@` / 全角 `＠` 与多余空白，严格执行全站具体 Bot 纯名制红线。
 */
export function stripLeadingAtPrefix(name: string | null | undefined): string {
  if (!name) return '';
  return name
    .trim()
    .replace(/^[@＠]+/, '')
    .trim();
}

/**
 * 将耗时秒数格式化为等宽紧凑短串（如 `0s` / `48s` / `1m42s` / `1h05m`）。
 * 对 `NaN`、`Infinity`、`-Infinity` 及负数一律安全兜底为 `'0s'`。
 */
export function formatDelegationElapsed(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) {
    return '0s';
  }
  const totalSeconds = Math.floor(seconds);
  if (totalSeconds < 60) {
    return `${totalSeconds}s`;
  }
  const hours = Math.floor(totalSeconds / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const remainingSeconds = totalSeconds % 60;
  if (hours > 0) {
    return `${hours}h${String(minutes).padStart(2, '0')}m`;
  }
  return `${minutes}m${String(remainingSeconds).padStart(2, '0')}s`;
}

/**
 * 汇总各状态委派数量；未知状态按 `normalizeDelegationStatus` 归入 `running`。
 */
export function summarizeDelegations(
  items: readonly LiveDelegationItem[],
): DelegationCounts {
  let running = 0;
  let needsYou = 0;
  let failed = 0;
  let completed = 0;

  for (const item of items) {
    const status = normalizeDelegationStatus(item.status);
    switch (status) {
      case 'needs_you':
        needsYou += 1;
        break;
      case 'running':
        running += 1;
        break;
      case 'failed':
        failed += 1;
        break;
      case 'completed':
        completed += 1;
        break;
    }
  }

  return {
    running,
    needsYou,
    failed,
    completed,
    active: running + needsYou,
    total: items.length,
  };
}

/**
 * 按优先级稳定排序委派条目：`needs_you > running > failed > completed`。
 * 相同状态保持输入相对顺序，防止列表在实时跳秒更新时来回抖动。
 */
export function sortDelegations(
  items: readonly LiveDelegationItem[],
): LiveDelegationItem[] {
  return items
    .map((item, index) => ({ item, index }))
    .sort((a, b) => {
      const weightA =
        DELEGATION_STATUS_WEIGHT.get(
          normalizeDelegationStatus(a.item.status),
        ) ?? 1;
      const weightB =
        DELEGATION_STATUS_WEIGHT.get(
          normalizeDelegationStatus(b.item.status),
        ) ?? 1;
      if (weightA !== weightB) {
        return weightA - weightB;
      }
      return a.index - b.index;
    })
    .map((entry) => entry.item);
}

/**
 * 选取底部胶囊左侧叠放的队友头像列表：
 * 1. 按 `needs_you > running > failed > completed` 优先保留最需要关注的活跃队友；
 * 2. 基于 `Set<string>` 按 `botId`（空时回退 `id`）去重，避免同一队友头像重复叠放；
 * 3. 严格截断至上限 `maxCount`（默认并封顶为 `3` 枚）。
 */
export function selectStackedDelegationAvatars(
  items: readonly LiveDelegationItem[],
  maxCount: number = MAX_STACKED_AVATARS,
): LiveDelegationItem[] {
  const cappedLimit = Number.isFinite(maxCount)
    ? Math.max(0, Math.min(Math.floor(maxCount), MAX_STACKED_AVATARS))
    : MAX_STACKED_AVATARS;
  if (cappedLimit === 0 || items.length === 0) {
    return [];
  }

  const ordered = sortDelegations(items);
  const seenBotKeys = new Set<string>();
  const selected: LiveDelegationItem[] = [];

  for (const item of ordered) {
    const dedupeKey = item.botId.trim() || item.id;
    if (seenBotKeys.has(dedupeKey)) {
      continue;
    }
    seenBotKeys.add(dedupeKey);
    selected.push(item);
    if (selected.length >= cappedLimit) {
      break;
    }
  }

  return selected;
}

/**
 * 判断是否应当渲染底部委派胶囊：当且仅当存在至少 1 条委派记录时显示。
 */
export function shouldShowLiveDelegationPill(
  items: readonly LiveDelegationItem[],
): boolean {
  return items.length > 0;
}

/**
 * 判断所有委派是否已全部收敛为完成态（零运行中、零待确认、零失败），
 * 用于将胶囊收敛为极轻安静绿勾态。
 */
export function isAllDelegationsCompleted(counts: DelegationCounts): boolean {
  return (
    counts.total > 0 &&
    counts.running === 0 &&
    counts.needsYou === 0 &&
    counts.failed === 0 &&
    counts.completed === counts.total
  );
}

/**
 * 构建防原型链碰撞的委派 ID 索引映射（安全容纳 `constructor` / `__proto__` / `toString` 等任意键名）。
 */
export function buildDelegationIndexMap(
  items: readonly LiveDelegationItem[],
): Map<string, LiveDelegationItem> {
  const map = new Map<string, LiveDelegationItem>();
  for (const item of items) {
    map.set(item.id, item);
  }
  return map;
}

const EXTERNAL_OVERLAY_SELECTOR =
  '[role="dialog"], [role="alertdialog"], [aria-modal="true"], [role="menu"], [role="listbox"], [data-radix-popper-content-wrapper]';

const EDITABLE_ANCESTOR_SELECTOR =
  '[contenteditable="true"], [contenteditable=""], [contenteditable="plaintext-only"], [role="textbox"], [role="searchbox"], [role="combobox"], .xterm';

/**
 * 判断键盘事件是否处于输入法组合态（IME）：
 * 同步兼容原生 `KeyboardEvent` 与 React `SyntheticEvent`，识别 `isComposing === true`、
 * `key === 'Process'` 与 WebKit `keyCode === 229`。
 */
export function isImeComposingKeyboardEvent(event: {
  isComposing?: boolean;
  key?: string;
  keyCode?: number;
  nativeEvent?: { isComposing?: boolean; key?: string; keyCode?: number };
}): boolean {
  return (
    event.isComposing === true ||
    event.key === 'Process' ||
    event.keyCode === 229 ||
    event.nativeEvent?.isComposing === true ||
    event.nativeEvent?.key === 'Process' ||
    event.nativeEvent?.keyCode === 229
  );
}

/**
 * 判断键盘事件是否带有任一修饰键（`Meta` / `Ctrl` / `Alt` / `Shift`），
 * 用于守护 `Esc` / `ArrowUp` / `ArrowDown` / `Enter` 等无修饰键交互。
 */
export function hasAnyKeyboardModifier(event: {
  metaKey?: boolean;
  ctrlKey?: boolean;
  altKey?: boolean;
  shiftKey?: boolean;
}): boolean {
  return Boolean(
    event.metaKey || event.ctrlKey || event.altKey || event.shiftKey,
  );
}

/**
 * 判断键盘事件是否命中展开/收起委派面板的 `Alt+Shift+D`（macOS `Option+Shift+D`）快捷键：
 * macOS 上 `Option+Shift+D` 产出 `event.key === 'Î'`，必须同时匹配物理键位 `event.code === 'KeyD'`。
 */
export function isToggleDelegationShortcutEvent(event: {
  altKey?: boolean;
  shiftKey?: boolean;
  metaKey?: boolean;
  ctrlKey?: boolean;
  code?: string;
  key?: string;
}): boolean {
  if (!event.altKey || !event.shiftKey || event.metaKey || event.ctrlKey) {
    return false;
  }
  return event.code === 'KeyD' || event.key?.toLowerCase() === 'd';
}

/**
 * 判断事件目标或当前焦点元素是否位于可编辑控件、富文本区域、ARIA 文本框或终端（`.xterm`）内：
 * - 兼容非 `Element` 文本节点（自动回溯至 `parentElement`）；
 * - 覆盖 `input` / `textarea` / `select`、`contenteditable`（含 `plaintext-only`）、
 *   `[role="textbox"]` / `[role="searchbox"]` / `[role="combobox"]` 与 `.xterm`。
 */
export function isEditableKeyboardTarget(target: EventTarget | null): boolean {
  if (!target || typeof target !== 'object') {
    return false;
  }
  const raw = target as {
    tagName?: string;
    isContentEditable?: boolean;
    parentElement?: EventTarget | null;
    getAttribute?: (name: string) => string | null;
    closest?: (selector: string) => unknown;
  };
  const el =
    !raw.tagName && raw.parentElement ? (raw.parentElement as typeof raw) : raw;

  const tag = el.tagName?.toUpperCase();
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') {
    return true;
  }
  if (el.isContentEditable === true) {
    return true;
  }
  const contentEditableAttr = el
    .getAttribute?.('contenteditable')
    ?.toLowerCase();
  if (
    contentEditableAttr === '' ||
    contentEditableAttr === 'true' ||
    contentEditableAttr === 'plaintext-only'
  ) {
    return true;
  }
  if (
    typeof el.closest === 'function' &&
    el.closest(EDITABLE_ANCESTOR_SELECTOR) !== null
  ) {
    return true;
  }
  return false;
}

/**
 * 判断元素或其任一祖先是否处于断开挂载、`[inert]`、`[hidden]`、`[aria-hidden="true"]`
 * 或隐藏样式子树中，用于拦截后台保活页面上的全局快捷键穿透。
 */
export function isElementInertOrHidden(element: HTMLElement | null): boolean {
  if (!element || !element.isConnected) return true;
  if (element.closest('[inert], [hidden], [aria-hidden="true"]') !== null) {
    return true;
  }
  let current: HTMLElement | null = element;
  while (current) {
    if (current.inert) {
      return true;
    }
    if (typeof window !== 'undefined') {
      const style = window.getComputedStyle(current);
      if (
        style.display === 'none' ||
        style.visibility === 'hidden' ||
        style.visibility === 'collapse'
      ) {
        return true;
      }
    }
    current = current.parentElement;
  }
  return false;
}

/**
 * 检测文档中是否存在位于本委派组件外部的可见前景弹窗/菜单/浮层：
 * 自动排除 `ownNodes`（本胶囊触发器与上弹清单自身）及纯 Tooltip 弹层，
 * 防止前景弹窗打开时 `Alt+Shift+D` 穿透或 `Esc` 从前景弹窗抢走键盘焦点。
 */
export function hasVisibleExternalOverlay(
  ownNodes: readonly (HTMLElement | null)[] = [],
): boolean {
  if (typeof document === 'undefined') return false;

  const isInsideOwn = (candidate: HTMLElement): boolean =>
    ownNodes.some((node) => node !== null && node.contains(candidate));

  const overlays = document.querySelectorAll<HTMLElement>(
    EXTERNAL_OVERLAY_SELECTOR,
  );
  for (const overlay of overlays) {
    if (isInsideOwn(overlay)) continue;
    if (overlay.getAttribute('data-state') === 'closed') continue;
    if (
      overlay.matches('[data-radix-popper-content-wrapper]') &&
      overlay.querySelector('[data-slot="tooltip-content"]') !== null
    ) {
      continue;
    }
    if (!isElementInertOrHidden(overlay)) {
      return true;
    }
  }

  return false;
}

/**
 * 将子 worker 数量格式化为紧凑标签（如 `1 worker` / `3 workers`）；无效或非正数返回 `null`。
 */
export function formatSubWorkerCount(
  count: number | null | undefined,
): string | null {
  if (typeof count !== 'number' || !Number.isFinite(count) || count <= 0) {
    return null;
  }
  const whole = Math.floor(count);
  if (whole <= 0) return null;
  return whole === 1 ? '1 worker' : `${whole} workers`;
}

/**
 * 格式化实时终端底部改动统计（自动为数字补齐 `+` / `-` 符号，同时兼容自定义字符串如 `5/6`）。
 */
export function formatDiffStatBadge(diff: DelegationDiffStats): {
  addText: string;
  delText: string | null;
} {
  const addText =
    typeof diff.additions === 'number'
      ? Number.isFinite(diff.additions)
        ? `+${Math.max(0, Math.floor(diff.additions))}`
        : '+0'
      : diff.additions.trim();

  let delText: string | null = null;
  if (diff.deletions !== null && diff.deletions !== undefined) {
    if (typeof diff.deletions === 'number') {
      if (Number.isFinite(diff.deletions)) {
        delText = `-${Math.max(0, Math.floor(diff.deletions))}`;
      }
    } else if (diff.deletions.trim().length > 0) {
      delText = diff.deletions.trim();
    }
  }

  return { addText, delText };
}
