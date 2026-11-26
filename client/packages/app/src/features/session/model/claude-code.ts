import type { RawEnvelope } from '@/lib/api';

/**
 * Claude Code 的原始记录（`--output-format stream-json --verbose` 的 stdout，契约 §5.4）-> 可读的过程。
 */
export type RawStep =
  | { kind: 'init'; key: string; runId: string; model: string | null }
  | { kind: 'text'; key: string; runId: string; text: string }
  | { kind: 'thinking'; key: string; runId: string; text: string }
  | { kind: 'tools'; key: string; runId: string; calls: RawCall[] }
  | {
      kind: 'result';
      key: string;
      runId: string;
      ok: boolean;
      subtype: string;
      text: string;
      turns: number | null;
      durationMs: number | null;
    }
  | { kind: 'other'; key: string; runId: string; lines: RawOther[] };

/** Claude Code 的一次工具调用（`tool_use`）与它的结果（`tool_result`）。 */
export interface RawCall {
  id: string;
  name: string;
  /** 参数里最能说明在做什么的一项：路径、命令、模式…… */
  subject: string;
  /** 参数，格式化后的 JSON（延迟到展开时再序列化）。 */
  readonly input: string;
  /** 结果的文字；还没有结果时为 null。 */
  output: string | null;
  /** `running`：还没有结果；`interrupted`：运行结束了也没等到结果。 */
  status: 'running' | 'ok' | 'failed' | 'interrupted';
  /** 结果的一句话摘要。 */
  summary: string | null;
}

export interface RawOther {
  seq: number;
  /** 一句话说明：记录的类型，例如 `system/compact_boundary`、`文字`。 */
  label: string;
  /** 原文：JSON 行格式化后的文字，或解析不了的那一行（延迟到展开时再序列化）。 */
  readonly raw: string;
}

type Json = Record<string, unknown>;

