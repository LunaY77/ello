import type { RawEnvelope } from '@/lib/api';

/**
 * Claude Code 的原始记录（`--output-format stream-json --verbose` 的 stdout，契约 §5.4）-> 可读的过程。
 * 认识的行：
 * - `system`/`init`：开始，带模型与执行目录；
 * - `assistant`：`message.content` 里的 `text`、`thinking`、`tool_use`；
 * - `user`：`message.content` 里的 `tool_result`，按 `tool_use_id` 配到对应的调用上；
 * - `result`：最终结果（`subtype`、`is_error`、`result`、`num_turns`、`duration_ms`）。
 * 其余的（别的 `system` 子类型、`stream_event`、`rate_limit_event`、解析不了的文字行、形状不对的行）
 * 都是“其他记录”：连续的合成一行，展开看原文。任何一行出错都只影响它自己，不会让整个过程渲染不出来。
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
  /** 参数，格式化后的 JSON。 */
  input: string;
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
  /** 原文：JSON 行格式化后的文字，或解析不了的那一行。 */
  raw: string;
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

/** Claude Code 内置工具的参数里，显示在工具名后面的那一项；不认识的工具取第一个字符串参数。 */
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

/**
 * 原始记录 -> 步骤。`ended` 是已经结束的运行：其中没有结果的工具调用标成被打断，不再显示“运行中”。
 * 同一次 `assistant` 消息里的工具调用放在同一步；`tool_result` 不论隔了多少行都配回对应的调用。
 */
export function buildRawSteps(
  lines: readonly RawEnvelope[],
  ended: ReadonlySet<string> = new Set(),
): RawSteps {
  const steps: RawStep[] = [];
  const calls = new Map<string, { call: RawCall; runId: string }>();
  let others: Extract<RawStep, { kind: 'other' }> | null = null;
  const other = (envelope: RawEnvelope, label: string, raw: string) => {
    if (!others || others.runId !== envelope.run_id) {
      others = {
        kind: 'other',
        key: `raw:${envelope.seq}`,
        runId: envelope.run_id,
        lines: [],
      };
      steps.push(others);
    }
    others.lines.push({ seq: envelope.seq, label, raw });
  };
  for (const envelope of lines) {
    const before = steps.length;
    try {
      readLine(envelope, steps, calls, other);
    } catch {
      // 形状不对的行：已经放进去的一半去掉，整行当“其他记录”。
      steps.length = before;
      other(envelope, '无法解析的记录', rawOf(envelope));
    }
    if (steps.length > before && steps.at(-1)?.kind !== 'other') others = null;
  }
  const open: string[] = [];
  for (const [id, { call, runId }] of calls) {
    if (call.status !== 'running') continue;
    if (ended.has(runId)) call.status = 'interrupted';
    else open.push(id);
  }
  return { steps, open };
}

function rawOf(envelope: RawEnvelope): string {
  if ('text' in envelope && typeof envelope.text === 'string')
    return envelope.text;
  return pretty('line' in envelope ? envelope.line : envelope);
}

function readLine(
  envelope: RawEnvelope,
  steps: RawStep[],
  calls: Map<string, { call: RawCall; runId: string }>,
  other: (envelope: RawEnvelope, label: string, raw: string) => void,
): void {
  const runId = envelope.run_id;
  const key = `raw:${envelope.seq}`;
  if (envelope.format === 'text' || !('line' in envelope)) {
    other(envelope, '文字', rawOf(envelope));
    return;
  }
  const line = envelope.line;
  if (!isObject(line)) {
    other(envelope, '无法解析的记录', rawOf(envelope));
    return;
  }
  const type = str(line.type) ?? '';
  const subtype = str(line.subtype);
  const label = subtype ? `${type}/${subtype}` : type || '未知类型';
  if (type === 'system' && subtype === 'init') {
    steps.push({ kind: 'init', key, runId, model: str(line.model) });
    return;
  }
  if (type === 'result') {
    const error = line.is_error === true || subtype !== 'success';
    let text = str(line.result) ?? '';
    // 结果通常就是最后一段话：同一次运行里刚说过的，不再重复一遍。
    const said = [...steps]
      .reverse()
      .find((step) => step.runId === runId && step.kind === 'text');
    if (said?.kind === 'text' && said.text.trim() === text.trim()) text = '';
    steps.push({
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
    let round: Extract<RawStep, { kind: 'tools' }> | null = null;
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
          steps.push({ kind: 'text', key: partKey, runId, text });
        round = null;
      } else if (part.type === 'thinking') {
        const text = str(part.thinking);
        if (text?.trim())
          steps.push({ kind: 'thinking', key: partKey, runId, text });
        round = null;
      } else if (part.type === 'redacted_thinking') {
        round = null;
      } else if (part.type === 'tool_use') {
        const id = str(part.id);
        if (!id) return;
        const call: RawCall = {
          id,
          name: str(part.name) ?? '工具',
          subject: subjectOf(part.input),
          input: pretty(part.input ?? {}),
          output: null,
          status: 'running',
          summary: null,
        };
        calls.set(id, { call, runId });
        if (!round) {
          round = { kind: 'tools', key: partKey, runId, calls: [] };
          steps.push(round);
        }
        round.calls.push(call);
      } else unknown.push(part);
    });
    if (unknown.length)
      other(envelope, `${label} 里不认识的内容`, pretty(unknown));
    return;
  }
  if (type === 'user' && Array.isArray(content)) {
    const unknown: unknown[] = [];
    for (const part of content) {
      const id = isObject(part) ? str(part.tool_use_id) : null;
      const known = id ? calls.get(id) : undefined;
      if (!isObject(part) || part.type !== 'tool_result' || !known) {
        unknown.push(part);
        continue;
      }
      const text = resultText(part.content);
      const error = part.is_error === true;
      known.call.output = text;
      known.call.status = error ? 'failed' : 'ok';
      known.call.summary = resultSummary(text, error);
    }
    if (unknown.length) other(envelope, '用户消息', pretty(unknown));
    return;
  }
  other(envelope, label, pretty(line));
}
