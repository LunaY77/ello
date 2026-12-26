/**
 * `LiveBotOverviewPage` 实时数据映射与锁序队列纯函数（无 React / DOM 副作用）。
 *
 * 职责：
 * - 将服务端 `Bot` / `BotDetail` 映射为 `BotOverviewProfile`（统一剥离前导 `@`）；
 * - 将 `SessionView`、`AttentionSummary`、工作项与本地乐观补丁映射为静态 `SessionThumbnailItem[]`（零 `/records` 请求）；
 * - 合并去重某 Bot 归属（`owner_bot_id`）与参与（`origin_bot_id`）的工作项并映射四态分组；
 * - 生成供 `openDeckItem(itemId, queueOrder, { scopedQueue: true })` 消费的确定性锁序队列。
 */

import {
  formatPureBotName,
  groupWorkItemsByStatus,
} from '../components/overview/bot-overview-helpers';
import type {
  BotOverviewItemStatusFilter,
  BotOverviewProfile,
  BotOverviewTab,
  BotOverviewTaskStatus,
  BotOverviewWorkItem,
  SessionThumbnailItem,
  SessionThumbnailKind,
  SessionThumbnailState,
} from '../components/overview/bot-overview-types';

import type { AttentionItem } from '@/features/approvals';
import type {
  Bot,
  InboxItem,
  Session,
  WorkItemStatus,
  WorkItemView,
} from '@/lib/api';

const INBOX_ID_PREFIX_RE = /^inb[_-]/i;
const MAX_AVATAR_BYTES = 2 * 1024 * 1024;
const MAX_AVATAR_DATA_URL_CHARS = Math.ceil((MAX_AVATAR_BYTES * 4) / 3) + 64;
const PRESET_AVATAR_RE = /^preset:[a-z0-9][a-z0-9_-]{0,63}$/i;
const SAFE_RASTER_DATA_URL_RE =
  /^data:image\/(?:png|jpeg|webp|gif);base64,[A-Za-z0-9+/]+={0,2}$/i;
const SAFE_RELATIVE_RASTER_PATH_RE =
  /^\/(?!\/)[A-Za-z0-9._/-]+\.(?:png|jpe?g|webp|gif)$/i;
const LOOPBACK_HOSTS = new Set(['localhost', '127.0.0.1', '[::1]', '::1']);

function hasControlChar(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code <= 0x1f || code === 0x7f) {
      return true;
    }
  }
  return false;
}

/**
 * 清洗并验证 Bot `avatar_ref` 载荷，防御 SVG XSS、`javascript:` 与公网明文 HTTP 注入：
 * 仅放行受控预设键（`preset:*`）、安全位图 Base64 DataURL（png/jpeg/webp/gif）、
 * 无凭据的 `https://` 或本机回环 `http://` URL、以及安全站内位图相对路径。
 */
export function sanitizeOverviewAvatarRef(
  avatarRef: string | null | undefined,
): string | null {
  if (!avatarRef || hasControlChar(avatarRef)) return null;
  const trimmed = avatarRef.trim();
  if (!trimmed) return null;

  if (PRESET_AVATAR_RE.test(trimmed)) {
    return trimmed;
  }

  if (
    trimmed.length <= MAX_AVATAR_DATA_URL_CHARS &&
    SAFE_RASTER_DATA_URL_RE.test(trimmed)
  ) {
    return trimmed;
  }

  if (
    SAFE_RELATIVE_RASTER_PATH_RE.test(trimmed) &&
    !trimmed.includes('..') &&
    !trimmed.includes('\\') &&
    !trimmed.includes(':')
  ) {
    return trimmed;
  }

  try {
    const parsed = new URL(trimmed);
    if (parsed.username || parsed.password) return null;
    if (parsed.protocol === 'https:') {
      return trimmed;
    }
    if (
      parsed.protocol === 'http:' &&
      LOOPBACK_HOSTS.has(parsed.hostname.toLowerCase())
    ) {
      return trimmed;
    }
  } catch {
    // 非法 URL 统一降级为 null，由渲染层回退至确定性内置预设头像
  }

  return null;
}