function isObject(value: unknown): value is Json {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function str(value: unknown): string | null {
  return typeof value === 'string' ? value : null;
}

function num(value: unknown): number | null {
  return typeof value === 'number' && Number.isFinite(value) ? value : null;
}

function pretty(value: unknown): string {
  try {
    return JSON.stringify(value, null, 2);
  } catch {
    return typeof value === 'string' ? value : '';
  }
}

function createRawCall(
  id: string,
  name: string,
  subject: string,
  rawInput: unknown,
): RawCall {
  let cachedInput: string | null = null;
  return {
    id,
    name,
    subject,
    get input() {
      cachedInput ??= pretty(rawInput);
      return cachedInput;
    },
    output: null,
    status: 'running',
    summary: null,
  };
}

function createRawOther(
  seq: number,
  label: string,
  value: unknown,
  isRawText = false,
): RawOther {
  let cachedRaw: string | null =
    isRawText && typeof value === 'string' ? value : null;
  return {
    seq,
    label,
    get raw() {
      cachedRaw ??= pretty(value);
      return cachedRaw;
    },
  };
}

/** `tool_result` 的 `content`：字符串，或 `{type: 'text'|'image', …}` 的数组。 */
function resultText(content: unknown): string {
  if (typeof content === 'string') return content;
  if (!Array.isArray(content))
    return content === undefined ? '' : pretty(content);
  return content
    .map((part) => {
      if (!isObject(part)) return '';
      if (part.type === 'text') return str(part.text) ?? '';
      if (part.type === 'image') return '[图片]';
      return pretty(part);
    })
    .filter(Boolean)
    .join('\n');
}

const SUBJECT_KEYS = [
  'file_path',
  'command',
  'pattern',
  'path',
  'url',
  'query',
  'description',
  'prompt',
];

function subjectOf(input: unknown): string {
  if (!isObject(input)) return '';
  for (const key of SUBJECT_KEYS) {
    const value = str(input[key]);
    if (value) return oneLine(value);
  }
  for (const value of Object.values(input))
    if (typeof value === 'string' && value) return oneLine(value);
  return '';
}

function oneLine(text: string): string {
  const line = text.replace(/\s+/g, ' ').trim();
  return line.length > 120 ? `${line.slice(0, 120)}…` : line;
}

function firstLine(text: string): string | null {
  const line = text
    .split('\n')
    .find((entry) => entry.trim())
    ?.trim();
  if (!line) return null;
  return line.length > 80 ? `${line.slice(0, 80)}…` : line;
}

/** 结果的一句话摘要：多行时说行数，否则是那一行。 */
function resultSummary(text: string, error: boolean): string | null {
  const lines = text.replace(/\n+$/, '').split('\n');
  if (error) return firstLine(text) ?? '失败';
  if (lines.length > 1) return `${lines.length} 行输出`;
  return firstLine(text);
}

export interface RawSteps {
  steps: RawStep[];
  /** 调用了工具、还没有结果的 `tool_use` 的 ID。 */
  open: string[];
}

interface CallLocation {
  stepIndex: number;
  callIndex: number;
  call: RawCall;
  runId: string;
}

interface RawBuilderState {
  steps: RawStep[];
  calls: Map<string, CallLocation>;
  otherIndex: number | null;
}

interface RawSnapshot {
  lines: readonly RawEnvelope[];
  state: RawBuilderState;
}

const MAX_RAW_CACHE = 8;
const rawCache: RawSnapshot[] = [];

function cloneRawState(prev: RawBuilderState): RawBuilderState {
  return {
    steps: [...prev.steps],
    calls: new Map(prev.calls),
    otherIndex: prev.otherIndex,
  };
}

function findRawPrefix(lines: readonly RawEnvelope[]): RawSnapshot | null {
  if (lines.length === 0) return null;
  for (let i = rawCache.length - 1; i >= 0; i--) {
    const snap = rawCache[i];
    if (!snap) continue;
    const prev = snap.lines;
    if (
      prev.length > 0 &&
      prev.length <= lines.length &&
      lines[0] === prev[0] &&
      lines[prev.length - 1] === prev[prev.length - 1]
    ) {
      return snap;
    }
  }
  return null;
}

/**
 * 原始记录 -> 步骤。按 `seq` 增量归约并保留结构共享，`JSON.stringify` 延迟到展开时再做。
 */
export function buildRawSteps(
  lines: readonly RawEnvelope[],
  ended: ReadonlySet<string> = new Set(),
): RawSteps {
  const cached = findRawPrefix(lines);
  let state: RawBuilderState;
  if (cached && cached.lines.length === lines.length) {
    state = cloneRawState(cached.state);
  } else {
    state = cached
      ? cloneRawState(cached.state)
      : { steps: [], calls: new Map(), otherIndex: null };
    const start = cached ? cached.lines.length : 0;
    for (let i = start; i < lines.length; i++) {
      const envelope = lines[i];
      if (envelope) applyEnvelope(state, envelope);
    }
    if (lines.length > 0) {
      rawCache.push({ lines: [...lines], state: cloneRawState(state) });
      if (rawCache.length > MAX_RAW_CACHE) rawCache.shift();
    }
  }
  const open: string[] = [];
  for (const [id, loc] of state.calls) {
    if (loc.call.status !== 'running') continue;
    if (ended.has(loc.runId)) {
      const targetStep = state.steps[loc.stepIndex];
      if (targetStep?.kind === 'tools') {
        const nextCalls = [...targetStep.calls];
        nextCalls[loc.callIndex] = { ...loc.call, status: 'interrupted' };
        state.steps[loc.stepIndex] = { ...targetStep, calls: nextCalls };
      }
    } else {
      open.push(id);
    }
  }
  return { steps: state.steps, open };
}

function applyEnvelope(state: RawBuilderState, envelope: RawEnvelope): void {
  const other = (label: string, value: unknown, isRawText = false) => {
    const otherIdx = state.otherIndex;
    const existing = otherIdx !== null ? state.steps[otherIdx] : undefined;
    const item = createRawOther(envelope.seq, label, value, isRawText);
    if (
      otherIdx !== null &&
      existing?.kind === 'other' &&
      existing.runId === envelope.run_id
    ) {
      state.steps[otherIdx] = {
        ...existing,
        lines: [...existing.lines, item],
      };
      return;
    }
    state.otherIndex = state.steps.length;
    state.steps.push({
      kind: 'other',
      key: `raw:${envelope.seq}`,
      runId: envelope.run_id,
      lines: [item],
    });
  };
  const before = state.steps.length;
  try {
    readLine(envelope, state, other);
  } catch {
    state.steps.length = before;
    other('无法解析的记录', rawValueOf(envelope), envelope.format === 'text');
  }
  if (state.steps.length > before && state.steps.at(-1)?.kind !== 'other') {
    state.otherIndex = null;
  }
}

function rawValueOf(envelope: RawEnvelope): unknown {
  if ('text' in envelope && typeof envelope.text === 'string')
    return envelope.text;
  return 'line' in envelope ? envelope.line : envelope;
}

function readLine(
  envelope: RawEnvelope,
  state: RawBuilderState,
  other: (label: string, value: unknown, isRawText?: boolean) => void,
): void {
  const runId = envelope.run_id;
  const key = `raw:${envelope.seq}`;
  if (envelope.format === 'text' || !('line' in envelope)) {
    other('文字', rawValueOf(envelope), true);
    return;
  }
  const line = envelope.line;
  if (!isObject(line)) {
    other('无法解析的记录', rawValueOf(envelope));
    return;
  }
  const type = str(line.type) ?? '';
  const subtype = str(line.subtype);
  const label = subtype ? `${type}/${subtype}` : type || '未知类型';
  if (type === 'system' && subtype === 'init') {
    state.steps.push({ kind: 'init', key, runId, model: str(line.model) });
    return;
  }
  if (type === 'result') {
    const error = line.is_error === true || subtype !== 'success';
    let text = str(line.result) ?? '';
    const said = [...state.steps]
      .reverse()
      .find((step) => step.runId === runId && step.kind === 'text');
    if (said?.kind === 'text' && said.text.trim() === text.trim()) text = '';
    state.steps.push({
      kind: 'result',
      key,
      runId,
      ok: !error,
      subtype: subtype ?? '',
      text,
      turns: num(line.num_turns),
      durationMs: num(line.duration_ms),
    });
    return;
  }
  const message = isObject(line.message) ? line.message : null;
  const content = message?.content;
  if (type === 'assistant' && Array.isArray(content)) {
    let roundIndex: number | null = null;
    const unknown: unknown[] = [];
    content.forEach((part, index) => {
      if (!isObject(part)) {
        unknown.push(part);
        return;
      }
      const partKey = `${key}:${index}`;
      if (part.type === 'text') {
        const text = str(part.text);
        if (text?.trim())
          state.steps.push({ kind: 'text', key: partKey, runId, text });
        roundIndex = null;
      } else if (part.type === 'thinking') {
        const text = str(part.thinking);
        if (text?.trim())
          state.steps.push({ kind: 'thinking', key: partKey, runId, text });
        roundIndex = null;
      } else if (part.type === 'redacted_thinking') {
        roundIndex = null;
      } else if (part.type === 'tool_use') {
        const id = str(part.id);
        if (!id) return;
        const call = createRawCall(
          id,
          str(part.name) ?? '工具',
          subjectOf(part.input),
          part.input ?? {},
        );
        if (roundIndex === null) {
          roundIndex = state.steps.length;
          state.steps.push({
            kind: 'tools',
            key: partKey,
            runId,
            calls: [call],
          });
          state.calls.set(id, {
            stepIndex: roundIndex,
            callIndex: 0,
            call,
            runId,
          });
        } else {
          const round = state.steps[roundIndex];
          if (round?.kind === 'tools') {
            round.calls.push(call);
            state.calls.set(id, {
              stepIndex: roundIndex,
              callIndex: round.calls.length - 1,
              call,
              runId,
            });
          }
        }
      } else unknown.push(part);
    });
    if (unknown.length) other(`${label} 里不认识的内容`, unknown);
    return;
  }
  if (type === 'user' && Array.isArray(content)) {
    const unknown: unknown[] = [];
    for (const part of content) {
      const id = isObject(part) ? str(part.tool_use_id) : null;
      const known = id ? state.calls.get(id) : undefined;
      if (!isObject(part) || part.type !== 'tool_result' || !id || !known) {
        unknown.push(part);
        continue;
      }
      const text = resultText(part.content);
      const error = part.is_error === true;
      const updatedCall: RawCall = {
        ...known.call,
        output: text,
        status: error ? 'failed' : 'ok',
        summary: resultSummary(text, error),
      };
      const targetStep = state.steps[known.stepIndex];
      if (targetStep?.kind === 'tools') {
        const nextCalls = [...targetStep.calls];
        nextCalls[known.callIndex] = updatedCall;
        state.steps[known.stepIndex] = { ...targetStep, calls: nextCalls };
      }
      state.calls.set(id, { ...known, call: updatedCall });
    }
    if (unknown.length) other('用户消息', unknown);
    return;
  }
  other(label, line);
}
