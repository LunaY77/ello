import { chmodSync, existsSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { join } from 'node:path';
import { Writable } from 'node:stream';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { WebSocketServer } from 'ws';
import type { ElloClient } from '../src/client.js';
import { connectLocalDaemon, LauncherError, resolveLocalDaemon, runDaemonCommand } from '../src/node/index.js';
import { isAlive, readIdentity } from '../src/node/target.js';
import type { SessionState } from '../src/state/types.js';
import { toolView } from '../src/tool-view.js';
import { FakeOpenAI } from './fake-openai.js';
import { fixture } from './fake-connector.js';

const TIMEOUT = 120_000;

let home: string;
let env: NodeJS.ProcessEnv;
let fake: FakeOpenAI;
const clients: ElloClient[] = [];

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

async function daemon(argv: string[]) {
  const stdout = capture();
  const stderr = capture();
  const code = await runDaemonCommand(argv, { stdout: stdout.stream, stderr: stderr.stream, env });
  return { code, stdout: stdout.text(), stderr: stderr.text() };
}

async function connect(options: { start?: boolean } = {}) {
  const client = await connectLocalDaemon({ env, ...options });
  clients.push(client);
  return client;
}

function until(client: ElloClient, predicate: (client: ElloClient) => boolean, ms = 30_000): Promise<void> {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      unsubscribe();
      reject(new Error(`timed out; connection ${JSON.stringify(client.getSnapshot().connection)}`));
    }, ms);
    const check = () => {
      if (!predicate(client)) return;
      clearTimeout(timer);
      unsubscribe();
      resolve();
    };
    const unsubscribe = client.subscribe(check);
    check();
  });
}

const comparable = (state: SessionState) =>
  state.entries.map((e) => (e.kind === 'response' ? { ...e, liveId: null, timings: null } : e));

beforeEach(async () => {
  home = mkdtempSync('/tmp/ello-c-');
  fake = new FakeOpenAI();
  await fake.start();
  writeFileSync(join(home, 'config.toml'), fake.config(), { mode: 0o600 });
  env = { ...process.env, ELLO_HOME: home };
});

afterEach(async () => {
  for (const client of clients.splice(0)) await client.close();
  const identity = readIdentity(resolveLocalDaemon(env));
  if (identity && isAlive(identity.pid)) process.kill(identity.pid, 'SIGKILL');
  for (let i = 0; identity && isAlive(identity.pid) && i < 50; i++) await new Promise((r) => setTimeout(r, 100));
  if (identity) expect(isAlive(identity.pid)).toBe(false);
  await fake.stop();
  rmSync(home, { recursive: true, force: true });
});

