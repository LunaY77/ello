import { realpathSync, statSync } from 'node:fs';
import { homedir } from 'node:os';
import { join, resolve } from 'node:path';
import { parseArgs } from 'node:util';

import { RpcError, type ElloClient } from '@ello/client';
import {
  connectLocalDaemon,
  LauncherError,
  resolveLocalDaemon,
} from '@ello/client/node';
import { render } from 'ink';

import { App } from './App';
import { Controller } from './controller';

import { InputHistory } from '@/features/composer';
import {
  loadSettings,
  SettingsError,
  settingsPath,
  type Settings,
} from '@/lib/settings';
import { createTheme } from '@/lib/theme/tokens';

const VERSION = '0.1.0';
const RECENT_RECORDS = 200;
const USAGE = `usage: ello [--cwd <dir>]
       ello -r, --resume [<session id>] [--cwd <dir>]
       ello -c, --continue [--cwd <dir>]
       ello -p <prompt> [...]        non-interactive run (see ello -p --help)
       ello daemon <start|status|stop>
       ello --version`;

class ExitError extends Error {
  constructor(
    message: string,
    readonly code: number,
  ) {
    super(message);
  }
}

interface TuiArgs {
  cwd: string | null;
  resume: string | true | null;
  continue: boolean;
}

/** `ello` 的交互入口：返回退出码。 */
export async function runTui(argv: readonly string[]): Promise<number> {
  try {
    const args = parse(argv);
    if (args === 'help') {
      process.stdout.write(`${USAGE}\n`);
      return 0;
    }
    if (args === 'version') {
      process.stdout.write(`ello ${VERSION}\n`);
      return 0;
    }
    if (!process.stdin.isTTY || !process.stdout.isTTY) {
      throw new ExitError(
        'ello: interactive terminal required; use ello -p for headless runs',
        2,
      );
    }
    const cwd = resolveDirectory(args.cwd);
    const home = resolveLocalDaemon().home;
    let settings;
    try {
      settings = loadSettings(settingsPath(home));
    } catch (error) {
      if (error instanceof SettingsError)
        throw new ExitError(`ello: ${error.message}`, 2);
      throw error;
    }
    let client: ElloClient;
    try {
      client = await connectLocalDaemon();
    } catch (error) {
      if (error instanceof LauncherError) throw new ExitError(error.message, 1);
      throw error;
    }
    const sessionId = await openInitial(client, args, cwd);
    const session =
      sessionId === null ? null : client.getSnapshot().sessions[sessionId]!;
    return await mount(client, sessionId, {
      cwd,
      settings,
      settingsPath: settingsPath(home),
      reducedMotion:
        settings.reduced_motion || process.env.INK_SCREEN_READER === 'true',
      history: new InputHistory(
        join(home, 'tui', 'history.jsonl'),
        session?.cwd ?? cwd,
      ),
    });
  } catch (error) {
    if (!(error instanceof ExitError)) throw error;
    process.stderr.write(`${error.message}\n`);
    return error.code;
  }
}

function parse(argv: readonly string[]): TuiArgs | 'help' | 'version' {
  let parsed;
  try {
    parsed = parseArgs({
      args: [...argv],
      allowPositionals: true,
      strict: true,
      options: {
        cwd: { type: 'string' },
        resume: { type: 'boolean', short: 'r' },
        continue: { type: 'boolean', short: 'c' },
        version: { type: 'boolean' },
        help: { type: 'boolean', short: 'h' },
      },
    });
  } catch (error) {
    throw new ExitError(`ello: ${(error as Error).message}\n${USAGE}`, 2);
  }
  const { values, positionals } = parsed;
  if (values.help) return 'help';
  if (values.version) return 'version';
  if (positionals.length > (values.resume ? 1 : 0))
    throw new ExitError(
      `ello: unexpected argument: ${positionals.at(-1)}\n${USAGE}`,
      2,
    );
  if (values.resume && values.continue)
    throw new ExitError(
      `ello: --resume and --continue cannot be used together\n${USAGE}`,
      2,
    );
  const resume = values.resume ? (positionals[0] ?? true) : null;
  if (typeof resume === 'string' && values.cwd !== undefined) {
    throw new ExitError(
      `ello: --cwd cannot be used with --resume <id>; the session keeps its working directory\n${USAGE}`,
      2,
    );
  }
  return {
    cwd: values.cwd ?? null,
    resume,
    continue: values.continue ?? false,
  };
}

function resolveDirectory(given: string | null): string {
  const dir = resolve(given ?? '.');
  try {
    if (statSync(dir).isDirectory()) return realpathSync(dir);
  } catch {
    // 下面统一报错
  }
  throw new ExitError(`ello: --cwd ${given ?? dir}: not a directory`, 2);
}

async function openInitial(
  client: ElloClient,
  args: TuiArgs,
  cwd: string,
): Promise<string | null> {
  try {
    if (typeof args.resume === 'string') {
      const snapshot = await client.openSession(args.resume, {
        history: RECENT_RECORDS,
      });
      return snapshot.session_id;
    }
    if (args.resume === true) return null; // 挂载后直接打开 resume picker
    if (args.continue) {
      const agent = client.getSnapshot().server?.default_agent;
      const page = await client.request('session.list', {
        cwd,
        ...(agent ? { agent } : {}),
        limit: 1,
      });
      const last = page.items[0];
      if (!last) throw new ExitError(`ello: no previous session in ${cwd}`, 1);
      return (await client.openSession(last.id, { history: RECENT_RECORDS }))
        .session_id;
    }
    return (await client.createSession({ cwd })).session_id;
  } catch (error) {
    if (error instanceof RpcError) {
      await client.close();
      if (error.code === 'B2001' && typeof args.resume === 'string')
        throw new ExitError(`ello: no session ${args.resume}`, 1);
      throw new ExitError(`ello: ${error.message} (${error.code})`, 1);
    }
    if (error instanceof ExitError) await client.close();
    throw error;
  }
}

async function mount(
  client: ElloClient,
  sessionId: string | null,
  options: {
    cwd: string;
    settings: Settings;
    settingsPath: string;
    reducedMotion: boolean;
    history: InputHistory;
  },
): Promise<number> {
  const theme = createTheme(options.settings.theme);
  let resolveExit!: (result: {
    sessionId: string | null;
    empty: boolean;
  }) => void;
  const exited = new Promise<{ sessionId: string | null; empty: boolean }>(
    (resolve) => {
      resolveExit = resolve;
    },
  );
  let instance: ReturnType<typeof render> | null = null;
  const controller = new Controller({
    client,
    sessionId,
    cwd: options.cwd,
    settings: options.settings,
    settingsPath: options.settingsPath,
    version: VERSION,
    home: homedir(),
    history: options.history,
    reducedMotion: options.reducedMotion,
    columns: process.stdout.columns || 80,
    rows: process.stdout.rows || 24,
    resetScreen: () => {
      instance?.clear();
      process.stdout.write('\x1b[2J\x1b[3J\x1b[H');
    },
    onExit: resolveExit,
  });
  controller.start();
  instance = render(<App controller={controller} />, {
    exitOnCtrlC: false,
    patchConsole: false,
    kittyKeyboard: { mode: 'auto', flags: ['disambiguateEscapeCodes'] },
  });
  const result = await exited;
  instance.clear();
  instance.unmount();
  await instance.waitUntilExit().catch(() => undefined);
  if (!result.empty && result.sessionId)
    process.stdout.write(
      theme.muted(
        `Session ${result.sessionId} · resume with ello -r ${result.sessionId}`,
      ) + '\n',
    );
  return 0;
}
