import { describe, expect, it } from 'vitest';
import type { SessionRecord } from '@ello/protocol';
import { fixture } from '../../test/fake-connector.js';
import { toolView } from '../tool-view.js';
import { applyDelta } from './delta.js';
import { initialSessionState, reduceSession } from './session.js';
import type { ResponsePart, SessionState, ToolCallState } from './types.js';

const subscribe = fixture('methods/session.subscribe.json').response.result;
const page = fixture('methods/session.read.json').response.result;
const TIME = '2026-01-01T00:00:00Z';

function fresh(snapshot = subscribe): SessionState {
  return initialSessionState(snapshot, { epoch: 1, resync: null, at: 0 });
}

function fold(state: SessionState, records: SessionRecord[]): SessionState {
  return reduceSession(state, { type: 'page', page: { records, displays: page.displays, summaries: page.summaries, has_more: records[0]?.seq !== 0 } });
}

const strip = (state: SessionState) => ({ records: state.records, entries: state.entries, tools: state.tools });

describe('pages', () => {
  it('any split folded newest first equals one fold', () => {
    const all = page.records as SessionRecord[];
    const once = fold(fresh(), all);
    for (let cut = 1; cut < all.length; cut++) {
      const split = fold(fold(fresh(), all.slice(cut)), all.slice(0, cut));
      expect(strip(split)).toEqual(strip(once));
    }
    const three = fold(fold(fold(fresh(), all.slice(5)), all.slice(2, 5)), all.slice(0, 2));
    expect(strip(three)).toEqual(strip(once));
    expect(once.history).toEqual({ earliestSeq: 0, complete: true });
  });

  it('a page overlapping loaded records keeps only the older part', () => {
    const all = page.records as SessionRecord[];
    const tail = fold(fresh(), all.slice(3));
    const again = fold(tail, all.slice(1));
    expect(again.records.map((r) => r.seq)).toEqual(all.slice(1).map((r) => r.seq));
  });
});

describe('records', () => {
  const header = page.records[0];
  const request = (parts: unknown[], metadata: unknown = null) =>
    ({ seq: 1, kind: 'message', data: { kind: 'request', parts, metadata, timestamp: TIME, instructions: null, run_id: null, conversation_id: null } }) as unknown as SessionRecord;
  const prompt = (content: string) => ({ part_kind: 'user-prompt', content, timestamp: TIME });

  it('classifies inputs by their input ids and shell registrations', () => {
    const records = [
      header,
      request(
        [prompt('typed'), prompt('steer'), prompt('task done'), prompt('$ ls')],
        { input_ids: ['s1', 'task:t1', 'shell:1'], shell: { 'shell:1': { command: 'ls', exit_code: 0 } } },
      ),
    ];
    const state = fold(fresh(), records as SessionRecord[]);
    const entries = state.entries.map((e) => (e.kind === 'input' ? [e.kind, e.source, e.inputId] : e.kind === 'shell' ? [e.kind, e.command, e.exitCode] : [e.kind]));
    expect(entries).toEqual([
      ['input', 'user', null],
      ['input', 'user', 's1'],
      ['input', 'task', 'task:t1'],
      ['shell', 'ls', 0],
    ]);
    expect(state.entries.map((e) => e.key)).toEqual(['1:0', '1:1', '1:2', '1:3']);
  });

  it('a session.updated compares with the previous parameters', () => {
    const updated = (seq: number, title: string | null, thinking: string | null) =>
      ({ seq, kind: 'session.updated', data: { at: TIME, model: 'primary', model_settings: { thinking }, title } }) as unknown as SessionRecord;
    const state = fold(fresh(), [header, updated(1, 'A', null), updated(2, 'A', 'low')] as SessionRecord[]);
    expect(state.entries.map((e) => (e.kind === 'params' ? e.changed : null))).toEqual([['title'], ['effort']]);
    const partial = fold(fresh(), [updated(2, 'A', 'low')]);
    expect(partial.entries[0]).toMatchObject({ kind: 'params', changed: [] });
  });
});

