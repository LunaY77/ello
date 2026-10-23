import { existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import { ElloClient } from '@ello/client';
import { afterEach, describe, expect, it } from 'vitest';

import {
  FakeServer,
  fixture,
  settle,
} from '../../../client/test/fake-connector';

import { Controller } from './controller';

import { InputHistory } from '@/features/composer';
import type { KeyEvent } from '@/lib/input/keys';
import { stripAnsi } from '@/lib/text/ansi';
import { plainTheme } from '@/lib/theme/tokens';
import { stream } from '@/testing/fixtures';

const snapshot = stream('tools')[0].result;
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
const dirs: string[] = [];

afterEach(() => {
  for (const dir of dirs.splice(0))
    rmSync(dir, { recursive: true, force: true });
});

async function setup(overrides: Record<string, unknown> = {}) {
  const cwd = mkdtempSync(join(tmpdir(), 'ello-tui-'));
  dirs.push(cwd);
  const server = new FakeServer();
  server.on('session.subscribe', (params) => ({
    result: { ...snapshot, cwd, ...overrides, session_id: params.session_id },
  }));
  server.on('session.read', () => ({ result: EMPTY_PAGE }));
  server.on('model.list', () => ({
    result: {
      models: [
        { name: 'fast', image_input: true, reasoning_effort: 'low' },
        { name: 'gpt-5', image_input: true, reasoning_effort: null },
      ],
      roles: {},
    },
  }));
  server.on('session.update', () => ({ result: snapshot.params }));
  const client = new ElloClient({ connector: server.connector });
  await client.connect();
  await client.openSession(SESSION);
  const controller = new Controller({
    client,
    sessionId: SESSION,
    cwd,
    settings: { theme: 'dark', reduced_motion: true },
    settingsPath: null,
    theme: plainTheme(),
    version: '0.1.0',
    home: '/home/u',
    history: new InputHistory(null, cwd),
    reducedMotion: true,
    columns: 100,
    rows: 30,
    resetScreen: () => undefined,
    onExit: () => undefined,
  });
  controller.start();
  await settle();
  const type = async (value: string, enter = true) => {
    controller.onKey({ type: 'text', text: value, paste: false });
    await settle();
    if (enter) controller.onKey(key('enter'));
    await settle();
  };
  return {
    server,
    controller,
    cwd,
    type,
    press: async (name: string) => {
      controller.onKey(key(name));
      await settle();
    },
    screen: () =>
      controller.getSnapshot().frame.lines.map(stripAnsi).join('\n'),
    scrollback: () =>
      controller.getSnapshot().printed.flatMap((p) => p.lines.map(stripAnsi)),
  };
}

describe('slash commands', () => {
  it('/co with enter runs /compact through the command completion', async () => {
    const t = await setup();
    t.server.on('session.compact', () => ({ result: {} }));
    await t.type('/co');
    expect(t.server.sent('session.compact')).toEqual([{ session_id: SESSION }]);
    t.controller.dispose();
  });

  it('/model runs on an exact match and otherwise opens a prefilled choice panel that restores the text on esc', async () => {
    const t = await setup();
    t.controller.onKey({ type: 'text', text: '/model fast', paste: false });
    await t.press('escape'); // 关闭参数补全
    await t.press('enter');
    expect(t.server.sent('session.update')).toEqual([
      { session_id: SESSION, model: 'fast' },
    ]);
    t.controller.onKey({ type: 'text', text: '/model gp', paste: false });
    await settle();
    await t.press('escape');
    await t.press('enter');
    await settle();
    expect(t.screen()).toContain('/ gp');
    expect(t.screen()).toContain('gpt-5');
    await t.press('escape');
    expect(t.screen()).toContain('› /model gp');
    t.controller.dispose();
  });

  it('/fork forks the whole session and opens the copy', async () => {
    const t = await setup();
    const summary = {
      ...fixture('methods/session.fork.json').response.result,
      id: 'f'.repeat(32),
    };
    t.server.on('session.fork', () => ({ result: summary }));
    await t.type('/fork');
    await settle();
    expect(t.server.sent('session.fork')).toEqual([{ session_id: SESSION }]);
    expect(
      t.server.sent('session.subscribe').map((p) => p.session_id),
    ).toContain('f'.repeat(32));
    expect(t.scrollback().at(-1)).toMatch(/^◦ Forked from/);
    t.controller.dispose();
  });

  it('/export writes the file under the session cwd and never overwrites the default name', async () => {
    const t = await setup();
    t.server.on('session.export', (params) => ({
      result: { format: params.format, content: `content ${params.format}` },
    }));
    await t.type('/export jsonl out.jsonl');
    await settle();
    expect(readFileSync(join(t.cwd, 'out.jsonl'), 'utf8')).toBe(
      'content jsonl',
    );
    await t.type('/export markdown');
    await t.type('/export md');
    await settle();
    const base = 'ello-' + SESSION.slice(0, 8);
    expect(existsSync(join(t.cwd, `${base}.md`))).toBe(true);
    expect(existsSync(join(t.cwd, `${base}-2.md`))).toBe(true);
    expect(t.scrollback().at(-1)).toBe(`◦ Exported to ${base}-2.md (16 B)`);
    await t.type('/export jsonl missing/dir/x.jsonl');
    expect(t.scrollback().at(-1)).toMatch(/Directory does not exist/);
    t.controller.dispose();
  });

  it('invalid arguments keep the text; unknown commands are sent as input', async () => {
    const t = await setup();
    t.server.on('session.input', () => ({ result: {} }));
    await t.type('/resume abc');
    expect(t.scrollback().at(-1)).toMatch(
      /Session ids are 32 hexadecimal characters/,
    );
    expect(t.screen()).toContain('› /resume abc');
    await t.press('ctrl-u');
    await t.type('/foo bar');
    expect(t.server.sent('session.input').map((p) => p.content)).toEqual([
      '/foo bar',
    ]);
    t.controller.dispose();
  });
});

describe('completion', () => {
  it('@ lists fs.search results in server order and tab inserts the path', async () => {
    const t = await setup();
    t.server.on('fs.search', (params) => ({
      result: {
        paths: params.query === 'ap' ? ['src/app.py', 'docs/apple/'] : [],
        truncated: false,
      },
    }));
    t.controller.onKey({ type: 'text', text: '@ap', paste: false });
    await new Promise((resolve) => setTimeout(resolve, 150));
    await settle();
    const lines = t.screen().split('\n');
    expect(lines.findIndex((l) => l.includes('src/app.py'))).toBeLessThan(
      lines.findIndex((l) => l.includes('docs/apple/')),
    );
    await t.press('tab');
    expect(t.screen()).toContain('› @src/app.py ');
    expect(t.server.sent('fs.search')).toEqual([{ cwd: t.cwd, query: 'ap' }]);
    t.controller.dispose();
  });

  it('$ asks skill.list once, filters locally and inserts the reference', async () => {
    const t = await setup();
    t.server.on('skill.list', () => ({
      result: {
        skills: [
          {
            name: 'review',
            description: 'Review code',
            level: 'project',
            model_invocable: true,
            path: '/x',
          },
        ],
        problems: [{ path: '/s/bad/SKILL.md', message: 'missing description' }],
      },
    }));
    for (const ch of '$rev')
      t.controller.onKey({ type: 'text', text: ch, paste: false });
    await settle();
    expect(t.screen()).toContain('$review');
    expect(t.screen()).toContain(
      '1 skill failed to load: bad/SKILL.md: missing description',
    );
    await t.press('tab');
    expect(t.screen()).toContain('› $review ');
    expect(t.server.sent('skill.list').length).toBe(1);
    t.controller.dispose();
  });
});

describe('shell commands and questions', () => {
  it('!ls runs on the server; a second ! while it runs is refused; esc stops it without a run id', async () => {
    const t = await setup();
    t.server.on('shell.run', () => 'hang');
    t.server.on('session.interrupt', () => ({ result: { withdrawn: [] } }));
    await t.type('!ls');
    expect(t.server.sent('shell.run')).toEqual([
      { session_id: SESSION, command: 'ls', timeout: 600 },
    ]);
    expect(t.screen()).toMatch(/! ls · \d+s · esc to stop/);
    await t.type('!pwd');
    expect(t.scrollback().at(-1)).toBe(
      '✗ A shell command is already running; wait or press esc',
    );
    await t.press('escape');
    expect(t.server.sent('session.interrupt')).toEqual([
      { session_id: SESSION },
    ]);
    t.controller.dispose();
  });

  it('a pending request opens the question panel; a digit answers a single-choice question', async () => {
    const request = {
      id: 'q1',
      run_id: 'r1',
      created_at: '2026-01-01T00:00:00Z',
      params: {
        questions: [
          {
            header: 'Database',
            question: 'Which one?',
            options: [
              { label: 'PostgreSQL', description: '' },
              { label: 'SQLite', description: '' },
            ],
            multi_select: false,
          },
        ],
      },
    };
    const t = await setup({
      status: { state: 'running', run_id: 'r1' },
      requests: [request],
    });
    t.server.on('session.respond', () => ({ result: {} }));
    expect(t.screen()).toContain('Question 1 of 1 · Database');
    expect(t.screen()).toContain('Other…');
    t.controller.onKey({ type: 'text', text: '2', paste: false });
    await settle();
    expect(t.server.sent('session.respond')).toEqual([
      {
        session_id: SESSION,
        request_id: 'q1',
        response: { answers: [['SQLite']] },
      },
    ]);
    t.controller.dispose();
  });
});
