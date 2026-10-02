import type { ModelResponse, PendingRequest, RunUsage, SessionEvent, SessionRecord } from '@ello/protocol';

type RunEnded = Extract<SessionRecord, { kind: 'run.ended' }>;

/** 本次输入所在运行的观察结果；由 bindEvent 逐条折叠该会话的事件得到。 */
export interface Binding {
  readonly inputId: string;
  /** 最近一次开始的运行：run.started 记录或 status.changed(running)。 */
  readonly latestRun: string | null;
  /** 本次输入被交付到的运行。 */
  readonly runId: string | null;
  /** 绑定之后、终态之前的最后一条模型响应。 */
  readonly lastResponse: ModelResponse | null;
  /** 最后一条 usage.changed 的 total；没有时为 null。 */
  readonly usage: RunUsage | null;
  /** 本次运行中模型提出的问题（只在 --resume 一个交互会话时出现）。 */
  readonly asked: PendingRequest | null;
  readonly ended: RunEnded | null;
}

export function initialBinding(inputId: string): Binding {
  return { inputId, latestRun: null, runId: null, lastResponse: null, usage: null, asked: null, ended: null };
}

/** 纯函数：折叠一条事件。终态之后不再变化。 */
export function bindEvent(state: Binding, event: SessionEvent): Binding {
  if (state.ended) return state;
  const body = event.body;
  switch (body.type) {
    case 'status.changed':
      return body.status.state === 'running' && body.status.run_id ? { ...state, latestRun: body.status.run_id } : state;
    case 'usage.changed':
      return { ...state, usage: body.usage.total };
    case 'request.opened':
      return state.runId !== null && body.request.run_id === state.runId && !state.asked
        ? { ...state, asked: body.request }
        : state;
    case 'record':
      return bindRecord(state, body.record);
    default:
      return state;
  }
}

function bindRecord(state: Binding, record: SessionRecord): Binding {
  switch (record.kind) {
    case 'run.started':
      return { ...state, latestRun: record.data.run_id };
    case 'message': {
      const message = record.data;
      if (message.kind === 'response') return state.runId ? { ...state, lastResponse: message } : state;
      if (state.runId) return state;
      const ids = (message.metadata as { input_ids?: unknown } | null)?.input_ids;
      return Array.isArray(ids) && ids.includes(state.inputId) ? { ...state, runId: state.latestRun } : state;
    }
    case 'run.ended':
      return state.runId !== null && record.data.run_id === state.runId ? { ...state, ended: record } : state;
    default:
      return state;
  }
}

/** 一条模型响应中全部文本 part 的拼接。 */
export function responseText(response: ModelResponse | null): string {
  if (!response) return '';
  return response.parts.map((part) => (part.part_kind === 'text' ? (part as { content: string }).content : '')).join('');
}

/** 逐个数值字段相减；details 按键相减，只在一侧出现的键视为 0。 */
export function usageSince(total: RunUsage | null, baseline: RunUsage): RunUsage {
  if (total === null) return zeroUsage(baseline);
  const result: Record<string, unknown> = {};
  for (const [key, value] of Object.entries(total)) {
    if (key === 'details') continue;
    const before = (baseline as unknown as Record<string, unknown>)[key];
    result[key] = typeof value === 'number' ? value - (typeof before === 'number' ? before : 0) : value;
  }
  const details: Record<string, number> = {};
  const now = (total.details ?? {}) as Record<string, number>;
  const then = (baseline.details ?? {}) as Record<string, number>;
  for (const key of new Set([...Object.keys(now), ...Object.keys(then)])) details[key] = (now[key] ?? 0) - (then[key] ?? 0);
  result.details = details;
  return result as unknown as RunUsage;
}

function zeroUsage(shape: RunUsage): RunUsage {
  const result: Record<string, unknown> = {};
  for (const [key, value] of Object.entries(shape)) result[key] = typeof value === 'number' ? 0 : value;
  result.details = {};
  return result as unknown as RunUsage;
}
