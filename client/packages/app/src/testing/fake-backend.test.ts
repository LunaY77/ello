import { describe, expect, it } from 'vitest';

import { FakeBackend, STREAM_BACKLOG } from './fake-backend';

/** 读出一个 SSE 响应体里的全部事件（直到连接结束）。 */
async function readEvents(response: Response): Promise<unknown[]> {
  const text = await response.text();
  return text
    .split('\n\n')
    .map((frame) => /^data: (.*)$/m.exec(frame)?.[1])
    .filter((data): data is string => data !== undefined)
    .map((data) => JSON.parse(data) as unknown);
}

describe('FakeBackend stream', () => {
  it('replaces the backlog of a slow reader with one full', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    backend.startRun(session.id);
    const response = await backend.fetch(
      `http://127.0.0.1/v1/sessions/${session.id}/stream`,
      { headers: { Authorization: `Bearer ${backend.token}` } },
    );
    // 一条也不读，推满积压再多一条。
    for (let index = 0; index <= STREAM_BACKLOG; index++)
      backend.streamDelta(session.id, 'text', 'a');
    backend.streamDelta(session.id, 'text', 'b');
    backend.dropStreams(session.id, false);
    const events = await readEvents(response);
    const runId = backend.session(session.id)!.running_run_id;
    expect(events[0]).toEqual({
      event: 'full',
      run_id: runId,
      items: [
        { kind: 'text', item_index: 0, text: 'a'.repeat(STREAM_BACKLOG + 1) },
      ],
    });
    // 满了之后来的照常排在后面。
    expect(events.slice(1)).toEqual([
      { event: 'delta', run_id: runId, kind: 'text', item_index: 0, text: 'b' },
    ]);
  });

  it('keeps every event when the reader keeps up', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    backend.startRun(session.id);
    const response = await backend.fetch(
      `http://127.0.0.1/v1/sessions/${session.id}/stream`,
      { headers: { Authorization: `Bearer ${backend.token}` } },
    );
    // 积压正好到上限：一条也不丢。
    for (let index = 0; index < STREAM_BACKLOG - 1; index++)
      backend.streamDelta(session.id, 'text', 'a');
    backend.streamEnd(session.id);
    backend.dropStreams(session.id, false);
    const events = (await readEvents(response)) as { event: string }[];
    expect(events).toHaveLength(STREAM_BACKLOG);
    expect(events.at(-1)!.event).toBe('end');
  });
});