describe('local daemon', () => {
  it(
    'runs a task, shares the session, survives kill -9 and stops',
    async () => {
      expect(await daemon(['status'])).toMatchObject({ code: 3, stdout: 'daemon not running\n' });
      expect(await daemon(['stop'])).toMatchObject({ code: 0 });
      expect((await daemon(['stop', '--drain', '--force'])).code).toBe(2);

      fake.onPrompt = () => ({ tool: 'bash', args: { command: 'echo hello' } });
      const [first, again] = await Promise.all([connect(), connect()]);
      expect(first.getSnapshot().handshake?.daemon_id).toBe(again.getSnapshot().handshake?.daemon_id);
      expect(first.getSnapshot().handshake?.ello_home).toBe(resolveLocalDaemon(env).home);

      const snapshot = await first.createSession({ cwd: home });
      const id = snapshot.session_id;
      await first.submit(id, 'say hello', { kind: 'follow_up' });
      // 自动标题与运行并行，它的 session.updated 落在运行中的任意位置。
      const kinds = (c: ElloClient) => c.getSnapshot().sessions[id]!.entries.map((e) => e.kind);
      await until(first, (c) => kinds(c).includes('run') && kinds(c).includes('params'));
      const state = first.getSnapshot().sessions[id]!;
      expect(kinds(first).filter((kind) => kind !== 'params')).toEqual(['input', 'response', 'response', 'run']);
      expect(state.entries.find((e) => e.kind === 'run')).toMatchObject({ status: 'completed' });
      expect(state.params.title).not.toBeNull();
      const response = state.entries.find((e) => e.kind === 'response')!;
      const callId = response.kind === 'response' ? response.toolCallIds[0]! : '';
      const view = toolView(state.tools[callId]!);
      expect(view.status).toBe('ok');
      expect(view.builtin?.name).toBe('bash');

      await again.openSession(id);
      expect(comparable(again.getSnapshot().sessions[id]!)).toEqual(comparable(state));

      const before = first.getSnapshot().handshake!.daemon_id;
      process.kill(readIdentity(resolveLocalDaemon(env))!.pid, 'SIGKILL');
      await until(first, (c) => c.getSnapshot().connection.status === 'reconnecting');
      await connect();
      await until(first, (c) => c.getSnapshot().connection.status === 'connected' && c.getSnapshot().sessions[id]?.resync === 'restarted');
      expect(first.getSnapshot().handshake!.daemon_id).not.toBe(before);
      await until(first, (c) => c.getSnapshot().sessions[id]!.history.complete);
      expect(comparable(first.getSnapshot().sessions[id]!)).toEqual(comparable(state));

      const status = await daemon(['status']);
      expect(status.code).toBe(0);
      expect(status.stdout).toMatch(/daemon running\n {2}pid {8}\d+\n/);
      expect(status.stdout).toContain('sessions   1 open, 0 running');
      const pid = readIdentity(resolveLocalDaemon(env))!.pid;
      const stopped = await daemon(['stop']);
      expect(stopped).toMatchObject({ code: 0, stdout: `daemon stopped (pid ${pid})\n` });
      expect(isAlive(pid)).toBe(false);
      expect((await daemon(['status'])).code).toBe(3);
    },
    TIMEOUT,
  );

  it(
    'start reports the pid, and a stale socket from a dead daemon is replaced',
    async () => {
      const started = await daemon(['start']);
      const pid = readIdentity(resolveLocalDaemon(env))!.pid;
      expect(started).toMatchObject({ code: 0, stdout: `daemon running (pid ${pid})\n` });
      process.kill(pid, 'SIGKILL');
      while (isAlive(pid)) await new Promise((r) => setTimeout(r, 50));
      expect(existsSync(resolveLocalDaemon(env).socket)).toBe(true);
      const client = await connect();
      expect(readIdentity(resolveLocalDaemon(env))!.pid).not.toBe(pid);
      expect(client.getSnapshot().connection.status).toBe('connected');
    },
    TIMEOUT,
  );

  it(
    'an unreadable socket is a permission error and does not start a daemon',
    async () => {
      await daemon(['start']);
      const target = resolveLocalDaemon(env);
      const pid = readIdentity(target)!.pid;
      chmodSync(target.socket, 0o000);
      const error = await connect().catch((e: unknown) => e);
      expect(error).toBeInstanceOf(LauncherError);
      expect((error as Error).message).toContain(`permission denied: ${target.socket}`);
      expect(readIdentity(target)!.pid).toBe(pid);
      chmodSync(target.socket, 0o600);
    },
    TIMEOUT,
  );

  it('an incompatible daemon is reported with both versions and is not replaced', async () => {
    const target = resolveLocalDaemon(env);
    rmSync(join(home, 'run'), { recursive: true, force: true });
    const { mkdirSync } = await import('node:fs');
    mkdirSync(join(home, 'run'), { mode: 0o700 });
    const http = createServer();
    const wss = new WebSocketServer({ server: http });
    const rejected = fixture('errors/protocol-unsupported.json').response;
    wss.on('connection', (socket) => socket.on('message', (data) => {
      const request = JSON.parse(String(data));
      socket.send(JSON.stringify({ ...rejected, id: request.id }));
    }));
    await new Promise<void>((resolve) => http.listen(target.socket, resolve));
    try {
      const error = await connect().catch((e: unknown) => e);
      expect(error).toBeInstanceOf(LauncherError);
      expect((error as Error).message).toBe(
        `daemon at ${target.socket} speaks protocol 1 (server 0.1.0); this client needs 1. Run "ello daemon stop --drain" and retry.`,
      );
      expect(existsSync(target.lock)).toBe(false);
    } finally {
      wss.close();
      await new Promise((resolve) => http.close(resolve));
    }
  });
});
