/**
 * `Redesign/10-SessionWorkspace` 纯业务逻辑与数据归一化辅助模块（零 React / DOM 依赖，可由 Node 环境单测直接验证）。
 *
 * 覆盖核心不变量：
 * 1. 直接复用同 feature 真实 `workitem-wake-parser.ts` 解析 `[work_item_ask_answered]` / `[work_item_comment]`，
 *    严格执行 `sourceKind` 白名单与结构化头校验，绝不误吞普通用户手打文本，也绝不把底层协议头渲染成用户气泡；
 * 2. 提供免疫原型链键碰撞（`toString` / `constructor` / `__proto__`）的 `Record` 安全读写原语；
 * 3. 方案 A 决策提交后仅对 `pending` 态生效，且同 `taskId` 存在多条待决决策时，仅当全部待决决策均答复完毕后
 *    才将 `SessionTasksBar` 对应任务由 `needs_you` 降级为 `in_progress`；
 * 4. 统一提供跨浏览器 IME 组合输入守卫（含 Safari/WebKit `keyCode === 229`）、`Cmd+\` 快捷键前景/可编辑守卫、
 *    以及 `enter` / `cmd-enter` 下空闲发送与运行中 `steer`/`queue` 反转快捷键的唯一真值推导函数；
 * 5. 所有具体 Bot 名称强制剥离前导 `@` 符号；单栏/双栏切换完全委派给 `@/store/workbench-layout` 纯函数引擎。
 */

import {
  parseWorkItemWakeNotice,
  type ParsedWorkItemWakeNotice,
} from '../../model/workitem-wake-parser';

import {
  SESSION_WORKSPACE_COPY,
  type CommandApprovalStatus,
  type SessionTimelineItem,
} from './session-workspace-types';

import {
  formatSelectedOptionLabels,
  type DecisionOption,
  type DecisionSubmitPayload,
  type SessionTaskEntry,
} from '@/features/approvals';
import type { FollowUpDeliveryMode, QueuedComposerItem } from '@/lib/composer';
import { pickText, type Locale, type LocalizedText } from '@/lib/i18n';
import { getOverlaysState } from '@/store/overlays';
import type { SendKeyMode } from '@/store/prefs';
import {
  closeTab,
  createSinglePaneLayout,
  findGroupByTab,
  isSingleSessionOnly,
  openToolTab,
  type LayoutNode,
  type ViewportSize,
} from '@/store/workbench-layout';

/** 默认双栏分屏主会话占比（对齐设计稿 10B 的 57% / 43% 黄金比例）。 */
export const DEFAULT_SESSION_SPLIT_RATIO = 0.57;

const FOREGROUND_OVERLAY_SELECTOR =
  '[role="dialog"], [role="alertdialog"], [aria-modal="true"], [role="menu"], [role="listbox"], [data-radix-popper-content-wrapper]';

const EDITABLE_OR_TERMINAL_SELECTOR =
  'input, textarea, select, [contenteditable=""], [contenteditable="true"], [role="textbox"], [role="searchbox"], [role="combobox"], .xterm';

/** 清洗 Bot 显示名：强制去除首尾空白及任意前导 `@` 符号（Owner 永久红线）。 */
export function formatPureBotName(rawName: string): string {
  return rawName.trim().replace(/^@+/, '');
}

/**
 * 构造免疫原型链污染与键名碰撞（`toString` / `constructor` / `__proto__`）的浅拷贝字典。
 * 仅复制输入对象的自有可枚举键，并通过 `Object.defineProperty` 安全写入空原型对象。
 */
export function createSafeRecord<T>(
  source?: Readonly<Record<string, T>>,
): Record<string, T> {
  const out = Object.create(null) as Record<string, T>;
  if (!source) return out;
  for (const key of Object.keys(source)) {
    if (Object.hasOwn(source, key)) {
      Object.defineProperty(out, key, {
        value: source[key],
        writable: true,
        enumerable: true,
        configurable: true,
      });
    }
  }
  return out;
}

