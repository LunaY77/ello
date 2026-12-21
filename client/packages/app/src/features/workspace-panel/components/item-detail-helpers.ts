import { pureBotName } from './items-helpers';

import {
  createIdempotencyKey,
  type ApiClient,
  type SwarmTask,
  type WorkItemComment,
  type WorkItemLink,
  type WorkItemStatus,
  type WorkItemView,
} from '@/lib/api';

export interface WorkItemAttachmentPayload {
  item_id: string;
  filename: string;
  uri: string;
  content_type: string;
  size_bytes: number;
  data_base64?: string | null;
}

export interface PendingAttachmentItem {
  uri: string;
  filename: string;
  contentType: string;
  sizeBytes: number;
  /** 图片类待发附件的本地预览地址（`URL.createObjectURL` 或 `data:` URL），用于 56×56 缩略图与灯箱放大。 */
  previewUrl?: string;
}

const IMAGE_MIME_PREFIX = 'image/';

/** 判断待发附件是否为可预览图片（仅允许光栅安全格式或 `image/*` 预览）。 */
export function isPreviewableImageAttachment(
  att: Pick<PendingAttachmentItem, 'contentType' | 'filename'>,
): boolean {
  const ct = att.contentType.split(';')[0]?.trim().toLowerCase() ?? '';
  if (ct === 'image/svg+xml') return false;
  if (ct.startsWith(IMAGE_MIME_PREFIX)) return true;
  return /\.(?:png|jpe?g|gif|webp|avif)$/i.test(att.filename);
}

/** 将字节数格式化为紧凑人类可读体积（如 `42 KB`、`1.4 MB`）。 */
export function formatAttachmentBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return '0 B';
  if (bytes < 1024) return `${String(Math.round(bytes))} B`;
  const kb = bytes / 1024;
  if (kb < 1024)
    return `${kb >= 10 ? String(Math.round(kb)) : kb.toFixed(1)} KB`;
  const mb = kb / 1024;
  return `${mb >= 10 ? String(Math.round(mb)) : mb.toFixed(1)} MB`;
}

/** 释放单条待发附件持有的 `blob:` 预览 URL（非 blob 地址静默跳过）。 */
export function revokePendingAttachmentPreview(
  previewUrl: string | undefined,
): void {
  if (
    previewUrl &&
    previewUrl.startsWith('blob:') &&
    typeof URL !== 'undefined' &&
    typeof URL.revokeObjectURL === 'function'
  ) {
    URL.revokeObjectURL(previewUrl);
  }
}

export function readFileAsBase64(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => {
      const res = typeof reader.result === 'string' ? reader.result : '';
      const commaIdx = res.indexOf(',');
      resolve(commaIdx >= 0 ? res.slice(commaIdx + 1) : res);
    };
    reader.onerror = () => {
      reject(reader.error ?? new Error('Failed to read file'));
    };
    reader.readAsDataURL(file);
  });
}

export async function uploadAttachmentFiles(
  api: Pick<ApiClient, 'requestJson'>,
  itemId: string,
  files: readonly File[],
): Promise<PendingAttachmentItem[]> {
  const uploaded: PendingAttachmentItem[] = [];
  for (const file of files) {
    const dataBase64 = await readFileAsBase64(file);
    const contentType = file.type || 'application/octet-stream';
    const filename = file.name || 'attachment.bin';
    const res = await api.requestJson<WorkItemAttachmentPayload>(
      'POST',
      `/v1/items/${encodeURIComponent(itemId)}/attachments`,
      {
        body: {
          filename,
          content_type: contentType,
          data_base64: dataBase64,
        },
        headers: { 'Idempotency-Key': createIdempotencyKey() },
      },
    );
    let previewUrl: string | undefined;
    const finalContentType = res.content_type || contentType;
    if (
      isPreviewableImageAttachment({
        contentType: finalContentType,
        filename: res.filename || filename,
      })
    ) {
      if (
        typeof URL !== 'undefined' &&
        typeof URL.createObjectURL === 'function'
      ) {
        previewUrl = URL.createObjectURL(file);
      } else if (dataBase64) {
        previewUrl = `data:${finalContentType};base64,${dataBase64}`;
      }
    }
    uploaded.push({
      uri: res.uri,
      filename: res.filename,
      contentType: finalContentType,
      sizeBytes: res.size_bytes,
      ...(previewUrl ? { previewUrl } : {}),
    });
  }
  return uploaded;
}

export type AskCardState = 'open' | 'answered' | 'superseded' | 'voided';

export interface AskOptionItem {
  id: string;
  label: string;
  description?: string | null;
  recommended?: boolean;
}

export interface ParsedAskPayload {
  commentId: string;
  inboxItemId?: string;
  question: string;
  options: AskOptionItem[];
  recommended?: string | null;
  multiSelect: boolean;
  state: AskCardState;
  answered: boolean;
  quoteCommentId?: string;
  quoteSummary?: string;
}

export interface ParsedCommentAttachment {
  ask?: ParsedAskPayload;
  replyToCommentId?: string;
  replyToLabel?: string;
}

function normalizeAskState(
  rawState: unknown,
  legacyAnswered?: boolean,
): AskCardState {
  if (
    rawState === 'open' ||
    rawState === 'answered' ||
    rawState === 'superseded' ||
    rawState === 'voided'
  ) {
    return rawState;
  }
  return legacyAnswered ? 'answered' : 'open';
}

