import {
  initialSessionState,
  reduceSession,
  type SessionState,
} from '@ello/client';
import { describe, expect, it } from 'vitest';

import type { Item } from './items';
import { stablePrefix, Transcript } from './transcript';

import { stream } from '@/testing/fixtures';

const frames = stream('tools');
const describeItem = (item: Item) => `${item.kind}:${item.key}`;

function replay(states: SessionState[]): Item[] {
  const transcript = new Transcript();
  return states.flatMap((state) => transcript.advance(state));
}

function statesOf(source: any[]): SessionState[] {
  let state = initialSessionState(source[0].result, {
    epoch: 1,
    resync: null,
    at: 0,
  });
  const states = [state];
  for (const frame of source.slice(1)) {
    state = reduceSession(state, {
      type: 'event',
      event: frame.params,
      at: frame.params.revision,
    });
    states.push(state);
  }
  return states;
}

describe('Transcript', () => {
  it('streaming commits the same items, in order, as folding the final state once', () => {
    const states = statesOf(frames);
    const streamed = replay(states);
    const once = new Transcript().advance(states.at(-1)!);
    expect(streamed.map((i) => i.kind)).toEqual([
      'user',
      'tool',
      'assistant',
      'run-end',
    ]);
    expect(
      streamed.filter((i) => i.kind !== 'assistant').map(describeItem),
    ).toEqual(once.filter((i) => i.kind !== 'assistant').map(describeItem));
    const text = (items: Item[]) =>
      items
        .flatMap((i) => (i.kind === 'assistant' ? [i.markdown] : []))
        .join('');
    expect(text(streamed)).toBe(text(once));
  });

  it('a tool call without a result blocks everything after it and shows in the live area', () => {
    const states = statesOf(frames);
    const called = states.findIndex(
      (s) =>
        Object.values(s.tools).some((t) => t.call && !t.result) &&
        s.entries.some((e) => e.kind === 'response'),
    );
    const transcript = new Transcript();
    const items = states
      .slice(0, called + 1)
      .flatMap((s) => transcript.advance(s));
    expect(items.map((i) => i.kind)).toEqual(['user']);
    expect(transcript.live(states[called]!).tools.map((t) => t.status)).toEqual(
      ['running'],
    );
  });

  it('long streamed text commits stable blocks progressively and keeps the last block live', () => {
    const base = statesOf(frames)[0]!;
    const transcript = new Transcript();
    const live = (content: string, ended = false) =>
      ({
        ...base,
        live: {
          id: 7,
          runId: 'r',
          message: { role: 'assistant', content },
          parts: [{ kind: 'text', text: content }],
          timings: [{ startedAt: 0, endedAt: ended ? 1 : null }],
          retry: null,
        },
      }) as unknown as SessionState;
    expect(transcript.advance(live('First paragraph.'))).toEqual([]);
    const second = transcript.advance(live('First paragraph.\n\nSecond'));
    expect(
      second.map((i) =>
        i.kind === 'assistant' ? [i.markdown, i.first] : null,
      ),
    ).toEqual([['First paragraph.\n\n', true]]);
    expect(transcript.live(live('First paragraph.\n\nSecond')).tail).toEqual({
      markdown: 'Second',
      first: false,
    });
    const rest = transcript.advance(
      live('First paragraph.\n\nSecond paragraph.', true),
    );
    expect(
      rest.map((i) => (i.kind === 'assistant' ? i.markdown : null)),
    ).toEqual(['Second paragraph.']);
  });

  it('stablePrefix only cuts at a line boundary before the last non-empty block', () => {
    expect(stablePrefix('a\n\nb')).toBe(3);
    expect(stablePrefix('only one block')).toBe(0);
    expect(stablePrefix('```\ncode\n')).toBe(0);
    expect(stablePrefix('| a | b |\n| - | - |\n| 1 | 2 |')).toBe(0);
  });
});
