import { describe, expect, it } from 'vitest';
import type { SessionRecord } from '@ello/protocol';
import { fixture } from '../../test/fake-connector.js';
import { toolView } from '../tool-view.js';
import { applyDelta } from './chat.js';
import { initialSessionState, reduceSession } from './session.js';
import type { SessionState, ToolCallState } from './types.js';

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
  const user = (seq: number, content: string, extra: Record<string, unknown> = {}) =>
    ({
      seq,
      kind: 'message',
      data: { chat: { role: 'user', content }, at: TIME, input_id: null, shell: null, usage: null, model: null, outcome: null, metadata: null, ...extra },
    }) as unknown as SessionRecord;

  it('classifies inputs by their input ids and shell runs', () => {
    const records = [
      header,
      user(1, 'typed'),
      user(2, 'steer', { input_id: 's1' }),
      user(3, 'task done', { input_id: 'task:t1' }),
      user(4, '$ ls', { input_id: 'shell:1', shell: { command: 'ls', exit_code: 0 } }),
    ];
    const state = fold(fresh(), records as SessionRecord[]);
    const entries = state.entries.map((e) => (e.kind === 'input' ? [e.kind, e.source, e.inputId] : e.kind === 'shell' ? [e.kind, e.command, e.exitCode] : [e.kind]));
    expect(entries).toEqual([
      ['input', 'user', null],
      ['input', 'user', 's1'],
      ['input', 'task', 'task:t1'],
      ['shell', 'ls', 0],
    ]);
    expect(state.entries.map((e) => e.key)).toEqual(['1', '2', '3', '4']);
  });

  it('a session.updated compares with the previous parameters', () => {
    const updated = (seq: number, title: string | null, effort: string | null) =>
      ({ seq, kind: 'session.updated', data: { at: TIME, model: 'primary', model_settings: { reasoning_effort: effort }, title } }) as unknown as SessionRecord;
    const state = fold(fresh(), [header, updated(1, 'A', null), updated(2, 'A', 'low')] as SessionRecord[]);
    expect(state.entries.map((e) => (e.kind === 'params' ? e.changed : null))).toEqual([['title'], ['effort']]);
    const partial = fold(fresh(), [updated(2, 'A', 'low')]);
    expect(partial.entries[0]).toMatchObject({ kind: 'params', changed: [] });
  });

  it('an assistant message becomes ordered parts and registers its tool calls', () => {
    const chat = {
      role: 'assistant',
      content: 'Reading.',
      reasoning_content: 'plan',
      tool_calls: [{ id: 'c1', type: 'function', function: { name: 'read', arguments: '{"file_path": "a.ts"}' } }],
    };
    const response = { seq: 1, kind: 'message', data: { chat, at: TIME, input_id: null, shell: null, usage: null, model: 'm', outcome: null, metadata: null } };
    const state = fold(fresh(), [header, response] as unknown as SessionRecord[]);
    const [entry] = state.entries;
    expect(entry).toMatchObject({ kind: 'response', toolCallIds: ['c1'] });
    expect(entry?.kind === 'response' && entry.parts.map((p) => p.kind)).toEqual(['thinking', 'text', 'tool-call']);
    expect(state.tools.c1?.call?.function.name).toBe('read');
  });
});

