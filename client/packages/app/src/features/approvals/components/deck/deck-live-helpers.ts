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
  type DeckDependency,
  type DeckDraftRecord,
  type DeckItem,
  type DeckItemStatus,
  type DeckSourceAnchor,
  type DeckSourceExcerpt,
  type DeckSubtask,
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
  formatWorkItemNum,
  timeOfDay,
} from '@/utils/format';
import { formatSessionActivitySummary } from '@/utils/session-activity';

/** 持久化 `item:<id>` 一叠草稿使用的 `sessionStorage` 键名。 */
const DECK_DRAFT_STORAGE_KEY = 'ello.deck.drafts.v1';

/** 携带后端持久化 URI 的一叠草稿附件。 */
export interface DeckUploadedAttachment extends DecisionAttachment {
  uri?: string;
}

/** 严禁进入一叠决策表单的高危命令/接管审批种类（必须留在原会话 `.security-surface` 处理）。 */
const COMMAND_APPROVAL_INBOX_KINDS = new Set<string>([
  'cmd',
  'browser_write',
  'computer_foreground',
]);

/** 判断收件箱卡片是否属于严禁进一叠的命令/写入授权审批。 */
export function isCommandApprovalInboxKind(
  kind: string | null | undefined,
): boolean {
  return typeof kind === 'string' && COMMAND_APPROVAL_INBOX_KINDS.has(kind);
}

/** 判断异常是否属于幂等键请求体不匹配（`409 IDEMPOTENCY_CONFLICT`），严禁误判为「他端已答」。 */
export function isIdempotencyConflictError(reason: unknown): boolean {
  return reason instanceof ApiError && reason.code === 'IDEMPOTENCY_CONFLICT';
}

/** 构造结构安全的幂等请求指纹（`JSON.stringify` 避免分隔符碰撞）。 */
export function buildDecisionIdempotencyFingerprint(
  parts: readonly unknown[],
): string {
  return JSON.stringify(parts);
}