function normalizeAskOptions(rawOptions: unknown): AskOptionItem[] {
  if (!Array.isArray(rawOptions)) return [];
  const list: readonly unknown[] = rawOptions;
  const options: AskOptionItem[] = [];
  for (let i = 0; i < list.length; i += 1) {
    const entry = list[i];
    const fallbackId = `opt_${String(i + 1)}`;
    if (typeof entry === 'string' && entry.trim()) {
      options.push({ id: fallbackId, label: entry.trim() });
    } else if (entry && typeof entry === 'object') {
      const optObj = entry as Record<string, unknown>;
      if (typeof optObj.label === 'string' && optObj.label.trim()) {
        const id =
          typeof optObj.id === 'string' && optObj.id.trim()
            ? optObj.id.trim()
            : fallbackId;
        const description =
          typeof optObj.description === 'string' && optObj.description.trim()
            ? optObj.description.trim()
            : null;
        options.push({
          id,
          label: optObj.label.trim(),
          description,
          recommended: Boolean(optObj.recommended),
        });
      }
    }
  }
  return options;
}

/**
 * 解析 `WorkItemComment.attachments_json` 中的可选结构化元信息（兼容测试夹具与历史记录）。
 * 解析失败或无结构化字段时安全返回 `null`，不抛出异常。
 */
export function parseCommentAttachment(
  raw: string | undefined,
  fallbackCommentId = '',
): ParsedCommentAttachment | null {
  if (!raw || !raw.trim()) return null;
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return null;
    }
    const obj = parsed as Record<string, unknown>;
    const result: ParsedCommentAttachment = {};

    if (obj.ask && typeof obj.ask === 'object') {
      const askObj = obj.ask as Record<string, unknown>;
      const question =
        typeof askObj.question === 'string' ? askObj.question.trim() : '';
      const options = normalizeAskOptions(askObj.options);
      if (question || options.length > 0) {
        const state = normalizeAskState(askObj.state, Boolean(askObj.answered));
        result.ask = {
          commentId:
            typeof askObj.comment_id === 'string' && askObj.comment_id.trim()
              ? askObj.comment_id.trim()
              : fallbackCommentId,
          inboxItemId:
            typeof askObj.inbox_item_id === 'string' &&
            askObj.inbox_item_id.trim()
              ? askObj.inbox_item_id.trim()
              : undefined,
          question,
          options,
          recommended:
            typeof askObj.recommended === 'string' && askObj.recommended.trim()
              ? askObj.recommended.trim()
              : null,
          multiSelect: Boolean(askObj.multi_select),
          state,
          answered: state === 'answered',
        };
      }
    }

    if (typeof obj.reply_to_comment_id === 'string') {
      result.replyToCommentId = obj.reply_to_comment_id;
    }
    if (typeof obj.reply_to_label === 'string') {
      result.replyToLabel = obj.reply_to_label;
    }

    return result.ask || result.replyToCommentId || result.replyToLabel
      ? result
      : null;
  } catch {
    return null;
  }
}

/**
 * 提取时间线评论上的结构化提问负载：
 * 优先消费原生 `comment.ask`（`kind === 'ask'`），并兼容 `attachments_json` 夹具回退。
 */
export function extractCommentAsk(
  comment: WorkItemComment,
  answeredIds: ReadonlySet<string>,
): ParsedAskPayload | null {
  if (comment.ask) {
    const rawAsk = comment.ask;
    const baseState = normalizeAskState(rawAsk.state);
    const effectiveState: AskCardState = answeredIds.has(comment.id)
      ? 'answered'
      : baseState;
    return {
      commentId: rawAsk.comment_id || comment.id,
      inboxItemId: rawAsk.inbox_item_id || undefined,
      question: rawAsk.question.trim(),
      options: normalizeAskOptions(rawAsk.options),
      recommended: rawAsk.recommended ?? null,
      multiSelect: rawAsk.multi_select,
      state: effectiveState,
      answered: effectiveState === 'answered',
    };
  }
  const legacy = parseCommentAttachment(comment.attachments_json, comment.id);
  if (!legacy?.ask) return null;
  if (answeredIds.has(comment.id) && legacy.ask.state === 'open') {
    return {
      ...legacy.ask,
      state: 'answered',
      answered: true,
    };
  }
  return legacy.ask;
}

/**
 * 提取答复评论关联的原提问引用（`reply_to_comment_id` + `reply_to_question`），
 * 支持一键点击滚动高亮对应提问卡。
 */
export function extractCommentReplyQuote(comment: WorkItemComment): {
  replyToCommentId: string;
  replyToLabel: string;
} | null {
  if (comment.reply_to_comment_id) {
    return {
      replyToCommentId: comment.reply_to_comment_id,
      replyToLabel: comment.reply_to_question?.trim() ?? '',
    };
  }
  const legacy = parseCommentAttachment(comment.attachments_json, comment.id);
  if (legacy?.replyToCommentId) {
    return {
      replyToCommentId: legacy.replyToCommentId,
      replyToLabel: legacy.replyToLabel ?? '',
    };
  }
  return null;
}

export interface OpenAskTarget {
  commentId: string;
  ask: ParsedAskPayload;
  comment: WorkItemComment | null;
}

/** `ItemDetailView` 动态流连续旧提问或连续系统动态聚合后的渲染条目。 */
export type ActivityTimelineEntry =
  | {
      kind: 'comment';
      comment: WorkItemComment;
      ask: ParsedAskPayload | null;
    }
  | {
      kind: 'superseded-ask-run';
      id: string;
      items: readonly {
        comment: WorkItemComment;
        ask: ParsedAskPayload;
      }[];
      hasVoided: boolean;
      latestCreatedAt: string;
    }
  | {
      kind: 'system-event-run';
      id: string;
      items: readonly WorkItemComment[];
      latestCreatedAt: string;
    };

/** 连续纯系统动态超过此阈值时自动折叠早期项，始终保留最新 2 条直显。 */
export const SYSTEM_EVENT_FOLD_THRESHOLD = 4;
export const SYSTEM_EVENT_VISIBLE_TAIL_COUNT = 2;

export type SystemEventTone =
  'positive' | 'warning' | 'danger' | 'accent' | 'neutral';

const ZH_STATUS_TO_EN: Readonly<Record<string, string>> = {
  已规划: 'Planned',
  进行中: 'In progress',
  等待中: 'Waiting',
  待你处理: 'Needs you',
  已完成: 'Done',
  已取消: 'Cancelled',
};

