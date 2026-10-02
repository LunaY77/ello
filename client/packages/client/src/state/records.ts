import type {
  ModelRequest,
  ModelResponse,
  Result,
  SessionParams,
  SessionRecord,
  ToolCallPart,
  ToolDisplay,
  UserPromptPart,
} from '@ello/protocol';
import type { Entry, InputEntry, ParamsEntry, RunEntry, SessionState, ShellEntry, ToolCallState } from './types.js';

type Page = Result<'session.read'>;
type Lookup = { displays: Page['displays']; summaries: Page['summaries'] };
const EMPTY: Lookup = { displays: {}, summaries: {} };

type Folded = Pick<SessionState, 'records' | 'entries' | 'tools' | 'params' | 'seq' | 'live' | 'baseline'>;

/** 折叠一条新记录（seq 大于已加载的全部记录）：追加条目、更新工具调用与会话参数。 */
export function appendRecord<S extends Folded>(state: S, record: SessionRecord, lookup: Lookup = EMPTY): S {
  const records = [...state.records, record];
  const tools = { ...state.tools };
  let { live, params } = state;
  const added: Entry[] = [];
  switch (record.kind) {
    case 'message':
      if (record.data.kind === 'request') {
        added.push(...requestEntries(record.seq, record.data, tools, lookup));
      } else {
        added.push(responseEntry(record.seq, record.data, tools, lookup, live));
        live = null;
      }
      break;
    case 'run.ended':
      added.push(runEntry(record.seq, record.data, records));
      break;
    case 'compaction':
      added.push({ kind: 'compaction', key: String(record.seq), seq: record.seq, tokensBefore: record.data.tokens_before });
      break;
    case 'session.updated': {
      const entry = paramsEntry(record.seq, record.data, previousParams(state.records) ?? state.baseline);
      added.push(entry);
      params = entry.params;
      break;
    }
    default:
      break;
  }
  return {
    ...state,
    records,
    entries: added.length ? [...state.entries, ...added] : state.entries,
    tools,
    params,
    live,
    seq: Math.max(state.seq, record.seq),
  };
}

/** 把一页（seq 早于已加载部分）前插进状态；与一次折叠全部记录的结果相同。 */
export function prependPage(state: SessionState, page: Page): SessionState {
  const earliest = state.history.earliestSeq;
  const older = page.records.filter((record) => record.seq < earliest);
  const complete = state.history.complete || !page.has_more;
  if (!older.length) return { ...state, history: { ...state.history, complete } };
  let prefix: Folded = { records: [], entries: [], tools: {}, params: state.params, seq: -1, live: null, baseline: null };
  for (const record of older) prefix = appendRecord(prefix, record, page);
  const records = [...prefix.records, ...state.records];
  const entries = [...prefix.entries, ...rebound(state.entries, prefix.records, records)];
  return {
    ...state,
    records,
    entries,
    tools: mergeTools(prefix.tools, state.tools),
    history: { earliestSeq: older[0]!.seq, complete },
  };
}

function requestEntries(
  seq: number,
  request: ModelRequest,
  tools: Record<string, ToolCallState>,
  lookup: Lookup,
): (InputEntry | ShellEntry)[] {
  const metadata = (request.metadata ?? {}) as { input_ids?: unknown; shell?: unknown };
  const ids = Array.isArray(metadata.input_ids) ? (metadata.input_ids as string[]) : [];
  const shell = (metadata.shell ?? {}) as Record<string, { command: string; exit_code: number }>;
  const prompts = request.parts.map((part, index) => ({ part, index })).filter(({ part }) => part.part_kind === 'user-prompt');
  const offset = prompts.length - ids.length;
  const entries: (InputEntry | ShellEntry)[] = [];
  prompts.forEach(({ part, index }, i) => {
    const prompt = part as UserPromptPart;
    const inputId = i - offset >= 0 ? (ids[i - offset] ?? null) : null;
    const key = `${seq}:${index}`;
    const registered = inputId !== null ? shell[inputId] : undefined;
    if (inputId !== null && registered !== undefined) {
      entries.push({
        kind: 'shell',
        key,
        seq,
        inputId,
        command: registered.command,
        exitCode: registered.exit_code,
        text: typeof prompt.content === 'string' ? prompt.content : '',
      });
    } else {
      entries.push({ kind: 'input', key, seq, source: sourceOf(inputId), inputId, content: prompt.content, at: prompt.timestamp ?? '' });
    }
  });
  for (const part of request.parts) {
    if (part.part_kind !== 'tool-return' && part.part_kind !== 'retry-prompt') continue;
    const id = part.tool_call_id;
    const previous = tools[id] ?? emptyTool(id);
    tools[id] = { ...previous, result: part, summary: lookup.summaries[id] ?? previous.summary };
  }
  return entries;
}

