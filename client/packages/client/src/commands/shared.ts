import type { SessionState } from '../state/types.js';
import {
  EFFORT_LEVELS,
  effortLevel,
  exportFileName,
  loadRewindTargets,
  parseEffort,
  rewindTargets,
  type ExportFormat,
} from '../session-ops.js';
import { message, type Message } from './messages.js';
import type { CommandHost, CommandSpec, ParamOption } from './registry.js';

const SESSION_ID = /^[0-9a-f]{32}$/;
const TITLE_MAX = 80;
const INTERRUPT_WAIT_MS = 10_000;
const EXPORT_FORMATS: readonly ExportFormat[] = ['markdown', 'jsonl'];

function connected(host: CommandHost): true | Message {
  return host.client.getSnapshot().connection.status === 'connected' ? true : message('disabled.not-connected');
}

/** 已连接、有当前会话且该会话的订阅是 live。 */
function opened(host: CommandHost): true | Message {
  const ready = connected(host);
  if (ready !== true) return ready;
  return current(host)?.sync === 'live' ? true : message('disabled.no-session');
}

function idle(host: CommandHost): true | Message {
  const ready = opened(host);
  if (ready !== true) return ready;
  return current(host)!.status.state === 'idle' ? true : message('disabled.running');
}

function current(host: CommandHost): SessionState | null {
  return host.sessionId === null ? null : (host.client.getSnapshot().sessions[host.sessionId] ?? null);
}

function session(host: CommandHost): SessionState {
  const state = current(host);
  if (!state) throw new Error('no open session');
  return state;
}

/** 等到会话空闲；超时或会话关闭时为 false。 */
function waitIdle(host: CommandHost, sessionId: string, timeoutMs: number): Promise<boolean> {
  return new Promise((resolve) => {
    const check = () => {
      const state = host.client.getSnapshot().sessions[sessionId];
      if (state && state.status.state !== 'idle') return false;
      finish(state !== undefined);
      return true;
    };
    const finish = (value: boolean) => {
      clearTimeout(timer);
      unsubscribe();
      resolve(value);
    };
    const timer = setTimeout(() => finish(false), timeoutMs);
    const unsubscribe = host.client.subscribe(check);
    check();
  });
}

