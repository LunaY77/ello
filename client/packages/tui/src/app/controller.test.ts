import { ElloClient } from '@ello/client';
import { describe, expect, it, vi } from 'vitest';

import { FakeServer, settle } from '../../../client/test/fake-connector';

import { Controller } from './controller';

import { InputHistory } from '@/features/composer';
import type { KeyEvent } from '@/lib/input/keys';
import { width, stripAnsi } from '@/lib/text/ansi';
import { plainTheme } from '@/lib/theme/tokens';
import { stream } from '@/testing/fixtures';

const frames = stream('tools');
const snapshot = frames[0].result;
const SESSION = snapshot.session_id as string;
const EMPTY_PAGE = {
  records: [],
  displays: {},
  summaries: {},
  has_more: false,
};
const key = (name: string): KeyEvent => ({
  type: 'key',
  name: name as never,
  ctrl: false,
  meta: false,
  shift: false,
});
const text = (value: string): KeyEvent => ({
  type: 'text',
  text: value,
  paste: false,
});

async function setup(
  overrides: Record<string, unknown> = {},
  size = { columns: 80, rows: 24 },
) {
  const server = new FakeServer();
  server.on('session.subscribe', () => ({
    result: { ...snapshot, ...overrides },
  }));
  server.on('session.read', () => ({ result: EMPTY_PAGE }));
  server.on('model.list', () => ({ result: { models: [], roles: {} } }));
  const client = new ElloClient({ connector: server.connector });
  await client.connect();
  await client.openSession(SESSION);
  const exits: unknown[] = [];
  let resets = 0;
  let now = 1_000_000;
  const controller = new Controller({
    client,
    sessionId: SESSION,
    cwd: '/workspace',
    settings: { theme: 'dark', reduced_motion: true },
    settingsPath: null,
    theme: plainTheme(),
    version: '0.1.0',
    home: '/home/u',
    history: new InputHistory(null, '/workspace'),
    reducedMotion: true,
    ...size,
    resetScreen: () => {
      resets += 1;
    },
    onExit: (result) => exits.push(result),
    now: () => now,
  });
  controller.start();
  await settle();
  return {
    server,
    client,
    controller,
    exits,
    resets: () => resets,
    advance: (ms: number) => {
      now += ms;
    },
    screen: () => controller.getSnapshot().frame.lines.map(stripAnsi),
    scrollback: () =>
      controller.getSnapshot().printed.flatMap((p) => p.lines.map(stripAnsi)),
  };
}

const type = (controller: Controller, value: string) => {
  for (const ch of value) controller.onKey(text(ch));
};

describe('Controller', () => {
  it('prints the header and the existing transcript, then the composer and footer', async () => {
    const t = await setup();
    expect(t.scrollback()[1]).toMatch(/^╭─+╮$/);
    expect(t.screen().at(-1)).toContain('? for shortcuts');
    expect(t.screen().at(-3)).toContain('Ask anything');
    t.controller.dispose();
  });

  it('ctrl+c clears a draft, then arms and exits within 1.5 s; an idle empty session is deleted', async () => {
    const t = await setup({ seq: 0 });
    type(t.controller, 'draft');
    t.controller.onKey(key('ctrl-c'));
    expect(t.screen().join('\n')).not.toContain('draft');
    t.controller.onKey(key('ctrl-c'));
    expect(t.screen().at(-1)).toContain('ctrl+c again to exit');
    t.advance(2000);
    t.controller.onKey(key('ctrl-c'));
    expect(t.exits).toEqual([]);
    t.controller.onKey(key('ctrl-c'));
    await settle();
    expect(t.exits).toEqual([{ sessionId: SESSION, empty: true }]);
    expect(t.server.sent('session.delete')).toEqual([{ session_id: SESSION }]);
  });

  it('interrupting a run returns the withdrawn inputs to the composer before the draft', async () => {
    const t = await setup({ status: { state: 'running', run_id: 'r1' } });
    t.server.on('session.interrupt', () => ({
      result: {
        withdrawn: [
          { id: 'a', kind: 'steer', content: 'first' },
          { id: 'b', kind: 'follow_up', content: 'second' },
        ],
      },
    }));
    type(t.controller, 'draft');
    t.controller.onKey(key('escape'));
    expect(t.screen().join('\n')).toContain('Interrupting…');
    await settle();
    expect(t.server.sent('session.interrupt')).toEqual([
      { session_id: SESSION, run_id: 'r1' },
    ]);
    expect(t.screen().join('\n')).toContain('first');
    expect(t.scrollback().at(-1)).toBe(
      '◦ 2 queued messages returned to the input',
    );
    t.controller.onKey(key('end'));
    t.controller.dispose();
  });

  it('a rejected submit puts the text back into an empty composer', async () => {
    const t = await setup();
    t.server.on('session.input', () => ({
      error: { code: 'B2011', message: 'Server is draining' },
    }));
    type(t.controller, 'hello');
    t.controller.onKey(key('enter'));
    expect(t.screen().join('\n')).not.toContain('hello');
    await settle();
    expect(t.screen().join('\n')).toContain('› hello');
    t.controller.dispose();
  });

  it('the dynamic frame fits the terminal and no line is wider than it', async () => {
    for (const columns of [40, 60, 80, 120]) {
      for (const rows of [12, 20, 24, 40]) {
        const queue = Array.from({ length: 5 }, (_, i) => ({
          id: `q${i}`,
          kind: 'steer',
          content: `queued message ${i} `.repeat(4),
        }));
        const t = await setup(
          { status: { state: 'running', run_id: 'r1' }, queue },
          { columns, rows },
        );
        type(t.controller, 'a long draft '.repeat(20));
        const frame = t.controller.getSnapshot().frame.lines;
        expect(frame.length).toBeLessThanOrEqual(rows - 1);
        for (const line of frame)
          expect(width(line)).toBeLessThanOrEqual(columns);
        t.controller.dispose();
      }
    }
  });

  it('a new subscription epoch clears the screen and replays the transcript once', async () => {
    const t = await setup();
    const before = t.scrollback().length;
    t.server.disconnect();
    await vi.waitFor(
      () => expect(t.client.getSnapshot().connection.status).toBe('connected'),
      { timeout: 3000 },
    );
    await settle();
    expect(t.resets()).toBe(1);
    expect(t.scrollback().filter((line) => /^╭/.test(line)).length).toBe(1);
    expect(t.scrollback().length).toBeGreaterThanOrEqual(before);
    t.controller.dispose();
  });
});