function isPatchMap(
  patches:
    | ReadonlyMap<string, SessionOptimisticPatch>
    | Readonly<Record<string, SessionOptimisticPatch>>,
): patches is ReadonlyMap<string, SessionOptimisticPatch> {
  return patches instanceof Map;
}

/** 原型安全读取单条会话乐观补丁，防止 `toString` / `constructor` / `__proto__` 命中原型链。 */
function readOptimisticPatch(
  patches:
    | ReadonlyMap<string, SessionOptimisticPatch>
    | Readonly<Record<string, SessionOptimisticPatch>>
    | undefined,
  sessionId: string,
): SessionOptimisticPatch | undefined {
  if (!patches) return undefined;
  if (isPatchMap(patches)) {
    return patches.get(sessionId);
  }
  const record = patches as Readonly<
    Record<string, SessionOptimisticPatch | undefined>
  >;
  return Object.hasOwn(record, sessionId) ? record[sessionId] : undefined;
}

/** 单条会话在本地乐观写入期间的覆盖补丁（失败时直接剔除完成回滚）。 */
export interface SessionOptimisticPatch {
  readonly title?: string;
  readonly archived?: boolean;
  readonly deleted?: boolean;
}

export type BotOverviewItemFilter = BotOverviewItemStatusFilter;

function nonEmptyString(value: unknown): string | null {
  if (typeof value !== 'string') return null;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : null;
}

function normalizeWorkItemId(raw: unknown): string | null {
  const value = nonEmptyString(raw);
  if (!value || INBOX_ID_PREFIX_RE.test(value)) return null;
  return value;
}

function parseIsoMs(iso: string | null | undefined): number {
  if (!iso) return Number.POSITIVE_INFINITY;
  const ts = Date.parse(iso);
  return Number.isFinite(ts) ? ts : Number.POSITIVE_INFINITY;
}

function resolveWaitingSince(
  item: Pick<WorkItemView, 'waiting_since' | 'created_at'>,
): string {
  const candidate = nonEmptyString(item.waiting_since);
  if (candidate && Number.isFinite(Date.parse(candidate))) {
    return candidate;
  }
  return item.created_at;
}

function extractPayloadRecord(
  payload: unknown,
): Record<string, unknown> | null {
  if (!payload || typeof payload !== 'object' || Array.isArray(payload)) {
    return null;
  }
  return payload as Record<string, unknown>;
}

function extractInboxLinkedWorkItemId(inbox: InboxItem): string | null {
  const payload = extractPayloadRecord(inbox.payload);
  if (!payload) return null;
  return (
    normalizeWorkItemId(payload.item_id) ??
    normalizeWorkItemId(payload.work_item_id)
  );
}

function extractInboxQuestionTitle(inbox: InboxItem): string | null {
  const payload = extractPayloadRecord(inbox.payload);
  const fromPayload =
    nonEmptyString(payload?.question) ??
    nonEmptyString(payload?.prompt) ??
    nonEmptyString(payload?.title);
  return (
    fromPayload ?? nonEmptyString(inbox.title) ?? nonEmptyString(inbox.summary)
  );
}

