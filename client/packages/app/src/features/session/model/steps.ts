import {
  cloneDelegations,
  createDelegations,
  delegationCall,
  delegationDone,
  delegationResult,
  heldAnswered,
  type DelegationLike,
  type Delegations,
} from './delegation-steps';
import { eventInput } from './event-input';
import type {
  BotCreateOfferStep,
  CleanupProcessVerdict,
  CleanupReceiptStep,
  InputImage,
  SessionActivityDomain,
  SessionActivityStep,
  SessionActivityVerb,
  SoulEditProposalStep,
  Step,
  StepDeliverableItem,
  StepsResult,
  TurnChangedFile,
} from './step-types';
import type { ToolCall } from './tool-view';
import { parseWorkItemWakeNotice } from './workitem-wake-parser';

import {
  extractSoulEditProposalFromNotice,
  parseSoulProposalStatus,
} from '@/features/approvals';
import {
  extractProblemDetail,
  type BotCreateOfferProposal,
  type BotOfferStatus,
  type BotPermissionMode,
  type HarnessId,
  type InputContent,
  type ReasoningEffort,
  type RecordLine,
  type Timestamp,
} from '@/lib/api';

export * from './step-types';

interface BuilderState {
  steps: Step[];
  calls: Map<string, { stepIndex: number; callIndex: number; call: ToolCall }>;
  runStarts: Map<string, Timestamp>;
  runTexts: string[];
  openRun: string | null;
  titled: boolean;
  toolStepIndex: number | null;
  toolResponse: string | undefined;
  delegations: Delegations;
  pending: Map<string, DelegationLike>;
  botOfferIndices: Map<string, number>;
  soulProposalIndices: Map<string, number>;
  lastNodeId: string | null;
}

interface StepsSnapshot {
  records: readonly RecordLine[];
  state: BuilderState;
  result: StepsResult;
}

const MAX_CACHE = 8;
const snapshotCache: StepsSnapshot[] = [];

function createState(): BuilderState {
  return {
    steps: [],
    calls: new Map(),
    runStarts: new Map(),
    runTexts: [],
    openRun: null,
    titled: false,
    toolStepIndex: null,
    toolResponse: undefined,
    delegations: createDelegations(),
    pending: new Map(),
    botOfferIndices: new Map(),
    soulProposalIndices: new Map(),
    lastNodeId: null,
  };
}

function cloneState(prev: BuilderState): BuilderState {
  const steps = [...prev.steps];
  const { delegations, stepMap } = cloneDelegations(
    prev.delegations,
    steps,
    prev.pending,
  );
  const pending = new Map<string, DelegationLike>();
  for (const [k, v] of prev.pending) {
    pending.set(k, stepMap.get(v) ?? v);
  }
  return {
    steps,
    calls: new Map(prev.calls),
    runStarts: new Map(prev.runStarts),
    runTexts: [...prev.runTexts],
    openRun: prev.openRun,
    titled: prev.titled,
    toolStepIndex: prev.toolStepIndex,
    toolResponse: prev.toolResponse,
    delegations,
    pending,
    botOfferIndices: new Map(prev.botOfferIndices),
    soulProposalIndices: new Map(prev.soulProposalIndices),
    lastNodeId: prev.lastNodeId,
  };
}

/**
 * 显式穷举 Bot Offer 状态枚举，绝不把 `cancelled`、`dismissed` 或未知终态静默回退为 `pending`。
 * 仅当原始字段缺失（`undefined` / `null` / 空串）时采用 `missingFallback`。
 */
export function parseOfferStatus(
  raw: unknown,
  missingFallback: BotOfferStatus = 'cancelled',
): BotOfferStatus {
  if (raw === undefined || raw === null || raw === '') {
    return missingFallback;
  }
  switch (raw) {
    case 'pending':
      return 'pending';
    case 'accepted':
    case 'approved':
    case 'created':
      return 'created';
    case 'rejected':
      return 'rejected';
    case 'cancelled':
      return 'cancelled';
    case 'dismissed':
      return 'dismissed';
    case 'expired':
      return 'expired';
    case 'superseded':
      return 'superseded';
    default:
      return 'cancelled';
  }
}

function stripSideChatConclusionEnvelope(raw: string): string {
  const trimmed = raw.trim();
  const match =
    /^<side_chat_conclusion\b[^>]*>([\s\S]*?)<\/side_chat_conclusion>$/.exec(
      trimmed,
    );
  return match?.[1] !== undefined ? match[1].trim() : trimmed;
}

function parseHarnessId(raw: unknown): HarnessId | undefined {
  return raw === 'native' ||
    raw === 'claude' ||
    raw === 'codex' ||
    raw === 'agy'
    ? raw
    : undefined;
}

