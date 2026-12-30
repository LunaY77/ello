import {
  extractChoiceQuestionTitle,
  formatChoiceAnswerLabel,
  isChoiceMultiSelect,
  parseChoiceOptions,
} from '../../model/choice';
import { approvalStatusOf } from '../../model/status';
import type { AttentionItem } from '../../model/use-attention';
import type {
  DecisionAttachment,
  DecisionConflictResolution,
  DecisionNoteEntry,
  DecisionOption,
  DecisionSubmitPhase,
} from '../decision/decision-types';

import {
  clearDeckDraft,
  createEmptyDeckDraft,
  makeDeckDraftKey,
  readDeckDraft,
  stripLeadingAtPrefix,
  writeDeckDraft,
  type DeckActivityEntry,
  type DeckActivityKind,
  type DeckAttachment,
  type DeckBotRef,
  type DeckDecisionQuestion,
  type DeckDraftRecord,
  type DeckItem,
  type DeckItemStatus,
  type DeckSourceAnchor,
  type DeckSourceExcerpt,
  type DeckSwarmLink,
  type DeckTranscriptMessage,
} from './deck-types';

import {
  ApiError,
  type Bot,
  type InboxItem,
  type InputContent,
  type RecordLine,
  type WorkItemCommentView,
  type WorkItemDetailView,
  type WorkItemStatus,
  type WorkItemView,
} from '@/lib/api';
import { isConflict } from '@/lib/errors';
import type { Locale } from '@/lib/i18n';
import {
  channelName,
  elapsed,
  formatCompactAge,
  timeOfDay,
} from '@/utils/format';

/** 持久化 `item:<id>` 一叠草稿使用的 `sessionStorage` 键名。 */
const DECK_DRAFT_STORAGE_KEY = 'ello.deck.drafts.v1';

/** 携带后端持久化 URI 的一叠草稿附件。 */
export interface DeckUploadedAttachment extends DecisionAttachment {
  uri?: string;
}

/** 严禁进入一叠决策表单的高危命令审批种类（必须留在原会话 `.security-surface` 处理）。 */
const COMMAND_APPROVAL_INBOX_KINDS = new Set<string>(['cmd']);

/** 判断收件箱卡片是否属于严禁进一叠的命令/写入授权审批。 */
export function isCommandApprovalInboxKind(
  kind: string | null | undefined,
): boolean {
  return typeof kind === 'string' && COMMAND_APPROVAL_INBOX_KINDS.has(kind);
}

/** 判断异常是否属于幂等键请求体不匹配（`409 common.idempotency_conflict`），严禁误判为「他端已答」。 */
export function isIdempotencyConflictError(reason: unknown): boolean {
  return (
    reason instanceof ApiError && reason.code === 'common.idempotency_conflict'
  );
}

/** 构造结构安全的幂等请求指纹（`JSON.stringify` 避免分隔符碰撞）。 */
export function buildDecisionIdempotencyFingerprint(
  parts: readonly unknown[],
): string {
  return JSON.stringify(parts);
}

/** 判断异常是否属于业务 409 冲突（已被他端作答或乐观锁版本冲突；显式排除 `common.idempotency_conflict`）。 */
export function isDeckConflictError(reason: unknown): boolean {
  if (isIdempotencyConflictError(reason)) return false;
  if (isConflict(reason)) return true;
  if (reason instanceof ApiError) {
    return (
      reason.status === 409 ||
      reason.code === 'collab.already_resolved' ||
      reason.code === 'common.revision_conflict'
    );
  }
  return false;
}

/** 从已解析的 `InboxItem` 提取 409 冲突对端答复摘要（对齐 `LiveDecisionCard`）。 */
export function extractDeckConflictResolution(
  item: InboxItem | null | undefined,
  locale: Locale,
): DecisionConflictResolution | null {
  if (!item) return null;
  const status = approvalStatusOf(item);
  const answer = formatChoiceAnswerLabel(item, status, locale);
  const res =
    item.resolution && typeof item.resolution === 'object'
      ? (item.resolution as Record<string, unknown>)
      : null;
  const rawVia =
    typeof res?.decided_via === 'string' && res.decided_via.trim()
      ? res.decided_via.trim()
      : null;
  const decidedBy = rawVia ? channelName(rawVia, locale) : undefined;
  const decidedAtLabel = item.resolved_at
    ? timeOfDay(item.resolved_at, locale)
    : undefined;
  if (!answer && !decidedBy && !decidedAtLabel) return null;
  return {
    answer:
      answer ??
      (locale === 'en' ? 'Answered elsewhere' : '已在其他设备完成处理'),
    decidedBy,
    decidedAtLabel,
  };
}

/** 将后端 6 态 `WorkItemStatus` 映射为一叠 5 态 `DeckItemStatus`。 */
export function mapWorkItemStatusToDeck(
  status: WorkItemStatus,
  pendingChoiceCount = 0,
): DeckItemStatus {
  if (status === 'done') return 'done';
  if (status === 'cancelled') return 'cancelled';
  if (status === 'needs_you' || pendingChoiceCount > 0) return 'needs_you';
  if (status === 'in_progress') return 'in_progress';
  return 'waiting';
}

/** 将服务端 `WorkItemSourceView` 转换为 `DeckSourceAnchor`。 */
export function toDeckSourceAnchor(
  source:
    | {
        session_id: string;
        node_id: string;
        seq: number;
        run_id?: string | null;
        reachable: boolean;
      }
    | null
    | undefined,
): DeckSourceAnchor | null {
  if (!source || !source.session_id || !source.node_id) return null;
  return {
    sessionId: source.session_id,
    nodeId: source.node_id,
    seq: source.seq,
    runId: source.run_id ?? null,
    reachable: source.reachable,
  };
}

/**
 * 合并 `GET /v1/items/{id}` 内联评论与 `/comments` 分页评论，按 `id` 去重并按 `created_at` 升序排列。
 */
export function mergeWorkItemComments(
  detailComments?: readonly WorkItemCommentView[] | null,
  pagedComments?: readonly WorkItemCommentView[] | null,
): WorkItemCommentView[] {
  const byId = new Map<string, WorkItemCommentView>();
  for (const comment of detailComments ?? []) {
    byId.set(comment.id, comment);
  }
  for (const comment of pagedComments ?? []) {
    byId.set(comment.id, comment);
  }
  return Array.from(byId.values()).sort(
    (a, b) =>
      a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id),
  );
}

/** 解析工作项在右栏只读原话窗口中应定位的主锚点。 */
export function resolvePrimaryWorkItemAnchor(
  item: Pick<WorkItemView, 'source' | 'active_ask' | 'session_id'>,
  comments: readonly WorkItemCommentView[],
): DeckSourceAnchor | null {
  const direct = toDeckSourceAnchor(item.source);
  if (direct) return direct;

  if (item.active_ask?.comment_id) {
    const askComment = comments.find(
      (entry) => entry.id === item.active_ask?.comment_id,
    );
    const askAnchor = toDeckSourceAnchor(askComment?.source);
    if (askAnchor) return askAnchor;
  }

  for (let i = comments.length - 1; i >= 0; i -= 1) {
    const candidate = toDeckSourceAnchor(comments[i]?.source);
    if (
      candidate &&
      (!item.session_id || candidate.sessionId === item.session_id)
    ) {
      return candidate;
    }
  }

  return null;
}

/**
 * 严格按优先级解析右栏只读原话绑定的目标会话与锚点（根治 `depth=2` 子会话错位）：
 * 1. 优先取 `activeInboxItem.session_id`；若携带 `source_node_seq > 0` 则直接构造精确锚点；
 *    若未携带 `source_node_seq`，仅复用同会话的 `workItem` 锚点，绝不跨会话错绑父会话；
 * 2. 仅当 `activeInboxItem.session_id` 为空时，才回退到 `activeWorkItem` 锚点与 `activeWorkItem.session_id`。
 */
