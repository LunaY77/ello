import { eventInput, type EventInput } from './event-input';
import type { ToolCall } from './tool-view';

import type {
  InputContent,
  RecordLine,
  RunEndStatus,
  Timestamp,
} from '@/lib/api';

/** 交付的一条输入里的图片：`image_ref` 是 `<seq>:<下标>`，从图片接口取。 */
export interface InputImage {
  ref: string | null;
  /** 记录里仍是内联 data URL 时（API 没有换成 ref）直接用。 */
  url: string | null;
}

/**
 * 对话视图里的一步。`turn` 为 true 的步骤开始新的一段（之前留出段间距）：
 * 主人的话、别的事件、进程重启后的续跑都开始新的一段。
 */
export type Step =
  | {
      kind: 'owner';
      key: string;
      turn: true;
      seq: number;
      at: Timestamp;
      eventId: number | null;
      input: EventInput;
      images: InputImage[];
    }
  | {
      kind: 'event';
      key: string;
      turn: true;
      seq: number;
      at: Timestamp;
      input: EventInput;
      images: InputImage[];
    }
  | {
      kind: 'resume';
      key: string;
      turn: true;
      seq: number;
      at: Timestamp;
      text: string;
    }
  | { kind: 'reasoning'; key: string; turn: false; text: string }
  | { kind: 'text'; key: string; turn: false; text: string; refusal: boolean }
  | { kind: 'tools'; key: string; turn: false; calls: ToolCall[] }
  | {
      kind: 'run.started';
      key: string;
      turn: false;
      runId: string;
      at: Timestamp;
    }
  | {
      kind: 'run.ended';
      key: string;
      turn: false;
      runId: string;
      at: Timestamp;
      startedAt: Timestamp | null;
      status: RunEndStatus;
      errorCode: string | null;
      errorMessage: string | null;
      /** 这次运行里 Agent 说的全部文字，供“复制回答”。 */
      text: string;
    }
  | {
      kind: 'compaction';
      key: string;
      turn: false;
      tokensBefore: number;
      summary: string;
    }
  | { kind: 'prune'; key: string; turn: false }
  | { kind: 'title'; key: string; turn: false; title: string }
  | DelegationStep
  | {
      /** 续接：同一个子会话再交代一件事。卡片在第一次委派那里，这里只留一行指向它。 */
      kind: 'delegation.more';
      key: string;
      turn: false;
      agent: string;
      task: string;
      childSessionId: string | null;
      /** 合并进的那张卡片的 key；卡片不在已加载的记录里时为 null。 */
      cardKey: string | null;
      /** 外壳拒绝了这次续接（子会话不对、目录不在边界内……）时的原因。 */
      error: string | null;
      /** 这次续接被许可闸拦下、交给主人审批时的审批；没被拦下时为 null。 */
      approval: HeldApproval | null;
      /** 调用的原始参数（审批卡片显示用）。 */
      args: string;
    }
  | {
      /** Ello 用 `delegate` 的 `cancel` 叫停了一个子会话。 */
      kind: 'delegation.cancel';
      key: string;
      turn: false;
      childSessionId: string | null;
      /** 外壳给出的叫停前状态；历史记录缺少该字段或结果还没写入时为 null。 */
      was: CancelWas | null;
      /** 外壳说真的停下了；结果还没写入时为 null。 */
      cancelled: boolean | null;
      /**
       * 要叫停的任务还在排队：新记录由 `was === 'queued'` 直接确定；历史记录无 `was` 字段时，
       * 由 `cancelled: false` 搭配父会话的已取消回执推断。
       */
      withdrawn: boolean;
      /** 这次叫停之后，父会话收到了这个子会话已取消的回执（仅在结果缺少 `was` 时作兜底）。 */
      receiptCancelled: boolean;
      /** 外壳没有执行这次叫停（参数不对、审批允许后执行失败……）时的原因；任务可能还在跑。 */
      error: string | null;
      /** 这次叫停被许可闸拦下、交给主人审批时的审批；没被拦下时为 null。 */
      approval: HeldApproval | null;
      /** 调用的原始参数（审批卡片显示用）。 */
      args: string;
    };

/** `delegate(action="cancel")` 结果里的 `was` 字段。 */
export type CancelWas = 'running' | 'queued' | 'already_ended';

/** 解析 `delegate(action="cancel")` 的 `was` 字段；不认识或缺失时返回 null。 */
export function parseCancelWas(value: unknown): CancelWas | null {
  return value === 'running' || value === 'queued' || value === 'already_ended'
    ? value
    : null;
}