/** 使用 `Object.hasOwn` 安全读取字典自有键，杜绝命中原型链属性（如 `toString` / `constructor`）。 */
export function getOwnRecordValue<T>(
  record: Readonly<Record<string, T>>,
  key: string,
): T | undefined {
  return Object.hasOwn(record, key) ? record[key] : undefined;
}

/** 以不可变且免疫 `__proto__` setter 的方式写入字典自有键。 */
export function setOwnRecordValue<T>(
  record: Readonly<Record<string, T>>,
  key: string,
  value: NoInfer<T>,
): Record<string, T> {
  const next = createSafeRecord(record);
  Object.defineProperty(next, key, {
    value,
    writable: true,
    enumerable: true,
    configurable: true,
  });
  return next;
}

/**
 * 跨浏览器判定键盘事件是否处于中文/日文 IME 组合输入态：
 * 同时覆盖标准 `isComposing`、`key === 'Process'` 以及 Safari/WebKit 遗留 `keyCode === 229`
 * （通过 `Reflect.get` 安全读取，不触发 `@typescript-eslint/no-deprecated`）。
 */
export function isImeComposingKeyboardEvent(event: {
  isComposing?: boolean;
  key?: string;
  nativeEvent?: { isComposing?: boolean; key?: string };
}): boolean {
  if (event.isComposing === true || event.nativeEvent?.isComposing === true) {
    return true;
  }
  if (event.key === 'Process' || event.nativeEvent?.key === 'Process') {
    return true;
  }
  const directKeyCode: unknown = Reflect.get(event, 'keyCode');
  if (directKeyCode === 229) return true;
  if (event.nativeEvent) {
    const nativeKeyCode: unknown = Reflect.get(event.nativeEvent, 'keyCode');
    if (nativeKeyCode === 229) return true;
  }
  return false;
}

/**
 * 校验全局 `⌘\` / `Ctrl+\` 分屏切换快捷键是否应被当前工作区消费：
 * 1. 拦截已消费、长按重复、IME 组合输入（含 `keyCode === 229`）与非目标修饰键；
 * 2. 拦截未挂载、`[inert]` / `[hidden]` / `aria-hidden="true"` 子树；
 * 3. 拦截全局弹窗 Store 或 DOM 前景浮层（dialog/menu/listbox/radix popper）打开的情形；
 * 4. 拦截焦点或事件源处于输入框、可编辑区或 `.xterm` 终端内的情形。
 */
export function shouldHandleSessionSplitShortcut(
  event: KeyboardEvent,
  root: HTMLElement | null,
  mac: boolean,
): boolean {
  if (event.defaultPrevented || event.repeat) return false;
  if (isImeComposingKeyboardEvent(event)) return false;

  const modPressed = mac
    ? event.metaKey && !event.ctrlKey
    : event.ctrlKey && !event.metaKey;
  if (!modPressed || event.altKey || event.shiftKey) return false;
  if (event.key !== '\\') return false;

  if (!root || !root.isConnected) return false;
  if (root.closest('[inert], [hidden], [aria-hidden="true"]')) return false;

  if (getOverlaysState().dialog !== null) return false;

  if (typeof document !== 'undefined') {
    const overlays = document.querySelectorAll(FOREGROUND_OVERLAY_SELECTOR);
    for (const overlay of overlays) {
      if (
        overlay.closest('[hidden], [inert]') ||
        overlay.getAttribute('data-state') === 'closed'
      ) {
        continue;
      }
      return false;
    }

    const activeEl = document.activeElement;
    if (
      activeEl instanceof Element &&
      activeEl.closest(EDITABLE_OR_TERMINAL_SELECTOR)
    ) {
      return false;
    }
  }

  if (
    event.target instanceof Element &&
    event.target.closest(EDITABLE_OR_TERMINAL_SELECTOR)
  ) {
    return false;
  }

  return true;
}