function stripPreviewMarkdown(raw: string): string {
  return raw
    .replace(/```[\s\S]*?```/g, ' ')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/^[#>\-*+\s]+/gm, '')
    .replace(/[*_~[\]()]/g, '')
    .replace(/\s+/g, ' ')
    .trim();
}

function mapSessionKind(rawKind: string): SessionThumbnailKind {
  if (
    rawKind === 'home' ||
    rawKind === 'project' ||
    rawKind === 'delegation' ||
    rawKind === 'automation'
  ) {
    return rawKind;
  }
  return 'project';
}

/** 解析路由查询参数 `?tab=chats|items|memory|about` 为合法的 `BotOverviewTab`。 */
export function parseBotOverviewTab(
  raw: string | null | undefined,
): BotOverviewTab {
  const normalized = raw?.trim().toLowerCase();
  if (normalized === 'items') return 'items';
  if (normalized === 'memory' || normalized === 'soul') return 'memory';
  if (normalized === 'about' || normalized === 'config') return 'about';
  return 'chats';
}

/** 将服务端 `Bot` / `BotDetail` 映射为 `BotOverviewProfile`（自动剥离前导 `@` 并按白名单清洗头像）。 */
export function mapBotToOverviewProfile(
  bot: Pick<Bot, 'id' | 'name' | 'role' | 'avatar_ref' | 'paused'>,
): BotOverviewProfile {
  return {
    id: bot.id,
    name: formatPureBotName(bot.name, bot.id),
    role: bot.role.trim() || null,
    avatar: sanitizeOverviewAvatarRef(bot.avatar_ref),
    paused: bot.paused,
  };
}

export interface ResolveSessionStateContext {
  readonly pendingInboxBySessionId?: ReadonlyMap<string, readonly InboxItem[]>;
  readonly needsYouItemsBySessionId?: ReadonlyMap<
    string,
    readonly WorkItemView[]
  >;
  readonly archived?: boolean;
}

/**
 * 解析单条会话在缩略图与列表中的实时状态（`asking > running > unread > quiet`），
 * 并提取待处理提问标题、可直达一叠的关联工作项 ID 以及运行中活动文案。
 */
export function resolveSessionThumbnailState(
  session: Session,
  context: ResolveSessionStateContext = {},
): {
  readonly state: SessionThumbnailState;
  readonly pendingQuestionTitle: string | null;
  readonly pendingWorkItemId: string | null;
  readonly runningActivityLabel: string | null;
} {
  const archived = context.archived ?? Boolean(session.archived_at);
  if (archived) {
    return {
      state: 'quiet',
      pendingQuestionTitle: null,
      pendingWorkItemId: null,
      runningActivityLabel: null,
    };
  }

  const sessionPendingInboxes =
    context.pendingInboxBySessionId?.get(session.id) ?? [];
  const sessionNeedsYouItems =
    context.needsYouItemsBySessionId?.get(session.id) ?? [];

  const sortedNeedsYouItems = [...sessionNeedsYouItems].sort((a, b) => {
    const cmp =
      parseIsoMs(resolveWaitingSince(a)) - parseIsoMs(resolveWaitingSince(b));
    return cmp !== 0 ? cmp : a.id.localeCompare(b.id);
  });
  const primaryNeedsYouItem = sortedNeedsYouItems[0] ?? null;

  const sortedPendingInboxes = [...sessionPendingInboxes].sort((a, b) => {
    const aChoice = a.kind === 'choice' ? 0 : 1;
    const bChoice = b.kind === 'choice' ? 0 : 1;
    if (aChoice !== bChoice) return aChoice - bChoice;
    const cmp = parseIsoMs(a.created_at) - parseIsoMs(b.created_at);
    return cmp !== 0 ? cmp : a.id.localeCompare(b.id);
  });
  const primaryInbox = sortedPendingInboxes[0] ?? null;

  const linkedWorkItemId =
    normalizeWorkItemId(primaryNeedsYouItem?.id) ??
    (primaryInbox ? extractInboxLinkedWorkItemId(primaryInbox) : null) ??
    sortedPendingInboxes
      .map((entry) => extractInboxLinkedWorkItemId(entry))
      .find((id): id is string => id !== null) ??
    null;

  const runStatus = session.active_run?.status ?? null;
  const isAsking =
    runStatus === 'waiting_for_user' ||
    sessionPendingInboxes.length > 0 ||
    sessionNeedsYouItems.length > 0;

  if (isAsking) {
    const pendingQuestionTitle =
      nonEmptyString(primaryNeedsYouItem?.active_ask?.question) ??
      (primaryInbox ? extractInboxQuestionTitle(primaryInbox) : null) ??
      nonEmptyString(primaryNeedsYouItem?.title) ??
      nonEmptyString(primaryNeedsYouItem?.waiting_note) ??
      null;

    return {
      state: 'asking',
      pendingQuestionTitle,
      pendingWorkItemId: linkedWorkItemId,
      runningActivityLabel: null,
    };
  }

  if (
    runStatus === 'running' ||
    runStatus === 'queued' ||
    runStatus === 'waiting_for_peer'
  ) {
    return {
      state: 'running',
      pendingQuestionTitle: null,
      pendingWorkItemId: linkedWorkItemId,
      runningActivityLabel:
        nonEmptyString(session.active_run?.current_activity) ?? null,
    };
  }

  if (!session.muted && session.unread_count > 0) {
    return {
      state: 'unread',
      pendingQuestionTitle: null,
      pendingWorkItemId: linkedWorkItemId,
      runningActivityLabel: null,
    };
  }

  return {
    state: 'quiet',
    pendingQuestionTitle: null,
    pendingWorkItemId: linkedWorkItemId,
    runningActivityLabel: null,
  };
}

export interface MapSessionsToThumbnailsOptions {
  readonly botId: string;
  readonly sessions: readonly Session[];
  readonly botsById?: ReadonlyMap<string, Bot>;
  readonly pendingInbox?: readonly InboxItem[];
  readonly needsYouWorkItems?: readonly WorkItemView[];
  readonly optimisticPatches?:
    | ReadonlyMap<string, SessionOptimisticPatch>
    | Readonly<Record<string, SessionOptimisticPatch>>;
}

/**
 * 将服务端 `SessionView[]` 批量投影为静态 `SessionThumbnailItem[]`：
 * - 严格按 `botId` 过滤并排除 `btw` 旁聊；
 * - 叠加本地乐观重命名 / 归档 / 删除补丁；
 * - 自动解析跨 Bot 委派来源名（全量剥离 `@`）与关联待处理工作项 ID。
 */
export function mapSessionsToThumbnails({
  botId,
  sessions,
  botsById,
  pendingInbox = [],
  needsYouWorkItems = [],
  optimisticPatches,
}: MapSessionsToThumbnailsOptions): SessionThumbnailItem[] {
  const sessionsById = new Map<string, Session>();
  for (const session of sessions) {
    sessionsById.set(session.id, session);
  }

  const pendingInboxBySessionId = new Map<string, InboxItem[]>();
  for (const inbox of pendingInbox) {
    if (inbox.state !== 'pending' || !inbox.session_id) continue;
    const bucket = pendingInboxBySessionId.get(inbox.session_id) ?? [];
    bucket.push(inbox);
    pendingInboxBySessionId.set(inbox.session_id, bucket);
  }

  const needsYouItemsBySessionId = new Map<string, WorkItemView[]>();
  for (const item of needsYouWorkItems) {
    if (item.status !== 'needs_you' || !item.session_id) continue;
    const bucket = needsYouItemsBySessionId.get(item.session_id) ?? [];
    bucket.push(item);
    needsYouItemsBySessionId.set(item.session_id, bucket);
  }

  const result: SessionThumbnailItem[] = [];
  for (const session of sessions) {
    if (session.bot_id !== botId) continue;
    if (session.session_kind === 'btw') continue;

    const patch = readOptimisticPatch(optimisticPatches, session.id);
    if (patch?.deleted) continue;

    const archived =
      patch?.archived !== undefined
        ? patch.archived
        : Boolean(session.archived_at);
    const title = patch?.title !== undefined ? patch.title : session.title;

    const stateMeta = resolveSessionThumbnailState(session, {
      pendingInboxBySessionId,
      needsYouItemsBySessionId,
      archived,
    });

    // 解析跨 Bot 委派来源（优先显式 origin_bot_*，其次沿 parent_session_id 溯源）
    let originBotId = nonEmptyString(session.origin_bot_id);
    let originBotName = formatPureBotName(session.origin_bot_name);
    let originBotAvatar: string | null = null;

    if (!originBotId) {
      const parentId =
        session.parent_session_id ?? session.forked_from_session_id ?? null;
      const parentSession = parentId ? sessionsById.get(parentId) : undefined;
      if (parentSession && parentSession.bot_id !== session.bot_id) {
        originBotId = parentSession.bot_id;
        originBotName = formatPureBotName(parentSession.bot_name);
      }
    }

    if (originBotId && botsById) {
      const originBot = botsById.get(originBotId);
      if (originBot) {
        if (!originBotName) {
          originBotName = formatPureBotName(originBot.name, originBot.id);
        }
        originBotAvatar = sanitizeOverviewAvatarRef(originBot.avatar_ref);
      }
    }

    const rawPreview =
      nonEmptyString(session.last_message_preview) ??
      nonEmptyString(session.last_suggestion) ??
      '';
    const lastMessagePreview = rawPreview
      ? stripPreviewMarkdown(rawPreview)
      : '';

    const modelLabel = nonEmptyString(session.effective_config.model) ?? null;

    result.push({
      id: session.id,
      title,
      kind: mapSessionKind(session.session_kind),
      lastMessagePreview,
      originBotId: originBotId ?? null,
      originBotName: originBotName || null,
      originBotAvatar,
      originAutomationName:
        nonEmptyString(session.origin_automation_name) ?? null,
      modelLabel,
      state: stateMeta.state,
      pendingQuestionTitle: stateMeta.pendingQuestionTitle,
      pendingWorkItemId: stateMeta.pendingWorkItemId,
      runningActivityLabel: stateMeta.runningActivityLabel,
      updatedAt: session.updated_at,
      archived,
    });
  }

  return result;
}

/**
 * 合并并去重某 Bot 归属（`owner_bot_id === botId`）与参与（`origin_bot_id === botId`）的工作项，
 * 优先保留版本号更高或更新更近的快照。
 */
export function mergeBotWorkItems(
  botId: string,
  ownedItems: readonly WorkItemView[],
  originItems: readonly WorkItemView[],
  attentionNeedsYouItems: readonly WorkItemView[] = [],
): WorkItemView[] {
  const byId = new Map<string, WorkItemView>();

  const upsert = (item: WorkItemView) => {
    if (item.owner_bot_id !== botId && item.origin_bot_id !== botId) {
      return;
    }
    const existing = byId.get(item.id);
    if (!existing) {
      byId.set(item.id, item);
      return;
    }
    if (
      item.revision > existing.revision ||
      (item.revision === existing.revision &&
        item.updated_at > existing.updated_at) ||
      (item.revision === existing.revision &&
        !existing.active_ask &&
        Boolean(item.active_ask))
    ) {
      byId.set(item.id, item);
    }
  };

  for (const item of ownedItems) upsert(item);
  for (const item of originItems) upsert(item);
  for (const item of attentionNeedsYouItems) upsert(item);

  return [...byId.values()];
}

/** 将服务端 6 态 `WorkItemStatus` 映射为 Bot 概览页 4 态任务分区。 */
export function mapWorkItemStatusToOverview(
  status: WorkItemStatus,
  pendingInboxCount = 0,
  hasActiveAsk = false,
): BotOverviewTaskStatus {
  if (status === 'done' || status === 'cancelled') return 'done';
  if (status === 'needs_you' || pendingInboxCount > 0 || hasActiveAsk) {
    return 'needs_you';
  }
  if (status === 'in_progress') return 'in_progress';
  return 'waiting';
}

export interface MapWorkItemsToOverviewOptions {
  readonly sessionsById?: ReadonlyMap<string, Session>;
  readonly attentionItems?: readonly AttentionItem[];
}

/** 将合并后的 `WorkItemView[]` 映射为 `BotOverviewWorkItem[]`（保留权威等待起点与会话上下文）。 */
export function mapWorkItemsToOverview(
  items: readonly WorkItemView[],
  options: MapWorkItemsToOverviewOptions = {},
): BotOverviewWorkItem[] {
  const attentionByWorkItemId = new Map<string, AttentionItem>();
  for (const entry of options.attentionItems ?? []) {
    if (entry.workItemId && !attentionByWorkItemId.has(entry.workItemId)) {
      attentionByWorkItemId.set(entry.workItemId, entry);
    }
  }

  return items.map((item) => {
    const linkedAttention = attentionByWorkItemId.get(item.id) ?? null;
    const status = mapWorkItemStatusToOverview(
      item.status,
      item.pending_inbox_count,
      Boolean(item.active_ask),
    );
    const linkedSession = item.session_id
      ? options.sessionsById?.get(item.session_id)
      : undefined;
    const sessionTitle = nonEmptyString(linkedSession?.title) ?? null;

    const pendingQuestionTitle =
      status === 'needs_you'
        ? (nonEmptyString(item.active_ask?.question) ??
          (linkedAttention?.inboxItem
            ? extractInboxQuestionTitle(linkedAttention.inboxItem)
            : null) ??
          nonEmptyString(item.waiting_note) ??
          null)
        : null;

    return {
      id: item.id,
      title: item.title.trim() || item.id,
      status,
      sessionId: item.session_id ?? null,
      sessionTitle,
      pendingQuestionTitle,
      waitingSince: linkedAttention?.waitingSince ?? resolveWaitingSince(item),
      ownerBotId: item.owner_bot_id,
      originBotId: item.origin_bot_id ?? null,
      updatedAt: item.updated_at,
    };
  });
}

/** 按状态筛选 Bot 概览页工作项列表。 */
export function filterOverviewWorkItems(
  items: readonly BotOverviewWorkItem[],
  statusFilter: BotOverviewItemFilter,
): BotOverviewWorkItem[] {
  if (statusFilter === 'all') return [...items];
  return items.filter((item) => item.status === statusFilter);
}

/**
 * 为全局唯一一叠（`openDeckItem(itemId, queueOrder, { scopedQueue: true })`）构建确定性锁序队列：
 * - 当点击项为 `needs_you` 时，锁定当前可见列表内全部 `needs_you` 项（按权威 `waitingSince` 升序，等最久排最前）；
 * - 当点击项非 `needs_you` 时，将点击项置首，后接其余可见项（按状态分组顺序去重）。
 */
export function buildBotOverviewDeckQueueOrder(
  clickedItemId: string,
  visibleItems: readonly BotOverviewWorkItem[],
): string[] {
  const normalizedClicked = normalizeWorkItemId(clickedItemId);
  if (!normalizedClicked) return [];

  const needsYouSorted = visibleItems
    .filter(
      (item) =>
        item.status === 'needs_you' && normalizeWorkItemId(item.id) !== null,
    )
    .sort((a, b) => {
      const cmp =
        parseIsoMs(a.waitingSince ?? a.updatedAt) -
        parseIsoMs(b.waitingSince ?? b.updatedAt);
      return cmp !== 0 ? cmp : a.id.localeCompare(b.id);
    });

  const needsYouIds = needsYouSorted.map((item) => item.id);
  if (needsYouIds.includes(normalizedClicked)) {
    return needsYouIds;
  }

  const ordered: string[] = [normalizedClicked];
  const seen = new Set<string>([normalizedClicked]);

  for (const id of needsYouIds) {
    if (seen.has(id)) continue;
    seen.add(id);
    ordered.push(id);
  }

  for (const group of groupWorkItemsByStatus(visibleItems)) {
    for (const item of group.items) {
      const id = normalizeWorkItemId(item.id);
      if (!id || seen.has(id)) continue;
      seen.add(id);
      ordered.push(id);
    }
  }

  return ordered;
}
