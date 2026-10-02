import type { Result, SessionEvent, SessionSnapshot } from '@ello/protocol';
import { applyDelta } from './delta.js';
import { appendRecord, emptyTool, prependPage, runStartedAt } from './records.js';
import type { LiveResponse, Notice, ResyncReason, SessionState } from './types.js';

const MAX_NOTICES = 100;

export type SessionInput =
  | { type: 'event'; event: SessionEvent; at: number }
  | { type: 'page'; page: Result<'session.read'> };

let liveIds = 0;

/** 快照得到的初始状态：没有正文，`partial` 成为 live。 */
export function initialSessionState(
  snapshot: SessionSnapshot,
  init: { epoch: number; resync: ResyncReason | null; at: number },
): SessionState {
  const status = snapshot.status;
  return {
    sessionId: snapshot.session_id,
    epoch: init.epoch,
    resync: init.resync,
    sync: 'live',
    error: null,
    revision: snapshot.revision,
    seq: snapshot.seq,
    cwd: snapshot.cwd,
    agent: snapshot.agent,
    interactive: snapshot.interactive,
    params: snapshot.params,
    status,
    run: status.state === 'running' && status.run_id ? { runId: status.run_id, startedAt: null } : null,
    queue: snapshot.queue,
    requests: snapshot.requests,
    usage: snapshot.usage,
    compacting: null,
    live:
      snapshot.partial && status.run_id
        ? {
            id: ++liveIds,
            runId: status.run_id,
            parts: snapshot.partial.parts,
            timings: snapshot.partial.parts.map(() => null),
            retry: null,
          }
        : null,
    records: [],
    entries: [],
    tools: {},
    history: { earliestSeq: snapshot.seq + 1, complete: false },
    notices: [],
    pruneAllowance: 0,
    baseline: snapshot.seq === 0 ? { model: snapshot.params.model } : null,
  };
}

/** 纯 reducer：快照之后的会话事件，或 session.read 的一页。 */
export function reduceSession(state: SessionState, input: SessionInput): SessionState {
  if (input.type === 'page') return prependPage(state, input.page);
  const { event, at } = input;
  if (event.revision <= state.revision) return state;
  if (event.body.type === 'record' && !acceptsRecord(state, event.body.record.seq)) return state;
  return { ...foldEvent(state, event, at), revision: event.revision };
}

/** 记录事件的 seq 跳号超出了裁剪允许的范围：漏收，调用方以 gap 重新订阅。 */
export function needsResync(state: SessionState, event: SessionEvent): boolean {
  if (event.revision <= state.revision || event.body.type !== 'record') return false;
  return event.body.record.seq > state.seq + 1 + state.pruneAllowance;
}

function acceptsRecord(state: SessionState, seq: number): boolean {
  return seq > state.seq && seq <= state.seq + 1 + state.pruneAllowance;
}

function foldEvent(state: SessionState, event: SessionEvent, at: number): SessionState {
  const body = event.body;
  const afterSeq = state.seq;
  switch (body.type) {
    case 'record': {
      const next = appendRecord({ ...state, pruneAllowance: 0 }, body.record);
      return body.record.kind === 'run.started' && next.run?.runId === body.record.data.run_id
        ? { ...next, run: { ...next.run, startedAt: body.record.data.at } }
        : next;
    }
    case 'model.stream':
      return { ...state, live: foldStream(state.live, body.run_id, body.event, at) };
    case 'model.retrying': {
      const notice: Notice = { kind: 'retry', afterSeq, at, attempt: body.attempt, delay: body.delay, error: body.error };
      const retry = { attempt: body.attempt, delay: body.delay, error: body.error, at };
      return {
        ...state,
        live: { id: ++liveIds, runId: body.run_id, parts: [], timings: [], retry },
        notices: pushNotice(state.notices, notice),
      };
    }
    case 'tool.called': {
      const previous = state.tools[body.part.tool_call_id] ?? emptyTool(body.part.tool_call_id);
      return {
        ...state,
        tools: { ...state.tools, [previous.id]: { ...previous, call: body.part, display: body.display } },
      };
    }
    case 'tool.finished': {
      const previous = state.tools[body.part.tool_call_id] ?? emptyTool(body.part.tool_call_id);
      return {
        ...state,
        tools: { ...state.tools, [previous.id]: { ...previous, result: body.part, summary: body.summary } },
      };
    }
    case 'context.pruned': {
      const notice: Notice = {
        kind: 'pruned',
        afterSeq,
        at,
        pruned: body.pruned,
        tokensBefore: body.tokens_before,
        tokensAfter: body.tokens_after,
      };
      return { ...state, notices: pushNotice(state.notices, notice), pruneAllowance: state.pruneAllowance + 1 };
    }
    case 'compaction.started':
      return { ...state, compacting: { trigger: body.trigger } };
    case 'context.compacted': {
      const notice: Notice = {
        kind: 'compacted',
        afterSeq,
        at,
        trigger: body.trigger,
        tokensBefore: body.tokens_before,
        tokensAfter: body.tokens_after,
      };
      return { ...state, compacting: null, notices: pushNotice(state.notices, notice) };
    }
    case 'compaction.failed': {
      const notice: Notice = {
        kind: 'compaction_failed',
        afterSeq,
        at,
        trigger: body.trigger,
        error: body.error,
        disabled: body.disabled,
      };
      return { ...state, compacting: null, notices: pushNotice(state.notices, notice) };
    }
    case 'queue.changed':
      return { ...state, queue: body.queue };
    case 'status.changed': {
      const status = body.status;
      if (status.state === 'running' && status.run_id) {
        return { ...state, status, run: { runId: status.run_id, startedAt: runStartedAt(state.records, status.run_id) } };
      }
      if (status.state === 'idle') return { ...state, status, run: null, live: null, compacting: null };
      return { ...state, status };
    }
    case 'usage.changed':
      return { ...state, usage: body.usage };
    case 'request.opened':
      return { ...state, requests: [...state.requests, body.request] };
    case 'request.resolved':
      return { ...state, requests: state.requests.filter((request) => request.id !== body.request_id) };
  }
}

function foldStream(
  live: LiveResponse | null,
  runId: string,
  event: Extract<SessionEvent['body'], { type: 'model.stream' }>['event'],
  at: number,
): LiveResponse | null {
  switch (event.event_kind) {
    case 'part_start': {
      const base: LiveResponse = live ?? { id: ++liveIds, runId, parts: [], timings: [], retry: null };
      const parts = [...base.parts];
      const timings = [...base.timings];
      parts[event.index] = event.part;
      timings[event.index] = { startedAt: at, endedAt: null };
      return { ...base, parts, timings, retry: null };
    }
    case 'part_delta': {
      const part = live?.parts[event.index];
      if (!live || part === undefined) return live;
      const updated = applyDelta(part, event.delta);
      if (updated === null) return live;
      const parts = [...live.parts];
      parts[event.index] = updated;
      return { ...live, parts };
    }
    case 'part_end': {
      const timing = live?.timings[event.index];
      if (!live || !timing) return live;
      const timings = [...live.timings];
      timings[event.index] = { ...timing, endedAt: at };
      return { ...live, timings };
    }
    default:
      return live;
  }
}

function pushNotice(notices: readonly Notice[], notice: Notice): readonly Notice[] {
  const next = [...notices, notice];
  return next.length > MAX_NOTICES ? next.slice(next.length - MAX_NOTICES) : next;
}