/**
 * 推导 Composer 编辑器按下 `Enter` 时的投递动作（1:1 对齐生产 `SessionComposer` 快捷键规范）：
 * - `sendKeyMode === 'enter'`：纯 `Enter` 走主发送/当前模式；运行中 `Mod+Enter` 单次反转 `steer ↔ queue`；
 * - `sendKeyMode === 'cmd-enter'`：`Mod+Enter` 走主发送/当前模式（绝不劫持为反转）；
 *   运行中 `Mod+Alt+Enter` 单次反转 `steer ↔ queue`。
 */
export function resolveComposerEnterDelivery(params: {
  sendKeyMode: SendKeyMode;
  running: boolean;
  supportsLiveSteer: boolean;
  followUpMode: FollowUpDeliveryMode;
  mac: boolean;
  metaKey: boolean;
  ctrlKey: boolean;
  altKey: boolean;
  shiftKey: boolean;
}): 'none' | 'send' | FollowUpDeliveryMode {
  const {
    sendKeyMode,
    running,
    supportsLiveSteer,
    followUpMode,
    mac,
    metaKey,
    ctrlKey,
    altKey,
    shiftKey,
  } = params;
  if (shiftKey) return 'none';

  const mod = mac ? metaKey && !ctrlKey : ctrlKey && !metaKey;
  const effectiveFollowUp: FollowUpDeliveryMode = supportsLiveSteer
    ? followUpMode
    : 'queue';
  const invertedFollowUp: FollowUpDeliveryMode =
    effectiveFollowUp === 'steer' ? 'queue' : 'steer';

  if (sendKeyMode === 'cmd-enter') {
    // ⌥⌘Enter / Ctrl+Alt+Enter：运行中支持热注入时单次反转 Steer ↔ Queue，其余情况主发送。
    if (mod && altKey) {
      if (!running) return 'send';
      return supportsLiveSteer ? invertedFollowUp : 'queue';
    }
    // ⌘Enter / Ctrl+Enter：主发送（运行中严格走当前选定的 followUpMode）。
    if (mod && !altKey) {
      return running ? effectiveFollowUp : 'send';
    }
    return 'none';
  }

  // sendKeyMode === 'enter'
  if (running && supportsLiveSteer && mod && !altKey) {
    return invertedFollowUp;
  }
  if (!metaKey && !ctrlKey && !altKey) {
    return running ? effectiveFollowUp : 'send';
  }
  return 'none';
}

/**
 * 动态生成运行态底栏反转快捷键提示（实时匹配 `enter` / `cmd-enter` 与当前 `steer` / `queue` 模式）。
 */
export function formatComposerReverseDeliveryHint(params: {
  sendKeyMode: SendKeyMode;
  followUpMode: FollowUpDeliveryMode;
  mac: boolean;
  locale: Locale;
}): string {
  const { sendKeyMode, followUpMode, mac, locale } = params;
  const keyLabel = mac
    ? sendKeyMode === 'cmd-enter'
      ? '⌥⌘↩'
      : '⌘↩'
    : sendKeyMode === 'cmd-enter'
      ? 'Alt+Ctrl+↩'
      : 'Ctrl+↩';
  const oppositeAction = pickText(
    locale,
    followUpMode === 'steer'
      ? SESSION_WORKSPACE_COPY.queueMode
      : SESSION_WORKSPACE_COPY.steerMode,
  );
  return `${keyLabel} ${oppositeAction}`;
}

/**
 * 复用真实 `parseWorkItemWakeNotice` 判断是否为工作项协议唤醒报文。
 */
export function isRawWorkItemProtocolText(
  text: string,
  sourceKind?: string | null,
): boolean {
  return parseWorkItemWakeNotice(text, sourceKind) !== null;
}

/**
 * 复用真实 `parseWorkItemWakeNotice` 解析后端工作项唤醒消息，零手写兼容正则。
 */
export function parseRawWorkItemProtocolText(
  text: string,
  sourceKind?: string | null,
): ParsedWorkItemWakeNotice | null {
  return parseWorkItemWakeNotice(text, sourceKind);
}

