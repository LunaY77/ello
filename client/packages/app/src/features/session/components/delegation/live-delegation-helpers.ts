import type {
  DelegationCounts,
  DelegationStatus,
  LiveDelegationItem,
  PartitionedDelegations,
} from './live-delegation-types';

import { deriveSettledAt } from '@/store/delegation-visibility';

/** 底部活跃胶囊左侧最多叠放的未收口队友微缩头像数量。 */
export const MAX_STACKED_AVATARS = 3;

/** 已完成区默认完整展示的最新条数上限（超出后折入底部单行展开按钮）。 */
export const MAX_VISIBLE_COMPLETED_DEFAULT = 5;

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
 * 判断某条委派是否允许用户手动从列表收起：
 * 仅终态（`completed` / `failed`）可收起，`running` 与 `needs_you` 永不允许收起。
 */
export function isDismissibleDelegation(
  item: Pick<LiveDelegationItem, 'status'>,
): boolean {
  const status = normalizeDelegationStatus(item.status);
  return status === 'completed' || status === 'failed';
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
 * 将委派列表拆分为「活跃/异常区」与「已完成区」：
 * - `activeItems`：严格按 `needs_you > running > failed` 稳定排序（同状态保序防跳秒抖动）；
 * - `completedItems`：按完结时刻倒序排列（最新完工置顶，无完结时间或时间相同保持输入顺序）。
 */
export function partitionDelegations(
  items: readonly LiveDelegationItem[],
): PartitionedDelegations {
  const activeIndexed: Array<{
    item: LiveDelegationItem;
    weight: number;
    index: number;
  }> = [];
  const completedIndexed: Array<{
    item: LiveDelegationItem;
    settledMs: number;
    index: number;
  }> = [];

  for (let index = 0; index < items.length; index += 1) {
    const item = items[index];
    if (!item) continue;
    const status = normalizeDelegationStatus(item.status);
    if (status === 'completed') {
      const settledAt = deriveSettledAt(item);
      const settledMs = settledAt ? Date.parse(settledAt) : Number.NaN;
      completedIndexed.push({
        item,
        settledMs: Number.isFinite(settledMs)
          ? settledMs
          : Number.NEGATIVE_INFINITY,
        index,
      });
    } else {
      activeIndexed.push({
        item,
        weight: DELEGATION_STATUS_WEIGHT.get(status) ?? 1,
        index,
      });
    }
  }

  activeIndexed.sort((a, b) =>
    a.weight !== b.weight ? a.weight - b.weight : a.index - b.index,
  );
  completedIndexed.sort((a, b) => {
    if (a.settledMs !== b.settledMs) {
      return b.settledMs - a.settledMs;
    }
    return a.index - b.index;
  });

  return {
    activeItems: activeIndexed.map((entry) => entry.item),
    completedItems: completedIndexed.map((entry) => entry.item),
  };
}

/**
 * 按优先级稳定排序委派条目：`needs_you > running > failed > completed`（已完成按完结倒序）。
 * 相同状态保持输入相对顺序，防止列表在实时跳秒更新时来回抖动。
 */
export function sortDelegations(
  items: readonly LiveDelegationItem[],
): LiveDelegationItem[] {
  const { activeItems, completedItems } = partitionDelegations(items);
  return [...activeItems, ...completedItems];
}

/**
 * 选取底部活跃/异常胶囊左侧叠放的队友头像列表：
 * 1. **严格仅从未收口项（`needs_you > running > failed`）中选取，绝不混入已完成队友**；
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

  const { activeItems } = partitionDelegations(items);
  const seenBotKeys = new Set<string>();
  const selected: LiveDelegationItem[] = [];

  for (const item of activeItems) {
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
 * 判断是否应当渲染底部委派胶囊：当且仅当存在至少 1 条可见委派记录时显示。
 */
export function shouldShowLiveDelegationPill(
  items: readonly LiveDelegationItem[],
): boolean {
  return items.length > 0;
}

/**
 * 判断所有可见委派是否已全部收敛为完成态（零运行中、零待确认、零失败），
 * 用于将胶囊降噪为 `h-7` 极轻分体收口态。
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
 * 用于守护 `Esc` / `ArrowUp` / `ArrowDown` / `Enter` / `Backspace` / `Delete` 等无修饰键交互。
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
 * 将子 worker 数量格式化为本地化紧凑标签（中文：`N 个子任务`；英文：`1 worker` / `N workers`）；
 * 无效或非正数返回 `null`。
 */
export function formatSubWorkerCount(
  count: number | null | undefined,
  locale: 'zh' | 'zh-CN' | 'en' = 'zh-CN',
): string | null {
  if (typeof count !== 'number' || !Number.isFinite(count) || count <= 0) {
    return null;
  }
  const whole = Math.floor(count);
  if (whole <= 0) return null;
  return locale === 'en'
    ? whole === 1
      ? '1 worker'
      : `${whole} workers`
    : `${whole} 个子任务`;
}

const DELEGATION_ACTIVITY_RULES: ReadonlyArray<{
  pattern: RegExp;
  zh: string;
  en: string;
}> = [
  {
    pattern: /^waiting for approval(?:\.\.\.|…)?$/i,
    zh: '等待批准…',
    en: 'Waiting for approval…',
  },
  {
    pattern: /^waiting for (?:user|owner|confirmation|decision)(?:\.\.\.|…)?$/i,
    zh: '等待你的确认…',
    en: 'Waiting for your confirmation…',
  },
  {
    pattern: /^waiting for (?:peer|teammate|worker)(?:\.\.\.|…)?$/i,
    zh: '等待队友回复…',
    en: 'Waiting for teammate…',
  },
  {
    pattern: /^running(?:\.\.\.|…)?$/i,
    zh: '正在执行…',
    en: 'Running…',
  },
  {
    pattern: /^queued(?:\.\.\.|…)?$/i,
    zh: '排队等待执行…',
    en: 'Queued…',
  },
  {
    pattern: /^thinking(?:\.\.\.|…)?$/i,
    zh: '正在思考…',
    en: 'Thinking…',
  },
  {
    pattern: /^working(?:\.\.\.|…)?$/i,
    zh: '正在处理…',
    en: 'Working…',
  },
  {
    pattern: /^completed$/i,
    zh: '已完成',
    en: 'Completed',
  },
  {
    pattern: /^failed$/i,
    zh: '执行失败',
    en: 'Failed',
  },
  {
    pattern: /^cancelled$/i,
    zh: '已取消',
    en: 'Cancelled',
  },
  {
    pattern: /^interrupted$/i,
    zh: '已中断',
    en: 'Interrupted',
  },
  {
    pattern: /^idle$/i,
    zh: '空闲',
    en: 'Idle',
  },
];

const WAITING_FOR_APPROVAL_DETAIL_RE = /^waiting for approval[:\s]+(.+)$/i;
const WAITING_FOR_USER_DETAIL_RE =
  /^waiting for (?:user|owner|confirmation|decision)[:\s]+(.+)$/i;
const SUB_WORKERS_TEXT_RE = /^(\d+)\s+workers?$/i;

/**
 * 将后端下发的常见英文委派活动短语（如 `Waiting for approval...`、`1 worker`、`Working`）
 * 按当前界面语言规范化为自然中文或英文，避免中文工作台残留英文状态词。
 */
export function localizeDelegationActivity(
  activity: string,
  locale: 'zh' | 'zh-CN' | 'en' = 'zh-CN',
): string {
  const trimmed = activity.trim();
  if (!trimmed) return '';
  if (locale === 'en') return trimmed;

  for (const rule of DELEGATION_ACTIVITY_RULES) {
    if (rule.pattern.test(trimmed)) {
      return rule.zh;
    }
  }

  const approvalDetail = WAITING_FOR_APPROVAL_DETAIL_RE.exec(trimmed);
  if (approvalDetail?.[1]) {
    return `等待批准：${approvalDetail[1].trim()}`;
  }

  const userDetail = WAITING_FOR_USER_DETAIL_RE.exec(trimmed);
  if (userDetail?.[1]) {
    return `等待确认：${userDetail[1].trim()}`;
  }

  const workersMatch = SUB_WORKERS_TEXT_RE.exec(trimmed);
  if (workersMatch?.[1]) {
    const count = Number.parseInt(workersMatch[1], 10);
    const formatted = formatSubWorkerCount(count, locale);
    if (formatted) return formatted;
  }

  return trimmed;
}

/** 将焦点温和归还给当前活跃会话的 `SessionComposer` 输入框。 */
export function focusSessionComposer(): void {
  if (typeof document === 'undefined') return;
  const composers = document.querySelectorAll<HTMLElement>('#composer');
  const active = Array.from(composers).find(
    (node) => !isElementInertOrHidden(node),
  );
  active?.focus();
}