export function resolveDeckTargetSessionAndAnchor(params: {
  readonly activeInboxItem?: InboxItem | null;
  readonly activeWorkItem?: Pick<
    WorkItemView,
    'source' | 'active_ask' | 'session_id'
  > | null;
  readonly comments: readonly WorkItemCommentView[];
}): {
  readonly sessionId: string | null;
  readonly anchor: DeckSourceAnchor | null;
} {
  const { activeInboxItem, activeWorkItem, comments } = params;
  const workItemAnchor = activeWorkItem
    ? resolvePrimaryWorkItemAnchor(activeWorkItem, comments)
    : null;
  const inboxSessionId = activeInboxItem?.session_id?.trim() || null;

  if (inboxSessionId) {
    const seq = activeInboxItem?.source_node_seq;
    if (typeof seq === 'number' && Number.isFinite(seq) && seq > 0) {
      return {
        sessionId: inboxSessionId,
        anchor: {
          sessionId: inboxSessionId,
          nodeId: `seq-${seq}`,
          seq,
          runId: activeInboxItem?.run_id ?? null,
          reachable: true,
        },
      };
    }
    if (workItemAnchor && workItemAnchor.sessionId === inboxSessionId) {
      return {
        sessionId: inboxSessionId,
        anchor: workItemAnchor,
      };
    }
    return {
      sessionId: inboxSessionId,
      anchor: null,
    };
  }

  const fallbackSessionId =
    workItemAnchor?.sessionId ?? activeWorkItem?.session_id?.trim() ?? null;
  return {
    sessionId: fallbackSessionId,
    anchor:
      workItemAnchor && workItemAnchor.sessionId === fallbackSessionId
        ? workItemAnchor
        : null,
  };
}

const RAW_INTERNAL_ID_RE =
  /^(?:stask|sdisp|swm|wi|inb|sess|run|bot)_[0-9A-Za-z_-]{6,}$/i;

function sanitizeHumanLabel(
  raw: string | null | undefined,
  fallback: string,
): string {
  const trimmed = raw?.trim() ?? '';
  if (!trimmed || RAW_INTERNAL_ID_RE.test(trimmed)) {
    return fallback;
  }
  return trimmed;
}

/** 构造人话协作脉络摘要（如 `来自 reviewer · 委派自 lead（第 2 层）`，绝不直出裸 ULID）。 */
export function buildDeckLineageText(params: {
  readonly botName: string;
  readonly originBotName?: string | null;
  readonly depth?: number | null;
  readonly locale: Locale;
}): string {
  const cleanBot = stripLeadingAtPrefix(params.botName);
  const cleanOrigin = params.originBotName
    ? stripLeadingAtPrefix(params.originBotName)
    : null;
  const depth =
    typeof params.depth === 'number' && Number.isFinite(params.depth)
      ? Math.floor(params.depth)
      : null;

  if (cleanOrigin && cleanOrigin !== cleanBot) {
    if (depth !== null && depth >= 2) {
      return params.locale === 'en'
        ? `From ${cleanBot} · delegated by ${cleanOrigin} (depth ${depth})`
        : `来自 ${cleanBot} · 委派自 ${cleanOrigin}（第 ${depth} 层）`;
    }
    return params.locale === 'en'
      ? `From ${cleanBot} · delegated by ${cleanOrigin}`
      : `来自 ${cleanBot} · 委派自 ${cleanOrigin}`;
  }

  return params.locale === 'en' ? `From ${cleanBot}` : `来自 ${cleanBot}`;
}

function readPayloadString(
  payload: Record<string, unknown> | null | undefined,
  key: string,
): string | null {
  if (!payload || !Object.hasOwn(payload, key)) return null;
  const val = payload[key];
  return typeof val === 'string' && val.trim().length > 0 ? val.trim() : null;
}

function readPayloadDepth(
  payload: Record<string, unknown> | null | undefined,
): number | null {
  if (!payload) return null;
  for (const key of ['delegation_depth', 'depth']) {
    if (!Object.hasOwn(payload, key)) continue;
    const val = payload[key];
    if (typeof val === 'number' && Number.isFinite(val) && val > 0) {
      return Math.floor(val);
    }
  }
  return null;
}

function resolveLineageOrigin(params: {
  readonly ownerBotId: string;
  readonly inboxItem?: InboxItem | null;
  readonly workItem?: Pick<
    WorkItemView,
    'origin_bot_id' | 'origin_bot_name'
  > | null;
  readonly botsById: ReadonlyMap<string, Bot>;
}): { originBotName: string | null; depth: number | null } {
  const payload =
    params.inboxItem && typeof params.inboxItem.payload === 'object'
      ? (params.inboxItem.payload as Record<string, unknown>)
      : null;

  const originId =
    readPayloadString(payload, 'delegated_by_bot_id') ??
    readPayloadString(payload, 'origin_bot_id') ??
    params.workItem?.origin_bot_id ??
    null;

  const originNameFromPayload =
    readPayloadString(payload, 'delegated_by_bot_name') ??
    readPayloadString(payload, 'origin_bot_name');

  const resolvedOriginName =
    originNameFromPayload ??
    (originId && originId !== params.ownerBotId
      ? (params.botsById.get(originId)?.name ??
        params.workItem?.origin_bot_name ??
        null)
      : null);

  const payloadDepth = readPayloadDepth(payload);
  const depth = payloadDepth ?? (resolvedOriginName ? 2 : null);

  return {
    originBotName: resolvedOriginName,
    depth,
  };
}
/** 严格校验外部链接仅允许 `http:` / `https:` 协议（使用 `new URL()` 阻断 `javascript:`、`data:` 与畸形 URI）。 */
export function isSafeExternalUrl(
  raw: string | null | undefined,
): string | undefined {
  if (!raw) return undefined;
  const trimmed = raw.trim();
  if (!trimmed) return undefined;
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol === 'https:' || parsed.protocol === 'http:') {
      return parsed.href;
    }
    return undefined;
  } catch {
    return undefined;
  }
}

