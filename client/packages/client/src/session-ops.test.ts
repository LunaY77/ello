import { describe, expect, it } from 'vitest';
import type { SessionRecord } from '@ello/protocol';
import { ElloClient } from './client.js';
import { exportFileName, loadRewindTargets, modelAcceptsImages, parseEffort, rewindTargets } from './session-ops.js';
import { initialSessionState, reduceSession } from './state/session.js';
import type { SessionState } from './state/types.js';
import { FakeServer, fixture } from '../test/fake-connector.js';

const snapshot = fixture('methods/session.subscribe.json').response.result;
const header = fixture('methods/session.read.json').response.result.records[0];
const TIME = '2026-01-01T00:00:00Z';

const message = (seq: number, chat: unknown, extra: Record<string, unknown> = {}) =>
  ({
    seq,
    kind: 'message',
    data: { chat, at: TIME, input_id: null, shell: null, usage: null, model: null, outcome: null, metadata: null, ...extra },
  }) as unknown as SessionRecord;
const user = (seq: number, content: unknown, extra: Record<string, unknown> = {}) => message(seq, { role: 'user', content }, extra);
const image = { type: 'image_url', image_url: { url: 'https://x/a.png' } };

function folded(records: SessionRecord[], has_more = false): SessionState {
  const state = initialSessionState({ ...snapshot, seq: records.at(-1)!.seq }, { epoch: 1, resync: null, at: 0 });
  return reduceSession(state, { type: 'page', page: { records, displays: {}, summaries: {}, has_more } });
}

describe('rewindTargets', () => {
  it('keeps user inputs and skips tool results, shell output and task notices', () => {
    const look = [{ type: 'text', text: 'look' }, image];
    const state = folded([
      header,
      user(1, 'first\nline two'),
      message(2, { role: 'tool', tool_call_id: 'c', content: 'x' }, { outcome: 'success' }),
      user(3, 'done', { input_id: 'task:t1' }),
      user(4, '$ ls', { input_id: 'shell:1', shell: { command: 'ls', exit_code: 0 } }),
      user(5, look, { input_id: 'a' }),
    ]);
    const targets = rewindTargets(state);
    expect(targets.map((t) => [t.seq, t.preview, t.images])).toEqual([
      [1, 'first', 0],
      [5, 'look', 1],
    ]);
    expect(targets[1]!.content).toEqual(look);
    expect(targets[0]!.content).toBe('first\nline two');
  });

  it('loadRewindTargets reads older pages until the history is complete', async () => {
    const server = new FakeServer();
    const records = [header, user(1, 'old'), user(2, 'new')];
    server.on('session.subscribe', () => ({ result: { ...snapshot, seq: 2 } }));
    server.on('session.read', (params) => {
      const before = params.before ?? 3;
      const page = records.filter((r) => r.seq < before).slice(-1);
      return { result: { records: page, displays: {}, summaries: {}, has_more: page[0]!.seq > 0 } };
    });
    const client = new ElloClient({ connector: server.connector });
    await client.connect();
    await client.openSession(snapshot.session_id, { history: 1 });
    const targets = await loadRewindTargets(client, snapshot.session_id, new AbortController().signal);
    expect(targets.map((t) => t.preview)).toEqual(['old', 'new']);
    expect(server.sent('session.read').length).toBe(3);
    await client.close();
  });
});

describe('helpers', () => {
  it('parseEffort', () => {
    expect(['Default', 'off', 'MAX', 'low', 'turbo'].map(parseEffort)).toEqual([
      {},
      { reasoning_effort: 'off' },
      { reasoning_effort: 'max' },
      { reasoning_effort: 'low' },
      null,
    ]);
  });

  it('exportFileName cleans and truncates the title', () => {
    const state = { ...folded([header]), sessionId: '0123456789abcdef0123456789abcdef' };
    const named = (title: string | null) => ({ ...state, params: { ...state.params, title } });
    expect(exportFileName(named('a/b: c?  d'), 'markdown')).toBe('ab-c-d-01234567.md');
    expect(exportFileName(named(null), 'jsonl')).toBe('ello-01234567.jsonl');
    expect(exportFileName(named('名'.repeat(70)), 'markdown')).toBe(`${'名'.repeat(60)}-01234567.md`);
  });

  it('modelAcceptsImages resolves roles and defaults to true', () => {
    const models = { models: [{ name: 'text', image_input: false, reasoning_effort: null }], roles: { primary: 'text', auxiliary: null } };
    expect([modelAcceptsImages(models, 'primary'), modelAcceptsImages(models, 'text'), modelAcceptsImages(models, 'auxiliary'), modelAcceptsImages(models, 'other')]).toEqual([false, false, true, true]);
  });
});