function parsePermissionMode(raw: unknown): BotPermissionMode | undefined {
  return raw === 'inherit' ||
    raw === 'ask' ||
    raw === 'accept_edits' ||
    raw === 'smart_auto' ||
    raw === 'full_access'
    ? raw
    : undefined;
}

function parseReasoningEffort(raw: unknown): ReasoningEffort | undefined {
  return raw === 'none' ||
    raw === 'minimal' ||
    raw === 'low' ||
    raw === 'medium' ||
    raw === 'high' ||
    raw === 'xhigh' ||
    raw === 'max' ||
    raw === 'ultra'
    ? raw
    : undefined;
}

function parseStringList(raw: unknown): string[] {
  if (!Array.isArray(raw)) return [];
  return raw
    .filter((entry): entry is string => typeof entry === 'string')
    .map((entry) => entry.trim())
    .filter(Boolean);
}

/** 将 `system.notice (code="bot.create_offer")` 载荷安全解析为强类型提案结构。 */
function parseBotOfferProposal(raw: unknown): BotCreateOfferProposal | null {
  if (!raw || typeof raw !== 'object') return null;
  const obj = raw as Record<string, unknown>;
  const name = typeof obj.name === 'string' ? obj.name.trim() : '';
  if (!name) return null;
  const harness = parseHarnessId(obj.default_harness_id);
  return {
    name,
    role: typeof obj.role === 'string' ? obj.role : '',
    avatar_ref:
      typeof obj.avatar_ref === 'string' && obj.avatar_ref.trim().length > 0
        ? obj.avatar_ref.trim()
        : null,
    initial_soul: typeof obj.initial_soul === 'string' ? obj.initial_soul : '',
    default_harness_id: harness ?? 'native',
    default_model:
      typeof obj.default_model === 'string' &&
      obj.default_model.trim().length > 0
        ? obj.default_model.trim()
        : null,
    default_effort: parseReasoningEffort(obj.default_effort) ?? 'medium',
    default_fast:
      typeof obj.default_fast === 'boolean' ? obj.default_fast : false,
    default_permission_mode:
      parsePermissionMode(obj.default_permission_mode) ?? 'accept_edits',
    project_ids: parseStringList(obj.project_ids),
    connector_ids: parseStringList(obj.connector_ids),
  };
}

const CHAT_SCRATCH_PATH_RE = /(?:^|\/)chat-scratch\/[0-9a-f]{16,64}(?:\/|$)/i;

function isScratchPath(rawPath: string): boolean {
  return CHAT_SCRATCH_PATH_RE.test(rawPath.replaceAll('\\', '/'));
}

function parseDeliverableCategory(
  raw: unknown,
  path: string,
): StepDeliverableItem['category'] {
  if (
    raw === 'html' ||
    raw === 'markdown' ||
    raw === 'image' ||
    raw === 'data' ||
    raw === 'code'
  ) {
    return raw;
  }
  const lower = path.toLowerCase();
  if (/\.(html|htm)$/.test(lower)) return 'html';
  if (/\.(md|mdx)$/.test(lower)) return 'markdown';
  if (/\.(png|jpe?g|webp|gif|svg)$/.test(lower)) return 'image';
  if (/\.(pdf|csv|json|yaml|yml)$/.test(lower)) return 'data';
  return 'code';
}

/** 运行时安全解析助手消息 `meta.metadata.deliverables` 列表，并剔除不可直开的未内嵌 `chat-scratch` 文件。 */
function parseDeliverables(rawMetadata: unknown): StepDeliverableItem[] {
  if (!rawMetadata || typeof rawMetadata !== 'object') return [];
  const rawList = (rawMetadata as Record<string, unknown>).deliverables;
  if (!Array.isArray(rawList)) return [];
  const items: StepDeliverableItem[] = [];
  const seen = new Set<string>();
  for (const entry of rawList) {
    if (!entry || typeof entry !== 'object') continue;
    const obj = entry as Record<string, unknown>;
    const path = typeof obj.path === 'string' ? obj.path.trim() : '';
    if (!path || seen.has(path)) continue;
    const label =
      typeof obj.label === 'string' && obj.label.trim().length > 0
        ? obj.label.trim()
        : undefined;
    const rawEmbedded = obj.embedded_visual ?? obj.embeddedVisual;
    const embeddedVisual = rawEmbedded === true ? true : undefined;
    const rawSource = obj.source;
    const source: StepDeliverableItem['source'] =
      rawSource === 'tool' || rawSource === 'scratch' || rawSource === 'text'
        ? rawSource
        : undefined;
    // Electron 桌面安全策略禁止从 ELLO_HOME / chat-scratch 直接 file:// 导航：
    // 未内嵌为 ::ello-visual 的 scratch 临时文件不渲染为直开胶囊，避免误点触发 ERR_NAVIGATION_FAILED。
    if ((source === 'scratch' || isScratchPath(path)) && !embeddedVisual) {
      continue;
    }
    seen.add(path);
    items.push({
      path,
      label,
      category: parseDeliverableCategory(obj.category, path),
      embeddedVisual,
      source,
    });
  }
  return items;
}