describe('events', () => {
  const live = { ...subscribe, seq: 10, revision: 1, status: { state: 'running', run_id: 'r1' }, partial: null };
  const event = (revision: number, body: unknown) => ({ type: 'event' as const, event: { session_id: subscribe.session_id, revision, body } as never, at: revision * 10 });
  const delta = (d: unknown) => ({ type: 'model.stream', run_id: 'r1', delta: d });

  it('folds stream deltas into one assistant message and times each part', () => {
    let state = fresh(live as never);
    state = reduceSession(state, event(2, delta({ reasoning_content: 'h' })));
    state = reduceSession(state, event(3, delta({ reasoning_content: 'mm' })));
    state = reduceSession(state, event(4, delta({ content: 'He' })));
    state = reduceSession(state, event(5, delta({ content: 'llo' })));
    state = reduceSession(state, event(6, delta({ tool_calls: [{ index: 0, id: 'c', type: 'function', function: { name: 'read', arguments: '{"a"' } }] })));
    state = reduceSession(state, event(7, delta({ tool_calls: [{ index: 0, function: { arguments: ': 1}' } }] })));
    expect(state.live?.message).toMatchObject({ reasoning_content: 'hmm', content: 'Hello', tool_calls: [{ id: 'c', function: { name: 'read', arguments: '{"a": 1}' } }] });
    expect(state.live?.parts.map((p) => p.kind)).toEqual(['thinking', 'text', 'tool-call']);
    expect(state.live?.timings).toEqual([
      { startedAt: 20, endedAt: 40 },
      { startedAt: 40, endedAt: 60 },
      { startedAt: 60, endedAt: null },
    ]);
    expect(reduceSession(state, event(7, delta({ content: 'x' })))).toBe(state); // revision 不前进：丢弃
  });

  it('thinking blocks concatenate until a signature arrives', () => {
    let message = applyDelta(null, { thinking_blocks: [{ type: 'thinking', thinking: 'a' }] });
    message = applyDelta(message, { thinking_blocks: [{ type: 'thinking', thinking: 'b', signature: 'sig' }] });
    message = applyDelta(message, { thinking_blocks: [{ type: 'thinking', thinking: 'next' }] });
    expect(message.thinking_blocks).toEqual([
      { type: 'thinking', thinking: 'ab', signature: 'sig' },
      { type: 'thinking', thinking: 'next' },
    ]);
  });

  it('retry clears the live response and idle clears the run', () => {
    let state = fresh(live as never);
    state = reduceSession(state, event(2, delta({ content: 'x' })));
    const before = state.live!.id;
    state = reduceSession(state, event(3, { type: 'model.retrying', run_id: 'r1', attempt: 1, delay: 0.5, error: { code: 'C1001', message: 'busy', data: null } }));
    expect(state.live).toMatchObject({ message: null, parts: [], retry: { attempt: 1 } });
    expect(state.live!.id).not.toBe(before);
    expect(state.notices.map((n) => n.kind)).toEqual(['retry']);
    state = reduceSession(state, event(4, { type: 'status.changed', status: { state: 'idle', run_id: null } }));
    expect([state.run, state.live]).toEqual([null, null]);
  });
});

describe('toolView', () => {
  const call = (name: string, args: string) => ({ id: 'c', type: 'function', function: { name, arguments: args } });
  const ret = (outcome: string, content: string, metadata: unknown = null) => ({
    chat: { role: 'tool', tool_call_id: 'c', content },
    at: TIME,
    input_id: null,
    shell: null,
    usage: null,
    model: null,
    outcome,
    metadata,
  });
  const state = (over: Partial<ToolCallState>): ToolCallState => ({ id: 'c', call: null, display: { title: 'Read', summary: 'a.ts' }, parent: null, children: [], result: null, summary: null, ...over }) as ToolCallState;
  const output = { path: 'a.ts', start_line: 1, num_lines: 1, total_lines: 1, media_type: null, size: 2 };
  const args = '{"file_path": "a.ts"}';

  it('covers running, ok, failed, cancelled, retry and unknown tools', () => {
    expect(toolView(state({ call: call('read', args) as never }))).toMatchObject({ status: 'running', builtin: { name: 'read', input: { file_path: 'a.ts' }, output: null } });
    const ok = toolView(state({ call: call('read', args) as never, result: ret('success', 'x', output) as never, summary: '1 line' }));
    expect(ok).toMatchObject({ status: 'ok', summary: '1 line', builtin: { name: 'read', output } });
    const badOutput = toolView(state({ call: call('read', args) as never, result: ret('success', 'x', { nope: 1 }) as never }));
    expect([badOutput.status, badOutput.builtin]).toEqual(['ok', null]);
    const failed = toolView(state({ call: call('read', args) as never, result: ret('failed', 'Error', { code: 'B2101', message: 'missing' }) as never }));
    expect(failed).toMatchObject({ status: 'failed', summary: 'missing', error: { code: 'B2101' }, builtin: null });
    const cancelled = toolView(state({ result: ret('failed', 'Error', { code: 'B2003', message: 'Session interrupted' }) as never }));
    expect(cancelled.status).toBe('cancelled');
    const retry = toolView(state({ result: ret('retry', 'bad') as never }));
    expect(retry).toMatchObject({ status: 'retry', builtin: null });
    expect(toolView(state({ call: call('mystery', '{}') as never })).builtin).toBeNull();
    expect(toolView(state({ call: call('task_status', '') as never })).builtin).toBeNull(); // 空参数按 {} 校验，缺必填字段
    const same = state({ call: call('read', args) as never });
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
    const call = Object.values(state.tools).find((tool) => tool.call?.function.name === 'request_user_input')!;
    expect(toolView(call)).toMatchObject({ status: 'ok', builtin: { name: 'request_user_input', output: { answers: [['PostgreSQL (Recommended)']] } } });
  });
});