const ZH_LINK_KIND_TO_EN: Readonly<Record<string, string>> = {
  PR: 'PR',
  Issue: 'Issue',
  会话: 'session',
  子任务: 'subtask',
  子任务派发: 'dispatch',
  浏览器标签: 'browser tab',
  链接: 'link',
  资源: 'resource',
};

const ZH_WATCH_SUMMARY_TO_EN: Readonly<Record<string, string>> = {
  'CI 检查已通过': 'CI checks passed',
  'CI 检查失败': 'CI checks failed',
  'CI 检查已完成': 'CI checks finished',
  'PR 已合并': 'PR merged',
  'PR 已关闭': 'PR closed',
  'PR 出现合并冲突': 'PR has merge conflicts',
  收到评审通过: 'Review approved',
  收到评审修改意见: 'Changes requested in review',
  收到新评审: 'New review submitted',
  收到新评审评论: 'New review comment',
  收到新评论: 'New comment',
  到达等待截止时间: 'Watch deadline reached',
  监听事件已触发: 'Watch event triggered',
};

/**
 * 将工作项系统动态文案统一本地化，消除中英文串台：
 * - 中文模式下将历史英文系统动态（重开、问答恢复、取消提问、强制关闭）映射为自然中文；
 * - 英文模式下将后端中文生命周期动态映射为自然英文，并保留未知自定义文案原样输出。
 */
export function localizeSystemCommentBody(
  rawBody: string,
  lang: 'zh' | 'en',
): string {
  const body = rawBody.trim();
  if (!body) return '';

  const askCancelEnMatch = /^Ask cancelled(?:\s*\(([^)]*)\))?\.?$/i.exec(body);
  const forceCloseEnMatch =
    /^Force-closed work item\s*\(gate override\):\s*(.+)$/i.exec(body);

  if (lang === 'zh') {
    if (/^Reopened work item to In progress\.?$/i.test(body)) {
      return '已重新开启为进行中';
    }
    if (/^Answered question;\s*moved back to In progress\.?$/i.test(body)) {
      return '已回答提问，恢复为进行中';
    }
    if (/^Dismissed question;\s*moved back to In progress\.?$/i.test(body)) {
      return '已忽略提问，恢复为进行中';
    }
    if (askCancelEnMatch) {
      const reason = askCancelEnMatch[1]?.trim() ?? '';
      return !reason || reason === 'cancelled_by_bot'
        ? '提问已取消'
        : `提问已取消：${reason}`;
    }
    if (forceCloseEnMatch?.[1]) {
      return `状态变更为 已完成（强制覆盖门禁）：${forceCloseEnMatch[1].trim()}`;
    }
    return body;
  }

  // English localization path for canonical Chinese backend system events
  if (askCancelEnMatch) {
    const reason = askCancelEnMatch[1]?.trim() ?? '';
    return !reason || reason === 'cancelled_by_bot'
      ? 'Question cancelled'
      : `Question cancelled: ${reason}`;
  }
  if (forceCloseEnMatch?.[1]) {
    return `Status changed to Done (gate override): ${forceCloseEnMatch[1].trim()}`;
  }
  if (body === '已重新开启为进行中') {
    return 'Reopened work item to In progress';
  }
  if (body === '已回答提问，恢复为进行中') {
    return 'Answered question; moved back to In progress';
  }
  if (body === '已忽略提问，恢复为进行中') {
    return 'Dismissed question; moved back to In progress';
  }
  if (body === '提问已取消') {
    return 'Question cancelled';
  }
  const askCancelZhMatch = /^提问已取消：(.+)$/.exec(body);
  if (askCancelZhMatch?.[1]) {
    return `Question cancelled: ${askCancelZhMatch[1].trim()}`;
  }
  if (body === '主会话已重置，原提问已作废') {
    return 'Home session reset; pending question voided';
  }
  const forceCloseZhMatch = /^状态变更为 已完成（强制覆盖门禁）：(.+)$/.exec(
    body,
  );
  if (forceCloseZhMatch?.[1]) {
    return `Status changed to Done (gate override): ${forceCloseZhMatch[1].trim()}`;
  }
  const statusFromToMatch = /^状态由 (.+?) 变更为 (.+)$/.exec(body);
  if (statusFromToMatch?.[1] && statusFromToMatch[2]) {
    const fromEn =
      ZH_STATUS_TO_EN[statusFromToMatch[1]] ?? statusFromToMatch[1];
    const toEn = ZH_STATUS_TO_EN[statusFromToMatch[2]] ?? statusFromToMatch[2];
    return `Status changed from ${fromEn} to ${toEn}`;
  }
  const statusToMatch =
    /^状态变更为 (已规划|进行中|等待中|待你处理|已完成|已取消)(?:：(.+))?$/.exec(
      body,
    );
  if (statusToMatch?.[1]) {
    const toEn = ZH_STATUS_TO_EN[statusToMatch[1]] ?? statusToMatch[1];
    const detail = statusToMatch[2]?.trim();
    return detail
      ? `Status changed to ${toEn}: ${detail}`
      : `Status changed to ${toEn}`;
  }
  const ownerChangeMatch = /^负责人由 (.+?) 变更为 (.+)$/.exec(body);
  if (ownerChangeMatch?.[1] && ownerChangeMatch[2]) {
    return `Owner changed from ${ownerChangeMatch[1]} to ${ownerChangeMatch[2]}`;
  }
  const shareAddMatch = /^已共享给 (.+?)（(只读|可写)）$/.exec(body);
  if (shareAddMatch?.[1] && shareAddMatch[2]) {
    const level = shareAddMatch[2] === '可写' ? 'write' : 'read';
    return `Shared with ${shareAddMatch[1]} (${level})`;
  }
  const shareRemoveMatch = /^已取消对 (.+?) 的共享$/.exec(body);
  if (shareRemoveMatch?.[1]) {
    return `Revoked share from ${shareRemoveMatch[1]}`;
  }
  const linkAddMatch = /^已关联 (.+?)：(.+)$/.exec(body);
  if (linkAddMatch?.[1] && linkAddMatch[2]) {
    const kindEn = ZH_LINK_KIND_TO_EN[linkAddMatch[1]] ?? linkAddMatch[1];
    return `Linked ${kindEn}: ${linkAddMatch[2]}`;
  }
  const linkRemoveMatch = /^已移除关联：(.+)$/.exec(body);
  if (linkRemoveMatch?.[1]) {
    return `Removed link: ${linkRemoveMatch[1]}`;
  }
  const swarmSpawnMatch = /^已派发子任务给 (.+?)：(.+)$/.exec(body);
  if (swarmSpawnMatch?.[1] && swarmSpawnMatch[2]) {
    return `Dispatched subtask to ${swarmSpawnMatch[1]}: ${swarmSpawnMatch[2]}`;
  }
  const swarmSettledMatch = /^子任务(已完成|失败|已取消)（(.+?)）：(.+)$/.exec(
    body,
  );
  if (swarmSettledMatch?.[1] && swarmSettledMatch[2] && swarmSettledMatch[3]) {
    const outcomeEn =
      swarmSettledMatch[1] === '已完成'
        ? 'completed'
        : swarmSettledMatch[1] === '失败'
          ? 'failed'
          : 'cancelled';
    return `Subtask ${outcomeEn} (${swarmSettledMatch[2]}): ${swarmSettledMatch[3]}`;
  }
  const watchStartMatch = /^开始监听 PR (.+)$/.exec(body);
  if (watchStartMatch?.[1]) {
    return `Watching PR ${watchStartMatch[1]}`;
  }
  const watchCancelMatch = /^已取消监听 PR (.+)$/.exec(body);
  if (watchCancelMatch?.[1]) {
    return `Cancelled PR watch ${watchCancelMatch[1]}`;
  }
  const watchTriggerMatch = /^PR 监听触发（(.+?)）：(.+)$/.exec(body);
  if (watchTriggerMatch?.[1] && watchTriggerMatch[2]) {
    const detail = watchTriggerMatch[2].trim();
    const mapped = ZH_WATCH_SUMMARY_TO_EN[detail] ?? detail;
    return `PR watch triggered (${watchTriggerMatch[1]}): ${mapped}`;
  }
  return body;
}