function responseEntry(
  seq: number,
  response: ModelResponse,
  tools: Record<string, ToolCallState>,
  lookup: Lookup,
  live: Folded['live'],
): Entry {
  const toolCallIds: string[] = [];
  for (const part of response.parts) {
    if (part.part_kind !== 'tool-call') continue;
    toolCallIds.push(part.tool_call_id);
    const previous = tools[part.tool_call_id] ?? emptyTool(part.tool_call_id);
    const display: ToolDisplay | null = lookup.displays[part.tool_call_id] ?? previous.display;
    tools[part.tool_call_id] = { ...previous, call: part as ToolCallPart, display };
  }
  return {
    kind: 'response',
    key: String(seq),
    seq,
    response,
    toolCallIds,
    liveId: live?.id ?? null,
    timings: live?.timings ?? null,
  };
}

function runEntry(seq: number, data: Extract<SessionRecord, { kind: 'run.ended' }>['data'], records: readonly SessionRecord[]): RunEntry {
  const error =
    data.status === 'failed' && data.error_code ? { code: data.error_code, message: data.error_message ?? '' } : null;
  return {
    kind: 'run',
    key: String(seq),
    seq,
    runId: data.run_id,
    status: data.status,
    error,
    startedAt: runStartedAt(records, data.run_id),
    endedAt: data.at,
  };
}

function paramsEntry(
  seq: number,
  data: Extract<SessionRecord, { kind: 'session.updated' }>['data'],
  previous: SessionParams | { model: string } | null,
): ParamsEntry {
  const params: SessionParams = { model: data.model, model_settings: data.model_settings, title: data.title };
  return { kind: 'params', key: String(seq), seq, params, changed: changes(params, previous) };
}

function changes(params: SessionParams, previous: SessionParams | { model: string } | null): ParamsEntry['changed'] {
  if (previous === null) return [];
  const changed: ('model' | 'effort' | 'title')[] = [];
  if (params.model !== previous.model) changed.push('model');
  if ('model_settings' in previous) {
    if (params.model_settings.thinking !== previous.model_settings.thinking) changed.push('effort');
    if (params.title !== previous.title) changed.push('title');
  } else {
    if (params.model_settings.thinking !== null) changed.push('effort');
    if (params.title !== null) changed.push('title');
  }
  return changed;
}

/** 上一条生效参数：最后一条 session.updated，或头记录的模型；都不在已加载记录中时为 null。 */
function previousParams(records: readonly SessionRecord[]): SessionParams | { model: string } | null {
  for (let i = records.length - 1; i >= 0; i--) {
    const record = records[i]!;
    if (record.kind === 'session.updated') {
      return { model: record.data.model, model_settings: record.data.model_settings, title: record.data.title };
    }
    if (record.kind === 'session.created') return { model: record.data.model };
  }
  return null;
}

export function runStartedAt(records: readonly SessionRecord[], runId: string): string | null {
  for (let i = records.length - 1; i >= 0; i--) {
    const record = records[i]!;
    if (record.kind === 'run.started' && record.data.run_id === runId) return record.data.at;
  }
  return null;
}

/** 前插后重算已加载部分的边界：第一条 ParamsEntry 的 changed、startedAt 为 null 的 RunEntry。其余引用不变。 */
function rebound(entries: readonly Entry[], prefix: readonly SessionRecord[], all: readonly SessionRecord[]): Entry[] {
  let firstParams = true;
  return entries.map((entry) => {
    if (entry.kind === 'params' && firstParams) {
      firstParams = false;
      const changed = changes(entry.params, previousParams(prefix));
      return sameList(changed, entry.changed) ? entry : { ...entry, changed };
    }
    if (entry.kind === 'run' && entry.startedAt === null) {
      const startedAt = runStartedAt(all, entry.runId);
      return startedAt === null ? entry : { ...entry, startedAt };
    }
    return entry;
  });
}

function mergeTools(
  older: Readonly<Record<string, ToolCallState>>,
  newer: Readonly<Record<string, ToolCallState>>,
): Record<string, ToolCallState> {
  const merged: Record<string, ToolCallState> = { ...older };
  for (const [id, tool] of Object.entries(newer)) {
    const earlier = older[id];
    merged[id] =
      earlier === undefined || tool.call !== null
        ? tool
        : { ...tool, call: earlier.call, display: tool.display ?? earlier.display };
  }
  return merged;
}

export function emptyTool(id: string): ToolCallState {
  return { id, call: null, display: null, parent: null, children: [], result: null, summary: null };
}

function sourceOf(inputId: string | null): InputEntry['source'] {
  if (inputId?.startsWith('task:')) return 'task';
  if (inputId?.startsWith('schedule:')) return 'schedule';
  return 'user';
}

function sameList<T>(a: readonly T[], b: readonly T[]): boolean {
  return a.length === b.length && a.every((value, index) => value === b[index]);
}
