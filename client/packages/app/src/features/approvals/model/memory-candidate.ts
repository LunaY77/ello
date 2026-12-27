import type { InboxItem, MemoryType } from '@/lib/api';
import type { LocalizedText } from '@/lib/i18n';

/** 记忆候选审批卡状态集合（除 `pending` 外均为只读终态）。 */
export type MemoryCandidateStatus =
  | 'pending'
  | 'approved'
  | 'rejected'
  | 'cancelled'
  | 'ignored'
  | 'expired'
  | 'superseded';

/** 记忆候选审批动作（严格对齐后端 `POST /v1/inbox/:id/resolve` 契约）。 */
export type MemoryCandidateAction = 'accept' | 'edit_accept' | 'reject';

/** 归一化后的 `memory_candidate` 收件箱审批载荷。 */
export interface MemoryCandidateData {
  readonly inboxItemId: string;
  readonly botId: string;
  readonly botName: string;
  readonly scope: 'bot' | 'project';
  readonly projectId: string | null;
  readonly projectName: string | null;
  readonly topicName: string;
  readonly description: string;
  readonly proposedBody: string;
  readonly memoryType: MemoryType;
  readonly source: string;
  readonly sourceSessionId: string | null;
  readonly confidence: number | null;
  readonly status: MemoryCandidateStatus;
  readonly revision?: number;
  readonly argsHash?: string | null;
}

function readTrimmedString(
  record: Record<string, unknown>,
  key: string,
): string {
  const value = record[key];
  return typeof value === 'string' ? value.trim() : '';
}

function readRawString(record: Record<string, unknown>, key: string): string {
  const value = record[key];
  return typeof value === 'string' ? value : '';
}

function readConfidence(
  record: Record<string, unknown>,
  key: string,
): number | null {
  const value = record[key];
  if (typeof value !== 'number' || !Number.isFinite(value)) return null;
  return Math.max(0, Math.min(1, value));
}

function normalizeMemoryType(raw: string): MemoryType {
  switch (raw.trim().toLowerCase()) {
    case 'user':
      return 'user';
    case 'feedback':
      return 'feedback';
    case 'project':
      return 'project';
    default:
      return 'reference';
  }
}

/** 判断一条统一收件箱项是否为 `memory_candidate` 审批项。 */
export function isMemoryCandidateInboxItem(
  item: Pick<InboxItem, 'kind'>,
): boolean {
  return (item.kind as string) === 'memory_candidate';
}

/** 将服务端审批项状态归一化为 `MemoryCandidateStatus`。 */
export function parseMemoryCandidateStatus(
  rawState: unknown,
  rawOutcome?: unknown,
): MemoryCandidateStatus {
  const state =
    typeof rawState === 'string' ? rawState.trim().toLowerCase() : '';
  const outcome =
    typeof rawOutcome === 'string' ? rawOutcome.trim().toLowerCase() : '';
  switch (state) {
    case 'pending':
      return 'pending';
    case 'approved':
      return 'approved';
    case 'rejected':
      return 'rejected';
    case 'resolved':
      return outcome === 'denied' ? 'rejected' : 'approved';
    case 'cancelled':
    case 'canceled':
      return 'cancelled';
    case 'ignored':
    case 'dismissed':
      return 'ignored';
    case 'expired':
      return 'expired';
    case 'superseded':
      return 'superseded';
    default:
      return 'ignored';
  }
}

/** 从 `InboxItem(kind === 'memory_candidate')` 提取标准化审批视图数据。 */
export function extractMemoryCandidateFromInbox(
  item: InboxItem,
  options: {
    readonly botName?: string | null;
    readonly projectName?: string | null;
  } = {},
): MemoryCandidateData {
  const payload =
    typeof item.payload === 'object'
      ? (item.payload as Record<string, unknown>)
      : {};
  const rawScope = readTrimmedString(payload, 'scope').toLowerCase();
  const projectId = readTrimmedString(payload, 'project_id') || null;
  const scope: 'bot' | 'project' =
    rawScope === 'project' || projectId !== null ? 'project' : 'bot';
  const botId = readTrimmedString(payload, 'bot_id') || item.bot_id;
  const topicName = readTrimmedString(payload, 'topic_name') || 'candidate';
  const description =
    readTrimmedString(payload, 'description') || item.title || topicName;
  const proposedBody =
    readRawString(payload, 'proposed_diff') ||
    readRawString(payload, 'body') ||
    item.summary ||
    '';
  const source = readTrimmedString(payload, 'source') || 'agent';
  const sourceSessionId =
    readTrimmedString(payload, 'source_session_id') || item.session_id || null;
  const cleanBotName =
    (options.botName ?? '').trim().replace(/^@+/, '') || botId;

  return {
    inboxItemId: item.id,
    botId,
    botName: cleanBotName,
    scope,
    projectId,
    projectName: options.projectName ?? projectId,
    topicName,
    description,
    proposedBody,
    memoryType: normalizeMemoryType(readTrimmedString(payload, 'memory_type')),
    source,
    sourceSessionId,
    confidence: readConfidence(payload, 'confidence'),
    status: parseMemoryCandidateStatus(item.state, item.outcome),
    revision: item.revision,
    argsHash: item.args_hash ?? null,
  };
}

/** 将 `source` 字段格式化为面向用户的中英文可信度标签。 */
export function formatMemorySourceTrustLabel(rawSource?: string | null): {
  readonly label: LocalizedText;
  readonly untrusted: boolean;
} {
  const clean = (rawSource ?? '').trim().toLowerCase();
  if (!clean || clean === 'owner') {
    return {
      label: { zh: 'Owner 可信', en: 'Owner' },
      untrusted: false,
    };
  }
  if (clean === 'agent') {
    return {
      label: { zh: 'Agent 推导', en: 'Agent' },
      untrusted: false,
    };
  }
  if (clean.startsWith('untrusted:')) {
    const origin = clean.slice('untrusted:'.length) || 'external';
    return {
      label: {
        zh: `外部来源 · ${origin}`,
        en: `External · ${origin}`,
      },
      untrusted: true,
    };
  }
  return {
    label: { zh: clean, en: clean },
    untrusted: false,
  };
}
