import type { Locale } from '@/lib/i18n';

/** 会话内 / 一叠（Deck）决策表单的单个候选项。 */
export interface DecisionOption {
  /** 选项稳定标识（提交时透传给后端或状态层）。 */
  id: string;
  /** 面向用户的选项文案。 */
  label: string;
  /** 是否标记为推荐项（展示 `★ 推荐` / `★ Recommended`）。 */
  recommended?: boolean;
  /** 是否禁用该项选择。 */
  disabled?: boolean;
}

/** 决策问题附带的参考附件或用户随决策附带的草稿附件。 */
export interface DecisionAttachment {
  id: string;
  name: string;
  /** 附件类型，用于展示对应图标。 */
  kind?: 'file' | 'pr' | 'link';
  /** 可选元信息（如文件大小、PR 编号）。 */
  meta?: string;
  /** 为 `true` 时允许用户在提交前移除该附件。 */
  removable?: boolean;
}

/**
 * 底部回复区的两种提交模式：
 * - `decide`：正式提交决策并唤醒 Bot；
 * - `note`：仅追加背景补充，不提交决定、不唤醒 Bot、保留 `Needs you` 状态。
 */
export type DecisionReplyMode = 'decide' | 'note';

/** 「只补充」模式下已追加的安静评论记录。 */
export interface DecisionNoteEntry {
  id: string;
  author?: string;
  text: string;
  timestampLabel?: string;
}

/**
 * 决策表单提交生命周期：
 * - `idle`：可编辑、可提交；
 * - `submitting`：提交中（禁用重复提交，保留草稿不清空）；
 * - `error`：网络或服务端失败（展示 1 行原因与重试钮，草稿不丢失）；
 * - `conflict`：HTTP 409 他端已答（不报错，无缝收敛展示对方答案）。
 */
export type DecisionSubmitPhase = 'idle' | 'submitting' | 'error' | 'conflict';

/**
 * 会话内决策项的五态语义（严格区分「已答复」与「被取代 / 作废 / 取消」，禁止混标）：
 * - `pending`：等待人类处理；
 * - `answered`：已由人类作答；
 * - `superseded`：已被更新提问取代；
 * - `voided`：已作废 / 过期；
 * - `cancelled`：所属任务已取消。
 */
export type DecisionResolutionState =
  'pending' | 'answered' | 'superseded' | 'voided' | 'cancelled';

/** HTTP 409 他端已答时携带的对端决议信息。 */
export interface DecisionConflictResolution {
  /** 对端最终提交的答案摘要。 */
  answer: string;
  /** 可选答复渠道或设备标识（如 `飞书` / `Web`）。 */
  decidedBy?: string;
  /** 可选答复时间短标签。 */
  decidedAtLabel?: string;
}

/** `DecisionInputBlock` 向上抛出的强类型提交载荷。 */
export interface DecisionSubmitPayload {
  mode: DecisionReplyMode;
  selectedOptionIds: string[];
  text: string;
  attachments: DecisionAttachment[];
}

/** 被取代 / 作废 / 取消的旧提问条目（供折叠回执列表使用）。 */
export interface DecisionSupersededItem {
  id: string;
  question: string;
  state: 'superseded' | 'voided' | 'cancelled';
  workItemId?: string | null;
}

/** 会话顶部任务胶囊条支持的任务状态。 */
export type SessionTaskStatus =
  'needs_you' | 'in_progress' | 'waiting' | 'done' | 'cancelled';

/** 会话顶部任务胶囊条中的单条任务数据。 */
export interface SessionTaskEntry {
  id: string;
  title: string;
  status: SessionTaskStatus;
  /** 可选耗时或等待时长，展示在溢出/已完成弹出列表中。 */
  ageLabel?: string;
}

const ACTIVE_STATUS_PRIORITY: Record<
  Exclude<SessionTaskStatus, 'done' | 'cancelled'>,
  number
> = {
  needs_you: 0,
  in_progress: 1,
  waiting: 2,
};

const EDITABLE_TARGET_SELECTOR =
  'input, textarea, select, [contenteditable=""], [contenteditable="true"], [role="textbox"], [role="searchbox"], [role="combobox"]';

const FOREGROUND_OVERLAY_SELECTOR =
  '[role="dialog"], [aria-modal="true"], [data-radix-popper-content-wrapper]';

const SECURITY_SURFACE_SELECTOR =
  '.security-surface, [data-security-surface="true"]';

const DECISION_SHORTCUT_ROOT_SELECTOR =
  '[data-testid="decision-input-block"][data-shortcuts-enabled="true"]';

