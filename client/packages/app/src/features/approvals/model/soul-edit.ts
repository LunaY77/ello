import type { InboxItem } from '@/lib/api';

/** `SOUL.md` 变更提议审批卡的完整状态集合（除 `pending` 外均为只读终态）。 */
export type SoulEditProposalStatus =
  | 'pending'
  | 'approved'
  | 'rejected'
  | 'cancelled'
  | 'ignored'
  | 'expired'
  | 'superseded';

/** 嵌入式 Unified Diff 视口单行结构（含旧/新行号、符号与语义类别）。 */
export interface SoulDiffLine {
  kind: 'hunk' | 'add' | 'del' | 'context';
  oldLine: number | null;
  newLine: number | null;
  marker: '+' | '-' | ' ' | '';
  text: string;
}

/** 归一化的 `SOUL.md` 变更提议数据结构（兼容 `InboxItem(kind === 'soul_edit')` 与 `system.notice`）。 */
export interface SoulEditProposalData {
  inboxItemId: string;
  botId: string;
  botName: string;
  baseSha256: string;
  proposedSha256: string;
  oldContent?: string;
  proposedContent?: string;
  unifiedDiff: string;
  addedLines: number;
  removedLines: number;
  reason: string | null;
  status: SoulEditProposalStatus;
  revision?: number;
  argsHash?: string | null;
}

function readTrimmedString(
  record: Record<string, unknown>,
  key: string,
): string | null {
  const value = record[key];
  if (typeof value !== 'string') return null;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : null;
}

function readRawString(
  record: Record<string, unknown>,
  key: string,
): string | undefined {
  const value = record[key];
  return typeof value === 'string' ? value : undefined;
}

function readNonNegInt(
  record: Record<string, unknown>,
  key: string,
): number | null {
  const value = record[key];
  if (typeof value !== 'number' || !Number.isFinite(value) || value < 0) {
    return null;
  }
  return Math.trunc(value);
}

/** 判断一条统一收件箱项是否为 `SOUL.md` 变更提议（不修改冻结 `schema.d.ts`）。 */
export function isSoulEditInboxItem(item: Pick<InboxItem, 'kind'>): boolean {
  return (item.kind as string) === 'soul_edit';
}

/**
 * 将服务端审批状态值显式归一化为 `SoulEditProposalStatus`：
 * - 显式区分 `pending` / `approved` / `rejected` / `cancelled` / `ignored` / `expired` / `superseded`；
 * - 严禁将 `'cancelled'` / `'ignored'` / `'expired'` / `'superseded'` 或任何未知非空状态静默回退为 `'pending'`。
 */
export function parseSoulProposalStatus(
  rawStatus: unknown,
  rawDecision?: unknown,
): SoulEditProposalStatus {
  const status =
    typeof rawStatus === 'string' ? rawStatus.trim().toLowerCase() : '';
  switch (status) {
    case 'approved':
    case 'allowed':
    case 'resolved':
      return 'approved';
    case 'rejected':
    case 'denied':
      return 'rejected';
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
    case 'pending':
      break;
    default:
      if (status.length > 0) {
        return 'ignored';
      }
      break;
  }
  const decision =
    typeof rawDecision === 'string' ? rawDecision.trim().toLowerCase() : '';
  if (
    decision === 'allow' ||
    decision === 'approved' ||
    decision === 'approve'
  ) {
    return 'approved';
  }
  if (
    decision === 'deny' ||
    decision === 'rejected' ||
    decision === 'reject' ||
    decision === 'denied'
  ) {
    return 'rejected';
  }
  return 'pending';
}

const HUNK_HEADER_RE = /^@@\s+-(\d+)(?:,\d+)?\s+\+(\d+)(?:,\d+)?\s+@@(.*)$/;

/**
 * 将标准 Unified Diff 文本解析为带精准旧/新行号的结构化行数组；
 * 自动跳过 `---` / `+++` 文件头元数据，并在缺失 hunk 头时按顺序自动编号。
 */
export function parseUnifiedDiffLines(unifiedDiff: string): SoulDiffLine[] {
  const normalized = unifiedDiff.replace(/\r\n/g, '\n');
  if (!normalized.trim()) return [];
  const rawLines = normalized.split('\n');
  // 去掉末尾空行（标准 diff 尾换行）
  if (rawLines.length > 0 && rawLines[rawLines.length - 1] === '') {
    rawLines.pop();
  }

  const out: SoulDiffLine[] = [];
  let oldLine = 1;
  let newLine = 1;

  for (const line of rawLines) {
    if (line.startsWith('--- ') || line.startsWith('+++ ')) {
      continue;
    }
    if (line.startsWith('diff --git ') || line.startsWith('index ')) {
      continue;
    }
    const hunkMatch = HUNK_HEADER_RE.exec(line);
    if (hunkMatch) {
      oldLine = Number.parseInt(hunkMatch[1] ?? '1', 10) || 1;
      newLine = Number.parseInt(hunkMatch[2] ?? '1', 10) || 1;
      out.push({
        kind: 'hunk',
        oldLine: null,
        newLine: null,
        marker: '',
        text: line,
      });
      continue;
    }
    if (line.startsWith('\\ No newline at end of file')) {
      continue;
    }
    if (line.startsWith('+')) {
      out.push({
        kind: 'add',
        oldLine: null,
        newLine,
        marker: '+',
        text: line.slice(1),
      });
      newLine += 1;
      continue;
    }
    if (line.startsWith('-')) {
      out.push({
        kind: 'del',
        oldLine,
        newLine: null,
        marker: '-',
        text: line.slice(1),
      });
      oldLine += 1;
      continue;
    }
    const content = line.startsWith(' ') ? line.slice(1) : line;
    out.push({
      kind: 'context',
      oldLine,
      newLine,
      marker: ' ',
      text: content,
    });
    oldLine += 1;
    newLine += 1;
  }

  return out;
}

