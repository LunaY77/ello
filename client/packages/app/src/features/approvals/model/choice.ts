import {
  approvalStatusOf,
  approvalStatusText,
  type ApprovalStatus,
} from './status';

import type { InboxItem } from '@/lib/api';
import type { Locale } from '@/lib/i18n';

/**
 * `choice` 决策项的四态互斥语义：
 * - `pending`: 等待人类作答
 * - `answered`: 存在真实人类答复
 * - `superseded`: 已被更新提问覆盖取代（如 `state === 'ignored'` 或携带 `superseded_by`）
 * - `voided`: 因工作项强关/撤回/过期而作废
 */
export type ChoiceSemanticState =
  'pending' | 'answered' | 'superseded' | 'voided';

/**
 * 严格区分 `choice` 决策项的 4 种互斥终态，彻底根除把 `ignored`/`voided` 误标为 `✓ 已答复` 的矛盾展示。
 */
export function resolveChoiceSemanticState(
  approval: Pick<InboxItem, 'state' | 'outcome' | 'payload' | 'resolution'>,
  status?: ApprovalStatus,
): ChoiceSemanticState {
  const effectiveStatus = status ?? approvalStatusOf(approval);
  if (effectiveStatus === 'pending') return 'pending';

  const payload =
    typeof approval.payload === 'object'
      ? (approval.payload as Record<string, unknown>)
      : {};
  const res =
    approval.resolution && typeof approval.resolution === 'object'
      ? (approval.resolution as Record<string, unknown>)
      : null;

  const rawOutcome =
    typeof approval.outcome === 'string' ? approval.outcome.toLowerCase() : '';
  const resReason =
    typeof res?.reason === 'string' ? res.reason.toLowerCase() : '';
  const resStatus =
    typeof res?.status === 'string' ? res.status.toLowerCase() : '';
  const payloadState =
    typeof payload.state === 'string' ? payload.state.toLowerCase() : '';

  if (
    effectiveStatus === 'expired' ||
    effectiveStatus === 'cancelled' ||
    rawOutcome === 'voided' ||
    res?.voided === true ||
    resReason === 'voided' ||
    resStatus === 'voided' ||
    resStatus === 'cancelled' ||
    payloadState === 'voided' ||
    payloadState === 'cancelled'
  ) {
    return 'voided';
  }

  const supersededBy =
    (typeof payload.superseded_by === 'string' &&
      payload.superseded_by.trim()) ||
    (typeof res?.superseded_by === 'string' && res.superseded_by.trim()) ||
    '';
  if (
    effectiveStatus === 'superseded' ||
    effectiveStatus === 'ignored' ||
    Boolean(supersededBy) ||
    rawOutcome === 'superseded' ||
    resReason === 'superseded' ||
    resReason.startsWith('superseded') ||
    resStatus === 'superseded' ||
    payloadState === 'superseded'
  ) {
    return 'superseded';
  }

  return 'answered';
}

/** `choice` 类型决策卡中的单个可选项。 */
export interface InlineChoiceOption {
  id: string;
  label: string;
  description?: string | null;
  recommended: boolean;
}

const INBOX_ID_PREFIX_RE = /^inb[_-]/i;

/**
 * 严格提取 `payload.work_item_id` 或 `payload.item_id` 中绑定的真实工作项 ID：
 * 绝不回退为 `approval.id`（`inb_...` / `inb-...`），确保所有 `Needs you` 100% 路由至 `ItemDetailView`。
 */
export function extractLinkedWorkItemId(
  payload: Record<string, unknown>,
): string | null {
  for (const key of ['work_item_id', 'item_id'] as const) {
    const raw = typeof payload[key] === 'string' ? payload[key].trim() : '';
    if (raw && !INBOX_ID_PREFIX_RE.test(raw)) {
      return raw;
    }
  }
  return null;
}

/** 从 `choice` 决策卡 `payload.options` 解析强类型可选项列表（兼容字符串简写与完整对象）。 */
export function parseChoiceOptions(
  payload: Record<string, unknown>,
): InlineChoiceOption[] {
  const raw = payload.options;
  if (!Array.isArray(raw)) return [];
  const options: InlineChoiceOption[] = [];
  const seen = new Set<string>();
  for (const entry of raw) {
    if (typeof entry === 'string') {
      const trimmed = entry.trim();
      if (!trimmed || seen.has(trimmed)) continue;
      seen.add(trimmed);
      options.push({
        id: trimmed,
        label: trimmed,
        description: null,
        recommended: false,
      });
      continue;
    }
    if (typeof entry !== 'object' || entry === null) continue;
    const obj = entry as Record<string, unknown>;
    const id = typeof obj.id === 'string' ? obj.id.trim() : '';
    const label = typeof obj.label === 'string' ? obj.label.trim() : '';
    const resolvedId = id || label;
    const resolvedLabel = label || id;
    if (!resolvedId || seen.has(resolvedId)) continue;
    seen.add(resolvedId);
    options.push({
      id: resolvedId,
      label: resolvedLabel,
      description:
        typeof obj.description === 'string' && obj.description.trim()
          ? obj.description.trim()
          : null,
      recommended: Boolean(obj.recommended),
    });
  }
  return options;
}

/** 返回该 `choice` 决策卡是否允许多选。 */
export function isChoiceMultiSelect(payload: Record<string, unknown>): boolean {
  return payload.multi_select === true;
}