/**
 * 真实排版引擎激活时，检测元素是否被最近的纵向滚动容器（如 `Transcript` 虚拟列表 `overscan` 预挂载区）裁剪到视口之外。
 * 在 jsdom（`documentElement` 宽度为 0）中自动跳过，避免误杀无布局单测。
 */
function isClippedOutsideScrollContainer(element: HTMLElement): boolean {
  const hasRealLayout =
    document.documentElement.getBoundingClientRect().width > 0;
  if (!hasRealLayout) return false;

  const rect = element.getBoundingClientRect();
  if (rect.width === 0 || rect.height === 0) return true;

  let ancestor = element.parentElement;
  while (ancestor && ancestor !== document.body) {
    const style = window.getComputedStyle(ancestor);
    const overflowY = style.overflowY;
    if (
      overflowY === 'auto' ||
      overflowY === 'scroll' ||
      overflowY === 'hidden' ||
      overflowY === 'clip'
    ) {
      const containerRect = ancestor.getBoundingClientRect();
      if (
        containerRect.height > 0 &&
        (rect.bottom <= containerRect.top + 8 ||
          rect.top >= containerRect.bottom - 8)
      ) {
        return true;
      }
    }
    ancestor = ancestor.parentElement;
  }
  return false;
}

/** 找出当前生效的前景模态/浮层（若存在）；存在时仅允许该浮层内部的决策卡响应 `1–9`。 */
function findActiveForegroundOverlay(): HTMLElement | null {
  const overlays = document.querySelectorAll<HTMLElement>(
    FOREGROUND_OVERLAY_SELECTOR,
  );
  let active: HTMLElement | null = null;
  for (const overlay of overlays) {
    if (overlay.getAttribute('data-state') === 'closed') continue;
    if (isElementHiddenOrInert(overlay)) continue;
    active = overlay;
  }
  return active;
}

/**
 * 判断键盘事件目标是否处于可输入控件或富文本子节点中。
 * 用于保护 `1–9` 单选快捷键，避免用户在输入框、富文本或 ARIA 输入控件中打字时误触发选项提交。
 */
export function isEditableKeyboardTarget(target: EventTarget | null): boolean {
  const element =
    target instanceof Element
      ? target
      : target instanceof Node
        ? target.parentElement
        : null;
  if (!element) return false;
  if (element instanceof HTMLElement && element.isContentEditable) {
    return true;
  }
  return element.closest(EDITABLE_TARGET_SELECTOR) !== null;
}

/**
 * 判断元素或其祖先是否处于 `inert` / `hidden` / 隐藏样式 / 零尺寸保活容器中。
 * 兼容真实浏览器（Chromium / Electron）与 jsdom 测试环境。
 */
function isElementHiddenOrInert(element: HTMLElement): boolean {
  if (!element.isConnected) return true;
  if (element.closest('[inert], [hidden], [aria-hidden="true"]') !== null) {
    return true;
  }

  let current: HTMLElement | null = element;
  while (current) {
    if (current.inert) {
      return true;
    }
    const style = window.getComputedStyle(current);
    if (
      style.display === 'none' ||
      style.visibility === 'hidden' ||
      style.visibility === 'collapse'
    ) {
      return true;
    }
    // 零尺寸保活隐藏容器仅在对应轴裁剪（overflow: hidden / clip）时才会隐藏子树；
    // 不能误伤 `overflow: visible` 的虚拟列表相对定位容器（如 `@tanstack/react-virtual` 初始 `height: 0px` 壳）。
    const clipsAll = style.overflow === 'hidden' || style.overflow === 'clip';
    const clipsX =
      clipsAll || style.overflowX === 'hidden' || style.overflowX === 'clip';
    const clipsY =
      clipsAll || style.overflowY === 'hidden' || style.overflowY === 'clip';
    if (
      (style.width === '0px' && clipsX) ||
      (style.height === '0px' && clipsY)
    ) {
      return true;
    }
    current = current.parentElement;
  }

  if (
    typeof element.checkVisibility === 'function' &&
    !element.checkVisibility({ checkVisibilityCSS: true })
  ) {
    return true;
  }

  // 真实排版引擎激活时兜底检测零尺寸保活容器（避免在 jsdom 默认 0×0 矩形下误杀正常用例）
  const hasRealLayout =
    document.documentElement.getBoundingClientRect().width > 0;
  if (hasRealLayout) {
    const rect = element.getBoundingClientRect();
    if (rect.width === 0 || rect.height === 0) {
      return true;
    }
  }

  return false;
}