describe('events', () => {
  const live = { ...subscribe, seq: 10, revision: 1, status: { state: 'running', run_id: 'r1' }, partial: null };
  const event = (revision: number, body: unknown) => ({ type: 'event' as const, event: { session_id: subscribe.session_id, revision, body } as never, at: revision * 10 });
  const start = (index: number, part: unknown) => ({ type: 'model.stream', run_id: 'r1', event: { event_kind: 'part_start', index, part, previous_part_kind: null } });
  const delta = (index: number, d: unknown) => ({ type: 'model.stream', run_id: 'r1', event: { event_kind: 'part_delta', index, delta: d } });

  it('folds stream deltas like pydantic-ai', () => {
    let state = fresh(live as never);
    state = reduceSession(state, event(2, start(0, { part_kind: 'text', content: 'He', id: null, provider_details: null, provider_name: null })));
    state = reduceSession(state, event(3, delta(0, { part_delta_kind: 'text', content_delta: 'llo', provider_details: { a: 1 }, provider_name: null })));
    state = reduceSession(state, event(4, start(1, { part_kind: 'thinking', content: 'h', id: null, provider_details: null, provider_name: null, signature: null })));
    state = reduceSession(state, event(5, delta(1, { part_delta_kind: 'thinking', content_delta: 'mm', signature_delta: 'sig', provider_details: null, provider_name: null })));
    state = reduceSession(state, event(6, delta(1, { part_delta_kind: 'text', content_delta: 'x', provider_details: null, provider_name: null })));
    expect(state.live?.parts).toMatchObject([
      { part_kind: 'text', content: 'Hello', provider_details: { a: 1 } },
      { part_kind: 'thinking', content: 'hmm', signature: 'sig' },
    ]);
    expect(state.live?.timings[0]).toEqual({ startedAt: 20, endedAt: null });
    expect(reduceSession(state, event(6, delta(0, {})))).toBe(state); // revision 不前进：丢弃
  });

  it('tool call args deltas concatenate strings and merge objects', () => {
    const part = { part_kind: 'tool-call', tool_name: 're', args: '{"a"', tool_call_id: 'c', id: null, provider_details: null, provider_name: null, tool_kind: null } as unknown as ResponsePart;
    const strings = applyDelta(part, { part_delta_kind: 'tool_call', args_delta: ': 1}', tool_name_delta: 'ad', tool_call_id: null, provider_details: null, provider_name: null } as never);
    expect(strings).toMatchObject({ tool_name: 'read', args: '{"a": 1}', tool_call_id: 'c' });
    const objects = applyDelta({ ...part, args: { a: 1 } } as never, { part_delta_kind: 'tool_call', args_delta: { b: 2 }, tool_name_delta: null, tool_call_id: 'd', provider_details: null, provider_name: null } as never);
    expect(objects).toMatchObject({ args: { a: 1, b: 2 }, tool_call_id: 'd' });
  });

  it('retry clears the live response and idle clears the run', () => {
    let state = fresh(live as never);
    state = reduceSession(state, event(2, start(0, { part_kind: 'text', content: 'x', id: null, provider_details: null, provider_name: null })));
    const before = state.live!.id;
    state = reduceSession(state, event(3, { type: 'model.retrying', run_id: 'r1', attempt: 1, delay: 0.5, error: { code: 'C1001', message: 'busy', data: null } }));
    expect(state.live).toMatchObject({ parts: [], retry: { attempt: 1 } });
    expect(state.live!.id).not.toBe(before);
    expect(state.notices.map((n) => n.kind)).toEqual(['retry']);
    state = reduceSession(state, event(4, { type: 'status.changed', status: { state: 'idle', run_id: null } }));
    expect([state.run, state.live]).toEqual([null, null]);
  });
});

describe('toolView', () => {
  const call = (name: string, args: unknown) => ({ part_kind: 'tool-call', tool_name: name, args, tool_call_id: 'c', id: null, provider_details: null, provider_name: null, tool_kind: null });
  const ret = (outcome: string, content: unknown, metadata: unknown = null) => ({ part_kind: 'tool-return', tool_name: 'read', tool_call_id: 'c', content, metadata, outcome, timestamp: TIME });
  const state = (over: Partial<ToolCallState>): ToolCallState => ({ id: 'c', call: null, display: { title: 'Read', summary: 'a.ts' }, parent: null, children: [], result: null, summary: null, ...over }) as ToolCallState;
  const output = { path: 'a.ts', start_line: 1, num_lines: 1, total_lines: 1, media_type: null, size: 2 };

  it('covers running, ok, failed, cancelled, retry and unknown tools', () => {
    expect(toolView(state({ call: call('read', '{"file_path": "a.ts"}') as never }))).toMatchObject({ status: 'running', builtin: { name: 'read', input: { file_path: 'a.ts' }, output: null } });
    const ok = toolView(state({ call: call('read', { file_path: 'a.ts' }) as never, result: ret('success', 'x', output) as never, summary: '1 line' }));
    expect(ok).toMatchObject({ status: 'ok', summary: '1 line', builtin: { name: 'read', output } });
    const badOutput = toolView(state({ call: call('read', { file_path: 'a.ts' }) as never, result: ret('success', 'x', { nope: 1 }) as never }));
    expect([badOutput.status, badOutput.builtin]).toEqual(['ok', null]);
    const failed = toolView(state({ call: call('read', { file_path: 'a.ts' }) as never, result: ret('failed', { code: 'B2101', message: 'missing' }) as never }));
    expect(failed).toMatchObject({ status: 'failed', summary: 'missing', error: { code: 'B2101' }, builtin: null });
    const cancelled = toolView(state({ result: ret('failed', { code: 'B2003', message: 'Session interrupted' }) as never }));
    expect(cancelled.status).toBe('cancelled');
    const retry = toolView(state({ result: { part_kind: 'retry-prompt', tool_name: 'read', tool_call_id: 'c', content: 'bad', timestamp: TIME } as never }));
    expect(retry).toMatchObject({ status: 'retry', builtin: null });
    expect(toolView(state({ call: call('mystery', {}) as never })).builtin).toBeNull();
    const same = state({ call: call('read', { file_path: 'a.ts' }) as never });
    expect(toolView(same)).toBe(toolView(same));
  });
});

describe('requests', () => {
  it('request.opened adds a pending request and request.resolved removes it', async () => {
    const { stream } = await import('../../test/fake-connector.js');
    const frames = stream('question');
    let state = fresh(frames[0].result);
    const counts: number[] = [];
    for (const frame of frames.slice(1)) {
      state = reduceSession(state, { type: 'event', event: frame.params, at: 0 });
      if (frame.params.body.type.startsWith('request.')) counts.push(state.requests.length);
    }
    expect(counts).toEqual([1, 0]);
    expect(state.interactive).toBe(true);
    const call = Object.values(state.tools).find((tool) => tool.call?.tool_name === 'request_user_input')!;
    expect(toolView(call)).toMatchObject({ status: 'ok', builtin: { name: 'request_user_input', output: { answers: [['PostgreSQL (Recommended)']] } } });
  });
});