/** 一次交给子会话的任务（`delegate` 的 `start`），续接的任务合并在 `rounds` 里。 */
export interface DelegationStep {
  kind: 'delegation';
  key: string;
  turn: false;
  agent: string;
  /** 第一次和之后续接的任务，按时间。 */
  rounds: DelegationRound[];
  /** 工具结果里的 `child_session_id`；结果还没写入、或交出去失败时为 null。 */
  childSessionId: string | null;
  /** 工具调用失败（Agent 不存在、目录不在边界内……）时的原因。 */
  error: string | null;
}

export interface DelegationRound {
  callId: string;
  task: string;
  /** 交出时在它前面排队的会话数（`queued_behind`）；结果还没写入时为 null。 */
  queuedBehind: number | null;
  /** 父会话收到的这一轮的回执（`delegation.done`）。 */
  done: { status: string; text: string } | null;
  /**
   * 外壳拒绝了这一轮（工具结果是错误，或审批允许后执行时被拒绝）时的原因；这一轮没有交出去，
   * 不会有回执。
   */
  error: string | null;
  /** 这一轮被许可闸拦下、交给主人审批时的审批；没被拦下时为 null。 */
  approval: HeldApproval | null;
  /** 调用的原始参数（审批卡片显示用）。 */
  args: string;
}

/**
 * 被许可闸拦下的一次 `delegate`（契约 §2.7、§8.5）：工具结果只是“已提交主人审批（#id）”，
 * 审批终结时父会话收到 `approval.answered`（§3.3）。`state` 来自已加载的记录：
 * - `waiting`：还没有终结（等回答、已同意、执行中），实时状态看审批单；
 * - `executed`：允许并交出去了，卡片拿到子会话 ID，之后和没被拦下的一样；
 * - `failed`：允许后执行失败，原因记在那一轮的 `error`；
 * - `denied`：主人没有批准，没有交出去；
 * - `uncertain`：执行时外壳重启，不知道交没交出去。
 * 历史记录中执行失败仍标为 `executed` 时，正文解析不了 JSON 同样落到 `error`。
 */
export interface HeldApproval {
  id: number;
  state: 'waiting' | 'executed' | 'failed' | 'denied' | 'uncertain';
}

export interface StepsResult {
  steps: Step[];
  /** 已加载的记录里开始了、还没有结束的运行。 */
  openRun: string | null;
}

function contentParts(content: string | InputContent[]): {
  text: string;
  images: InputImage[];
} {
  if (typeof content === 'string') return { text: content, images: [] };
  const texts: string[] = [];
  const images: InputImage[] = [];
  for (const part of content) {
    if (part.type === 'input_text') texts.push(part.text);
    else
      images.push({
        ref: part.image_ref ?? null,
        url: part.image_url ?? null,
      });
  }
  return { text: texts.join('\n'), images };
}

/**
 * 会话记录 -> 步骤（契约 §10.4）：user message 是主人的话或一条事件；`function_call` 与它的
 * `function_call_output` 合成一步，同一次模型请求连续发出的调用放在同一步；reasoning 只显示 summary。
 */