/**
 * 判断当前 `DecisionInputBlock` 根容器是否允许响应全局 `1–9` 快捷键：
 * 1. 自身不得处于 `inert` / 隐藏 / 零尺寸保活子树内，且在真实排版中未被滚动容器裁剪到视口外；
 * 2. 若页面存在任一可见的高危授权面（`.security-surface`，含命令授权与 `browser_handoff`），严格禁用 `1–9`；
 * 3. 若页面存在打开的前景模态或浮层（`dialog` / `aria-modal` / Radix Popover）且自身不在该浮层内部，
 *    禁止底层会话卡抢先触发 `1–9` 提交；
 * 4. 同作用域内同时挂载多张启用 `1–9` 的可见决策卡时，仅允许最后（最新）一张卡响应，防止先挂载的旧卡抢答。
 */
export function canDecisionRootHandleShortcuts(
  root: HTMLElement | null,
): boolean {
  if (
    !root ||
    isElementHiddenOrInert(root) ||
    isClippedOutsideScrollContainer(root)
  ) {
    return false;
  }

  const securitySurfaces = document.querySelectorAll<HTMLElement>(
    SECURITY_SURFACE_SELECTOR,
  );
  for (const surface of securitySurfaces) {
    if (!isElementHiddenOrInert(surface)) {
      return false;
    }
  }

  const activeOverlay = findActiveForegroundOverlay();
  if (activeOverlay && !activeOverlay.contains(root)) {
    return false;
  }

  const scopeRoot: ParentNode = activeOverlay ?? document;
  const candidates = scopeRoot.querySelectorAll<HTMLElement>(
    DECISION_SHORTCUT_ROOT_SELECTOR,
  );
  let latestEligible: HTMLElement | null = null;
  for (const candidate of candidates) {
    if (isElementHiddenOrInert(candidate)) continue;
    if (isClippedOutsideScrollContainer(candidate)) continue;
    latestEligible = candidate;
  }

  if (latestEligible !== null && latestEligible !== root) {
    return false;
  }

  return true;
}

/** 按当前语言将多选/单选 ID 列表拼接为可读摘要。 */
export function formatSelectedOptionLabels(
  selectedOptionIds: readonly string[],
  options: readonly DecisionOption[],
  locale: Locale,
): string {
  const labelMap = new Map(options.map((opt) => [opt.id, opt.label]));
  const separator = locale === 'en' ? ', ' : '、';
  return selectedOptionIds
    .map((id) => labelMap.get(id) ?? id)
    .filter(Boolean)
    .join(separator);
}

/**
 * 判断当前表单输入是否具备可提交内容：
 * - `note` 模式：必须有非空文本或至少 1 个草稿附件；
 * - `decide` + 无候选项（纯自由输入）：非空文本或至少 1 个草稿附件；
 * - `decide` + 多选模式：至少勾选 1 项、或填写非空文本、或附带草稿附件；
 * - `decide` + 单选模式：填写非空文本、已预选候选项、或附带草稿附件。
 */
export function canSubmitDecisionForm(params: {
  mode: DecisionReplyMode;
  multiSelect: boolean;
  hasOptions?: boolean;
  selectedOptionIds: readonly string[];
  draftText: string;
  draftAttachments: readonly DecisionAttachment[];
}): boolean {
  const hasText = params.draftText.trim().length > 0;
  const hasAttachments = params.draftAttachments.length > 0;
  if (params.mode === 'note') {
    return hasText || hasAttachments;
  }
  if (params.hasOptions === false) {
    return hasText || hasAttachments;
  }
  if (params.multiSelect) {
    return params.selectedOptionIds.length > 0 || hasText || hasAttachments;
  }
  return hasText || params.selectedOptionIds.length > 0 || hasAttachments;
}

/**
 * 将会话任务拆分为「未完成（按 `needs_you` -> `in_progress` -> `waiting` 稳定排序）」与「已完成/已取消」。
 */
export function partitionSessionTasks(tasks: readonly SessionTaskEntry[]): {
  active: SessionTaskEntry[];
  completed: SessionTaskEntry[];
} {
  const active: SessionTaskEntry[] = [];
  const completed: SessionTaskEntry[] = [];

  for (const task of tasks) {
    if (task.status === 'done' || task.status === 'cancelled') {
      completed.push(task);
    } else {
      active.push(task);
    }
  }

  active.sort((a, b) => {
    const aStatus = a.status as Exclude<
      SessionTaskStatus,
      'done' | 'cancelled'
    >;
    const bStatus = b.status as Exclude<
      SessionTaskStatus,
      'done' | 'cancelled'
    >;
    return ACTIVE_STATUS_PRIORITY[aStatus] - ACTIVE_STATUS_PRIORITY[bStatus];
  });

  return { active, completed };
}