/** 统计 Unified Diff 中实际的新增行与删除行数量。 */
export function countUnifiedDiffChanges(unifiedDiff: string): {
  added: number;
  removed: number;
} {
  let added = 0;
  let removed = 0;
  for (const line of parseUnifiedDiffLines(unifiedDiff)) {
    if (line.kind === 'add') added += 1;
    else if (line.kind === 'del') removed += 1;
  }
  return { added, removed };
}

/** 从 `InboxItem(kind === 'soul_edit')` 构造强类型 `SoulEditProposalData`。 */
export function extractSoulEditProposalFromInbox(
  item: InboxItem,
): SoulEditProposalData {
  const payload =
    typeof item.payload === 'object'
      ? (item.payload as Record<string, unknown>)
      : {};
  const resolution =
    typeof item.resolution === 'object' && item.resolution !== null
      ? (item.resolution as Record<string, unknown>)
      : {};
  const unifiedDiff = readRawString(payload, 'unified_diff') ?? '';
  const computed = countUnifiedDiffChanges(unifiedDiff);
  const addedLines = readNonNegInt(payload, 'added_lines') ?? computed.added;
  const removedLines =
    readNonNegInt(payload, 'removed_lines') ?? computed.removed;
  const botId = readTrimmedString(payload, 'bot_id') ?? (item.bot_id || 'bot');
  const rawBotName = readTrimmedString(payload, 'bot_name') ?? botId;
  const botName = rawBotName.replace(/^@+/, '') || botId;
  const status = parseSoulProposalStatus(
    item.state !== 'pending' ? item.state : (payload.status ?? item.state),
    resolution.decision ?? resolution.action,
  );

  return {
    inboxItemId: readTrimmedString(payload, 'inbox_item_id') ?? item.id,
    botId,
    botName,
    baseSha256: readTrimmedString(payload, 'base_sha256') ?? '',
    proposedSha256: readTrimmedString(payload, 'proposed_sha256') ?? '',
    oldContent: readRawString(payload, 'old_content'),
    proposedContent: readRawString(payload, 'proposed_content'),
    unifiedDiff,
    addedLines,
    removedLines,
    reason:
      readTrimmedString(payload, 'reason') ?? (item.summary.trim() || null),
    status,
    revision: item.revision,
    argsHash: item.args_hash ?? null,
  };
}

/** 从会话 `system.notice`（`code === 'bot.soul_proposal'`）的 `metadata` 构造强类型 `SoulEditProposalData`。 */
export function extractSoulEditProposalFromNotice(
  metadata: Record<string, unknown>,
  fallbackId: string,
  fallbackText?: string,
): SoulEditProposalData | null {
  const inboxItemId =
    readTrimmedString(metadata, 'inbox_item_id') ??
    readTrimmedString(metadata, 'proposal_id') ??
    fallbackId;
  const unifiedDiff = readRawString(metadata, 'unified_diff') ?? '';
  const botId = readTrimmedString(metadata, 'bot_id') ?? 'bot';
  const rawBotName = readTrimmedString(metadata, 'bot_name') ?? botId;
  const botName = rawBotName.replace(/^@+/, '') || botId;
  if (!inboxItemId && !unifiedDiff) return null;

  const computed = countUnifiedDiffChanges(unifiedDiff);
  const addedLines = readNonNegInt(metadata, 'added_lines') ?? computed.added;
  const removedLines =
    readNonNegInt(metadata, 'removed_lines') ?? computed.removed;

  return {
    inboxItemId,
    botId,
    botName,
    baseSha256: readTrimmedString(metadata, 'base_sha256') ?? '',
    proposedSha256: readTrimmedString(metadata, 'proposed_sha256') ?? '',
    oldContent: readRawString(metadata, 'old_content'),
    proposedContent: readRawString(metadata, 'proposed_content'),
    unifiedDiff,
    addedLines,
    removedLines,
    reason:
      readTrimmedString(metadata, 'reason') ??
      (fallbackText?.trim() ? fallbackText.trim() : null),
    status: parseSoulProposalStatus(metadata.status, metadata.decision),
  };
}