/**
 * 归一化对话时间线条目：
 * - 直接调用真实 `parseWorkItemWakeNotice(rawText, item.sourceKind)`，
 *   将真实后端 `[work_item_ask_answered]` / `[work_item_comment]` 报文转换为无框单行回执
 *   `work_item_answer_receipt`（所有兜底文案均走双语字典，严禁裸写英文）；
 * - 普通 `'app'` 消息或无结构化头部的文本原样保留为 `user_message`，绝不误吞正常用户输入。
 */
export function normalizeTimelineItems(
  items: readonly SessionTimelineItem[],
  locale: Locale,
): SessionTimelineItem[] {
  return items.map((item) => {
    if (item.kind !== 'user_message') return item;
    const rawText = pickText(locale, item.content);
    const parsed = parseWorkItemWakeNotice(rawText, item.sourceKind);
    if (!parsed) return item;

    if (parsed.variant === 'comment') {
      const displayBody =
        parsed.commentBody ||
        parsed.workItemTitle ||
        pickText(locale, SESSION_WORKSPACE_COPY.workItemCommentFallback);
      return {
        kind: 'work_item_answer_receipt',
        id: item.id,
        variant: 'comment',
        workItemId: parsed.workItemId,
        question: displayBody,
        answerSummary:
          parsed.attachments.length > 0 ? parsed.attachments.join(', ') : null,
        attachments: parsed.attachments,
      };
    }

    return {
      kind: 'work_item_answer_receipt',
      id: item.id,
      variant: 'ask_answered',
      workItemId: parsed.workItemId,
      question:
        parsed.question ||
        parsed.workItemTitle ||
        pickText(locale, SESSION_WORKSPACE_COPY.workItemQuestionFallback),
      answerSummary: parsed.answerSummary,
      attachments: parsed.attachments,
    };
  });
}

/** 统计对话流中仍处于 `pending` 状态的方案 A 决策卡数量。 */
export function countPendingDecisions(
  items: readonly SessionTimelineItem[],
): number {
  let count = 0;
  for (const item of items) {
    if (item.kind === 'in_session_decision' && item.state === 'pending') {
      count += 1;
    }
  }
  return count;
}

/**
 * 检查当前会话中是否存在待确认的命令授权卡片。
 * 安全互斥不变量：只要存在任意 `pending` 命令授权，方案 A 决策卡必须关闭 `1–9` 键盘速选。
 */
export function hasPendingCommandApproval(
  items: readonly SessionTimelineItem[],
): boolean {
  return items.some(
    (item) =>
      item.kind === 'command_approval' && item.approval.status === 'pending',
  );
}

/** 计算 `SessionTasksBar` 中仍处于 `needs_you` 状态的任务数量。 */
export function countNeedsYouTasks(tasks: readonly SessionTaskEntry[]): number {
  let count = 0;
  for (const task of tasks) {
    if (task.status === 'needs_you') count += 1;
  }
  return count;
}

/** 将 `in_session_decision` 条目的双语候选项物化为当前语言的 `DecisionOption[]`。 */
export function localizeDecisionOptions(
  options: readonly {
    id: string;
    label: string | LocalizedText;
    recommended?: boolean;
    disabled?: boolean;
  }[],
  locale: Locale,
): DecisionOption[] {
  return options.map((opt) => ({
    id: opt.id,
    label: pickText(locale, opt.label),
    recommended: opt.recommended,
    disabled: opt.disabled,
  }));
}

/**
 * 格式化决策提交后的可读答复摘要（合并勾选项、自由文本与附件文件名）。
 */
export function formatDecisionAnswerSummary(
  payload: DecisionSubmitPayload,
  options: readonly DecisionOption[],
  locale: Locale,
): string {
  const parts: string[] = [];
  if (payload.selectedOptionIds.length > 0) {
    const labels = formatSelectedOptionLabels(
      payload.selectedOptionIds,
      options,
      locale,
    );
    if (labels) parts.push(labels);
  }
  const trimmedText = payload.text.trim();
  if (trimmedText) {
    parts.push(trimmedText);
  }
  if (parts.length === 0 && payload.attachments.length > 0) {
    parts.push(payload.attachments.map((att) => att.name).join(', '));
  }
  return (
    parts.join(' · ') ||
    pickText(locale, { zh: '已完成决定', en: 'Decision submitted' })
  );
}