function parsePortNumbers(raw: unknown): number[] {
  if (!Array.isArray(raw)) return [];
  return raw.filter(
    (item): item is number =>
      typeof item === 'number' && Number.isInteger(item) && item > 0,
  );
}

/** 将 `system.notice (code="workbench.lease_reclaimed")` 载荷安全解析为结构化清场回执步骤。 */
function parseCleanupReceiptStep(
  key: string,
  rawText: unknown,
  rawMeta: unknown,
): CleanupReceiptStep | null {
  const meta =
    rawMeta && typeof rawMeta === 'object'
      ? (rawMeta as Record<string, unknown>)
      : {};
  const reason =
    typeof meta.reason === 'string' && meta.reason.trim().length > 0
      ? meta.reason.trim()
      : 'lease_reclaimed';
  const summary = typeof rawText === 'string' ? rawText.trim() : '';
  const processes: CleanupProcessVerdict[] = [];

  if (Array.isArray(meta.verdicts)) {
    for (const entry of meta.verdicts) {
      if (!entry || typeof entry !== 'object') continue;
      const obj = entry as Record<string, unknown>;
      const terminalId =
        typeof obj.terminal_id === 'string' && obj.terminal_id.trim().length > 0
          ? obj.terminal_id.trim()
          : undefined;
      const label =
        typeof obj.name === 'string' && obj.name.trim().length > 0
          ? obj.name.trim()
          : (terminalId ?? 'service');
      const ports = parsePortNumbers(obj.released_ports);
      const stopped = obj.stopped !== false;
      const signalUsed =
        typeof obj.signal_used === 'string' && obj.signal_used.trim().length > 0
          ? obj.signal_used.trim()
          : null;
      const pgid =
        typeof obj.pgid === 'number' && Number.isInteger(obj.pgid)
          ? obj.pgid
          : null;
      const errorText =
        typeof obj.error === 'string' && obj.error.trim().length > 0
          ? obj.error.trim()
          : null;
      const detail =
        errorText ??
        (signalUsed && pgid !== null
          ? `${signalUsed} · PGID ${pgid}`
          : (signalUsed ?? (pgid !== null ? `PGID ${pgid}` : undefined)));
      processes.push({
        label,
        terminalId,
        ports: ports.length > 0 ? ports : undefined,
        stopped,
        detail,
      });
    }
  }

  if (processes.length === 0) {
    const releasedPorts = parsePortNumbers(meta.released_ports);
    const stoppedCount =
      typeof meta.stopped_count === 'number' ? meta.stopped_count : 0;
    const failedCount =
      typeof meta.failed_count === 'number' ? meta.failed_count : 0;
    if (stoppedCount <= 0 && failedCount <= 0 && !summary) {
      return null;
    }
    processes.push({
      label: summary || 'staged-process',
      ports: releasedPorts.length > 0 ? releasedPorts : undefined,
      stopped: failedCount === 0,
    });
  }

  return {
    kind: 'cleanup.receipt',
    key,
    turn: false,
    reason,
    summary,
    processes,
  };
}

function parseSessionActivityDomain(
  raw: unknown,
): SessionActivityDomain | null {
  switch (raw) {
    case 'work_item':
    case 'mail':
    case 'swarm':
    case 'watch':
    case 'bot_offer':
    case 'handoff':
      return raw;
    default:
      return null;
  }
}

function parseSessionActivityVerb(raw: unknown): SessionActivityVerb | null {
  switch (raw) {
    case 'item_updated':
    case 'asked':
    case 'commented':
    case 'handed':
    case 'spawned':
    case 'watch_armed':
    case 'watch_over':
    case 'watch_cancelled':
      return raw;
    default:
      return null;
  }
}

/**
 * 将 `system.notice (code="session.activity")` 载荷安全解析为强类型结构化活动事件：
 * - 对 Bot 主体域自动剥离误拼的 `@` 前缀，严格遵守纯 Bot 名铁律；
 * - 兼容缺省 `activity_id`、`summary`、`call_id` 与时间戳字段；当 `metadata` 内不含时间字段时，
 *   回退采用外层 `RecordLine.created_at`（对齐真实 Go 服务端规范 envelope）。
 */
