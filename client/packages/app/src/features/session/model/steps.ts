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
  InputImage,
  Step,
  StepsResult,
  TurnChangedFile,
} from './step-types';
import type { ToolCall } from './tool-view';

import type { InputContent, RecordLine, Timestamp } from '@/lib/api';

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
    lastNodeId: prev.lastNodeId,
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
    case 'run.ended':
      if (state.openRun === line.data.run_id) state.openRun = null;
      state.steps.push({
        kind: 'run.ended',
        key,
        turn: false,
        runId: line.data.run_id,
        at: line.data.at,
        startedAt: state.runStarts.get(line.data.run_id) ?? null,
        status: line.data.status,
        errorCode: line.data.error_code ?? null,
        errorMessage: line.data.error_message ?? null,
        text: state.runTexts.join('\n\n'),
        changedFiles: parseChangedFiles(line.data),
      });
      state.runTexts = [];
      break;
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
        const input = eventInput(text, meta.event);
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
          });
        }
      } else if (item.type === 'reasoning') {
        const text = item.summary
          .map((part) => part.text)
          .filter(Boolean)
          .join('\n\n');
        // 只有加密内容、没有 summary 的推理不显示。
        if (text)
          state.steps.push({ kind: 'reasoning', key, turn: false, text });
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