/** 根据系统动态正文推断左侧 6px 语义时间线圆点色调。 */
export function classifySystemEventTone(rawBody: string): SystemEventTone {
  const body = rawBody.trim();
  const lower = body.toLowerCase();
  if (
    body.includes('已完成') ||
    body.includes('CI 检查已通过') ||
    body.includes('PR 已合并') ||
    body.includes('评审通过') ||
    body.includes('已回答提问') ||
    lower.includes('answered question') ||
    lower.includes('ci checks passed') ||
    lower.includes('pr merged')
  ) {
    return 'positive';
  }
  if (
    body.includes('失败') ||
    body.includes('已取消') ||
    body.includes('已关闭') ||
    body.includes('合并冲突') ||
    body.includes('已作废') ||
    lower.includes('failed') ||
    lower.includes('cancelled') ||
    lower.includes('conflict')
  ) {
    return 'danger';
  }
  if (
    body.includes('等待中') ||
    body.includes('截止时间') ||
    body.includes('已忽略') ||
    body.includes('修改意见') ||
    lower.includes('waiting') ||
    lower.includes('dismissed') ||
    lower.includes('deadline')
  ) {
    return 'warning';
  }
  if (
    body.includes('开始监听') ||
    body.includes('监听触发') ||
    body.includes('已派发子任务') ||
    body.includes('重新开启') ||
    body.includes('变更为 进行中') ||
    lower.includes('reopened') ||
    lower.includes('dispatched subtask') ||
    lower.includes('watching pr')
  ) {
    return 'accent';
  }
  return 'neutral';
}

/**
 * 将 `ItemDetailView` 动态流中的连续低噪条目归并整理：
 * - 连续 `superseded` / `voided` 旧提问归并为 `superseded-ask-run`；
 * - 连续 `> 4` 条纯 `system` 系统动态自动将较早项归并为 `system-event-run` 折叠组，
 *   始终保留最新 2 条直接展示，确保长周期工作项时间线清爽可读。
 */
export function groupActivityComments(
  comments: readonly WorkItemComment[],
  answeredIds: ReadonlySet<string>,
): ActivityTimelineEntry[] {
  const entries: ActivityTimelineEntry[] = [];
  let pendingSupersededRun: {
    comment: WorkItemComment;
    ask: ParsedAskPayload;
  }[] = [];
  let pendingSystemRun: WorkItemComment[] = [];

  const flushSupersededRun = () => {
    if (pendingSupersededRun.length === 0) return;
    const first = pendingSupersededRun[0];
    const last = pendingSupersededRun[pendingSupersededRun.length - 1];
    if (first && last) {
      entries.push({
        kind: 'superseded-ask-run',
        id: `superseded-run:${first.comment.id}`,
        items: pendingSupersededRun,
        hasVoided: pendingSupersededRun.some(
          (entry) => entry.ask.state === 'voided',
        ),
        latestCreatedAt: last.comment.created_at,
      });
    }
    pendingSupersededRun = [];
  };

  const flushSystemRun = () => {
    if (pendingSystemRun.length === 0) return;
    if (pendingSystemRun.length > SYSTEM_EVENT_FOLD_THRESHOLD) {
      const splitIdx =
        pendingSystemRun.length - SYSTEM_EVENT_VISIBLE_TAIL_COUNT;
      const collapsed = pendingSystemRun.slice(0, splitIdx);
      const visibleTail = pendingSystemRun.slice(splitIdx);
      const firstCollapsed = collapsed[0];
      const lastCollapsed = collapsed[collapsed.length - 1];
      if (firstCollapsed && lastCollapsed) {
        entries.push({
          kind: 'system-event-run',
          id: `system-run:${firstCollapsed.id}`,
          items: collapsed,
          latestCreatedAt: lastCollapsed.created_at,
        });
      }
      for (const tailComment of visibleTail) {
        entries.push({ kind: 'comment', comment: tailComment, ask: null });
      }
    } else {
      for (const sysComment of pendingSystemRun) {
        entries.push({ kind: 'comment', comment: sysComment, ask: null });
      }
    }
    pendingSystemRun = [];
  };

  for (const comment of comments) {
    const ask = extractCommentAsk(comment, answeredIds);
    if (ask && (ask.state === 'superseded' || ask.state === 'voided')) {
      flushSystemRun();
      pendingSupersededRun.push({ comment, ask });
      continue;
    }
    if (comment.author_kind === 'system' && !ask) {
      flushSupersededRun();
      pendingSystemRun.push(comment);
      continue;
    }
    flushSupersededRun();
    flushSystemRun();
    entries.push({ kind: 'comment', comment, ask });
  }
  flushSupersededRun();
  flushSystemRun();
  return entries;
}