/** 判断异常是否属于业务 409 冲突（已被他端作答或乐观锁版本冲突；显式排除 `IDEMPOTENCY_CONFLICT`）。 */
export function isDeckConflictError(reason: unknown): boolean {
  if (isIdempotencyConflictError(reason)) return false;
  if (isConflict(reason)) return true;
  if (reason instanceof ApiError) {
    return (
      reason.status === 409 ||
      reason.code === 'INBOX_ALREADY_RESOLVED' ||
      reason.code === 'REVISION_CONFLICT' ||
      reason.code === 'B2013' ||
      reason.code === 'A0010'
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

/** 将 `WorkItemDetailView` 的上下游依赖（含双向 `dependents` 与 `title`/`status`）映射为 `DeckDependency[]`。 */
export function mapWorkItemDependencies(
  detail: WorkItemDetailView,
): DeckDependency[] {
  const out: DeckDependency[] = [];
  const seen = new Set<string>();

  for (const dep of detail.dependencies) {
    const peerId = dep.depends_on_item_id;
    const key = `blocked_by:${peerId}`;
    if (!peerId || seen.has(key)) continue;
    seen.add(key);
    out.push({
      id: `dep-${peerId}`,
      title: dep.title?.trim() || formatWorkItemNum(peerId),
      status: dep.status ? mapWorkItemStatusToDeck(dep.status, 0) : 'waiting',
      relation: 'blocked_by',
      targetItemId: peerId,
    });
  }

  for (const rev of detail.dependents ?? []) {
    const peerId = rev.item_id;
    const key = `blocks:${peerId}`;
    if (!peerId || seen.has(key)) continue;
    seen.add(key);
    out.push({
      id: `dep-blocks-${peerId}`,
      title: rev.title?.trim() || formatWorkItemNum(peerId),
      status: rev.status ? mapWorkItemStatusToDeck(rev.status, 0) : 'waiting',
      relation: 'blocks',
      targetItemId: peerId,
    });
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
        label: link.label.trim() || link.target_ref,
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

  // `swarm_id` 芯片回退（若 links 中未单独列 Swarm 关联）
  const swarmRef = detail.swarm_id?.trim() || detail.swarm_task_id?.trim();
  if (swarmRef && swarmLinks.length === 0) {
    const key = `swarm:${swarmRef}`;
    if (!seenAttachmentKeys.has(key)) {
      seenAttachmentKeys.add(key);
      attachments.push({
        id: `swarm-${swarmRef}`,
        name: `Swarm ${formatWorkItemNum(swarmRef)}`,
        kind: 'swarm',
        meta: detail.swarm_task_id ? detail.swarm_task_id : undefined,
      });
    }
  }

  return { attachments, swarmLinks };
}

/** 将工作项评论列表映射为「经过（Activity）」时间线条目（保留 `source` 供右栏 1.6s 高亮定位）。 */
export function mapCommentsToDeckActivities(
  comments: readonly WorkItemCommentView[],
  botsById: ReadonlyMap<string, Bot>,
  locale: Locale,
): DeckActivityEntry[] {
  const out: DeckActivityEntry[] = [];
  for (const comment of comments) {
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

    const attachmentSuffix =
      comment.attachments && comment.attachments.length > 0
        ? comment.attachments.map(extractFilenameFromUri).join(', ')
        : '';
    const trimmedBody = comment.body.trim();
    const displayText =
      trimmedBody && attachmentSuffix
        ? `${trimmedBody} (${attachmentSuffix})`
        : trimmedBody ||
          comment.ask?.question.trim() ||
          attachmentSuffix ||
          (locale === 'en' ? 'Updated work item' : '更新了工作项');

    const tsLabel =
      timeOfDay(comment.created_at, locale) ||
      formatCompactAge(comment.created_at, undefined, locale);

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

function cleanProtocolHeaderFromUserText(
  text: string,
  locale: Locale,
): {
  role: 'user' | 'activity';
  content: string;
} {
  const trimmed = text.trim();
  if (trimmed.startsWith('[work_item_ask_answered]')) {
    const lines = trimmed.split('\n').slice(1).join(' ').trim();
    return {
      role: 'activity',
      content:
        lines ||
        (locale === 'en' ? 'Answered work item question' : '已回答工作项提问'),
    };
  }
  if (trimmed.startsWith('[work_item_comment]')) {
    const lines = trimmed.split('\n').slice(1).join(' ').trim();
    return {
      role: 'activity',
      content:
        lines ||
        (locale === 'en' ? 'Commented on work item' : '补充了工作项留言'),
    };
  }
  return { role: 'user', content: trimmed };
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
 * 将控制面 `GET /v1/sessions/{sid}/records` 返回的 `RecordLine[]` 投影为右栏 `DeckReadonlyTranscript` 消息切片：
 * - 完整保留 `nodeId` / `seq` / `runId`，支持 `resolveAnchoredTranscriptMessageIds` 精确标框与 1.6s 高亮；
 * - 助手文本交由 `DeckMarkdown` 安全排版渲染；
 * - 将协议唤醒头与系统通知归一为紧凑 `activity` 行，保持原话窗口清爽。
 */
export function mapRecordLinesToDeckMessages(
  records: readonly RecordLine[],
  locale: Locale,
  anchor?: DeckSourceAnchor | null,
): DeckTranscriptMessage[] {
  const out: DeckTranscriptMessage[] = [];
  const sorted = [...records].sort((a, b) => a.seq - b.seq);

  for (const rec of sorted) {
    const nodeId = rec.node_id?.trim() || `seq-${rec.seq}`;
    const timestampLabel = rec.created_at
      ? timeOfDay(rec.created_at, locale)
      : undefined;

    if (rec.kind === 'item') {
      const { item, meta } = rec.data;
      const runId = rec.run_id ?? (meta.run_id || null);
      const itemTs =
        timestampLabel || (meta.at ? timeOfDay(meta.at, locale) : undefined);

      if (item.type === 'message' && item.role === 'user') {
        const rawText = extractUserInputText(item.content);
        if (!rawText) continue;
        const cleaned = cleanProtocolHeaderFromUserText(rawText, locale);
        out.push({
          id: `${nodeId}:${rec.seq}`,
          nodeId,
          seq: rec.seq,
          runId,
          role: cleaned.role,
          content: cleaned.content,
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

      // 若锚点精确落在某条工具调用节点（如 ask_user / item_create），保留紧凑 activity 节点以触发同 run_id 助手正文标框
      if (
        item.type === 'function_call' &&
        anchor &&
        (anchor.nodeId === nodeId || anchor.seq === rec.seq)
      ) {
        out.push({
          id: `${nodeId}:${rec.seq}`,
          nodeId,
          seq: rec.seq,
          runId,
          role: 'activity',
          content:
            locale === 'en' ? `Called ${item.name}` : `调用工具 ${item.name}`,
          timestampLabel: itemTs,
        });
      }
      continue;
    }

    if (rec.kind === 'system.notice') {
      const fallbackText =
        (typeof rec.data.text === 'string' && rec.data.text.trim()) ||
        (typeof rec.data.body === 'string' && rec.data.body.trim()) ||
        (typeof rec.data.title === 'string' && rec.data.title.trim()) ||
        '';
      const content =
        rec.data.code === 'session.activity'
          ? formatSessionActivitySummary(
              rec.data.metadata,
              fallbackText,
              locale,
            )
          : fallbackText;
      if (!content) continue;
      out.push({
        id: `${nodeId}:${rec.seq}`,
        nodeId,
        seq: rec.seq,
        runId: rec.run_id ?? null,
        role: 'activity',
        content,
        timestampLabel,
      });
    }
  }

  return out;
}

/** 构造提交到一叠队列的轻量跨 Bot `needs_you` 工作项投影（严格剔除命令授权审批）。 */
export function mapAttentionItemToDeckSummary(
  entry: AttentionItem,
  botsById: ReadonlyMap<string, Bot>,
  locale: Locale = 'zh-CN',
): DeckItem | null {
  if (entry.kind !== 'work_item' || !entry.workItem) return null;
  const wi = entry.workItem;
  const hasOnlyCommandApprovals =
    entry.linkedInboxItems.length > 0 &&
    !wi.active_ask &&
    entry.linkedInboxItems.every((inb) => isCommandApprovalInboxKind(inb.kind));
  if (hasOnlyCommandApprovals) return null;

  const bot = botsById.get(wi.owner_bot_id);
  const waitMs = Date.parse(entry.waitingSince);
  return {
    id: wi.id,
    kind: 'work_item',
    title: wi.title || entry.title,
    doneMeans: wi.done_means || null,
    status: mapWorkItemStatusToDeck(wi.status, wi.pending_inbox_count),
    waitStartedAt: Number.isFinite(waitMs) ? waitMs : null,
    waitLabel: formatCompactAge(entry.waitingSince, undefined, locale),
    bot: {
      id: bot?.id ?? wi.owner_bot_id,
      name: stripLeadingAtPrefix(
        bot?.name || wi.owner_bot_name || wi.owner_bot_id,
      ),
      avatar: bot?.avatar_ref ?? null,
    },
    sessionId: wi.session_id ?? entry.sessionId ?? null,
    activities: [],
    question: null,
    sourceExcerpt: null,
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
  return 'children' in item && Array.isArray(item.children);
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

  const subtasks: DeckSubtask[] | undefined =
    isDetailView(item) && item.children.length > 0
      ? item.children.map((child) => {
          const childBot = botsById.get(child.owner_bot_id);
          return {
            id: child.id,
            title: child.title,
            status: mapWorkItemStatusToDeck(
              child.status,
              child.pending_inbox_count,
            ),
            ownerBotName: stripLeadingAtPrefix(
              childBot?.name || child.owner_bot_name || child.owner_bot_id,
            ),
            targetItemId: child.id,
          };
        })
      : undefined;

  const dependencies = isDetailView(item)
    ? mapWorkItemDependencies(item)
    : undefined;
  const resources = isDetailView(item)
    ? mapWorkItemResources(item, locale)
    : { attachments: [], swarmLinks: [] };

  const activities = mapCommentsToDeckActivities(comments, botsById, locale);

  // 组装决策提问区：严格隔离高危命令授权（cmd / browser_write / computer_foreground 留在原会话）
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
    id: item.id,
    kind: 'work_item',
    title: item.title,
    doneMeans: item.done_means || null,
    status,
    waitStartedAt: Number.isFinite(waitStartedAt) ? waitStartedAt : null,
    waitLabel: waitLabel || null,
    bot: botRef,
    sessionId: sourceExcerpt?.sessionId ?? item.session_id ?? null,
    sessionTitle: sourceExcerpt?.sessionTitle ?? null,
    subtasks,
    dependencies:
      dependencies && dependencies.length > 0 ? dependencies : undefined,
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