function extractFilenameFromUri(uri: string): string {
  const cleaned = uri.split(/[?#]/)[0] ?? uri;
  const parts = cleaned.split('/');
  const last = parts[parts.length - 1]?.trim();
  if (!last) return uri;
  try {
    return decodeURIComponent(last);
  } catch {
    return last;
  }
}

/** 从 `InboxItem.payload` 提取提问上下文附件芯片（与 `LiveDecisionCard` 一致）。 */
export function extractDeckContextAttachments(
  payload: Record<string, unknown> | null | undefined,
): DecisionAttachment[] {
  if (!payload) return [];
  const rawList: unknown[] = Array.isArray(payload.context_attachments)
    ? payload.context_attachments
    : Array.isArray(payload.attachments)
      ? payload.attachments
      : [];
  const out: DecisionAttachment[] = [];
  for (let idx = 0; idx < rawList.length; idx += 1) {
    const entry: unknown = rawList[idx];
    if (typeof entry === 'string') {
      const trimmed = entry.trim();
      if (!trimmed) continue;
      out.push({
        id: `ctx-${idx}-${trimmed}`,
        name: extractFilenameFromUri(trimmed),
        kind: 'file',
      });
      continue;
    }
    if (entry && typeof entry === 'object') {
      const obj = entry as Record<string, unknown>;
      const rawName =
        (typeof obj.name === 'string' && obj.name.trim()) ||
        (typeof obj.filename === 'string' && obj.filename.trim()) ||
        (typeof obj.uri === 'string' && extractFilenameFromUri(obj.uri)) ||
        '';
      if (!rawName) continue;
      const rawKind = obj.kind;
      const kind: DecisionAttachment['kind'] =
        rawKind === 'pr' || rawKind === 'link' ? rawKind : 'file';
      const meta =
        typeof obj.meta === 'string' && obj.meta.trim()
          ? obj.meta.trim()
          : undefined;
      out.push({
        id:
          (typeof obj.id === 'string' && obj.id.trim()) ||
          `ctx-${idx}-${rawName}`,
        name: rawName,
        kind,
        meta,
      });
    }
  }
  return out;
}

/** 将 `WorkItemDetailView` 的 PR 快照、资源链接与 `swarm_id` 映射为一叠资源芯片。 */
export function mapWorkItemResources(
  detail: WorkItemDetailView,
  locale: Locale,
): {
  attachments: DeckAttachment[];
  swarmLinks: DeckSwarmLink[];
} {
  const attachments: DeckAttachment[] = [];
  const swarmLinks: DeckSwarmLink[] = [];
  const seenAttachmentKeys = new Set<string>();
  const seenSwarmKeys = new Set<string>();

  const formatPrStatusLabel = (
    snapshot: NonNullable<WorkItemDetailView['github_pr_snapshot']>,
  ): string => {
    if (snapshot.state === 'merged') {
      return locale === 'en' ? 'Merged' : '已合入';
    }
    if (snapshot.state === 'closed') {
      return locale === 'en' ? 'Closed' : '已关闭';
    }
    if (snapshot.ci_status === 'passed') return 'CI ✓';
    if (snapshot.ci_status === 'failed') return 'CI ✗';
    if (snapshot.ci_status === 'pending') {
      return locale === 'en' ? 'CI pending' : 'CI 运行中';
    }
    return snapshot.state === 'draft'
      ? locale === 'en'
        ? 'Draft'
        : '草稿'
      : locale === 'en'
        ? 'Open'
        : '开启';
  };

  if (detail.github_pr_snapshot) {
    const snap = detail.github_pr_snapshot;
    const key = `pr:${snap.number}`;
    seenAttachmentKeys.add(key);
    if (snap.url) {
      seenAttachmentKeys.add(`link:${snap.url}`);
    }
    attachments.push({
      id: `pr-${snap.number}`,
      name: `PR #${snap.number}`,
      kind: 'pr',
      meta: snap.title || undefined,
      statusLabel: formatPrStatusLabel(snap),
      href: isSafeExternalUrl(snap.url),
    });
  }

  for (const link of detail.links) {
    if (link.link_kind === 'inbox_item' || link.link_kind === 'session') {
      continue;
    }

    if (
      link.link_kind === 'swarm_task' ||
      link.link_kind === 'swarm_dispatch'
    ) {
      const swarmKey = `${link.link_kind}:${link.target_ref}`;
      if (seenSwarmKeys.has(swarmKey)) continue;
      seenSwarmKeys.add(swarmKey);
      swarmLinks.push({
        id: link.id,
        workerName: stripLeadingAtPrefix(detail.owner_bot_name || 'Swarm'),
        label: sanitizeHumanLabel(
          link.label,
          locale === 'en' ? 'Delegated run' : '协作任务',
        ),
        state:
          detail.status === 'done'
            ? 'done'
            : detail.status === 'needs_you' || detail.status === 'waiting'
              ? 'waiting'
              : detail.status === 'cancelled'
                ? 'failed'
                : 'running',
        targetItemId: null,
        sessionId: detail.session_id ?? null,
      });
      continue;
    }

    if (link.link_kind === 'github_pr') {
      const urlPrMatch = /\/pull\/(\d+)(?:$|[/?#])/.exec(link.target_ref);
      const prNum =
        link.github_snapshot?.number ??
        (urlPrMatch ? Number(urlPrMatch[1]) : undefined);
      const key = prNum ? `pr:${prNum}` : `link:${link.target_ref}`;
      if (prNum && seenAttachmentKeys.has(key)) {
        const existing = attachments.find((a) => a.id === `pr-${prNum}`);
        if (existing && !existing.href) {
          existing.href = isSafeExternalUrl(link.target_ref);
        }
        continue;
      }
      if (
        seenAttachmentKeys.has(key) ||
        seenAttachmentKeys.has(`link:${link.target_ref}`)
      ) {
        continue;
      }
      seenAttachmentKeys.add(key);
      seenAttachmentKeys.add(`link:${link.target_ref}`);
      attachments.push({
        id: link.id,
        name: link.label.trim() || (prNum ? `PR #${prNum}` : link.target_ref),
        kind: 'pr',
        statusLabel: link.github_snapshot
          ? formatPrStatusLabel(link.github_snapshot)
          : undefined,
        href: isSafeExternalUrl(link.target_ref),
      });
      continue;
    }

    const key = `link:${link.link_kind}:${link.target_ref}`;
    if (seenAttachmentKeys.has(key)) continue;
    seenAttachmentKeys.add(key);
    attachments.push({
      id: link.id,
      name: link.label.trim() || link.target_ref,
      kind: link.link_kind === 'worktree' ? 'file' : 'link',
      href: isSafeExternalUrl(link.target_ref),
    });
  }

  return { attachments, swarmLinks };
}

function formatCommentBodyWithAttachments(
  body: string,
  attachments: readonly string[] | null | undefined,
): string {
  const trimmedBody = body.trim();
  const attachmentSuffix =
    attachments && attachments.length > 0
      ? attachments.map(extractFilenameFromUri).join(', ')
      : '';
  if (trimmedBody && attachmentSuffix) {
    return `${trimmedBody} (${attachmentSuffix})`;
  }
  return trimmedBody || attachmentSuffix;
}

/**
 * 将工作项评论列表映射为「动态（Activity）」时间线条目（保留 `source` 供右栏 1.6s 高亮定位）：
 * - 已答复的历史提问自动生成 `foldedAskQuestion` / `foldedAnswerText` 默认折叠为安静单行，
 *   并跳过已被折叠消费的对应 `reply_to_comment_id` 回复，避免正文卡重复渲染；
 * - 纯附件答复自动回退为附件文件名摘要；
 * - 系统流转条目归类为 `quiet` 安静事件卡，正文汇报与用户留言归类为 `substantive` 正文卡。
 */
export function mapCommentsToDeckActivities(
  comments: readonly WorkItemCommentView[],
  botsById: ReadonlyMap<string, Bot>,
  locale: Locale,
  activeAskCommentId?: string | null,
): DeckActivityEntry[] {
  const replyByAskId = new Map<string, WorkItemCommentView>();
  for (const comment of comments) {
    if (comment.reply_to_comment_id) {
      replyByAskId.set(comment.reply_to_comment_id, comment);
    }
  }

  // 预先计算所有将被折叠进历史已答复提问的 reply ID，避免下方再渲染重复正文卡
  const consumedReplyIds = new Set<string>();
  for (const comment of comments) {
    const isAsk = comment.kind === 'ask' || Boolean(comment.ask);
    if (!isAsk || comment.id === activeAskCommentId) continue;
    const matchedReply = replyByAskId.get(comment.id);
    if (matchedReply) {
      consumedReplyIds.add(matchedReply.id);
    }
  }

  const out: DeckActivityEntry[] = [];
  for (const comment of comments) {
    if (consumedReplyIds.has(comment.id)) {
      continue;
    }

    const bot = comment.author_bot_id
      ? botsById.get(comment.author_bot_id)
      : undefined;
    const authorName =
      comment.author_kind === 'user'
        ? locale === 'en'
          ? 'You'
          : '我'
        : comment.author_kind === 'system'
          ? locale === 'en'
            ? 'System'
            : '系统'
          : stripLeadingAtPrefix(
              bot?.name ||
                comment.author_handle ||
                comment.author_bot_id ||
                'Bot',
            );

    let kind: DeckActivityKind = 'comment';
    if (comment.kind === 'ask' || comment.ask) {
      kind = 'question';
    } else if (comment.reply_to_comment_id) {
      kind = 'answer';
    } else if (comment.author_kind === 'system') {
      kind = 'status';
    }

    const trimmedBody = comment.body.trim();
    const formattedComment = formatCommentBodyWithAttachments(
      comment.body,
      comment.attachments,
    );
    const displayText =
      formattedComment ||
      comment.ask?.question.trim() ||
      (locale === 'en' ? 'Updated work item' : '更新了工作项');

    const tsLabel =
      timeOfDay(comment.created_at, locale) ||
      formatCompactAge(comment.created_at, undefined, locale);

    const matchedReply =
      kind === 'question' ? replyByAskId.get(comment.id) : undefined;
    const isAnsweredHistoricalAsk =
      kind === 'question' &&
      comment.id !== activeAskCommentId &&
      Boolean(matchedReply);

    const foldedAskQuestion = isAnsweredHistoricalAsk
      ? comment.ask?.question.trim() || trimmedBody || displayText
      : null;
    const foldedAnswerText =
      isAnsweredHistoricalAsk && matchedReply
        ? formatCommentBodyWithAttachments(
            matchedReply.body,
            matchedReply.attachments,
          ) || (locale === 'en' ? 'Answered' : '已答复')
        : null;

    out.push({
      id: comment.id,
      kind,
      authorKind: comment.author_kind,
      authorName,
      authorBotId: comment.author_bot_id ?? null,
      authorAvatar: bot?.avatar_ref ?? null,
      text: displayText,
      timestampLabel: tsLabel,
      source: toDeckSourceAnchor(comment.source),
      foldedAskQuestion,
      foldedAnswerText,
      cardTone:
        foldedAskQuestion || kind === 'status' ? 'quiet' : 'substantive',
    });
  }
  return out;
}

/** 提取在当前待决提问之后用户追加的「只补充」安静留言，供 `DecisionInputBlock` 展示。 */
export function extractDecisionNotesFromComments(
  comments: readonly WorkItemCommentView[],
  activeAskCreatedAt: string | null | undefined,
  locale: Locale,
): DecisionNoteEntry[] {
  const askMs = activeAskCreatedAt ? Date.parse(activeAskCreatedAt) : NaN;
  const out: DecisionNoteEntry[] = [];
  for (const comment of comments) {
    if (comment.author_kind !== 'user') continue;
    if (comment.kind === 'ask' || comment.reply_to_comment_id) continue;
    if (Number.isFinite(askMs)) {
      const commentMs = Date.parse(comment.created_at);
      if (Number.isFinite(commentMs) && commentMs < askMs) continue;
    }
    const text =
      comment.body.trim() ||
      (comment.attachments ?? []).map(extractFilenameFromUri).join(', ');
    if (!text) continue;
    out.push({
      id: comment.id,
      author: locale === 'en' ? 'You' : '我',
      text,
      timestampLabel:
        timeOfDay(comment.created_at, locale) ||
        formatCompactAge(comment.created_at, undefined, locale),
    });
  }
  return out;
}

function extractUserInputText(content: string | InputContent[]): string {
  if (typeof content === 'string') return content.trim();
  const parts: string[] = [];
  for (const part of content) {
    if (part.type === 'input_text' && typeof part.text === 'string') {
      const trimmed = part.text.trim();
      if (trimmed) parts.push(trimmed);
    }
  }
  return parts.join('\n');
}

const EVENT_OPEN_RE = /^<event((?:\s+[\w.-]+="[^"]*")*)\s*>\s*$/;
const EVENT_KIND_ATTR_RE = /\bkind="([^"]*)"/;
const EVENT_FILE_EXTRA_RE = /^\[file\] (.+?) \((.+), (\d+) bytes\)$/;
const EVENT_CARRIED_EXTRA_RE =
  /^\[earlier message from you, sent ([^\]]+)\] ?(.*)$/;
const EVENT_SCHEDULE_EXTRA_RE = /^\[schedule\] (.+)$/;
const EVENT_SENT_BEFORE_EXTRA_RE = /^\[sent before, ([^\]]+)\] ?(.*)$/;
const EVENT_DELEGATION_EXTRA_RE = /^\[delegation (\S+) (\S+) (\S+)\]$/;
const EVENT_APPROVAL_EXTRA_RE = /^\[approval (\S+) (\S+)\]$/;

const WORK_ITEM_WAKE_SOURCE_KINDS = new Set([
  'work_item_ask_answered',
  'work_item_comment',
]);
const WORK_ITEM_WAKE_HEADER_RE =
  /^\[work_item_(?:ask_answered|comment)\]\s*(.*)$/i;
const WORK_ITEM_WAKE_ITEM_RE = /(?:^|\s)item=([^\s(]+)/i;
const WORK_ITEM_WAKE_STATUS_RE = /(?:^|\s)status=([^\s]+)/i;
const WORK_ITEM_WAKE_COMMENT_ID_RE = /(?:^|\s)comment_id=([^\s]+)/i;

/**
 * 与全仓 `workitem-wake-parser.ts` 保持严格一致的工作项协议唤醒判定：
 * - 优先按 `source_kind` 白名单守卫：`'work_item_ask_answered'` / `'work_item_comment'` 必判为唤醒；
 * - 当 `source_kind` 显式存在且属于普通通道（如 `'app'` / `'connector'`）时绝不误判，
 *   保护普通对话中用户手打 `[work_item_*]` 前缀文本；
 * - 当 `source_kind` 缺省时，仅匹配含完整结构化协议元字段（`item=` 且带 `comment_id=` 或 `status=`）的报文头。
 */
function isWorkItemWakeRecord(
  text: string,
  sourceKind?: string | null,
): boolean {
  const normalizedSource = sourceKind?.trim() || '';
  if (normalizedSource) {
    return WORK_ITEM_WAKE_SOURCE_KINDS.has(normalizedSource);
  }
  const firstLine = text.trim().split('\n')[0]?.trim() ?? '';
  const match = WORK_ITEM_WAKE_HEADER_RE.exec(firstLine);
  if (!match) return false;
  const headerRest = match[1] ?? '';
  return (
    WORK_ITEM_WAKE_ITEM_RE.test(headerRest) &&
    (WORK_ITEM_WAKE_COMMENT_ID_RE.test(headerRest) ||
      WORK_ITEM_WAKE_STATUS_RE.test(headerRest))
  );
}

function isEventProtocolExtraLine(
  line: string,
  eventKind: string | null,
): boolean {
  if (EVENT_FILE_EXTRA_RE.test(line) || EVENT_CARRIED_EXTRA_RE.test(line)) {
    return true;
  }
  if (
    eventKind === 'timer.due' &&
    (EVENT_SCHEDULE_EXTRA_RE.test(line) ||
      EVENT_SENT_BEFORE_EXTRA_RE.test(line))
  ) {
    return true;
  }
  if (eventKind === 'delegation.done' && EVENT_DELEGATION_EXTRA_RE.test(line)) {
    return true;
  }
  if (eventKind === 'approval.answered' && EVENT_APPROVAL_EXTRA_RE.test(line)) {
    return true;
  }
  return false;
}

/**
 * 解包会话记录中的 `<event kind="...">\n正文\n</event>` 协议信封（含剥离附加协议行），
 * 并按 `source_kind` 与结构化工作项唤醒规则精确过滤工作项协议唤醒：
 * - 返回 `null` 表示该条属于工作项协议唤醒，右栏纯净原话不予展示；
 * - 否则返回去除信封与附加协议行后的真实用户正文。
 */
function unwrapDeckUserMessage(
  rawText: string,
  metaEventKind?: string | null,
  sourceKind?: string | null,
): string | null {
  const normalizedMetaKind = metaEventKind?.trim().toLowerCase() ?? '';
  if (
    normalizedMetaKind.startsWith('work_item.') ||
    normalizedMetaKind.startsWith('item.')
  ) {
    return null;
  }

  const normalizedSource = sourceKind?.trim() || '';
  if (normalizedSource && WORK_ITEM_WAKE_SOURCE_KINDS.has(normalizedSource)) {
    return null;
  }

  let body = rawText.trim();
  if (!metaEventKind && isWorkItemWakeRecord(body, sourceKind)) {
    return null;
  }

  const lines = body.split('\n');
  const openMatch = EVENT_OPEN_RE.exec(lines[0] ?? '');
  if (openMatch) {
    const kindMatch = EVENT_KIND_ATTR_RE.exec(openMatch[1] ?? '');
    const attrKind = kindMatch?.[1]?.trim().toLowerCase() ?? '';
    const effectiveKind = normalizedMetaKind || attrKind || null;
    if (
      effectiveKind &&
      (effectiveKind.startsWith('work_item.') ||
        effectiveKind.startsWith('item.'))
    ) {
      return null;
    }
    let end = lines.length;
    while (end > 1 && lines[end - 1]?.trim() === '') {
      end -= 1;
    }
    const hasClose = lines[end - 1]?.trim() === '</event>';
    const inner = lines.slice(1, hasClose ? end - 1 : end);
    const bodyLines: string[] = [];
    const extractedFiles: string[] = [];
    for (const line of inner) {
      const fileMatch = EVENT_FILE_EXTRA_RE.exec(line);
      if (fileMatch?.[2]) {
        extractedFiles.push(fileMatch[2]);
        continue;
      }
      if (isEventProtocolExtraLine(line, effectiveKind)) {
        continue;
      }
      bodyLines.push(line);
    }
    body = bodyLines.join('\n').trim();
    if (!metaEventKind && isWorkItemWakeRecord(body, sourceKind)) {
      return null;
    }
    if (!body && extractedFiles.length > 0) {
      return extractedFiles.join(', ');
    }
  }

  return body || null;
}

/** 判断工具调用是否属于工作项内部读写工具（右栏纯净对话需彻底过滤）。 */
function isWorkItemToolCallName(name: string): boolean {
  const lower = name.trim().toLowerCase();
  return lower.startsWith('item_') || lower.startsWith('work_item_');
}

function extractAskUserQuestionFromArgs(rawArgs: string): string | null {
  if (!rawArgs.trim()) return null;
  try {
    const parsed: unknown = JSON.parse(rawArgs);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return null;
    }
    const obj = parsed as Record<string, unknown>;
    if (typeof obj.question === 'string' && obj.question.trim()) {
      return obj.question.trim();
    }
    if (typeof obj.prompt === 'string' && obj.prompt.trim()) {
      return obj.prompt.trim();
    }
  } catch {
    // 非法 JSON 参数直接忽略并走兜底文案
  }
  return null;
}

function classifyProcessToolCall(name: string): 'read' | 'cmd' | 'other' {
  const lower = name.trim().toLowerCase();
  if (
    lower === 'read' ||
    lower === 'read_file' ||
    lower === 'view_file' ||
    lower === 'glob' ||
    lower === 'grep' ||
    lower === 'search' ||
    lower === 'find'
  ) {
    return 'read';
  }
  if (
    lower === 'bash' ||
    lower === 'shell' ||
    lower === 'run_command' ||
    lower === 'exec'
  ) {
    return 'cmd';
  }
  return 'other';
}

interface PendingProcessBucket {
  firstNodeId: string;
  firstSeq: number;
  runId: string | null;
  timestampLabel?: string;
  thoughtCount: number;
  readCount: number;
  cmdCount: number;
  otherCount: number;
  details: string[];
}

function flushProcessBucket(
  bucket: PendingProcessBucket | null,
  locale: Locale,
  out: DeckTranscriptMessage[],
): null {
  if (!bucket) return null;
  const segments: string[] = [];
  if (bucket.thoughtCount > 0) {
    segments.push(locale === 'en' ? 'Thought' : '已思考');
  }
  if (bucket.readCount > 0) {
    segments.push(
      locale === 'en'
        ? bucket.readCount === 1
          ? 'Read 1 file'
          : `Read ${bucket.readCount} files`
        : `读取了 ${bucket.readCount} 个文件`,
    );
  }
  if (bucket.cmdCount > 0) {
    segments.push(
      locale === 'en'
        ? bucket.cmdCount === 1
          ? 'Ran 1 command'
          : `Ran ${bucket.cmdCount} commands`
        : `运行了 ${bucket.cmdCount} 条命令`,
    );
  }
  if (bucket.otherCount > 0) {
    segments.push(
      locale === 'en'
        ? bucket.otherCount === 1
          ? 'Ran 1 tool'
          : `Ran ${bucket.otherCount} tools`
        : `执行了 ${bucket.otherCount} 项操作`,
    );
  }
  if (segments.length === 0) return null;

  out.push({
    id: `proc:${bucket.firstNodeId}:${bucket.firstSeq}`,
    nodeId: bucket.firstNodeId,
    seq: bucket.firstSeq,
    runId: bucket.runId,
    role: 'process',
    content: segments.join(' · '),
    timestampLabel: bucket.timestampLabel,
    processDetails: bucket.details.length > 0 ? bucket.details : undefined,
  });
  return null;
}

/** 合并并按 `seq` 升序去重会话记录切片（用于顶部「加载更早」与底部「加载后续」分页拼接）。 */
export function mergeSessionRecordLines(
  existing: readonly RecordLine[],
  incoming: readonly RecordLine[],
): RecordLine[] {
  const bySeq = new Map<number, RecordLine>();
  for (const rec of existing) {
    bySeq.set(rec.seq, rec);
  }
  for (const rec of incoming) {
    bySeq.set(rec.seq, rec);
  }
  return Array.from(bySeq.values()).sort((a, b) => a.seq - b.seq);
}

/**
 * 将控制面 `GET /v1/sessions/{sid}/records` 返回的 `RecordLine[]` 投影为右栏纯净只读原话切片：
 * - 彻底过滤所有任务生命周期 `system.notice`（`session.activity` 创建任务 / 状态流转）、`item_*` 工具调用
 *   与 `[work_item_comment]` / `[work_item_ask_answered]` 协议唤醒头；
 * - 仅保留真实 `user` / `assistant` 消息、极轻可折叠过程摘要（`process`）与待决态 `needs_you_anchor` 锚点条；
 * - 完整保留 `nodeId` / `seq` / `runId`，支持 `resolveAnchoredTranscriptMessageIds` 精确标框与 1.6s 高亮。
 */
export function mapRecordLinesToDeckMessages(
  records: readonly RecordLine[],
  locale: Locale,
  anchor?: DeckSourceAnchor | null,
  pendingQuestionPrompt?: string | null,
): DeckTranscriptMessage[] {
  const out: DeckTranscriptMessage[] = [];
  const sorted = [...records].sort((a, b) => a.seq - b.seq);
  const activePrompt = pendingQuestionPrompt?.trim() || null;

  // 仅当任务真实处于待决态（activePrompt 非空）时定位唯一待决 ask_user 节点：
  // 命中 anchor 时锁定该锚点节点，否则锁定最后一条 ask_user，彻底避免已完成任务或多轮历史提问误标「等你处理」
  let targetNeedsYouAskSeq: number | null = null;
  if (activePrompt) {
    let lastAskSeq: number | null = null;
    for (const rec of sorted) {
      if (rec.kind !== 'item') continue;
      if (
        rec.data.item.type === 'function_call' &&
        rec.data.item.name === 'ask_user'
      ) {
        const recNodeId = rec.node_id?.trim() || `seq-${rec.seq}`;
        if (anchor && (anchor.nodeId === recNodeId || anchor.seq === rec.seq)) {
          targetNeedsYouAskSeq = rec.seq;
          break;
        }
        lastAskSeq = rec.seq;
      }
    }
    if (targetNeedsYouAskSeq === null) {
      targetNeedsYouAskSeq = lastAskSeq;
    }
  }

  let processBucket: PendingProcessBucket | null = null;

  for (const rec of sorted) {
    // 彻底过滤任务生命周期与系统通知灰条
    if (rec.kind !== 'item') {
      continue;
    }

    const nodeId = rec.node_id?.trim() || `seq-${rec.seq}`;
    const timestampLabel = rec.created_at
      ? timeOfDay(rec.created_at, locale)
      : undefined;
    const { item, meta } = rec.data;
    const runId = rec.run_id ?? (meta.run_id || null);
    const itemTs =
      timestampLabel || (meta.at ? timeOfDay(meta.at, locale) : undefined);

    if (item.type === 'message' && item.role === 'user') {
      const rawText = extractUserInputText(item.content);
      const cleanUserText = unwrapDeckUserMessage(
        rawText,
        meta.event?.kind,
        rec.source_kind,
      );
      if (!cleanUserText) continue;
      processBucket = flushProcessBucket(processBucket, locale, out);
      out.push({
        id: `${nodeId}:${rec.seq}`,
        nodeId,
        seq: rec.seq,
        runId,
        role: 'user',
        content: cleanUserText,
        timestampLabel: itemTs,
      });
      continue;
    }

    if (item.type === 'message') {
      const textParts: string[] = [];
      for (const block of item.content) {
        if (block.type === 'output_text' && block.text.trim()) {
          textParts.push(block.text);
        } else if (block.type === 'refusal' && block.refusal.trim()) {
          textParts.push(block.refusal);
        }
      }
      const joined = textParts.join('\n\n').trim();
      if (!joined) continue;
      processBucket = flushProcessBucket(processBucket, locale, out);
      out.push({
        id: `${nodeId}:${rec.seq}`,
        nodeId,
        seq: rec.seq,
        runId,
        role: 'assistant',
        content: joined,
        timestampLabel: itemTs,
      });
      continue;
    }

    if (item.type === 'reasoning') {
      if (!processBucket || processBucket.runId !== runId) {
        flushProcessBucket(processBucket, locale, out);
        processBucket = {
          firstNodeId: nodeId,
          firstSeq: rec.seq,
          runId,
          timestampLabel: itemTs,
          thoughtCount: 0,
          readCount: 0,
          cmdCount: 0,
          otherCount: 0,
          details: [],
        };
      }
      processBucket.thoughtCount += 1;
      continue;
    }

    if (item.type === 'function_call') {
      if (isWorkItemToolCallName(item.name)) {
        continue;
      }

      if (item.name === 'ask_user') {
        if (activePrompt !== null && rec.seq === targetNeedsYouAskSeq) {
          const extractedPrompt = extractAskUserQuestionFromArgs(
            item.arguments,
          );
          processBucket = flushProcessBucket(processBucket, locale, out);
          out.push({
            id: `${nodeId}:${rec.seq}`,
            nodeId,
            seq: rec.seq,
            runId,
            role: 'needs_you_anchor',
            content: extractedPrompt || activePrompt,
            timestampLabel: itemTs,
          });
        }
        continue;
      }

      if (!processBucket || processBucket.runId !== runId) {
        flushProcessBucket(processBucket, locale, out);
        processBucket = {
          firstNodeId: nodeId,
          firstSeq: rec.seq,
          runId,
          timestampLabel: itemTs,
          thoughtCount: 0,
          readCount: 0,
          cmdCount: 0,
          otherCount: 0,
          details: [],
        };
      }
      const bucketKind = classifyProcessToolCall(item.name);
      if (bucketKind === 'read') processBucket.readCount += 1;
      else if (bucketKind === 'cmd') processBucket.cmdCount += 1;
      else processBucket.otherCount += 1;
      processBucket.details.push(item.name);
    }
  }

  flushProcessBucket(processBucket, locale, out);
  return out;
}

/** 构造提交到全局一叠队列的统一 6 类待拍板卡摘要（与全站注意力漏斗计数严格 1:1 恒等）。 */
export function mapAttentionItemToDeckSummary(
  entry: AttentionItem,
  botsById: ReadonlyMap<string, Bot>,
  locale: Locale = 'zh-CN',
): DeckItem | null {
  const waitMs = Date.parse(entry.waitingSince);
  const bot = botsById.get(entry.botId);

  if (entry.kind === 'work_item' && entry.workItem) {
    const wi = entry.workItem;
    const botName = stripLeadingAtPrefix(
      bot?.name || entry.botName || wi.owner_bot_name || entry.botId,
    );
    const { originBotName, depth } = resolveLineageOrigin({
      ownerBotId: entry.botId,
      inboxItem: entry.inboxItem,
      workItem: wi,
      botsById,
    });
    return {
      id: entry.deckTargetId,
      kind: 'work_item',
      inboxKind: entry.inboxKind,
      inboxItem: entry.inboxItem,
      lineageText: buildDeckLineageText({
        botName,
        originBotName,
        depth,
        locale,
      }),
      workItemTitle: wi.title || null,
      internalRefId: entry.inboxId ?? wi.id,
      title: wi.title || entry.title,
      doneMeans: wi.done_means || null,
      status: mapWorkItemStatusToDeck(
        wi.status,
        Math.max(wi.pending_inbox_count, 1),
      ),
      waitStartedAt: Number.isFinite(waitMs) ? waitMs : null,
      waitLabel: formatCompactAge(entry.waitingSince, undefined, locale),
      bot: {
        id: bot?.id ?? entry.botId,
        name: botName,
        avatar: bot?.avatar_ref ?? null,
      },
      sessionId: entry.sessionId ?? wi.session_id ?? null,
      activities: [],
      question: null,
      sourceExcerpt: null,
    };
  }

  if (entry.kind === 'inbox' && entry.inboxItem) {
    const inbox = entry.inboxItem;
    const botName = stripLeadingAtPrefix(
      bot?.name || entry.botName || inbox.bot_id || entry.botId,
    );
    const { originBotName, depth } = resolveLineageOrigin({
      ownerBotId: inbox.bot_id || entry.botId,
      inboxItem: inbox,
      workItem: entry.workItem,
      botsById,
    });
    return {
      id: entry.deckTargetId,
      kind: 'inbox_item',
      inboxKind: inbox.kind,
      inboxItem: inbox,
      lineageText: buildDeckLineageText({
        botName,
        originBotName,
        depth,
        locale,
      }),
      workItemTitle: entry.workItem?.title ?? null,
      internalRefId: inbox.id,
      title: entry.title || inbox.title || inbox.summary || inbox.id,
      doneMeans: entry.workItem?.done_means ?? null,
      status: inbox.state === 'pending' ? 'needs_you' : 'done',
      waitStartedAt: Number.isFinite(waitMs) ? waitMs : null,
      waitLabel: formatCompactAge(entry.waitingSince, undefined, locale),
      bot: {
        id: bot?.id ?? inbox.bot_id,
        name: botName,
        avatar: bot?.avatar_ref ?? null,
      },
      sessionId: entry.sessionId ?? inbox.session_id ?? null,
      activities: [],
      question: null,
      sourceExcerpt: null,
    };
  }

  return null;
}

export interface BuildLiveInboxDeckItemParams {
  targetId: string;
  inboxItem: InboxItem;
  linkedWorkItem?: WorkItemDetailView | WorkItemView | null;
  comments?: readonly WorkItemCommentView[];
  botsById: ReadonlyMap<string, Bot>;
  sourceExcerpt: DeckSourceExcerpt | null;
  locale: Locale;
  clockNow: number;
  submitPhase?: DecisionSubmitPhase;
  errorMessage?: string | null;
  conflictResolution?: DecisionConflictResolution | null;
  resolvedAnswer?: string | null;
  localNotes?: readonly DecisionNoteEntry[];
}

/** 将任意 6 类独立/并发待拍板 `InboxItem` 拼装为完整 `DeckItem`（双栏对照 + Sticky 底栏）。 */
export function buildLiveInboxDeckItem({
  targetId,
  inboxItem,
  linkedWorkItem = null,
  comments = [],
  botsById,
  sourceExcerpt,
  locale,
  clockNow,
  submitPhase,
  errorMessage = null,
  conflictResolution = null,
  resolvedAnswer = null,
  localNotes = [],
}: BuildLiveInboxDeckItemParams): DeckItem {
  const ownerBot = botsById.get(inboxItem.bot_id);
  const botName = stripLeadingAtPrefix(
    ownerBot?.name ||
      (linkedWorkItem?.owner_bot_id === inboxItem.bot_id
        ? linkedWorkItem.owner_bot_name
        : '') ||
      inboxItem.bot_id,
  );
  const botRef: DeckBotRef = {
    id: ownerBot?.id ?? inboxItem.bot_id,
    name: botName,
    avatar: ownerBot?.avatar_ref ?? null,
  };
  const { originBotName, depth } = resolveLineageOrigin({
    ownerBotId: inboxItem.bot_id,
    inboxItem,
    workItem: linkedWorkItem,
    botsById,
  });
  const lineageText = buildDeckLineageText({
    botName,
    originBotName,
    depth,
    locale,
  });

  const isPending =
    inboxItem.state === 'pending' &&
    resolvedAnswer === null &&
    submitPhase !== 'conflict';
  const status: DeckItemStatus = isPending ? 'needs_you' : 'done';
  const waitStartedAt = Date.parse(inboxItem.created_at);
  const waitLabel =
    status === 'needs_you'
      ? elapsed(inboxItem.created_at, clockNow, locale) ||
        formatCompactAge(inboxItem.created_at, clockNow, locale)
      : formatCompactAge(
          inboxItem.resolved_at || inboxItem.created_at,
          clockNow,
          locale,
        );

  const resources =
    linkedWorkItem && isDetailView(linkedWorkItem)
      ? mapWorkItemResources(linkedWorkItem, locale)
      : { attachments: [], swarmLinks: [] };

  const activities =
    comments.length > 0
      ? mapCommentsToDeckActivities(
          comments,
          botsById,
          locale,
          linkedWorkItem?.active_ask?.comment_id ?? null,
        )
      : [];

  let question: DeckDecisionQuestion | null = null;
  if (inboxItem.kind === 'choice') {
    const options: DecisionOption[] = parseChoiceOptions(inboxItem.payload).map(
      (opt) => ({
        id: opt.id,
        label: opt.label,
        recommended: opt.recommended,
      }),
    );
    const multiSelect = isChoiceMultiSelect(inboxItem.payload);
    const prompt = extractChoiceQuestionTitle(
      inboxItem,
      linkedWorkItem?.title || inboxItem.title || inboxItem.summary,
    );
    const rawContext = inboxItem.summary.trim();
    const description = rawContext && rawContext !== prompt ? rawContext : null;
    const serverNotes = extractDecisionNotesFromComments(
      comments,
      inboxItem.created_at,
      locale,
    );
    const mergedNotes: DecisionNoteEntry[] = [...serverNotes];
    const seenNoteTexts = new Set(serverNotes.map((n) => n.text));
    for (const localNote of localNotes) {
      if (!seenNoteTexts.has(localNote.text)) {
        mergedNotes.push(localNote);
      }
    }
    const contextAttachments = extractDeckContextAttachments(inboxItem.payload);
    const serverResolvedAnswer =
      inboxItem.state !== 'pending'
        ? formatChoiceAnswerLabel(
            inboxItem,
            approvalStatusOf(inboxItem),
            locale,
          )
        : null;

    question = {
      askId: inboxItem.id,
      prompt,
      description,
      options: options.length > 0 ? options : undefined,
      multiSelect,
      shortcutsEnabled: true,
      contextAttachments:
        contextAttachments.length > 0 ? contextAttachments : undefined,
      notes: mergedNotes.length > 0 ? mergedNotes : undefined,
      submitPhase,
      errorMessage,
      conflictResolution,
      resolvedAnswer: resolvedAnswer ?? serverResolvedAnswer,
    };
  }

  return {
    id: targetId,
    kind: 'inbox_item',
    inboxKind: inboxItem.kind,
    inboxItem,
    lineageText,
    workItemTitle: linkedWorkItem?.title ?? null,
    internalRefId: inboxItem.id,
    title:
      inboxItem.title.trim() ||
      inboxItem.summary.trim() ||
      linkedWorkItem?.title ||
      inboxItem.kind,
    doneMeans: linkedWorkItem?.done_means || null,
    status,
    waitStartedAt: Number.isFinite(waitStartedAt) ? waitStartedAt : null,
    waitLabel: waitLabel || null,
    bot: botRef,
    sessionId:
      sourceExcerpt?.sessionId ??
      inboxItem.session_id ??
      linkedWorkItem?.session_id ??
      null,
    sessionTitle: sourceExcerpt?.sessionTitle ?? null,
    attachments:
      resources.attachments.length > 0 ? resources.attachments : undefined,
    swarmLinks:
      resources.swarmLinks.length > 0 ? resources.swarmLinks : undefined,
    activities,
    question,
    sourceExcerpt,
  };
}

export interface BuildLiveDeckItemParams {
  item: WorkItemDetailView | WorkItemView;
  comments: readonly WorkItemCommentView[];
  activeChoiceInbox: InboxItem | null;
  hasCommandApprovalOnly: boolean;
  botsById: ReadonlyMap<string, Bot>;
  sourceExcerpt: DeckSourceExcerpt | null;
  locale: Locale;
  clockNow: number;
  submitPhase?: DecisionSubmitPhase;
  errorMessage?: string | null;
  conflictResolution?: DecisionConflictResolution | null;
  resolvedAnswer?: string | null;
  localNotes?: readonly DecisionNoteEntry[];
}

function isDetailView(
  item: WorkItemDetailView | WorkItemView,
): item is WorkItemDetailView {
  return 'links' in item && Array.isArray(item.links);
}

/**
 * 将实时控制面工作项详情、评论时间线、活跃 choice 审批与右栏原话切片拼装为完整 `DeckItem`。
 */
export function buildLiveDeckItem({
  item,
  comments,
  activeChoiceInbox,
  hasCommandApprovalOnly,
  botsById,
  sourceExcerpt,
  locale,
  clockNow,
  submitPhase,
  errorMessage = null,
  conflictResolution = null,
  resolvedAnswer = null,
  localNotes = [],
}: BuildLiveDeckItemParams): DeckItem {
  const ownerBot = botsById.get(item.owner_bot_id);
  const botRef: DeckBotRef = {
    id: ownerBot?.id ?? item.owner_bot_id,
    name: stripLeadingAtPrefix(
      ownerBot?.name || item.owner_bot_name || item.owner_bot_id,
    ),
    avatar: ownerBot?.avatar_ref ?? null,
  };

  const pendingChoiceCount =
    activeChoiceInbox && activeChoiceInbox.state === 'pending' ? 1 : 0;
  const status = mapWorkItemStatusToDeck(item.status, pendingChoiceCount);
  const waitAnchorIso = item.waiting_since || item.created_at;
  const waitStartedAt = Date.parse(waitAnchorIso);
  const waitLabel =
    status === 'needs_you' && waitAnchorIso
      ? elapsed(waitAnchorIso, clockNow, locale) ||
        formatCompactAge(waitAnchorIso, clockNow, locale)
      : formatCompactAge(item.updated_at, clockNow, locale);

  const resources = isDetailView(item)
    ? mapWorkItemResources(item, locale)
    : { attachments: [], swarmLinks: [] };

  const activities = mapCommentsToDeckActivities(
    comments,
    botsById,
    locale,
    item.active_ask?.comment_id ?? null,
  );

  // 组装决策提问区：严格隔离高危命令授权（cmd 留在原会话）
  let question: DeckDecisionQuestion | null = null;
  if (
    !hasCommandApprovalOnly &&
    (status === 'needs_you' ||
      resolvedAnswer !== null ||
      submitPhase === 'conflict')
  ) {
    const ask = item.active_ask ?? null;
    const inboxOptions: DecisionOption[] = activeChoiceInbox
      ? parseChoiceOptions(activeChoiceInbox.payload).map((opt) => ({
          id: opt.id,
          label: opt.label,
          recommended: opt.recommended,
        }))
      : [];
    const askOptions: DecisionOption[] =
      ask?.options.map((opt) => ({
        id: opt.id,
        label: opt.label,
        recommended: opt.recommended,
      })) ?? [];
    const options = inboxOptions.length > 0 ? inboxOptions : askOptions;

    const multiSelect = activeChoiceInbox
      ? isChoiceMultiSelect(activeChoiceInbox.payload)
      : Boolean(ask?.multi_select);

    const prompt =
      (activeChoiceInbox
        ? extractChoiceQuestionTitle(
            activeChoiceInbox,
            ask?.question || item.title,
          )
        : ask?.question.trim()) ||
      item.waiting_note?.trim() ||
      item.title;

    const rawContext =
      activeChoiceInbox?.summary.trim() || item.waiting_note?.trim() || '';
    const description = rawContext && rawContext !== prompt ? rawContext : null;

    const serverNotes = extractDecisionNotesFromComments(
      comments,
      ask?.created_at ?? activeChoiceInbox?.created_at,
      locale,
    );
    const mergedNotes: DecisionNoteEntry[] = [...serverNotes];
    const seenNoteTexts = new Set(serverNotes.map((n) => n.text));
    for (const localNote of localNotes) {
      if (!seenNoteTexts.has(localNote.text)) {
        mergedNotes.push(localNote);
      }
    }

    const contextAttachments = extractDeckContextAttachments(
      activeChoiceInbox?.payload,
    );

    const serverResolvedAnswer =
      activeChoiceInbox && activeChoiceInbox.state !== 'pending'
        ? formatChoiceAnswerLabel(
            activeChoiceInbox,
            approvalStatusOf(activeChoiceInbox),
            locale,
          )
        : null;

    question = {
      askId:
        activeChoiceInbox?.id ??
        ask?.inbox_item_id ??
        ask?.comment_id ??
        `ask-${item.id}`,
      prompt,
      description,
      options: options.length > 0 ? options : undefined,
      multiSelect,
      shortcutsEnabled: true,
      contextAttachments:
        contextAttachments.length > 0 ? contextAttachments : undefined,
      notes: mergedNotes.length > 0 ? mergedNotes : undefined,
      submitPhase,
      errorMessage,
      conflictResolution,
      resolvedAnswer: resolvedAnswer ?? serverResolvedAnswer,
    };
  }

  const { originBotName, depth } = resolveLineageOrigin({
    ownerBotId: activeChoiceInbox?.bot_id || item.owner_bot_id,
    inboxItem: activeChoiceInbox,
    workItem: item,
    botsById,
  });
  const lineageText = buildDeckLineageText({
    botName: botRef.name,
    originBotName,
    depth,
    locale,
  });

  return {
    id: item.id,
    kind: 'work_item',
    inboxKind:
      activeChoiceInbox?.kind ??
      (status === 'needs_you' ? 'choice' : undefined),
    inboxItem: activeChoiceInbox,
    lineageText,
    workItemTitle: item.title,
    internalRefId: activeChoiceInbox?.id ?? item.id,
    title: item.title,
    doneMeans: item.done_means || null,
    status,
    waitStartedAt: Number.isFinite(waitStartedAt) ? waitStartedAt : null,
    waitLabel: waitLabel || null,
    bot: botRef,
    sessionId:
      sourceExcerpt?.sessionId ??
      activeChoiceInbox?.session_id ??
      item.session_id ??
      null,
    sessionTitle: sourceExcerpt?.sessionTitle ?? null,
    attachments:
      resources.attachments.length > 0 ? resources.attachments : undefined,
    swarmLinks:
      resources.swarmLinks.length > 0 ? resources.swarmLinks : undefined,
    activities,
    question,
    sourceExcerpt,
  };
}

// ---- 按 `item:<id>` 持久化一叠未提交草稿（内存 + sessionStorage 双保底） ----

let memoryDeckDrafts: Record<string, DeckDraftRecord> = {};

function hasControlChar(value: string): boolean {
  for (let idx = 0; idx < value.length; idx += 1) {
    const code = value.charCodeAt(idx);
    if (code <= 0x1f || code === 0x7f) return true;
  }
  return false;
}

function sanitizeStoredAttachments(rawList: unknown): DeckUploadedAttachment[] {
  if (!Array.isArray(rawList)) return [];
  const out: DeckUploadedAttachment[] = [];
  for (const entry of rawList) {
    if (!entry || typeof entry !== 'object' || Array.isArray(entry)) continue;
    const obj = entry as Record<string, unknown>;
    const id = typeof obj.id === 'string' ? obj.id.trim() : '';
    const name = typeof obj.name === 'string' ? obj.name.trim() : '';
    if (!id || !name) continue;
    const kind: DecisionAttachment['kind'] =
      obj.kind === 'pr' || obj.kind === 'link' ? obj.kind : 'file';
    const meta =
      typeof obj.meta === 'string' && obj.meta.trim()
        ? obj.meta.trim()
        : undefined;
    const rawUri = typeof obj.uri === 'string' ? obj.uri.trim() : '';
    // 拒绝控制字符或危险协议注入，仅允许受控附件路径或安全 URI
    const safeUri =
      rawUri &&
      !hasControlChar(rawUri) &&
      !/^(?:javascript|data|vbscript|file):/i.test(rawUri)
        ? rawUri
        : undefined;
    out.push({
      id,
      name,
      kind,
      removable: true,
      ...(meta ? { meta } : {}),
      ...(safeUri ? { uri: safeUri } : {}),
    });
  }
  return out;
}

function parseStoredDraftMap(
  raw: string | null,
): Record<string, DeckDraftRecord> {
  if (!raw) return {};
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return {};
    }
    const clean: Record<string, DeckDraftRecord> = {};
    for (const [key, val] of Object.entries(
      parsed as Record<string, unknown>,
    )) {
      if (
        !key.startsWith('item:') ||
        !val ||
        typeof val !== 'object' ||
        Array.isArray(val)
      ) {
        continue;
      }
      const obj = val as Partial<DeckDraftRecord>;
      clean[key] = {
        mode: obj.mode === 'note' ? 'note' : 'decide',
        text: typeof obj.text === 'string' ? obj.text : '',
        selectedOptionIds: Array.isArray(obj.selectedOptionIds)
          ? obj.selectedOptionIds.filter(
              (s): s is string => typeof s === 'string',
            )
          : [],
        attachments: sanitizeStoredAttachments(obj.attachments),
        followUpText:
          typeof obj.followUpText === 'string' ? obj.followUpText : '',
        followUpAttachments: sanitizeStoredAttachments(obj.followUpAttachments),
      };
    }
    return clean;
  } catch {
    return {};
  }
}