function parseSessionActivityStep(
  key: string,
  seq: number,
  rawText: unknown,
  rawMeta: unknown,
  fallbackAt: string | null = null,
): SessionActivityStep | null {
  if (!rawMeta || typeof rawMeta !== 'object') return null;
  const meta = rawMeta as Record<string, unknown>;
  const domain = parseSessionActivityDomain(meta.domain);
  const verb = parseSessionActivityVerb(meta.verb);
  if (!domain || !verb) return null;

  const str = (field: string): string | null => {
    const val = meta[field];
    return typeof val === 'string' && val.trim().length > 0 ? val.trim() : null;
  };
  const normalizedFallbackAt =
    typeof fallbackAt === 'string' && fallbackAt.trim().length > 0
      ? fallbackAt.trim()
      : null;

  const entityId = str('entity_id') ?? `act-${seq}`;
  const rawSubject = str('subject_label') ?? entityId;
  const isBotSubject =
    domain === 'mail' || domain === 'swarm' || domain === 'handoff';
  const subjectLabel = isBotSubject
    ? rawSubject.replace(/^@+/, '').trim() || rawSubject
    : rawSubject;

  const rawTargetKind = meta.target_kind;
  const targetKind: SessionActivityStep['targetKind'] =
    rawTargetKind === 'work_item' ||
    rawTargetKind === 'session' ||
    rawTargetKind === 'url'
      ? rawTargetKind
      : domain === 'work_item'
        ? 'work_item'
        : null;

  const summary =
    typeof meta.summary === 'string'
      ? meta.summary.trim()
      : typeof rawText === 'string' && rawText.trim() !== subjectLabel
        ? rawText.trim()
        : '';
  const detailBody =
    str('detail_body') ??
    str('body') ??
    (typeof rawText === 'string' && rawText.trim().length > 0
      ? rawText.trim()
      : null);

  return {
    kind: 'session.activity',
    key,
    turn: false,
    activityId: str('activity_id') ?? `${domain}:${entityId}:${seq}`,
    domain,
    verb,
    entityId,
    state: str('state'),
    subjectLabel,
    summary,
    targetKind,
    targetId:
      str('target_id') ?? (targetKind === 'work_item' ? entityId : null),
    callId: str('call_id'),
    detailBody,
    at: str('at') ?? str('created_at') ?? normalizedFallbackAt,
  };
}

/** 运行时安全解析 `run.ended` 载荷中的 `changed_files` 列表，兼容历史缺省记录。 */
function parseChangedFiles(rawData: unknown): TurnChangedFile[] {
  if (!rawData || typeof rawData !== 'object') return [];
  const rawList = (rawData as Record<string, unknown>).changed_files;
  if (!Array.isArray(rawList)) return [];
  const result: TurnChangedFile[] = [];
  for (const entry of rawList) {
    if (!entry || typeof entry !== 'object') continue;
    const obj = entry as Record<string, unknown>;
    const path = typeof obj.path === 'string' ? obj.path.trim() : '';
    if (!path) continue;
    const rawType = obj.change_type;
    const changeType: TurnChangedFile['changeType'] =
      rawType === 'added' ||
      rawType === 'modified' ||
      rawType === 'deleted' ||
      rawType === 'renamed'
        ? rawType
        : 'modified';
    const added =
      typeof obj.additions === 'number' && Number.isFinite(obj.additions)
        ? Math.max(0, Math.trunc(obj.additions))
        : 0;
    const deleted =
      typeof obj.deletions === 'number' && Number.isFinite(obj.deletions)
        ? Math.max(0, Math.trunc(obj.deletions))
        : 0;
    const patch =
      typeof obj.patch === 'string' && obj.patch.length > 0 ? obj.patch : null;
    result.push({ path, changeType, added, deleted, patch });
  }
  return result;
}

function contentParts(content: string | InputContent[]): {
  text: string;
  images: InputImage[];
} {
  if (typeof content === 'string') return { text: content, images: [] };
  const texts: string[] = [];
  const images: InputImage[] = [];
  for (const part of content) {
    if (part.type === 'input_text' && typeof part.text === 'string') {
      texts.push(part.text);
    } else if (part.type === 'input_image') {
      images.push({
        ref: typeof part.image_ref === 'string' ? part.image_ref : null,
        url: typeof part.image_url === 'string' ? part.image_url : null,
      });
    }
  }
  return { text: texts.join('\n'), images };
}