export function buildSteps(records: readonly RecordLine[]): StepsResult {
  const steps: Step[] = [];
  const calls = new Map<string, ToolCall>();
  const runStarts = new Map<string, Timestamp>();
  let runTexts: string[] = [];
  let openRun: string | null = null;
  let titled = false;
  // 上一条 item 是 function_call 时它所在的那一步与 response_id，用来把同一次请求的调用合在一起。
  let toolStep: Extract<Step, { kind: 'tools' }> | null = null;
  let toolResponse: string | undefined;
  // 委派：子会话 ID 或 call_id -> 卡片；call_id -> 还没写入结果的委派类步骤。
  const delegations: Delegations = {
    byChild: new Map(),
    byCall: new Map(),
    cancels: new Map(),
    held: new Map(),
  };
  const pending = new Map<string, DelegationLike>();
  for (const line of records) {
    const key = `r:${line.seq}`;
    if (line.kind !== 'item') toolStep = null;
    switch (line.kind) {
      case 'session.created':
        break;
      case 'run.started':
        openRun = line.data.run_id;
        runStarts.set(line.data.run_id, line.data.at);
        runTexts = [];
        steps.push({
          kind: 'run.started',
          key,
          turn: false,
          runId: line.data.run_id,
          at: line.data.at,
        });
        break;
      case 'run.ended':
        if (openRun === line.data.run_id) openRun = null;
        steps.push({
          kind: 'run.ended',
          key,
          turn: false,
          runId: line.data.run_id,
          at: line.data.at,
          startedAt: runStarts.get(line.data.run_id) ?? null,
          status: line.data.status,
          errorCode: line.data.error_code,
          errorMessage: line.data.error_message,
          text: runTexts.join('\n\n'),
        });
        runTexts = [];
        break;
      case 'compaction':
        steps.push({
          kind: 'compaction',
          key,
          turn: false,
          tokensBefore: line.data.tokens_before,
          summary: line.data.summary,
        });
        break;
      case 'prune':
        steps.push({ kind: 'prune', key, turn: false });
        break;
      case 'session.updated': {
        const title = line.data.title;
        // 第一次得到标题（自动标题）不是改名，不显示。
        if (title && titled)
          steps.push({ kind: 'title', key, turn: false, title });
        if (title) titled = true;
        break;
      }
      case 'item': {
        const { item, meta } = line.data;
        if (item.type !== 'function_call') toolStep = null;
        if (item.type === 'message' && item.role === 'user') {
          const { text, images } = contentParts(item.content);
          const inputId = meta.input_id ?? '';
          if (inputId.startsWith('resume:')) {
            steps.push({
              kind: 'resume',
              key,
              turn: true,
              seq: line.seq,
              at: meta.at,
              text,
            });
            break;
          }
          const input = eventInput(text, meta.event);
          const eventId = inputId.startsWith('event:')
            ? Number(inputId.slice('event:'.length))
            : null;
          // 没有事件头的输入（旧记录或外部 Harness）按主人的话显示。
          if (input.kind === null || input.kind === 'owner.message')
            steps.push({
              kind: 'owner',
              key,
              turn: true,
              seq: line.seq,
              at: meta.at,
              eventId: Number.isFinite(eventId) ? eventId : null,
              input,
              images,
            });
          else {
            if (input.kind === 'delegation.done' && input.delegation)
              delegationDone(input, delegations);
            if (input.kind === 'approval.answered' && input.approval)
              heldAnswered(input, delegations);
            steps.push({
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
          for (const [index, part] of item.content.entries()) {
            const text = part.type === 'output_text' ? part.text : part.refusal;
            if (!text) continue;
            if (part.type === 'output_text') runTexts.push(text);
            steps.push({
              kind: 'text',
              key: `${key}:${index}`,
              turn: false,
              text,
              refusal: part.type === 'refusal',
            });
          }
        } else if (item.type === 'reasoning') {
          const text = item.summary
            .map((part) => part.text)
            .filter(Boolean)
            .join('\n\n');
          // 只有加密内容、没有 summary 的推理不显示。
          if (text) steps.push({ kind: 'reasoning', key, turn: false, text });
        } else if (item.type === 'function_call' && item.name === 'delegate') {
          toolStep = null;
          const step = delegationCall(
            key,
            item.call_id,
            item.arguments,
            delegations,
          );
          if (step) {
            steps.push(step);
            pending.set(item.call_id, step);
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
          calls.set(item.call_id, call);
          if (toolStep && toolResponse === meta.response_id) {
            toolStep.calls.push(call);
          } else {
            toolStep = { kind: 'tools', key, turn: false, calls: [call] };
            toolResponse = meta.response_id;
            steps.push(toolStep);
          }
        } else {
          const pendingStep = pending.get(item.call_id);
          if (pendingStep) {
            delegationResult(
              pendingStep,
              item.call_id,
              item.output,
              meta.outcome ?? 'success',
              meta.metadata,
              delegations,
            );
          } else {
            const known = calls.get(item.call_id);
            const result = {
              output: item.output,
              outcome: meta.outcome ?? 'success',
              metadata: meta.metadata,
            };
            if (known) Object.assign(known, result);
            else
              // 调用在更早、还没加载的那一页里：单独显示结果。
              steps.push({
                kind: 'tools',
                key,
                turn: false,
                calls: [
                  { callId: item.call_id, name: '', arguments: '', ...result },
                ],
              });
          }
        }
        break;
      }
    }
  }
  return { steps, openRun };
}

// ---- 委派 ----

type DelegationLike = Extract<
  Step,
  { kind: 'delegation' | 'delegation.more' | 'delegation.cancel' }
>;

interface Delegations {
  /** 子会话 ID -> 它的卡片（续接据此合并）。 */
  byChild: Map<string, DelegationStep>;
  /** 每一轮的 call_id -> 卡片与那一轮（回执据此对上）。 */
  byCall: Map<string, { card: DelegationStep; round: DelegationRound }>;
  /** 子会话 ID -> 最近一次叫停它的那一行（排队中被撤销时据此改说法）。 */
  cancels: Map<string, Extract<Step, { kind: 'delegation.cancel' }>>;
  /** 被许可闸拦下的调用的 call_id -> 那一步（`approval.answered` 据此对上）。 */
  held: Map<string, { step: DelegationLike; approval: HeldApproval }>;
}

export function parseObject(text: string): Record<string, unknown> | null {
  try {
    const value: unknown = JSON.parse(text || '{}');
    return value && typeof value === 'object' && !Array.isArray(value)
      ? (value as Record<string, unknown>)
      : null;
  } catch {
    return null;
  }
}

function text(value: unknown): string | null {
  return typeof value === 'string' && value ? value : null;
}

/** `delegate` 调用 -> 卡片、续接的一行或叫停的一行；参数解析不了时也给一张卡片，不丢这次调用。 */
function delegationCall(
  key: string,
  callId: string,
  args: string,
  delegations: Delegations,
): DelegationLike | null {
  const input = parseObject(args) ?? {};
  if (input.action === 'cancel')
    return {
      kind: 'delegation.cancel',
      key,
      turn: false,
      childSessionId: text(input.session_id),
      was: null,
      cancelled: null,
      withdrawn: false,
      receiptCancelled: false,
      error: null,
      approval: null,
      args,
    };
  const agent = text(input.agent) ?? '';
  const task = text(input.task) ?? '';
  const round: DelegationRound = {
    callId,
    task,
    queuedBehind: null,
    done: null,
    error: null,
    approval: null,
    args,
  };
  const target = text(input.continue_session);
  const card = target ? delegations.byChild.get(target) : undefined;
  if (target) {
    if (card) {
      card.rounds.push(round);
      delegations.byCall.set(callId, { card, round });
    }
    return {
      kind: 'delegation.more',
      key,
      turn: false,
      agent: agent || card?.agent || '',
      task,
      childSessionId: target,
      cardKey: card?.key ?? null,
      error: null,
      approval: null,
      args,
    };
  }
  const step: DelegationStep = {
    kind: 'delegation',
    key,
    turn: false,
    agent,
    rounds: [round],
    childSessionId: null,
    error: null,
  };
  delegations.byCall.set(callId, { card: step, round });
  return step;
}

/**
 * 工具结果写入：卡片拿到子会话 ID 与排队数；失败时记下原因。被许可闸拦下的调用（结果带
 * `metadata.approval_id`）还没有交出去，只记下审批，等 `approval.answered`。
 */
function delegationResult(
  step: DelegationLike,
  callId: string,
  output: string | InputContent[],
  outcome: string,
  metadata: unknown,
  delegations: Delegations,
): void {
  const raw = typeof output === 'string' ? output : '';
  const approvalId = heldId(metadata);
  if (approvalId !== null && outcome === 'success') {
    // 第一次委派的审批记在它那一轮上（卡片看 `rounds[0]`），续接也记在合并进的那一轮上。
    const approval: HeldApproval = { id: approvalId, state: 'waiting' };
    if (step.kind !== 'delegation') step.approval = approval;
    // 被拦下的叫停：执行器撤销排队的任务时，回执先于执行结果到，这里先登记好让回执对上。
    if (step.kind === 'delegation.cancel' && step.childSessionId)
      delegations.cancels.set(step.childSessionId, step);
    const entry = delegations.byCall.get(callId);
    if (entry) entry.round.approval = approval;
    delegations.held.set(callId, { step, approval });
    return;
  }
  applyResult(
    step,
    callId,
    outcome === 'success' ? parseObject(raw) : null,
    rejection(raw),
    delegations,
  );
}

/** 交出去的结果（工具结果，或审批允许后执行器的结果）：`result` 解析不了时这次没有交出去，原因是 `error`。 */
function applyResult(
  step: DelegationLike,
  callId: string,
  result: Record<string, unknown> | null,
  reason: string,
  delegations: Delegations,
): void {
  if (step.kind === 'delegation.cancel') {
    // 解析不了的结果是外壳没有执行：不是“已经结束了”，任务可能还在跑。
    if (!result) {
      step.error = reason;
      if (step.childSessionId) delegations.cancels.delete(step.childSessionId);
      return;
    }
    const was = parseCancelWas(result.was);
    step.was = was;
    step.cancelled = result.cancelled === true;
    step.childSessionId ??= text(result.session_id);
    if (was !== null) {
      step.withdrawn = was === 'queued';
      if (step.childSessionId) delegations.cancels.delete(step.childSessionId);
      return;
    }
    if (!step.cancelled && step.receiptCancelled) step.withdrawn = true;
    if (step.childSessionId) delegations.cancels.set(step.childSessionId, step);
    return;
  }
  const entry = delegations.byCall.get(callId);
  const child = text(result?.child_session_id);
  const error = result ? null : reason;
  if (entry) {
    entry.round.error = error;
    if (typeof result?.queued_behind === 'number')
      entry.round.queuedBehind = result.queued_behind;
  }
  if (step.kind === 'delegation.more') {
    step.childSessionId ??= child;
    step.error = error;
    return;
  }
  if (error) {
    step.error = error;
    return;
  }
  step.childSessionId = child;
  if (child) delegations.byChild.set(child, step);
}

function heldId(metadata: unknown): number | null {
  if (typeof metadata !== 'object' || metadata === null) return null;
  const id = (metadata as { approval_id?: unknown }).approval_id;
  return typeof id === 'number' && Number.isInteger(id) ? id : null;
}

/**
 * 被拦下的委派的审批终结了（`approval.answered`，正文是执行器的结果）：
 * - `status === 'failed'` 直接按执行失败处理并记录原因；
 * - `status === 'executed'` 按工具结果处理（历史记录若正文不是 JSON 仍回退记失败）；
 * - `denied`、`uncertain` 只改审批状态。
 * 交出去了的那条回执不再显示结果的 JSON。
 */
function heldAnswered(input: EventInput, delegations: Delegations): void {
  const answer = input.approval;
  if (!answer) return;
  const held = delegations.held.get(answer.callId);
  if (!held) return;
  delegations.held.delete(answer.callId);
  const { step, approval } = held;
  approval.state =
    answer.status === 'uncertain'
      ? 'uncertain'
      : answer.status === 'denied' || answer.decision === 'denied'
        ? 'denied'
        : answer.status === 'failed'
          ? 'failed'
          : 'executed';
  if (approval.state === 'failed') {
    applyResult(
      step,
      answer.callId,
      null,
      executionFailure(input.body),
      delegations,
    );
    return;
  }
  if (approval.state !== 'executed') return;
  const result = parseObject(input.body.trim());
  applyResult(
    step,
    answer.callId,
    result,
    executionFailure(input.body),
    delegations,
  );
  if (result) input.body = '';
}

/** 外壳拒绝时工具结果的第一行，去掉错误码前缀（`Error (B2101): `）。 */
function rejection(raw: string): string {
  const line = raw.split('\n', 1)[0]?.trim() ?? '';
  return line.replace(/^Error \([A-Z]\d+\):\s*/, '') || '没能交出去';
}

/** 审批允许后执行器的失败（`执行失败（B2101）：<原因>`、`执行失败：<原因>`），去掉前缀。 */
export function executionFailure(raw: string): string {
  const line = raw.trim().split('\n', 1)[0]?.trim() ?? '';
  return line.replace(/^执行失败(（[^）]*）)?：\s*/, '') || line || '执行失败';
}

/** 回执：对上那一轮，补上只有文字时缺的子会话 ID。 */
function delegationDone(input: EventInput, delegations: Delegations): void {
  const delegation = input.delegation;
  if (!delegation) return;
  const entry = delegations.byCall.get(delegation.callId);
  const child = delegation.childSessionId ?? entry?.card.childSessionId;
  const cancel = child ? delegations.cancels.get(child) : undefined;
  if (cancel && delegation.status === 'cancelled') {
    cancel.receiptCancelled = true;
    if (cancel.was === null && cancel.cancelled === false)
      cancel.withdrawn = true;
  }
  // 结果还没写入的叫停（被拦下、等审批）留着，等结果写入时再判断。
  if (child && cancel && (cancel.was !== null || cancel.cancelled !== null))
    delegations.cancels.delete(child);
  if (!entry) return;
  entry.round.done = { status: delegation.status, text: input.body };
  delegation.childSessionId ??= entry.card.childSessionId;
  if (!delegation.agent) delegation.agent = entry.card.agent;
}