/** 返回该 `choice` 决策卡是否允许附带自定义说明（缺省允许，与后端校验保持一致）。 */
export function isChoiceNoteAllowed(payload: Record<string, unknown>): boolean {
  return payload.allow_note !== false;
}

/** 将已选选项 ID 列表与可选备注格式化为用户可读答复摘要（按语言选择连接分隔符）。 */
export function formatSelectedChoiceSummary(
  selectedOptionIds: readonly string[],
  options: readonly InlineChoiceOption[],
  note?: string | null,
  locale: Locale = 'zh-CN',
): string | null {
  const labelById = new Map(options.map((opt) => [opt.id, opt.label]));
  const labels = selectedOptionIds
    .map((optId) => optId.trim())
    .filter(Boolean)
    .map((optId) => labelById.get(optId) ?? optId);
  const sep = locale === 'en' ? ', ' : '、';
  const trimmedNote = typeof note === 'string' ? note.trim() : '';
  if (labels.length > 0 && trimmedNote) {
    return `${labels.join(sep)} · ${trimmedNote}`;
  }
  if (labels.length > 0) {
    return labels.join(sep);
  }
  return trimmedNote || null;
}

/** `choice` 决策项已答复态拆分结构：主选答复文案与可选补充说明。 */
export interface ResolvedChoiceDetail {
  answer: string;
  note: string | null;
}

/**
 * 提取 `choice` 决策项完整主标题：
 * 优先使用未截断的 `payload.question`，其次回退至 `approval.title` 与 `approval.summary`。
 */
export function extractChoiceQuestionTitle(
  approval: Pick<InboxItem, 'title' | 'summary' | 'payload'>,
  fallback = '',
): string {
  const payload = approval.payload as Record<string, unknown>;
  const payloadQuestion =
    typeof payload.question === 'string' ? payload.question.trim() : '';
  return (
    payloadQuestion ||
    approval.title.trim() ||
    approval.summary.trim() ||
    fallback
  );
}

/** 提取 `choice` 决策项的背景补充上下文（仅在非空且不与主标题重复时返回）。 */
export function extractChoiceContext(
  approval: Pick<InboxItem, 'title' | 'summary' | 'payload'>,
  questionTitle: string,
): string | null {
  const payload = approval.payload as Record<string, unknown>;
  const trimmedTitle = questionTitle.trim();
  const explicitContext =
    typeof payload.context === 'string' ? payload.context.trim() : '';
  if (explicitContext) {
    return explicitContext === trimmedTitle ? null : explicitContext;
  }
  const rawSummary =
    typeof approval.summary === 'string' ? approval.summary.trim() : '';
  if (!rawSummary) {
    return null;
  }
  const normalizedTitle = approval.title.trim();
  if (rawSummary === trimmedTitle || rawSummary === normalizedTitle) {
    return null;
  }
  // 避免超长问题被截断后同时作为 summary 重复出现在上下文区域
  const summaryBase = rawSummary.replace(/(?:\.\.\.|…)+$/, '').trim();
  if (summaryBase.length >= 20 && trimmedTitle.startsWith(summaryBase)) {
    return null;
  }
  return rawSummary;
}

/** 从已决 `choice` 类型 `InboxItem` 中拆分提取所选答案与独立补充说明（被取代/作废项返回 `null`）。 */
export function extractResolvedChoiceDetail(
  approval: InboxItem,
  status: ApprovalStatus,
  locale: Locale = 'zh-CN',
): ResolvedChoiceDetail | null {
  if (resolveChoiceSemanticState(approval, status) !== 'answered') return null;
  const payload = approval.payload as Record<string, unknown>;
  const options = parseChoiceOptions(payload);
  const res = approval.resolution as Record<string, unknown> | null;
  if (res) {
    const rawNote =
      typeof res.note === 'string' && res.note.trim() ? res.note.trim() : null;
    if (Array.isArray(res.selected_option_ids)) {
      const ids = res.selected_option_ids.filter(
        (v): v is string => typeof v === 'string' && v.trim().length > 0,
      );
      const labelOnly = formatSelectedChoiceSummary(ids, options, null, locale);
      if (labelOnly) {
        const dedupedNote =
          rawNote && rawNote.trim() !== labelOnly.trim() ? rawNote : null;
        return { answer: labelOnly, note: dedupedNote };
      }
      if (rawNote) {
        return { answer: rawNote, note: null };
      }
    }
    for (const key of [
      'selected_label',
      'option_label',
      'answer',
      'selected_option_id',
      'note',
      'decision',
    ]) {
      const value = res[key];
      if (typeof value === 'string' && value.trim()) {
        const trimmed = value.trim();
        const answer =
          key === 'selected_option_id'
            ? (options.find((opt) => opt.id === trimmed)?.label ?? trimmed)
            : trimmed;
        const dedupedNote =
          key === 'note' || !rawNote || rawNote.trim() === answer.trim()
            ? null
            : rawNote;
        return {
          answer,
          note: dedupedNote,
        };
      }
    }
  }
  return { answer: approvalStatusText(status, locale), note: null };
}

/** 从已决 `choice` 类型 `InboxItem` 中提取人类可读的答复文案。 */
export function formatChoiceAnswerLabel(
  approval: InboxItem,
  status: ApprovalStatus,
  locale: Locale = 'zh-CN',
): string | null {
  const detail = extractResolvedChoiceDetail(approval, status, locale);
  if (!detail) return null;
  return detail.note ? `${detail.answer} · ${detail.note}` : detail.answer;
}