export function loadPersistedDeckDrafts(): Record<string, DeckDraftRecord> {
  if (typeof window !== 'undefined') {
    try {
      const stored = window.sessionStorage.getItem(DECK_DRAFT_STORAGE_KEY);
      if (stored !== null) {
        memoryDeckDrafts = parseStoredDraftMap(stored);
      }
    } catch {
      // sessionStorage 不可用时回退内存字典
    }
  }
  return { ...memoryDeckDrafts };
}

function persistDraftMap(nextMap: Record<string, DeckDraftRecord>): void {
  memoryDeckDrafts = nextMap;
  if (typeof window !== 'undefined') {
    try {
      window.sessionStorage.setItem(
        DECK_DRAFT_STORAGE_KEY,
        JSON.stringify(nextMap),
      );
    } catch {
      // 忽略私有模式或配额超限异常
    }
  }
}

export function savePersistedDeckDraft(
  itemId: string,
  draft: DeckDraftRecord,
): Record<string, DeckDraftRecord> {
  const nextMap = writeDeckDraft(memoryDeckDrafts, itemId, draft);
  persistDraftMap(nextMap);
  return nextMap;
}

export function removePersistedDeckDraft(
  itemId: string,
): Record<string, DeckDraftRecord> {
  const nextMap = clearDeckDraft(memoryDeckDrafts, itemId);
  persistDraftMap(nextMap);
  return nextMap;
}

export function readPersistedDeckDraft(itemId: string | null): DeckDraftRecord {
  if (!itemId) return createEmptyDeckDraft();
  const key = makeDeckDraftKey(itemId);
  if (!Object.hasOwn(memoryDeckDrafts, key)) {
    loadPersistedDeckDrafts();
  }
  return readDeckDraft(memoryDeckDrafts, itemId);
}

/** 仅用于测试重置模块级草稿缓存。 */
export function resetPersistedDeckDrafts(): void {
  memoryDeckDrafts = {};
  if (typeof window !== 'undefined') {
    try {
      window.sessionStorage.removeItem(DECK_DRAFT_STORAGE_KEY);
    } catch {
      // ignore
    }
  }
}