function applyRecord(state: BuilderState, line: RecordLine): void {
  const key = `r:${line.seq}`;
  if (line.kind !== 'item') state.toolStepIndex = null;
  switch (line.kind) {
    case 'session.created':
      break;
    case 'run.started':
      state.openRun = line.data.run_id;
      state.runStarts.set(line.data.run_id, line.data.at);
      state.runTexts = [];
      state.steps.push({
        kind: 'run.started',
        key,
        turn: false,
        runId: line.data.run_id,
        at: line.data.at,
      });
      break;
    case 'run.ended': {
      if (state.openRun === line.data.run_id) state.openRun = null;
      const problem = extractProblemDetail(line.data);
      const errorCode = problem?.code ?? line.data.error_code ?? null;
      const errorMessage =
        (problem?.detail ? problem.detail : null) ??
        line.data.error_message ??
        null;
      state.steps.push({
        kind: 'run.ended',
        key,
        turn: false,
        runId: line.data.run_id,
        at: line.data.at,
        startedAt: state.runStarts.get(line.data.run_id) ?? null,
        status: line.data.status,
        errorCode,
        errorMessage,
        errorOrigin: problem?.origin ?? null,
        errorRetryable: problem?.retryable ?? null,
        errorRetryAfterSeconds: problem?.retryAfterSeconds ?? null,
        errorHint: problem?.hint ?? null,
        errorRequestId: problem?.requestId ?? null,
        errorTraceId: problem?.traceId ?? null,
        errorDetails: problem?.details ?? null,
        text: state.runTexts.join('\n\n'),
        changedFiles: parseChangedFiles(line.data),
      });
      state.runTexts = [];
      break;
    }
    case 'compaction':
      state.steps.push({
        kind: 'compaction',
        key,
        turn: false,
        tokensBefore: line.data.tokens_before ?? 0,
        summary: line.data.summary,
      });
      break;
    case 'prune':
      state.steps.push({ kind: 'prune', key, turn: false });
      break;
    case 'system.notice': {
      const code = typeof line.data.code === 'string' ? line.data.code : '';
      if (
        code === 'handoff.sent' ||
        code === 'handoff.received' ||
        code === 'handoff.pack'
      ) {
        const meta =
          line.data.metadata && typeof line.data.metadata === 'object'
            ? line.data.metadata
            : {};
        const direction = code === 'handoff.sent' ? 'sent' : 'received';
        const str = (field: string): string | null => {
          const val = meta[field];
          return typeof val === 'string' && val.trim().length > 0 ? val : null;
        };
        const peerSessionId =
          direction === 'sent'
            ? str('target_session_id')
            : str('source_session_id');
        const peerSessionTitle =
          direction === 'sent'
            ? str('target_session_title')
            : str('source_session_title');
        const peerBotId =
          direction === 'sent' ? str('target_bot_id') : str('source_bot_id');
        const peerBotName =
          direction === 'sent'
            ? str('target_bot_name')
            : str('source_bot_name');
        const summary =
          typeof line.data.text === 'string' ? line.data.text : '';
        state.steps.push({
          kind: 'handoff.notice',
          key,
          turn: false,
          direction,
          peerSessionId,
          peerSessionTitle,
          peerBotId,
          peerBotName,
          strategy: str('strategy'),
          note: str('note'),
          summary,
        });
      } else if (code === 'bot.create_offer') {
        const meta =
          line.data.metadata && typeof line.data.metadata === 'object'
            ? line.data.metadata
            : {};
        const offerId =
          typeof meta.offer_id === 'string' && meta.offer_id.trim().length > 0
            ? meta.offer_id.trim()
            : `offer-${line.seq}`;
        const proposal = parseBotOfferProposal(meta.proposal);
        if (proposal) {
          const proposerBotId =
            typeof meta.proposer_bot_id === 'string' &&
            meta.proposer_bot_id.trim().length > 0
              ? meta.proposer_bot_id.trim()
              : 'bot';
          const proposerBotName =
            typeof meta.proposer_bot_name === 'string' &&
            meta.proposer_bot_name.trim().length > 0
              ? meta.proposer_bot_name.trim()
              : proposerBotId;
          const inboxItemId =
            typeof meta.inbox_item_id === 'string' &&
            meta.inbox_item_id.trim().length > 0
              ? meta.inbox_item_id.trim()
              : offerId;
          const step: BotCreateOfferStep = {
            kind: 'bot.create_offer',
            key,
            turn: false,
            offerId,
            inboxItemId,
            proposerBotId,
            proposerBotName,
            proposal,
            status: parseOfferStatus(meta.status, 'pending'),
            createdBotId:
              typeof meta.created_bot_id === 'string' &&
              meta.created_bot_id.trim().length > 0
                ? meta.created_bot_id.trim()
                : null,
            createdBotName:
              typeof meta.created_bot_name === 'string' &&
              meta.created_bot_name.trim().length > 0
                ? meta.created_bot_name.trim()
                : null,
            createdBotAvatarRef:
              typeof meta.created_bot_avatar_ref === 'string' &&
              meta.created_bot_avatar_ref.trim().length > 0
                ? meta.created_bot_avatar_ref.trim()
                : null,
            offeredAt:
              typeof meta.offered_at === 'string' ? meta.offered_at : '',
          };
          const existingIdx = state.botOfferIndices.get(offerId);
          if (existingIdx !== undefined) {
            state.steps[existingIdx] = step;
          } else {
            state.botOfferIndices.set(offerId, state.steps.length);
            state.steps.push(step);
          }
        }
      } else if (code === 'bot.create_offer.resolved') {
        const meta =
          line.data.metadata && typeof line.data.metadata === 'object'
            ? line.data.metadata
            : {};
        const offerId =
          typeof meta.offer_id === 'string' ? meta.offer_id.trim() : '';
        const existingIdx = offerId
          ? state.botOfferIndices.get(offerId)
          : undefined;
        const prevStep =
          existingIdx !== undefined ? state.steps[existingIdx] : undefined;
        if (
          existingIdx !== undefined &&
          prevStep &&
          prevStep.kind === 'bot.create_offer'
        ) {
          const nextStatus = parseOfferStatus(meta.status, 'cancelled');
          const nextInboxItemId =
            typeof meta.inbox_item_id === 'string' &&
            meta.inbox_item_id.trim().length > 0
              ? meta.inbox_item_id.trim()
              : prevStep.inboxItemId;
          const isCreated =
            nextStatus === 'created' ||
            nextStatus === 'accepted' ||
            nextStatus === 'approved';
          const nextCreatedBotId =
            typeof meta.created_bot_id === 'string' &&
            meta.created_bot_id.trim().length > 0
              ? meta.created_bot_id.trim()
              : isCreated
                ? prevStep.createdBotId
                : null;
          const nextCreatedBotName =
            typeof meta.created_bot_name === 'string' &&
            meta.created_bot_name.trim().length > 0
              ? meta.created_bot_name.trim()
              : isCreated
                ? prevStep.createdBotName
                : null;
          const nextCreatedBotAvatar =
            typeof meta.created_bot_avatar_ref === 'string' &&
            meta.created_bot_avatar_ref.trim().length > 0
              ? meta.created_bot_avatar_ref.trim()
              : isCreated
                ? prevStep.createdBotAvatarRef
                : null;
          state.steps[existingIdx] = {
            ...prevStep,
            inboxItemId: nextInboxItemId,
            status: nextStatus,
            createdBotId: nextCreatedBotId,
            createdBotName: nextCreatedBotName,
            createdBotAvatarRef: nextCreatedBotAvatar,
          };
        }
      } else if (code === 'side_chat.merged') {
        const meta =
          line.data.metadata && typeof line.data.metadata === 'object'
            ? line.data.metadata
            : {};
        const sideChatId =
          typeof meta.side_chat_session_id === 'string' &&
          meta.side_chat_session_id.trim().length > 0
            ? meta.side_chat_session_id.trim()
            : typeof meta.side_chat_id === 'string' &&
                meta.side_chat_id.trim().length > 0
              ? meta.side_chat_id.trim()
              : `side-${line.seq}`;
        const rawMode = meta.mode;
        const mode: 'summary' | 'verbatim_tail' =
          rawMode === 'verbatim_tail' ? 'verbatim_tail' : 'summary';
        const turnsMerged =
          typeof meta.turns_merged === 'number' &&
          Number.isFinite(meta.turns_merged) &&
          meta.turns_merged > 0
            ? Math.trunc(meta.turns_merged)
            : 1;
        const title =
          typeof meta.title === 'string' && meta.title.trim().length > 0
            ? meta.title.trim()
            : 'btw';
        const metaConclusion =
          typeof meta.conclusion === 'string' &&
          meta.conclusion.trim().length > 0
            ? meta.conclusion.trim()
            : '';
        const rawText =
          typeof line.data.text === 'string' ? line.data.text.trim() : '';
        const summary =
          metaConclusion || stripSideChatConclusionEnvelope(rawText);
        state.steps.push({
          kind: 'side_chat.merged',
          key,
          turn: false,
          sideChatId,
          title,
          mode,
          summary,
          turnCount: turnsMerged,
        });
      } else if (code === 'workbench.lease_reclaimed') {
        const receiptStep = parseCleanupReceiptStep(
          key,
          line.data.text,
          line.data.metadata,
        );
        if (receiptStep) {
          state.steps.push(receiptStep);
        }
      } else if (code === 'bot.soul_proposal') {
        const meta =
          line.data.metadata && typeof line.data.metadata === 'object'
            ? line.data.metadata
            : {};
        const proposal = extractSoulEditProposalFromNotice(
          meta,
          `soul-${line.seq}`,
          typeof line.data.text === 'string' ? line.data.text : undefined,
        );
        if (proposal) {
          const step: SoulEditProposalStep = {
            kind: 'bot.soul_proposal',
            key,
            turn: false,
            proposal,
          };
          const existingIdx = state.soulProposalIndices.get(
            proposal.inboxItemId,
          );
          if (existingIdx !== undefined) {
            state.steps[existingIdx] = step;
          } else {
            state.soulProposalIndices.set(
              proposal.inboxItemId,
              state.steps.length,
            );
            state.steps.push(step);
          }
        }
      } else if (code === 'bot.soul_proposal.resolved') {
        const meta =
          line.data.metadata && typeof line.data.metadata === 'object'
            ? line.data.metadata
            : {};
        const targetId =
          typeof meta.inbox_item_id === 'string' && meta.inbox_item_id.trim()
            ? meta.inbox_item_id.trim()
            : typeof meta.proposal_id === 'string' && meta.proposal_id.trim()
              ? meta.proposal_id.trim()
              : '';
        const existingIdx = targetId
          ? state.soulProposalIndices.get(targetId)
          : undefined;
        const prevStep =
          existingIdx !== undefined ? state.steps[existingIdx] : undefined;
        if (
          existingIdx !== undefined &&
          prevStep &&
          prevStep.kind === 'bot.soul_proposal'
        ) {
          const nextStatus = parseSoulProposalStatus(
            meta.status,
            meta.decision,
          );
          state.steps[existingIdx] = {
            ...prevStep,
            proposal: {
              ...prevStep.proposal,
              status: nextStatus,
            },
          };
        }
      } else if (code === 'session.activity') {
        const activityStep = parseSessionActivityStep(
          key,
          line.seq,
          line.data.text,
          line.data.metadata,
          line.created_at ?? null,
        );
        if (activityStep) {
          state.steps.push(activityStep);
        }
      }
      break;
    }
    case 'session.updated': {
      const title = line.data.title;
      // 第一次得到标题（自动标题）不是改名，不显示。
      if (title && state.titled)
        state.steps.push({ kind: 'title', key, turn: false, title });
      if (title) state.titled = true;
      break;
    }
    case 'item': {
      const { item, meta } = line.data;
      const itemRunId =
        typeof meta.run_id === 'string' && meta.run_id.length > 0
          ? meta.run_id
          : undefined;
      if (item.type !== 'function_call') state.toolStepIndex = null;
      if (item.type === 'message' && item.role === 'user') {
        const { text, images } = contentParts(item.content);
        const inputId = meta.input_id ?? '';
        if (inputId.startsWith('resume:')) {
          state.steps.push({
            kind: 'resume',
            key,
            turn: true,
            seq: line.seq,
            at: meta.at,
            text,
          });
          break;
        }
        const workItemNotice = !meta.event
          ? parseWorkItemWakeNotice(text, line.source_kind)
          : null;
        if (workItemNotice) {
          state.steps.push({
            kind: 'work_item.notice',
            key,
            turn: true,
            seq: line.seq,
            at: meta.at,
            runId: itemRunId,
            variant: workItemNotice.variant,
            workItemId: workItemNotice.workItemId,
            workItemTitle: workItemNotice.workItemTitle,
            commentId: workItemNotice.commentId,
            question: workItemNotice.question,
            answerSummary: workItemNotice.answerSummary,
            commentBody: workItemNotice.commentBody,
            attachments: workItemNotice.attachments,
          });
          break;
        }
        const input = eventInput(text, meta.event, line.source_kind);
        const eventId = inputId.startsWith('event:')
          ? Number(inputId.slice('event:'.length))
          : null;
        if (input.kind === null || input.kind === 'owner.message')
          state.steps.push({
            kind: 'owner',
            key,
            turn: true,
            seq: line.seq,
            nodeId: line.node_id,
            parentNodeId: line.parent_node_id ?? state.lastNodeId,
            hasFileChangesAfter: line.has_file_changes_after,
            at: meta.at,
            eventId: Number.isFinite(eventId) ? eventId : null,
            inputId: inputId || null,
            input,
            images,
          });
        else {
          if (input.kind === 'delegation.done' && input.delegation)
            delegationDone(input, state.delegations);
          if (input.kind === 'approval.answered' && input.approval)
            heldAnswered(input, state.delegations);
          state.steps.push({
            kind: 'event',
            key,
            turn: true,
            seq: line.seq,
            at: meta.at,
            input,
            images,
          });
        }
      } else if (item.type === 'message') {
        const deliverables = parseDeliverables(meta.metadata);
        let lastTextIndex = -1;
        for (let idx = item.content.length - 1; idx >= 0; idx -= 1) {
          const part = item.content[idx];
          if (!part) continue;
          const partText =
            part.type === 'output_text' ? part.text : part.refusal;
          if (partText) {
            lastTextIndex = idx;
            break;
          }
        }
        for (const [index, part] of item.content.entries()) {
          const text = part.type === 'output_text' ? part.text : part.refusal;
          if (!text) continue;
          if (part.type === 'output_text') state.runTexts.push(text);
          state.steps.push({
            kind: 'text',
            key: `${key}:${index}`,
            turn: false,
            seq: line.seq,
            nodeId: line.node_id,
            at: meta.at,
            text,
            refusal: part.type === 'refusal',
            deliverables:
              index === lastTextIndex && deliverables.length > 0
                ? deliverables
                : undefined,
            runId: itemRunId,
          });
        }
      } else if (item.type === 'reasoning') {
        const text = item.summary
          .map((part) => part.text)
          .filter(Boolean)
          .join('\n\n');
        // 只有加密内容、没有 summary 的推理不显示。
        if (text)
          state.steps.push({
            kind: 'reasoning',
            key,
            turn: false,
            text,
            at: meta.at,
            runId: itemRunId,
          });
      } else if (item.type === 'function_call' && item.name === 'delegate') {
        state.toolStepIndex = null;
        const step = delegationCall(
          key,
          item.call_id,
          item.arguments,
          state.delegations,
          meta.at,
        );
        if (step) {
          state.steps.push(step);
          state.pending.set(item.call_id, step);
        }
      } else if (item.type === 'function_call') {
        const call: ToolCall = {
          callId: item.call_id,
          name: item.name,
          arguments: item.arguments,
          output: null,
          outcome: null,
          metadata: undefined,
        };
        const currentToolStep =
          state.toolStepIndex !== null
            ? state.steps[state.toolStepIndex]
            : undefined;
        if (
          currentToolStep?.kind === 'tools' &&
          state.toolResponse === meta.response_id &&
          state.toolStepIndex !== null
        ) {
          const nextCalls = [...currentToolStep.calls, call];
          const nextStep: Extract<Step, { kind: 'tools' }> = {
            ...currentToolStep,
            calls: nextCalls,
            runId: currentToolStep.runId ?? itemRunId,
          };
          state.steps[state.toolStepIndex] = nextStep;
          state.calls.set(item.call_id, {
            stepIndex: state.toolStepIndex,
            callIndex: nextCalls.length - 1,
            call,
          });
        } else {
          const nextStep: Extract<Step, { kind: 'tools' }> = {
            kind: 'tools',
            key,
            turn: false,
            calls: [call],
            at: meta.at,
            runId: itemRunId,
          };
          state.toolStepIndex = state.steps.length;
          state.toolResponse = meta.response_id;
          state.steps.push(nextStep);
          state.calls.set(item.call_id, {
            stepIndex: state.toolStepIndex,
            callIndex: 0,
            call,
          });
        }
      } else {
        const pendingStep = state.pending.get(item.call_id);
        if (pendingStep) {
          state.pending.delete(item.call_id);
          delegationResult(
            pendingStep,
            item.call_id,
            item.output,
            meta.outcome ?? 'success',
            meta.metadata,
            state.delegations,
          );
        } else {
          const known = state.calls.get(item.call_id);
          const result = {
            output: item.output,
            outcome: meta.outcome ?? 'success',
            metadata: meta.metadata,
          };
          if (known) {
            const targetStep = state.steps[known.stepIndex];
            if (targetStep?.kind === 'tools') {
              const updatedCall: ToolCall = { ...known.call, ...result };
              const nextCalls = [...targetStep.calls];
              nextCalls[known.callIndex] = updatedCall;
              state.steps[known.stepIndex] = {
                ...targetStep,
                calls: nextCalls,
              };
              state.calls.set(item.call_id, {
                ...known,
                call: updatedCall,
              });
            }
          } else {
            // 调用在更早、还没加载的那一页里：单独显示结果。
            state.steps.push({
              kind: 'tools',
              key,
              turn: false,
              calls: [
                { callId: item.call_id, name: '', arguments: '', ...result },
              ],
              at: meta.at,
              runId: itemRunId,
            });
          }
        }
      }
      break;
    }
  }
  if (line.node_id) {
    state.lastNodeId = line.node_id;
  }
}