export function findOpenAskComment(
  comments: readonly WorkItemComment[],
  answeredIds: ReadonlySet<string>,
  activeAsk?: WorkItemView['active_ask'],
): OpenAskTarget | null {
  for (let i = comments.length - 1; i >= 0; i -= 1) {
    const comment = comments[i];
    if (!comment || comment.author_kind !== 'bot') continue;
    const ask = extractCommentAsk(comment, answeredIds);
    if (!ask || ask.state !== 'open') continue;
    return { commentId: comment.id, ask, comment };
  }
  if (
    activeAsk &&
    activeAsk.comment_id &&
    normalizeAskState(activeAsk.state) === 'open' &&
    !answeredIds.has(activeAsk.comment_id)
  ) {
    return {
      commentId: activeAsk.comment_id,
      comment: null,
      ask: {
        commentId: activeAsk.comment_id,
        inboxItemId: activeAsk.inbox_item_id || undefined,
        question: activeAsk.question.trim(),
        options: normalizeAskOptions(activeAsk.options),
        recommended: activeAsk.recommended ?? null,
        multiSelect: activeAsk.multi_select,
        state: 'open',
        answered: false,
      },
    };
  }
  return null;
}

/**
 * 校验人类在 `ItemDetailView` 状态下拉菜单中的手动状态迁移合法性：
 * - 无活跃 `open` 提问时禁止手切至孤儿 `needs_you`；
 * - 终态（`done` / `cancelled`）仅允许重开回 `in_progress`。
 */
export function isLegalManualStatusTransition(
  current: WorkItemStatus,
  target: WorkItemStatus,
  hasOpenAsk: boolean,
): boolean {
  if (target === current) return true;
  if (target === 'needs_you' && !hasOpenAsk) return false;
  if (current === 'done' || current === 'cancelled') {
    return target === 'in_progress';
  }
  return true;
}

export interface RelayChainModel {
  upstream: {
    botId: string;
    name: string;
    sessionId: string | null;
    sessionLabel: string;
  } | null;
  current: {
    botId: string;
    name: string;
  };
  plannedDownstream: {
    itemId: string;
    botId: string;
    name: string;
  }[];
}

/**
 * 构造诚实可跳协作链（严禁编造未建项的未来节点）：
 * - 仅当存在跨 Bot 交接（origin !== owner）或真实 `planned` 下游子项指派给其他 Bot 时才返回非空模型；
 * - 单 Bot 自建且无下游交接时返回 `null`（自动隐藏不占位）。
 */
export function buildHonestRelayChain(
  item: WorkItemView,
  children: readonly WorkItemView[],
): RelayChainModel | null {
  const currentName = pureBotName(item.owner_bot_name || item.owner_bot_id);
  const originName = item.origin_bot_id
    ? pureBotName(item.origin_bot_name || item.origin_bot_id)
    : '';
  const hasUpstream = Boolean(
    item.origin_bot_id && originName && originName !== currentName,
  );

  const sessionLink = (item.links ?? []).find(
    (link) => link.link_kind === 'session' && Boolean(link.target_ref),
  );

  const plannedDownstream: RelayChainModel['plannedDownstream'] = [];
  const seenDownstream = new Set<string>();
  for (const child of children) {
    if (child.status !== 'planned') continue;
    const childOwner = pureBotName(child.owner_bot_name || child.owner_bot_id);
    if (!childOwner || childOwner === currentName) continue;
    if (seenDownstream.has(child.owner_bot_id)) continue;
    seenDownstream.add(child.owner_bot_id);
    plannedDownstream.push({
      itemId: child.id,
      botId: child.owner_bot_id,
      name: childOwner,
    });
  }

  if (!hasUpstream && plannedDownstream.length === 0) {
    return null;
  }

  return {
    upstream:
      hasUpstream && item.origin_bot_id
        ? {
            botId: item.origin_bot_id,
            name: originName,
            sessionId: sessionLink?.target_ref ?? item.session_id ?? null,
            sessionLabel:
              sessionLink?.label ||
              (item.parent_title
                ? `${originName}: ${item.parent_title}`
                : originName),
          }
        : null,
    current: {
      botId: item.owner_bot_id,
      name: currentName,
    },
    plannedDownstream,
  };
}