/**
 * 处理方案 A 决策提交后的不可变状态更新：
 * - 非 `pending` 态决策直接守卫忽略，防止已答复/作废/取消项被重复改写；
 * - `mode === 'note'`：保持 `pending` 与任务 `needs_you` 不变，仅追加一条安静补充记录；
 * - `mode === 'decide'`：将对应决策卡原位收敛为 `state: 'answered'`，且仅当关联 `taskId` 下
 *   不再残留任何其他 `pending` 决策卡时，才将 `SessionTasksBar` 中该任务由 `needs_you` 降级为 `in_progress`。
 */
export function applyDecisionSubmission(params: {
  items: readonly SessionTimelineItem[];
  tasks: readonly SessionTaskEntry[];
  decisionId: string;
  payload: DecisionSubmitPayload;
  locale: Locale;
  noteAuthor?: string;
  noteTimestamp?: string;
}): {
  items: SessionTimelineItem[];
  tasks: SessionTaskEntry[];
  resolvedAnswer: string | null;
} {
  const { items, tasks, decisionId, payload, locale } = params;
  const target = items.find(
    (
      item,
    ): item is Extract<SessionTimelineItem, { kind: 'in_session_decision' }> =>
      item.kind === 'in_session_decision' && item.id === decisionId,
  );
  if (!target || target.state !== 'pending') {
    return {
      items: [...items],
      tasks: [...tasks],
      resolvedAnswer: null,
    };
  }

  const linkedTaskId = target.taskId ?? null;
  let resolvedAnswer: string | null = null;

  const nextItems = items.map((item) => {
    if (item.kind !== 'in_session_decision' || item.id !== decisionId) {
      return item;
    }

    if (payload.mode === 'note') {
      const noteText =
        payload.text.trim() ||
        payload.attachments.map((att) => att.name).join(', ');
      if (!noteText) return item;
      const existingNotes = item.notes ?? [];
      return {
        ...item,
        notes: [
          ...existingNotes,
          {
            id: `note-${decisionId}-${existingNotes.length + 1}`,
            author:
              params.noteAuthor ?? pickText(locale, { zh: '你', en: 'You' }),
            text: noteText,
            timestampLabel:
              params.noteTimestamp ??
              pickText(locale, { zh: '刚刚', en: 'Just now' }),
          },
        ],
      };
    }

    const localizedOptions = localizeDecisionOptions(item.options, locale);
    resolvedAnswer = formatDecisionAnswerSummary(
      payload,
      localizedOptions,
      locale,
    );
    return {
      ...item,
      state: 'answered' as const,
      resolvedAnswer,
      submitPhase: 'idle' as const,
      errorMessage: null,
    };
  });

  if (payload.mode === 'note') {
    return {
      items: nextItems,
      tasks: [...tasks],
      resolvedAnswer: null,
    };
  }

  const hasRemainingPendingForTask =
    linkedTaskId !== null &&
    nextItems.some(
      (item) =>
        item.kind === 'in_session_decision' &&
        item.taskId === linkedTaskId &&
        item.state === 'pending',
    );

  const nextTasks = tasks.map((task) => {
    if (
      linkedTaskId &&
      !hasRemainingPendingForTask &&
      task.id === linkedTaskId &&
      task.status === 'needs_you'
    ) {
      return {
        ...task,
        status: 'in_progress' as const,
      };
    }
    return task;
  });

  return {
    items: nextItems,
    tasks: nextTasks,
    resolvedAnswer,
  };
}

/** 更新时间线内指定命令授权条的处理状态。 */
export function applyCommandApprovalDecision(
  items: readonly SessionTimelineItem[],
  approvalId: string,
  status: Exclude<CommandApprovalStatus, 'pending'>,
): SessionTimelineItem[] {
  return items.map((item) => {
    if (item.kind !== 'command_approval' || item.approval.id !== approvalId) {
      return item;
    }
    return {
      ...item,
      approval: {
        ...item.approval,
        status,
      },
    };
  });
}

