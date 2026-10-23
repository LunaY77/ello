import { PassThrough, Writable } from 'node:stream';

import { ElloClient } from '@ello/client';
import { LauncherError } from '@ello/client/node';
import { validate } from '@ello/protocol';
import { describe, expect, it } from 'vitest';

import {
  FakeServer,
  settle,
  stream,
} from '../../../../client/test/fake-connector';

import { runPrint, type PrintIo } from './run';

const frames = stream('tools');
const snapshot = frames[0].result;
const SESSION = snapshot.session_id as string;
const events = frames.slice(1);
const runEnded = events.findIndex(
  (f) => f.params.body.record?.kind === 'run.ended',
);
const RUN = events[runEnded].params.body.record.data.run_id as string;

/** 把 fixture 的 input-1 换成本次提交的 input_id。 */
function bound(frame: any, inputId: string) {
  return JSON.parse(
    JSON.stringify(frame).replace(/"input-[12]"/g, JSON.stringify(inputId)),
  );
}

function withStatus(frame: any, data: Record<string, unknown>) {
  const copy = structuredClone(frame);
  Object.assign(copy.params.body.record.data, data);
  return copy;
}

function capture() {
  let text = '';
  const stream = new Writable({
    write(chunk, _encoding, done) {
      text += String(chunk);
      done();
    },
  });
  return { stream, text: () => text };
}

interface Harness {
  server: FakeServer;
  signal(): void;
  run(
    argv: string[],
  ): Promise<{ code: number; stdout: string; stderr: string }>;
}

function harness(
  script: (server: FakeServer, params: any) => void = (server, params) => {
    for (const frame of events) server.push(bound(frame, params.input_id));
  },
): Harness {
  const server = new FakeServer();
  server.on('session.create', () => ({ result: snapshot }));
  server.on('session.subscribe', () => ({ result: snapshot }));
  server.on('session.input', (params) => {
    setTimeout(() => script(server, params));
    return { result: {} };
  });
  const handlers = new Set<() => void>();
  return {
    server,
    signal: () => handlers.forEach((handler) => handler()),
    async run(argv) {
      const stdout = capture();
      const stderr = capture();
      const stdin = Object.assign(new PassThrough(), { isTTY: true });
      const io: PrintIo = {
        stdout: stdout.stream,
        stderr: stderr.stream,
        stdin,
        env: {},
        cwd: process.cwd(),
        onSignal(handler) {
          handlers.add(handler);
          return () => handlers.delete(handler);
        },
        connect: async () => {
          const client = new ElloClient({
            connector: server.connector,
            reconnect: false,
          });
          await client.connect();
          return client;
        },
      };
      const code = await runPrint(argv, io);
      return { code, stdout: stdout.text(), stderr: stderr.text() };
    },
  };
}