export const MVP_STATUS_MENU_ITEMS: readonly {
  key: WorkItemStatus;
  label: string;
  zhLabel: string;
  buttonLabel: string;
  zhButtonLabel: string;
}[] = [
  {
    key: 'planned',
    label: 'Planned',
    zhLabel: '已规划',
    buttonLabel: 'Planned',
    zhButtonLabel: '已规划',
  },
  {
    key: 'in_progress',
    label: 'In progress',
    zhLabel: '进行中',
    buttonLabel: 'In progress',
    zhButtonLabel: '进行中',
  },
  {
    key: 'waiting',
    label: 'Waiting…',
    zhLabel: '等待中…',
    buttonLabel: 'Waiting',
    zhButtonLabel: '等待中',
  },
  {
    key: 'needs_you',
    label: 'Needs you',
    zhLabel: '待你处理',
    buttonLabel: 'Needs you',
    zhButtonLabel: '待你处理',
  },
  {
    key: 'done',
    label: 'Done',
    zhLabel: '已完成',
    buttonLabel: 'Done',
    zhButtonLabel: '已完成',
  },
  {
    key: 'cancelled',
    label: 'Canceled',
    zhLabel: '已取消',
    buttonLabel: 'Canceled',
    zhButtonLabel: '已取消',
  },
];

export function botInitials(name: string): string {
  const clean = pureBotName(name);
  if (!clean) return 'BT';
  const parts = clean.split(/[-_\s]+/).filter(Boolean);
  if (parts.length >= 2) {
    return `${parts[0]?.[0] ?? ''}${parts[1]?.[0] ?? ''}`.toUpperCase();
  }
  return clean.slice(0, 2).toUpperCase();
}

export interface ReadOnlyChecklistStep {
  text: string;
  done: boolean;
}

const CHECKLIST_LINE_RE = /^\s*[-*]\s*\[([ xX])\]\s+(.+)$/;

/**
 * 从单条 WorkItem 的 description 中提取内部只读执行步骤（Markdown task list），
 * 并返回去除步骤行后的纯净正文描述。步骤数为 0 时调用方自动隐藏 Checklist 卡片。
 */
export function extractReadOnlyChecklist(description: string): {
  steps: ReadOnlyChecklistStep[];
  cleanDescription: string;
} {
  if (!description) return { steps: [], cleanDescription: '' };
  const steps: ReadOnlyChecklistStep[] = [];
  const keptLines: string[] = [];
  for (const line of description.split('\n')) {
    const match = CHECKLIST_LINE_RE.exec(line);
    if (match?.[1] && match[2]) {
      steps.push({
        done: match[1].toLowerCase() === 'x',
        text: match[2].trim(),
      });
    } else {
      keptLines.push(line);
    }
  }
  return {
    steps,
    cleanDescription: keptLines.join('\n').trim(),
  };
}

/**
 * 从 `/v1/items/{item_id}/attachments/{filename}` URI 中安全提取 `{ itemId, filename }`。
 */
