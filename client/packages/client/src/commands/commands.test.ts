import { readdirSync, readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { describe, expect, it, vi } from 'vitest';
import { ElloClient } from '../client.js';
import { FakeServer, fixture, settle } from '../../test/fake-connector.js';
import { messageKeys, type Message } from './messages.js';
import { CommandRegistry, parseSlash, type CommandHost, type ConfirmRequest } from './registry.js';
import { commandIds, sharedCommands } from './shared.js';

const snapshot = fixture('methods/session.subscribe.json').response.result;
const SESSION = snapshot.session_id as string;
const EMPTY_PAGE = { records: [], displays: {}, summaries: {}, has_more: false };

class Host implements CommandHost {
  readonly calls: unknown[][] = [];
  readonly messages: Message[] = [];
  confirmAnswer = true;
  constructor(
    readonly client: ElloClient,
    readonly sessionId: string | null,
  ) {}
  async newSession() {
    this.calls.push(['newSession']);
  }
  async openSession(id: string) {
    this.calls.push(['openSession', id]);
  }
  pickSession() {
    this.calls.push(['pickSession']);
  }
  setComposer(content: unknown) {
    this.calls.push(['setComposer', content]);
  }
  async confirm(request: ConfirmRequest) {
    this.messages.push(request.title, request.body, request.confirmLabel);
    return this.confirmAnswer;
  }
  async saveExport(file: { name: string; content: string; format: string }) {
    this.calls.push(['saveExport', file.name, file.format, file.content]);
    return `/tmp/${file.name}`;
  }
  notify(message: Message) {
    this.messages.push(message);
  }
}

async function setup(overrides: Record<string, unknown> = {}, page: unknown = EMPTY_PAGE) {
  const server = new FakeServer();
  server.on('session.subscribe', () => ({ result: { ...snapshot, ...overrides } }));
  server.on('session.read', () => ({ result: page }));
  server.on('session.update', () => ({ result: snapshot.params }));
  const client = new ElloClient({ connector: server.connector });
  await client.connect();
  await client.openSession(SESSION);
  return { server, client, host: new Host(client, SESSION) };
}

const command = (id: string) => sharedCommands.find((spec) => spec.id === id)!;

describe('registry', () => {
  it('lists the shared commands in commandIds order and resolves names case-insensitively', () => {
    const registry = new CommandRegistry(sharedCommands);
    expect(registry.list().map((spec) => spec.id)).toEqual([...commandIds]);
    expect(registry.bySlash('CLEAR')?.id).toBe('session.new');
    expect(registry.bySlash('nope')).toBeUndefined();
  });

  it('rejects duplicate ids, names and aliases, and unregisters', () => {
    const registry = new CommandRegistry(sharedCommands);
    const run = async () => undefined;
    expect(() => registry.register({ id: 'session.new', slash: 'x', run })).toThrow();
    expect(() => registry.register({ id: 'x', slash: 'model', run })).toThrow();
    expect(() => registry.register({ id: 'x', slash: 'y', aliases: ['clear'], run })).toThrow();
    const unregister = registry.register({ id: 'tui.quit', slash: 'quit', run });
    expect(registry.bySlash('quit')?.id).toBe('tui.quit');
    unregister();
    expect(registry.get('tui.quit')).toBeUndefined();
  });

  it('parseSlash splits the name from the trimmed arguments', () => {
    expect(parseSlash('/export jsonl ~/a.md')).toEqual({ name: 'export', rawArgs: 'jsonl ~/a.md' });
    expect(parseSlash('/new')).toEqual({ name: 'new', rawArgs: '' });
    expect(parseSlash('/rename  a\nb  ')).toEqual({ name: 'rename', rawArgs: 'a\nb' });
    expect(parseSlash('hello /new')).toBeNull();
  });
});

describe('shared commands', () => {
  it('resume picks without an argument and opens with an id', async () => {
    const { client, host } = await setup();
    const resume = command('session.resume');
    await resume.run(host, undefined);
    await resume.run(host, 'a'.repeat(32));
    expect(host.calls).toEqual([['pickSession'], ['openSession', 'a'.repeat(32)]]);
    expect(resume.param?.kind === 'text' && resume.param.validate?.('abc')).toEqual({ key: 'invalid.session-id' });
    await client.close();
  });

  it('effort default sends empty settings, max is xhigh, and options mark the current level', async () => {
    const { client, server, host } = await setup();
    const effort = command('session.effort');
    await effort.run(host, 'default');
    await effort.run(host, 'MAX');
    await effort.run(host, 'turbo');
    expect(server.sent('session.update')).toEqual([
      { session_id: SESSION, model_settings: {} },
      { session_id: SESSION, model_settings: { thinking: 'xhigh' } },
    ]);
    const options = effort.param?.kind === 'choice' ? await effort.param.options(host, new AbortController().signal) : [];
    expect(options.filter((option) => option.current).map((option) => option.value)).toEqual(['default']);
    await client.close();
  });

  it('model options keep the current role as the first entry when it is not a profile', async () => {
    const { client, server, host } = await setup();
    server.on('model.list', () => ({
      result: { models: [{ name: 'fast', image_input: true, reasoning_effort: 'low' }], roles: { primary: 'fast' } },
    }));
    const model = command('session.model');
    const options = model.param?.kind === 'choice' ? await model.param.options(host, new AbortController().signal) : [];
    expect(options).toEqual([
      { value: snapshot.params.model, title: snapshot.params.model, current: true },
      { value: 'fast', title: 'fast', detail: 'low', current: false },
    ]);
    expect(server.sent('model.list')).toEqual([{ cwd: snapshot.cwd }]);
    await model.run(host, 'fast');
    expect(server.sent('session.update')).toEqual([{ session_id: SESSION, model: 'fast' }]);
    await client.close();
  });

  it('commands that need an open idle session report why they are disabled', async () => {
    const running = await setup({ status: { state: 'running', run_id: 'r1' } });
    expect(command('session.compact').enabled!(running.host)).toEqual({ key: 'disabled.running' });
    expect(command('session.model').enabled!(running.host)).toBe(true);
    expect(command('session.model').enabled!(new Host(running.client, null))).toEqual({ key: 'disabled.no-session' });
    await running.client.close();
    expect(command('session.new').enabled!(running.host)).toEqual({ key: 'disabled.not-connected' });
  });

  it('rename validates the length and notifies with the new title', async () => {
    const { client, server, host } = await setup();
    server.on('session.update', (params) => ({ result: { ...snapshot.params, title: params.title } }));
    const rename = command('session.rename');
    const validate = rename.param?.kind === 'text' ? rename.param.validate! : () => true;
    expect(validate('x'.repeat(81))).toEqual({ key: 'invalid.title-length', params: { max: 80 } });
    expect(validate('  ')).toEqual({ key: 'invalid.title-length', params: { max: 80 } });
    expect(validate('名'.repeat(80))).toBe(true);
    await rename.run(host, ' Notes ');
    expect(server.sent('session.update')).toEqual([{ session_id: SESSION, title: 'Notes' }]);
    expect(host.messages).toEqual([{ key: 'rename.done', params: { title: 'Notes' } }]);
    await client.close();
  });

  it('delete asks first, interrupts a running session, waits for idle and starts a new one', async () => {
    const { client, server, host } = await setup({ status: { state: 'running', run_id: 'r1' } });
    host.confirmAnswer = false;
    await command('session.delete').run(host, undefined);
    expect(server.sent('session.interrupt')).toEqual([]);
    host.confirmAnswer = true;
    server.on('session.interrupt', () => {
      setTimeout(() =>
        server.push({
          jsonrpc: '2.0',
          method: 'session.event',
          params: { session_id: SESSION, revision: snapshot.revision + 1, body: { type: 'status.changed', status: { state: 'idle', run_id: null } } },
        }),
      );
      return { result: { withdrawn: [] } };
    });
    await command('session.delete').run(host, undefined);
    expect(server.requests.map((r) => r.method).slice(-2)).toEqual(['session.interrupt', 'session.delete']);
    expect(server.sent('session.interrupt')).toEqual([{ session_id: SESSION, run_id: 'r1' }]);
    expect(host.calls).toEqual([['newSession']]);
    await client.close();
  });

  it('delete gives up when the run does not stop within 10 s', async () => {
    const { client, server, host } = await setup({ status: { state: 'running', run_id: 'r1' } });
    server.on('session.interrupt', () => ({ result: { withdrawn: [] } }));
    vi.useFakeTimers();
    const done = command('session.delete').run(host, undefined);
    await vi.advanceTimersByTimeAsync(10_000);
    await done;
    vi.useRealTimers();
    expect(server.sent('session.delete')).toEqual([]);
    expect(host.messages.at(-1)).toEqual({ key: 'delete.interrupt-timeout' });
    await client.close();
  });

  it('rewind confirms, forks before the chosen input, opens the fork and refills the composer', async () => {
    const records = [
      fixture('methods/session.read.json').response.result.records[0],
      {
        seq: 1,
        kind: 'message',
        data: { kind: 'request', parts: [{ part_kind: 'user-prompt', content: 'first try', timestamp: '2026-01-01T00:00:00Z' }], metadata: null, timestamp: '2026-01-01T00:00:00Z', instructions: null, run_id: null, conversation_id: null },
      },
    ];
    const { client, server, host } = await setup({ seq: 1 }, { records, displays: {}, summaries: {}, has_more: false });
    const summary = fixture('methods/session.fork.json').response.result;
    server.on('session.fork', () => ({ result: summary }));
    const rewind = command('session.rewind');
    const options = rewind.param?.kind === 'choice' ? await rewind.param.options(host, new AbortController().signal) : [];
    expect(options).toEqual([{ value: '1', title: 'first try', detail: '2026-01-01T00:00:00Z' }]);
    host.confirmAnswer = false;
    await rewind.run(host, '1');
    expect(server.sent('session.fork')).toEqual([]);
    host.confirmAnswer = true;
    await rewind.run(host, '1');
    expect(server.sent('session.fork')).toEqual([{ session_id: SESSION, before: 1 }]);
    expect(host.calls).toEqual([['openSession', summary.id], ['setComposer', 'first try']]);
    await client.close();
  });

  it('fork opens the copy and export saves the content under the suggested name', async () => {
    const { client, server, host } = await setup();
    const summary = fixture('methods/session.fork.json').response.result;
    server.on('session.fork', () => ({ result: summary }));
    server.on('session.export', (params) => ({ result: { format: params.format, content: '# Notes\n' } }));
    await command('session.fork').run(host, undefined);
    expect(server.sent('session.fork')).toEqual([{ session_id: SESSION }]);
    await command('session.export').run(host, 'jsonl');
    expect(host.calls).toEqual([
      ['openSession', summary.id],
      ['saveExport', `Read-the-notes-${SESSION.slice(0, 8)}.jsonl`, 'jsonl', '# Notes\n'],
    ]);
    expect(host.messages.map((m) => m.key)).toEqual(['fork.done', 'export.done']);
    await client.close();
  });

  it('only message keys reach the host, and commands/ has no user-visible literals', async () => {
    const { client, host } = await setup();
    for (const spec of sharedCommands) {
      const enabled = spec.enabled?.(host);
      if (enabled && enabled !== true) host.messages.push(enabled);
    }
    for (const message of host.messages) expect(messageKeys).toContain(message.key);
    await client.close();
    await settle();
    const dir = fileURLToPath(new URL('.', import.meta.url));
    for (const name of readdirSync(dir).filter((file) => file.endsWith('.ts') && !file.endsWith('.test.ts'))) {
      const source = readFileSync(`${dir}/${name}`, 'utf8').replace(/\/\/.*|\/\*[\s\S]*?\*\//g, '');
      // 允许的字符串：ID、键、方法名、参数值这类不含空格的标识符，以及抛给开发者的 Error。
      const literals = [...source.matchAll(/'([^'\n]*)'/g)].map((m) => m[1]!).filter((text) => /\s/.test(text));
      const errors = [...source.matchAll(/new Error\(\s*[`'](.*?)[`']/g)].map((m) => m[1]!);
      expect(literals.filter((text) => !errors.some((error) => error.startsWith(text)))).toEqual([]);
    }
  });
});