/** 将一条新用户消息（附带可选引用芯片）追加到时间线末尾。 */
export function appendUserMessageToTimeline(
  items: readonly SessionTimelineItem[],
  text: string,
  chips: readonly string[] = [],
  id?: string,
): SessionTimelineItem[] {
  const trimmed = text.trim();
  if (!trimmed && chips.length === 0) return [...items];
  const nextId = id ?? `user-msg-${items.length + 1}`;
  return [
    ...items,
    {
      kind: 'user_message',
      id: nextId,
      content: trimmed,
      chips: chips.length > 0 ? [...chips] : undefined,
      sourceKind: 'app',
    },
  ];
}

/** 构造一条纯净 Composer 排队追问项（供运行中 Queue/Steer 展示与交互）。 */
export function createQueuedComposerItem(params: {
  id: string;
  text: string;
  deliveryMode: FollowUpDeliveryMode;
  createdAt?: number;
}): QueuedComposerItem {
  const trimmed = params.text.trim();
  return {
    id: params.id,
    segments: trimmed ? [{ type: 'text', text: trimmed }] : [],
    plainText: trimmed,
    attachments: [],
    deliveryMode: params.deliveryMode,
    createdAt: params.createdAt ?? Date.now(),
  };
}

/**
 * 切换单栏纯对话 vs 双栏分屏工作台（供顶栏/快捷键 `⌘\` 使用）：
 * - 若当前已是单栏（仅含主会话），则以 `57% / 43%` 比例在右侧打开 `defaultSideTabId`；
 * - 若当前为多分屏，则干净收敛回单主会话格（不破坏历史 tab 元数据，随时可重新展开）。
 */
export function toggleSplitWorkbenchLayout(params: {
  layout: LayoutNode;
  mainSessionTabId: string;
  defaultSideTabId: string;
  viewport?: ViewportSize;
  splitRatio?: number;
}): LayoutNode {
  const {
    layout,
    mainSessionTabId,
    defaultSideTabId,
    viewport,
    splitRatio = DEFAULT_SESSION_SPLIT_RATIO,
  } = params;

  if (!isSingleSessionOnly(layout)) {
    return createSinglePaneLayout(mainSessionTabId);
  }

  const opened = openToolTab(
    layout,
    mainSessionTabId,
    defaultSideTabId,
    viewport,
  );
  if (opened.type === 'split') {
    return {
      ...opened,
      ratio: splitRatio,
    };
  }
  return opened;
}

/**
 * 打开或聚焦指定工具/旁问标签；若从单格首次拆出双栏，默认套用 `57% / 43%` 主次比例。
 */
export function openOrFocusWorkbenchTab(params: {
  layout: LayoutNode;
  mainSessionTabId: string;
  targetTabId: string;
  viewport?: ViewportSize;
  splitRatio?: number;
}): LayoutNode {
  const {
    layout,
    mainSessionTabId,
    targetTabId,
    viewport,
    splitRatio = DEFAULT_SESSION_SPLIT_RATIO,
  } = params;
  const wasSingle = isSingleSessionOnly(layout);
  const next = openToolTab(layout, mainSessionTabId, targetTabId, viewport);
  if (wasSingle && next.type === 'split') {
    return {
      ...next,
      ratio: splitRatio,
    };
  }
  return next;
}

/** 检查指定旁问标签当前是否已打开在布局树中（用于高亮 Composer `?` 钮）。 */
export function isWorkbenchTabOpen(
  layout: LayoutNode,
  tabId: string | undefined,
): boolean {
  if (!tabId) return false;
  return findGroupByTab(layout, tabId) !== null;
}

/** 仅关闭非受保护标签的安全封装（透传 `workbench-layout.closeTab`）。 */
export function closeWorkbenchSideTab(
  layout: LayoutNode,
  tabId: string,
  protectedSessionTabId: string,
): LayoutNode {
  return closeTab(layout, tabId, protectedSessionTabId);
}