export function parseWorkItemAttachmentUri(
  uri: string,
): { itemId: string; filename: string } | null {
  const match = /^\/v1\/items\/([^/]+)\/attachments\/([^/?#]+)$/.exec(
    uri.trim(),
  );
  if (!match?.[1] || !match[2]) return null;
  try {
    const itemId = decodeURIComponent(match[1]);
    const filename = decodeURIComponent(match[2]);
    if (
      !isSafeAttachmentSegment(itemId) ||
      !isSafeAttachmentSegment(filename)
    ) {
      return null;
    }
    return { itemId, filename };
  } catch {
    return null;
  }
}

function isSafeAttachmentSegment(seg: string): boolean {
  const trimmed = seg.trim();
  if (!trimmed || trimmed === '.' || trimmed === '..') return false;
  if (
    trimmed.includes('/') ||
    trimmed.includes('\\') ||
    trimmed.includes('..') ||
    trimmed.includes('?') ||
    trimmed.includes('#')
  ) {
    return false;
  }
  for (let i = 0; i < trimmed.length; i += 1) {
    const code = trimmed.charCodeAt(i);
    if (code < 0x20 || code === 0x7f) return false;
  }
  return true;
}

export interface NormalizedWorkItemAttachmentRef {
  itemId: string;
  filename: string;
  /** 规范相对 API 路径：`/v1/items/{itemId}/attachments/{filename}`。 */
  uri: string;
}

function resolveAllowedAttachmentOrigin(
  allowedOrigin?: string | null,
): string | null {
  if (typeof allowedOrigin === 'string' && allowedOrigin.trim() !== '') {
    try {
      const parsed = new URL(allowedOrigin.trim());
      if (parsed.protocol === 'http:' || parsed.protocol === 'https:') {
        return parsed.origin;
      }
    } catch {
      return null;
    }
    return null;
  }
  if (typeof window !== 'undefined') {
    const { protocol, origin } = window.location;
    if ((protocol === 'http:' || protocol === 'https:') && origin !== 'null') {
      return origin;
    }
  }
  return null;
}

/**
 * 将工作项评论中落库的附件引用统一解析为规范 `{ itemId, filename, uri }`：
 * - 兼容规范路径 `/v1/items/{id}/attachments/{name}`（含可选查询串）；
 * - 兼容裸文件名（如 `b8b7a5e9-uat-thumb.png`）与相对 `attachments/{name}`（回退绑定当前 `fallbackItemId`）；
 * - 兼容同服务端完整 HTTP(S) 附件 URL（校验与 `allowedOrigin` 同源）；
 * - 当 `fallbackItemId` 非空时强制校验 `parsed.itemId === fallbackItemId`，并拒绝路径穿越（`..` / 反斜杠）及非安全 scheme，防止跨项越权。
 */
export function normalizeWorkItemAttachmentRef(
  raw: string,
  fallbackItemId?: string | null,
  allowedOrigin?: string | null,
): NormalizedWorkItemAttachmentRef | null {
  if (typeof raw !== 'string') return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;

  const expectedItemId =
    typeof fallbackItemId === 'string' ? fallbackItemId.trim() : '';

  let candidatePath = trimmed;
  if (/^https?:\/\//i.test(trimmed)) {
    let parsedUrl: URL;
    try {
      parsedUrl = new URL(trimmed);
    } catch {
      return null;
    }
    const expectedOrigin = resolveAllowedAttachmentOrigin(allowedOrigin);
    if (!expectedOrigin || parsedUrl.origin !== expectedOrigin) {
      return null;
    }
    candidatePath = parsedUrl.pathname;
  } else if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(trimmed)) {
    // Reject non-HTTP schemes such as javascript:, data:, file:, vbscript:.
    return null;
  } else {
    const qIdx = candidatePath.search(/[?#]/);
    if (qIdx >= 0) {
      candidatePath = candidatePath.slice(0, qIdx);
    }
  }

  const normalizedSlash = candidatePath.startsWith('v1/items/')
    ? `/${candidatePath}`
    : candidatePath;
  const parsed = parseWorkItemAttachmentUri(normalizedSlash);
  if (parsed) {
    if (expectedItemId && parsed.itemId !== expectedItemId) {
      return null;
    }
    return {
      itemId: parsed.itemId,
      filename: parsed.filename,
      uri: `/v1/items/${encodeURIComponent(parsed.itemId)}/attachments/${encodeURIComponent(parsed.filename)}`,
    };
  }

  if (!isSafeAttachmentSegment(expectedItemId)) return null;

  const bareName = candidatePath.replace(/^\/?attachments\//, '');
  let decodedName: string;
  try {
    decodedName = decodeURIComponent(bareName);
  } catch {
    return null;
  }
  if (!isSafeAttachmentSegment(decodedName)) return null;

  return {
    itemId: expectedItemId,
    filename: decodedName,
    uri: `/v1/items/${encodeURIComponent(expectedItemId)}/attachments/${encodeURIComponent(decodedName)}`,
  };
}

export type SwarmEntryStatus =
  | 'queued'
  | 'running'
  | 'waiting'
  | 'needs_you'
  | 'submitted'
  | 'done'
  | 'failed'
  | 'cancelled';

/** 轻量 Swarm / `dispatch:<id>` 展示条目（内嵌在 `ItemDetailView`，不建独立重型 Swarm 页）。 */
export interface SwarmDispatchEntry {
  id: string;
  ref: string;
  label: string;
  botName?: string;
  status: SwarmEntryStatus;
  sessionId: string | null;
  childItem?: WorkItemView;
}

function normalizeSwarmTaskStatus(task: SwarmTask): SwarmEntryStatus {
  if (task.waiting_for_user || task.pending_approval_count > 0) {
    return 'needs_you';
  }
  const rawStatus: string = task.status;
  switch (rawStatus) {
    case 'pending':
    case 'queued':
      return 'queued';
    case 'running':
      return 'running';
    case 'blocked':
    case 'waiting_for_user':
    case 'waiting_for_peer':
      return 'waiting';
    case 'submitted':
      return 'submitted';
    case 'accepted':
    case 'completed':
      return 'done';
    case 'rejected':
    case 'failed':
      return 'failed';
    case 'cancelled':
      return 'cancelled';
    default:
      return 'running';
  }
}

function workItemStatusToSwarmStatus(status: WorkItemStatus): SwarmEntryStatus {
  switch (status) {
    case 'planned':
      return 'queued';
    case 'in_progress':
      return 'running';
    case 'needs_you':
      return 'needs_you';
    case 'waiting':
      return 'waiting';
    case 'done':
      return 'done';
    case 'cancelled':
      return 'cancelled';
  }
}

function inferStatusFromLinkLabel(
  label: string | null | undefined,
): SwarmEntryStatus {
  const lower = (label ?? '').toLowerCase();
  if (/\b(failed|rejected|error)\b|失败/.test(lower)) return 'failed';
  if (/\b(cancelled|canceled)\b|取消/.test(lower)) return 'cancelled';
  if (/\b(completed|accepted|done)\b|完成|已通过/.test(lower)) return 'done';
  if (/\b(submitted|review)\b|待审|提交/.test(lower)) return 'submitted';
  if (/\b(needs_you|approval|blocked)\b|待确认|待批/.test(lower))
    return 'needs_you';
  if (/\b(waiting)\b|等待/.test(lower)) return 'waiting';
  if (/\b(queued|pending|planned)\b|排队/.test(lower)) return 'queued';
  return 'running';
}

function extractDirectSessionId(rawRef: string): string | null {
  const trimmed = rawRef.trim();
  if (trimmed.startsWith('session:')) {
    const id = trimmed.slice('session:'.length).trim();
    return id || null;
  }
  if (trimmed.startsWith('sess_')) {
    return trimmed;
  }
  const sessMatch = /\b(sess_[A-Za-z0-9_-]+)\b/.exec(trimmed);
  return sessMatch?.[1] ?? null;
}

/** 从工作项 links 中解析可能绑定的 `swarm_id`（供可选只读 `GET /v1/swarms/{id}/tasks` 补齐状态与子会话）。 */
export function extractLinkedSwarmId(
  item: WorkItemView,
  children: readonly WorkItemView[],
): string | null {
  const allLinks: WorkItemLink[] = [
    ...(item.links ?? []),
    ...children.flatMap((c) => c.links ?? []),
  ];
  for (const link of allLinks) {
    const ref = link.target_ref.trim();
    if (ref.startsWith('swm_')) return ref;
    const swmMatch = /\b(swm_[A-Za-z0-9_-]+)\b/.exec(ref);
    if (swmMatch?.[1]) return swmMatch[1];
    const labelMatch = /\b(swm_[A-Za-z0-9_-]+)\b/.exec(link.label);
    if (labelMatch?.[1]) return labelMatch[1];
  }
  return null;
}

/**
 * 汇总工作项关联的 `dispatch:<id>` / Swarm 子任务，输出轻量克制的状态标签与直接跳转子会话目标。
 * 优先级：真实 `SwarmTaskView` > 委派子工作项 > `WorkItemLink`（`swarm_dispatch` / `swarm_task`） > `item.swarm_task_id`。
 */
export function extractSwarmDispatches(
  item: WorkItemView,
  children: readonly WorkItemView[],
  swarmTasks: readonly SwarmTask[] = [],
): SwarmDispatchEntry[] {
  const entries: SwarmDispatchEntry[] = [];
  const seenRefs = new Set<string>();

  const taskById = new Map<string, SwarmTask>();
  const taskByDispatchId = new Map<string, SwarmTask>();
  for (const task of swarmTasks) {
    taskById.set(task.id, task);
    if (task.active_dispatch_id) {
      taskByDispatchId.set(task.active_dispatch_id, task);
    }
  }

  const findChildForRef = (rawRef: string): WorkItemView | undefined => {
    const bare = rawRef.replace(/^dispatch:/i, '').trim();
    return children.find(
      (child) =>
        child.swarm_task_id === bare ||
        child.session_id === bare ||
        (child.links ?? []).some(
          (l) =>
            (l.link_kind === 'swarm_dispatch' ||
              l.link_kind === 'swarm_task') &&
            (l.target_ref.trim() === rawRef.trim() ||
              l.target_ref.replace(/^dispatch:/i, '').trim() === bare),
        ),
    );
  };

  const pushEntry = (entry: SwarmDispatchEntry) => {
    const dedupKey = entry.ref.toLowerCase();
    if (seenRefs.has(dedupKey)) return;
    seenRefs.add(dedupKey);
    entries.push(entry);
  };

  // 1. 显式 swarm_dispatch / swarm_task links（含 dispatch:<id>）
  for (const link of item.links ?? []) {
    if (
      link.link_kind !== 'swarm_dispatch' &&
      link.link_kind !== 'swarm_task'
    ) {
      continue;
    }
    const rawRef = link.target_ref.trim();
    if (!rawRef) continue;
    const bare = rawRef.replace(/^dispatch:/i, '').trim();
    const matchedTask = taskByDispatchId.get(bare) ?? taskById.get(bare);
    const matchedChild = findChildForRef(rawRef);

    const directSession =
      matchedTask?.assigned_session_id?.trim() ||
      matchedChild?.session_id?.trim() ||
      extractDirectSessionId(rawRef) ||
      extractDirectSessionId(link.label) ||
      null;

    const botName = pureBotName(
      matchedTask?.assigned_bot_name ||
        matchedChild?.owner_bot_name ||
        matchedTask?.assigned_bot_id ||
        undefined,
    );
    const status: SwarmEntryStatus = matchedTask
      ? normalizeSwarmTaskStatus(matchedTask)
      : matchedChild
        ? workItemStatusToSwarmStatus(matchedChild.status)
        : inferStatusFromLinkLabel(link.label);

    const label =
      matchedTask?.title.trim() ||
      link.label.trim() ||
      matchedChild?.title.trim() ||
      rawRef;

    pushEntry({
      id: link.id,
      ref: rawRef,
      label,
      ...(botName ? { botName } : {}),
      status,
      sessionId: directSession,
      ...(matchedChild ? { childItem: matchedChild } : {}),
    });
  }

  // 2. 带有 swarm_task_id 的委派子工作项（点击直接进入子会话或子项）
  for (const child of children) {
    const childSwarmRef =
      child.swarm_task_id?.trim() ||
      (child.links ?? [])
        .find(
          (l) =>
            l.link_kind === 'swarm_dispatch' || l.link_kind === 'swarm_task',
        )
        ?.target_ref.trim();
    if (!childSwarmRef) continue;
    const bare = childSwarmRef.replace(/^dispatch:/i, '').trim();
    const matchedTask = taskByDispatchId.get(bare) ?? taskById.get(bare);
    const botName = pureBotName(
      matchedTask?.assigned_bot_name ||
        child.owner_bot_name ||
        child.owner_bot_id,
    );
    pushEntry({
      id: `child:${child.id}`,
      ref: childSwarmRef,
      label: matchedTask?.title.trim() || child.title,
      ...(botName ? { botName } : {}),
      status: matchedTask
        ? normalizeSwarmTaskStatus(matchedTask)
        : workItemStatusToSwarmStatus(child.status),
      sessionId:
        matchedTask?.assigned_session_id?.trim() ||
        child.session_id?.trim() ||
        null,
      childItem: child,
    });
  }

  // 3. 工作项自身绑定的 swarm_task_id（若未在 links 中出现）
  const selfTaskId = item.swarm_task_id?.trim();
  if (selfTaskId) {
    const matchedTask = taskById.get(selfTaskId);
    const botName = pureBotName(
      matchedTask?.assigned_bot_name || item.owner_bot_name || undefined,
    );
    pushEntry({
      id: `self:${selfTaskId}`,
      ref: matchedTask?.active_dispatch_id
        ? `dispatch:${matchedTask.active_dispatch_id}`
        : selfTaskId,
      label: matchedTask?.title.trim() || selfTaskId,
      ...(botName ? { botName } : {}),
      status: matchedTask
        ? normalizeSwarmTaskStatus(matchedTask)
        : workItemStatusToSwarmStatus(item.status),
      sessionId:
        matchedTask?.assigned_session_id?.trim() ||
        item.session_id?.trim() ||
        null,
    });
  }

  // 4. 若已知 swarm_id 且拉取到额外活跃任务，补充其余未列出的子任务
  for (const task of swarmTasks) {
    const ref = task.active_dispatch_id
      ? `dispatch:${task.active_dispatch_id}`
      : task.id;
    if (
      seenRefs.has(ref.toLowerCase()) ||
      seenRefs.has(task.id.toLowerCase())
    ) {
      continue;
    }
    const botName = pureBotName(
      task.assigned_bot_name || task.assigned_bot_id || undefined,
    );
    pushEntry({
      id: `task:${task.id}`,
      ref,
      label: task.title.trim() || ref,
      ...(botName ? { botName } : {}),
      status: normalizeSwarmTaskStatus(task),
      sessionId: task.assigned_session_id?.trim() || null,
    });
  }

  return entries;
}