describe('ello -p', () => {
  it('text prints the last answer and the session id', async () => {
    const { code, stdout, stderr } = await harness().run([
      '-p',
      'Read notes.txt',
    ]);
    const responses = events.filter(
      (e: any) =>
        e.params.body.type === 'record' &&
        e.params.body.record.data?.chat?.role === 'assistant',
    );
    const answer: string =
      responses.at(-1).params.body.record.data.chat.content;
    expect(code).toBe(0);
    expect(stdout).toBe(answer.endsWith('\n') ? answer : `${answer}\n`);
    expect(stderr).toBe(`session ${SESSION}\n`);
  });

  it('stream-json writes the header, every event up to run.ended, and nothing after it', async () => {
    const h = harness();
    const { code, stdout } = await h.run([
      '--output-format',
      'stream-json',
      'Read notes.txt',
      '-p',
    ]);
    const lines = stdout
      .trim()
      .split('\n')
      .map((line) => JSON.parse(line));
    expect(code).toBe(0);
    expect(validate.streamJson('header', lines[0])).toBe(true);
    expect(lines[0]).toMatchObject({
      type: 'stream_header',
      server_version: '0.1.0',
      snapshot: { session_id: SESSION },
    });
    expect(lines.length).toBe(1 + runEnded + 1);
    expect(lines.at(-1).body.record.kind).toBe('run.ended');
    expect(h.server.sent('session.create')).toEqual([
      { cwd: expect.any(String), interactive: false },
    ]);
    expect(h.server.sent('session.input')[0]).toMatchObject({
      kind: 'follow_up',
      content: 'Read notes.txt',
    });
  });

  it('json writes one PrintResult with the usage of this run', async () => {
    const { code, stdout } = await harness().run([
      '-p',
      'x',
      '--output-format',
      'json',
    ]);
    const result = JSON.parse(stdout);
    expect(code).toBe(0);
    expect(validate.streamJson('print_result', result)).toBe(true);
    expect(result).toMatchObject({
      session_id: SESSION,
      run_id: RUN,
      status: 'completed',
      error: null,
    });
    const last = events
      .filter((e: any) => e.params.body.type === 'usage.changed')
      .at(-1).params.body.usage.total;
    expect(result.usage.prompt_tokens).toBe(
      last.prompt_tokens - snapshot.usage.total.prompt_tokens,
    );
  });

  it('a failed run exits 1 with the error on stderr', async () => {
    const h = harness((server, params) => {
      for (const frame of events.slice(0, runEnded))
        server.push(bound(frame, params.input_id));
      server.push(
        withStatus(events[runEnded], {
          status: 'failed',
          error_code: 'C1001',
          error_message: 'model down',
        }),
      );
    });
    const { code, stdout, stderr } = await h.run(['-p', 'x']);
    expect([code, stdout]).toEqual([1, '']);
    expect(stderr).toBe(`ello: model down (C1001)\nsession ${SESSION}\n`);
  });

  it('waits for its own run when another client runs first', async () => {
    const other = [
      {
        revision: 1,
        body: {
          type: 'record',
          record: {
            seq: 1,
            kind: 'run.started',
            data: { run_id: 'other', at: '2026-01-01T00:00:00Z' },
          },
        },
      },
      {
        revision: 2,
        body: {
          type: 'status.changed',
          status: { state: 'running', run_id: 'other' },
        },
      },
      {
        revision: 3,
        body: {
          type: 'record',
          record: {
            seq: 2,
            kind: 'run.ended',
            data: {
              ...events[runEnded].params.body.record.data,
              run_id: 'other',
            },
          },
        },
      },
    ].map((params) => ({
      jsonrpc: '2.0',
      method: 'session.event',
      params: { session_id: SESSION, ...params },
    }));
    const shift = (frame: any) => {
      const copy = structuredClone(frame);
      copy.params.revision += 3;
      if (copy.params.body.type === 'record') copy.params.body.record.seq += 2;
      return copy;
    };
    const h = harness((server, params) => {
      for (const frame of other) server.push(frame);
      for (const frame of events)
        server.push(bound(shift(frame), params.input_id));
    });
    const { code, stdout } = await h.run([
      '-p',
      'x',
      '--output-format',
      'json',
    ]);
    expect(code).toBe(0);
    expect(JSON.parse(stdout).run_id).toBe(RUN);
  });

  it('SIGINT interrupts the bound run and exits 130 with its run.ended', async () => {
    const h = harness((server, params) => {
      for (const frame of events.slice(0, 8))
        server.push(bound(frame, params.input_id));
    });
    h.server.on('session.interrupt', () => {
      setTimeout(() =>
        h.server.push(withStatus(events[runEnded], { status: 'cancelled' })),
      );
      return { result: { withdrawn: [] } };
    });
    const running = h.run(['-p', 'x', '--output-format', 'stream-json']);
    await waitFor(() => h.server.sent('session.input').length === 1);
    await settle();
    h.signal();
    const { code, stdout } = await running;
    expect(code).toBe(130);
    expect(h.server.sent('session.interrupt')).toEqual([
      { session_id: SESSION, run_id: RUN },
    ]);
    expect(
      JSON.parse(stdout.trim().split('\n').at(-1)!).body.record.data.status,
    ).toBe('cancelled');
  });

  it('SIGINT before binding withdraws the input and exits at once; a second SIGINT exits too', async () => {
    const h = harness(() => undefined);
    h.server.on('session.interrupt', () => ({
      result: {
        withdrawn: [
          {
            id: h.server.sent('session.input')[0].input_id,
            kind: 'follow_up',
            content: 'x',
          },
        ],
      },
    }));
    const running = h.run(['-p', 'x']);
    await waitFor(() => h.server.sent('session.input').length === 1);
    await settle();
    h.signal();
    expect((await running).code).toBe(130);
    expect(h.server.sent('session.interrupt')).toEqual([
      { session_id: SESSION },
    ]);

    const stuck = harness(() => undefined);
    stuck.server.on('session.interrupt', () => 'hang');
    const again = stuck.run(['-p', 'x']);
    await waitFor(() => stuck.server.sent('session.input').length === 1);
    await settle();
    stuck.signal();
    stuck.signal();
    expect((await again).code).toBe(130);
  });

  it('exits 3 when the daemon is unreachable or the connection drops, and 2 when a request is rejected', async () => {
    const h = harness();
    const unreachable = await runPrint(['-p', 'x'], {
      ...ioOf(),
      connect: async () => {
        throw new LauncherError('cannot connect to /x: EACCES');
      },
    });
    expect(unreachable).toBe(3);

    const dropped = harness((server, params) => {
      for (const frame of events.slice(0, 8))
        server.push(bound(frame, params.input_id));
      setTimeout(() => server.disconnect());
    });
    const lost = await dropped.run(['-p', 'x']);
    expect(lost.code).toBe(3);
    expect(lost.stderr).toContain('ello: lost connection to the daemon');

    h.server.on('session.create', () => ({
      error: { code: 'A0004', message: 'Invalid params' },
    }));
    const rejected = await h.run(['-p', 'x']);
    expect(rejected).toMatchObject({
      code: 2,
      stdout: '',
      stderr: 'ello: Invalid params (A0004)\n',
    });
  });

  it('a question in a resumed interactive session interrupts the run and exits 1', async () => {
    const question = stream('question');
    const opened = question.findIndex(
      (f) => f.params?.body.type === 'request.opened',
    );
    const ended = question.findIndex(
      (f) => f.params?.body.record?.kind === 'run.ended',
    );
    const h = harness((server, params) => {
      for (const frame of question.slice(1, opened + 1))
        server.push(bound(frame, params.input_id));
    });
    h.server.on('session.subscribe', () => ({ result: question[0].result }));
    h.server.on('session.interrupt', () => {
      setTimeout(() =>
        h.server.push(withStatus(question[ended], { status: 'cancelled' })),
      );
      return { result: { withdrawn: [] } };
    });
    const id = question[0].result.session_id;
    const { code, stderr } = await h.run(['-p', 'x', '--resume', id]);
    expect(code).toBe(1);
    const runId = question[ended].params.body.record.data.run_id;
    expect(h.server.sent('session.interrupt')).toEqual([
      { session_id: id, run_id: runId },
    ]);
    expect(stderr).toBe(
      'ello: the model asked: Which database should the migration target?\n' +
        'ello: ello -p cannot answer questions; continue this session in the TUI or App\n' +
        `session ${id}\n`,
    );
  });

  it('resume updates the model before subscribing', async () => {
    const h = harness();
    h.server.on('session.update', () => ({ result: snapshot.params }));
    const { code } = await h.run([
      '-p',
      'x',
      '--resume',
      SESSION,
      '--model',
      'fast',
    ]);
    expect(code).toBe(0);
    const methods = h.server.requests.map((r) => r.method);
    expect(methods.indexOf('session.update')).toBeLessThan(
      methods.indexOf('session.subscribe'),
    );
    expect(h.server.sent('session.update')).toEqual([
      { session_id: SESSION, model: 'fast' },
    ]);
  });
});

function ioOf(): PrintIo {
  const sink = () => new Writable({ write: (_c, _e, done) => done() });
  return {
    stdout: sink(),
    stderr: sink(),
    stdin: new PassThrough(),
    env: {},
    cwd: process.cwd(),
    onSignal: () => () => undefined,
  };
}

async function waitFor(predicate: () => boolean): Promise<void> {
  for (let i = 0; i < 200 && !predicate(); i++)
    await new Promise((resolve) => setTimeout(resolve, 5));
}