function findPrefixSnapshot(
  records: readonly RecordLine[],
): StepsSnapshot | null {
  if (records.length === 0) return null;
  for (let i = snapshotCache.length - 1; i >= 0; i--) {
    const snap = snapshotCache[i];
    if (!snap) continue;
    const prev = snap.records;
    if (
      prev.length > 0 &&
      prev.length <= records.length &&
      records[0] === prev[0] &&
      records[prev.length - 1] === prev[prev.length - 1]
    ) {
      return snap;
    }
  }
  return null;
}

/**
 * 会话记录 -> 步骤（契约 §10.4）：按 `seq` 增量归约并保留结构共享；user message 是用户的话或
 * 一条事件；`function_call` 与它的 `function_call_output` 合成一步。
 */
export function buildSteps(records: readonly RecordLine[]): StepsResult {
  const cached = findPrefixSnapshot(records);
  if (cached && cached.records.length === records.length) {
    return cached.result;
  }
  const state = cached ? cloneState(cached.state) : createState();
  const start = cached ? cached.records.length : 0;
  for (let i = start; i < records.length; i++) {
    const line = records[i];
    if (line) applyRecord(state, line);
  }
  const result: StepsResult = { steps: state.steps, openRun: state.openRun };
  if (records.length > 0) {
    snapshotCache.push({ records: [...records], state, result });
    if (snapshotCache.length > MAX_CACHE) snapshotCache.shift();
  }
  return result;
}