export const sharedCommands: readonly CommandSpec[] = [
  {
    id: 'session.new',
    slash: 'new',
    aliases: ['clear'],
    enabled: connected,
    run: (host) => host.newSession(),
  },
  {
    id: 'session.resume',
    slash: 'resume',
    param: {
      kind: 'text',
      optional: true,
      validate: (value) => (SESSION_ID.test(value) ? true : message('invalid.session-id')),
    },
    enabled: connected,
    run: async (host, arg) => {
      if (arg) await host.openSession(arg);
      else host.pickSession();
    },
  },
  {
    id: 'session.model',
    slash: 'model',
    param: {
      kind: 'choice',
      options: async (host, signal) => {
        const state = session(host);
        const list = await host.client.request('model.list', { cwd: state.cwd }, { signal });
        const options: ParamOption[] = list.models.map((model) => ({
          value: model.name,
          title: model.name,
          ...(model.reasoning_effort ? { detail: model.reasoning_effort } : {}),
          current: model.name === state.params.model,
        }));
        if (!options.some((option) => option.current)) {
          options.unshift({ value: state.params.model, title: state.params.model, current: true });
        }
        return options;
      },
    },
    enabled: opened,
    run: async (host, arg) => {
      if (!arg) return;
      await host.client.request('session.update', { session_id: session(host).sessionId, model: arg });
    },
  },
  {
    id: 'session.effort',
    slash: 'effort',
    keywords: ['thinking', 'reasoning'],
    param: {
      kind: 'choice',
      options: (host) => {
        const level = effortLevel(session(host).params.model_settings);
        return EFFORT_LEVELS.map((value) => ({ value, title: message(`effort.${value}`), current: value === level }));
      },
    },
    enabled: opened,
    run: async (host, arg) => {
      const settings = arg === undefined ? null : parseEffort(arg);
      if (settings === null) return;
      await host.client.request('session.update', { session_id: session(host).sessionId, model_settings: settings });
    },
  },
  {
    id: 'session.compact',
    slash: 'compact',
    enabled: idle,
    run: async (host) => {
      await host.client.request('session.compact', { session_id: session(host).sessionId });
    },
  },
  {
    id: 'session.rewind',
    slash: 'rewind',
    keywords: ['undo', 'edit'],
    param: {
      kind: 'choice',
      options: async (host, signal) => {
        const targets = await loadRewindTargets(host.client, session(host).sessionId, signal);
        return [...targets].reverse().map((target) => ({ value: String(target.seq), title: target.preview, detail: target.at }));
      },
    },
    enabled: (host) => {
      const ready = opened(host);
      if (ready !== true) return ready;
      const state = current(host)!;
      return rewindTargets(state).length > 0 || !state.history.complete ? true : message('disabled.no-rewind-target');
    },
    run: async (host, arg) => {
      const state = session(host);
      const seq = Number(arg);
      const targets = await loadRewindTargets(host.client, state.sessionId, new AbortController().signal);
      const target = targets.find((candidate) => candidate.seq === seq);
      if (!target) return;
      const confirmed = await host.confirm({
        title: message('rewind.confirm.title'),
        body: message('rewind.confirm.body'),
        confirmLabel: message('rewind.confirm.action'),
      });
      if (!confirmed) return;
      const fork = await host.client.request('session.fork', { session_id: state.sessionId, before: seq });
      await host.openSession(fork.id);
      host.setComposer(target.content);
    },
  },
  {
    id: 'session.fork',
    slash: 'fork',
    keywords: ['branch', 'copy'],
    enabled: idle,
    run: async (host) => {
      const state = session(host);
      const fork = await host.client.request('session.fork', { session_id: state.sessionId });
      await host.openSession(fork.id);
      host.notify(message('fork.done', { from: state.params.title ?? state.sessionId.slice(0, 8) }));
    },
  },
  {
    id: 'session.export',
    slash: 'export',
    keywords: ['save', 'markdown', 'jsonl'],
    param: {
      kind: 'choice',
      options: () => EXPORT_FORMATS.map((value) => ({ value, title: message(`export.${value}`) })),
    },
    enabled: opened,
    run: async (host, arg) => {
      const format = EXPORT_FORMATS.find((value) => value === arg);
      if (!format) return;
      const state = session(host);
      const { content } = await host.client.request('session.export', { session_id: state.sessionId, format });
      const location = await host.saveExport({ name: exportFileName(state, format), content, format });
      if (location !== null) host.notify(message('export.done', { location, bytes: new TextEncoder().encode(content).length }));
    },
  },
  {
    id: 'session.rename',
    slash: 'rename',
    keywords: ['title'],
    param: {
      kind: 'text',
      initial: (host) => session(host).params.title ?? '',
      validate: (value) => {
        const length = Array.from(value.trim()).length;
        return length >= 1 && length <= TITLE_MAX ? true : message('invalid.title-length', { max: TITLE_MAX });
      },
    },
    enabled: opened,
    run: async (host, arg) => {
      const title = (arg ?? '').trim();
      const result = await host.client.request('session.update', { session_id: session(host).sessionId, title });
      host.notify(message('rename.done', { title: result.title ?? title }));
    },
  },
  // TODO(memory)：memory.open。
  {
    id: 'session.delete',
    slash: 'delete',
    enabled: opened,
    run: async (host) => {
      const state = session(host);
      const confirmed = await host.confirm({
        title: message('delete.confirm.title', { title: state.params.title ?? state.sessionId.slice(0, 8) }),
        body: message('delete.confirm.body'),
        confirmLabel: message('delete.confirm.action'),
        destructive: true,
      });
      if (!confirmed) return;
      const id = state.sessionId;
      const running = host.client.getSnapshot().sessions[id]?.status;
      if (running && running.state !== 'idle') {
        await host.client.request('session.interrupt', { session_id: id, ...(running.run_id ? { run_id: running.run_id } : {}) });
        if (!(await waitIdle(host, id, INTERRUPT_WAIT_MS))) {
          host.notify(message('delete.interrupt-timeout'), 'error');
          return;
        }
      }
      await host.client.request('session.delete', { session_id: id });
      await host.newSession();
    },
  },
];

export const commandIds = [
  'session.new',
  'session.resume',
  'session.model',
  'session.effort',
  'session.compact',
  'session.rewind',
  'session.fork',
  'session.export',
  'session.rename',
  'session.delete',
] as const;
