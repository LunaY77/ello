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

const prompt = (content: unknown) => ({ part_kind: 'user-prompt', content, timestamp: TIME });
const request = (seq: number, parts: unknown[], metadata: unknown = null) =>
  ({ seq, kind: 'message', data: { kind: 'request', parts, metadata, timestamp: TIME, instructions: null, run_id: null, conversation_id: null } }) as unknown as SessionRecord;
const image = { kind: 'image-url', url: 'https://x/a.png', force_download: false, identifier: 'a', media_type: 'image/png', vendor_metadata: null };

function folded(records: SessionRecord[], has_more = false): SessionState {
  const state = initialSessionState({ ...snapshot, seq: records.at(-1)!.seq }, { epoch: 1, resync: null, at: 0 });
  return reduceSession(state, { type: 'page', page: { records, displays: {}, summaries: {}, has_more } });
}

describe('rewindTargets', () => {
  it('keeps user prompts, merges user parts and skips shell and system deliveries', () => {
    const state = folded([
      header,
      request(1, [prompt('first\nline two')]),
      request(2, [{ part_kind: 'tool-return', tool_name: 'read', tool_call_id: 'c', content: 'x', metadata: null, outcome: 'success', timestamp: TIME }]),
      request(3, [prompt('done')], { input_ids: ['task:t1'] }),
      request(4, [prompt('$ ls')], { input_ids: ['shell:1'], shell: { 'shell:1': { command: 'ls', exit_code: 0 } } }),
      request(5, [prompt(['look', image]), prompt('task'), prompt('more')], { input_ids: ['a', 'task:t2', 'b'] }),
    ]);
    const targets = rewindTargets(state);
    expect(targets.map((t) => [t.seq, t.preview, t.images])).toEqual([
      [1, 'first', 0],
      [5, 'look', 1],
    ]);
    expect(targets[1]!.content).toEqual(['look', image, 'more']);
    expect(targets[0]!.content).toBe('first\nline two');
  });

  it('loadRewindTargets reads older pages until the history is complete', async () => {
    const server = new FakeServer();
    const records = [header, request(1, [prompt('old')]), request(2, [prompt('new')])];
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
    expect(['Default', 'off', 'max', 'low', 'turbo'].map(parseEffort)).toEqual([{}, { thinking: false }, { thinking: 'xhigh' }, { thinking: 'low' }, null]);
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
