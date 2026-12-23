/**
 * `Redesign/10-SessionWorkspace` 纯业务逻辑与数据归一化辅助模块（零 React / DOM 依赖，可由 Node 环境单测直接验证）。
 *
 * 覆盖核心不变量：
 * 1. `[work_item_ask_answered]` / `[work_item_comment]` 等底层系统唤醒报文绝不作为用户气泡渲染，
 *    统一归一化为无框单行回执条目（`work_item_answer_receipt`）；
 * 2. 方案 A 决策提交后，原位收敛为 `answered` 回执并同步扣减 `SessionTasksBar` 中对应 `needs_you` 任务计数；
 * 3. 同会话存在任一 `pending` 命令授权卡时自动停用 `InSessionDecisionCard` 的 `1–9` 速选快捷键；
 * 4. 所有具体 Bot 名称强制剥离前导 `@` 符号；
 * 5. 单栏与双栏分屏切换完全经由 `@/store/workbench-layout` 纯函数引擎驱动。
 */

import type {
  CommandApprovalStatus,
  SessionTimelineItem,
} from './session-workspace-types';

import {
  formatSelectedOptionLabels,
  type DecisionOption,
  type DecisionSubmitPayload,
  type SessionTaskEntry,
} from '@/features/approvals';
import type { FollowUpDeliveryMode, QueuedComposerItem } from '@/lib/composer';
import { pickText, type Locale, type LocalizedText } from '@/lib/i18n';
import {
  closeTab,
  createSinglePaneLayout,
  findGroupByTab,
  isSingleSessionOnly,
  openToolTab,
  type LayoutNode,
  type ViewportSize,
} from '@/store/workbench-layout';

/** 匹配后端工作项唤醒协议报文前缀（绝不能作为普通用户消息气泡渲染）。 */
const WORK_ITEM_PROTOCOL_TAG_RE =
  /^\s*\[(work_item_ask_answered|work_item_comment)\b([^\]]*)\]\s*([\s\S]*)$/i;

/** 提取协议头中的 `question="..."` 或 `item=...` 键值。 */
const PROTOCOL_ATTR_RE = /(\w+)=(?:"([^"]*)"|'([^']*)'|([^\s\]]+))/g;

/** 默认双栏分屏主会话占比（对齐设计稿 10B 的 57% / 43% 黄金比例）。 */
export const DEFAULT_SESSION_SPLIT_RATIO = 0.57;

/** 清洗 Bot 显示名：强制去除首尾空白及任意前导 `@` 符号（Owner 永久红线）。 */
export function formatPureBotName(rawName: string): string {
  return rawName.trim().replace(/^@+/, '');
}

/**
 * 判断原始用户消息文本是否为底层工作项协议报文（如 `[work_item_ask_answered]`）。
 */
export function isRawWorkItemProtocolText(text: string): boolean {
  return WORK_ITEM_PROTOCOL_TAG_RE.test(text);
}

/**
 * 将包含 `[work_item_ask_answered]` 的原始协议文本解析为干净单行回执元数据；
 * 若不是协议文本则返回 `null`。
 */
export function parseRawWorkItemProtocolText(text: string): {
  tag: 'work_item_ask_answered' | 'work_item_comment';
  workItemId: string | null;
  question: string;
  answerSummary: string | null;
} | null {
  const match = WORK_ITEM_PROTOCOL_TAG_RE.exec(text);
  if (!match) return null;

  const rawTag = (match[1] ?? '').toLowerCase();
  const attrSegment = match[2] ?? '';
  const body = (match[3] ?? '').trim();

  const attrs = new Map<string, string>();
  PROTOCOL_ATTR_RE.lastIndex = 0;
  let attrMatch = PROTOCOL_ATTR_RE.exec(attrSegment);
  while (attrMatch) {
    const key = attrMatch[1]?.toLowerCase();
    const val = attrMatch[2] ?? attrMatch[3] ?? attrMatch[4] ?? '';
    if (key) {
      attrs.set(key, val);
    }
    attrMatch = PROTOCOL_ATTR_RE.exec(attrSegment);
  }

  const workItemId = attrs.get('item') ?? attrs.get('work_item_id') ?? null;
  const questionFromAttr = attrs.get('question')?.trim();
  const answerFromAttr = attrs.get('answer')?.trim();

  // 解析正文中的 `Question -> Answer` 或首行回退
  let question = questionFromAttr ?? '';
  let answerSummary: string | null = answerFromAttr ?? null;

  if (!question && body) {
    const arrowParts = body.split(/\s*(?:→|->)\s*/);
    if (arrowParts.length >= 2) {
      question = (arrowParts[0] ?? '').trim();
      answerSummary = answerSummary ?? arrowParts.slice(1).join(' → ').trim();
    } else {
      question = body.replace(/\s+/g, ' ').trim();
    }
  }

  return {
    tag:
      rawTag === 'work_item_comment'
        ? 'work_item_comment'
        : 'work_item_ask_answered',
    workItemId,
    question: question || 'Work item decision',
    answerSummary,
  };
}

/**
 * 归一化对话时间线条目：
 * - 若有历史 `user_message` 意外包含 `[work_item_ask_answered]` 原文，自动转换为无框单行回执
 *   `work_item_answer_receipt`，确保底层协议标签永不泄露为普通用户气泡；
 * - 其余条目原样保留引用顺序。
 */
export function normalizeTimelineItems(
  items: readonly SessionTimelineItem[],
  locale: Locale,
): SessionTimelineItem[] {
  return items.map((item) => {
    if (item.kind !== 'user_message') return item;
    const rawText = pickText(locale, item.content);
    const parsed = parseRawWorkItemProtocolText(rawText);
    if (!parsed) return item;
    return {
      kind: 'work_item_answer_receipt',
      id: item.id,
      workItemId: parsed.workItemId,
      question: parsed.question,
      answerSummary: parsed.answerSummary,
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
 * - `mode === 'note'`：保持 `pending` 与任务 `needs_you` 不变，仅追加一条安静补充记录；
 * - `mode === 'decide'`：将对应决策卡原位收敛为 `state: 'answered'`，同时将关联 `SessionTasksBar`
 *   任务状态由 `needs_you` 降为 `in_progress`（即时扣减待决任务计数）。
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
  let linkedTaskId: string | null = null;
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

    linkedTaskId = item.taskId ?? null;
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

  const nextTasks = tasks.map((task) => {
    if (
      linkedTaskId &&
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
