import { contentText } from '@ello/client';
import type {
  ChatRecord,
  PendingRequest,
  SessionEvent,
  SessionRecord,
  UsageTotals,
} from '@ello/protocol';

type RunEnded = Extract<SessionRecord, { kind: 'run.ended' }>;

/** 本次输入所在运行的观察结果；由 bindEvent 逐条折叠该会话的事件得到。 */
export interface Binding {
  readonly inputId: string;
  /** 最近一次开始的运行：run.started 记录或 status.changed(running)。 */
  readonly latestRun: string | null;
  /** 本次输入被交付到的运行。 */
  readonly runId: string | null;
  /** 绑定之后、终态之前的最后一条模型响应。 */
  readonly lastResponse: ChatRecord | null;
  /** 最后一条 usage.changed 的 total；没有时为 null。 */
  readonly usage: UsageTotals | null;
  /** 本次运行中模型提出的问题（只在 --resume 一个交互会话时出现）。 */
  readonly asked: PendingRequest | null;
  readonly ended: RunEnded | null;
}

export function initialBinding(inputId: string): Binding {
  return {
    inputId,
    latestRun: null,
    runId: null,
    lastResponse: null,
    usage: null,
    asked: null,
    ended: null,
  };
}

/** 纯函数：折叠一条事件。终态之后不再变化。 */
export function bindEvent(state: Binding, event: SessionEvent): Binding {
  if (state.ended) return state;
  const body = event.body;
  switch (body.type) {
    case 'status.changed':
      return body.status.state === 'running' && body.status.run_id
        ? { ...state, latestRun: body.status.run_id }
        : state;
    case 'usage.changed':
      return { ...state, usage: body.usage.total };
    case 'request.opened':
      return state.runId !== null &&
        body.request.run_id === state.runId &&
        !state.asked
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
      if (message.chat.role === 'assistant')
        return state.runId ? { ...state, lastResponse: message } : state;
      if (state.runId) return state;
      return message.input_id === state.inputId
        ? { ...state, runId: state.latestRun }
        : state;
    }
    case 'run.ended':
      return state.runId !== null && record.data.run_id === state.runId
        ? { ...state, ended: record }
        : state;
    default:
      return state;
  }
}

/** 一条模型响应的正文。 */
export function responseText(response: ChatRecord | null): string {
  return response ? contentText(response.chat.content) : '';
}

/** 逐个计数相减。 */
export function usageSince(
  total: UsageTotals | null,
  baseline: UsageTotals,
): UsageTotals {
  const result = { ...baseline };
  for (const key of Object.keys(baseline) as (keyof UsageTotals)[])
    result[key] = total === null ? 0 : total[key] - baseline[key];
  return result;
}
